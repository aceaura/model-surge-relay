package router

import (
	"reflect"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

func TestRouterAdaptivePerformanceMarginSpreadsCursorOffsets(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	mkState := func(ttft time.Duration) domain.Runtime {
		thr := 1024.0
		return domain.Runtime{
			TTFTEWMA: &ttft, ThroughputEWMA: &thr,
			LatencySamples: 10, ThroughputSamples: 10,
			PerformanceUpdatedAt: &now,
		}
	}
	// DefaultOutputTokens=256, throughput=1024 -> throughput term = 0.25s.
	// scores: a=1.0s, b=1.02s, c=1.04s (all within 10% of 1.0), far=2.0s (outside).
	states := map[string]domain.Runtime{
		"a":   mkState(750 * time.Millisecond),  // 0.75 + 0.25 = 1.0
		"b":   mkState(770 * time.Millisecond),  // 0.77 + 0.25 = 1.02
		"c":   mkState(790 * time.Millisecond),  // 0.79 + 0.25 = 1.04
		"far": mkState(1750 * time.Millisecond), // 1.75 + 0.25 = 2.0
	}
	route := testRoute(domain.OrderAdaptive, testRouteUpstream("a", 0), testRouteUpstream("b", 1), testRouteUpstream("c", 2), testRouteUpstream("far", 3))
	route.Policy.Policy.Config = &domain.StrategyConfig{
		Adaptive: &selection.AdaptiveConfig{
			MinSamples: 3, ExploreEvery: 16, DefaultOutputTokens: 256, HalfLifeSeconds: 300,
			PerformanceMargin: 10,
		},
	}

	// With cursor offset advancing, first choice cycles b -> c -> a -> b ... and far is never in top 3.
	wantFirst := map[int64]string{1: "b", 2: "c", 3: "a", 4: "b", 5: "c"}
	for offset, want := range wantFirst {
		res := SelectAt(route, states, domain.OpenAIChat, nil, SelectionOptions{Offset: offset, Explain: true}, now)
		if res.Err != nil {
			t.Fatalf("offset %d SelectAt error: %v", offset, res.Err)
		}
		ids := candidateIDs(res)
		if len(ids) != 4 || ids[0] != want {
			t.Fatalf("offset %d first candidate = %v, want first %s", offset, ids, want)
		}
		if ids[3] != "far" {
			t.Fatalf("offset %d far candidate should remain last, got %v", offset, ids)
		}
		if exp, ok := res.Scores[want]; !ok || exp.NearOptimal == nil || !*exp.NearOptimal {
			t.Fatalf("offset %d winner %s missing NearOptimal explanation: %+v", offset, want, res.Scores[want])
		}
	}

	// Legacy margin=0 keeps hammering only 'a' across offsets (deterministic input order preserved).
	route.Policy.Policy.Config.Adaptive.PerformanceMargin = 0
	for offset := int64(1); offset <= 6; offset++ {
		res := SelectAt(route, states, domain.OpenAIChat, nil, SelectionOptions{Offset: offset}, now)
		if res.Err != nil || !reflect.DeepEqual(candidateIDs(res), []string{"a", "b", "c", "far"}) {
			t.Fatalf("margin=0 offset %d order = %v, want [a b c far]", offset, candidateIDs(res))
		}
	}
}
