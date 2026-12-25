package selection

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
)

// explainResult is deliberately run only after a strategy has finished. It
// observes the immutable ordering inputs and never feeds values back into sort
// comparisons or mutates Candidates/Fallback, keeping Explain behavior-neutral.
func explainResult(order string, base []Candidate, request RequestFacts, options Options, offset, seed int64, result *Result) {
	if result.Scores == nil {
		result.Scores = make(map[string]Explanation, len(result.Candidates))
	}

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
				Note:        fmt.Sprintf("weight share %.3f; seed %d; rank %d", shares[candidate.UpstreamID], seed, rank+1),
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
		for rank, candidate := range result.Candidates {
			result.Scores[candidate.UpstreamID] = Explanation{
				Score: explanationFloat(float64(candidate.Inflight)),
				Note:  fmt.Sprintf("inflight %d; rank %d", candidate.Inflight, rank+1),
			}
		}
	case OrderCostFirst:
		explainCosts(request, options.Cost, base, result)
	case OrderQuotaAware:
		for rank, candidate := range result.Candidates {
			ratio, _ := quotaUtilization(candidate)
			utilization := float64(ratio.used) / float64(ratio.limit)
			result.Scores[candidate.UpstreamID] = Explanation{
				QuotaUtilization: explanationFloat(utilization),
				Score:            explanationFloat(utilization),
				Note:             fmt.Sprintf("quota utilization %.4f (%d/%d); rank %d", utilization, ratio.used, ratio.limit, rank+1),
			}
		}
	case OrderAdaptive:
		explainAdaptive(request, options.Adaptive, offset, base, result)
	case OrderSessionAffinity:
		explainAffinity(request, options, result)
	case OrderRuleBased:
		explainRule(options.Rule, request, offset, result)
	}
}

func explanationFloat(value float64) *float64 {
	return &value
}

func explanationBool(value bool) *bool {
	return &value
}

func explanationInt(value int) *int {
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

func explainCosts(request RequestFacts, config *CostConfig, base []Candidate, result *Result) {
	normalized := CostConfig{}
	if config != nil {
		normalized = *config
	}
	normalized = normalized.Normalize()
	inputTokens, cacheReadTokens, outputTokens := costTokenEstimates(request, normalized)
	refCurrency, hasRefCurrency := costReferenceCurrency(base, normalized.Currency)

	for _, candidate := range result.Candidates {
		pricing := candidate.Routing.Pricing
		rank, cost := costCandidateRank(pricing, refCurrency, hasRefCurrency, inputTokens, cacheReadTokens, outputTokens)
		switch rank {
		case costRankKnown:
			value := float64(cost)
			result.Scores[candidate.UpstreamID] = Explanation{
				EstimatedCost: explanationFloat(value),
				Score:         explanationFloat(value),
				Note:          fmt.Sprintf("estimated cost %d micros (%s)", cost, refCurrency),
			}
		case costRankOverflow:
			result.Scores[candidate.UpstreamID] = Explanation{
				Note: fmt.Sprintf("estimated cost overflows uint64 (%s); placed after normal priced candidates", refCurrency),
			}
		default:
			note := "pricing missing or currency does not match reference currency"
			if hasRefCurrency {
				note = fmt.Sprintf("pricing missing or currency does not match reference currency %s", refCurrency)
			} else {
				note = "no comparable pricing currency available; kept in original tail order"
			}
			result.Scores[candidate.UpstreamID] = Explanation{Note: note}
		}
	}
}

func explainAdaptive(request RequestFacts, config *AdaptiveConfig, offset int64, base []Candidate, result *Result) {
	normalized := AdaptiveConfig{}
	if config != nil {
		normalized = *config
	}
	normalized = normalized.Normalize()
	if err := normalized.Validate(); err != nil {
		return
	}
	_, scores := computeAdaptive(base, request, normalized, offset)
	for _, candidate := range result.Candidates {
		result.Scores[candidate.UpstreamID] = scores[candidate.UpstreamID]
	}
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func explainAffinity(request RequestFacts, options Options, result *Result) {
	if !result.SessionKeyFound {
		orderText := ""
		if result.Fallback != nil && result.Fallback.Order != nil {
			orderText = *result.Fallback.Order
		}
		for _, candidate := range result.Candidates {
			explanation := result.Scores[candidate.UpstreamID]
			explanation.AffinityHit = explanationBool(false)
			note := "session key not found; fallback ordering"
			if orderText != "" {
				note = fmt.Sprintf("session key not found; fallback order %s", orderText)
			}
			if explanation.Note != "" {
				explanation.Note = note + "; " + explanation.Note
			} else {
				explanation.Note = note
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
		if options.PinnedUpstreamID != "" && candidate.UpstreamID == options.PinnedUpstreamID {
			note = "session pin hit; pinned upstream first; " + note
		}
		result.Scores[candidate.UpstreamID] = Explanation{
			AffinityHit: explanationBool(true), Note: note,
		}
	}
}

func explainRule(config *RuleConfig, request RequestFacts, randomSeed int64, result *Result) {
	normalized := RuleConfig{}
	if config != nil {
		normalized = *config
	}
	normalized = normalized.Normalize()

	var bucket *int
	if result.RuleIndex != nil && *result.RuleIndex >= 0 && *result.RuleIndex < len(normalized.Rules) {
		rule := normalized.Rules[*result.RuleIndex]
		if rule.Percent > 0 && rule.Percent < 100 {
			value := rulePercentBucket(randomSeed, *result.RuleIndex, rule.Name, request.SessionKey)
			bucket = &value
		}
	}

	for rank, candidate := range result.Candidates {
		explanation := result.Scores[candidate.UpstreamID]
		var note string
		switch {
		case result.Fallback != nil && result.Fallback.Used:
			orderText, reasonText := "", ""
			if result.Fallback.Order != nil {
				orderText = *result.Fallback.Order
			}
			if result.Fallback.Reason != nil {
				reasonText = *result.Fallback.Reason
			}
			note = fmt.Sprintf("rule fallback order %s (%s); rank %d", orderText, reasonText, rank+1)
			if explanation.Note != "" {
				note += "; " + explanation.Note
			}
		case result.RuleIndex != nil && result.MatchedRule != "":
			note = fmt.Sprintf("rule[%d] %q matched; position %d; rank %d", *result.RuleIndex, result.MatchedRule, candidate.Position, rank+1)
		default:
			note = fmt.Sprintf("position %d; rule rank %d", candidate.Position, rank+1)
		}
		if bucket != nil {
			note += fmt.Sprintf("; gray bucket %d", *bucket)
			explanation.Bucket = explanationInt(*bucket)
		}
		explanation.Note = note
		result.Scores[candidate.UpstreamID] = explanation
	}
}
