package router

import (
	"reflect"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

func TestRouterExclusionConstantsAndFallbackAlwaysNonNil(t *testing.T) {
	if RuleEmptyCandidates != "rule_empty_candidates" || RuleUnmatched != "rule_unmatched" {
		t.Fatalf("rule exclusion constants = %q / %q", RuleEmptyCandidates, RuleUnmatched)
	}

	now := time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC)
	upstreams := []domain.RouteUpstream{
		testRouteUpstream("a", 0), testRouteUpstream("b", 1), testRouteUpstream("c", 2),
	}

	// Plain failover: Fallback is non-nil and Used=false.
	failover := SelectAt(testRoute(domain.OrderFailover, upstreams...), nil, domain.OpenAIChat, nil, SelectionOptions{}, now)
	if failover.Err != nil || failover.Fallback == nil || failover.Fallback.Used {
		t.Fatalf("failover fallback = %+v, err=%v", failover.Fallback, failover.Err)
	}

	// rule_unmatched via Unmatched=all fallback.
	allRoute := testRoute(domain.OrderRuleBased, upstreams...)
	allRoute.Policy.Policy.Config = &domain.StrategyConfig{Rule: &selection.RuleConfig{
		Unmatched: "all", FallbackOrder: selection.OrderFailover,
	}}
	allRes := SelectAt(allRoute, nil, domain.OpenAIChat, nil, SelectionOptions{}, now)
	if allRes.Err != nil || allRes.Fallback == nil || !allRes.Fallback.Used ||
		allRes.Fallback.Reason == nil || *allRes.Fallback.Reason != "rule_unmatched" {
		t.Fatalf("rule_unmatched fallback = %+v, err=%v", allRes.Fallback, allRes.Err)
	}

	// session_affinity without key: session_key_not_found.
	affRoute := testRoute(domain.OrderSessionAffinity, upstreams...)
	affRoute.Policy.Policy.Config = &domain.StrategyConfig{Affinity: &selection.AffinityConfig{Fallback: selection.OrderRoundRobin}}
	affRes := SelectAt(affRoute, nil, domain.OpenAIChat, nil, SelectionOptions{Offset: 1}, now)
	if affRes.Err != nil || affRes.Fallback == nil || !affRes.Fallback.Used ||
		affRes.Fallback.Reason == nil || *affRes.Fallback.Reason != "session_key_not_found" ||
		affRes.SessionKeyFound || candidateIDs(affRes)[0] != "b" {
		t.Fatalf("session affinity fallback = %+v, candidates=%v, err=%v", affRes.Fallback, candidateIDs(affRes), affRes.Err)
	}

	// Nested chain: rule_unmatched -> session_key_not_found.
	chainRoute := testRoute(domain.OrderRuleBased, upstreams...)
	chainRoute.Policy.Policy.Config = &domain.StrategyConfig{
		Rule:     &selection.RuleConfig{Unmatched: "all", FallbackOrder: selection.OrderSessionAffinity},
		Affinity: &selection.AffinityConfig{Fallback: selection.OrderRoundRobin},
	}
	chainRes := SelectAt(chainRoute, nil, domain.OpenAIChat, nil, SelectionOptions{Offset: 1}, now)
	if chainRes.Err != nil || chainRes.Fallback == nil || chainRes.Fallback.Order == nil ||
		*chainRes.Fallback.Order != selection.OrderRoundRobin ||
		chainRes.Fallback.Reason == nil || *chainRes.Fallback.Reason != "rule_unmatched -> session_key_not_found" {
		t.Fatalf("nested fallback = %+v, err=%v", chainRes.Fallback, chainRes.Err)
	}

	// Unmatched=reject maps to router.RuleUnmatched exclusion.
	rejectRoute := testRoute(domain.OrderRuleBased, upstreams...)
	rejectRoute.Policy.Policy.Config = &domain.StrategyConfig{Rule: &selection.RuleConfig{Unmatched: "reject"}}
	rejectRes := SelectAt(rejectRoute, nil, domain.OpenAIChat, nil, SelectionOptions{}, now)
	if rejectRes.Err != nil || len(rejectRes.Candidates) != 0 || len(rejectRes.Excluded) != 3 ||
		rejectRes.Fallback == nil || rejectRes.Fallback.Used {
		t.Fatalf("reject result = %+v, err=%v", rejectRes, rejectRes.Err)
	}
	for _, excluded := range rejectRes.Excluded {
		if excluded.Reason != RuleUnmatched {
			t.Fatalf("reject exclusion reason = %q, want %q", excluded.Reason, RuleUnmatched)
		}
	}

	// Error path still keeps Fallback non-nil.
	errRoute := testRoute(domain.OrderRuleBased, upstreams...)
	errRoute.Policy.Policy.Config = &domain.StrategyConfig{Rule: &selection.RuleConfig{Timezone: "Invalid/Zone"}}
	errRes := SelectAt(errRoute, nil, domain.OpenAIChat, nil, SelectionOptions{}, now)
	if errRes.Err == nil || errRes.Fallback == nil {
		t.Fatalf("error selection must have Err and non-nil Fallback: %+v", errRes)
	}
}

