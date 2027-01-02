package adminapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/affinitypin"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/gateway"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

func TestDryRunCompareDisabledPolicySelfCompareMatches(t *testing.T) {
	f := newFixture(t)
	u1, err := f.store.CreateUpstream(context.Background(), upstreamDraft("dis-cmp-a", domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}
	u2, err := f.store.CreateUpstream(context.Background(), upstreamDraft("dis-cmp-b", domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}
	input := policyInput("dis-cmp-pol", domain.OrderFailover, u1, u2)
	input.Enabled = false
	p := createPolicy(t, f, input)

	rec := f.request(t, http.MethodPost, "/admin/policies/dry-run-compare", map[string]any{
		"policy_id": p.ID, "protocol": domain.OpenAIChat,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("compare status = %d body=%s", rec.Code, rec.Body.String())
	}
	body := hardJSONMap(t, rec.Body.Bytes())
	if body["order_changed"] != false || body["first_candidate_changed"] != false {
		t.Fatalf("disabled self-compare flags: order_changed=%v first_changed=%v, want false/false", body["order_changed"], body["first_candidate_changed"])
	}
	if added, ok := body["added"].([]any); !ok || len(added) != 0 {
		t.Fatalf("disabled self-compare added = %v, want []", body["added"])
	}
	draftObj := body["draft"].(map[string]any)
	if cands := draftObj["candidates"].([]any); len(cands) != 0 {
		t.Fatalf("disabled draft dry-run must yield 0 candidates, got %d", len(cands))
	}
}

func TestDryRunDraftDisabledPolicyProducesNoCandidates(t *testing.T) {
	f := newFixture(t)
	u1, err := f.store.CreateUpstream(context.Background(), upstreamDraft("dis-one-a", domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}
	input := policyInput("dis-one-pol", domain.OrderFailover, u1)
	input.Enabled = false

	rec := f.request(t, http.MethodPost, "/admin/policies/dry-run", map[string]any{
		"policy": input, "protocol": domain.OpenAIChat,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("dry-run status = %d body=%s", rec.Code, rec.Body.String())
	}
	body := hardJSONMap(t, rec.Body.Bytes())
	if cands := body["candidates"].([]any); len(cands) != 0 {
		t.Fatalf("enabled=false draft must produce 0 candidates, got %d", len(cands))
	}
}

func TestDryRunCompareDraftAffinityPinUsesStoredPolicyID(t *testing.T) {
	f, backend := affinityDryRunFixture(t)
	ctx := context.Background()
	uA := createAffinityUpstream(t, f, "cmp-pin-a")
	uB := createAffinityUpstream(t, f, "cmp-pin-b")
	uC := createAffinityUpstream(t, f, "cmp-pin-c")

	pinEnabled := true
	aff := &selection.AffinityConfig{
		Fallback: "failover", AutoPrefixHash: true,
		MinPrefixChars: 100, MaxPrefixChars: 8192, IdleTTLSeconds: 300,
		PinEnabled: &pinEnabled,
	}
	input := policyInput("cmp-pin-pol", domain.OrderSessionAffinity, uA, uB, uC)
	input.Config = &domain.StrategyConfig{MaxAttempts: 2, RetryOn: []domain.RetryCondition{domain.RetryStatus5xx}, Affinity: aff}
	detail := createPolicy(t, f, input)
	ds := createDownstream(t, f, "cmp-pin-ds", detail.ID)

	systemText := strings.Repeat("前缀亲和稳定系统提示段落。", 20)
	bodyMap := map[string]any{
		"model": "public",
		"messages": []any{
			map[string]any{"role": "system", "content": systemText},
			map[string]any{"role": "user", "content": "早期问题一"},
		},
	}
	bodyBytes, _ := json.Marshal(bodyMap)
	facts := gateway.BuildRequestFacts(bodyBytes, domain.OpenAIChat, false, nil, detail.Config.Affinity)
	scopeByDS := detail.Config.Affinity.Normalize().ScopeByDownstreamEnabled()
	pinKey := affinitypin.Key(detail.ID, ds.ID, scopeByDS, facts.SessionKey)
	t.Cleanup(func() { _ = backend.Del(context.Background(), pinKey) })
	targetID := uB.ID
	affinitypin.New(backend).EstablishOrTouch(ctx, pinKey, targetID, 300*time.Second)

	rec := f.request(t, http.MethodPost, "/admin/policies/dry-run-compare", map[string]any{
		"policy_id": detail.ID, "downstream_id": ds.ID, "protocol": domain.OpenAIChat, "body": bodyMap,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("compare status = %d body=%s", rec.Code, rec.Body.String())
	}
	resp := hardJSONMap(t, rec.Body.Bytes())
	for _, side := range []string{"saved", "draft"} {
		m := resp[side].(map[string]any)
		if m["affinity_pin_hit"] != true {
			t.Fatalf("%s side affinity_pin_hit = %v, want true", side, m["affinity_pin_hit"])
		}
		if ids := candidateIDsFromDryRun(t, m); len(ids) == 0 || ids[0] != targetID {
			t.Fatalf("%s side first candidate = %v, want pinned %s", side, ids, targetID)
		}
	}
	if resp["order_changed"] != false || resp["first_candidate_changed"] != false {
		t.Fatalf("identical draft compare must not report order/first change: order=%v first=%v", resp["order_changed"], resp["first_candidate_changed"])
	}
}
