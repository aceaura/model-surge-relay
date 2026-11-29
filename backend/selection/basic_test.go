package selection

import (
	"reflect"
	"testing"
)

func basicTestCandidates(weights ...int) []Candidate {
	ids := []string{"a", "b", "c"}
	candidates := make([]Candidate, len(ids))
	for index, id := range ids {
		candidates[index] = Candidate{UpstreamID: id, Name: id, Position: index, Weight: 1}
	}
	for index, weight := range weights {
		candidates[index].Weight = weight
	}
	return candidates
}

func requireBasicOrder(t *testing.T, result Result, err error, want ...string) {
	t.Helper()
	if err != nil {
		t.Fatalf("Select returned an error: %v", err)
	}
	if got := dispatcherCandidateIDs(result.Candidates); !reflect.DeepEqual(got, want) {
		t.Fatalf("candidate order = %v, want %v", got, want)
	}
	if result.Excluded == nil {
		t.Fatal("Excluded must be non-nil")
	}
}

func TestFailoverAndRoundRobinExactOffsets(t *testing.T) {
	candidates := basicTestCandidates()
	result, err := Select(OrderFailover, candidates, RequestFacts{}, Options{}, 99, 0)
	requireBasicOrder(t, result, err, "a", "b", "c")

	result, err = Select(OrderRoundRobin, candidates, RequestFacts{}, Options{}, 1, 0)
	requireBasicOrder(t, result, err, "b", "c", "a")
	result, err = Select(OrderRoundRobin, candidates, RequestFacts{}, Options{}, 4, 0)
	requireBasicOrder(t, result, err, "b", "c", "a")
	result, err = Select(OrderRoundRobin, candidates, RequestFacts{}, Options{}, -1, 0)
	requireBasicOrder(t, result, err, "c", "a", "b")
}

func TestStickyFailoverPinsActiveAndPreservesBaseOrderWithoutMutation(t *testing.T) {
	input := []Candidate{
		{UpstreamID: "a", Name: "alpha", Position: 0, ActivePosition: 1},
		{UpstreamID: "b", Name: "Beta", Position: 1, Active: true, ActivePosition: 1},
		{UpstreamID: "c", Name: "charlie", Position: 2, ActivePosition: 1},
	}
	original := append([]Candidate(nil), input...)

	result, err := Select(OrderStickyFailover, input, RequestFacts{}, Options{}, 99, 123)
	requireBasicOrder(t, result, err, "b", "c", "a")
	if !result.Candidates[0].Active || result.Candidates[1].Active || result.Candidates[2].Active {
		t.Fatalf("active flags changed during selection: %+v", result.Candidates)
	}
	if !reflect.DeepEqual(input, original) {
		t.Fatalf("sticky selection mutated input: got %#v, want %#v", input, original)
	}

	// Once B has been tried, its position still drives the relative order, so C
	// is tried before wrapping back to A.
	result, err = Select(OrderStickyFailover, []Candidate{input[0], input[2]}, RequestFacts{}, Options{}, 99, 123)
	requireBasicOrder(t, result, err, "c", "a")

	for index := range input {
		input[index].Active = false
		input[index].ActivePosition = -1
	}
	result, err = Select(OrderStickyFailover, input, RequestFacts{}, Options{}, 99, 123)
	requireBasicOrder(t, result, err, "a", "b", "c")
}

func TestRandomUsesFixedSeedProtocolAndUpstreamID(t *testing.T) {
	candidates := basicTestCandidates()
	result, err := Select(OrderRandom, candidates, RequestFacts{Protocol: "openai"}, Options{}, 0, 0)
	requireBasicOrder(t, result, err, "b", "c", "a")

	repeated, err := Select(OrderRandom, candidates, RequestFacts{Protocol: "openai"}, Options{}, 12345, 0)
	requireBasicOrder(t, repeated, err, "b", "c", "a")
	changedProtocol, err := Select(OrderRandom, candidates, RequestFacts{Protocol: "anthropic"}, Options{}, 0, 0)
	requireBasicOrder(t, changedProtocol, err, "a", "c", "b")
}

func TestWeightedRandomFixedOrderAndWeightEffect(t *testing.T) {
	candidates := basicTestCandidates()
	equalWeight, err := Select(OrderWeightedRandom, candidates, RequestFacts{Protocol: "openai"}, Options{}, 0, 0)
	requireBasicOrder(t, equalWeight, err, "b", "c", "a")

	weighted, err := Select(OrderWeightedRandom, basicTestCandidates(1, 2, 3), RequestFacts{Protocol: "openai"}, Options{}, 0, 0)
	requireBasicOrder(t, weighted, err, "b", "c", "a")
	weightChangesOrder := false
	for seed := int64(1); seed <= 128; seed++ {
		candidate, err := Select(OrderWeightedRandom, basicTestCandidates(1, 2, 3), RequestFacts{Protocol: "openai"}, Options{}, seed, 0)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(equalWeight.Candidates, candidate.Candidates) {
			weightChangesOrder = true
			break
		}
	}
	if !weightChangesOrder {
		t.Fatal("weights did not affect weighted-random ordering across fixed seeds")
	}

	fallbackWeights, err := Select(OrderWeightedRandom, basicTestCandidates(0, -4, 1), RequestFacts{Protocol: "openai"}, Options{}, 0, 0)
	requireBasicOrder(t, fallbackWeights, err, "b", "c", "a")
}

func TestWeightedRoundRobinSequenceRotationAndUniqueness(t *testing.T) {
	candidates := basicTestCandidates(2, 1, 3)
	tests := []struct {
		offset int64
		want   []string
	}{
		{offset: 0, want: []string{"a", "b", "c"}},
		{offset: 1, want: []string{"b", "c", "a"}},
		{offset: 2, want: []string{"c", "a", "b"}},
		{offset: 3, want: []string{"a", "c", "b"}},
		{offset: -1, want: []string{"c", "a", "b"}},
	}
	for _, test := range tests {
		result, err := Select(OrderWeightedRoundRobin, candidates, RequestFacts{}, Options{}, test.offset, 0)
		requireBasicOrder(t, result, err, test.want...)
	}

	result, err := Select(OrderWeightedRoundRobin, basicTestCandidates(0, -2, 1), RequestFacts{}, Options{}, 0, 0)
	requireBasicOrder(t, result, err, "a", "b", "c")
}

func TestLeastInflightUsesStableBaseOrderForTies(t *testing.T) {
	candidates := basicTestCandidates()
	candidates[0].Inflight = 2
	candidates[1].Inflight = 1
	candidates[2].Inflight = 1
	result, err := Select(OrderLeastInflight, candidates, RequestFacts{}, Options{}, 2, 0)
	requireBasicOrder(t, result, err, "b", "c", "a")
}
