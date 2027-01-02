package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/proxy"
	"github.com/aceaura/model-surge-relay/backend/reqlog"
	"github.com/aceaura/model-surge-relay/backend/trace"
)

type requestLogCapture struct {
	mu   sync.Mutex
	logs []reqlog.RequestLog
}

func (c *requestLogCapture) Enqueue(log reqlog.RequestLog) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.logs = append(c.logs, log)
	return true
}

func (c *requestLogCapture) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.logs)
}

func (c *requestLogCapture) snapshot() []reqlog.RequestLog {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]reqlog.RequestLog, len(c.logs))
	copy(out, c.logs)
	return out
}

func captureRequestLogs(f *fixture) *requestLogCapture {
	capture := &requestLogCapture{}
	f.handler = (&Server{Store: f.store, Runtime: f.runtime, Client: proxy.NewClient(time.Second), Settings: f.settingsService, Logs: capture}).Handler()
	return capture
}

func decodeRequestTrace(t *testing.T, log reqlog.RequestLog) trace.Trace {
	t.Helper()
	var result trace.Trace
	if err := json.Unmarshal(log.Trace, &result); err != nil {
		t.Fatalf("decode request trace: %v", err)
	}
	return result
}

func TestGatewayAuthenticationRejectionWritesSecretFreeRequestLog(t *testing.T) {
	capture := &requestLogCapture{}
	st := newTestStore(t)
	handler := (&Server{Settings: testSettings(t, st, "configured-secret"), Logs: capture}).Handler()
	request := httptest.NewRequest(http.MethodPost, domain.OpenAIChat.Path(), strings.NewReader(`{"model":"private-model"}`))
	request.Header.Set("Authorization", "Bearer presented-secret")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized || capture.count() != 1 {
		t.Fatalf("response/logs = %d %+v", response.Code, capture.snapshot())
	}
	log := capture.snapshot()[0]
	decoded := decodeRequestTrace(t, log)
	if log.Source != "gateway" || log.Status != http.StatusUnauthorized || log.StatusClass != reqlog.StatusRejected ||
		decoded.Terminal.Reason != trace.TerminalRejected || len(log.Attempts) != 0 || log.RequestBody != nil {
		t.Fatalf("authentication request log = %+v, terminal=%+v", log, decoded.Terminal)
	}
	raw, err := json.Marshal(log)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "presented-secret") || strings.Contains(string(raw), "configured-secret") || strings.Contains(string(raw), "private-model") {
		t.Fatalf("authentication log contains secret or unverified model: %s", raw)
	}
}

