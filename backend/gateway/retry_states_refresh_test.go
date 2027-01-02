package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestSecondPassNeverSelectsUpstreamInRetryAfterCooldown(t *testing.T) {
	f := newFixture(t, 3)
	var hitsA, hitsB atomic.Int64
	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitsA.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"message":"rate limited"}}`)
	}))
	defer srvA.Close()
	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hitsB.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer srvB.Close()

	f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
		MaxAttempts: 3, RetryOn: []domain.RetryCondition{domain.RetryStatus429, domain.RetryStatus5xx},
		RetryBackoffMS: 0,
	}, draft("cool-a", srvA.URL, domain.OpenAIChat), draft("cool-b", srvB.URL, domain.OpenAIChat))

	rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected second pass on non-cooling upstream B to succeed, got %d %s", rec.Code, rec.Body.String())
	}
	if hitsA.Load() != 1 {
		t.Fatalf("upstream A is under Retry-After 60s cooling and must never be retried in this request: hitsA=%d hitsB=%d", hitsA.Load(), hitsB.Load())
	}
	if hitsB.Load() != 2 {
		t.Fatalf("expected B to be retried on second pass (not cooling after single 500), got hitsB=%d", hitsB.Load())
	}
}
