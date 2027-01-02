package router

import (
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

func TestRuleFallbackNeedsOffsetForSawEmptyUnderRejectUnmatched(t *testing.T) {
	policy := domain.Policy{Mode: domain.OrderRuleBased, Config: &domain.StrategyConfig{
		Rule: &selection.RuleConfig{
			Unmatched: "reject", FallbackOrder: "round_robin",
			Rules: []selection.Rule{{Name: "r", Percent: 100, Where: selection.RuleWhere{Regions: []string{"mars"}}}},
		},
	}}
	if !NeedsOffset(policy, selection.RequestFacts{}) {
		t.Fatal("rule-based sawEmpty fallback to round_robin must reserve an offset even when Unmatched=reject")
	}
	// Empty rules under reject never fall back; existing contract preserved.
	policy.Config.Rule.Rules = nil
	if NeedsOffset(policy, selection.RequestFacts{}) {
		t.Fatal("empty rules under unmatched=reject must not reserve offset")
	}
}