func TestRequestLogsCoverRoutingOutcomes(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		f := newFixture(t, 3)
		capture := captureRequestLogs(f)
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
		}))
		defer upstream.Close()
		f.route(t, draft("member", upstream.URL, domain.OpenAIChat))
		response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
		if response.Code != http.StatusOK || capture.count() != 1 {
			t.Fatalf("response/logs = %d %+v", response.Code, capture.snapshot())
		}
		log := capture.snapshot()[0]
		decoded := decodeRequestTrace(t, log)
		if log.StatusClass != reqlog.StatusSuccess || decoded.Terminal.Reason != trace.TerminalCompleted ||
			len(log.Attempts) != 1 || log.InputTokens != 11 || log.OutputTokens != 5 || log.CacheReadTokens != 2 {
			t.Fatalf("success log = %+v, terminal=%+v", log, decoded.Terminal)
		}
		attempt := log.Attempts[0]
		if attempt.InputTokens != 11 || attempt.OutputTokens != 5 || attempt.CacheReadTokens != 2 {
			t.Fatalf("success attempt usage = %+v", attempt)
		}
	})

	t.Run("retry then success", func(t *testing.T) {
		f := newFixture(t, 3)
		capture := captureRequestLogs(f)
		first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusTooManyRequests) }))
		defer first.Close()
		second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
		}))
		defer second.Close()
		f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{MaxAttempts: 2, RetryOn: []domain.RetryCondition{domain.RetryStatus429}},
			draft("first", first.URL, domain.OpenAIChat), draft("second", second.URL, domain.OpenAIChat))
		response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
		if response.Code != http.StatusOK || capture.count() != 1 {
			t.Fatalf("response/logs = %d %+v", response.Code, capture.snapshot())
		}
		log := capture.snapshot()[0]
		decoded := decodeRequestTrace(t, log)
		if len(log.Attempts) != 2 || !log.Attempts[0].Retried || log.Attempts[0].RetryReason != "status_429" ||
			len(decoded.Attempts) != 2 || decoded.Terminal.Reason != trace.TerminalCompleted {
			t.Fatalf("retry log = %+v, trace=%+v", log, decoded)
		}
		failedAttempt, successfulAttempt := log.Attempts[0], log.Attempts[1]
		if failedAttempt.InputTokens != 0 || failedAttempt.OutputTokens != 0 || failedAttempt.CacheReadTokens != 0 ||
			successfulAttempt.InputTokens != 11 || successfulAttempt.OutputTokens != 5 || successfulAttempt.CacheReadTokens != 2 {
			t.Fatalf("retry attempt usage = first %+v, second %+v", failedAttempt, successfulAttempt)
		}
	})

	t.Run("all attempts fail", func(t *testing.T) {
		f := newFixture(t, 10)
		capture := captureRequestLogs(f)
		var calls atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer upstream.Close()
		f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{MaxAttempts: 2, RetryOn: []domain.RetryCondition{domain.RetryStatus5xx}},
			draft("first", upstream.URL, domain.OpenAIChat), draft("second", upstream.URL, domain.OpenAIChat))
		response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
		if response.Code != http.StatusServiceUnavailable || calls.Load() != 2 || capture.count() != 1 {
			t.Fatalf("response/calls/logs = %d %d %+v", response.Code, calls.Load(), capture.snapshot())
		}
		log := capture.snapshot()[0]
		decoded := decodeRequestTrace(t, log)
		if log.StatusClass != reqlog.StatusUpstreamError || len(log.Attempts) != 2 || decoded.Terminal.Reason != trace.TerminalMaxAttempts {
			t.Fatalf("failed log = %+v, terminal=%+v", log, decoded.Terminal)
		}
	})

	t.Run("downstream disabled", func(t *testing.T) {
		f := newFixture(t, 3)
		capture := captureRequestLogs(f)
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		defer upstream.Close()
		downstream, _ := f.route(t, draft("member", upstream.URL, domain.OpenAIChat))
		if _, err := f.store.UpdateDownstream(context.Background(), downstream.ID, downstream.Name, downstream.Note, false, downstream.PolicyID); err != nil {
			t.Fatal(err)
		}
		response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
		if response.Code != http.StatusForbidden || capture.count() != 1 {
			t.Fatalf("response/logs = %d %+v", response.Code, capture.snapshot())
		}
		log := capture.snapshot()[0]
		decoded := decodeRequestTrace(t, log)
		if log.StatusClass != reqlog.StatusRejected || decoded.Terminal.Reason != trace.TerminalRejected || len(log.Attempts) != 0 {
			t.Fatalf("disabled log = %+v, terminal=%+v", log, decoded.Terminal)
		}
	})

	t.Run("client canceled", func(t *testing.T) {
		f := newFixture(t, 3)
		capture := captureRequestLogs(f)
		started := make(chan struct{})
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			close(started)
			<-r.Context().Done()
		}))
		defer upstream.Close()
		f.route(t, draft("member", upstream.URL, domain.OpenAIChat))
		gatewayServer := httptest.NewServer(f.handler)
		defer gatewayServer.Close()
		ctx, cancel := context.WithCancel(context.Background())
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, gatewayServer.URL+domain.OpenAIChat.Path(), strings.NewReader(`{"model":"public","stream":true}`))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer gateway-secret")
		response, err := gatewayServer.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		<-started
		cancel()
		_ = response.Body.Close()
		deadline := time.Now().Add(2 * time.Second)
		for capture.count() == 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if capture.count() != 1 {
			t.Fatalf("cancellation logs = %+v", capture.snapshot())
		}
		log := capture.snapshot()[0]
		decoded := decodeRequestTrace(t, log)
		if log.Status != 0 || log.StatusClass != reqlog.StatusCanceled || decoded.Terminal.Reason != trace.TerminalClientCanceled {
			t.Fatalf("cancellation log = %+v, terminal=%+v", log, decoded.Terminal)
		}
	})
}

func TestExternalRequestCannotSpoofChatSourceAndCaptureAlwaysRedacted(t *testing.T) {
	f := newFixture(t, 3)
	capture := captureRequestLogs(f)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer upstream.Close()
	f.route(t, draft("member", upstream.URL, domain.OpenAIChat))
	request := httptest.NewRequest(http.MethodPost, domain.OpenAIChat.Path(), strings.NewReader(`{"model":"public","messages":[{"role":"user","content":"private-body"}]}`))
	request.Header.Set("Authorization", "Bearer gateway-secret")
	request.Header.Set("X-Source", "chat")
	request.Header.Set("X-Relay-Source", "chat")
	response := httptest.NewRecorder()
	f.handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || capture.count() != 1 {
		t.Fatalf("response/logs = %d %+v", response.Code, capture.snapshot())
	}
	log := capture.snapshot()[0]
	// 采集对齐 Upstream 常开：摘要恒存在，但必须脱敏限长。
	if log.Source != "gateway" || log.RequestBody == nil || log.ResponseBody == "" {
		t.Fatalf("source/always-on capture = %+v", log)
	}
	raw, err := json.Marshal(log)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "private-body") {
		t.Fatalf("always-on capture leaked body: %s", raw)
	}
}
