package gateway

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/proxy"
	"github.com/aceaura/model-surge-relay/backend/reqlog"
)

type captureLogSink struct {
	mu   int
	last reqlog.RequestLog
}

func (s *captureLogSink) Enqueue(row reqlog.RequestLog) bool {
	s.last = row
	return true
}

type failingWriteResponseWriter struct {
	header http.Header
	status int
}

func (w *failingWriteResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}
func (w *failingWriteResponseWriter) WriteHeader(code int) { w.status = code }
func (w *failingWriteResponseWriter) Flush()               {}
func (w *failingWriteResponseWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	return 0, errors.New("broken pipe")
}

func TestClientWriteFailureLoggedAsCanceledNotSuccessOrCompleted(t *testing.T) {
	f := newFixture(t, 3)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\ndata: [DONE]\n\n")
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		time.Sleep(20 * time.Millisecond)
	}))
	defer upstream.Close()
	f.route(t, draft("cw-up", upstream.URL, domain.OpenAIChat))

	sink := &captureLogSink{}
	srv := &Server{Store: f.store, Runtime: f.runtime, Client: proxy.NewClient(2 * time.Second),
		Settings: f.settingsService, Logs: sink}
	body := []byte(`{"model":"public","stream":true}`)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer gateway-secret")

	srv.Handler().ServeHTTP(&failingWriteResponseWriter{}, req)

	if sink.last.RequestID == "" {
		t.Fatal("expected request log enqueued")
	}
	if sink.last.StatusClass != reqlog.StatusCanceled {
		t.Fatalf("client write failure must be logged as canceled, got Status=%d StatusClass=%s", sink.last.Status, sink.last.StatusClass)
	}
	var decoded struct {
		Terminal struct {
			Reason string `json:"reason"`
		} `json:"terminal"`
	}
	if err := json.Unmarshal(sink.last.Trace, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Terminal.Reason != "client_canceled" {
		t.Fatalf("trace terminal reason must be client_canceled for failed client delivery, got %q", decoded.Terminal.Reason)
	}
}
