package capability

import (
	"reflect"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/effort"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

func int64Ptr(v int64) *int64 { return &v }
func intPtr(v int) *int       { return &v }

func TestPlanVisionTriState(t *testing.T) {
	cases := []struct {
		name     string
		vision   domain.TriState
		hasImage bool
		want     Status
	}{
		{"supported with image", domain.TriSupported, true, StatusOK},
		{"unsupported with image", domain.TriUnsupported, true, StatusUnsupported},
		{"unknown with image", domain.TriUnknown, true, StatusUnknown},
		{"empty tri-state with image", "", true, StatusUnknown},
		{"unsupported without image not filtered", domain.TriUnsupported, false, StatusOK},
		{"unknown without image not filtered", domain.TriUnknown, false, StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u := domain.Upstream{Protocol: domain.OpenAIChat, Capabilities: domain.Capabilities{Vision: tc.vision}}
			plan := Plan(u, selection.RequestRequirements{HasImages: tc.hasImage, EffortKind: selection.EffortKindNone}, nil)
			if plan.Status != tc.want {
				t.Fatalf("status=%s, want %s (plan=%+v)", plan.Status, tc.want, plan)
			}
			if tc.want != StatusOK && plan.Dimension != "vision" {
				t.Fatalf("dimension=%q, want vision", plan.Dimension)
			}
			if tc.want == StatusOK && (plan.Dimension != "" || plan.Mode != ModeNone) {
				t.Fatalf("unexpected ok plan: %+v", plan)
			}
		})
	}
}

func TestPlanExplicitLevelNoDoubleCoerce(t *testing.T) {
	u := domain.Upstream{
		Protocol:     domain.OpenAIChat,
		Efforts:      []domain.EffortEntry{{Name: "low", Value: "medium"}, {Name: "medium", Value: "high"}},
		EffortFormat: effort.FormatOpenAIChat,
	}
	plan := Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindLevel, EffortName: "low", Extension: true}, nil)
	if plan.Status != StatusOK || plan.Mode != ModeValue || plan.Value != "medium" || plan.EffectiveInfo != "value:medium" {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	if plan.Format != effort.FormatOpenAIChat {
		t.Fatalf("format=%q", plan.Format)
	}
	out := ApplyPlan(u, map[string]any{"reasoning_effort": "low"}, plan)
	if out["reasoning_effort"] != "medium" {
		t.Fatalf("ApplyPlan wrote %v, want medium (never high)", out["reasoning_effort"])
	}

	// Extension writes even when EffortEnabled is false.
	u.EffortEnabled = false
	u.Protocol = domain.Anthropic
	u.EffortFormat = ""
	u.Efforts = []domain.EffortEntry{{Name: "low", Value: "medium"}}
	plan = Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindLevel, EffortName: "low", Extension: true}, nil)
	if plan.Status != StatusOK || plan.Mode != ModeValue || plan.Value != "medium" || plan.Format != "" {
		t.Fatalf("extension with disabled switch: %+v", plan)
	}
	out = ApplyPlan(u, map[string]any{"reasoning_name": "low"}, plan)
	if out["output_config"].(map[string]any)["effort"] != "medium" {
		t.Fatalf("expected anthropic output_config.effort=medium, got %#v", out)
	}

	// Custom names are matched exactly and never coerced.
	u = domain.Upstream{
		Protocol: domain.OpenAIResponses, EffortEnabled: true, EffortFormat: effort.FormatOpenAIResponses,
		Efforts: []domain.EffortEntry{{Name: "custom", Value: "ultra"}},
	}
	plan = Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindLevel, EffortName: "custom", Extension: true}, nil)
	if plan.Value != "ultra" || plan.Status != StatusOK {
		t.Fatalf("custom name: %+v", plan)
	}
	out = ApplyPlan(u, nil, plan)
	if out["reasoning"].(map[string]any)["effort"] != "ultra" {
		t.Fatalf("custom value write: %#v", out)
	}
}

