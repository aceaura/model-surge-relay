package capability

import (
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

func TestPlanForBodyEvaluatesNativeEffortFromDefaults(t *testing.T) {
	u := domain.Upstream{
		Protocol: domain.OpenAIChat, EffortEnabled: false,
		Defaults: map[string]any{"reasoning_effort": "high"},
		Capabilities: domain.Capabilities{Reasoning: domain.ReasoningCapabilities{
			Support: domain.TriSupported, LevelsKnown: true, Levels: []string{"low"},
		}},
	}
	req := selection.RequestRequirements{EffortKind: selection.EffortKindNone}
	plan := PlanForBody(u, domain.OpenAIChat, req, map[string]any{"model": "public"})
	if plan.Status != StatusUnsupported {
		t.Fatalf("default high must be checked as native level: %+v", plan)
	}
}
