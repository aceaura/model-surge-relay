package selection

import (
	"fmt"
	"math/bits"
	"sort"
	"strings"
)

const microsPerMillionTokens = uint64(1_000_000)

// selectQuotaAware orders upstreams by their highest gateway-observed quota
// utilization. A zero (or otherwise non-positive) limit is treated as
// unlimited. Exhausted upstreams are excluded before sorting.
func selectQuotaAware(candidates []Candidate) (Result, error) {
	type utilization struct {
		candidate Candidate
		ratio     quotaUsageRatio
	}

	available := make([]utilization, 0, len(candidates))
	excluded := make([]Exclusion, 0)
	for _, candidate := range candidates {
		ratio, exhausted := quotaUtilization(candidate)
		if exhausted {
			excluded = append(excluded, Exclusion{
				UpstreamID: candidate.UpstreamID,
				Reason:     "quota_exhausted",
			})
			continue
		}
		available = append(available, utilization{candidate: candidate, ratio: ratio})
	}

	sort.SliceStable(available, func(i, j int) bool {
		return compareQuotaUsageRatios(available[i].ratio, available[j].ratio) < 0
	})
	ordered := make([]Candidate, len(available))
	for i := range available {
		ordered[i] = available[i].candidate
	}
	return Result{Candidates: ordered, Excluded: excluded}, nil
}

type quotaUsageRatio struct {
	used  uint64
	limit uint64
}

func quotaUtilization(candidate Candidate) (quotaUsageRatio, bool) {
	quota := candidate.Routing.Quota
	usage := candidate.Usage
	measurements := [...]struct {
		used  int64
		limit int64
	}{
		{usage.MinuteRequests, quota.RequestsPerMinute},
		{usage.MinuteTokens, quota.TokensPerMinute},
		{usage.DayRequests, quota.RequestsPerDay},
		{usage.DayTokens, quota.TokensPerDay},
	}

	maximum := quotaUsageRatio{limit: 1}
	for _, measurement := range measurements {
		if measurement.limit <= 0 {
			continue
		}
		if measurement.used >= measurement.limit {
			return quotaUsageRatio{used: 1, limit: 1}, true
		}
		if measurement.used <= 0 {
			continue
		}
		ratio := quotaUsageRatio{used: uint64(measurement.used), limit: uint64(measurement.limit)}
		if compareQuotaUsageRatios(ratio, maximum) > 0 {
			maximum = ratio
		}
	}
	return maximum, false
}

func compareQuotaUsageRatios(left, right quotaUsageRatio) int {
	leftHi, leftLo := bits.Mul64(left.used, right.limit)
	rightHi, rightLo := bits.Mul64(right.used, left.limit)
	if leftHi < rightHi {
		return -1
	}
	if leftHi > rightHi {
		return 1
	}
	if leftLo < rightLo {
		return -1
	}
	if leftLo > rightLo {
		return 1
	}
	return 0
}

// selectCostFirst puts usable prices in the configured currency first and
// orders them by estimated request cost. Upstreams without usable pricing are
// retained at the end in their original order.
func selectCostFirst(candidates []Candidate, request RequestFacts, config *CostConfig) (Result, error) {
	normalized := CostConfig{}
	if config != nil {
		normalized = *config
	}
	normalized = normalized.Normalize()
	if err := normalized.Validate(); err != nil {
		return quotaCostEmptyResult(), err
	}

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

	currency := normalized.Currency

	type pricedCandidate struct {
		candidate Candidate
		cost      uint64
		known     bool
	}
	priced := make([]pricedCandidate, len(candidates))
	for i, candidate := range candidates {
		pricing := candidate.Routing.Pricing
		known := pricing.Currency != "" &&
			(currency == "" || strings.EqualFold(strings.TrimSpace(pricing.Currency), currency))
		priced[i] = pricedCandidate{candidate: candidate, known: known}
		if !known {
			continue
		}
		cost, err := estimateRequestCost(pricing, inputTokens, cacheReadTokens, outputTokens)
		if err != nil {
			return quotaCostEmptyResult(), fmt.Errorf("estimate cost for upstream %q: %w", candidate.UpstreamID, err)
		}
		priced[i].cost = cost
	}

	sort.SliceStable(priced, func(i, j int) bool {
		if priced[i].known != priced[j].known {
			return priced[i].known
		}
		if !priced[i].known || priced[i].cost == priced[j].cost {
			return false
		}
		return priced[i].cost < priced[j].cost
	})

	ordered := make([]Candidate, len(priced))
	for i := range priced {
		ordered[i] = priced[i].candidate
	}
	return Result{Candidates: ordered, Excluded: make([]Exclusion, 0)}, nil
}

func estimateRequestCost(pricing Pricing, inputTokens, cacheReadTokens, outputTokens uint64) (uint64, error) {
	if cacheReadTokens > inputTokens {
		cacheReadTokens = inputTokens
	}
	ordinaryInputTokens := inputTokens - cacheReadTokens
	inputCost, err := tokenCostMicros(ordinaryInputTokens, pricing.InputMicrosPerMillion)
	if err != nil {
		return 0, fmt.Errorf("input token cost overflows uint64")
	}
	cacheReadCost, err := tokenCostMicros(cacheReadTokens, pricing.CacheReadMicrosPerMillion)
	if err != nil {
		return 0, fmt.Errorf("cache read token cost overflows uint64")
	}
	outputCost, err := tokenCostMicros(outputTokens, pricing.OutputMicrosPerMillion)
	if err != nil {
		return 0, fmt.Errorf("output token cost overflows uint64")
	}

	total := pricing.RequestMicros
	for _, cost := range []uint64{inputCost, cacheReadCost, outputCost} {
		var carry uint64
		total, carry = bits.Add64(total, cost, 0)
		if carry != 0 {
			return 0, fmt.Errorf("total cost overflows uint64")
		}
	}
	return total, nil
}

func tokenCostMicros(tokens, microsPerMillion uint64) (uint64, error) {
	if tokens == 0 || microsPerMillion == 0 {
		return 0, nil
	}
	hi, lo := bits.Mul64(tokens, microsPerMillion)
	// bits.Div64 requires hi < divisor; otherwise the quotient itself cannot
	// fit in uint64. Checking first also avoids a division overflow panic.
	if hi >= microsPerMillionTokens {
		return 0, fmt.Errorf("cost overflows uint64")
	}
	quotient, _ := bits.Div64(hi, lo, microsPerMillionTokens)
	return quotient, nil
}

func quotaCostEmptyResult() Result {
	return Result{Candidates: make([]Candidate, 0), Excluded: make([]Exclusion, 0)}
}
