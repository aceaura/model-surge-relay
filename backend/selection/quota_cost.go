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
	return Result{Candidates: ordered, Excluded: excluded, Fallback: &FallbackInfo{Used: false}}, nil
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

// selectCostFirst puts usable prices in the reference currency first and orders
// them by estimated request cost. Overflowing prices follow known non-overflow
// prices, and upstreams without comparable pricing are retained at the end.
func selectCostFirst(candidates []Candidate, request RequestFacts, config *CostConfig) (Result, error) {
	normalized := CostConfig{}
	if config != nil {
		normalized = *config
	}
	normalized = normalized.Normalize()
	if err := normalized.Validate(); err != nil {
		return quotaCostEmptyResult(), err
	}

	inputTokens, cacheReadTokens, outputTokens := costTokenEstimates(request, normalized)
	refCurrency, hasRefCurrency := costReferenceCurrency(candidates, normalized.Currency)

	type pricedCandidate struct {
		candidate Candidate
		cost      uint64
		rank      int
	}
	priced := make([]pricedCandidate, len(candidates))
	for i, candidate := range candidates {
		rank, cost := costCandidateRank(candidate.Routing.Pricing, refCurrency, hasRefCurrency, inputTokens, cacheReadTokens, outputTokens)
		priced[i] = pricedCandidate{candidate: candidate, cost: cost, rank: rank}
	}

	sort.SliceStable(priced, func(i, j int) bool {
		if priced[i].rank != priced[j].rank {
			return priced[i].rank < priced[j].rank
		}
		if priced[i].rank != costRankKnown {
			return false
		}
		return priced[i].cost < priced[j].cost
	})

	ordered := make([]Candidate, len(priced))
	for i := range priced {
		ordered[i] = priced[i].candidate
	}
	return Result{Candidates: ordered, Excluded: make([]Exclusion, 0), Fallback: &FallbackInfo{Used: false}}, nil
}

const (
	costRankKnown = iota
	costRankOverflow
	costRankUnknown
)

func costTokenEstimates(request RequestFacts, config CostConfig) (inputTokens, cacheReadTokens, outputTokens uint64) {
	if request.RawBytes > 0 {
		inputTokens = uint64(request.RawBytes / 4)
	}
	outputTokens = uint64(config.DefaultOutputTokens)
	if request.OutputTokens > 0 {
		outputTokens = uint64(request.OutputTokens)
	}
	cacheReadTokens = uint64(config.DefaultCacheReadTokens)
	if cacheReadTokens > inputTokens {
		cacheReadTokens = inputTokens
	}
	return inputTokens, cacheReadTokens, outputTokens
}

// costReferenceCurrency picks the explicit currency or, when unset, the most
// frequent non-empty currency among candidates (ties resolved by first
// appearance in candidate order).
func costReferenceCurrency(candidates []Candidate, configured string) (string, bool) {
	if configured = strings.TrimSpace(configured); configured != "" {
		return configured, true
	}
	type currencyStat struct {
		display    string
		count      int
		firstIndex int
	}
	stats := make(map[string]currencyStat)
	for index, candidate := range candidates {
		currency := strings.TrimSpace(candidate.Routing.Pricing.Currency)
		if currency == "" {
			continue
		}
		key := strings.ToUpper(currency)
		stat, exists := stats[key]
		if !exists {
			stat = currencyStat{display: currency, firstIndex: index}
		}
		stat.count++
		stats[key] = stat
	}
	best := currencyStat{count: -1}
	for _, stat := range stats {
		if stat.count > best.count || (stat.count == best.count && stat.firstIndex < best.firstIndex) {
			best = stat
		}
	}
	if best.count <= 0 {
		return "", false
	}
	return best.display, true
}

func costCandidateRank(pricing Pricing, refCurrency string, hasRefCurrency bool, inputTokens, cacheReadTokens, outputTokens uint64) (int, uint64) {
	currency := strings.TrimSpace(pricing.Currency)
	if !hasRefCurrency || currency == "" || !strings.EqualFold(currency, refCurrency) {
		return costRankUnknown, 0
	}
	cost, err := estimateRequestCost(pricing, inputTokens, cacheReadTokens, outputTokens)
	if err != nil {
		return costRankOverflow, 0
	}
	return costRankKnown, cost
}

// EstimateRequestCost estimates request cost in pricing micros. Cache read
// tokens fall back to the input token price when CacheReadMicrosPerMillion is 0.
func EstimateRequestCost(pricing Pricing, inputTokens, cacheReadTokens, outputTokens uint64) (uint64, error) {
	return estimateRequestCost(pricing, inputTokens, cacheReadTokens, outputTokens)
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
	cachePrice := pricing.CacheReadMicrosPerMillion
	if cachePrice == 0 {
		cachePrice = pricing.InputMicrosPerMillion
	}
	cacheReadCost, err := tokenCostMicros(cacheReadTokens, cachePrice)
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
	return Result{Candidates: make([]Candidate, 0), Excluded: make([]Exclusion, 0), Fallback: &FallbackInfo{Used: false}}
}
