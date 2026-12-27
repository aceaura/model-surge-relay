package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/proxy"
	"github.com/aceaura/model-surge-relay/backend/ratelimit"
	"github.com/aceaura/model-surge-relay/backend/reqlog"
	"github.com/aceaura/model-surge-relay/backend/trace"
)

// attachPersistentLogs 让 gateway 把请求日志写入真实 PG（经 reqlog.Writer 批量落库），
// 用 repo.Get 与原生 SQL 双重验证 request_logs / request_attempts 持久化字段。
func attachPersistentLogs(t *testing.T, f *fixture) *reqlog.Writer {
	t.Helper()
	repo := reqlog.NewRepo(f.store.Pool())
	writer := reqlog.NewWriter(repo, nil, reqlog.WriterOptions{BatchSize: 1, FlushInterval: 10 * time.Millisecond})
	runCtx, cancelRun := context.WithCancel(context.Background())
	go writer.Run(runCtx)
	t.Cleanup(func() {
		cancelRun()
		closeCtx, cancelClose := context.WithTimeout(context.Background(), 3*time.Second)
		_ = writer.Close(closeCtx)
		cancelClose()
	})
	f.handler = (&Server{Store: f.store, Runtime: f.runtime, Client: proxy.NewClient(2 * time.Second), Settings: f.settingsService, Logs: writer}).Handler()
	return writer
}

