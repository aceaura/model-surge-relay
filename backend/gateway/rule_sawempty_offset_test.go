package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

func TestRuleSawEmptyFallbackRoundRobinAdvancesCursor(t *testing.T) {
	f := newFixture(t, 10)
	var hitsA, hitsB atomic.Int64
	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitsA.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer srvA.Close()
	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitsB.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer srvB.Close()

	f.routeWithPolicy(t, domain.OrderRuleBased, &domain.StrategyConfig{
		MaxAttempts: 2, RetryOn: []domain.RetryCondition{domain.RetryStatus5xx},
		Rule: &selection.RuleConfig{
			Unmatched: "reject", FallbackOrder: "round_robin",
			Rules: []selection.Rule{{Name: "mars-only", Percent: 100, Where: selection.RuleWhere{Regions: []string{"mars"}}}},
		},
	}, draft("rule-a", srvA.URL, domain.OpenAIChat), draft("rule-b", srvB.URL, domain.OpenAIChat))

	// All 3 requests match rule "mars-only" in When (empty When) but Where filters both
	// members out -> sawEmpty fallback to round_robin must rotate first choice A -> B -> A.
	for i := 0; i < 3; i++ {
		if rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`); rec.Code != http.StatusOK {
			t.Fatalf("request %d failed: %d", i, rec.Code)
		}
	}
	if hitsA.Load() == 0 || hitsB.Load() == 0 {
		t.Fatalf("round_robin fallback cursor never advanced: hitsA=%d hitsB=%d (offset stuck at 0)", hitsA.Load(), hitsB.Load())
	}
}
