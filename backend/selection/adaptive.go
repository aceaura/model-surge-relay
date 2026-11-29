package selection

import (
	"math"
	"sort"
)

func selectAdaptive(candidates []Candidate, request RequestFacts, options *AdaptiveConfig, offset int64) (Result, error) {
	config := AdaptiveConfig{}
	if options != nil {
		config = *options
	}
	config = config.Normalize()
	if err := config.Validate(); err != nil {
		return emptyResult(nil), err
	}

	// Rotating before every stable sort gives cold members, exploration and
	// equal-scoring warm members the same deterministic offset semantics.
	ordered := rotateCandidates(candidates, offset)

	hasColdCandidate := false
	for _, candidate := range ordered {
		if candidate.Performance.LatencySamples < config.MinSamples ||
			candidate.Performance.ThroughputSamples < config.MinSamples {
			hasColdCandidate = true
			break
		}
	}
	if hasColdCandidate {
		sort.SliceStable(ordered, func(i, j int) bool {
			leftCold := ordered[i].Performance.LatencySamples < config.MinSamples ||
				ordered[i].Performance.ThroughputSamples < config.MinSamples
			rightCold := ordered[j].Performance.LatencySamples < config.MinSamples ||
				ordered[j].Performance.ThroughputSamples < config.MinSamples
			return leftCold && !rightCold
		})
		return emptyResult(ordered), nil
	}

	if config.ExploreEvery > 0 && offset%config.ExploreEvery == 0 {
		return emptyResult(ordered), nil
	}

	expectedOutput := request.OutputTokens
	if expectedOutput <= 0 {
		expectedOutput = config.DefaultOutputTokens
	}
	if expectedOutput < 0 {
		expectedOutput = 0
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		left := adaptiveScore(ordered[i].Performance, expectedOutput)
		right := adaptiveScore(ordered[j].Performance, expectedOutput)
		return left < right
	})
	return emptyResult(ordered), nil
}

func adaptiveScore(performance Performance, expectedOutput int64) float64 {
	ttft := performance.TTFTEWMA
	throughput := performance.ThroughputEWMA
	if math.IsNaN(ttft) || math.IsInf(ttft, 0) || ttft < 0 ||
		math.IsNaN(throughput) || math.IsInf(throughput, 0) || throughput <= 0 {
		return math.Inf(1)
	}
	return ttft + float64(expectedOutput)/throughput
}
