package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func seedHalfOpenReady(t *testing.T, f *fixture, upstreamID string) {
	t.Helper()
	_, err := f.store.Pool().Exec(context.Background(), `INSERT INTO upstream_runtime (upstream_id, consecutive_failures, cooling_until, probe_until, updated_at)
		VALUES ($1, 10, $2, NULL, $3)
		ON CONFLICT (upstream_id) DO UPDATE SET consecutive_failures = 10, cooling_until = $2, probe_until = NULL, updated_at = $3`,
		upstreamID, time.Now().Add(-time.Minute), time.Now())
	if err != nil {
		t.Fatal(err)
	}
}

func TestHalfOpenProbeLeaseReleasedOnNeutralTerminations(t *testing.T) {
	t.Run("committed_plain_400_usage_only_releases_lease", func(t *testing.T) {
		f := newFixture(t, 3)
		sA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"bad prompt field","type":"invalid_request_error"}}`)
		}))
		defer sA.Close()
		ok := statusServer(200, nil, nil, nil, 0)
		defer ok.Close()
		_, members := f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
			MaxAttempts: 2, RetryOn: []domain.RetryCondition{domain.RetryStatus5xx},
		}, draft("ho400-a", sA.URL, domain.OpenAIChat), draft("ho400-b", ok.URL, domain.OpenAIChat))
		// First call cools A? Instead seed half-open before request and prevent B from being hit first:
		// A is half-open candidate and first in failover order.
		seedHalfOpenReady(t, f, members[0].ID)
		// Make B excluded via tried? Simpler: A is first candidate in failover; even if A 400 switches or stops, lease must release.
		_ = f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)

		states, err := f.runtime.States(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		st := states[members[0].ID]
		if st.CoolingUntil != nil && st.CoolingUntil.After(time.Now()) {
			t.Fatalf("neutral ordinary 4xx left CoolingUntil=%v ProbeUntil=%v ConsecFail=%d Reason=%q HalfOpen=%v", st.CoolingUntil, st.ProbeUntil, st.ConsecutiveFailures, st.CooldownReason, st.HalfOpen)
		}
	})

	t.Run("embedded_context_length_200_health_neutral_releases_lease", func(t *testing.T) {
		f := newFixture(t, 3)
		sA := bodyServer(200, `{"error":{"message":"context_length_exceeded: input too long","type":"invalid_request_error","code":"context_length_exceeded"}}`, nil)
		defer sA.Close()
		ok := statusServer(200, nil, nil, nil, 0)
		defer ok.Close()
		_, members := f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
			MaxAttempts: 2, RetryOn: []domain.RetryCondition{domain.RetryStatus5xx},
		}, draft("hocontext-a", sA.URL, domain.OpenAIChat), draft("hocontext-b", ok.URL, domain.OpenAIChat))
		seedHalfOpenReady(t, f, members[0].ID)
		if rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`); rec.Code != 200 {
			t.Fatalf("expected failover to B 200, got %d", rec.Code)
		}
		states, err := f.runtime.States(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		st := states[members[0].ID]
		if st.CoolingUntil != nil && st.CoolingUntil.After(time.Now()) {
			t.Fatalf("clientBadBody left CoolingUntil=%v ProbeUntil=%v ConsecFail=%d Reason=%q HalfOpen=%v", st.CoolingUntil, st.ProbeUntil, st.ConsecutiveFailures, st.CooldownReason, st.HalfOpen)
		}
	})
}
