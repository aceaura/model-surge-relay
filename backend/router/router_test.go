package router

import (
	"reflect"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

func testUpstream(id string, protocol domain.Protocol) domain.Upstream {
	return domain.Upstream{ID: id, Name: id, Protocol: protocol, Enabled: true}
}

func testRouteUpstream(id string, position int) domain.RouteUpstream {
	return domain.RouteUpstream{Upstream: testUpstream(id, domain.OpenAIChat), Enabled: true, Position: position}
}

func testRoute(mode domain.SelectionOrder, upstreams ...domain.RouteUpstream) domain.Route {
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
	route := testRoute(domain.OrderFailover,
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
	route := testRoute(domain.OrderRoundRobin,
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

func TestSelectAtModeControlsRotationWithSharedConfig(t *testing.T) {
	route := testRoute(domain.OrderRoundRobin,
		testRouteUpstream("a", 0), testRouteUpstream("b", 1), testRouteUpstream("c", 2))
	route.Policy.Policy.Config = &domain.StrategyConfig{
		MaxAttempts: 2,
		RetryOn:     []domain.RetryCondition{domain.RetryTransport},
	}
	got := SelectAt(route, nil, domain.OpenAIChat, nil, SelectionOptions{Offset: 2}, time.Now())
	if ids := candidateIDs(got); !reflect.DeepEqual(ids, []string{"c", "a", "b"}) {
		t.Fatalf("configured round-robin IDs = %v", ids)
	}

	route.Policy.Policy.Mode = domain.OrderFailover
	got = SelectAt(route, nil, domain.OpenAIChat, nil, SelectionOptions{Offset: 2}, time.Now())
	if ids := candidateIDs(got); !reflect.DeepEqual(ids, []string{"a", "b", "c"}) {
		t.Fatalf("configured failover IDs = %v", ids)
	}
}

func TestSelectAtRoundRobinEmptySingleAndNegativeOffsetsAreSafe(t *testing.T) {
	empty := testRoute(domain.OrderRoundRobin)
	got := SelectAt(empty, nil, domain.OpenAIChat, nil, SelectionOptions{Offset: 8}, time.Now())
	if got.Candidates == nil || got.Excluded == nil || len(got.Candidates) != 0 {
		t.Fatalf("empty selection = %+v", got)
	}

	single := testRoute(domain.OrderRoundRobin, testRouteUpstream("only", 0))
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
			route := testRoute(domain.OrderFailover, testRouteUpstream("upstream", 11))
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
			if test.want == Cooling {
				wantExcluded[0].CoolingUntil = &future
			}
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
	route := testRoute(domain.OrderFailover, first, second)
	got := SelectAt(route, nil, domain.OpenAIChat, nil, SelectionOptions{}, time.Now())
	if ids := candidateIDs(got); !reflect.DeepEqual(ids, []string{"1", "2"}) {
		t.Fatalf("unstable upstream order: %v", ids)
	}
}

func TestSelectionWindowTokensExcludeCacheReads(t *testing.T) {
	route := testRoute(domain.OrderQuotaAware, testRouteUpstream("a", 0))
	route.Policy.Policy.Config = &domain.StrategyConfig{MaxAttempts: 1}
	route.Policy.Upstreams[0].Upstream.Routing.Quota.TokensPerMinute = 10
	states := map[string]domain.Runtime{
		"a": {WindowUsage: &domain.Usage{InputTokens: 3, OutputTokens: 2, CacheReadTokens: 100}},
	}
	got := SelectAt(route, states, domain.OpenAIChat, nil, SelectionOptions{}, time.Now())
	if got.Err != nil || len(got.Candidates) != 1 || len(got.Excluded) != 0 {
		t.Fatalf("cache-read tokens were incorrectly charged to quota: %+v", got)
	}
}

func TestSelectAtIntegratesEverySelectionOrder(t *testing.T) {
	orders := []domain.SelectionOrder{
		domain.OrderFailover, domain.OrderRoundRobin, domain.OrderRandom,
		domain.OrderWeightedRandom, domain.OrderWeightedRoundRobin,
		domain.OrderLeastInflight, domain.OrderAdaptive, domain.OrderQuotaAware,
		domain.OrderCostFirst, domain.OrderSessionAffinity, domain.OrderRuleBased, domain.OrderStickyFailover,
	}
	for _, order := range orders {
		t.Run(string(order), func(t *testing.T) {
			first := testRouteUpstream("a", 0)
			first.Weight = 1
			second := testRouteUpstream("b", 1)
			second.Weight = 3
			third := testRouteUpstream("c", 2)
			third.Weight = 2
			route := testRoute(order, first, second, third)
			route.Policy.Policy.Config = &domain.StrategyConfig{MaxAttempts: 1}
			if order == domain.OrderRuleBased {
				route.Policy.Policy.Config.Rule = &selection.RuleConfig{Rules: []selection.Rule{{Name: "all"}}}
			}
			options := SelectionOptions{
				Seed: 42, Request: selection.RequestFacts{SessionKey: "session"},
				Inflight: map[string]int64{"a": 3, "b": 1, "c": 2},
			}
			got := SelectAt(route, nil, domain.OpenAIChat, nil, options, time.Now())
			if got.Err != nil || len(got.Candidates) != 3 || len(got.Excluded) != 0 {
				t.Fatalf("selection = %+v, err=%v", got, got.Err)
			}
			if got.Seed != 42 {
				t.Fatalf("seed = %d, want 42", got.Seed)
			}
			weights := map[string]int{"a": 1, "b": 3, "c": 2}
			inflight := map[string]int64{"a": 3, "b": 1, "c": 2}
			for _, candidate := range got.Candidates {
				if candidate.Weight != weights[candidate.Upstream.ID] || candidate.Inflight != inflight[candidate.Upstream.ID] {
					t.Errorf("candidate metadata = %+v", candidate)
				}
			}
			if order == domain.OrderSessionAffinity && (!got.SessionKeyFound || !got.SessionHit) {
				t.Fatal("session hit was not propagated")
			}
			if order == domain.OrderRuleBased && got.MatchedRule != "all" {
				t.Fatalf("matched rule = %q", got.MatchedRule)
			}
		})
	}
}

func TestSelectAtStickyFailoverUsesSnapshotAfterPersistentFiltering(t *testing.T) {
	newRoute := func() domain.Route {
		return testRoute(domain.OrderStickyFailover,
			testRouteUpstream("a", 0), testRouteUpstream("b", 1), testRouteUpstream("c", 2))
	}
	now := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	options := SelectionOptions{ActiveUpstreamID: "b"}
	got := SelectAt(newRoute(), nil, domain.OpenAIChat, nil, options, now)
	if got.Err != nil || !reflect.DeepEqual(candidateIDs(got), []string{"b", "c", "a"}) {
		t.Fatalf("sticky selection = %+v, err=%v", got, got.Err)
	}
	for _, candidate := range got.Candidates {
		if candidate.Active != (candidate.Upstream.ID == "b") {
			t.Fatalf("candidate active flag = %+v", candidate)
		}
	}

	got = SelectAt(newRoute(), nil, domain.OpenAIChat, map[string]bool{"b": true}, options, now)
	if !reflect.DeepEqual(candidateIDs(got), []string{"c", "a"}) ||
		len(got.Excluded) != 1 || got.Excluded[0].Reason != AlreadyTried {
		t.Fatalf("tried active selection = %+v", got)
	}

	got = SelectAt(newRoute(), nil, domain.OpenAIChat, nil, SelectionOptions{ActiveUpstreamID: "missing"}, now)
	if !reflect.DeepEqual(candidateIDs(got), []string{"a", "b", "c"}) {
		t.Fatalf("missing active selection = %+v", got)
	}
	for _, candidate := range got.Candidates {
		if candidate.Active {
			t.Fatalf("missing active upstream marked candidate active: %+v", candidate)
		}
	}

	future := now.Add(time.Minute)
	for _, test := range []struct {
		name   string
		mutate func(*domain.Route)
		states map[string]domain.Runtime
		reason ExcludeReason
	}{
		{name: "binding disabled", mutate: func(route *domain.Route) { route.Policy.Upstreams[1].Enabled = false }, reason: BindingDisabled},
		{name: "upstream disabled", mutate: func(route *domain.Route) { route.Policy.Upstreams[1].Upstream.Enabled = false }, reason: Disabled},
		{name: "protocol mismatch", mutate: func(route *domain.Route) { route.Policy.Upstreams[1].Upstream.Protocol = domain.Anthropic }, reason: ProtocolMismatch},
		{name: "cooling", states: map[string]domain.Runtime{"b": {CoolingUntil: &future}}, reason: Cooling},
	} {
		t.Run(test.name, func(t *testing.T) {
			route := newRoute()
			if test.mutate != nil {
				test.mutate(&route)
			}
			got := SelectAt(route, test.states, domain.OpenAIChat, nil, options, now)
			if !reflect.DeepEqual(candidateIDs(got), []string{"c", "a"}) || len(got.Excluded) != 1 ||
				got.Excluded[0].UpstreamID != "b" || got.Excluded[0].Reason != test.reason {
				t.Fatalf("filtered active selection = %+v", got)
			}
			for _, candidate := range got.Candidates {
				if candidate.Active {
					t.Fatalf("filtered active upstream remained active: %+v", candidate)
				}
			}
		})
	}
}

func TestSelectAtRandomSeedIsStableAcrossRetries(t *testing.T) {
	route := testRoute(domain.OrderRandom,
		testRouteUpstream("a", 0), testRouteUpstream("b", 1), testRouteUpstream("c", 2))
	route.Policy.Policy.Config = &domain.StrategyConfig{MaxAttempts: 3}
	options := SelectionOptions{Seed: 987654321, Request: selection.RequestFacts{Protocol: string(domain.OpenAIChat)}}
	first := SelectAt(route, nil, domain.OpenAIChat, nil, options, time.Now())
	second := SelectAt(route, nil, domain.OpenAIChat, map[string]bool{first.Candidates[0].Upstream.ID: true}, options, time.Now())
	if first.Err != nil || second.Err != nil || second.Seed != first.Seed {
		t.Fatalf("random retry seed changed: first=%d second=%d", first.Seed, second.Seed)
	}
	remaining := make(map[string]bool)
	for _, candidate := range second.Candidates {
		remaining[candidate.Upstream.ID] = true
	}
	for _, candidate := range first.Candidates[1:] {
		if !remaining[candidate.Upstream.ID] {
			t.Fatalf("retry order is not the fixed-seed suffix: first=%v second=%v", candidateIDs(first), candidateIDs(second))
		}
	}
}

func TestSelectAtLeastInflightRefreshesAfterTriedFiltering(t *testing.T) {
	route := testRoute(domain.OrderLeastInflight,
		testRouteUpstream("a", 0), testRouteUpstream("b", 1), testRouteUpstream("c", 2))
	route.Policy.Policy.Config = &domain.StrategyConfig{MaxAttempts: 3}
	options := SelectionOptions{Inflight: map[string]int64{"a": 4, "b": 1, "c": 2}}
	first := SelectAt(route, nil, domain.OpenAIChat, nil, options, time.Now())
	if first.Err != nil || candidateIDs(first)[0] != "b" {
		t.Fatalf("initial least-inflight = %+v, err=%v", candidateIDs(first), first.Err)
	}
	options.Inflight = map[string]int64{"a": 0, "b": 1, "c": 5}
	second := SelectAt(route, nil, domain.OpenAIChat, map[string]bool{"b": true}, options, time.Now())
	if second.Err != nil || !reflect.DeepEqual(candidateIDs(second), []string{"a", "c"}) {
		t.Fatalf("refreshed least-inflight = %+v, err=%v", candidateIDs(second), second.Err)
	}
	if second.Candidates[0].Inflight != 0 || second.Candidates[1].Inflight != 5 {
		t.Fatalf("latest inflight was not returned: %+v", second.Candidates)
	}
}

func TestSelectAtQuotaCostAndRuleExclusions(t *testing.T) {
	newConfiguredRoute := func(order domain.SelectionOrder) domain.Route {
		route := testRoute(order,
			testRouteUpstream("a", 0), testRouteUpstream("b", 1), testRouteUpstream("c", 2))
		route.Policy.Policy.Config = &domain.StrategyConfig{MaxAttempts: 1}
		return route
	}
	quota := newConfiguredRoute(domain.OrderQuotaAware)
	for index := range quota.Policy.Upstreams {
		quota.Policy.Upstreams[index].Upstream.Routing.Quota.RequestsPerMinute = 10
	}
	got := SelectAt(quota, nil, domain.OpenAIChat, nil, SelectionOptions{Usage: map[string]selection.UsageWindows{
		"a": {MinuteRequests: 8}, "b": {MinuteRequests: 2}, "c": {MinuteRequests: 10},
	}}, time.Now())
	if got.Err != nil || !reflect.DeepEqual(candidateIDs(got), []string{"b", "a"}) || len(got.Excluded) != 1 || got.Excluded[0].Reason != QuotaExhausted {
		t.Fatalf("quota selection = %+v, err=%v", got, got.Err)
	}

	cost := newConfiguredRoute(domain.OrderCostFirst)
	for index, micros := range []uint64{30, 10, 20} {
		cost.Policy.Upstreams[index].Upstream.Routing.Pricing = selection.Pricing{Currency: "USD", RequestMicros: micros}
	}
	got = SelectAt(cost, nil, domain.OpenAIChat, nil, SelectionOptions{}, time.Now())
	if got.Err != nil || !reflect.DeepEqual(candidateIDs(got), []string{"b", "c", "a"}) {
		t.Fatalf("cost selection = %+v, err=%v", candidateIDs(got), got.Err)
	}

	rule := newConfiguredRoute(domain.OrderRuleBased)
	rule.Policy.Policy.Config.Rule = &selection.RuleConfig{Rules: []selection.Rule{{
		Name: "us-only", Where: selection.RuleWhere{Regions: []string{"us"}},
	}}}
	rule.Policy.Upstreams[1].Upstream.Routing.Region = "us"
	got = SelectAt(rule, nil, domain.OpenAIChat, nil, SelectionOptions{}, time.Now())
	if got.Err != nil || got.MatchedRule != "us-only" || !reflect.DeepEqual(candidateIDs(got), []string{"b"}) || len(got.Excluded) != 2 {
		t.Fatalf("rule selection = %+v, err=%v", got, got.Err)
	}
	for _, excluded := range got.Excluded {
		if excluded.Reason != UpstreamMetadataMismatch {
			t.Errorf("metadata exclusion = %+v", excluded)
		}
	}

	unmatched := newConfiguredRoute(domain.OrderRuleBased)
	unmatched.Policy.Policy.Config.Rule = &selection.RuleConfig{}
	got = SelectAt(unmatched, nil, domain.OpenAIChat, nil, SelectionOptions{}, time.Now())
	if got.Err != nil || len(got.Candidates) != 0 || len(got.Excluded) != 3 {
		t.Fatalf("unmatched rule selection = %+v, err=%v", got, got.Err)
	}
	for _, excluded := range got.Excluded {
		if excluded.Reason != RuleUnmatched {
			t.Errorf("unmatched exclusion = %+v", excluded)
		}
	}
}

func TestSelectAtAdaptiveUsesRuntimePerformanceSnapshot(t *testing.T) {
	route := testRoute(domain.OrderAdaptive,
		testRouteUpstream("a", 0), testRouteUpstream("b", 1), testRouteUpstream("c", 2))
	route.Policy.Policy.Config = &domain.StrategyConfig{
		MaxAttempts: 1,
		Adaptive:    &selection.AdaptiveConfig{MinSamples: 1, ExploreEvery: 100, DefaultOutputTokens: 100},
	}
	ttft := func(milliseconds int) *time.Duration {
		value := time.Duration(milliseconds) * time.Millisecond
		return &value
	}
	throughput := func(value float64) *float64 { return &value }
	states := map[string]domain.Runtime{
		"a": {TTFTEWMA: ttft(1000), ThroughputEWMA: throughput(10), LatencySamples: 1, ThroughputSamples: 1},
		"b": {TTFTEWMA: ttft(100), ThroughputEWMA: throughput(100), LatencySamples: 1, ThroughputSamples: 1},
		"c": {TTFTEWMA: ttft(500), ThroughputEWMA: throughput(50), LatencySamples: 1, ThroughputSamples: 1},
	}
	got := SelectAt(route, states, domain.OpenAIChat, nil, SelectionOptions{Offset: 1}, time.Now())
	if got.Err != nil || !reflect.DeepEqual(candidateIDs(got), []string{"b", "c", "a"}) {
		t.Fatalf("adaptive runtime selection = %+v, err=%v", candidateIDs(got), got.Err)
	}
}

func TestNeedsOffsetIncludesFallbacksWithoutRuleRecursion(t *testing.T) {
	for _, order := range []domain.SelectionOrder{domain.OrderRoundRobin, domain.OrderWeightedRoundRobin, domain.OrderAdaptive} {
		policy := domain.Policy{Mode: order}
		if !NeedsOffset(policy, selection.RequestFacts{}) {
			t.Errorf("%s did not request an offset", order)
		}
	}
	affinity := domain.Policy{Mode: domain.OrderSessionAffinity, Config: &domain.StrategyConfig{
		Affinity: &selection.AffinityConfig{Fallback: selection.OrderRoundRobin},
	}}
	if !NeedsOffset(affinity, selection.RequestFacts{}) || NeedsOffset(affinity, selection.RequestFacts{SessionKey: "present"}) {
		t.Fatal("session fallback offset did not depend on a session key")
	}
	rule := domain.Policy{Mode: domain.OrderRuleBased, Config: &domain.StrategyConfig{
		Rule: &selection.RuleConfig{Unmatched: "all", FallbackOrder: selection.OrderAdaptive},
	}}
	if !NeedsOffset(rule, selection.RequestFacts{}) {
		t.Fatal("rule fallback did not request an offset")
	}
	rule.Config.Rule.FallbackOrder = selection.OrderRuleBased
	if NeedsOffset(rule, selection.RequestFacts{}) {
		t.Fatal("recursive rule fallback requested an offset")
	}

	rule.Config.Rule.FallbackOrder = selection.OrderSessionAffinity
	rule.Config.Affinity = &selection.AffinityConfig{Fallback: selection.OrderRoundRobin}
	rule.Config.Rule.Unmatched = "reject"
	if NeedsOffset(rule, selection.RequestFacts{}) {
		t.Fatal("rejected rule fallback unexpectedly requested an offset")
	}
	rule.Config.Rule.Unmatched = "all"
	if !NeedsOffset(rule, selection.RequestFacts{}) || NeedsOffset(rule, selection.RequestFacts{SessionKey: "present"}) {
		t.Fatal("nested session fallback offset did not depend on a session key")
	}
	rule.Config.Affinity.Fallback = selection.OrderFailover
	if NeedsOffset(rule, selection.RequestFacts{}) {
		t.Fatal("nested failover fallback unexpectedly requested an offset")
	}
}

func TestSupportedProtocolsDerivesEffectivePolicyMembers(t *testing.T) {
	newRoute := func() domain.Route {
		disabledEdge := testRouteUpstream("disabled-edge", 3)
		disabledEdge.Enabled = false
		disabledUpstream := testRouteUpstream("disabled-upstream", 4)
		disabledUpstream.Upstream.Enabled = false
		disabledUpstream.Upstream.Protocol = domain.Anthropic
		return testRoute(domain.OrderFailover,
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