func TestSelectAtRuleMetadataMismatchAndEmptyFallbackMapping(t *testing.T) {
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	us := testRouteUpstream("us", 0)
	us.Upstream.Routing.Region = "us"
	eu := testRouteUpstream("eu", 1)
	eu.Upstream.Routing.Region = "eu"

	partial := testRoute(domain.OrderRuleBased, us, eu)
	partial.Policy.Policy.Config = &domain.StrategyConfig{Rule: &selection.RuleConfig{
		FallbackOrder: selection.OrderFailover,
		Rules: []selection.Rule{{
			Name: "us-only", Where: selection.RuleWhere{Regions: []string{"us"}},
		}},
	}}
	got := SelectAt(partial, nil, domain.OpenAIChat, nil, SelectionOptions{}, now)
	if got.Err != nil || !reflect.DeepEqual(candidateIDs(got), []string{"us"}) ||
		len(got.Excluded) != 1 || got.Excluded[0].Reason != UpstreamMetadataMismatch ||
		got.Excluded[0].UpstreamID != "eu" || got.Fallback == nil || got.Fallback.Used {
		t.Fatalf("partial rule match = %+v, err=%v", got, got.Err)
	}

	empty := partial
	empty.Policy.Policy.Config = &domain.StrategyConfig{Rule: &selection.RuleConfig{
		Unmatched: "reject", FallbackOrder: selection.OrderFailover,
		Rules: []selection.Rule{{
			Name: "mars-only", Where: selection.RuleWhere{Regions: []string{"mars"}},
		}},
	}}
	got = SelectAt(empty, nil, domain.OpenAIChat, nil, SelectionOptions{}, now)
	if got.Err != nil || !reflect.DeepEqual(candidateIDs(got), []string{"us", "eu"}) ||
		got.MatchedRule != "mars-only" || got.Fallback == nil || !got.Fallback.Used ||
		got.Fallback.Reason == nil || *got.Fallback.Reason != "rule_empty_candidates" ||
		len(got.Excluded) != 0 {
		t.Fatalf("empty rule fallback = %+v, err=%v", got, got.Err)
	}
}

func TestSelectAtInjectsNowAndHonorsExplicitRequestNow(t *testing.T) {
	now := time.Date(2026, 12, 20, 15, 10, 0, 0, time.UTC)
	route := testRoute(domain.OrderRuleBased, testRouteUpstream("a", 0))
	route.Policy.Policy.Config = &domain.StrategyConfig{Rule: &selection.RuleConfig{
		Timezone:  "UTC",
		Unmatched: "reject",
		Rules: []selection.Rule{{
			Name: "afternoon", When: []selection.Condition{{Source: "hour", Op: "eq", Value: 15}},
		}},
	}}

	injected := SelectAt(route, nil, domain.OpenAIChat, nil, SelectionOptions{}, now)
	if injected.Err != nil || injected.MatchedRule != "afternoon" || len(injected.Candidates) != 1 {
		t.Fatalf("SelectAt must inject now into request.Now: %+v, err=%v", injected, injected.Err)
	}

	morning := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	explicit := SelectAt(route, nil, domain.OpenAIChat, nil, SelectionOptions{
		Request: selection.RequestFacts{Now: morning},
	}, now)
	if explicit.Err != nil || explicit.MatchedRule != "" || len(explicit.Candidates) != 0 ||
		len(explicit.Excluded) != 1 || explicit.Excluded[0].Reason != RuleUnmatched {
		t.Fatalf("non-zero Request.Now must take precedence over now arg: %+v, err=%v", explicit, explicit.Err)
	}
}

