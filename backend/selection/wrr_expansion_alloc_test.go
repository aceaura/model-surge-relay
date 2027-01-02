package selection

import (
	"fmt"
	"math/rand"
	"reflect"
	"testing"
)

// wrrCanonicalCandidates builds candidates already in Select's canonical base
// order (ascending position, name and id), so a reference implementation can
// consume the slice directly without repeating the base sort.
func wrrCanonicalCandidates(weights []int) []Candidate {
	candidates := make([]Candidate, len(weights))
	for index, weight := range weights {
		id := fmt.Sprintf("u%02d", index)
		candidates[index] = Candidate{
			UpstreamID: id,
			Name:       id,
			Position:   index,
			Weight:     weight,
		}
	}
	return candidates
}

// naiveWeightedRoundRobin is the literal weight-expansion definition: emit every
// member once per round it still has weight for, rotate by the offset and keep
// the first occurrence of each member. It is intentionally O(Σweight) and only
// used as an oracle for small inputs.
func naiveWeightedRoundRobin(candidates []Candidate, offset int64) []string {
	maxWeight := 0
	total := 0
	for _, candidate := range candidates {
		weight := effectiveWeight(candidate.Weight)
		total += weight
		if weight > maxWeight {
			maxWeight = weight
		}
	}
	if total == 0 {
		return nil
	}
	sequence := make([]int, 0, total)
	for round := 0; round < maxWeight; round++ {
		for index, candidate := range candidates {
			if effectiveWeight(candidate.Weight) > round {
				sequence = append(sequence, index)
			}
		}
	}
	start := int(normalizeOffset(offset, int64(len(sequence))))
	ordered := make([]string, 0, len(candidates))
	seen := make([]bool, len(candidates))
	for step := 0; step < len(sequence); step++ {
		index := sequence[(start+step)%len(sequence)]
		if seen[index] {
			continue
		}
		seen[index] = true
		ordered = append(ordered, candidates[index].UpstreamID)
	}
	return ordered
}

func resultIDs(result Result) []string {
	ids := make([]string, 0, len(result.Candidates))
	for _, candidate := range result.Candidates {
		ids = append(ids, candidate.UpstreamID)
	}
	return ids
}

func TestWeightedRoundRobinMatchesWeightExpansionOracle(t *testing.T) {
	random := rand.New(rand.NewSource(20270102))
	for iteration := 0; iteration < 400; iteration++ {
		size := 1 + random.Intn(8)
		weights := make([]int, size)
		for index := range weights {
			weights[index] = random.Intn(9) - 2 // includes 0 and negatives
		}
		candidates := wrrCanonicalCandidates(weights)
		offset := int64(random.Intn(2001) - 1000)
		want := naiveWeightedRoundRobin(candidates, offset)
		result, err := Select(OrderWeightedRoundRobin, candidates, RequestFacts{}, Options{}, offset, 0)
		if err != nil {
			t.Fatalf("iteration %d: Select returned %v", iteration, err)
		}
		if got := resultIDs(result); !reflect.DeepEqual(got, want) {
			t.Fatalf("iteration %d weights=%v offset=%d: got %v want %v", iteration, weights, offset, got, want)
		}
	}
}

func TestWeightedRoundRobinDuplicateIDsKeepDistinctSlots(t *testing.T) {
	candidates := []Candidate{
		{UpstreamID: "dup", Name: "dup", Position: 0, Weight: 2},
		{UpstreamID: "solo", Name: "solo", Position: 1, Weight: 1},
		{UpstreamID: "dup", Name: "dup", Position: 2, Weight: 3},
	}
	for offset := int64(-8); offset <= 8; offset++ {
		want := naiveWeightedRoundRobin(candidates, offset)
		result, err := Select(OrderWeightedRoundRobin, candidates, RequestFacts{}, Options{}, offset, 0)
		if err != nil {
			t.Fatalf("offset %d: Select returned %v", offset, err)
		}
		if got := resultIDs(result); !reflect.DeepEqual(got, want) {
			t.Fatalf("offset %d: got %v want %v", offset, got, want)
		}
		if len(result.Candidates) != len(candidates) {
			t.Fatalf("offset %d: lost distinct candidates: %d", offset, len(result.Candidates))
		}
	}
}

func TestWeightedRoundRobinAllocationsDoNotScaleWithTotalWeight(t *testing.T) {
	// Same member count, wildly different Σweight: allocation count must stay
	// flat, otherwise every request pays for the expanded weight sequence.
	measure := func(weight int, explain bool) float64 {
		candidates := wrrCanonicalCandidates(make([]int, 40))
		for index := range candidates {
			candidates[index].Weight = weight
		}
		options := Options{Explain: explain}
		// Offset 7 normalizes to slot 7 for both totals, so the explanation
		// strings keep identical length and cannot skew the allocation count.
		return testing.AllocsPerRun(5, func() {
			if _, err := Select(OrderWeightedRoundRobin, candidates, RequestFacts{}, options, 7, 7); err != nil {
				t.Fatalf("weight %d: %v", weight, err)
			}
		})
	}

	for _, explain := range []bool{false, true} {
		small := measure(1, explain)     // Σweight = 40
		large := measure(10000, explain) // Σweight = 400000
		if large > small+2 {
			t.Fatalf("explain=%t: allocations grew from %.1f to %.1f when Σweight went 40 → 400000; "+
				"the weight sequence must not be materialized per request", explain, small, large)
		}
	}
}

func TestWeightedRoundRobinExplanationSlotsUnchanged(t *testing.T) {
	candidates := basicTestCandidates(2, 1, 3)
	result, err := Select(OrderWeightedRoundRobin, candidates, RequestFacts{}, Options{Explain: true}, 3, 0)
	if err != nil {
		t.Fatalf("Select returned %v", err)
	}
	// Sequence for weights (2,1,3) is a,b,c,a,c,c: offset 3 lands on slot 3.
	wantNotes := map[string]string{
		"a": "offset 3 lands at sequence slot 3; first slot 0; rank 1",
		"c": "offset 3 lands at sequence slot 3; first slot 2; rank 2",
		"b": "offset 3 lands at sequence slot 3; first slot 1; rank 3",
	}
	for id, want := range wantNotes {
		explanation, ok := result.Scores[id]
		if !ok {
			t.Fatalf("missing explanation for %s", id)
		}
		if explanation.Note != want {
			t.Fatalf("%s note = %q want %q", id, explanation.Note, want)
		}
	}
}