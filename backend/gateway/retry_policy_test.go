package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/trace"
)

func boolPointer(value bool) *bool { return &value }

func statusServer(status int, headers map[string]string, hits *atomic.Int64, hitTimes []atomic.Int64, index int) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits != nil {
			hits.Add(1)
		}
		if hitTimes != nil {
			hitTimes[index].Store(time.Now().UnixNano())
		}
		for k, v := range headers {
			w.Header().Set(k, v)
		}
		if status >= 200 && status < 300 {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"error":{"message":"injected"}}`)
	}))
}

func TestRetryPolicyPerConditionMaxRetriesOnlyTightens(t *testing.T) {
	f := newFixture(t, 10)
	attachPersistentLogs(t, f)
	var h1, h2, h3, h4 atomic.Int64
	s1 := statusServer(429, nil, &h1, nil, 0)
	defer s1.Close()
	s2 := statusServer(429, nil, &h2, nil, 0)
	defer s2.Close()
	s3 := statusServer(429, nil, &h3, nil, 0)
	defer s3.Close()
	s4 := statusServer(200, nil, &h4, nil, 0)
	defer s4.Close()

	downstreamRL, _ := f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
		MaxAttempts: 10,
		RetryOn:     []domain.RetryCondition{domain.RetryStatus429},
		RetryPolicy: &domain.RetryPolicyConfig{
			PerConditionMaxRetries: map[string]int{domain.RetryCategoryRateLimit: 1},
		},
	}, draft("rl-a", s1.URL, domain.OpenAIChat), draft("rl-b", s2.URL, domain.OpenAIChat),
		draft("rl-c", s3.URL, domain.OpenAIChat), draft("rl-d", s4.URL, domain.OpenAIChat))

	resp := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if resp.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (stopped by per-condition retry cap): %s", resp.Code, resp.Body.String())
	}
	if h1.Load() != 1 || h2.Load() != 1 || h3.Load() != 0 || h4.Load() != 0 {
		t.Fatalf("hits = [%d %d %d %d], want [1 1 0 0]: rate_limit=1 allows exactly one 429 retry despite max_attempts=10", h1.Load(), h2.Load(), h3.Load(), h4.Load())
	}

	var a1, a2 atomic.Int64
	auth1 := statusServer(401, nil, &a1, nil, 0)
	defer auth1.Close()
	ok2 := statusServer(200, nil, &a2, nil, 0)
	defer ok2.Close()
	fAuth := newFixture(t, 10)
	fAuth.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
		MaxAttempts: 2,
		RetryOn:     []domain.RetryCondition{domain.RetryStatus401},
		RetryPolicy: &domain.RetryPolicyConfig{
			PerConditionMaxRetries: map[string]int{domain.RetryCategoryAuth: 0},
		},
	}, draft("auth-a", auth1.URL, domain.OpenAIChat), draft("auth-b", ok2.URL, domain.OpenAIChat))

	resp = fAuth.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if resp.Code != http.StatusServiceUnavailable || a1.Load() != 1 || a2.Load() != 0 {
		t.Fatalf("auth=0 must forbid 401 retry even when retry_on includes status_401: code=%d hits=[%d %d]", resp.Code, a1.Load(), a2.Load())
	}

	logs := waitForPersistedLogs(t, f, downstreamRL.ID, 1)
	attempts := logs[0].Attempts
	if len(attempts) != 2 || !attempts[0].Retried || attempts[0].RetryReason != "status_429" ||
		attempts[1].Retried || attempts[1].RetryReason != trace.RetryReasonConditionMaxRetry {
		t.Fatalf("persisted attempt retry reasons = %+v, want [status_429 retried, condition_max_retries not retried]", attempts)
	}
	var decoded trace.Trace
	if err := json.Unmarshal(logs[0].Trace, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Terminal.Reason != trace.TerminalMaxAttempts || len(decoded.Attempts) != 2 ||
		decoded.Attempts[1].Outcome == nil ||
		decoded.Attempts[1].Outcome.Retry.Reason != trace.RetryReasonConditionMaxRetry {
		t.Fatalf("trace terminal/last retry reason mismatch: terminal=%+v attempts=%d", decoded.Terminal, len(decoded.Attempts))
	}
	var dbRetried bool
	var dbReason *string
	if err := f.store.Pool().QueryRow(context.Background(),
		`SELECT retried, retry_reason FROM request_attempts WHERE request_id = $1 ORDER BY seq DESC LIMIT 1`,
		logs[0].RequestID).Scan(&dbRetried, &dbReason); err != nil {
		t.Fatal(err)
	}
	if dbRetried || dbReason == nil || *dbReason != trace.RetryReasonConditionMaxRetry {
		t.Fatalf("request_attempts last row retried=%v reason=%v, want condition_max_retries", dbRetried, dbReason)
	}

	// retry_on remains the outer gate: 429 not in retry_on is committed and passed
	// through directly (client sees 429, next upstream untouched), never retried.
	var c1, c2 atomic.Int64
	rlOnly1 := statusServer(429, nil, &c1, nil, 0)
	defer rlOnly1.Close()
	rlOnly2 := statusServer(200, nil, &c2, nil, 0)
	defer rlOnly2.Close()
	fGate := newFixture(t, 10)
	fGate.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
		MaxAttempts: 2,
		RetryOn:     []domain.RetryCondition{domain.RetryStatus5xx},
		RetryPolicy: &domain.RetryPolicyConfig{
			PerConditionMaxRetries: map[string]int{domain.RetryCategoryRateLimit: 5},
		},
	}, draft("gate-a", rlOnly1.URL, domain.OpenAIChat), draft("gate-b", rlOnly2.URL, domain.OpenAIChat))
	resp = fGate.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if resp.Code != http.StatusTooManyRequests || c1.Load() != 1 || c2.Load() != 0 {
		t.Fatalf("condition limit must not bypass retry_on: code=%d (want 429 passthrough) hits=[%d %d]", resp.Code, c1.Load(), c2.Load())
	}
}

func TestRetryPolicyAuthZeroBackoffAndRetryAfterBudget(t *testing.T) {
	f := newFixture(t, 10)
	times := make([]atomic.Int64, 2)
	authSrv := statusServer(401, map[string]string{"Retry-After": "5"}, nil, times, 0)
	defer authSrv.Close()
	okSrv := statusServer(200, nil, nil, times, 1)
	defer okSrv.Close()

	fAuth := newFixture(t, 10)
	fAuth.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
		MaxAttempts: 2,
		RetryOn:     []domain.RetryCondition{domain.RetryStatus401},
		RetryPolicy: &domain.RetryPolicyConfig{RespectRetryAfter: boolPointer(true), MaxWaitMS: 10000},
	}, draft("zero-a", authSrv.URL, domain.OpenAIChat), draft("zero-b", okSrv.URL, domain.OpenAIChat))

	resp := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	gap := time.Duration(times[1].Load() - times[0].Load())
	if resp.Code != http.StatusOK || gap <= 0 || gap > 800*time.Millisecond {
		t.Fatalf("401 with Retry-After must switch with zero backoff: code=%d gap=%v", resp.Code, gap)
	}

	// Short Retry-After (1s) within max_wait_ms is respected; long Retry-After (30s)
	// above max_wait_ms triggers immediate switch instead of sleeping.
	for _, tc := range []struct {
		name        string
		retryAfter  string
		maxWaitMS   int
		minGap, max time.Duration
	}{
		{"short_retry_after_respected", "1", 5000, 850 * time.Millisecond, 4 * time.Second},
		{"long_retry_after_switches_immediately", "30", 1000, 1, 700 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pairTimes := make([]atomic.Int64, 2)
			first := statusServer(429, map[string]string{"Retry-After": tc.retryAfter}, nil, pairTimes, 0)
			defer first.Close()
			second := statusServer(200, nil, nil, pairTimes, 1)
			defer second.Close()

			f2 := newFixture(t, 10)
			f2.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
				MaxAttempts: 2,
				RetryOn:     []domain.RetryCondition{domain.RetryStatus429},
				RetryPolicy: &domain.RetryPolicyConfig{RespectRetryAfter: boolPointer(true), MaxWaitMS: tc.maxWaitMS},
			}, draft("ra-a", first.URL, domain.OpenAIChat), draft("ra-b", second.URL, domain.OpenAIChat))
			r := f2.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
			g := time.Duration(pairTimes[1].Load() - pairTimes[0].Load())
			if r.Code != http.StatusOK || g < tc.minGap || g > tc.max {
				t.Fatalf("gap = %v, want within [%v, %v] (code=%d)", g, tc.minGap, tc.max, r.Code)
			}
		})
	}
}

func TestRetryPolicyExponentialBackoffAndCancelableWait(t *testing.T) {
	f := newFixture(t, 10)
	times := make([]atomic.Int64, 3)
	s1 := statusServer(500, nil, nil, times, 0)
	defer s1.Close()
	s2 := statusServer(500, nil, nil, times, 1)
	defer s2.Close()
	s3 := statusServer(200, nil, nil, times, 2)
	defer s3.Close()

	f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
		MaxAttempts: 3,
		RetryOn:     []domain.RetryCondition{domain.RetryStatus5xx},
		RetryPolicy: &domain.RetryPolicyConfig{
			RespectRetryAfter: boolPointer(false),
			MaxWaitMS:         5000,
			Backoff:           &domain.RetryBackoffConfig{InitialMS: 80, MaxMS: 1000, Multiplier: 2, JitterRatio: 0},
		},
	}, draft("exp-a", s1.URL, domain.OpenAIChat), draft("exp-b", s2.URL, domain.OpenAIChat), draft("exp-c", s3.URL, domain.OpenAIChat))

	resp := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	gap1 := time.Duration(times[1].Load() - times[0].Load())
	gap2 := time.Duration(times[2].Load() - times[1].Load())
	if resp.Code != http.StatusOK || gap1 < 70*time.Millisecond || gap2 < 145*time.Millisecond {
		t.Fatalf("exponential intervals = [%v, %v], want >= [70ms, 145ms] (code=%d)", gap1, gap2, resp.Code)
	}

	// Cancel during a long retry_policy backoff wait: handler must return promptly
	// and never contact the next upstream.
	var slowHits, nextHits atomic.Int64
	slow := statusServer(500, nil, &slowHits, nil, 0)
	defer slow.Close()
	next := statusServer(200, nil, &nextHits, nil, 0)
	defer next.Close()
	fCancel := newFixture(t, 10)
	fCancel.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
		MaxAttempts: 2,
		RetryOn:     []domain.RetryCondition{domain.RetryStatus5xx},
		RetryPolicy: &domain.RetryPolicyConfig{
			MaxWaitMS: 60000,
			Backoff:   &domain.RetryBackoffConfig{InitialMS: 10000, MaxMS: 10000, Multiplier: 1},
		},
	}, draft("cancel-a", slow.URL, domain.OpenAIChat), draft("cancel-b", next.URL, domain.OpenAIChat))

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, domain.OpenAIChat.Path(), strings.NewReader(`{"model":"public"}`)).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer gateway-secret")
	req.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fCancel.handler.ServeHTTP(recorder, req)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for slowHits.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not return within 2s after cancel during retry_policy backoff")
	}
	time.Sleep(50 * time.Millisecond)
	if nextHits.Load() != 0 {
		t.Fatalf("canceled request must not attempt next upstream, got %d hits", nextHits.Load())
	}
}
