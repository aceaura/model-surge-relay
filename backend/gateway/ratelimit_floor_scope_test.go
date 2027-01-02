package gateway

import (
	"context"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestRateLimitCooldownFloorOnlyAppliesToHTTP429(t *testing.T) {
	secs := 300

	t.Run("first_401_does_not_cool_immediately", func(t *testing.T) {
		f := newFixture(t, 3)
		s401 := statusServer(401, nil, nil, nil, 0)
		defer s401.Close()
		ok := statusServer(200, nil, nil, nil, 0)
		defer ok.Close()
		_, members := f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
			MaxAttempts: 2, RetryOn: []domain.RetryCondition{domain.RetryStatus401},
			RetryPolicy: &domain.RetryPolicyConfig{RateLimitCooldownSecs: &secs},
		}, draft("rl401-a", s401.URL, domain.OpenAIChat), draft("rl401-b", ok.URL, domain.OpenAIChat))
		if rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`); rec.Code != 200 {
			t.Fatalf("expected failover 200, got %d", rec.Code)
		}
		states, _ := f.runtime.States(context.Background())
		if st := states[members[0].ID]; st.CoolingUntil != nil {
			t.Fatalf("401 first failure must respect permission cooldown threshold, got CoolingUntil=%v (rate_limit floor leaked)", st.CoolingUntil)
		}
	})

	t.Run("single_5xx_below_threshold_does_not_cool_immediately", func(t *testing.T) {
		f := newFixture(t, 3)
		s500 := statusServer(500, nil, nil, nil, 0)
		defer s500.Close()
		ok := statusServer(200, nil, nil, nil, 0)
		defer ok.Close()
		_, members := f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
			MaxAttempts: 2, RetryOn: []domain.RetryCondition{domain.RetryStatus5xx},
			RetryPolicy: &domain.RetryPolicyConfig{RateLimitCooldownSecs: &secs},
		}, draft("rl500-a", s500.URL, domain.OpenAIChat), draft("rl500-b", ok.URL, domain.OpenAIChat))
		if rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`); rec.Code != 200 {
			t.Fatalf("expected failover 200, got %d", rec.Code)
		}
		states, _ := f.runtime.States(context.Background())
		if st := states[members[0].ID]; st.CoolingUntil != nil {
			t.Fatalf("500 below threshold=3 must not cool immediately, got CoolingUntil=%v (rate_limit floor leaked)", st.CoolingUntil)
		}
	})
}
