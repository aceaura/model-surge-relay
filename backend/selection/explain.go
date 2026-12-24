package selection

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
)

// explainResult is deliberately run only after a strategy has finished. It
// observes the immutable ordering inputs and never feeds values back into sort
// comparisons, which keeps Explain behavior-neutral by construction.
func explainResult(order string, base []Candidate, request RequestFacts, options Options, offset, seed int64, result *Result) {
	if result.Scores == nil {
		result.Scores = make(map[string]Explanation, len(result.Candidates))
	}
	result.Fallback = &FallbackInfo{Used: false}

	switch order {
	case OrderFailover:
		for rank, candidate := range result.Candidates {
			result.Scores[candidate.UpstreamID] = Explanation{
				Note: fmt.Sprintf("position %d; failover rank %d", candidate.Position, rank+1),
			}
		}
	case OrderStickyFailover:
		activePosition := -1
		maxPosition := -1
		for _, candidate := range base {
			if candidate.ActivePosition >= 0 {
				activePosition = candidate.ActivePosition
			}
			if candidate.Position > maxPosition {
				maxPosition = candidate.Position
			}
		}
		for rank, candidate := range result.Candidates {
			note := fmt.Sprintf("no active upstream; position %d", candidate.Position)
			if activePosition >= 0 {
				note = fmt.Sprintf("active position %d; sticky rank %d", activePosition, stickyRank(candidate, activePosition, maxPosition)+1)
			}
			if candidate.Active {
				note = fmt.Sprintf("active upstream; position %d; rank %d", candidate.Position, rank+1)
			}
			result.Scores[candidate.UpstreamID] = Explanation{Note: note}
		}
	case OrderRoundRobin:
		start := int64(0)
		if len(base) > 0 {
			start = normalizeOffset(offset, int64(len(base)))
		}
		for rank, candidate := range result.Candidates {
			result.Scores[candidate.UpstreamID] = Explanation{
				Note: fmt.Sprintf("offset %d mod %d = %d; rank %d", offset, len(base), start, rank+1),
			}
		}
	case OrderRandom, OrderWeightedRandom:
		shares := weightShares(base)
		for rank, candidate := range result.Candidates {
			result.Scores[candidate.UpstreamID] = Explanation{
				WeightShare: explanationFloat(shares[candidate.UpstreamID]),
				Note:        fmt.Sprintf("seed %d; hash rank %d", seed, rank+1),
			}
		}
	case OrderWeightedRoundRobin:
		shares := weightShares(base)
		sequence, firstSlots := weightedRoundRobinSequence(base)
		start := int64(0)
		if len(sequence) > 0 {
			start = normalizeOffset(offset, int64(len(sequence)))
		}
		for rank, candidate := range result.Candidates {
			result.Scores[candidate.UpstreamID] = Explanation{
				WeightShare: explanationFloat(shares[candidate.UpstreamID]),
				Note: fmt.Sprintf("offset %d lands at sequence slot %d; first slot %d; rank %d",
					offset, start, firstSlots[candidate.UpstreamID], rank+1),
			}
		}
	case OrderLeastInflight:
		for _, candidate := range result.Candidates {
			result.Scores[candidate.UpstreamID] = Explanation{Score: explanationFloat(float64(candidate.Inflight))}
		}
	case OrderCostFirst:
		explainCosts(request, options.Cost, result)
	case OrderQuotaAware:
		for _, candidate := range result.Candidates {
			ratio, _ := quotaUtilization(candidate)
			utilization := float64(ratio.used) / float64(ratio.limit)
			result.Scores[candidate.UpstreamID] = Explanation{
				QuotaUtilization: explanationFloat(utilization),
				Score:            explanationFloat(utilization),
			}
		}
	case OrderAdaptive:
		explainAdaptive(request, options.Adaptive, offset, result)
	case OrderSessionAffinity:
		explainAffinity(request, options.Affinity, result)
	case OrderRuleBased:
		explainRule(options.Rule, result)
	}
}

func explanationFloat(value float64) *float64 {
	return &value
}

func explanationBool(value bool) *bool {
	return &value
}

func explanationString(value string) *string {
	return &value
}

func weightShares(candidates []Candidate) map[string]float64 {
	shares := make(map[string]float64, len(candidates))
	total := float64(0)
	for _, candidate := range candidates {
		total += float64(effectiveWeight(candidate.Weight))
	}
	for _, candidate := range candidates {
		if total > 0 {
			shares[candidate.UpstreamID] = float64(effectiveWeight(candidate.Weight)) / total
		}
	}
	return shares
}

func weightedRoundRobinSequence(candidates []Candidate) ([]string, map[string]int) {
	maxWeight := 0
	for _, candidate := range candidates {
		if weight := effectiveWeight(candidate.Weight); weight > maxWeight {
			maxWeight = weight
		}
	}
	sequence := make([]string, 0, len(candidates))
	first := make(map[string]int, len(candidates))
	for round := 0; round < maxWeight; round++ {
		for _, candidate := range candidates {
			if effectiveWeight(candidate.Weight) <= round {
				continue
			}
			if _, exists := first[candidate.UpstreamID]; !exists {
				first[candidate.UpstreamID] = len(sequence)
			}
			sequence = append(sequence, candidate.UpstreamID)
		}
	}
	return sequence, first
}

