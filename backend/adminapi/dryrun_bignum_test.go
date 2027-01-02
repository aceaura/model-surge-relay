package adminapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

func TestDryRunBodyPreservesLargeIntegerPrecisionForRules(t *testing.T) {
	f := newFixture(t)
	u1, err := f.store.CreateUpstream(context.Background(), upstreamDraft("bn-a", domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}
	input := policyInput("bn-pol", domain.OrderRuleBased, u1)
	input.Config = &domain.StrategyConfig{
		MaxAttempts: 1,
		Rule: &selection.RuleConfig{
			Unmatched: "reject",
			Rules: []selection.Rule{{
				Name: "bignum-match",
				When: []selection.Condition{{Source: "body", Key: "/n", Op: "eq", Value: json.Number("9007199254740993")}},
			}},
		},
	}
	p := createPolicy(t, f, input)

	rec := f.request(t, http.MethodPost, "/admin/policies/dry-run", map[string]any{
		"policy_id": p.ID, "policy": input,
		"protocol":  domain.OpenAIChat,
		"body":      json.RawMessage(`{"model":"public","n":9007199254740993}`),
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("dry-run status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := hardJSONMap(t, rec.Body.Bytes())
	if body["matched_rule"] != "bignum-match" || len(body["candidates"].([]any)) != 1 {
		t.Fatalf("dry-run rounded large integer in body: matched_rule=%v candidates=%v", body["matched_rule"], body["candidates"])
	}
}
