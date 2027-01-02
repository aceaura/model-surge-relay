package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/runtime"
)

func bodyServer(status int, body string, hits *atomic.Int64) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits != nil {
			hits.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
}

func TestBadBodyEffectiveStatusDrivesCooldownBudgetAndSecondPass(t *testing.T) {
	t.Run("embedded_429_applies_rate_limit_floor_and_reason", func(t *testing.T) {
		f := newFixture(t, 3)
		var hitsA atomic.Int64
		sA := bodyServer(200, `{"error":{"message":"rate limit exceeded, too many requests","type":"rate_limit_error","code":"rate_limit_exceeded"}}`, &hitsA)
		defer sA.Close()
		ok := statusServer(200, nil, nil, nil, 0)
		defer ok.Close()
		secs := 300
		_, members := f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
			MaxAttempts: 2, RetryOn: []domain.RetryCondition{domain.RetryStatus5xx},
			RetryPolicy: &domain.RetryPolicyConfig{RateLimitCooldownSecs: &secs},
		}, draft("bb429-a", sA.URL, domain.OpenAIChat), draft("bb429-b", ok.URL, domain.OpenAIChat))
		if rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`); rec.Code != 200 {
			t.Fatalf("expected failover 200, got %d", rec.Code)
		}
		states, _ := f.runtime.States(context.Background())
		st := states[members[0].ID]
		if st.CooldownReason != runtime.CooldownReasonRateLimit {
			t.Fatalf("embedded 429 cooldown reason = %q, want %q", st.CooldownReason, runtime.CooldownReasonRateLimit)
		}
		if st.CoolingUntil == nil || time.Until(*st.CoolingUntil) < 200*time.Second {
			t.Fatalf("embedded 429 rate_limit cooldown floor (300s) not applied: CoolingUntil=%v", st.CoolingUntil)
		}
	})

	t.Run("embedded_401_is_permanent_and_not_revisited_in_second_pass", func(t *testing.T) {
		f := newFixture(t, 3)
		var hitsA, hitsB atomic.Int64
		body := `{"error":{"message":"Incorrect API key provided","type":"invalid_request_error","code":"invalid_api_key"}}`
		sA := bodyServer(200, body, &hitsA)
		defer sA.Close()
		sB := bodyServer(200, body, &hitsB)
		defer sB.Close()
		allow := true
		f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
			MaxAttempts: 4, RetryOn: []domain.RetryCondition{domain.RetryStatus5xx},
			RetryPolicy: &domain.RetryPolicyConfig{AllowSecondPass: &allow},
		}, draft("bb401-a", sA.URL, domain.OpenAIChat), draft("bb401-b", sB.URL, domain.OpenAIChat))
		_ = f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
		if hitsA.Load() != 1 || hitsB.Load() != 1 {
			t.Fatalf("embedded 401 must be permanent (no second pass): hitsA=%d hitsB=%d, want 1/1", hitsA.Load(), hitsB.Load())
		}
	})

	t.Run("embedded_429_respects_rate_limit_condition_budget", func(t *testing.T) {
		f := newFixture(t, 3)
		var hitsA, hitsB atomic.Int64
		sA := bodyServer(200, `{"error":{"message":"rate_limit_error too many requests","type":"rate_limit_error"}}`, &hitsA)
		defer sA.Close()
		ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hitsB.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"ok","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
		}))
		defer ok.Close()
		f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
			MaxAttempts: 3, RetryOn: []domain.RetryCondition{domain.RetryStatus5xx},
			RetryPolicy: &domain.RetryPolicyConfig{PerConditionMaxRetries: map[string]int{domain.RetryCategoryRateLimit: 0}},
		}, draft("bb429b-a", sA.URL, domain.OpenAIChat), draft("bb429b-b", ok.URL, domain.OpenAIChat))
		_ = f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
		if hitsA.Load() != 1 || hitsB.Load() != 0 {
			t.Fatalf("rate_limit per_condition_max_retries=0 must forbid embedded 429 retry: hitsA=%d hitsB=%d, want 1/0", hitsA.Load(), hitsB.Load())
		}
	})
}
