package selection

import (
	"math"
	"reflect"
	"strings"
	"testing"
)

func TestSelectQuotaAwareUsesMaximumAcrossAllWindows(t *testing.T) {
	candidates := []Candidate{
		{UpstreamID: "minute-requests", Usage: UsageWindows{MinuteRequests: 8}, Routing: Routing{Quota: Quota{RequestsPerMinute: 10}}},
		{UpstreamID: "day-tokens", Usage: UsageWindows{DayTokens: 9}, Routing: Routing{Quota: Quota{TokensPerDay: 10}}},
		{UpstreamID: "maximum-a", Usage: UsageWindows{MinuteTokens: 2, DayRequests: 3}, Routing: Routing{Quota: Quota{TokensPerMinute: 10, RequestsPerDay: 4}}},
		{UpstreamID: "unlimited"},
		{UpstreamID: "maximum-b", Usage: UsageWindows{DayRequests: 6}, Routing: Routing{Quota: Quota{RequestsPerDay: 8}}},
		{UpstreamID: "exhausted-minute", Usage: UsageWindows{MinuteTokens: 10}, Routing: Routing{Quota: Quota{TokensPerMinute: 10}}},
		{UpstreamID: "exhausted-day", Usage: UsageWindows{DayRequests: 11}, Routing: Routing{Quota: Quota{RequestsPerDay: 10}}},
	}
	before := append([]Candidate(nil), candidates...)

	result, err := selectQuotaAware(candidates)
	if err != nil {
		t.Fatalf("selectQuotaAware returned error: %v", err)
	}
	want := []string{"unlimited", "maximum-a", "maximum-b", "minute-requests", "day-tokens"}
	if got := quotaCostCandidateIDs(result.Candidates); !reflect.DeepEqual(got, want) {
		t.Fatalf("candidate order = %v, want %v", got, want)
	}
	if len(result.Excluded) != 2 || result.Excluded[0].Reason != "quota_exhausted" || result.Excluded[1].Reason != "quota_exhausted" {
		t.Fatalf("exclusions = %#v, want two quota_exhausted entries", result.Excluded)
	}
	if !reflect.DeepEqual(candidates, before) {
		t.Fatalf("input candidates were modified:\n got %#v\nwant %#v", candidates, before)
	}
}

func TestSelectQuotaAwareExcludesEveryQuotaWindow(t *testing.T) {
	tests := []struct {
		name  string
		quota Quota
		usage UsageWindows
	}{
		{name: "minute requests", quota: Quota{RequestsPerMinute: 1}, usage: UsageWindows{MinuteRequests: 1}},
		{name: "minute tokens", quota: Quota{TokensPerMinute: 1}, usage: UsageWindows{MinuteTokens: 2}},
		{name: "day requests", quota: Quota{RequestsPerDay: 1}, usage: UsageWindows{DayRequests: 1}},
		{name: "day tokens", quota: Quota{TokensPerDay: 1}, usage: UsageWindows{DayTokens: 2}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result, err := selectQuotaAware([]Candidate{{
				UpstreamID: "limited",
				Routing:    Routing{Quota: test.quota},
				Usage:      test.usage,
			}})
			if err != nil {
				t.Fatal(err)
			}
			if result.Candidates == nil || len(result.Candidates) != 0 {
				t.Fatalf("candidates = %#v, want non-nil empty slice", result.Candidates)
			}
			if len(result.Excluded) != 1 || result.Excluded[0].Reason != "quota_exhausted" {
				t.Fatalf("excluded = %#v", result.Excluded)
			}
		})
	}
}

func TestSelectQuotaAwareComparesLargeRatiosExactly(t *testing.T) {
	candidates := []Candidate{
		{UpstreamID: "larger", Usage: UsageWindows{MinuteRequests: math.MaxInt64 - 1}, Routing: Routing{Quota: Quota{RequestsPerMinute: math.MaxInt64}}},
		{UpstreamID: "smaller", Usage: UsageWindows{DayRequests: math.MaxInt64 - 2}, Routing: Routing{Quota: Quota{RequestsPerDay: math.MaxInt64}}},
	}
	result, err := selectQuotaAware(candidates)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"smaller", "larger"}
	if got := quotaCostCandidateIDs(result.Candidates); !reflect.DeepEqual(got, want) {
		t.Fatalf("candidate order = %v, want %v", got, want)
	}
}