func TestSelectionPerformanceMapsSuccessAndUpdatedAt(t *testing.T) {
	updated := time.Date(2026, 12, 20, 11, 0, 0, 0, time.UTC)
	sr := 0.42
	perf := selectionPerformance(domain.Runtime{SuccessEWMA: &sr, PerformanceUpdatedAt: &updated})
	if perf.SuccessEWMA != sr || !perf.UpdatedAt.Equal(updated) {
		t.Fatalf("selectionPerformance mapping = %+v", perf)
	}
	zero := selectionPerformance(domain.Runtime{})
	if zero.SuccessEWMA != 0 || !zero.UpdatedAt.IsZero() {
		t.Fatalf("nil runtime pointers must map to zero values: %+v", zero)
	}

	// End-to-end through SelectAt adaptive ordering.
	now := updated
	ttft := 100 * time.Millisecond
	throughput := 10000.0
	states := map[string]domain.Runtime{
		"high-sr": {
			TTFTEWMA: &ttft, ThroughputEWMA: &throughput,
			LatencySamples: 10, ThroughputSamples: 10,
			SuccessEWMA: floatPtr(0.95), PerformanceUpdatedAt: &updated,
		},
		"low-sr": {
			TTFTEWMA: &ttft, ThroughputEWMA: &throughput,
			LatencySamples: 10, ThroughputSamples: 10,
			SuccessEWMA: floatPtr(0.2), PerformanceUpdatedAt: &updated,
		},
	}
	route := testRoute(domain.OrderAdaptive, testRouteUpstream("low-sr", 0), testRouteUpstream("high-sr", 1))
	route.Policy.Policy.Config = &domain.StrategyConfig{
		Adaptive: &selection.AdaptiveConfig{MinSamples: 1, ExploreEvery: 16, DefaultOutputTokens: 100, HalfLifeSeconds: 300},
	}
	res := SelectAt(route, states, domain.OpenAIChat, nil, SelectionOptions{Offset: 1}, now)
	if res.Err != nil || !reflect.DeepEqual(candidateIDs(res), []string{"high-sr", "low-sr"}) {
		t.Fatalf("adaptive via SelectAt runtime SuccessEWMA order = %v, err=%v", candidateIDs(res), res.Err)
	}
}

func floatPtr(v float64) *float64 { return &v }

func TestRouterPreflightUsesPostOverrideEffortBody(t *testing.T) {
	up := testRouteUpstream("a", 0)
	up.Upstream.EffortEnabled = false
	up.Upstream.Overrides = map[string]any{"reasoning_effort": "ultra-unsupported"}
	up.Upstream.Capabilities = domain.Capabilities{Reasoning: domain.ReasoningCapabilities{
		Support: domain.TriSupported, LevelsKnown: true, Levels: []string{"low"},
	}}
	route := testRoute(domain.OrderFailover, up)
	res := SelectAt(route, nil, domain.OpenAIChat, nil, SelectionOptions{
		Request: selection.RequestFacts{Body: map[string]any{"model": "m"}},
	}, time.Now())
	if res.Err != nil || len(res.Candidates) != 0 || len(res.Excluded) != 1 ||
		res.Excluded[0].Reason != EffortUnsupported {
		t.Fatalf("router preflight must reject override-injected unsupported effort: %+v, err=%v", res, res.Err)
	}
}