func TestPlanExplicitLevelFallbackAndClosedSets(t *testing.T) {
	base := domain.Upstream{Protocol: domain.OpenAIChat, EffortFormat: effort.FormatOpenAIChat}
	req := selection.RequestRequirements{EffortKind: selection.EffortKindLevel, EffortName: "high", Extension: true}

	u := base
	u.Capabilities.Reasoning = domain.ReasoningCapabilities{LevelsKnown: true, Levels: []string{"low", "high"}}
	plan := Plan(u, req, nil)
	if plan.Status != StatusOK || plan.Value != "high" || plan.Mode != ModeValue {
		t.Fatalf("native levels fallback: %+v", plan)
	}

	// Closed explicit Efforts mapping, not in Levels -> unsupported.
	u.Efforts = []domain.EffortEntry{{Name: "low", Value: "low"}}
	u.Capabilities.Reasoning = domain.ReasoningCapabilities{LevelsKnown: false}
	if got := Plan(u, req, nil); got.Status != StatusUnsupported || got.Dimension != "effort" {
		t.Fatalf("closed efforts missing name: %+v", got)
	}

	// Efforts empty + LevelsKnown=true but name absent -> unsupported (closed native levels).
	u.Efforts = nil
	u.Capabilities.Reasoning = domain.ReasoningCapabilities{LevelsKnown: true, Levels: []string{"low"}}
	if got := Plan(u, req, nil); got.Status != StatusUnsupported {
		t.Fatalf("closed levels missing name: %+v", got)
	}

	// Only Efforts empty and LevelsKnown=false yields unknown.
	u.Capabilities.Reasoning = domain.ReasoningCapabilities{LevelsKnown: false}
	if got := Plan(u, req, nil); got.Status != StatusUnknown || got.Dimension != "effort" {
		t.Fatalf("open unknown levels: %+v", got)
	}
}

func TestPlanBudgetNumericValueNotCoerced(t *testing.T) {
	u := domain.Upstream{
		Protocol: domain.Anthropic, EffortEnabled: true, EffortFormat: effort.FormatAnthropicBudget,
		Efforts: []domain.EffortEntry{{Name: "high", Value: "8192"}, {Name: "medium", Value: "high"}},
	}
	// Explicit name maps to numeric budget Value: ApplyPlan must emit 8192, never Coerce or 4000.
	plan := Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindLevel, EffortName: "high", Extension: true}, nil)
	if plan.Status != StatusOK || plan.Value != "8192" {
		t.Fatalf("plan=%+v", plan)
	}
	out := ApplyPlan(u, map[string]any{}, plan)
	if got := out["thinking"].(map[string]any)["budget_tokens"]; got != 8192 {
		t.Fatalf("budget_tokens=%v (%T), want 8192", got, got)
	}

	// Budget kind with non-threshold named row whose Value is numeric budget.
	bplan := Plan(u, selection.RequestRequirements{
		EffortKind: selection.EffortKindBudget, EffortName: "high", BudgetTokens: int64Ptr(8192), Extension: true,
	}, nil)
	if bplan.Status != StatusOK || bplan.Mode != ModeBudget || bplan.Value != "8192" || bplan.EffectiveInfo != "budget:8192" {
		t.Fatalf("budget plan=%+v", bplan)
	}
}

