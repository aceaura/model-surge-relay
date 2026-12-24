package capability

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/effort"
)

func routeWith(policyEnabled bool, edges ...domain.RouteUpstream) domain.Route {
	return domain.Route{
		Policy: domain.RoutePolicy{
			Policy:    domain.Policy{Enabled: policyEnabled},
			Upstreams: edges,
		},
	}
}

func edgeOf(u domain.Upstream, enabled bool) domain.RouteUpstream {
	return domain.RouteUpstream{Upstream: u, Enabled: enabled}
}

func TestAggregateRouteFilteringAndNoIdentityLeak(t *testing.T) {
	base := domain.Upstream{
		Protocol: domain.OpenAIChat, Enabled: true,
		ID: "up-secret-id-1", Name: "Secret Model Name", NativeModel: "native-secret-x",
		BaseURL: "https://secret.internal.example/v1", APIKey: "sk-supersecret",
		Capabilities: domain.Capabilities{
			Vision: domain.TriSupported,
			Reasoning: domain.ReasoningCapabilities{
				LevelsKnown: true, Levels: []string{"low", "high"},
				SupportsOff: domain.TriSupported, SupportsBudget: domain.TriUnsupported,
			},
		},
	}
	disabledEdge := edgeOf(base, false)
	disabledEdge.Upstream.ID = "disabled-edge"
	disabledUp := base
	disabledUp.ID = "disabled-upstream"
	disabledUp.Enabled = false
	otherProto := base
	otherProto.ID = "anthropic-only-id"
	otherProto.Protocol = domain.Anthropic

	r := routeWith(true,
		edgeOf(base, true),
		disabledEdge,
		edgeOf(disabledUp, true),
		edgeOf(otherProto, true),
	)
	agg := AggregateRoute(r, domain.OpenAIChat)
	if len(agg.Profiles) != 1 {
		t.Fatalf("expected 1 profile, got %d: %+v", len(agg.Profiles), agg)
	}
	raw, err := json.Marshal(agg)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"up-secret-id-1", "Secret Model Name", "native-secret-x", "secret.internal.example", "sk-supersecret", "disabled-edge", "disabled-upstream", "anthropic-only-id"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("aggregate leaked %q: %s", forbidden, string(raw))
		}
	}

	// Policy disabled -> empty aggregate with non-nil profiles slice.
	pDisabled := AggregateRoute(routeWith(false, edgeOf(base, true)), domain.OpenAIChat)
	if pDisabled.Profiles == nil || len(pDisabled.Profiles) != 0 {
		t.Fatalf("policy disabled profiles=%#v", pDisabled.Profiles)
	}
	if pDisabled.Common.Levels != nil || pDisabled.Common.LevelsKnown || pDisabled.Common.EffortNames != nil {
		t.Fatalf("policy disabled common=%+v", pDisabled.Common)
	}
	pRaw, _ := json.Marshal(pDisabled)
	if !strings.Contains(string(pRaw), `"profiles":[]`) {
		t.Fatalf("expected JSON profiles:[], got %s", pRaw)
	}
}

func TestAggregateRouteTuplesNotCartesianAndCommonRules(t *testing.T) {
	a := domain.Upstream{
		Protocol: domain.OpenAIChat, Enabled: true, EffortFormat: effort.FormatOpenAIChat,
		Efforts: []domain.EffortEntry{{Name: "low", Value: "low"}, {Name: "high", Value: "high"}},
		Capabilities: domain.Capabilities{
			Vision: domain.TriSupported,
			Reasoning: domain.ReasoningCapabilities{
				LevelsKnown: true, Levels: []string{"high", "low", "low"},
				SupportsOff: domain.TriSupported, SupportsBudget: domain.TriSupported,
			},
		},
	}
	b := domain.Upstream{
		Protocol: domain.OpenAIChat, Enabled: true, EffortFormat: effort.FormatOpenAIChat,
		Efforts: []domain.EffortEntry{{Name: "low", Value: "low"}},
		Capabilities: domain.Capabilities{
			Vision: domain.TriUnsupported,
			Reasoning: domain.ReasoningCapabilities{
				LevelsKnown: true, Levels: []string{"low"},
				SupportsOff: domain.TriSupported, SupportsBudget: domain.TriUnsupported,
			},
		},
	}
	// Include a duplicate of A to verify dedup, plus reversed order.
	agg1 := AggregateRoute(routeWith(true, edgeOf(b, true), edgeOf(a, true), edgeOf(a, true)), domain.OpenAIChat)
	agg2 := AggregateRoute(routeWith(true, edgeOf(a, true), edgeOf(b, true)), domain.OpenAIChat)
	if !reflect.DeepEqual(agg1, agg2) {
		t.Fatalf("aggregate depends on member declaration order: %#v vs %#v", agg1, agg2)
	}
	if len(agg1.Profiles) != 2 {
		t.Fatalf("expected exactly 2 deduped tuples, got %d: %+v", len(agg1.Profiles), agg1.Profiles)
	}

	// Real tuples exist, cross-products like vision=unsupported + levels=[high] must NOT.
	foundA, foundB := false, false
	for _, p := range agg1.Profiles {
		if p.Vision == "supported" && reflect.DeepEqual(p.Levels, []string{"high", "low"}) {
			foundA = true
		}
		if p.Vision == "unsupported" && reflect.DeepEqual(p.Levels, []string{"low"}) {
			foundB = true
		}
		if p.Vision == "unsupported" && containsString(p.Levels, "high") {
			t.Fatalf("cartesian product tuple leaked: %+v", p)
		}
	}
	if !foundA || !foundB {
		t.Fatalf("missing expected real tuples A=%v B=%v: %+v", foundA, foundB, agg1.Profiles)
	}

	// Common: vision mixed, supports_off supported, supports_budget mixed, levels intersection [low].
	if agg1.Common.Vision != "mixed" {
		t.Fatalf("common vision=%q, want mixed", agg1.Common.Vision)
	}
	if agg1.Common.SupportsOff != "supported" {
		t.Fatalf("common supports_off=%q, want supported", agg1.Common.SupportsOff)
	}
	if agg1.Common.SupportsBudget != "mixed" {
		t.Fatalf("common supports_budget=%q, want mixed", agg1.Common.SupportsBudget)
	}
	if !agg1.Common.LevelsKnown || !reflect.DeepEqual(agg1.Common.Levels, []string{"low"}) {
		t.Fatalf("common levels=%+v, want [low]", agg1.Common)
	}

	// Effort names: closed Efforts restrict names to what Plan accepts.
	for _, p := range agg1.Profiles {
		if !p.EffortNamesKnown {
			t.Fatalf("expected EffortNamesKnown=true: %+v", p)
		}
	}
	// A probes: low->low OK, high->high OK, none -> SupportsOff supported + format openai_chat -> OK.
	// So A effort_names should contain low and high; B closed to low only.
	if !containsString(agg1.Common.EffortNames, "low") || containsString(agg1.Common.EffortNames, "high") {
		t.Fatalf("common effort_names should intersect to [low] subset: %#v", agg1.Common.EffortNames)
	}
	if !agg1.Common.EffortNamesKnown {
		t.Fatalf("common effort_names_known should be true")
	}
}

