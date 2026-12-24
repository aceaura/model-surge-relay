package adminapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestDryRunCapabilityRejectionSimulates400WithoutSideEffects(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	input := upstreamDraft("only-text", domain.OpenAIChat)
	input.Capabilities.Vision = domain.TriUnsupported
	upstream, err := f.store.CreateUpstream(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	policy := createPolicy(t, f, policyInput("round", domain.OrderRoundRobin, upstream))
	downstream := createDownstream(t, f, "cap-public", policy.ID)
	if _, err := f.store.ReserveOffset(ctx, policy.ID, domain.OpenAIChat); err != nil {
		t.Fatal(err)
	}
	before, err := f.store.CurrentOffset(ctx, policy.ID, domain.OpenAIChat)
	if err != nil {
		t.Fatal(err)
	}
	response := f.request(t, http.MethodPost, "/admin/downstreams/"+downstream.ID+"/dry-run", map[string]any{
		"protocol": domain.OpenAIChat,
		"body":     map[string]any{"messages": []any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://img.invalid/a.png"}}}}}},
	})
	if response.Code != http.StatusOK {
		t.Fatalf("dry-run HTTP = %d %s", response.Code, response.Body.String())
	}
	var body struct {
		RequirementsSatisfied bool             `json:"requirements_satisfied"`
		PlanPreview           []map[string]any `json:"plan_preview"`
		Trace                 struct {
			Terminal struct {
				Status    int     `json:"status"`
				ErrorCode *string `json:"error_code"`
			} `json:"terminal"`
		} `json:"trace"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.RequirementsSatisfied || body.Trace.Terminal.Status != 400 || body.Trace.Terminal.ErrorCode == nil || *body.Trace.Terminal.ErrorCode != "capability_unsupported" || len(body.PlanPreview) != 1 {
		t.Fatalf("dry-run capability body = %+v raw=%s", body, response.Body.String())
	}
	after, err := f.store.CurrentOffset(ctx, policy.ID, domain.OpenAIChat)
	if err != nil || after != before {
		t.Fatalf("dry-run moved cursor: before=%d after=%d err=%v", before, after, err)
	}
}