func TestPlanOffExpressibility(t *testing.T) {
	baseReq := selection.RequestRequirements{EffortKind: selection.EffortKindOff, Extension: true}

	// Normal off on Anthropic FormatAuto writes thinking.type=disabled (never low).
	u := domain.Upstream{
		Protocol: domain.Anthropic,
		Capabilities: domain.Capabilities{Reasoning: domain.ReasoningCapabilities{
			SupportsOff: domain.TriSupported,
		}},
	}
	plan := Plan(u, baseReq, nil)
	if plan.Status != StatusOK || plan.Mode != ModeOff || plan.Value != "none" || plan.EffectiveInfo != "off" {
		t.Fatalf("off plan=%+v", plan)
	}
	out := ApplyPlan(u, map[string]any{
		"reasoning_effort": "low",
		"output_config":    map[string]any{"effort": "low"},
		"thinking":         map[string]any{"type": "enabled", "budget_tokens": 5000, "display": "kept"},
	}, plan)
	thinking := out["thinking"].(map[string]any)
	if thinking["type"] != "disabled" || thinking["display"] != "kept" {
		t.Fatalf("thinking after off: %#v", thinking)
	}
	if _, ok := thinking["budget_tokens"]; ok {
		t.Fatalf("budget_tokens should be stripped: %#v", thinking)
	}
	if _, ok := out["output_config"]; ok {
		t.Fatalf("output_config should be cleaned: %#v", out)
	}

	// omit rejects off, including FormatAuto on Anthropic.
	for _, format := range []string{"", effort.FormatAnthropicEffort, effort.FormatOpenAIChat} {
		um := u
		um.EffortOff = effort.OffOmit
		um.EffortFormat = format
		if got := Plan(um, baseReq, nil); got.Status != StatusUnsupported || got.Dimension != "effort" {
			t.Fatalf("omit format=%q got %+v", format, got)
		}
	}

	// Gemini formats are no-op on none -> unsupported.
	for _, format := range []string{effort.FormatGeminiLevel, effort.FormatGeminiBudget} {
		um := u
		um.EffortFormat = format
		if got := Plan(um, baseReq, nil); got.Status != StatusUnsupported {
			t.Fatalf("gemini format=%q got %+v", format, got)
		}
	}

	// SupportsOff tri-state handling.
	for _, tc := range []struct {
		tri  domain.TriState
		want Status
	}{
		{domain.TriUnsupported, StatusUnsupported},
		{domain.TriUnknown, StatusUnknown},
		{"", StatusUnknown},
	} {
		um := u
		um.Capabilities.Reasoning.SupportsOff = tc.tri
		if got := Plan(um, baseReq, nil); got.Status != tc.want {
			t.Fatalf("supports_off=%q got %+v, want %s", tc.tri, got, tc.want)
		}
	}

	// between_tools is an allowed real close.
	ub := u
	ub.EffortOff = effort.OffBetweenTools
	pb := Plan(ub, baseReq, nil)
	if pb.Status != StatusOK {
		t.Fatalf("between_tools plan: %+v", pb)
	}
	ob := ApplyPlan(ub, map[string]any{}, pb)
	if ob["thinking"].(map[string]any)["type"] != "between_tools" {
		t.Fatalf("between_tools output: %#v", ob)
	}
}

func TestPlanNativeOffSwitchOffPassthrough(t *testing.T) {
	u := domain.Upstream{
		Protocol:      domain.Anthropic,
		EffortEnabled: false,
		EffortFormat:  effort.FormatAnthropicEffort,
		Capabilities: domain.Capabilities{Reasoning: domain.ReasoningCapabilities{
			SupportsOff: domain.TriSupported,
		}},
	}
	body := map[string]any{"thinking": map[string]any{"type": "disabled"}, "max_tokens": 1024}
	plan := Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindOff}, body)
	if plan.Status != StatusOK || plan.Mode != ModePassthrough {
		t.Fatalf("native off passthrough plan: %+v", plan)
	}
	out := ApplyPlan(u, body, plan)
	if out["thinking"].(map[string]any)["type"] != "disabled" {
		t.Fatalf("native off body mutated: %#v", out)
	}
}

func TestPlanNativeLevelSwitchStates(t *testing.T) {
	u := domain.Upstream{
		Protocol: domain.OpenAIChat, EffortEnabled: false, EffortIn: effort.FormatOpenAIChat,
		Capabilities: domain.Capabilities{Reasoning: domain.ReasoningCapabilities{
			Support: domain.TriSupported, LevelsKnown: true, Levels: []string{"low", "medium"},
		}},
	}
	req := selection.RequestRequirements{EffortKind: selection.EffortKindLevel, EffortName: "low"}
	body := map[string]any{"reasoning_effort": "low"}
	plan := Plan(u, req, body)
	if plan.Status != StatusOK || plan.Mode != ModePassthrough {
		t.Fatalf("native passthrough: %+v", plan)
	}
	if out := ApplyPlan(u, body, plan); out["reasoning_effort"] != "low" {
		t.Fatalf("passthrough modified body: %#v", out)
	}

	// Unknown levels -> unknown; missing level / support unsupported -> unsupported.
	uu := u
	uu.Capabilities.Reasoning.LevelsKnown = false
	if got := Plan(uu, req, body); got.Status != StatusUnknown || got.Dimension != "effort" {
		t.Fatalf("levels unknown: %+v", got)
	}
	uu = u
	uu.Capabilities.Reasoning.Support = domain.TriUnsupported
	if got := Plan(uu, req, body); got.Status != StatusUnsupported {
		t.Fatalf("support unsupported: %+v", got)
	}
	if got := Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindLevel, EffortName: "high"}, body); got.Status != StatusUnsupported {
		t.Fatalf("level not in native levels: %+v", got)
	}

	// Switch enabled: Read then exact Entry match, never double Coerce.
	u.EffortEnabled = true
	u.Efforts = []domain.EffortEntry{{Name: "low", Value: "medium"}, {Name: "medium", Value: "high"}}
	u.EffortFormat = effort.FormatOpenAIChat
	plan = Plan(u, req, body)
	if plan.Status != StatusOK || plan.Mode != ModeValue || plan.Value != "medium" {
		t.Fatalf("native converted level: %+v", plan)
	}
	if out := ApplyPlan(u, map[string]any{"reasoning_effort": "low"}, plan); out["reasoning_effort"] != "medium" {
		t.Fatalf("native converted ApplyPlan: %#v", out)
	}

	// Native unknown name falls back to Coerce compatibility path.
	plan = Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindLevel, EffortName: "extra-high"}, map[string]any{"reasoning_effort": "extra-high"})
	if plan.Status != StatusOK || plan.Mode != ModeValue || plan.Value != "high" {
		t.Fatalf("Coerce fallback for unknown native name: %+v", plan)
	}

	// Hit from Read with empty Efforts -> unsupported.
	ue := u
	ue.Efforts = nil
	if got := Plan(ue, req, body); got.Status != StatusUnsupported {
		t.Fatalf("empty Efforts with Read hit: %+v", got)
	}

	// Read miss (EffortIn empty) -> passthrough native levels check.
	um := u
	um.EffortIn = ""
	um.Capabilities.Reasoning.Levels = []string{"low"}
	plan = Plan(um, req, body)
	if plan.Status != StatusOK || plan.Mode != ModePassthrough {
		t.Fatalf("Read miss passthrough: %+v", plan)
	}
}

