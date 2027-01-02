package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestQuotaAwareRetryRefreshesQuotaUsageSnapshot(t *testing.T) {
	f := newFixture(t, 100) // high cooldown threshold: 500 failures do not cool upstreams
	var hitsA, hitsB atomic.Int64
	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitsA.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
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

	ua := draft("qa-a", srvA.URL, domain.OpenAIChat)
	ua.Routing.Quota.RequestsPerMinute = 1 // exhausts after attempt #1
	ub := draft("qa-b", srvB.URL, domain.OpenAIChat)
	ub.Routing.Quota.RequestsPerMinute = 10

	f.routeWithPolicy(t, domain.OrderQuotaAware, &domain.StrategyConfig{
		MaxAttempts: 3, RetryOn: []domain.RetryCondition{domain.RetryStatus5xx},
	}, ua, ub)

	rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected healthy second pass on non-exhausted B to serve 200, got %d %s", rec.Code, rec.Body.String())
	}
	if hitsA.Load() != 1 {
		t.Fatalf("upstream A exhausted its RPM=1 quota on attempt 1 and must not be reselected on second pass: hitsA=%d hitsB=%d", hitsA.Load(), hitsB.Load())
	}
	if hitsB.Load() != 2 {
		t.Fatalf("expected B to be retried on second pass, got hitsB=%d", hitsB.Load())
	}
}
