package router

import (
	"reflect"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func testUpstream(id string, protocol domain.Protocol) domain.Upstream {
	return domain.Upstream{ID: id, Name: id, Protocol: protocol, Enabled: true}
}

func testRouteUpstream(id string, position int) domain.RouteUpstream {
	return domain.RouteUpstream{Upstream: testUpstream(id, domain.OpenAIChat), Enabled: true, Position: position}
}

func testRoute(mode domain.StrategyMode, upstreams ...domain.RouteUpstream) domain.Route {
	return domain.Route{
		Downstream: domain.Downstream{Enabled: true},
		Policy: domain.RoutePolicy{
			Policy:    domain.Policy{ID: "policy", Name: "policy", Enabled: true, Mode: mode},
			Upstreams: upstreams,
		},
	}
}

func candidateIDs(selection Selection) []string {
	ids := make([]string, 0, len(selection.Candidates))
	for _, candidate := range selection.Candidates {
		ids = append(ids, candidate.Upstream.ID)
	}
	return ids
}

func TestSelectAtFailoverSortsByMemberPosition(t *testing.T) {
	route := testRoute(domain.StrategyFailover,
		testRouteUpstream("z", 9), testRouteUpstream("y", 3), testRouteUpstream("a", 1))

	got := SelectAt(route, nil, domain.OpenAIChat, nil, SelectionOptions{Offset: 99}, time.Now())
	want := []Candidate{
		{Upstream: testUpstream("a", domain.OpenAIChat), PolicyID: "policy", PolicyName: "policy", UpstreamPosition: 1},
		{Upstream: testUpstream("y", domain.OpenAIChat), PolicyID: "policy", PolicyName: "policy", UpstreamPosition: 3},
		{Upstream: testUpstream("z", domain.OpenAIChat), PolicyID: "policy", PolicyName: "policy", UpstreamPosition: 9},
	}
	if !reflect.DeepEqual(got.Candidates, want) || len(got.Excluded) != 0 {
		t.Fatalf("selection = %+v, want %+v", got, want)
	}
}

func TestSelectAtRoundRobinRotatesAfterFiltering(t *testing.T) {
	route := testRoute(domain.StrategyRoundRobin,
		testRouteUpstream("a", 0), testRouteUpstream("b", 1),
		testRouteUpstream("c", 2), testRouteUpstream("d", 3))
	disabled := route.Policy.Upstreams[1].Upstream
	disabled.Enabled = false
	route.Policy.Upstreams[1].Upstream = disabled

	// Eligible members are [a c d]. Offset 5 therefore starts at d;
	// taking the modulo before filtering would produce a different order.
	got := SelectAt(route, nil, domain.OpenAIChat, nil, SelectionOptions{Offset: 5}, time.Now())
	if ids := candidateIDs(got); !reflect.DeepEqual(ids, []string{"d", "a", "c"}) {
		t.Fatalf("candidate IDs = %v, want [d a c]", ids)
	}
	if len(got.Excluded) != 1 || got.Excluded[0].UpstreamID != "b" || got.Excluded[0].Reason != Disabled {
		t.Fatalf("excluded = %+v", got.Excluded)
	}
}

func TestSelectAtCustomOrderControlsRotation(t *testing.T) {
	route := testRoute(domain.StrategyCustom,
		testRouteUpstream("a", 0), testRouteUpstream("b", 1), testRouteUpstream("c", 2))
	route.Policy.Policy.Custom = &domain.CustomStrategy{
		Order: domain.OrderRoundRobin, MaxAttempts: 2,
		RetryOn: []domain.RetryCondition{domain.RetryTransport},
	}
	got := SelectAt(route, nil, domain.OpenAIChat, nil, SelectionOptions{Offset: 2}, time.Now())
	if ids := candidateIDs(got); !reflect.DeepEqual(ids, []string{"c", "a", "b"}) {
		t.Fatalf("custom round-robin IDs = %v", ids)
	}

	route.Policy.Policy.Custom.Order = domain.OrderFailover
	got = SelectAt(route, nil, domain.OpenAIChat, nil, SelectionOptions{Offset: 2}, time.Now())
	if ids := candidateIDs(got); !reflect.DeepEqual(ids, []string{"a", "b", "c"}) {
		t.Fatalf("custom failover IDs = %v", ids)
	}
}

func TestSelectAtRoundRobinEmptySingleAndNegativeOffsetsAreSafe(t *testing.T) {
	empty := testRoute(domain.StrategyRoundRobin)
	got := SelectAt(empty, nil, domain.OpenAIChat, nil, SelectionOptions{Offset: 8}, time.Now())
	if got.Candidates == nil || got.Excluded == nil || len(got.Candidates) != 0 {
		t.Fatalf("empty selection = %+v", got)
	}

	single := testRoute(domain.StrategyRoundRobin, testRouteUpstream("only", 0))
	for _, offset := range []int64{0, 1, -1} {
		got = SelectAt(single, nil, domain.OpenAIChat, nil, SelectionOptions{Offset: offset}, time.Now())
		if ids := candidateIDs(got); !reflect.DeepEqual(ids, []string{"only"}) {
			t.Fatalf("offset %d candidate IDs = %v", offset, ids)
		}
	}
}

func TestSelectAtExclusions(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	future := now.Add(time.Minute)
	past := now.Add(-time.Second)
	tests := []struct {
		name   string
		mutate func(*domain.Route)
		states map[string]domain.Runtime
		tried  map[string]bool
		want   ExcludeReason
	}{
		{name: "policy disabled", mutate: func(route *domain.Route) { route.Policy.Policy.Enabled = false }, want: PolicyDisabled},
		{name: "member disabled", mutate: func(route *domain.Route) { route.Policy.Upstreams[0].Enabled = false }, want: BindingDisabled},
		{name: "upstream disabled", mutate: func(route *domain.Route) { route.Policy.Upstreams[0].Upstream.Enabled = false }, want: Disabled},
		{name: "protocol mismatch", mutate: func(route *domain.Route) { route.Policy.Upstreams[0].Upstream.Protocol = domain.Anthropic }, want: ProtocolMismatch},
		{name: "cooling", states: map[string]domain.Runtime{"upstream": {UpstreamID: "upstream", CoolingUntil: &future}}, want: Cooling},
		{name: "already tried", tried: map[string]bool{"upstream": true}, want: AlreadyTried},
		{name: "expired cooling is eligible", states: map[string]domain.Runtime{"upstream": {UpstreamID: "upstream", CoolingUntil: &past}}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			route := testRoute(domain.StrategyFailover, testRouteUpstream("upstream", 11))
			if test.mutate != nil {
				test.mutate(&route)
			}
			got := SelectAt(route, test.states, domain.OpenAIChat, test.tried, SelectionOptions{}, now)
			if got.Candidates == nil || got.Excluded == nil {
				t.Fatalf("selection slices must be non-nil: %+v", got)
			}
			if test.want == "" {
				if len(got.Candidates) != 1 || len(got.Excluded) != 0 {
					t.Fatalf("selection = %+v, want one eligible candidate", got)
				}
				return
			}
			wantExcluded := []Excluded{{
				UpstreamID: "upstream", Name: "upstream", PolicyID: "policy", PolicyName: "policy", Reason: test.want,
			}}
			if len(got.Candidates) != 0 || !reflect.DeepEqual(got.Excluded, wantExcluded) {
				t.Fatalf("selection = %+v, want exclusion %+v", got, wantExcluded)
			}
		})
	}
}