func TestPlanEnableOnly(t *testing.T) {
	// Native passthrough with switch off.
	u := domain.Upstream{
		Protocol: domain.Anthropic,
		Capabilities: domain.Capabilities{Reasoning: domain.ReasoningCapabilities{
			Support: domain.TriSupported,
		}},
	}
	body := map[string]any{"thinking": map[string]any{"type": "enabled", "display": "summarized"}}
	plan := Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindEnableOnly}, body)
	if plan.Status != StatusOK || plan.Mode != ModePassthrough {
		t.Fatalf("enable_only passthrough: %+v", plan)
	}
	if out := ApplyPlan(u, body, plan); out["thinking"].(map[string]any)["type"] != "enabled" {
		t.Fatalf("enable_only passthrough mutated body: %#v", out)
	}

	u.Capabilities.Reasoning.Support = domain.TriUnknown
	if got := Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindEnableOnly}, body); got.Status != StatusUnknown {
		t.Fatalf("enable_only unknown: %+v", got)
	}
	u.Capabilities.Reasoning.Support = domain.TriUnsupported
	if got := Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindEnableOnly}, body); got.Status != StatusUnsupported {
		t.Fatalf("enable_only unsupported: %+v", got)
	}

	// Explicit enable writes adaptive only for anthropic_adaptive or FormatAuto+Anthropic.
	u.Capabilities.Reasoning.Support = domain.TriSupported
	u.EffortFormat = effort.FormatAnthropicAdaptive
	plan = Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindEnableOnly, Extension: true}, nil)
	if plan.Status != StatusOK || plan.Mode != ModeEnable || plan.Format != effort.FormatAnthropicAdaptive {
		t.Fatalf("explicit adaptive enable: %+v", plan)
	}
	applied := ApplyPlan(u, map[string]any{"output_config": map[string]any{"effort": "high"}}, plan)
	th := applied["thinking"].(map[string]any)
	if th["type"] != "adaptive" || len(th) != 1 {
		t.Fatalf("enable thinking=%#v, want only type=adaptive (no fabricated effort)", th)
	}
	if _, ok := applied["output_config"]; ok {
		t.Fatalf("stale output_config effort not stripped: %#v", applied)
	}

	u.EffortFormat = ""
	plan = Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindEnableOnly, Extension: true}, nil)
	if plan.Status != StatusOK || plan.Mode != ModeEnable {
		t.Fatalf("FormatAuto anthropic enable: %+v", plan)
	}

	// Conservative rejection on non-expressible formats.
	for _, format := range []string{effort.FormatOpenAIChat, effort.FormatAnthropicEffort, effort.FormatAnthropicBudget} {
		u.EffortFormat = format
		if got := Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindEnableOnly, Extension: true}, nil); got.Status != StatusUnsupported {
			t.Fatalf("format=%s should reject enable_only, got %+v", format, got)
		}
	}
	u.EffortFormat = ""
	u.Protocol = domain.OpenAIChat
	if got := Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindEnableOnly, Extension: true}, nil); got.Status != StatusUnsupported {
		t.Fatalf("FormatAuto OpenAIChat should reject enable_only, got %+v", got)
	}
}

