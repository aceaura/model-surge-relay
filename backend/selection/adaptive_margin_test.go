package selection

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func amCandidate(id string, pos int, ttft float64) Candidate {
	return Candidate{
		UpstreamID: id,
		Name:       id,
		Position:   pos,
		Performance: Performance{
			TTFTEWMA:          ttft,
			ThroughputEWMA:    1024, // expectedOutput 256 -> +0.25s exact
			LatencySamples:    10,
			ThroughputSamples: 10,
			SuccessEWMA:       1,
		},
	}
}

func amColdCandidate(id string, pos int, ttft float64) Candidate {
	c := amCandidate(id, pos, ttft)
	c.Performance.LatencySamples = 0
	c.Performance.ThroughputSamples = 0
	return c
}

func amResultIDs(r Result) []string {
	out := make([]string, 0, len(r.Candidates))
	for _, c := range r.Candidates {
		out = append(out, c.UpstreamID)
	}
	return out
}

func TestAdaptivePerformanceMarginDefaultZeroByteIdentical(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	req := RequestFacts{Protocol: "openai_chat", OutputTokens: 256, Now: now}
	baseCfg := AdaptiveConfig{MinSamples: 3, ExploreEvery: 4, DefaultOutputTokens: 256, HalfLifeSeconds: 300}
	zeroCfg := baseCfg
	zeroCfg.PerformanceMargin = 0

	// Omitting performance_margin in JSON must decode to 0 and re-marshal without the key.
	var fromJSON AdaptiveConfig
	if err := json.Unmarshal([]byte(`{"min_samples":3,"explore_every":4,"default_output_tokens":256,"half_life_seconds":300}`), &fromJSON); err != nil {
		t.Fatal(err)
	}
	if fromJSON.PerformanceMargin != 0 {
		t.Fatalf("decoded default margin = %d, want 0", fromJSON.PerformanceMargin)
	}
	if raw, err := json.Marshal(fromJSON); err != nil || strings.Contains(string(raw), "performance_margin") {
		t.Fatalf("zero margin leaked into JSON: %s err=%v", raw, err)
	}

	candidates := []Candidate{
		amCandidate("w1", 0, 1.75), // score 2.0
		amCandidate("w2", 1, 1.75), // tie -> stable order also tests rotation of ties
		amCandidate("w3", 2, 2.25), // score 2.5
		amColdCandidate("c1", 3, 0.75),
		amColdCandidate("c2", 4, 0.50),
	}
	for offset := int64(-4); offset <= 20; offset++ {
		r0, err := Select(OrderAdaptive, candidates, req, Options{Adaptive: &baseCfg, Explain: true}, offset, 0)
		if err != nil {
			t.Fatal(err)
		}
		rz, err := Select(OrderAdaptive, candidates, req, Options{Adaptive: &zeroCfg, Explain: true}, offset, 0)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(r0.Candidates, rz.Candidates) {
			t.Fatalf("offset %d: margin 0 changed candidate order: %v vs %v", offset, amResultIDs(r0), amResultIDs(rz))
		}
		j0, _ := json.Marshal(r0.Scores)
		jz, _ := json.Marshal(rz.Scores)
		if string(j0) != string(jz) {
			t.Fatalf("offset %d: margin 0 changed scores JSON:\n%s\n%s", offset, j0, jz)
		}
		for id, exp := range rz.Scores {
			if exp.NearOptimal != nil {
				t.Fatalf("offset %d: margin 0 candidate %s has non-nil NearOptimal", offset, id)
			}
		}
	}
}

