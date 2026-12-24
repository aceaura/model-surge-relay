package selection

import (
	"fmt"
	"math"
	"sort"
	"time"
)

type adaptiveItem struct {
	candidate Candidate
	score     float64
	successSR float64
	cold      bool
	pureNew   bool
	explore   bool
}

func selectAdaptive(candidates []Candidate, request RequestFacts, options *AdaptiveConfig, offset int64) (Result, error) {
	config := AdaptiveConfig{}
	if options != nil {
		config = *options
	}
	config = config.Normalize()
	if err := config.Validate(); err != nil {
		return emptyResult(nil), err
	}
	ordered, _ := computeAdaptive(candidates, request, config, offset)
	return emptyResult(ordered), nil
}

// computeAdaptive produces both the adaptive candidate order and matching
// explanations so Explain can never diverge from actual selection behavior.
func computeAdaptive(candidates []Candidate, request RequestFacts, config AdaptiveConfig, offset int64) ([]Candidate, map[string]Explanation) {
	config = config.Normalize()
	now := request.Now
	if now.IsZero() {
		now = time.Now()
	}
	expectedOutput := request.OutputTokens
	if expectedOutput <= 0 {
		expectedOutput = config.DefaultOutputTokens
	}
	if expectedOutput < 0 {
		expectedOutput = 0
	}

	rotated := rotateCandidates(candidates, offset)
	warm := make([]adaptiveItem, 0, len(rotated))
	cold := make([]adaptiveItem, 0, len(rotated))
	halfLife := float64(config.HalfLifeSeconds)

	for _, candidate := range rotated {
		performance := candidate.Performance
		elapsedSec := 0.0
		if !performance.UpdatedAt.IsZero() {
			elapsedSec = now.Sub(performance.UpdatedAt).Seconds()
			if elapsedSec < 0 {
				elapsedSec = 0
			}
		}

		baseSR := performance.SuccessEWMA
		if baseSR <= 0 || math.IsNaN(baseSR) {
			baseSR = 1.0
		}
		sr := 1 - (1-baseSR)*math.Pow(0.5, elapsedSec/halfLife)
		if sr < 0.01 || math.IsNaN(sr) {
			sr = 0.01
		} else if sr > 1 {
			sr = 1
		}

		samples := performance.LatencySamples
		if performance.ThroughputSamples < samples {
			samples = performance.ThroughputSamples
		}
		decayWeight := math.Exp(-math.Ln2 * elapsedSec / halfLife)
		effectiveSamples := float64(samples) * decayWeight
		isCold := effectiveSamples < float64(config.MinSamples)
		pureNew := isCold && performance.LatencySamples == 0 &&
			(performance.SuccessEWMA <= 0 || math.IsNaN(performance.SuccessEWMA))

		baseScore := adaptiveScore(performance, expectedOutput)
		score := baseScore / math.Max(sr, 0.05)

		item := adaptiveItem{
			candidate: candidate,
			score:     score,
			successSR: sr,
			cold:      isCold,
			pureNew:   pureNew,
		}
		if isCold {
			cold = append(cold, item)
		} else {
			warm = append(warm, item)
		}
	}

	sort.SliceStable(warm, func(i, j int) bool {
		return warm[i].score < warm[j].score
	})
	sort.SliceStable(cold, func(i, j int) bool {
		if cold[i].pureNew != cold[j].pureNew {
			return cold[i].pureNew
		}
		return cold[i].successSR > cold[j].successSR
	})

	period := config.ExploreEvery
	if period < 2 {
		period = 2
	}
	exploreSlot := normalizeOffset(offset, period) == 0

	ordered := make([]Candidate, 0, len(rotated))
	scores := make(map[string]Explanation, len(rotated))
	appendItem := func(item adaptiveItem) {
		ordered = append(ordered, item.candidate)
		performance := item.candidate.Performance
		explanation := Explanation{
			ColdStart:   explanationBool(item.cold),
			Explore:     explanationBool(item.explore),
			SuccessRate: explanationFloat(item.successSR),
		}
		scoreText := "unavailable"
		if finite(item.score) {
			explanation.Score = explanationFloat(item.score)
			scoreText = fmt.Sprintf("%.4f", item.score)
		}
		if finite(performance.TTFTEWMA) {
			explanation.EstimatedTTFT = explanationFloat(performance.TTFTEWMA)
		}
		if finite(performance.ThroughputEWMA) {
			explanation.EstimatedThroughput = explanationFloat(performance.ThroughputEWMA)
		}
		switch {
		case item.explore:
			explanation.Note = fmt.Sprintf("cold exploration slot; score=%s; success_rate=%.3f", scoreText, item.successSR)
		case item.cold:
			explanation.Note = fmt.Sprintf("cold start behind warm candidates; score=%s; success_rate=%.3f", scoreText, item.successSR)
		default:
			explanation.Note = fmt.Sprintf("warm effective latency score=%s; success_rate=%.3f", scoreText, item.successSR)
		}
		scores[item.candidate.UpstreamID] = explanation
	}

	if exploreSlot && len(cold) > 0 {
		promoted := cold[0]
		promoted.explore = true
		appendItem(promoted)
		for _, item := range warm {
			appendItem(item)
		}
		for _, item := range cold[1:] {
			appendItem(item)
		}
		return ordered, scores
	}

	for _, item := range warm {
		appendItem(item)
	}
	for _, item := range cold {
		appendItem(item)
	}
	return ordered, scores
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