func TestPlanBudgetMappingAndAdjust(t *testing.T) {
	// Native passthrough tri-state.
	u := domain.Upstream{
		Protocol: domain.Anthropic,
		Capabilities: domain.Capabilities{Reasoning: domain.ReasoningCapabilities{
			SupportsBudget: domain.TriSupported,
		}},
	}
	body := map[string]any{"thinking": map[string]any{"type": "enabled", "budget_tokens": 3000}}
	plan := Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindBudget, BudgetTokens: int64Ptr(3000)}, body)
	if plan.Status != StatusOK || plan.Mode != ModePassthrough {
		t.Fatalf("budget passthrough: %+v", plan)
	}
	u.Capabilities.Reasoning.SupportsBudget = domain.TriUnknown
	if got := Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindBudget}, body); got.Status != StatusUnknown {
		t.Fatalf("budget unknown: %+v", got)
	}
	u.Capabilities.Reasoning.SupportsBudget = domain.TriUnsupported
	if got := Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindBudget}, body); got.Status != StatusUnsupported {
		t.Fatalf("budget unsupported: %+v", got)
	}

	// Explicit threshold rows.
	u = domain.Upstream{
		Protocol: domain.Anthropic, EffortEnabled: true, EffortIn: effort.FormatAnthropicBudget,
		EffortFormat: effort.FormatAnthropicBudget,
		Efforts: []domain.EffortEntry{
			{Name: "1024", Value: "1500"},
			{Name: "4096", Value: "5000"},
		},
	}
	// 5000 -> largest threshold <= 5000 is 4096 -> upstream budget Value 5000.
	p := Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindBudget, BudgetTokens: int64Ptr(5000)}, nil)
	if p.Status != StatusOK || p.Mode != ModeBudget || p.Value != "5000" || p.Adjusted {
		t.Fatalf("threshold 5000 plan: %+v", p)
	}
	// 2000 -> threshold 1024 -> Value 1500.
	p = Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindBudget, BudgetTokens: int64Ptr(2000)}, nil)
	if p.Value != "1500" {
		t.Fatalf("threshold 2000 plan: %+v", p)
	}
	// Below min threshold 1024 -> unsupported, never round up.
	p = Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindBudget, BudgetTokens: int64Ptr(512)}, nil)
	if p.Status != StatusUnsupported || p.Dimension != "effort" {
		t.Fatalf("below minimum threshold must be unsupported: %+v", p)
	}

	// Clamping by max_tokens sets Adjusted and matches ApplyPlan output.
	p = Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindBudget, BudgetTokens: int64Ptr(10000)}, map[string]any{"max_tokens": 4000})
	// Largest threshold <= 10000 is 4096 -> Value 5000 -> clamp to max_tokens 4000 -> 3999.
	if p.Status != StatusOK || !p.Adjusted || p.Value != "3999" || p.EffectiveInfo != "budget:3999" {
		t.Fatalf("clamped budget plan: %+v", p)
	}
	applied := ApplyPlan(u, map[string]any{"max_tokens": 4000}, p)
	if got := applied["thinking"].(map[string]any)["budget_tokens"]; got != 3999 {
		t.Fatalf("ApplyPlan budget_tokens=%v, want 3999 matching Plan.Value", got)
	}

	// max_output_tokens is honored too.
	p = Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindBudget, BudgetTokens: int64Ptr(10000)}, map[string]any{"max_output_tokens": 3000})
	if !p.Adjusted || p.Value != "2999" {
		t.Fatalf("max_output_tokens clamp: %+v", p)
	}

	// No explicit mapping -> unsupported (never default 4000).
	un := domain.Upstream{Protocol: domain.Anthropic, EffortEnabled: true, EffortFormat: effort.FormatAnthropicBudget}
	if got := Plan(un, selection.RequestRequirements{EffortKind: selection.EffortKindBudget, BudgetTokens: int64Ptr(4000), Extension: true}, nil); got.Status != StatusUnsupported {
		t.Fatalf("no explicit budget mapping must be unsupported: %+v", got)
	}

	// Named effort_budgets explicit entry works without inventing defaults.
	un.EffortBudgets = map[string]int{"high": 7777}
	p = Plan(un, selection.RequestRequirements{EffortKind: selection.EffortKindBudget, EffortName: "high", Extension: true}, nil)
	if p.Status != StatusOK || p.Value != "7777" {
		t.Fatalf("effort_budgets named lookup: %+v", p)
	}
}

