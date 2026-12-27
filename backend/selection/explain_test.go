package selection

import (
	"fmt"
	"math/rand"
	"reflect"
	"testing"
)

var explanationOrders = []string{
	OrderFailover, OrderRoundRobin, OrderRandom, OrderWeightedRandom,
	OrderWeightedRoundRobin, OrderLeastInflight, OrderAdaptive,
	OrderQuotaAware, OrderCostFirst, OrderSessionAffinity, OrderRuleBased,
	OrderStickyFailover,
}

func TestExplainOrderingInvariantAllModes1000Iterations(t *testing.T) {
	for _, order := range explanationOrders {
		t.Run(order, func(t *testing.T) {
			random := rand.New(rand.NewSource(20261219))
			for iteration := 0; iteration < 1000; iteration++ {
				candidates := randomExplanationCandidates(random)
				request := RequestFacts{
					Protocol: "openai_chat", Stream: random.Intn(2) == 0,
					RawBytes: int64(random.Intn(4001)), OutputTokens: int64(random.Intn(2049)),
				}
				if iteration%2 == 0 {
					request.SessionKey = fmt.Sprintf("session-%d", iteration)
				}
				options := explanationTestOptions()
				offset := random.Int63n(1000) - 500
				seed := random.Int63()

				plain, plainErr := Select(order, candidates, request, options, offset, seed)
				explained, explainedErr := Select(order, candidates, request, withExplain(options), offset, seed)
				if (plainErr == nil) != (explainedErr == nil) {
					t.Fatalf("iteration %d: errors differ: plain=%v explained=%v", iteration, plainErr, explainedErr)
				}
				if plainErr != nil {
					continue
				}
				if !reflect.DeepEqual(plain.Candidates, explained.Candidates) {
					t.Fatalf("iteration %d changed candidate ordering:\nplain=%v\nexplained=%v",
						iteration, dispatcherCandidateIDs(plain.Candidates), dispatcherCandidateIDs(explained.Candidates))
				}
				if !reflect.DeepEqual(plain.Excluded, explained.Excluded) ||
					plain.MatchedRule != explained.MatchedRule ||
					!reflect.DeepEqual(plain.RuleIndex, explained.RuleIndex) ||
					plain.SessionKeyFound != explained.SessionKeyFound {
					t.Fatalf("iteration %d changed selection behavior: plain=%+v explained=%+v", iteration, plain, explained)
				}
				if plain.Scores != nil || plain.Fallback == nil ||
					!reflect.DeepEqual(plain.Fallback, explained.Fallback) {
					t.Fatalf("iteration %d changed fallback or allocated scores with Explain=false: plain=%+v explained=%+v", iteration, plain.Fallback, explained.Fallback)
				}
				if explained.Scores == nil || explained.Fallback == nil {
					t.Fatalf("iteration %d omitted explanation collections", iteration)
				}
				for _, candidate := range explained.Candidates {
					if _, exists := explained.Scores[candidate.UpstreamID]; !exists {
						t.Fatalf("iteration %d omitted candidate %q explanation", iteration, candidate.UpstreamID)
					}
				}
			}
		})
	}
}

func withExplain(options Options) Options {
	options.Explain = true
	return options
}

func explanationTestOptions() Options {
	return Options{
		Adaptive: &AdaptiveConfig{MinSamples: 3, ExploreEvery: 7, DefaultOutputTokens: 512},
		Affinity: &AffinityConfig{Fallback: OrderRoundRobin},
		Cost:     &CostConfig{Currency: "USD", DefaultOutputTokens: 512, DefaultCacheReadTokens: 16},
		Rule: &RuleConfig{
			Rules: []Rule{{
				Name: "stream", When: []Condition{{Source: "stream", Op: "eq", Value: true}},
			}},
			Unmatched: "all", FallbackOrder: OrderWeightedRoundRobin,
		},
	}
}

func randomExplanationCandidates(random *rand.Rand) []Candidate {
	count := random.Intn(9)
	candidates := make([]Candidate, count)
	for index := range candidates {
		quotaLimit := int64(0)
		if random.Intn(2) == 0 {
			quotaLimit = 100
		}
		currency := "USD"
		if random.Intn(7) == 0 {
			currency = ""
		}
		candidates[index] = Candidate{
			UpstreamID: fmt.Sprintf("u%d", index), Name: fmt.Sprintf("name-%d", random.Intn(5)),
			Position: random.Intn(count + 1), Weight: random.Intn(6) - 1,
			ActivePosition: 1, Active: index == 1,
			Inflight: int64(random.Intn(20)),
			Routing: Routing{
				Pricing: Pricing{
					Currency: currency, InputMicrosPerMillion: uint64(random.Intn(100)),
					OutputMicrosPerMillion: uint64(random.Intn(100)), CacheReadMicrosPerMillion: uint64(random.Intn(20)),
					RequestMicros: uint64(random.Intn(100)),
				},
				Quota: Quota{RequestsPerMinute: quotaLimit},
			},
			Performance: Performance{
				TTFTEWMA: random.Float64() * 500, ThroughputEWMA: random.Float64() * 100,
				LatencySamples: int64(random.Intn(6)), ThroughputSamples: int64(random.Intn(6)),
			},
			Usage: UsageWindows{MinuteRequests: int64(random.Intn(120))},
		}
	}
	return candidates
}