func TestAggregateCommonUnknownAndIntersectionRules(t *testing.T) {
	// Unknown tri-state wins over mixed supported/unsupported.
	mk := func(vision domain.TriState, levelsKnown bool, levels []string) domain.Upstream {
		return domain.Upstream{
			Protocol: domain.OpenAIChat, Enabled: true, EffortFormat: effort.FormatOpenAIChat,
			Capabilities: domain.Capabilities{
				Vision: vision,
				Reasoning: domain.ReasoningCapabilities{
					LevelsKnown: levelsKnown, Levels: levels,
					SupportsOff: domain.TriUnknown, SupportsBudget: domain.TriUnsupported,
				},
			},
		}
	}
	u1 := mk(domain.TriSupported, true, []string{"low"})
	u2 := mk(domain.TriUnsupported, true, []string{"high"})
	u3 := mk(domain.TriUnknown, false, nil)

	agg := AggregateRoute(routeWith(true, edgeOf(u1, true), edgeOf(u2, true)), domain.OpenAIChat)
	if agg.Common.Vision != "mixed" {
		t.Fatalf("supported+unsupported should be mixed, got %s", agg.Common.Vision)
	}
	if agg.Common.SupportsOff != "unknown" || agg.Common.SupportsBudget != "unsupported" {
		t.Fatalf("unexpected common tri-states: %+v", agg.Common)
	}
	// Disjoint known levels -> known=true, empty non-nil [].
	if !agg.Common.LevelsKnown || agg.Common.Levels == nil || len(agg.Common.Levels) != 0 {
		t.Fatalf("expected empty non-nil intersection, got %+v", agg.Common)
	}
	if raw, _ := json.Marshal(agg.Common); !strings.Contains(string(raw), `"levels":[]`) {
		t.Fatalf("expected levels:[] in JSON, got %s", string(raw))
	}

	aggU := AggregateRoute(routeWith(true, edgeOf(u1, true), edgeOf(u3, true)), domain.OpenAIChat)
	if aggU.Common.Vision != "unknown" {
		t.Fatalf("supported+unknown should be unknown, got %s", aggU.Common.Vision)
	}
	if aggU.Common.LevelsKnown || aggU.Common.Levels != nil {
		t.Fatalf("partially unknown levels must give Known=false, nil slice: %+v", aggU.Common)
	}
	if aggU.Common.EffortNamesKnown || aggU.Common.EffortNames != nil {
		t.Fatalf("expected unknown effort_names: %+v", aggU.Common)
	}
	if raw, _ := json.Marshal(aggU.Common); !strings.Contains(string(raw), `"levels":null`) {
		t.Fatalf("expected levels:null in JSON, got %s", string(raw))
	}
}

func TestProfileEffortNamesCustomMapping(t *testing.T) {
	u := domain.Upstream{
		Protocol: domain.OpenAIChat, Enabled: true, EffortFormat: effort.FormatOpenAIChat,
		Efforts: []domain.EffortEntry{{Name: "turbo", Value: "high"}, {Name: "low", Value: "low"}},
	}
	agg := AggregateRoute(routeWith(true, edgeOf(u, true)), domain.OpenAIChat)
	p := agg.Profiles[0]
	if !p.EffortNamesKnown || p.EffortNames == nil {
		t.Fatalf("expected known effort names: %+v", p)
	}
	if !containsString(p.EffortNames, "turbo") || !containsString(p.EffortNames, "low") {
		t.Fatalf("custom mapping name missing from effort_names: %#v", p.EffortNames)
	}
	// Closed mapping: unrelated standard names not in Efforts/Levels are rejected by Plan.
	if containsString(p.EffortNames, "minimal") {
		t.Fatalf("closed mapping should not admit unmapped minimal: %#v", p.EffortNames)
	}
	// Sorted stable.
	for i := 1; i < len(p.EffortNames); i++ {
		if p.EffortNames[i-1] >= p.EffortNames[i] {
			t.Fatalf("effort_names not sorted unique: %#v", p.EffortNames)
		}
	}
}