func TestRouterHalfOpenExpiredCoolingAndPurity(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	past := now.Add(-time.Minute)
	future := now.Add(time.Minute)

	for _, tc := range []struct {
		name   string
		state  domain.Runtime
		cooled bool
	}{
		{name: "half-open expired cooling", state: domain.Runtime{HalfOpen: true, CoolingUntil: &past}, cooled: false},
		{name: "half-open nil cooling", state: domain.Runtime{HalfOpen: true}, cooled: false},
		{name: "half-open future cooling still cools", state: domain.Runtime{HalfOpen: true, CoolingUntil: &future}, cooled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			route := testRoute(domain.OrderFailover, testRouteUpstream("u", 0))
			states := map[string]domain.Runtime{"u": tc.state}
			coolingBefore := time.Time{}
			if tc.state.CoolingUntil != nil {
				coolingBefore = *tc.state.CoolingUntil
			}
			got := SelectAt(route, states, domain.OpenAIChat, nil, SelectionOptions{}, now)
			if got.Err != nil || got.Fallback == nil {
				t.Fatalf("selection error/fallback: %+v", got)
			}
			if tc.cooled {
				if len(got.Candidates) != 0 || len(got.Excluded) != 1 || got.Excluded[0].Reason != Cooling {
					t.Fatalf("expected cooling exclusion: %+v", got)
				}
			} else if len(got.Candidates) != 1 || len(got.Excluded) != 0 {
				t.Fatalf("expired half-open upstream must not be excluded: %+v", got)
			}
			// Input CoolingUntil target must not be mutated.
			if tc.state.CoolingUntil != nil && !tc.state.CoolingUntil.Equal(coolingBefore) {
				t.Fatal("cooling timestamp mutated")
			}
		})
	}

	// Purity & Explain observational checks on a richer fixture.
	fixture := func() (domain.Route, map[string]domain.Runtime, map[string]bool, SelectionOptions) {
		route := testRoute(domain.OrderRuleBased,
			testRouteUpstream("a", 0), testRouteUpstream("b", 1), testRouteUpstream("c", 2))
		route.Policy.Policy.Config = &domain.StrategyConfig{Rule: &selection.RuleConfig{
			Unmatched: "all", FallbackOrder: selection.OrderWeightedRandom,
		}}
		updated := now.Add(-30 * time.Second)
		states := map[string]domain.Runtime{
			"a": {Inflight: 2, SuccessEWMA: floatPtr(0.9), PerformanceUpdatedAt: &updated},
			"b": {Inflight: 1, CoolingUntil: &future},
			"c": {Inflight: 3},
		}
		tried := map[string]bool{"c": true}
		options := SelectionOptions{
			Seed: 99, Offset: 2,
			Request: selection.RequestFacts{
				Protocol: "openai_chat", SessionKey: "s",
				Headers: map[string]string{"X-Env": "prod"}, Body: map[string]any{"k": "v"},
			},
		}
		return route, states, tried, options
	}
	r1, s1, t1, o1 := fixture()
	r2, s2, t2, o2 := fixture()
	plain := SelectAt(r1, s1, domain.OpenAIChat, t1, o1, now)
	o2.Explain = true
	explained := SelectAt(r2, s2, domain.OpenAIChat, t2, o2, now)
	if plain.Err != nil || explained.Err != nil {
		t.Fatalf("unexpected errors: %v / %v", plain.Err, explained.Err)
	}
	if !reflect.DeepEqual(plain.Candidates, explained.Candidates) ||
		!reflect.DeepEqual(plain.Excluded, explained.Excluded) ||
		!reflect.DeepEqual(plain.Fallback, explained.Fallback) {
		t.Fatal("Explain changed router selection")
	}
	freshR, freshS, freshT, freshO := fixture()
	if !reflect.DeepEqual(r1, freshR) || !reflect.DeepEqual(s1, freshS) ||
		!reflect.DeepEqual(t1, freshT) || !reflect.DeepEqual(o1, freshO) {
		t.Fatal("SelectAt mutated caller inputs")
	}
	if plain.Fallback == nil {
		t.Fatal("router Fallback must always be non-nil")
	}
}
