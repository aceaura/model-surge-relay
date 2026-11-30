package selection

import (
	"reflect"
	"testing"
)

func dispatcherCandidateIDs(candidates []Candidate) []string {
	ids := make([]string, len(candidates))
	for index, candidate := range candidates {
		ids[index] = candidate.UpstreamID
	}
	return ids
}

func TestSelectUsesStableBaseOrderWithoutMutatingInput(t *testing.T) {
	input := []Candidate{
		{UpstreamID: "z", Name: "beta", Position: 1},
		{UpstreamID: "b", Name: "Alpha", Position: 1},
		{UpstreamID: "a", Name: "alpha", Position: 1},
		{UpstreamID: "first", Name: "zzz", Position: 0},
	}
	original := append([]Candidate(nil), input...)

	result, err := Select(OrderFailover, input, RequestFacts{}, Options{}, 0, 0)
	if err != nil {
		t.Fatalf("Select returned an error: %v", err)
	}
	want := []string{"first", "a", "b", "z"}
	if got := dispatcherCandidateIDs(result.Candidates); !reflect.DeepEqual(got, want) {
		t.Fatalf("candidate order = %v, want %v", got, want)
	}
	if !reflect.DeepEqual(input, original) {
		t.Fatalf("Select mutated its input: got %#v, want %#v", input, original)
	}

	result.Candidates[0].Name = "changed"
	if input[3].Name != "zzz" {
		t.Fatal("result shares its candidate slice with the input")
	}
}

func TestSelectEmptyAndUnknownOrderResults(t *testing.T) {
	result, err := Select(OrderFailover, nil, RequestFacts{}, Options{}, 0, 0)
	if err != nil {
		t.Fatalf("empty failover returned an error: %v", err)
	}
	if result.Candidates == nil || result.Excluded == nil {
		t.Fatal("empty result slices must be non-nil")
	}

	result, err = Select("not_an_order", nil, RequestFacts{}, Options{}, 0, 0)
	if err == nil {
		t.Fatal("unknown order should return an error")
	}
	if result.Candidates == nil || result.Excluded == nil {
		t.Fatal("error result slices must be non-nil")
	}
}

func TestConfigNormalizeAndValidate(t *testing.T) {
	adaptive := (AdaptiveConfig{}).Normalize()
	if adaptive.MinSamples != 3 || adaptive.ExploreEvery != 16 || adaptive.DefaultOutputTokens != 1024 {
		t.Fatalf("unexpected adaptive defaults: %#v", adaptive)
	}
	if err := adaptive.Validate(); err != nil {
		t.Fatalf("default adaptive config is invalid: %v", err)
	}
	if err := (AdaptiveConfig{MinSamples: -1, ExploreEvery: 1, DefaultOutputTokens: 1}).Validate(); err == nil {
		t.Fatal("negative min_samples should be invalid")
	}

	affinity := (AffinityConfig{}).Normalize()
	if affinity.Fallback != OrderFailover {
		t.Fatalf("affinity fallback = %q, want failover", affinity.Fallback)
	}
	if err := affinity.Validate(); err != nil {
		t.Fatalf("default affinity config is invalid: %v", err)
	}
	for _, fallback := range []string{
		OrderFailover, OrderRoundRobin, OrderRandom, OrderWeightedRandom,
		OrderWeightedRoundRobin, OrderLeastInflight, OrderAdaptive,
		OrderQuotaAware, OrderCostFirst,
	} {
		if err := (AffinityConfig{Fallback: fallback}).Validate(); err != nil {
			t.Errorf("fallback %q should be valid: %v", fallback, err)
		}
	}
	if err := (AffinityConfig{Fallback: OrderRuleBased}).Validate(); err == nil {
		t.Fatal("rule_based affinity fallback should be invalid")
	}

	cost := (CostConfig{Currency: " USD ", DefaultCacheReadTokens: 64}).Normalize()
	if cost.Currency != "USD" || cost.DefaultOutputTokens != 1024 || cost.DefaultCacheReadTokens != 64 {
		t.Fatalf("unexpected cost defaults: %#v", cost)
	}
	if err := cost.Validate(); err != nil {
		t.Fatalf("default cost config is invalid: %v", err)
	}
	if err := (CostConfig{DefaultOutputTokens: -1}).Validate(); err == nil {
		t.Fatal("negative default_output_tokens should be invalid")
	}
	if err := (CostConfig{DefaultCacheReadTokens: -1}).Validate(); err == nil {
		t.Fatal("negative default_cache_read_tokens should be invalid")
	}
}