func TestExplainPopulatesEveryMode(t *testing.T) {
	candidates := []Candidate{
		{
			UpstreamID: "a", Name: "a", Position: 0, Weight: 1, Inflight: 4,
			ActivePosition: 1,
			Routing: Routing{
				Pricing: Pricing{Currency: "USD", RequestMicros: 20},
				Quota:   Quota{RequestsPerMinute: 100},
			},
			Performance: Performance{TTFTEWMA: 2, ThroughputEWMA: 20, LatencySamples: 3, ThroughputSamples: 3},
			Usage:       UsageWindows{MinuteRequests: 25},
		},
		{
			UpstreamID: "b", Name: "b", Position: 1, Weight: 3, Inflight: 2, Active: true, ActivePosition: 1,
			Routing: Routing{
				Pricing: Pricing{Currency: "USD", RequestMicros: 10},
				Quota:   Quota{RequestsPerMinute: 100},
			},
			Performance: Performance{TTFTEWMA: 1, ThroughputEWMA: 10, LatencySamples: 3, ThroughputSamples: 3},
			Usage:       UsageWindows{MinuteRequests: 50},
		},
	}
	options := explanationTestOptions()
	options.Rule.Rules = []Rule{{Name: "all"}}
	request := RequestFacts{Protocol: "openai_chat", SessionKey: "session", RawBytes: 400, OutputTokens: 100}

	for _, order := range explanationOrders {
		t.Run(order, func(t *testing.T) {
			result, err := Select(order, candidates, request, withExplain(options), 1, 42)
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Scores) != 2 {
				t.Fatalf("scores = %+v", result.Scores)
			}
			for _, candidate := range result.Candidates {
				explanation := result.Scores[candidate.UpstreamID]
				switch order {
				case OrderFailover, OrderRoundRobin, OrderStickyFailover, OrderRuleBased:
					if explanation.Note == "" {
						t.Errorf("missing note: %+v", explanation)
					}
				case OrderRandom, OrderWeightedRandom, OrderWeightedRoundRobin:
					if explanation.WeightShare == nil || explanation.Note == "" {
						t.Errorf("missing weight explanation: %+v", explanation)
					}
				case OrderLeastInflight:
					if explanation.Score == nil {
						t.Errorf("missing inflight score: %+v", explanation)
					}
				case OrderCostFirst:
					if explanation.EstimatedCost == nil || explanation.Score == nil {
						t.Errorf("missing cost explanation: %+v", explanation)
					}
				case OrderQuotaAware:
					if explanation.QuotaUtilization == nil || explanation.Score == nil {
						t.Errorf("missing quota explanation: %+v", explanation)
					}
				case OrderAdaptive:
					if explanation.EstimatedTTFT == nil || explanation.EstimatedThroughput == nil ||
						explanation.ColdStart == nil || explanation.Explore == nil || explanation.Score == nil {
						t.Errorf("missing adaptive explanation: %+v", explanation)
					}
				case OrderSessionAffinity:
					if explanation.AffinityHit == nil || !*explanation.AffinityHit || explanation.Note == "" {
						t.Errorf("missing affinity explanation: %+v", explanation)
					}
				}
			}
			if order == OrderRuleBased && (result.RuleIndex == nil || *result.RuleIndex != 0) {
				t.Fatalf("rule index = %v", result.RuleIndex)
			}
		})
	}
}

func TestExplainFallbackInfo(t *testing.T) {
	candidates := basicTestCandidates(1, 2, 1)
	affinity, err := Select(OrderSessionAffinity, candidates, RequestFacts{}, Options{
		Explain: true, Affinity: &AffinityConfig{Fallback: OrderRoundRobin},
	}, 3, 9)
	if err != nil {
		t.Fatal(err)
	}
	assertFallback(t, affinity.Fallback, OrderRoundRobin, "session_key_not_found")
	for _, explanation := range affinity.Scores {
		if explanation.AffinityHit == nil || *explanation.AffinityHit {
			t.Fatalf("fallback affinity marker = %+v", explanation)
		}
	}

	rule, err := Select(OrderRuleBased, candidates, RequestFacts{}, Options{
		Explain: true, Rule: &RuleConfig{Unmatched: "all", FallbackOrder: OrderRandom},
	}, 0, 11)
	if err != nil {
		t.Fatal(err)
	}
	assertFallback(t, rule.Fallback, OrderRandom, "rule_unmatched")
}

func assertFallback(t *testing.T, fallback *FallbackInfo, order, reason string) {
	t.Helper()
	if fallback == nil || !fallback.Used || fallback.Order == nil || *fallback.Order != order ||
		fallback.Reason == nil || *fallback.Reason != reason {
		t.Fatalf("fallback = %+v, want %s/%s", fallback, order, reason)
	}
}
