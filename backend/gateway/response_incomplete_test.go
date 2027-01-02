package gateway

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestResponsesIncompleteStreamDoesNotCoolUpstream(t *testing.T) {
	f := newFixture(t, 1) // threshold=1: false failure would cool immediately
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "event: response.incomplete\ndata: {\"type\":\"response.incomplete\",\"response\":{\"status\":\"incomplete\",\"usage\":{\"input_tokens\":10,\"output_tokens\":32}}}\n\n")
	}))
	defer srv.Close()

	_, members := f.route(t, draft("inc-a", srv.URL, domain.OpenAIResponses))
	rec := f.call(t, domain.OpenAIResponses.Path(), `{"model":"public","stream":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 stream passthrough, got %d", rec.Code)
	}
	states, err := f.runtime.States(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	st := states[members[0].ID]
	if st.ConsecutiveFailures != 0 || st.CoolingUntil != nil || st.Usage.InputTokens != 10 || st.Usage.OutputTokens != 32 {
		t.Fatalf("response.incomplete must record success usage without failure/cooldown: %+v", st)
	}
}
