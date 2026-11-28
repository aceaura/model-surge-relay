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

func testRouteGroup(id string, position int, upstreams ...domain.RouteUpstream) domain.RouteGroup {
	return domain.RouteGroup{
		Group:     domain.Group{ID: id, Name: id, Enabled: true},
		Enabled:   true,
		Position:  position,
		Upstreams: upstreams,
	}
}

func candidateIDs(selection Selection) []string {
	ids := make([]string, 0, len(selection.Candidates))
	for _, candidate := range selection.Candidates {
		ids = append(ids, candidate.Upstream.ID)
	}
	return ids
}

func TestSelectAtOrdersGroupBindingsThenUpstreamBindings(t *testing.T) {
	route := domain.Route{Groups: []domain.RouteGroup{
		testRouteGroup("late", 20,
			testRouteUpstream("z", 9),
			testRouteUpstream("y", 3),
		),
		testRouteGroup("early", 10,
			testRouteUpstream("b", 8),
			testRouteUpstream("a", 4),
		),
	}}

	got := SelectAt(route, nil, domain.OpenAIChat, nil, time.Now())
	want := []Candidate{
		{Upstream: testUpstream("a", domain.OpenAIChat), GroupID: "early", GroupName: "early", GroupPosition: 10, UpstreamPosition: 4},
		{Upstream: testUpstream("b", domain.OpenAIChat), GroupID: "early", GroupName: "early", GroupPosition: 10, UpstreamPosition: 8},
		{Upstream: testUpstream("y", domain.OpenAIChat), GroupID: "late", GroupName: "late", GroupPosition: 20, UpstreamPosition: 3},
		{Upstream: testUpstream("z", domain.OpenAIChat), GroupID: "late", GroupName: "late", GroupPosition: 20, UpstreamPosition: 9},
	}
	if !reflect.DeepEqual(got.Candidates, want) {
		t.Fatalf("candidates = %+v, want %+v", got.Candidates, want)
	}
	if len(got.Excluded) != 0 {
		t.Fatalf("excluded = %+v, want none", got.Excluded)
	}
}

func TestSelectAtSharedUpstreamAppearsAndIsTriedOnlyOnce(t *testing.T) {
	newRoute := func() domain.Route {
		return domain.Route{Groups: []domain.RouteGroup{
			testRouteGroup("second", 20,
				testRouteUpstream("shared", 0),
				testRouteUpstream("second-only", 1),
			),
			testRouteGroup("first", 10, testRouteUpstream("shared", 5)),
		}}
	}

	t.Run("eligible", func(t *testing.T) {
		got := SelectAt(newRoute(), nil, domain.OpenAIChat, nil, time.Now())
		if ids := candidateIDs(got); !reflect.DeepEqual(ids, []string{"shared", "second-only"}) {
			t.Fatalf("candidate IDs = %v, want shared once followed by second-only", ids)
		}
		shared := got.Candidates[0]
		if shared.GroupID != "first" || shared.GroupPosition != 10 || shared.UpstreamPosition != 5 {
			t.Fatalf("shared upstream did not retain its first binding: %+v", shared)
		}
		if len(got.Excluded) != 0 {
			t.Fatalf("shared upstream was considered more than once: %+v", got.Excluded)
		}
	})

	t.Run("already tried", func(t *testing.T) {
		got := SelectAt(newRoute(), nil, domain.OpenAIChat, map[string]bool{"shared": true}, time.Now())
		if ids := candidateIDs(got); !reflect.DeepEqual(ids, []string{"second-only"}) {
			t.Fatalf("candidate IDs = %v, want second-only", ids)
		}
		wantExcluded := []Excluded{{
			UpstreamID: "shared", Name: "shared", GroupID: "first", GroupName: "first", Reason: AlreadyTried,
		}}
		if !reflect.DeepEqual(got.Excluded, wantExcluded) {
			t.Fatalf("excluded = %+v, want one first-binding attempt %+v", got.Excluded, wantExcluded)
		}
	})
}