func explainCosts(request RequestFacts, config *CostConfig, result *Result) {
	normalized := CostConfig{}
	if config != nil {
		normalized = *config
	}
	normalized = normalized.Normalize()
	inputTokens := uint64(0)
	if request.RawBytes > 0 {
		inputTokens = uint64(request.RawBytes / 4)
	}
	outputTokens := uint64(normalized.DefaultOutputTokens)
	if request.OutputTokens > 0 {
		outputTokens = uint64(request.OutputTokens)
	}
	cacheReadTokens := uint64(normalized.DefaultCacheReadTokens)
	if cacheReadTokens > inputTokens {
		cacheReadTokens = inputTokens
	}
	for _, candidate := range result.Candidates {
		pricing := candidate.Routing.Pricing
		known := pricing.Currency != "" &&
			(normalized.Currency == "" || strings.EqualFold(strings.TrimSpace(pricing.Currency), normalized.Currency))
		if !known {
			result.Scores[candidate.UpstreamID] = Explanation{Note: "pricing unavailable for configured currency"}
			continue
		}
		cost, err := estimateRequestCost(pricing, inputTokens, cacheReadTokens, outputTokens)
		if err != nil {
			result.Scores[candidate.UpstreamID] = Explanation{Note: "cost estimate unavailable"}
			continue
		}
		value := float64(cost)
		result.Scores[candidate.UpstreamID] = Explanation{
			EstimatedCost: explanationFloat(value),
			Score:         explanationFloat(value),
		}
	}
}

func explainAdaptive(request RequestFacts, config *AdaptiveConfig, offset int64, result *Result) {
	normalized := AdaptiveConfig{}
	if config != nil {
		normalized = *config
	}
	normalized = normalized.Normalize()
	hasColdCandidate := false
	for _, candidate := range result.Candidates {
		if adaptiveCold(candidate, normalized.MinSamples) {
			hasColdCandidate = true
			break
		}
	}
	exploring := !hasColdCandidate && normalized.ExploreEvery > 0 && offset%normalized.ExploreEvery == 0
	expectedOutput := request.OutputTokens
	if expectedOutput <= 0 {
		expectedOutput = normalized.DefaultOutputTokens
	}
	if expectedOutput < 0 {
		expectedOutput = 0
	}
	for _, candidate := range result.Candidates {
		cold := adaptiveCold(candidate, normalized.MinSamples)
		explanation := Explanation{
			ColdStart: explanationBool(cold),
			Explore:   explanationBool(exploring),
		}
		if finite(candidate.Performance.TTFTEWMA) {
			explanation.EstimatedTTFT = explanationFloat(candidate.Performance.TTFTEWMA)
		}
		if finite(candidate.Performance.ThroughputEWMA) {
			explanation.EstimatedThroughput = explanationFloat(candidate.Performance.ThroughputEWMA)
		}
		score := adaptiveScore(candidate.Performance, expectedOutput)
		if finite(score) {
			explanation.Score = explanationFloat(score)
		}
		result.Scores[candidate.UpstreamID] = explanation
	}
}

func adaptiveCold(candidate Candidate, minSamples int64) bool {
	return candidate.Performance.LatencySamples < minSamples ||
		candidate.Performance.ThroughputSamples < minSamples
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func explainAffinity(request RequestFacts, config *AffinityConfig, result *Result) {
	normalized := AffinityConfig{}
	if config != nil {
		normalized = *config
	}
	normalized = normalized.Normalize()
	if !result.SessionKeyFound {
		result.Fallback = &FallbackInfo{
			Used: true, Order: explanationString(normalized.Fallback), Reason: explanationString("session_key_not_found"),
		}
		for _, candidate := range result.Candidates {
			explanation := result.Scores[candidate.UpstreamID]
			explanation.AffinityHit = explanationBool(false)
			if explanation.Note == "" {
				explanation.Note = "session key not found; fallback ordering"
			} else {
				explanation.Note += "; session key not found"
			}
			result.Scores[candidate.UpstreamID] = explanation
		}
		return
	}
	for rank, candidate := range result.Candidates {
		digest := sha256.Sum256([]byte(request.SessionKey + candidate.UpstreamID))
		// A derived key may have come from headers/body rather than SessionKey.
		// The bucket note remains useful only for a directly supplied key; all
		// hits still carry an explicit affinity marker without exposing the key.
		note := fmt.Sprintf("rendezvous hash rank %d", rank+1)
		if request.SessionKey != "" {
			note = fmt.Sprintf("rendezvous bucket %d; rank %d", binary.BigEndian.Uint64(digest[:8]), rank+1)
		}
		result.Scores[candidate.UpstreamID] = Explanation{
			AffinityHit: explanationBool(true), Note: note,
		}
	}
}

func explainRule(config *RuleConfig, result *Result) {
	normalized := RuleConfig{}
	if config != nil {
		normalized = *config
	}
	normalized = normalized.Normalize()
	if result.MatchedRule == "" && normalized.Unmatched == "all" {
		result.Fallback = &FallbackInfo{
			Used: true, Order: explanationString(normalized.FallbackOrder), Reason: explanationString("rule_unmatched"),
		}
		return
	}
	for rank, candidate := range result.Candidates {
		note := fmt.Sprintf("position %d; rule fallback rank %d", candidate.Position, rank+1)
		if result.RuleIndex != nil {
			note = fmt.Sprintf("rule[%d] %q matched; position %d; rank %d", *result.RuleIndex, result.MatchedRule, candidate.Position, rank+1)
		}
		result.Scores[candidate.UpstreamID] = Explanation{Note: note}
	}
}
