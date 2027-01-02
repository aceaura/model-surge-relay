package gateway

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestResponseFailedBillingEventAppliesBillingCooldown(t *testing.T) {
	f := newFixture(t, 3)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"code\":\"insufficient_quota\",\"type\":\"insufficient_quota\",\"message\":\"You exceeded your current quota\"}}}\n\n")
	}))
	defer srv.Close()

	_, members := f.route(t, draft("rf-bill-a", srv.URL, domain.OpenAIResponses))
	rec := f.call(t, domain.OpenAIResponses.Path(), `{"model":"public","stream":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("committed stream header stays 200, got %d", rec.Code)
	}
	states, err := f.runtime.States(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	st := states[members[0].ID]
	if st.CoolingUntil == nil {
		t.Fatalf("response.failed with nested insufficient_quota must cool immediately for billing window: %+v", st)
	}
	remain := time.Until(*st.CoolingUntil)
	if remain < 25*time.Minute || remain > 31*time.Minute {
		t.Fatalf("expected ~30m billing cooldown for response.failed insufficient_quota, got %v", remain)
	}
}