func TestSelectAtDisabledFirstBindingDoesNotSuppressLaterEnabledSharedUpstream(t *testing.T) {
	for _, mode := range []string{"downstream_binding", "group", "upstream_binding"} {
		t.Run(mode, func(t *testing.T) {
			disabled := testRouteUpstream("shared", 0)
			disabled.Enabled = mode != "upstream_binding"
			first := testRouteGroup("first", 0, disabled)
			first.Enabled = mode != "downstream_binding"
			first.Group.Enabled = mode != "group"
			route := domain.Route{Groups: []domain.RouteGroup{
				first,
				testRouteGroup("second", 1, testRouteUpstream("shared", 0)),
			}}
			got := SelectAt(route, nil, domain.OpenAIChat, nil, time.Now())
			if len(got.Candidates) != 1 || got.Candidates[0].GroupID != "second" {
				t.Fatalf("disabled first path suppressed later enabled binding: %+v", got)
			}
			if len(got.Excluded) != 1 || got.Excluded[0].GroupID != "first" {
				t.Fatalf("disabled first path exclusion = %+v", got.Excluded)
			}
		})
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
		{
			name: "downstream group binding disabled",
			mutate: func(route *domain.Route) {
				route.Groups[0].Enabled = false
			},
			want: BindingDisabled,
		},
		{
			name: "group disabled",
			mutate: func(route *domain.Route) {
				route.Groups[0].Group.Enabled = false
			},
			want: GroupDisabled,
		},
		{
			name: "group upstream binding disabled",
			mutate: func(route *domain.Route) {
				route.Groups[0].Upstreams[0].Enabled = false
			},
			want: BindingDisabled,
		},
		{
			name: "upstream disabled",
			mutate: func(route *domain.Route) {
				route.Groups[0].Upstreams[0].Upstream.Enabled = false
			},
			want: Disabled,
		},
		{
			name: "protocol mismatch",
			mutate: func(route *domain.Route) {
				route.Groups[0].Upstreams[0].Upstream.Protocol = domain.Anthropic
			},
			want: ProtocolMismatch,
		},
		{
			name:   "cooling",
			states: map[string]domain.Runtime{"upstream": {UpstreamID: "upstream", CoolingUntil: &future}},
			want:   Cooling,
		},
		{
			name:  "already tried",
			tried: map[string]bool{"upstream": true},
			want:  AlreadyTried,
		},
		{
			name:   "expired cooling is eligible",
			states: map[string]domain.Runtime{"upstream": {UpstreamID: "upstream", CoolingUntil: &past}},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			route := domain.Route{Groups: []domain.RouteGroup{
				testRouteGroup("group", 7, testRouteUpstream("upstream", 11)),
			}}
			if test.mutate != nil {
				test.mutate(&route)
			}
			got := SelectAt(route, test.states, domain.OpenAIChat, test.tried, now)
			if got.Candidates == nil || got.Excluded == nil {
				t.Fatalf("selection slices must be non-nil: %+v", got)
			}
			if test.want == "" {
				want := []Candidate{{
					Upstream: testUpstream("upstream", domain.OpenAIChat), GroupID: "group", GroupName: "group",
					GroupPosition: 7, UpstreamPosition: 11,
				}}
				if !reflect.DeepEqual(got.Candidates, want) || len(got.Excluded) != 0 {
					t.Fatalf("selection = %+v, want eligible candidate %+v", got, want)
				}
				return
			}
			if len(got.Candidates) != 0 {
				t.Fatalf("candidates = %+v, want none", got.Candidates)
			}
			wantExcluded := []Excluded{{
				UpstreamID: "upstream", Name: "upstream", GroupID: "group", GroupName: "group", Reason: test.want,
			}}
			if !reflect.DeepEqual(got.Excluded, wantExcluded) {
				t.Fatalf("excluded = %+v, want %+v", got.Excluded, wantExcluded)
			}
		})
	}
}

