package selection

import (
	"fmt"
	"sort"
	"strings"
)

// Select returns a deterministic ordering without mutating candidates or request.
// Offset and seed are interpreted only by strategies that need them.
func Select(order string, candidates []Candidate, request RequestFacts, options Options, offset, seed int64) (Result, error) {
	ordered := make([]Candidate, len(candidates))
	copy(ordered, candidates)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Position != ordered[j].Position {
			return ordered[i].Position < ordered[j].Position
		}
		leftName := strings.ToLower(ordered[i].Name)
		rightName := strings.ToLower(ordered[j].Name)
		if leftName != rightName {
			return leftName < rightName
		}
		return ordered[i].UpstreamID < ordered[j].UpstreamID
	})

	var (
		result Result
		err    error
	)
	switch order {
	case OrderFailover:
		result = selectFailover(ordered)
	case OrderRoundRobin:
		result = selectRoundRobin(ordered, offset)
	case OrderRandom:
		result = selectRandom(ordered, request.Protocol, seed)
	case OrderWeightedRandom:
		result = selectWeightedRandom(ordered, request.Protocol, seed)
	case OrderWeightedRoundRobin:
		result = selectWeightedRoundRobin(ordered, offset)
	case OrderLeastInflight:
		result = selectLeastInflight(ordered)
	case OrderAdaptive:
		result, err = selectAdaptive(ordered, request, options.Adaptive, offset)
	case OrderQuotaAware:
		result, err = selectQuotaAware(ordered)
	case OrderCostFirst:
		result, err = selectCostFirst(ordered, request, options.Cost)
	case OrderSessionAffinity:
		result, err = selectSessionAffinity(ordered, request, options.Affinity, options, offset, seed)
	case OrderRuleBased:
		result, err = selectRuleBased(ordered, request, options.Rule, options, offset, seed)
	case OrderStickyFailover:
		result = selectStickyFailover(ordered)
	default:
		err = fmt.Errorf("unknown selection order %q", order)
	}

	if result.Candidates == nil {
		result.Candidates = make([]Candidate, 0)
	}
	if result.Excluded == nil {
		result.Excluded = make([]Exclusion, 0)
	}
	if err == nil && result.Fallback == nil {
		result.Fallback = &FallbackInfo{Used: false}
	}
	if err == nil && options.Explain {
		explainResult(order, ordered, request, options, offset, seed, &result)
		if order == OrderRuleBased {
			result.RuleTrace = ExplainRuleTrace(options.Rule, ordered, request, offset)
		}
	}
	return result, err
}
