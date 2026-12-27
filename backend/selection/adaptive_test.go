package selection

import (
	"math"
	"testing"
)

func adaptiveWarmPerformance(ttft, throughput float64) Performance {
	return Performance{
		TTFTEWMA:          ttft,
		ThroughputEWMA:    throughput,
		LatencySamples:    3,
		ThroughputSamples: 3,
	}
}

func adaptiveTestCandidates() []Candidate {
	return []Candidate{
		{UpstreamID: "a", Name: "a", Position: 0, Performance: adaptiveWarmPerformance(0.1, 10)},
		{UpstreamID: "b", Name: "b", Position: 1, Performance: adaptiveWarmPerformance(0.2, 100)},
		{UpstreamID: "c", Name: "c", Position: 2, Performance: adaptiveWarmPerformance(0.1, 50)},
	}
}

func TestAdaptiveColdStartRotatesAndPrioritizesColdMembers(t *testing.T) {
	candidates := adaptiveTestCandidates()
	for index := range candidates {
		candidates[index].Performance = Performance{}
	}
	result, err := Select(OrderAdaptive, candidates, RequestFacts{}, Options{}, 1, 0)
	requireBasicOrder(t, result, err, "b", "c", "a")

	candidates = adaptiveTestCandidates()
	candidates[0].Performance = Performance{}
	candidates[1].Performance = Performance{LatencySamples: 3}
	candidates[2].Performance = Performance{ThroughputSamples: 3}
	result, err = Select(OrderAdaptive, candidates, RequestFacts{}, Options{}, 2, 0)
	// a and c are pure-new cold (no latency samples and SuccessEWMA <= 0); b has
	// latency samples so it trails pure-new cold candidates inside the cold tier.
	requireBasicOrder(t, result, err, "c", "a", "b")
}

func TestAdaptiveWarmOrderingUsesTTFTAndExpectedOutput(t *testing.T) {
	options := Options{Adaptive: &AdaptiveConfig{
		MinSamples:          3,
		ExploreEvery:        16,
		DefaultOutputTokens: 100,
	}}
	// Scores are a=10.1, b=1.2 and c=2.1 seconds.
	result, err := Select(OrderAdaptive, adaptiveTestCandidates(), RequestFacts{}, options, 1, 0)
	requireBasicOrder(t, result, err, "b", "c", "a")

	// An explicit output estimate overrides the configured default.
	result, err = Select(OrderAdaptive, adaptiveTestCandidates(), RequestFacts{OutputTokens: 1000}, options, 1, 0)
	requireBasicOrder(t, result, err, "b", "c", "a")
}

func TestAdaptiveExploresAtConfiguredOffset(t *testing.T) {
	options := Options{Adaptive: &AdaptiveConfig{
		MinSamples:          3,
		ExploreEvery:        4,
		DefaultOutputTokens: 100,
	}}
	candidates := append(adaptiveTestCandidates(), Candidate{
		UpstreamID: "d", Name: "d", Position: 3,
		Performance: Performance{TTFTEWMA: 0.05, ThroughputEWMA: 100},
	})
	candidates[0].Performance = adaptiveWarmPerformance(0.1, 1000)
	candidates[1].Performance = adaptiveWarmPerformance(0.2, 10)
	candidates[2].Performance = adaptiveWarmPerformance(0.3, 20)

	// Offset four is an exploration slot: cold d is promoted ahead of warm a,c,b.
	result, err := Select(OrderAdaptive, candidates, RequestFacts{}, options, 4, 0)
	requireBasicOrder(t, result, err, "d", "a", "c", "b")

	// Offset five is not an exploration slot: warm score order a,c,b then cold d.
	result, err = Select(OrderAdaptive, candidates, RequestFacts{}, options, 5, 0)
	requireBasicOrder(t, result, err, "a", "c", "b", "d")

	explained, err := Select(OrderAdaptive, candidates, RequestFacts{}, Options{
		Adaptive: options.Adaptive, Explain: true,
	}, 4, 0)
	if err != nil {
		t.Fatal(err)
	}
	if explained.Scores["d"].Explore == nil || !*explained.Scores["d"].Explore ||
		explained.Scores["d"].ColdStart == nil || !*explained.Scores["d"].ColdStart {
		t.Fatalf("promoted cold explanation = %+v", explained.Scores["d"])
	}
	if explained.Scores["a"].Explore == nil || *explained.Scores["a"].Explore {
		t.Fatalf("warm candidate marked explored: %+v", explained.Scores["a"])
	}
}

func TestAdaptiveTiesUseOffsetRotation(t *testing.T) {
	candidates := adaptiveTestCandidates()
	candidates[0].Performance = adaptiveWarmPerformance(1, 100)
	candidates[1].Performance = adaptiveWarmPerformance(1, 100)
	candidates[2].Performance = adaptiveWarmPerformance(1, 50)
	result, err := Select(OrderAdaptive, candidates, RequestFacts{OutputTokens: 100}, Options{}, 1, 0)
	requireBasicOrder(t, result, err, "b", "a", "c")
}

func TestAdaptiveMissingAndInvalidMetricsFallBackConservatively(t *testing.T) {
	candidates := adaptiveTestCandidates()
	for index := range candidates {
		candidates[index].Performance = Performance{LatencySamples: 3, ThroughputSamples: 3}
	}
	result, err := Select(OrderAdaptive, candidates, RequestFacts{}, Options{}, 1, 0)
	requireBasicOrder(t, result, err, "b", "c", "a")

	candidates = adaptiveTestCandidates()
	candidates[0].Performance.ThroughputEWMA = 0
	candidates[2].Performance.ThroughputEWMA = math.NaN()
	result, err = Select(OrderAdaptive, candidates, RequestFacts{OutputTokens: 100}, Options{}, 1, 0)
	requireBasicOrder(t, result, err, "b", "c", "a")
}
