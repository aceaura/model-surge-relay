package adminapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestPolicyDryRunStickyFailoverUsesStoredActiveUpstream(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u1, err := f.store.CreateUpstream(ctx, upstreamDraft("sticky-dry-a", domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}
	u2, err := f.store.CreateUpstream(ctx, upstreamDraft("sticky-dry-b", domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}
	p := createPolicy(t, f, policyInput("sticky-dry-pol", domain.OrderStickyFailover, u1, u2))
	if err := f.store.PinActiveUpstream(ctx, p.ID, domain.OpenAIChat, u2.ID); err != nil {
		t.Fatal(err)
	}

	rec := f.request(t, http.MethodPost, "/admin/policies/dry-run", map[string]any{
		"policy":   policyInput("sticky-dry-draft", domain.OrderStickyFailover, u1, u2),
		"protocol": domain.OpenAIChat, "policy_id": p.ID,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("policy dry-run status = %d body = %s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["active_upstream_id"] != u2.ID {
		t.Fatalf("sticky dry-run active_upstream_id = %v, want pinned %s (FixedActiveID masked lookup)", body["active_upstream_id"], u2.ID)
	}
}