func waitForPersistedLogs(t *testing.T, f *fixture, downstreamID string, want int) []reqlog.RequestLog {
	t.Helper()
	repo := reqlog.NewRepo(f.store.Pool())
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		qctx, cancel := context.WithTimeout(context.Background(), time.Second)
		rows, err := f.store.Pool().Query(qctx, `SELECT id FROM request_logs WHERE downstream_id = $1 ORDER BY created_at ASC, id ASC`, downstreamID)
		var ids []string
		if err == nil {
			for rows.Next() {
				var id string
				if scanErr := rows.Scan(&id); scanErr == nil {
					ids = append(ids, id)
				}
			}
			rows.Close()
		}
		if err == nil && len(ids) >= want {
			out := make([]reqlog.RequestLog, 0, want)
			ok := true
			for _, id := range ids[:want] {
				item, getErr := repo.Get(qctx, id)
				if getErr != nil {
					ok = false
					break
				}
				out = append(out, item)
			}
			cancel()
			if ok {
				return out
			}
		} else {
			cancel()
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("persisted request logs for downstream %s did not reach %d", downstreamID, want)
	return nil
}

func TestFinalAttemptTTFBAndRetried(t *testing.T) {
	t.Run("max attempts 2 retries then succeeds", func(t *testing.T) {
		f := newFixture(t, 10)
		attachPersistentLogs(t, f)
		first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(50 * time.Millisecond)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":"slow-502"}`)
		}))
		defer first.Close()
		second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(200 * time.Millisecond)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
		}))
		defer second.Close()
		downstream, _ := f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
			MaxAttempts: 2, RetryOn: []domain.RetryCondition{domain.RetryStatus5xx},
		}, draft("slow-502", first.URL, domain.OpenAIChat), draft("slow-200", second.URL, domain.OpenAIChat))

		response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
		if response.Code != http.StatusOK {
			t.Fatalf("failover response = %d %s", response.Code, response.Body.String())
		}
		logs := waitForPersistedLogs(t, f, downstream.ID, 1)
		log := logs[0]
		if len(log.Attempts) != 2 || !log.Attempts[0].Retried || log.Attempts[1].Retried {
			t.Fatalf("attempts retried flags = %+v", log.Attempts)
		}
		if log.TTFBMS == nil || *log.TTFBMS < 150 || *log.TTFBMS >= 1000 {
			t.Fatalf("top-level ttfb_ms = %v, want ~200ms from final attempt", log.TTFBMS)
		}
		if log.Attempts[1].TTFBMS == nil || *log.Attempts[1].TTFBMS != *log.TTFBMS {
			t.Fatalf("top-level ttfb %v must equal final attempt ttfb %v", log.TTFBMS, log.Attempts[1].TTFBMS)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		var dbAttempts int
		var dbTTFB *int64
		if err := f.store.Pool().QueryRow(ctx, `SELECT attempts, ttfb_ms FROM request_logs WHERE id = $1`, log.RequestID).Scan(&dbAttempts, &dbTTFB); err != nil {
			t.Fatal(err)
		}
		if dbAttempts != 2 || dbTTFB == nil || *dbTTFB != *log.TTFBMS {
			t.Fatalf("db request_logs attempts/ttfb = %d/%v", dbAttempts, dbTTFB)
		}
		var firstRetried, secondRetried bool
		if err := f.store.Pool().QueryRow(ctx, `SELECT retried FROM request_attempts WHERE request_id = $1 AND seq = 1`, log.RequestID).Scan(&firstRetried); err != nil {
			t.Fatal(err)
		}
		if err := f.store.Pool().QueryRow(ctx, `SELECT retried FROM request_attempts WHERE request_id = $1 AND seq = 2`, log.RequestID).Scan(&secondRetried); err != nil {
			t.Fatal(err)
		}
		if !firstRetried || secondRetried {
			t.Fatalf("db request_attempts.retried = %v/%v, want true/false", firstRetried, secondRetried)
		}
	})

	t.Run("max attempts 1 does not retry", func(t *testing.T) {
		f := newFixture(t, 10)
		attachPersistentLogs(t, f)
		first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(50 * time.Millisecond)
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":"bad-gateway"}`)
		}))
		defer first.Close()
		var secondCalls atomic.Int32
		second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			secondCalls.Add(1)
			_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
		}))
		defer second.Close()
		downstream, _ := f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
			MaxAttempts: 1, RetryOn: []domain.RetryCondition{domain.RetryStatus5xx},
		}, draft("only-502", first.URL, domain.OpenAIChat), draft("never", second.URL, domain.OpenAIChat))

		response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
		if response.Code != http.StatusServiceUnavailable || secondCalls.Load() != 0 {
			t.Fatalf("max_attempts=1 response/calls = %d/%d body=%s", response.Code, secondCalls.Load(), response.Body.String())
		}
		logs := waitForPersistedLogs(t, f, downstream.ID, 1)
		log := logs[0]
		if len(log.Attempts) != 1 || log.Attempts[0].Retried || log.Attempts[0].RetryReason != "max_attempts" {
			t.Fatalf("max_attempts=1 attempts = %+v", log.Attempts)
		}
		var decoded trace.Trace
		if err := json.Unmarshal(log.Trace, &decoded); err != nil {
			t.Fatal(err)
		}
		if decoded.Terminal.Reason != trace.TerminalMaxAttempts || len(decoded.Attempts) != 1 ||
			decoded.Attempts[0].Outcome == nil || decoded.Attempts[0].Outcome.Retry.Reason != trace.RetryReasonMaxAttempts {
			t.Fatalf("trace terminal/attempt retry = %+v", decoded.Terminal)
		}
		if (log.TTFBMS == nil) != (log.Attempts[0].TTFBMS == nil) ||
			(log.TTFBMS != nil && *log.TTFBMS != *log.Attempts[0].TTFBMS) {
			t.Fatalf("top-level ttfb %v must reflect attempt ttfb %v", log.TTFBMS, log.Attempts[0].TTFBMS)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		var dbAttempts int
		var dbRetried bool
		var dbReason *string
		if err := f.store.Pool().QueryRow(ctx, `SELECT attempts FROM request_logs WHERE id = $1`, log.RequestID).Scan(&dbAttempts); err != nil {
			t.Fatal(err)
		}
		if err := f.store.Pool().QueryRow(ctx, `SELECT retried, retry_reason FROM request_attempts WHERE request_id = $1`, log.RequestID).Scan(&dbRetried, &dbReason); err != nil {
			t.Fatal(err)
		}
		if dbAttempts != 1 || dbRetried || dbReason == nil || *dbReason != "max_attempts" {
			t.Fatalf("db max_attempts=1 columns = attempts=%d retried=%v reason=%v", dbAttempts, dbRetried, dbReason)
		}
	})
}

