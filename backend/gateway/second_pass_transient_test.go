package gateway

import (
	"sync/atomic"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestSecondPassOnlyRevisitsTransientFailures(t *testing.T) {
	t.Run("http_404_first_pass_only_no_second_pass", func(t *testing.T) {
		f := newFixture(t, 3)
		var hitsA, hitsB atomic.Int64
		sA := statusServer(404, nil, &hitsA, nil, 0)
		defer sA.Close()
		sB := statusServer(404, nil, &hitsB, nil, 0)
		defer sB.Close()
		allow := true
		f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
			MaxAttempts: 4, RetryOn: []domain.RetryCondition{domain.RetryStatus404},
			RetryPolicy: &domain.RetryPolicyConfig{AllowSecondPass: &allow},
		}, draft("sp404-a", sA.URL, domain.OpenAIChat), draft("sp404-b", sB.URL, domain.OpenAIChat))
		_ = f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
		if hitsA.Load() != 1 || hitsB.Load() != 1 {
			t.Fatalf("http_404 is non-transient: must only try each upstream once (first pass), got hitsA=%d hitsB=%d, want 1/1", hitsA.Load(), hitsB.Load())
		}
	})

	t.Run("http_5xx_second_pass_still_allowed", func(t *testing.T) {
		f := newFixture(t, 3)
		var hitsA, hitsB atomic.Int64
		sA := statusServer(500, nil, &hitsA, nil, 0)
		defer sA.Close()
		sB := statusServer(500, nil, &hitsB, nil, 0)
		defer sB.Close()
		allow := true
		f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
			MaxAttempts: 4, RetryOn: []domain.RetryCondition{domain.RetryStatus5xx},
			RetryPolicy: &domain.RetryPolicyConfig{AllowSecondPass: &allow},
		}, draft("sp500-a", sA.URL, domain.OpenAIChat), draft("sp500-b", sB.URL, domain.OpenAIChat))
		_ = f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
		if hitsA.Load() != 2 || hitsB.Load() != 2 {
			t.Fatalf("transient 5xx second pass expected 2 hits per upstream within max_attempts=4, got %d/%d", hitsA.Load(), hitsB.Load())
		}
	})
}
