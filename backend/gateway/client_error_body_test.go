package gateway

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestEmbeddedContextLengthErrorSwitchesWithoutCoolingHealthyUpstream(t *testing.T) {
	f := newFixture(t, 1) // threshold=1: any false failure penalty would cool immediately
	badPrompt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"error":{"code":"context_length_exceeded","type":"invalid_request_error","message":"prompt is too long: context_length_exceeded"}}`)
	}))
	defer badPrompt.Close()
	okSrv := statusServer(200, nil, nil, nil, 0)
	defer okSrv.Close()

	_, members := f.route(t, draft("ctx-a", badPrompt.URL, domain.OpenAIChat), draft("ctx-b", okSrv.URL, domain.OpenAIChat))
	rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if rec.Code != http.StatusOK || rec.Body.String() == "" {
		t.Fatalf("gateway may switch to another upstream on context error, got %d", rec.Code)
	}
	states, err := f.runtime.States(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	st := states[members[0].ID]
	if st.ConsecutiveFailures != 0 || st.CoolingUntil != nil {
		t.Fatalf("client context-length error must be health-neutral for upstream A (no failure penalty, no cooldown): %+v", st)
	}
}

func TestInStreamInvalidRequestErrorDoesNotCoolUpstream(t *testing.T) {
	f := newFixture(t, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		_, _ = fmt.Fprint(w, "data: {\"type\":\"error\",\"error\":{\"type\":\"invalid_request_error\",\"message\":\"prompt is too long for context window\"}}\n\n")
		w.(http.Flusher).Flush()
	}))
	defer srv.Close()

	_, members := f.route(t, draft("ctx-stream-a", srv.URL, domain.OpenAIChat))
	rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public","stream":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("committed stream status is 200, got %d", rec.Code)
	}
	states, err := f.runtime.States(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	st := states[members[0].ID]
	if st.ConsecutiveFailures != 0 || st.CoolingUntil != nil {
		t.Fatalf("client invalid_request_error in stream must not count as upstream failure or cool: %+v", st)
	}
}
