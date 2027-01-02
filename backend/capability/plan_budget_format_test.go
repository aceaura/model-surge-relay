package capability_test

import (
	"testing"

	"github.com/aceaura/model-surge-relay/backend/capability"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/effort"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

func TestPlanBudgetRejectsNonBudgetOutputFormats(t *testing.T) {
	budget := int64(2000)
	for _, format := range []string{effort.FormatAnthropicEffort, effort.FormatOpenAIChat, "auto"} {
		u := domain.Upstream{
			Protocol: domain.Anthropic, EffortEnabled: true,
			EffortIn: effort.FormatAnthropicBudget, EffortFormat: format,
			Efforts:       []domain.EffortEntry{{Name: "1024", Value: "low"}},
			EffortBudgets: map[string]int{"low": 1024},
		}
		p := capability.Plan(u, selection.RequestRequirements{
			EffortKind: selection.EffortKindBudget, BudgetTokens: &budget,
		}, map[string]any{"thinking": map[string]any{"type": "enabled", "budget_tokens": 2000}})
		if p.Status == capability.StatusOK && p.Mode == capability.ModeBudget {
			applied := capability.ApplyPlan(u, map[string]any{}, p)
			t.Fatalf("format %s must not emit ModeBudget with numeric value %q (applied=%v, writes budget number as effort level)", format, p.Value, applied)
		}
	}
}