func TestAdaptivePerformanceMarginThresholdBoundaryAndColdExclusion(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	req := RequestFacts{Protocol: "openai_chat", OutputTokens: 256, Now: now}
	// score = ttft + 0.25. margin=25 -> factor 1.25 exact in binary.
	// best score = 2.0 -> threshold = 2.0*1.25 = 2.5 exact.
	candidates := []Candidate{
		amCandidate("a", 0, 1.75),             // score 2.0 (best)
		amCandidate("b", 1, 2.25),             // score 2.5 (exact boundary -> in)
		amCandidate("c", 2, 2.25+1.0/1024),    // score 2.5009765625 (just above -> out)
		amCandidate("d", 3, 3.75),             // score 4.0 (out)
		amColdCandidate("cold-fast", 4, 0.25), // score 0.5 but cold -> never near-optimal warm
	}
	cfg := &AdaptiveConfig{
		MinSamples: 3, ExploreEvery: 100, DefaultOutputTokens: 256, HalfLifeSeconds: 300,
		PerformanceMargin: 25,
	}

	// offset=1 -> non-explore slot (1%100 != 0), nearCount=2 -> start = 1%2 = 1 -> near [b, a].
	res, err := Select(OrderAdaptive, candidates, req, Options{Adaptive: cfg, Explain: true}, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	wantIDs := []string{"b", "a", "c", "d", "cold-fast"}
	if got := amResultIDs(res); !reflect.DeepEqual(got, wantIDs) {
		t.Fatalf("order = %v, want %v", got, wantIDs)
	}
	for _, id := range []string{"a", "b"} {
		exp := res.Scores[id]
		if exp.NearOptimal == nil || !*exp.NearOptimal {
			t.Fatalf("candidate %s NearOptimal = %+v, want true", id, exp.NearOptimal)
		}
		if !strings.Contains(exp.Note, "near-optimal rotated (margin 25%)") {
			t.Fatalf("candidate %s note missing margin tag: %q", id, exp.Note)
		}
	}
	for _, id := range []string{"c", "d"} {
		exp := res.Scores[id]
		if exp.NearOptimal == nil || *exp.NearOptimal {
			t.Fatalf("candidate %s NearOptimal = %+v, want false", id, exp.NearOptimal)
		}
		if !strings.Contains(exp.Note, "outside near-optimal margin (margin 25%)") {
			t.Fatalf("candidate %s note missing outside tag: %q", id, exp.Note)
		}
	}
	if coldExp := res.Scores["cold-fast"]; coldExp.NearOptimal != nil {
		t.Fatalf("cold candidate NearOptimal = %+v, want nil", coldExp.NearOptimal)
	}
}

func TestAdaptivePerformanceMarginRotatesByOffsetAndKeepsTailOrder(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	req := RequestFacts{Protocol: "openai_chat", OutputTokens: 256, Now: now}
	candidates := []Candidate{
		amCandidate("a", 0, 0.75), // score 1.0
		amCandidate("b", 1, 0.79), // score 1.04
		amCandidate("c", 2, 0.83), // score 1.08 (all <= 1.1 for margin 10)
		amCandidate("d", 3, 1.05), // score 1.30 (outside)
	}
	cfg := &AdaptiveConfig{
		MinSamples: 3, ExploreEvery: 16, DefaultOutputTokens: 256, HalfLifeSeconds: 300,
		PerformanceMargin: 10,
	}
	cases := map[int64][]string{
		-2: {"b", "c", "a", "d"}, // -2 mod 3 = 1
		-1: {"c", "a", "b", "d"}, // -1 mod 3 = 2
		0:  {"a", "b", "c", "d"},
		1:  {"b", "c", "a", "d"},
		2:  {"c", "a", "b", "d"},
		3:  {"a", "b", "c", "d"},
		4:  {"b", "c", "a", "d"},
	}
	for offset, want := range cases {
		res, err := Select(OrderAdaptive, candidates, req, Options{Adaptive: cfg, Explain: true}, offset, 0)
		if err != nil {
			t.Fatal(err)
		}
		if got := amResultIDs(res); !reflect.DeepEqual(got, want) {
			t.Fatalf("offset %d order = %v, want %v", offset, got, want)
		}
	}

	// Single near-optimal candidate: rotation is identity for every offset, only it marked true.
	singleCfg := &AdaptiveConfig{
		MinSamples: 3, ExploreEvery: 16, DefaultOutputTokens: 256, HalfLifeSeconds: 300,
		PerformanceMargin: 2, // 1.04 > 1.02 -> only a in set
	}
	for offset := int64(0); offset < 5; offset++ {
		res, err := Select(OrderAdaptive, candidates, req, Options{Adaptive: singleCfg, Explain: true}, offset, 0)
		if err != nil {
			t.Fatal(err)
		}
		if got := amResultIDs(res); !reflect.DeepEqual(got, []string{"a", "b", "c", "d"}) {
			t.Fatalf("single near-optimal offset %d order = %v", offset, got)
		}
		if res.Scores["a"].NearOptimal == nil || !*res.Scores["a"].NearOptimal {
			t.Fatal("best must be marked NearOptimal")
		}
		if res.Scores["b"].NearOptimal == nil || *res.Scores["b"].NearOptimal {
			t.Fatal("b outside 2% margin must have NearOptimal=false")
		}
	}
}

func TestAdaptivePerformanceMarginInfiniteScoresAndExploreSlot(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	req := RequestFacts{Protocol: "openai_chat", OutputTokens: 256, Now: now}

	// All warm scores +Inf (ThroughputEWMA <= 0) -> no finite near-optimal set, order stable, no panic.
	infCandidates := []Candidate{
		amCandidate("inf1", 0, 1.0),
		amCandidate("inf2", 1, 2.0),
		amCandidate("inf3", 2, 3.0),
	}
	for i := range infCandidates {
		infCandidates[i].Performance.ThroughputEWMA = 0
	}
	infCfg := &AdaptiveConfig{
		MinSamples: 3, ExploreEvery: 16, DefaultOutputTokens: 256, HalfLifeSeconds: 300,
		PerformanceMargin: 10,
	}
	resInf, err := Select(OrderAdaptive, infCandidates, req, Options{Adaptive: infCfg, Explain: true}, 5, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := amResultIDs(resInf); !reflect.DeepEqual(got, []string{"inf3", "inf1", "inf2"}) {
		// Input pre-rotation by offset 5 (5%3=2) yields [inf3, inf1, inf2]; equal +Inf scores keep stable order.
		t.Fatalf("all-inf order = %v, want stable [inf3 inf1 inf2]", got)
	}
	resInfLegacy, err := Select(OrderAdaptive, infCandidates, req, Options{Adaptive: &AdaptiveConfig{
		MinSamples: 3, ExploreEvery: 16, DefaultOutputTokens: 256, HalfLifeSeconds: 300, PerformanceMargin: 0,
	}, Explain: true}, 5, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(resInf.Candidates, resInfLegacy.Candidates) {
		t.Fatalf("all-inf with margin 10 must match legacy order: %v vs %v", amResultIDs(resInf), amResultIDs(resInfLegacy))
	}
	for _, c := range infCandidates {
		exp := resInf.Scores[c.UpstreamID]
		if exp.NearOptimal == nil || *exp.NearOptimal {
			t.Fatalf("inf candidate %s NearOptimal = %+v, want false", c.UpstreamID, exp.NearOptimal)
		}
	}

	// Explore slot still promotes cold[0] first and does not mark it NearOptimal.
	exploreCandidates := []Candidate{
		amCandidate("w1", 0, 0.75), // score 1.0
		amCandidate("w2", 1, 0.77), // score 1.02
		amColdCandidate("cold1", 2, 0.1),
	}
	exploreCfg := &AdaptiveConfig{
		MinSamples: 3, ExploreEvery: 4, DefaultOutputTokens: 256, HalfLifeSeconds: 300,
		PerformanceMargin: 10,
	}
	rExplore, err := Select(OrderAdaptive, exploreCandidates, req, Options{Adaptive: exploreCfg, Explain: true}, 4, 0) // 4%4==0 explore
	if err != nil {
		t.Fatal(err)
	}
	if got := amResultIDs(rExplore); !reflect.DeepEqual(got, []string{"cold1", "w1", "w2"}) {
		t.Fatalf("explore order = %v, want [cold1 w1 w2]", got)
	}
	if exp := rExplore.Scores["cold1"]; exp.Explore == nil || !*exp.Explore || exp.NearOptimal != nil {
		t.Fatalf("explore item explanation = %+v, want explore=true and NearOptimal nil", exp)
	}
	// Non-explore offset=1 rotates near pair -> [w2, w1, cold1].
	rNonExplore, err := Select(OrderAdaptive, exploreCandidates, req, Options{Adaptive: exploreCfg, Explain: true}, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := amResultIDs(rNonExplore); !reflect.DeepEqual(got, []string{"w2", "w1", "cold1"}) {
		t.Fatalf("non-explore order = %v, want [w2 w1 cold1]", got)
	}

	// Explore branch must also apply the rotated warm block: nearCount=3, offset=4 is explore slot (4%4==0)
	// and rotation start = 4%3 = 1 -> warmOrdered [w2, w3, w1], promoted cold first -> [cold1, w2, w3, w1].
	tripleCandidates := []Candidate{
		amCandidate("w1", 0, 0.75), // 1.0
		amCandidate("w2", 1, 0.77), // 1.02
		amCandidate("w3", 2, 0.79), // 1.04
		amColdCandidate("cold1", 3, 0.1),
	}
	rTripleExplore, err := Select(OrderAdaptive, tripleCandidates, req, Options{Adaptive: exploreCfg, Explain: true}, 4, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := amResultIDs(rTripleExplore); !reflect.DeepEqual(got, []string{"cold1", "w2", "w3", "w1"}) {
		t.Fatalf("triple explore rotated order = %v, want [cold1 w2 w3 w1]", got)
	}
}

func TestAdaptivePerformanceMarginValidateBoundsAndExplainParity(t *testing.T) {
	for _, bad := range []int{-1, -50, 51, 100} {
		cfg := AdaptiveConfig{MinSamples: 3, ExploreEvery: 16, DefaultOutputTokens: 256, HalfLifeSeconds: 300, PerformanceMargin: bad}
		if err := cfg.Normalize().Validate(); err == nil {
			t.Fatalf("Validate accepted performance_margin=%d", bad)
		}
		_, err := Select(OrderAdaptive, nil, RequestFacts{}, Options{Adaptive: &cfg}, 0, 0)
		if err == nil {
			t.Fatalf("Select accepted performance_margin=%d", bad)
		}
	}
	for _, good := range []int{0, 1, 5, 25, 50} {
		cfg := AdaptiveConfig{MinSamples: 3, ExploreEvery: 16, DefaultOutputTokens: 256, HalfLifeSeconds: 300, PerformanceMargin: good}
		if err := cfg.Normalize().Validate(); err != nil {
			t.Fatalf("Validate rejected performance_margin=%d: %v", good, err)
		}
	}

	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	req := RequestFacts{Protocol: "openai_chat", OutputTokens: 256, Now: now}
	candidates := []Candidate{
		amCandidate("a", 0, 0.75),
		amCandidate("b", 1, 0.80),
		amCandidate("c", 2, 1.5),
	}
	cfg := &AdaptiveConfig{MinSamples: 3, ExploreEvery: 100, DefaultOutputTokens: 256, HalfLifeSeconds: 300, PerformanceMargin: 10}
	for offset := int64(1); offset < 5; offset++ {
		res, err := Select(OrderAdaptive, candidates, req, Options{Adaptive: cfg, Explain: true}, offset, 0)
		if err != nil {
			t.Fatal(err)
		}
		// Explain runs after selection and must never change candidate ordering.
		plain, err := Select(OrderAdaptive, candidates, req, Options{Adaptive: cfg, Explain: false}, offset, 0)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(plain.Candidates, res.Candidates) {
			t.Fatalf("offset %d Explain changed adaptive order: %v vs %v", offset, amResultIDs(plain), amResultIDs(res))
		}
		if len(res.Candidates) != len(candidates) || res.Scores["a"].NearOptimal == nil {
			t.Fatalf("offset %d missing adaptive explanations: %+v", offset, res.Scores)
		}
	}
}