func TestSelectAtStableTieBreakAndExhaustedArrays(t *testing.T) {
	first := testRouteUpstream("2", 0)
	first.Upstream.Name = "same"
	second := testRouteUpstream("1", 0)
	second.Upstream.Name = "same"
	route := domain.Route{Groups: []domain.RouteGroup{testRouteGroup("group", 0, first, second)}}

	got := SelectAt(route, nil, domain.OpenAIChat, nil, time.Now())
	if ids := candidateIDs(got); !reflect.DeepEqual(ids, []string{"1", "2"}) {
		t.Fatalf("unstable upstream order: %v", ids)
	}
	got = SelectAt(route, nil, domain.Anthropic, nil, time.Now())
	if len(got.Candidates) != 0 || len(got.Excluded) != 2 || got.Candidates == nil || got.Excluded == nil {
		t.Fatalf("exhausted selection must have non-empty exclusions and non-nil arrays: %+v", got)
	}
}

func TestSupportedProtocolsDerivesEffectiveBindings(t *testing.T) {
	newRoute := func() domain.Route {
		disabledEdge := testRouteUpstream("disabled-edge", 3)
		disabledEdge.Enabled = false
		disabledUpstream := testRouteUpstream("disabled-upstream", 4)
		disabledUpstream.Upstream.Enabled = false
		disabledUpstream.Upstream.Protocol = domain.Anthropic
		return domain.Route{
			Downstream: domain.Downstream{Enabled: true},
			Groups: []domain.RouteGroup{
				testRouteGroup("active", 0,
					domain.RouteUpstream{Upstream: testUpstream("responses", domain.OpenAIResponses), Enabled: true, Position: 0},
					testRouteUpstream("chat", 1),
					domain.RouteUpstream{Upstream: testUpstream("anthropic", domain.Anthropic), Enabled: true, Position: 2},
					disabledEdge,
					disabledUpstream,
				),
				testRouteGroup("duplicate", 1, testRouteUpstream("chat", 0)),
			},
		}
	}

	t.Run("canonical order and deduplication", func(t *testing.T) {
		got := SupportedProtocols(newRoute())
		want := []domain.Protocol{domain.OpenAIChat, domain.OpenAIResponses, domain.Anthropic}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("protocols = %v, want %v", got, want)
		}
	})

	t.Run("disabled downstream", func(t *testing.T) {
		route := newRoute()
		route.Downstream.Enabled = false
		if got := SupportedProtocols(route); len(got) != 0 || got == nil {
			t.Fatalf("protocols = %v, want non-nil empty slice", got)
		}
	})

	t.Run("no effective bindings", func(t *testing.T) {
		bindingDisabled := testRouteGroup("binding-disabled", 0, testRouteUpstream("chat", 0))
		bindingDisabled.Enabled = false
		groupDisabled := testRouteGroup("group-disabled", 1, domain.RouteUpstream{
			Upstream: testUpstream("responses", domain.OpenAIResponses), Enabled: true,
		})
		groupDisabled.Group.Enabled = false
		edgeDisabled := testRouteGroup("edge-disabled", 2, domain.RouteUpstream{
			Upstream: testUpstream("anthropic", domain.Anthropic), Enabled: false,
		})
		upstreamDisabled := testRouteGroup("upstream-disabled", 3, testRouteUpstream("chat-disabled", 0))
		upstreamDisabled.Upstreams[0].Upstream.Enabled = false
		route := domain.Route{
			Downstream: domain.Downstream{Enabled: true},
			Groups:     []domain.RouteGroup{bindingDisabled, groupDisabled, edgeDisabled, upstreamDisabled},
		}
		if got := SupportedProtocols(route); len(got) != 0 || got == nil {
			t.Fatalf("protocols = %v, want non-nil empty slice", got)
		}
	})
}