func TestCommittedStreamInterrupted(t *testing.T) {
	f := newFixture(t, 10)
	attachPersistentLogs(t, f)
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
		w.(http.Flusher).Flush()
		// 未发送 [DONE] 即正常 EOF，模拟上游半途断流。
	}))
	defer first.Close()
	var secondCalls atomic.Int32
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secondCalls.Add(1)
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer second.Close()
	downstream, members := f.route(t, draft("interrupt", first.URL, domain.OpenAIChat), draft("backup", second.URL, domain.OpenAIChat))
	if err := f.runtime.RecordSuccess(context.Background(), members[0].ID, domain.Usage{}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	var beforeFailures int
	var beforeEWMA float64
	if err := f.store.Pool().QueryRow(ctx, `SELECT consecutive_failures, success_ewma FROM upstream_runtime WHERE upstream_id = $1`, members[0].ID).Scan(&beforeFailures, &beforeEWMA); err != nil {
		t.Fatal(err)
	}
	cancel()

	downstreamID := downstream.ID
	response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public","stream":true}`)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "partial") || secondCalls.Load() != 0 {
		t.Fatalf("interrupted response = %d %q backupCalls=%d", response.Code, response.Body.String(), secondCalls.Load())
	}
	logs := waitForPersistedLogs(t, f, downstreamID, 1)
	log := logs[0]
	if log.StatusClass != reqlog.StatusUpstreamError || log.ErrorCode != "response_interrupted" ||
		len(log.Attempts) != 1 || log.Attempts[0].Retried || log.Attempts[0].ErrorKind != "response_interrupted" {
		t.Fatalf("interrupted persisted log = %+v attempts=%+v", log, log.Attempts)
	}
	var decoded trace.Trace
	if err := json.Unmarshal(log.Trace, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Terminal.Reason != trace.TerminalUpstreamError || decoded.Terminal.ErrorCode == nil || *decoded.Terminal.ErrorCode != "response_interrupted" {
		t.Fatalf("interrupted trace terminal = %+v", decoded.Terminal)
	}

	qctx, qcancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer qcancel()
	var dbStatusClass, dbErrorCode string
	var dbAttempts, afterFailures int
	if err := f.store.Pool().QueryRow(qctx, `SELECT status_class, COALESCE(error_code, ''), attempts FROM request_logs WHERE id = $1`, log.RequestID).
		Scan(&dbStatusClass, &dbErrorCode, &dbAttempts); err != nil {
		t.Fatal(err)
	}
	if dbStatusClass != "upstream_error" || dbErrorCode != "response_interrupted" || dbAttempts != 1 {
		t.Fatalf("db request_logs row = %s/%s attempts=%d", dbStatusClass, dbErrorCode, dbAttempts)
	}
	var afterEWMA float64
	if err := f.store.Pool().QueryRow(qctx, `SELECT consecutive_failures, success_ewma FROM upstream_runtime WHERE upstream_id = $1`, members[0].ID).
		Scan(&afterFailures, &afterEWMA); err != nil {
		t.Fatal(err)
	}
	if afterFailures != beforeFailures+1 || afterEWMA >= beforeEWMA {
		t.Fatalf("upstream_runtime failures/ewma = %d/%f, want failures %d and ewma < %f", afterFailures, afterEWMA, beforeFailures+1, beforeEWMA)
	}
}