func TestPlanLevelIndex(t *testing.T) {
	u := domain.Upstream{
		Protocol: domain.OpenAIChat, EffortEnabled: false, EffortFormat: effort.FormatOpenAIChat,
		Efforts: []domain.EffortEntry{
			{Name: "low", Value: "medium"},
			{Name: "medium", Value: "high"},
			{Name: "None", Value: "none"},
		},
		Capabilities: domain.Capabilities{Reasoning: domain.ReasoningCapabilities{
			SupportsOff: domain.TriSupported,
		}},
	}
	// k=0 -> none row (case-insensitive Name) -> Value none -> Mode off.
	p := Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindLevelIndex, LevelIndex: intPtr(0), Extension: true}, nil)
	if p.Status != StatusOK || p.Mode != ModeOff || p.Value != "none" {
		t.Fatalf("level_index 0: %+v", p)
	}
	// k=1 -> first row Value medium (EffortEnabled=false still writes).
	p = Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindLevelIndex, LevelIndex: intPtr(1), Extension: true}, nil)
	if p.Status != StatusOK || p.Mode != ModeValue || p.Value != "medium" {
		t.Fatalf("level_index 1: %+v", p)
	}
	// k=N valid.
	p = Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindLevelIndex, LevelIndex: intPtr(3), Extension: true}, nil)
	if p.Status != StatusOK || p.Value != "none" {
		t.Fatalf("level_index 3: %+v", p)
	}
	// k=N+1 out of range -> unsupported, never clamped to last row.
	p = Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindLevelIndex, LevelIndex: intPtr(4), Extension: true}, nil)
	if p.Status != StatusUnsupported || p.Dimension != "effort" {
		t.Fatalf("level_index out of range: %+v", p)
	}
	// Missing none row for k=0 -> unsupported.
	u.Efforts = u.Efforts[:2]
	if got := Plan(u, selection.RequestRequirements{EffortKind: selection.EffortKindLevelIndex, LevelIndex: intPtr(0), Extension: true}, nil); got.Status != StatusUnsupported {
		t.Fatalf("missing none row: %+v", got)
	}
	// Non-extension, negative and nil index rejected.
	for _, req := range []selection.RequestRequirements{
		{EffortKind: selection.EffortKindLevelIndex, LevelIndex: intPtr(1), Extension: false},
		{EffortKind: selection.EffortKindLevelIndex, LevelIndex: intPtr(-1), Extension: true},
		{EffortKind: selection.EffortKindLevelIndex, LevelIndex: nil, Extension: true},
	} {
		if got := Plan(u, req, nil); got.Status != StatusUnsupported {
			t.Fatalf("invalid level_index req %+v -> %+v", req, got)
		}
	}
}

func TestPlanPurity(t *testing.T) {
	u := domain.Upstream{
		Protocol: domain.Anthropic, EffortEnabled: true, EffortIn: effort.FormatOpenAIChat,
		EffortFormat: effort.FormatAnthropicEffort,
		Efforts:      []domain.EffortEntry{{Name: "low", Value: "medium"}},
		Capabilities: domain.Capabilities{Vision: domain.TriSupported},
	}
	body := map[string]any{
		"reasoning_effort": "low",
		"thinking":         map[string]any{"type": "enabled", "budget_tokens": 2000},
		"nested":           map[string]any{"arr": []any{"x", map[string]any{"k": 1.0}}},
	}
	before := MergeDefaults(nil, body)
	req := selection.RequestRequirements{HasImages: true, EffortKind: selection.EffortKindLevel, EffortName: "low"}
	plan := Plan(u, req, body)
	if plan.Status != StatusOK {
		t.Fatalf("unexpected plan status: %+v", plan)
	}
	if !reflect.DeepEqual(body, before) {
		t.Fatalf("Plan mutated body: before=%#v after=%#v", before, body)
	}
}