func TestSelectCostFirstPriceOrderAndUnknownLast(t *testing.T) {
	candidates := []Candidate{
		{UpstreamID: "expensive", Routing: Routing{Pricing: Pricing{Currency: "USD", InputMicrosPerMillion: 2_000_000, OutputMicrosPerMillion: 3_000_000}}},
		{UpstreamID: "other-currency", Routing: Routing{Pricing: Pricing{Currency: "EUR", InputMicrosPerMillion: 1}}},
		{UpstreamID: "cheap", Routing: Routing{Pricing: Pricing{Currency: "usd", RequestMicros: 5, InputMicrosPerMillion: 1_000_000, OutputMicrosPerMillion: 2_000_000}}},
		{UpstreamID: "unknown"},
	}
	before := append([]Candidate(nil), candidates...)
	request := RequestFacts{RawBytes: 400, OutputTokens: 10}
	result, err := selectCostFirst(candidates, request, &CostConfig{Currency: "USD", DefaultOutputTokens: 1024})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"cheap", "expensive", "other-currency", "unknown"}
	if got := quotaCostCandidateIDs(result.Candidates); !reflect.DeepEqual(got, want) {
		t.Fatalf("candidate order = %v, want %v", got, want)
	}
	if result.Excluded == nil || len(result.Excluded) != 0 {
		t.Fatalf("excluded = %#v, want non-nil empty slice", result.Excluded)
	}
	if !reflect.DeepEqual(candidates, before) {
		t.Fatal("cost selection modified its input")
	}
}

func TestSelectCostFirstOutputEstimateAndOverride(t *testing.T) {
	candidates := []Candidate{
		{UpstreamID: "token-priced", Routing: Routing{Pricing: Pricing{Currency: "USD", OutputMicrosPerMillion: 1_000_000}}},
		{UpstreamID: "request-priced", Routing: Routing{Pricing: Pricing{Currency: "USD", RequestMicros: 1000}}},
	}
	config := &CostConfig{Currency: "USD", DefaultOutputTokens: 2048}

	withDefault, err := selectCostFirst(candidates, RequestFacts{}, config)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := quotaCostCandidateIDs(withDefault.Candidates), []string{"request-priced", "token-priced"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("default output order = %v, want %v", got, want)
	}
	withOverride, err := selectCostFirst(candidates, RequestFacts{OutputTokens: 1}, config)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := quotaCostCandidateIDs(withOverride.Candidates), []string{"token-priced", "request-priced"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("explicit output order = %v, want %v", got, want)
	}
}

