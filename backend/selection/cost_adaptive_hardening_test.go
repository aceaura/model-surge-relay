package selection

import (
	"math"
	"reflect"
	"testing"
	"time"
)

func TestEstimateRequestCostCacheFallbackAndExplicitPrice(t *testing.T) {
	pricing := Pricing{
		Currency: "USD", InputMicrosPerMillion: 1_000_000, OutputMicrosPerMillion: 2_000_000,
		RequestMicros: 7,
	}
	fallbackCost, err := EstimateRequestCost(pricing, 100, 40, 10)
	if err != nil {
		t.Fatal(err)
	}
	// Input 1 micro/token, output 2 micros/token: 100*1 + 10*2 + 7 = 127 (cache
	// tokens billed at input price when CacheReadMicrosPerMillion == 0).
	if fallbackCost != 127 {
		t.Fatalf("cache fallback cost = %d, want 127", fallbackCost)
	}
	explicitCost, err := EstimateRequestCost(Pricing{
		Currency: "USD", InputMicrosPerMillion: 1_000_000, OutputMicrosPerMillion: 2_000_000,
		CacheReadMicrosPerMillion: 100_000, RequestMicros: 7,
	}, 100, 40, 10)
	if err != nil {
		t.Fatal(err)
	}
	// ordinary input 60*1 = 60, cache 40*0.1 = 4, output 10*2 = 20, request 7 -> 91.
	if explicitCost != 91 {
		t.Fatalf("explicit cache price cost = %d, want 91", explicitCost)
	}

	// cost_first selection must also use the cache fallback price.
	candidates := []Candidate{
		{UpstreamID: "zero-cache-price", Routing: Routing{Pricing: Pricing{Currency: "USD", InputMicrosPerMillion: 1_000_000}}},
		{UpstreamID: "explicit-cheap-cache", Routing: Routing{Pricing: Pricing{Currency: "USD", InputMicrosPerMillion: 5_000_000, CacheReadMicrosPerMillion: 100_000}}},
	}
	result, err := selectCostFirst(candidates, RequestFacts{RawBytes: 400}, &CostConfig{DefaultCacheReadTokens: 100, DefaultOutputTokens: 1})
	if err != nil {
		t.Fatal(err)
	}
	// inputTokens = 100, cacheRead = 100: first = 100*1 = 100 micros; second = 100*0.1 = 10 micros.
	if got := quotaCostCandidateIDs(result.Candidates); !reflect.DeepEqual(got, []string{"explicit-cheap-cache", "zero-cache-price"}) {
		t.Fatalf("cache fallback cost_first order = %v", got)
	}
}

