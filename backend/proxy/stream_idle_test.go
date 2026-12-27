package proxy

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/protocol"
)

func TestStreamTerminatorCompletionKinds(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		switch r.Header.Get("X-Test-Case") {
		case "complete":
			_, _ = io.WriteString(w, "data: {\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n")
			flusher.Flush()
		case "partial":
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")
			flusher.Flush()
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		}
	}))
	defer upstream.Close()

	for _, tc := range []struct {
		mode     string
		wantDone bool
		wantKind string
		wantErr  bool
	}{
		{mode: "complete", wantDone: true, wantKind: "", wantErr: false},
		{mode: "partial", wantDone: false, wantKind: FailureResponseInterrupted, wantErr: true},
	} {
		req := inbound(`{"model":"public","stream":true}`)
		req.Header.Set("X-Test-Case", tc.mode)
		result := (Attempt{Client: upstream.Client(), Adapter: protocol.For(domain.OpenAIChat)}).Execute(
			context.Background(), httptest.NewRecorder(), req, testUpstream(upstream.URL), []byte(`{"model":"public","stream":true}`), true)
		if result.Complete != tc.wantDone || result.FailureKind != tc.wantKind || (result.Err != nil) != tc.wantErr || !result.Committed {
			t.Fatalf("case %s result = %+v", tc.mode, result)
		}
		if result.Metrics.RawBytes <= 0 || result.Metrics.ResponseBytes <= 0 {
			t.Fatalf("case %s metrics = %+v", tc.mode, result.Metrics)
		}
	}

	// Non-EOF read error on a non-stream response is also response_interrupted.
	attempt := Attempt{
		Client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       &chunkBody{chunks: []string{`{"partial":`}, err: io.ErrUnexpectedEOF},
			}, nil
		})},
		Adapter: protocol.For(domain.OpenAIChat),
	}
	raw := `{"model":"public"}`
	res := attempt.Execute(context.Background(), httptest.NewRecorder(), inbound(raw), testUpstream("http://upstream.test"), []byte(raw), false)
	if res.Complete || res.FailureKind != FailureResponseInterrupted || res.Err == nil || res.Metrics.RawBytes != int64(len(raw)) {
		t.Fatalf("non-stream interrupted result = %+v", res)
	}
}

func TestStreamIdleTimeoutCutsHungUpstream(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-time.After(3 * time.Second):
		case <-r.Context().Done():
		}
	}))
	defer upstream.Close()

	raw := `{"model":"public","stream":true}`
	start := time.Now()
	result := (Attempt{
		Client:            upstream.Client(),
		Adapter:           protocol.For(domain.OpenAIChat),
		StreamIdleTimeout: func() time.Duration { return 50 * time.Millisecond },
	}).Execute(context.Background(), httptest.NewRecorder(), inbound(raw), testUpstream(upstream.URL), []byte(raw), true)
	elapsed := time.Since(start)
	if elapsed > 500*time.Millisecond {
		t.Fatalf("idle timeout took %v, want <500ms", elapsed)
	}
	if result.Complete || result.FailureKind != FailureStreamIdleTimeout || result.Err == nil || !result.Committed || !errors.Is(result.Err, errStreamIdleTimeout) {
		t.Fatalf("idle timeout result = %+v", result)
	}
	if result.Metrics.ResponseBytes <= 0 || result.Metrics.RawBytes <= 0 {
		t.Fatalf("idle timeout metrics = %+v", result.Metrics)
	}
}

func TestStreamIdleTimeoutNilAllowsSlowStream(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		_, _ = io.WriteString(w, "data: first\n\n")
		flusher.Flush()
		time.Sleep(120 * time.Millisecond)
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer upstream.Close()

	raw := `{"model":"public","stream":true}`
	result := (Attempt{Client: upstream.Client(), Adapter: protocol.For(domain.OpenAIChat)}).Execute(
		context.Background(), httptest.NewRecorder(), inbound(raw), testUpstream(upstream.URL), []byte(raw), true)
	if !result.Complete || result.FailureKind != "" || result.Err != nil {
		t.Fatalf("slow stream with nil idle timeout = %+v", result)
	}
}

func TestStreamClientCancelMidBody(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-time.After(3 * time.Second):
		case <-r.Context().Done():
		}
	}))
	defer upstream.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		time.Sleep(40 * time.Millisecond)
		cancel()
	}()
	raw := `{"model":"public","stream":true}`
	result := (Attempt{Client: upstream.Client(), Adapter: protocol.For(domain.OpenAIChat)}).Execute(
		ctx, httptest.NewRecorder(), inbound(raw), testUpstream(upstream.URL), []byte(raw), true)
	if result.Complete || result.FailureKind != FailureClientCanceled || result.Err == nil || !result.Committed {
		t.Fatalf("mid-body cancel result = %+v", result)
	}
}

func TestStreamIdleTimeoutPumpDoesNotLeakGoroutines(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: ping\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-time.After(5 * time.Second):
		case <-r.Context().Done():
		}
	}))
	defer upstream.Close()

	runOnce := func() {
		raw := `{"model":"public","stream":true}`
		res := (Attempt{
			Client:            NewClient(2 * time.Second),
			Adapter:           protocol.For(domain.OpenAIChat),
			StreamIdleTimeout: func() time.Duration { return 20 * time.Millisecond },
		}).Execute(context.Background(), &discardResponseWriter{header: make(http.Header)}, inbound(raw), testUpstream(upstream.URL), []byte(raw), true)
		if res.FailureKind != FailureStreamIdleTimeout {
			t.Fatalf("expected idle timeout, got %+v", res)
		}
	}

	for i := 0; i < 3; i++ {
		runOnce()
	}
	time.Sleep(50 * time.Millisecond)
	baseline := runtime.NumGoroutine()
	for i := 0; i < 20; i++ {
		runOnce()
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		current := runtime.NumGoroutine()
		if current <= baseline+4 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("goroutines leaked after idle timeouts: baseline=%d current=%d", baseline, current)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

type discardResponseWriter struct {
	header http.Header
	buf    strings.Builder
}

func (w *discardResponseWriter) Header() http.Header { return w.header }
func (w *discardResponseWriter) WriteHeader(int)     {}
func (w *discardResponseWriter) Write(p []byte) (int, error) {
	return w.buf.Write(p)
}
func (w *discardResponseWriter) Flush() {}