func TestStreamIdleTimeoutSetting(t *testing.T) {
	f := newFixture(t, 10)
	attachPersistentLogs(t, f)
	in := f.settingsService.Current().Input()
	in.StreamIdleTimeoutSeconds = 5
	applied, err := f.settingsService.Apply(context.Background(), in)
	if err != nil || applied.StreamIdleTimeout != 5*time.Second {
		t.Fatalf("apply stream idle timeout = %v, %v", applied.StreamIdleTimeout, err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-time.After(7 * time.Second):
		case <-r.Context().Done():
		}
	}))
	defer upstream.Close()
	downstream, members := f.route(t, draft("idle", upstream.URL, domain.OpenAIChat))

	started := time.Now()
	response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public","stream":true}`)
	elapsed := time.Since(started)
	if elapsed < 4500*time.Millisecond || elapsed > 7*time.Second {
		t.Fatalf("idle timeout elapsed = %v, want ~5s", elapsed)
	}
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "hello") {
		t.Fatalf("idle timeout response = %d %q", response.Code, response.Body.String())
	}
	logs := waitForPersistedLogs(t, f, downstream.ID, 1)
	log := logs[0]
	if log.StatusClass != reqlog.StatusUpstreamError || log.ErrorCode != "stream_idle_timeout" || len(log.Attempts) != 1 || log.Attempts[0].Retried {
		t.Fatalf("idle timeout log = %+v", log)
	}
	qctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var failures int
	if err := f.store.Pool().QueryRow(qctx, `SELECT consecutive_failures FROM upstream_runtime WHERE upstream_id = $1`, members[0].ID).Scan(&failures); err != nil {
		t.Fatal(err)
	}
	if failures != 1 {
		t.Fatalf("idle timeout consecutive_failures = %d, want 1", failures)
	}
}

func TestRetryOnDecoupledFromCooldown(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
	}{
		{name: "429 committed but cooled", status: http.StatusTooManyRequests},
		{name: "5xx committed but failure counted", status: http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, 1)
			first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, `{"error":"native failure"}`)
			}))
			defer first.Close()
			var secondCalls atomic.Int32
			second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				secondCalls.Add(1)
				_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
			}))
			defer second.Close()
			_, members := f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
				MaxAttempts: 2, RetryOn: []domain.RetryCondition{domain.RetryTransport},
			}, draft("native-fail", first.URL, domain.OpenAIChat), draft("unused", second.URL, domain.OpenAIChat))

			response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
			if response.Code != tc.status || secondCalls.Load() != 0 {
				t.Fatalf("non-retryable status response = %d second=%d, want %d/0", response.Code, secondCalls.Load(), tc.status)
			}
			qctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			var failures int
			var cooling *time.Time
			if err := f.store.Pool().QueryRow(qctx, `SELECT consecutive_failures, cooling_until FROM upstream_runtime WHERE upstream_id = $1`, members[0].ID).Scan(&failures, &cooling); err != nil {
				t.Fatal(err)
			}
			if failures != 1 || cooling == nil || !cooling.After(time.Now()) {
				t.Fatalf("runtime failure/cooldown not recorded despite retry_on: failures=%d cooling=%v", failures, cooling)
			}
		})
	}
}

