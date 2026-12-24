package router

import (
	"reflect"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

func TestCapabilityFilterNeverResurrectsAcrossAllModes(t *testing.T) {
	route := capabilityRoute()
	modes := []domain.SelectionOrder{
		domain.OrderFailover, domain.OrderRoundRobin, domain.OrderRandom,
		domain.OrderWeightedRandom, domain.OrderWeightedRoundRobin, domain.OrderLeastInflight,
		domain.OrderAdaptive, domain.OrderQuotaAware, domain.OrderCostFirst,
		domain.OrderSessionAffinity, domain.OrderRuleBased, domain.OrderStickyFailover,
	}
	cases := []struct {
		name string
		req  selection.RequestRequirements
		want []string
	}{
		{name: "no requirements", req: selection.RequestRequirements{EffortKind: selection.EffortKindNone}, want: []string{"A", "B", "C"}},
		{name: "image", req: selection.RequestRequirements{HasImages: true, ImageCount: 1, EffortKind: selection.EffortKindNone}, want: []string{"A", "C"}},
		{name: "low", req: selection.RequestRequirements{EffortKind: selection.EffortKindLevel, EffortName: "low", Extension: true}, want: []string{"A", "B"}},
		{name: "image low", req: selection.RequestRequirements{HasImages: true, ImageCount: 1, EffortKind: selection.EffortKindLevel, EffortName: "low", Extension: true}, want: []string{"A"}},
		{name: "image medium", req: selection.RequestRequirements{HasImages: true, ImageCount: 1, EffortKind: selection.EffortKindLevel, EffortName: "medium", Extension: true}, want: []string{"C"}},
		{name: "impossible pair", req: selection.RequestRequirements{HasImages: true, ImageCount: 1, EffortKind: selection.EffortKindLevel, EffortName: "xhigh", Extension: true}, want: []string{}},
	}
	for _, mode := range modes {
		t.Run(string(mode), func(t *testing.T) {
			route.Policy.Policy.Mode = mode
			for _, tc := range cases {
				options := SelectionOptions{
					Request: selection.RequestFacts{Protocol: string(domain.OpenAIChat), Body: map[string]any{"model": "public"}, Requirements: tc.req},
					Seed:    7, Offset: 1, ActiveUpstreamID: "B", Inflight: map[string]int64{"A": 3, "B": 0, "C": 1},
				}
				got := Select(route, map[string]domain.Runtime{}, domain.OpenAIChat, map[string]bool{}, options)
				ids := make([]string, 0, len(got.Candidates))
				for _, candidate := range got.Candidates {
					ids = append(ids, candidate.Upstream.Name)
				}
				allowed := map[string]bool{}
				for _, id := range tc.want {
					allowed[id] = true
				}
				seen := map[string]bool{}
				for _, id := range ids {
					if !allowed[id] || seen[id] {
						t.Fatalf("%s leaked disallowed or duplicate candidate %s: %v", tc.name, id, ids)
					}
					seen[id] = true
				}
				if tc.name == "impossible pair" && len(ids) != 0 {
					t.Fatalf("impossible pair must not return candidates: %v", ids)
				}
				if tc.name == "impossible pair" && len(got.Excluded) == 0 {
					t.Fatal("impossible pair lost capability exclusions")
				}
			}
		})
	}
}

func TestNoCapabilityRequirementPreservesCandidates(t *testing.T) {
	route := capabilityRoute()
	got := Select(route, map[string]domain.Runtime{}, domain.OpenAIChat, nil, SelectionOptions{Request: selection.RequestFacts{Requirements: selection.RequestRequirements{EffortKind: selection.EffortKindNone}}})
	ids := make([]string, 0, len(got.Candidates))
	for _, item := range got.Candidates {
		ids = append(ids, item.Upstream.Name)
	}
	if !reflect.DeepEqual(ids, []string{"A", "B", "C"}) {
		t.Fatalf("candidates = %v", ids)
	}
}

func capabilityRoute() domain.Route {
	member := func(name string, vision domain.TriState, levels []string, effortEntries ...domain.EffortEntry) domain.RouteUpstream {
		return domain.RouteUpstream{Enabled: true, Position: map[string]int{"A": 0, "B": 1, "C": 2}[name], Weight: 1, Upstream: domain.Upstream{
			ID: name, Name: name, Protocol: domain.OpenAIChat, Enabled: true, NativeModel: name,
			Capabilities: domain.Capabilities{Vision: vision, Reasoning: domain.ReasoningCapabilities{
				Support: domain.TriSupported, LevelsKnown: true, Levels: levels, SupportsOff: domain.TriSupported, SupportsBudget: domain.TriSupported,
			}},
			EffortEnabled: true, EffortFormat: "openai_chat", EffortIn: "openai_chat", Efforts: effortEntries,
		}}
	}
	return domain.Route{
		Downstream: domain.Downstream{ID: "d1", Name: "public", Enabled: true},
		Policy: domain.RoutePolicy{Policy: domain.Policy{ID: "p1", Name: "pool", Enabled: true, Mode: domain.OrderFailover},
			Upstreams: []domain.RouteUpstream{
				member("A", domain.TriSupported, []string{"low", "high"}, domain.EffortEntry{Name: "low", Value: "low"}, domain.EffortEntry{Name: "high", Value: "high"}),
				member("B", domain.TriUnsupported, []string{"low"}, domain.EffortEntry{Name: "low", Value: "low"}),
				member("C", domain.TriSupported, []string{"medium"}, domain.EffortEntry{Name: "medium", Value: "medium"}),
			}},
	}
}