func TestSelectAtStableTieBreak(t *testing.T) {
	first := testRouteUpstream("2", 0)
	first.Upstream.Name = "same"
	second := testRouteUpstream("1", 0)
	second.Upstream.Name = "same"
	route := testRoute(domain.StrategyFailover, first, second)
	got := SelectAt(route, nil, domain.OpenAIChat, nil, SelectionOptions{}, time.Now())
	if ids := candidateIDs(got); !reflect.DeepEqual(ids, []string{"1", "2"}) {
		t.Fatalf("unstable upstream order: %v", ids)
	}
}

func TestSupportedProtocolsDerivesEffectivePolicyMembers(t *testing.T) {
	newRoute := func() domain.Route {
		disabledEdge := testRouteUpstream("disabled-edge", 3)
		disabledEdge.Enabled = false
		disabledUpstream := testRouteUpstream("disabled-upstream", 4)
		disabledUpstream.Upstream.Enabled = false
		disabledUpstream.Upstream.Protocol = domain.Anthropic
		return testRoute(domain.StrategyFailover,
			domain.RouteUpstream{Upstream: testUpstream("responses", domain.OpenAIResponses), Enabled: true, Position: 0},
			testRouteUpstream("chat", 1),
			domain.RouteUpstream{Upstream: testUpstream("anthropic", domain.Anthropic), Enabled: true, Position: 2},
			disabledEdge, disabledUpstream,
		)
	}

	got := SupportedProtocols(newRoute())
	want := []domain.Protocol{domain.OpenAIChat, domain.OpenAIResponses, domain.Anthropic}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("protocols = %v, want %v", got, want)
	}

	route := newRoute()
	route.Downstream.Enabled = false
	if got := SupportedProtocols(route); len(got) != 0 || got == nil {
		t.Fatalf("disabled downstream protocols = %v", got)
	}
	route = newRoute()
	route.Policy.Policy.Enabled = false
	if got := SupportedProtocols(route); len(got) != 0 || got == nil {
		t.Fatalf("disabled policy protocols = %v", got)
	}
}
