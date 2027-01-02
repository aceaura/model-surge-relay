package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestStreamRequestWithJSONResponseRecordsSuccessAndPinsNormally(t *testing.T) {
	f := newFixture(t, 1) // threshold=1: any false failure would cool immediately
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer upstream.Close()

	downstream, members := f.routeWithPolicy(t, domain.OrderStickyFailover, nil, draft("json-on-stream", upstream.URL, domain.OpenAIChat))
	rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public","stream":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 passthrough of JSON body, got %d", rec.Code)
	}
	states, err := f.runtime.States(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := states[members[0].ID]
	if got.ConsecutiveFailures != 0 || got.CoolingUntil != nil {
		t.Fatalf("JSON 2xx response to stream request must not be cooled/failed: %+v", got)
	}
	if got.Usage.InputTokens != 11 || got.Usage.OutputTokens != 5 || got.Usage.RequestCount != 1 {
		t.Fatalf("usage must be recorded from JSON response, got %+v", got.Usage)
	}
	pin, err := f.store.ActiveUpstream(context.Background(), downstream.PolicyID, domain.OpenAIChat)
	if err != nil || pin != members[0].ID {
		t.Fatalf("complete 2xx response must advance sticky pin normally, pin=%q err=%v", pin, err)
	}
}
