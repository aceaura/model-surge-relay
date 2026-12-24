package router

import (
	"reflect"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

func TestSelectAtExplainIsObservational(t *testing.T) {
	route := testRoute(domain.OrderWeightedRandom,
		testRouteUpstream("a", 0), testRouteUpstream("b", 1), testRouteUpstream("c", 2))
	options := SelectionOptions{Seed: 42, Request: selection.RequestFacts{Protocol: string(domain.OpenAIChat)}}
	plain := SelectAt(route, nil, domain.OpenAIChat, nil, options, time.Now())
	options.Explain = true
	explained := SelectAt(route, nil, domain.OpenAIChat, nil, options, time.Now())
	if plain.Err != nil || explained.Err != nil {
		t.Fatalf("selection errors: plain=%v explained=%v", plain.Err, explained.Err)
	}
	if !reflect.DeepEqual(plain.Candidates, explained.Candidates) ||
		!reflect.DeepEqual(plain.Excluded, explained.Excluded) {
		t.Fatalf("Explain changed selection: plain=%+v explained=%+v", plain, explained)
	}
	if plain.Scores != nil || plain.Fallback != nil || explained.Scores == nil || explained.Fallback == nil {
		t.Fatalf("Explain was not propagated: plain=%+v explained=%+v", plain, explained)
	}
	for _, candidate := range explained.Candidates {
		if _, exists := explained.Scores[candidate.Upstream.ID]; !exists {
			t.Errorf("missing score for %s", candidate.Upstream.ID)
		}
	}
}

func TestSelectAtAllNineExclusionReasons(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 20, 0, 0, time.UTC)
	future := now.Add(time.Minute)
	tests := []struct {
		name    string
		mode    domain.SelectionOrder
		mutate  func(*domain.Route)
		config  *domain.StrategyConfig
		states  map[string]domain.Runtime
		tried   map[string]bool
		options SelectionOptions
		want    ExcludeReason
	}{
		{name: "policy disabled", mode: domain.OrderFailover, mutate: func(route *domain.Route) {
			route.Policy.Policy.Enabled = false
		}, want: PolicyDisabled},
		{name: "binding disabled", mode: domain.OrderFailover, mutate: func(route *domain.Route) {
			route.Policy.Upstreams[0].Enabled = false
		}, want: BindingDisabled},
		{name: "upstream disabled", mode: domain.OrderFailover, mutate: func(route *domain.Route) {
			route.Policy.Upstreams[0].Upstream.Enabled = false
		}, want: Disabled},
		{name: "protocol mismatch", mode: domain.OrderFailover, mutate: func(route *domain.Route) {
			route.Policy.Upstreams[0].Upstream.Protocol = domain.Anthropic
		}, want: ProtocolMismatch},
		{name: "cooling", mode: domain.OrderFailover,
			states: map[string]domain.Runtime{"upstream": {CoolingUntil: &future}}, want: Cooling},
		{name: "already tried", mode: domain.OrderFailover,
			tried: map[string]bool{"upstream": true}, want: AlreadyTried},
		{name: "quota exhausted", mode: domain.OrderQuotaAware, mutate: func(route *domain.Route) {
			route.Policy.Upstreams[0].Upstream.Routing.Quota.RequestsPerMinute = 10
		}, options: SelectionOptions{Usage: map[string]selection.UsageWindows{
			"upstream": {MinuteRequests: 10},
		}}, want: QuotaExhausted},
		{name: "rule unmatched", mode: domain.OrderRuleBased,
			config: &domain.StrategyConfig{Rule: &selection.RuleConfig{}}, want: RuleUnmatched},
		{name: "metadata mismatch", mode: domain.OrderRuleBased,
			config: &domain.StrategyConfig{Rule: &selection.RuleConfig{Rules: []selection.Rule{{
				Name: "us-only", Where: selection.RuleWhere{Regions: []string{"us"}},
			}}}}, want: UpstreamMetadataMismatch},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			route := testRoute(test.mode, testRouteUpstream("upstream", 0))
			route.Policy.Policy.Config = test.config
			if test.mutate != nil {
				test.mutate(&route)
			}
			got := SelectAt(route, test.states, domain.OpenAIChat, test.tried, test.options, now)
			if got.Err != nil || len(got.Candidates) != 0 || len(got.Excluded) != 1 {
				t.Fatalf("selection = %+v, err=%v", got, got.Err)
			}
			excluded := got.Excluded[0]
			if excluded.Reason != test.want {
				t.Fatalf("reason = %q, want %q", excluded.Reason, test.want)
			}
			if test.want == Cooling {
				if excluded.CoolingUntil == nil || !excluded.CoolingUntil.Equal(future) {
					t.Fatalf("cooling_until = %v, want %v", excluded.CoolingUntil, future)
				}
			} else if excluded.CoolingUntil != nil {
				t.Fatalf("non-cooling exclusion has timestamp: %+v", excluded)
			}
		})
	}
}