func TestHalfOpenSingleProbeFiftyConcurrent(t *testing.T) {
	f := newFixture(t, 1)
	var mode atomic.Int32
	var current, peak atomic.Int32
	arrived := make(chan struct{}, 64)
	probeRelease := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load() {
		case 0:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"error":"down"}`)
		case 1:
			c := current.Add(1)
			for {
				p := peak.Load()
				if c <= p || peak.CompareAndSwap(p, c) {
					break
				}
			}
			arrived <- struct{}{}
			select {
			case <-probeRelease:
			case <-time.After(5 * time.Second):
			case <-r.Context().Done():
			}
			current.Add(-1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
		}
	}))
	defer upstream.Close()
	_, members := f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
		MaxAttempts: 1, RetryOn: []domain.RetryCondition{domain.RetryStatus5xx},
	}, draft("half-open", upstream.URL, domain.OpenAIChat))
	upstreamID := members[0].ID

	// 1) 阈值 1：第一次 500 使上游进入冷却。
	initial := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if initial.Code != http.StatusServiceUnavailable {
		t.Fatalf("initial cooling request = %d %s", initial.Code, initial.Body.String())
	}
	qctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	var cooling *time.Time
	if err := f.store.Pool().QueryRow(qctx, `SELECT cooling_until FROM upstream_runtime WHERE upstream_id = $1`, upstreamID).Scan(&cooling); err != nil {
		cancel()
		t.Fatal(err)
	}
	if cooling == nil || !cooling.After(time.Now()) {
		cancel()
		t.Fatalf("upstream did not enter cooling: %v", cooling)
	}

	// 2) 将 cooling_until 改为过去时间、probe_until 清空，进入半开。
	if _, err := f.store.Pool().Exec(qctx, `UPDATE upstream_runtime SET cooling_until = now() - interval '1 second', probe_until = NULL WHERE upstream_id = $1`, upstreamID); err != nil {
		cancel()
		t.Fatal(err)
	}
	cancel()
	states, err := f.runtime.States(context.Background())
	if err != nil || !states[upstreamID].HalfOpen {
		t.Fatalf("expected half-open state before concurrent burst: halfOpen=%v err=%v", states[upstreamID].HalfOpen, err)
	}

	// 3) 上游恢复但探针响应被人为阻塞，同时发起 50 个并发请求。
	mode.Store(1)
	codes := make([]int, 50)
	start := make(chan struct{})
	var wg sync.WaitGroup
	var finished atomic.Int32
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, domain.OpenAIChat.Path(), strings.NewReader(`{"model":"public"}`))
			req.Header.Set("Authorization", "Bearer gateway-secret")
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			f.handler.ServeHTTP(rec, req)
			codes[idx] = rec.Code
			finished.Add(1)
		}(i)
	}
	close(start)
	select {
	case <-arrived:
	case <-time.After(3 * time.Second):
		close(probeRelease)
		t.Fatal("half-open probe never reached upstream")
	}

	deadline := time.Now().Add(3 * time.Second)
	for finished.Load() < 49 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := finished.Load(); got != 49 {
		close(probeRelease)
		wg.Wait()
		t.Fatalf("expected 49 non-probe requests to finish while probe blocked, got %d", got)
	}
	if got := peak.Load(); got != 1 {
		close(probeRelease)
		wg.Wait()
		t.Fatalf("peak concurrent requests reaching half-open upstream = %d, want 1", got)
	}
	close(probeRelease)
	doneCh := make(chan struct{})
	go func() { wg.Wait(); close(doneCh) }()
	select {
	case <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("concurrent burst did not finish after releasing probe")
	}

	okCount, rejectCount := 0, 0
	for _, code := range codes {
		switch code {
		case http.StatusOK:
			okCount++
		case http.StatusServiceUnavailable:
			rejectCount++
		}
	}
	if okCount != 1 || rejectCount != 49 || peak.Load() != 1 {
		t.Fatalf("burst result codes: ok=%d unavailable=%d peak=%d codes=%v", okCount, rejectCount, peak.Load(), codes)
	}

	// 4) 探针成功后冷却清空、半开标记复位，后续请求全部放行。
	mode.Store(2)
	follow := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if follow.Code != http.StatusOK {
		t.Fatalf("post-probe request = %d %s", follow.Code, follow.Body.String())
	}
	afterStates, err := f.runtime.States(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	st := afterStates[upstreamID]
	if st.CoolingUntil != nil || st.ProbeUntil != nil || st.HalfOpen || st.ConsecutiveFailures != 0 {
		t.Fatalf("post-probe runtime not recovered: %+v", st)
	}
	qctx2, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel2()
	var dbCooling, dbProbe *time.Time
	if err := f.store.Pool().QueryRow(qctx2, `SELECT cooling_until, probe_until FROM upstream_runtime WHERE upstream_id = $1`, upstreamID).Scan(&dbCooling, &dbProbe); err != nil {
		t.Fatal(err)
	}
	if dbCooling != nil || dbProbe != nil {
		t.Fatalf("db probe/cooling columns not cleared: cooling=%v probe=%v", dbCooling, dbProbe)
	}
}

func TestUpdatePolicyImmediateForwarding(t *testing.T) {
	f := newFixture(t, 3)
	var aCalls, bCalls atomic.Int32
	serverA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		aCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"from-a","usage":{"prompt_tokens":3,"completion_tokens":1}}`)
	}))
	defer serverA.Close()
	serverB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"from-b","usage":{"prompt_tokens":3,"completion_tokens":1}}`)
	}))
	defer serverB.Close()
	_, membersA := f.route(t, draft("up-a", serverA.URL, domain.OpenAIChat))
	policyID := mustRoutePolicyID(t, f.store, "public")

	first := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), "from-a") || aCalls.Load() != 1 || bCalls.Load() != 0 {
		t.Fatalf("initial routing = %d %s a=%d b=%d", first.Code, first.Body.String(), aCalls.Load(), bCalls.Load())
	}

	upB, err := f.store.CreateUpstream(context.Background(), draft("up-b", serverB.URL, domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.UpdatePolicy(context.Background(), policyID, domain.PolicyInput{
		Name: "internal", Enabled: true, Mode: domain.OrderFailover,
		Upstreams: []domain.PolicyUpstreamBindingInput{{UpstreamID: upB.ID, Enabled: true}},
	}); err != nil {
		t.Fatal(err)
	}

	second := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if second.Code != http.StatusOK || !strings.Contains(second.Body.String(), "from-b") || aCalls.Load() != 1 || bCalls.Load() != 1 {
		t.Fatalf("post-update routing did not apply immediately = %d %s a=%d b=%d (old=%s)", second.Code, second.Body.String(), aCalls.Load(), bCalls.Load(), membersA[0].Name)
	}
}

func TestRateLimitDownstream(t *testing.T) {
	t.Run("RPM limit rejects before cursor and logs rejected", func(t *testing.T) {
		f := newFixture(t, 3)
		writer := attachPersistentLogs(t, f)
		limiter := ratelimit.New(testenv.RedisRequired(t))
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
		}))
		defer upstream.Close()
		_, _ = f.routeWithPolicy(t, domain.OrderRoundRobin, nil, draft("rr-member", upstream.URL, domain.OpenAIChat))
		policyID := mustRoutePolicyID(t, f.store, "public")
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		downstream, err := f.store.CreateDownstreamWithLimits(ctx, domain.DownstreamInput{
			Name: "rl-rpm", Enabled: true, PolicyID: policyID, RPM: 2,
		})
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		f.handler = (&Server{Store: f.store, Runtime: f.runtime, Client: proxy.NewClient(2 * time.Second), Settings: f.settingsService, Logs: writer, RateLimiter: limiter}).Handler()

		for i := 1; i <= 3; i++ {
			response := f.call(t, domain.OpenAIChat.Path(), `{"model":"rl-rpm"}`)
			if i <= 2 {
				if response.Code != http.StatusOK {
					t.Fatalf("request %d = %d %s, want 200", i, response.Code, response.Body.String())
				}
				continue
			}
			if response.Code != http.StatusTooManyRequests || !strings.Contains(response.Body.String(), "rate_limit_exceeded") {
				t.Fatalf("3rd request = %d %s, want 429 rate_limit_exceeded", response.Code, response.Body.String())
			}
			retryAfter, convErr := strconv.Atoi(response.Header().Get("Retry-After"))
			if convErr != nil || retryAfter < 1 {
				t.Fatalf("Retry-After header = %q", response.Header().Get("Retry-After"))
			}
			if response.Header().Get("X-RateLimit-Limit") != "2" || response.Header().Get("X-RateLimit-Remaining") != "0" {
				t.Fatalf("rate limit headers = %v", response.Header())
			}
		}

		logs := waitForPersistedLogs(t, f, downstream.ID, 3)
		var rejected *reqlog.RequestLog
		for i := range logs {
			if logs[i].Status == http.StatusTooManyRequests {
				rejected = &logs[i]
				break
			}
		}
		if rejected == nil || rejected.StatusClass != reqlog.StatusRejected || rejected.ErrorCode != "rate_limit_exceeded" || len(rejected.Attempts) != 0 || rejected.Attempts == nil {
			t.Fatalf("rate limited log = %+v", rejected)
		}
		qctx, qcancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer qcancel()
		var dbAttempts int
		var dbStatusClass string
		if err := f.store.Pool().QueryRow(qctx, `SELECT attempts, status_class FROM request_logs WHERE id = $1`, rejected.RequestID).Scan(&dbAttempts, &dbStatusClass); err != nil {
			t.Fatal(err)
		}
		if dbAttempts != 0 || dbStatusClass != "rejected" {
			t.Fatalf("db rate limited row attempts/status_class = %d/%s", dbAttempts, dbStatusClass)
		}
		offset, err := f.store.CurrentOffset(qctx, policyID, domain.OpenAIChat)
		if err != nil || offset != 2 {
			t.Fatalf("rate limited request advanced cursor: offset=%d err=%v want 2", offset, err)
		}
	})

	t.Run("max concurrency limit releases slot", func(t *testing.T) {
		f := newFixture(t, 3)
		limiter := ratelimit.New(nil)
		var calls atomic.Int32
		entered := make(chan struct{}, 1)
		releaseFirst := make(chan struct{})
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if n == 1 {
				entered <- struct{}{}
				select {
				case <-releaseFirst:
				case <-r.Context().Done():
					return
				case <-time.After(5 * time.Second):
				}
			}
			_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
		}))
		defer upstream.Close()
		_, _ = f.route(t, draft("conc-member", upstream.URL, domain.OpenAIChat))
		policyID := mustRoutePolicyID(t, f.store, "public")
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		downstream, err := f.store.CreateDownstreamWithLimits(ctx, domain.DownstreamInput{
			Name: "rl-conc", Enabled: true, PolicyID: policyID, MaxConcurrency: 1,
		})
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		f.handler = (&Server{Store: f.store, Runtime: f.runtime, Client: proxy.NewClient(2 * time.Second), Settings: f.settingsService, RateLimiter: limiter}).Handler()

		firstCode := make(chan int, 1)
		go func() {
			req := httptest.NewRequest(http.MethodPost, domain.OpenAIChat.Path(), strings.NewReader(`{"model":"rl-conc"}`))
			req.Header.Set("Authorization", "Bearer gateway-secret")
			rec := httptest.NewRecorder()
			f.handler.ServeHTTP(rec, req)
			firstCode <- rec.Code
		}()
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			close(releaseFirst)
			t.Fatal("first request did not reach upstream")
		}

		second := f.call(t, domain.OpenAIChat.Path(), `{"model":"rl-conc"}`)
		if second.Code != http.StatusTooManyRequests || !strings.Contains(second.Body.String(), "rate_limit_exceeded") || second.Header().Get("Retry-After") == "" {
			close(releaseFirst)
			t.Fatalf("concurrent second request = %d %s headers=%v", second.Code, second.Body.String(), second.Header())
		}
		if calls.Load() != 1 {
			close(releaseFirst)
			t.Fatalf("rate limited request reached upstream: calls=%d", calls.Load())
		}
		close(releaseFirst)
		select {
		case code := <-firstCode:
			if code != http.StatusOK {
				t.Fatalf("first concurrent request = %d, want 200", code)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("first request did not complete after release")
		}

		third := f.call(t, domain.OpenAIChat.Path(), `{"model":"rl-conc"}`)
		if third.Code != http.StatusOK {
			t.Fatalf("request after release = %d %s, want 200 (downstream %s)", third.Code, third.Body.String(), downstream.ID)
		}
	})
}

func TestRetryBackoffMS(t *testing.T) {
	f := newFixture(t, 10)
	var tA, tB atomic.Int64
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tA.Store(time.Now().UnixNano())
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer first.Close()
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tB.Store(time.Now().UnixNano())
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer second.Close()
	f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
		MaxAttempts: 2, RetryOn: []domain.RetryCondition{domain.RetryStatus5xx}, RetryBackoffMS: 50,
	}, draft("backoff-a", first.URL, domain.OpenAIChat), draft("backoff-b", second.URL, domain.OpenAIChat))

	response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("backoff failover response = %d %s", response.Code, response.Body.String())
	}
	gap := time.Duration(tB.Load() - tA.Load())
	if tA.Load() == 0 || tB.Load() == 0 || gap < 45*time.Millisecond {
		t.Fatalf("attempt interval = %v, want >= 45ms for RetryBackoffMS=50", gap)
	}
}