func TestCostFirstReferenceCurrencyTieAndFrequency(t *testing.T) {
	candidates := []Candidate{
		{UpstreamID: "eur-expensive", Routing: Routing{Pricing: Pricing{Currency: "EUR", RequestMicros: 100}}},
		{UpstreamID: "usd-cheap-1", Routing: Routing{Pricing: Pricing{Currency: "usd", RequestMicros: 10}}},
		{UpstreamID: "usd-cheap-2", Routing: Routing{Pricing: Pricing{Currency: "USD", RequestMicros: 20}}},
	}
	// Currency empty: USD appears twice vs EUR once -> USD is reference currency.
	result, err := selectCostFirst(candidates, RequestFacts{}, &CostConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if got := quotaCostCandidateIDs(result.Candidates); !reflect.DeepEqual(got, []string{"usd-cheap-1", "usd-cheap-2", "eur-expensive"}) {
		t.Fatalf("frequency reference currency order = %v", got)
	}

	// Tie 1 vs 1: first candidate's currency wins (EUR).
	tie := []Candidate{
		{UpstreamID: "eur", Routing: Routing{Pricing: Pricing{Currency: "EUR", RequestMicros: 50}}},
		{UpstreamID: "usd", Routing: Routing{Pricing: Pricing{Currency: "USD", RequestMicros: 1}}},
	}
	result, err = selectCostFirst(tie, RequestFacts{}, &CostConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if got := quotaCostCandidateIDs(result.Candidates); !reflect.DeepEqual(got, []string{"eur", "usd"}) {
		t.Fatalf("tie-break first candidate currency order = %v", got)
	}

	// No currency anywhere: keep original order without failing.
	noCurrency := []Candidate{{UpstreamID: "x"}, {UpstreamID: "y", Routing: Routing{Pricing: Pricing{Currency: " ", RequestMicros: 1}}}}
	result, err = selectCostFirst(noCurrency, RequestFacts{}, &CostConfig{})
	if err != nil || !reflect.DeepEqual(quotaCostCandidateIDs(result.Candidates), []string{"x", "y"}) {
		t.Fatalf("no reference currency order = %v, err=%v", quotaCostCandidateIDs(result.Candidates), err)
	}
}

func TestCostFirstExplainTiersAndNeutrality(t *testing.T) {
	candidates := []Candidate{
		{UpstreamID: "overflow", Position: 0, Routing: Routing{Pricing: Pricing{Currency: "USD", OutputMicrosPerMillion: math.MaxUint64}}},
		{UpstreamID: "known", Position: 1, Routing: Routing{Pricing: Pricing{Currency: "USD", RequestMicros: 50}}},
		{UpstreamID: "foreign", Position: 2, Routing: Routing{Pricing: Pricing{Currency: "EUR", RequestMicros: 1}}},
	}
	// 2M output tokens at MaxUint64 micros/M tokens overflows uint64 total micros.
	options := Options{Cost: &CostConfig{Currency: "USD", DefaultOutputTokens: 2_000_000}}
	plain, err := Select(OrderCostFirst, candidates, RequestFacts{}, options, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	options.Explain = true
	explained, err := Select(OrderCostFirst, candidates, RequestFacts{}, options, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(plain.Candidates, explained.Candidates) {
		t.Fatalf("cost explain changed candidate order")
	}
	if got := quotaCostCandidateIDs(explained.Candidates); !reflect.DeepEqual(got, []string{"known", "overflow", "foreign"}) {
		t.Fatalf("cost tier order = %v", got)
	}
	known := explained.Scores["known"]
	if known.EstimatedCost == nil || known.Score == nil || *known.EstimatedCost != 50 || known.Note == "" {
		t.Fatalf("known cost explanation = %+v", known)
	}
	for _, id := range []string{"overflow", "foreign"} {
		item := explained.Scores[id]
		if item.Score != nil || item.EstimatedCost != nil || item.Note == "" {
			t.Fatalf("%s tier explanation must omit numeric score and explain why: %+v", id, item)
		}
	}
}

func TestAdaptiveSuccessRateDecayAndPenalty(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	updatedAt := now.Add(-100 * time.Second)
	candidates := []Candidate{{
		UpstreamID: "a", Position: 0,
		Performance: Performance{
			TTFTEWMA: 0.1, ThroughputEWMA: 10000, LatencySamples: 10, ThroughputSamples: 10,
			SuccessEWMA: 0.2, UpdatedAt: updatedAt,
		},
	}}
	options := Options{
		Explain: true,
		Adaptive: &AdaptiveConfig{
			MinSamples: 1, ExploreEvery: 16, DefaultOutputTokens: 100, HalfLifeSeconds: 100,
		},
	}
	result, err := Select(OrderAdaptive, candidates, RequestFacts{Now: now}, options, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	explanation := result.Scores["a"]
	if explanation.SuccessRate == nil {
		t.Fatal("SuccessRate must be populated")
	}
	// sr = 1 - (1 - 0.2) * 0.5^(100/100) = 0.6.
	if math.Abs(*explanation.SuccessRate-0.6) > 1e-9 {
		t.Fatalf("decayed success rate = %v, want 0.6", *explanation.SuccessRate)
	}
	// score = (0.1 + 100/10000) / 0.6 = 0.11 / 0.6.
	if explanation.Score == nil || math.Abs(*explanation.Score-(0.11/0.6)) > 1e-9 {
		t.Fatalf("adjusted score = %+v, want %v", explanation.Score, 0.11/0.6)
	}

	// 90% SR at 100ms must beat 30% SR at 60ms at equal throughput.
	pair := []Candidate{
		{UpstreamID: "fast-but-unreliable", Position: 0, Performance: Performance{
			TTFTEWMA: 0.06, ThroughputEWMA: 10000, LatencySamples: 10, ThroughputSamples: 10,
			SuccessEWMA: 0.3, UpdatedAt: now,
		}},
		{UpstreamID: "reliable-100ms", Position: 1, Performance: Performance{
			TTFTEWMA: 0.1, ThroughputEWMA: 10000, LatencySamples: 10, ThroughputSamples: 10,
			SuccessEWMA: 0.9, UpdatedAt: now,
		}},
	}
	res, err := Select(OrderAdaptive, pair, RequestFacts{Now: now}, options, 0, 0)
	requireBasicOrder(t, res, err, "reliable-100ms", "fast-but-unreliable")

	// SuccessEWMA <= 0 is treated as baseSR = 1.0.
	zeroSR := []Candidate{{
		UpstreamID: "untried", Position: 0,
		Performance: Performance{TTFTEWMA: 0.1, ThroughputEWMA: 100, LatencySamples: 10, ThroughputSamples: 10},
	}}
	res, err = Select(OrderAdaptive, zeroSR, RequestFacts{Now: now}, options, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if sr := res.Scores["untried"].SuccessRate; sr == nil || *sr != 1.0 {
		t.Fatalf("SuccessEWMA<=0 must map to base SR 1.0: %+v", sr)
	}
}

func TestAdaptiveHalfLifeSampleDecayAndBoundedExploration(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	config := &AdaptiveConfig{MinSamples: 3, ExploreEvery: 4, DefaultOutputTokens: 100, HalfLifeSeconds: 100}

	// 4 samples decayed by one half-life -> effective 2 samples < MinSamples 3 -> cold.
	decayed := []Candidate{{
		UpstreamID: "decaying", Position: 0,
		Performance: Performance{
			TTFTEWMA: 0.1, ThroughputEWMA: 100, LatencySamples: 4, ThroughputSamples: 4,
			SuccessEWMA: 1.0, UpdatedAt: now.Add(-100 * time.Second),
		},
	}}
	res, err := Select(OrderAdaptive, decayed, RequestFacts{Now: now}, Options{Adaptive: config, Explain: true}, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if cs := res.Scores["decaying"].ColdStart; cs == nil || !*cs {
		t.Fatalf("decayed 2 effective samples should be cold: %+v", res.Scores["decaying"])
	}
	// Fresh 4 samples stay warm.
	decayed[0].Performance.UpdatedAt = now
	res, err = Select(OrderAdaptive, decayed, RequestFacts{Now: now}, Options{Adaptive: config, Explain: true}, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if cs := res.Scores["decaying"].ColdStart; cs == nil || *cs {
		t.Fatalf("fresh 4 samples should be warm: %+v", res.Scores["decaying"])
	}

	pureNew := Candidate{UpstreamID: "pure-new", Position: 1, Performance: Performance{
		TTFTEWMA: 0.5, ThroughputEWMA: 50, UpdatedAt: now,
	}}
	failingCold := Candidate{UpstreamID: "failing-cold", Position: 2, Performance: Performance{
		TTFTEWMA: 0.01, ThroughputEWMA: 10000, SuccessEWMA: 0.2, UpdatedAt: now,
	}}
	warm := Candidate{UpstreamID: "warm", Position: 0, Performance: Performance{
		TTFTEWMA: 0.1, ThroughputEWMA: 100, LatencySamples: 10, ThroughputSamples: 10,
		SuccessEWMA: 0.95, UpdatedAt: now,
	}}
	candidates := []Candidate{pureNew, failingCold, warm}

	pureNewFirstCount := 0
	failingFirstCount := 0
	for offset := int64(0); offset < 40; offset++ {
		result, err := Select(OrderAdaptive, candidates, RequestFacts{Now: now}, Options{Adaptive: config, Explain: true}, offset, 0)
		if err != nil {
			t.Fatal(err)
		}
		first := result.Candidates[0].UpstreamID
		if first == "pure-new" {
			pureNewFirstCount++
		}
		if first == "failing-cold" {
			failingFirstCount++
		}
		isExploreSlot := offset%4 == 0
		pureExp := result.Scores["pure-new"].Explore
		pureCold := result.Scores["pure-new"].ColdStart
		if pureExp == nil || pureCold == nil || !*pureCold || *pureExp != isExploreSlot {
			t.Fatalf("offset %d pure-new markers = %+v", offset, result.Scores["pure-new"])
		}
		if !isExploreSlot {
			// Warm candidates always precede non-promoted cold candidates outside exploration slots.
			if first != "warm" {
				t.Fatalf("offset %d non-explore first = %s, want warm", offset, first)
			}
		}
	}

	// Exactly 10 explore slots in 0..39 and pure-new is cold[0] at each one.
	if pureNewFirstCount != 10 {
		t.Fatalf("pure-new first count = %d, want 10 bounded exploration slots", pureNewFirstCount)
	}
	if failingFirstCount != 0 {
		t.Fatalf("failing cold upstream was promoted %d times, must never repeatedly rank first", failingFirstCount)
	}

	// Explain must not change adaptive ordering.
	plain, err := Select(OrderAdaptive, candidates, RequestFacts{Now: now}, Options{Adaptive: config}, 4, 0)
	if err != nil {
		t.Fatal(err)
	}
	explained, err := Select(OrderAdaptive, candidates, RequestFacts{Now: now}, Options{Adaptive: config, Explain: true}, 4, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(plain.Candidates, explained.Candidates) {
		t.Fatal("adaptive Explain changed candidate order")
	}
}
