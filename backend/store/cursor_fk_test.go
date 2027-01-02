package store_test

import (
	"context"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestReserveOffsetMissingPolicyDoesNotOpenCircuitOrInventLocalCursor(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	offset, err := st.ReserveOffset(ctx, "nonexistent-policy-for-cursor", domain.OpenAIChat)
	if err == nil {
		t.Fatalf("ReserveOffset on missing policy returned offset=%d with nil error (invented local cursor and opened PG circuit=%v)", offset, st.PGCircuitOpen())
	}
	if got := apperr.From(err).Code; got != apperr.NotFound {
		t.Fatalf("error code = %q, want not_found", got)
	}
	if st.PGCircuitOpen() {
		t.Fatal("missing policy cursor FK violation opened global PG circuit breaker")
	}

	// Real policy cursor still advances normally.
	u := createTestUpstream(t, st, testUpstreamInput("cur-fk-u", domain.OpenAIChat))
	p, err := st.CreatePolicy(ctx, domain.PolicyInput{
		Name: "cur-fk-pol", Enabled: true, Mode: domain.OrderRoundRobin,
		Upstreams: []domain.PolicyUpstreamBindingInput{{UpstreamID: u.ID, Enabled: true, Weight: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	o0, err0 := st.ReserveOffset(ctx, p.ID, domain.OpenAIChat)
	o1, err1 := st.ReserveOffset(ctx, p.ID, domain.OpenAIChat)
	if err0 != nil || err1 != nil || o0 != 0 || o1 != 1 {
		t.Fatalf("real policy offsets = %d,%d err=%v,%v want 0,1", o0, o1, err0, err1)
	}
}
