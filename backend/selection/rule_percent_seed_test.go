package selection_test

import (
	"testing"

	"github.com/aceaura/model-surge-relay/backend/selection"
)

func TestPercentGraySamplingUsesSeedNotOffset(t *testing.T) {
	cfg := &selection.RuleConfig{
		Unmatched: "reject",
		Rules:     []selection.Rule{{Name: "gray", Percent: 50}},
	}
	cands := []selection.Candidate{{UpstreamID: "u1", Name: "A"}, {UpstreamID: "u2", Name: "B"}}
	hits := 0
	const total = 200
	for seed := int64(1); seed <= total; seed++ {
		r, err := selection.Select(selection.OrderRuleBased, cands, selection.RequestFacts{}, selection.Options{Rule: cfg}, 0, seed)
		if err != nil {
			t.Fatal(err)
		}
		if r.MatchedRule == "gray" {
			hits++
		}
	}
	if hits <= 20 || hits >= 180 {
		t.Fatalf("50%% gray rule with fixed offset=0 and varying seed gave hits=%d/%d (all-hit or all-miss degenerate)", hits, total)
	}

	// Same seed across different offsets must keep the same gray bucket decision.
	for seed := int64(1); seed <= 50; seed++ {
		a, err1 := selection.Select(selection.OrderRuleBased, cands, selection.RequestFacts{}, selection.Options{Rule: cfg}, 0, seed)
		b, err2 := selection.Select(selection.OrderRuleBased, cands, selection.RequestFacts{}, selection.Options{Rule: cfg}, 999, seed)
		if err1 != nil || err2 != nil {
			t.Fatal(err1, err2)
		}
		if a.MatchedRule != b.MatchedRule {
			t.Fatalf("seed %d decision changed when offset changed from 0 to 999", seed)
		}
	}
}
