package capability

import (
	"reflect"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/protocol"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

func TestApplyBodyPipelineOrderAndInputIsolation(t *testing.T) {
	body := map[string]any{
		"model":  "native",
		"nested": map[string]any{"a": 1, "keep": true},
		"arr":    []any{"secret", map[string]any{"nested": 1}},
	}
	defaults := map[string]any{
		"nested":       map[string]any{"a": 99, "default_only": "d"},
		"only_default": "d",
	}
	overrides := map[string]any{
		"nested":          map[string]any{"override_only": "o"},
		"gone":            map[string]any{"only": 1},
		"reasoning_level": 2,
		"reasoning_name":  "low",
	}
	strip := []string{"nested.a", "nested.default_only", "only_default", "gone.only", "arr.secret"}

	bodySnapshot := CloneValue(body)
	defaultsSnapshot := CloneValue(defaults)
	overridesSnapshot := CloneValue(overrides)

	out, err := ApplyBodyPipeline(body, defaults, overrides, strip, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"model": "native",
		"nested": map[string]any{
			"keep": true, "override_only": "o",
		},
		"arr": []any{"secret", map[string]any{"nested": 1}},
	}
	if !reflect.DeepEqual(out, want) {
		t.Fatalf("pipeline output = %#v, want %#v", out, want)
	}
	if !reflect.DeepEqual(body, bodySnapshot) || !reflect.DeepEqual(defaults, defaultsSnapshot) ||
		!reflect.DeepEqual(overrides, overridesSnapshot) {
		t.Fatal("ApplyBodyPipeline mutated one of its input maps")
	}

	// Mutating output must never affect inputs or override maps.
	out["nested"].(map[string]any)["keep"] = false
	out["arr"].([]any)[1].(map[string]any)["nested"] = 999
	if !reflect.DeepEqual(body, bodySnapshot) || !reflect.DeepEqual(defaults, defaultsSnapshot) ||
		!reflect.DeepEqual(overrides, overridesSnapshot) {
		t.Fatal("output aliases input nested maps/slices")
	}
}

func TestApplyBodyPipelineExtensionFieldsConsumedWithoutUpstreamAndStripErrors(t *testing.T) {
	out, err := ApplyBodyPipeline(
		map[string]any{"reasoning_level": 1, "reasoning_name": "low"},
		map[string]any{"reasoning_level": 3},
		nil,
		nil,
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 0 {
		t.Fatalf("reasoning_level/reasoning_name must be deleted even when upstream==nil: %#v", out)
	}
	emptyOut, err := ApplyBodyPipeline(nil, nil, nil, nil, nil)
	if err != nil || emptyOut == nil {
		t.Fatalf("nil body must yield non-nil map without error: %#v, %v", emptyOut, err)
	}

	for _, path := range []string{"", ".", ".nested", "nested.", "nested..value"} {
		_, err := ApplyBodyPipeline(map[string]any{"a": 1}, nil, nil, []string{path}, nil)
		if err == nil {
			t.Fatalf("invalid strip path %q accepted", path)
		}
	}
	if _, err := ParseStripPaths([]string{""}); err == nil || err.Error() != "strip path must not be empty" {
		t.Fatalf("empty strip path error = %v", err)
	}
	if _, err := ParseStripPaths([]string{"a..b"}); err == nil || err.Error() != "strip path segments must not be empty" {
		t.Fatalf("empty segment error = %v", err)
	}

	// DeletePath never traverses arrays and safely ignores empty paths.
	body := map[string]any{"arr": []any{map[string]any{"x": 1}}}
	if DeletePath(body, []string{"arr", "x"}) {
		t.Fatal("DeletePath must not traverse arrays")
	}
	if DeletePath(body, nil) {
		t.Fatal("DeletePath with empty path must return false")
	}
}

func TestApplyBodyPipelineRunsEffortPlanBeforeOverrides(t *testing.T) {
	u := domain.Upstream{
		Protocol: domain.OpenAIChat, EffortEnabled: true, EffortFormat: "openai_chat",
		Efforts: []domain.EffortEntry{{Name: "low", Value: "medium"}, {Name: "high", Value: "max"}},
	}
	// reasoning_level 1 maps to effort "medium" via Plan/ApplyPlan; overrides then
	// write their own field and reasoning_level is consumed.
	out, err := ApplyBodyPipeline(
		map[string]any{"reasoning_level": 1},
		nil,
		map[string]any{"reasoning_level": 9},
		nil,
		&u,
	)
	if err != nil {
		t.Fatal(err)
	}
	if out["reasoning_effort"] != "medium" {
		t.Fatalf("Plan/ApplyPlan effort value missing: %#v", out)
	}
	if _, exists := out["reasoning_level"]; exists {
		t.Fatalf("reasoning_level must be stripped after overrides: %#v", out)
	}
}

func TestPlanForBodyEvaluatesPostOverridesAndPostStripBody(t *testing.T) {
	u := domain.Upstream{
		Protocol: domain.OpenAIChat, EffortEnabled: false,
		Capabilities: domain.Capabilities{Reasoning: domain.ReasoningCapabilities{
			Support: domain.TriSupported, LevelsKnown: true, Levels: []string{"low"},
		}},
	}

	// 1. Overrides injecting unsupported reasoning_effort -> effort unsupported.
	overrideInject := u
	overrideInject.Overrides = map[string]any{"reasoning_effort": "high"}
	raw := map[string]any{"model": "m"}
	req, err := protocol.ExtractRequirements(domain.OpenAIChat, raw)
	if err != nil {
		t.Fatal(err)
	}
	plan := PlanForBody(overrideInject, domain.OpenAIChat, req, raw)
	if plan.Status != StatusUnsupported || plan.Dimension != "effort" {
		t.Fatalf("override injecting high effort must be unsupported: %+v", plan)
	}

	// 2. Overrides overriding default effort high -> low -> supported.
	overrideLower := u
	overrideLower.Defaults = map[string]any{"reasoning_effort": "high"}
	overrideLower.Overrides = map[string]any{"reasoning_effort": "low"}
	plan = PlanForBody(overrideLower, domain.OpenAIChat, req, map[string]any{"model": "m"})
	if plan.Status != StatusOK {
		t.Fatalf("override lowering default effort must be supported: %+v", plan)
	}

	// 3. Strip removing client unsupported native effort -> supported (and proxy strips it too).
	rawUnsupported := map[string]any{"model": "m", "reasoning_effort": "high"}
	reqUnsupported, err := protocol.ExtractRequirements(domain.OpenAIChat, rawUnsupported)
	if err != nil {
		t.Fatal(err)
	}
	if got := PlanForBody(u, domain.OpenAIChat, reqUnsupported, rawUnsupported); got.Status != StatusUnsupported {
		t.Fatalf("without strip high effort must be unsupported: %+v", got)
	}
	stripper := u
	stripper.Strip = []string{"reasoning_effort"}
	if got := PlanForBody(stripper, domain.OpenAIChat, reqUnsupported, rawUnsupported); got.Status != StatusOK {
		t.Fatalf("strip removing high effort must be supported: %+v", got)
	}

	// 4. Strip removing message fields must NOT erase req image requirements.
	visionU := domain.Upstream{
		Protocol: domain.OpenAIChat,
		Capabilities: domain.Capabilities{
			Vision: domain.TriUnsupported,
			Reasoning: domain.ReasoningCapabilities{
				Support: domain.TriSupported, LevelsKnown: true, Levels: []string{"low", "high"},
			},
		},
		Strip: []string{"messages"},
	}
	visionBody := map[string]any{"messages": []any{map[string]any{"role": "user", "content": "pic"}}}
	visionReq := selection.RequestRequirements{EffortKind: selection.EffortKindNone, HasImages: true, ImageCount: 1}
	visionPlan := PlanForBody(visionU, domain.OpenAIChat, visionReq, visionBody)
	if visionPlan.Status != StatusUnsupported || visionPlan.Dimension != "vision" {
		t.Fatalf("stripping messages must not erase original image requirement: %+v", visionPlan)
	}

	// 5. req.Extension=true keeps caller's req even when overrides change native fields.
	level := 1
	extensionReq := selection.RequestRequirements{
		EffortKind: selection.EffortKindLevelIndex, LevelIndex: &level, Extension: true,
	}
	extensionU := domain.Upstream{
		Protocol: domain.OpenAIChat, EffortEnabled: true, EffortFormat: "openai_chat",
		Efforts:   []domain.EffortEntry{{Name: "low", Value: "high"}},
		Overrides: map[string]any{"reasoning_effort": "low"},
	}
	extPlan := PlanForBody(extensionU, domain.OpenAIChat, extensionReq, map[string]any{"reasoning_level": 1})
	if extPlan.Status != StatusOK || extPlan.Mode != ModeValue || extPlan.Value != "high" {
		t.Fatalf("Extension req must be preserved by PlanForBody: %+v", extPlan)
	}

	// 6. Invalid strip falls back to MergeDefaults without panicking.
	badStrip := u
	badStrip.Strip = []string{"bad..path"}
	fallbackPlan := PlanForBody(badStrip, domain.OpenAIChat, req, map[string]any{"model": "m"})
	if fallbackPlan.Status != StatusOK {
		t.Fatalf("fallback MergeDefaults plan = %+v", fallbackPlan)
	}
}