func TestSelectCostFirstUsesBuiltinDefaultOutputTokens(t *testing.T) {
	candidates := []Candidate{
		{UpstreamID: "request-priced", Routing: Routing{Pricing: Pricing{Currency: "USD", RequestMicros: 1500}}},
		{UpstreamID: "token-priced", Routing: Routing{Pricing: Pricing{Currency: "USD", OutputMicrosPerMillion: 1_000_000}}},
	}
	result, err := selectCostFirst(candidates, RequestFacts{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := quotaCostCandidateIDs(result.Candidates), []string{"token-priced", "request-priced"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("default 1024-token order = %v, want %v", got, want)
	}
}

func TestSelectCostFirstCacheReadPriceChangesOrderWithoutDoubleBilling(t *testing.T) {
	candidates := []Candidate{
		{UpstreamID: "cheap-cache", Routing: Routing{Pricing: Pricing{
			Currency: "USD", InputMicrosPerMillion: 1_000_000, CacheReadMicrosPerMillion: 100_000,
		}}},
		{UpstreamID: "cheap-input", Routing: Routing{Pricing: Pricing{
			Currency: "USD", InputMicrosPerMillion: 100_000, CacheReadMicrosPerMillion: 1_000_000,
		}}},
	}
	request := RequestFacts{RawBytes: 400, OutputTokens: 1}
	withoutCache, err := selectCostFirst(candidates, request, &CostConfig{DefaultCacheReadTokens: 0})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := quotaCostCandidateIDs(withoutCache.Candidates), []string{"cheap-input", "cheap-cache"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ordinary input order = %v, want %v", got, want)
	}
	withCache, err := selectCostFirst(candidates, request, &CostConfig{DefaultCacheReadTokens: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := quotaCostCandidateIDs(withCache.Candidates), []string{"cheap-cache", "cheap-input"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("cache read order = %v, want %v", got, want)
	}

	cost, err := estimateRequestCost(Pricing{
		InputMicrosPerMillion: 1_000_000, CacheReadMicrosPerMillion: 100_000, RequestMicros: 7,
	}, 100, 40, 0)
	if err != nil {
		t.Fatal(err)
	}
	if cost != 71 {
		t.Fatalf("partial cache cost = %d, want 60 ordinary input + 4 cache + 7 request = 71", cost)
	}
}

func TestSelectCostFirstPlacesOverflowBetweenKnownAndUnknown(t *testing.T) {
	candidates := []Candidate{
		{UpstreamID: "other-currency", Routing: Routing{Pricing: Pricing{Currency: "EUR", RequestMicros: 1}}},
		{UpstreamID: "overflow-mul", Routing: Routing{Pricing: Pricing{Currency: "USD", OutputMicrosPerMillion: math.MaxUint64}}},
		{UpstreamID: "known", Routing: Routing{Pricing: Pricing{Currency: "USD", InputMicrosPerMillion: 1_000_000, OutputMicrosPerMillion: 2_000_000}}},
		{UpstreamID: "overflow-add", Routing: Routing{Pricing: Pricing{Currency: "USD", InputMicrosPerMillion: 1_000_000, RequestMicros: math.MaxUint64}}},
		{UpstreamID: "unpriced"},
	}
	before := append([]Candidate(nil), candidates...)
	request := RequestFacts{RawBytes: 4, OutputTokens: 10}
	result, err := selectCostFirst(candidates, request, &CostConfig{Currency: "USD"})
	if err != nil {
		t.Fatalf("overflow must not fail selection: %v", err)
	}
	want := []string{"known", "overflow-mul", "overflow-add", "other-currency", "unpriced"}
	if got := quotaCostCandidateIDs(result.Candidates); !reflect.DeepEqual(got, want) {
		t.Fatalf("candidate order = %v, want %v", got, want)
	}
	if result.Excluded == nil || len(result.Excluded) != 0 {
		t.Fatalf("excluded = %#v, want non-nil empty", result.Excluded)
	}
	if !reflect.DeepEqual(candidates, before) {
		t.Fatal("cost_first overflow ordering modified input candidates")
	}
}

func TestEstimateRequestCostOverflow(t *testing.T) {
	if _, err := EstimateRequestCost(Pricing{OutputMicrosPerMillion: math.MaxUint64}, 0, 0, math.MaxInt64); err == nil || !strings.Contains(err.Error(), "overflow") {
		t.Fatalf("output overflow error = %v", err)
	}
	if _, err := EstimateRequestCost(Pricing{InputMicrosPerMillion: 1_000_000, RequestMicros: math.MaxUint64}, 4, 0, 0); err == nil || !strings.Contains(err.Error(), "overflow") {
		t.Fatalf("addition overflow error = %v", err)
	}
}

func TestSelectCostFirstRejectsInvalidDefaultWithoutMutatingConfig(t *testing.T) {
	config := &CostConfig{DefaultOutputTokens: -1}
	before := *config
	result, err := selectCostFirst(nil, RequestFacts{}, config)
	if err == nil {
		t.Fatal("expected invalid default output tokens to fail")
	}
	if result.Candidates == nil || result.Excluded == nil {
		t.Fatalf("error result contains nil slices: %#v", result)
	}
	if *config != before {
		t.Fatalf("config changed from %#v to %#v", before, *config)
	}
}

func quotaCostCandidateIDs(candidates []Candidate) []string {
	ids := make([]string, len(candidates))
	for i, candidate := range candidates {
		ids[i] = candidate.UpstreamID
	}
	return ids
}
