package selection_test

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/gateway"
	"github.com/aceaura/model-surge-relay/backend/reqlog"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

func conditionRule(cond selection.Condition) selection.RuleConfig {
	return selection.RuleConfig{
		Unmatched: "all", FallbackOrder: selection.OrderFailover, Timezone: "UTC",
		Rules: []selection.Rule{{Name: "r0", When: []selection.Condition{cond}}},
	}
}

func matchesCond(t *testing.T, cond selection.Condition, facts selection.RequestFacts) bool {
	t.Helper()
	cfg := conditionRule(cond)
	res, err := selection.Select(selection.OrderRuleBased, []selection.Candidate{{UpstreamID: "u1", Position: 0}}, facts, selection.Options{Rule: &cfg}, 0, 0)
	if err != nil {
		t.Fatalf("Select condition %+v: %v", cond, err)
	}
	return res.MatchedRule == "r0"
}

func TestNewRuleSourcesValidation(t *testing.T) {
	valid := []selection.Condition{
		{Source: "output_tokens", Op: "exists"},
		{Source: "message_count", Op: "exists"},
		{Source: " OUTPUT_TOKENS ", Op: " EQ ", Value: 0},
		{Source: "output_tokens", Op: "eq", Value: 4096},
		{Source: "output_tokens", Op: "neq", Value: 0},
		{Source: "output_tokens", Op: "gt", Value: 1.0},
		{Source: "output_tokens", Op: "gte", Value: json.Number("1024")},
		{Source: "message_count", Op: "lt", Value: 100},
		{Source: "message_count", Op: "lte", Value: 10},
		{Source: "message_count", Op: "in", Values: []any{0, 3, 8}},
		{Source: "output_tokens", Op: "in", Values: []any{1024, 2048}, Key: "ignored-key"},
	}
	for _, cond := range valid {
		cfg := conditionRule(cond)
		if err := cfg.Validate(); err != nil {
			t.Fatalf("expected valid condition %+v, got %v", cond, err)
		}
	}

	invalid := []struct {
		name string
		cond selection.Condition
		want string
	}{
		{"negative eq", selection.Condition{Source: "output_tokens", Op: "eq", Value: -1}, "non-negative integer"},
		{"fractional value", selection.Condition{Source: "message_count", Op: "gt", Value: 1.5}, "non-negative integer"},
		{"string number rejected", selection.Condition{Source: "output_tokens", Op: "eq", Value: "1024"}, "non-negative integer"},
		{"nil value", selection.Condition{Source: "message_count", Op: "eq"}, "non-negative integer"},
		{"empty in", selection.Condition{Source: "output_tokens", Op: "in", Values: []any{}}, "must not be empty"},
		{"in negative item", selection.Condition{Source: "message_count", Op: "in", Values: []any{1, -2}}, "non-negative integer"},
		{"in string item", selection.Condition{Source: "output_tokens", Op: "in", Values: []any{"512"}}, "non-negative integer"},
		{"contains unsupported", selection.Condition{Source: "output_tokens", Op: "contains", Value: 1}, `unsupported condition op "contains" for source output_tokens`},
		{"regex unsupported", selection.Condition{Source: "message_count", Op: "regex", Value: ".*"}, `unsupported condition op "regex" for source message_count`},
	}
	for _, tc := range invalid {
		cfg := conditionRule(tc.cond)
		err := cfg.Validate()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: expected error containing %q, got %v", tc.name, tc.want, err)
		}
	}
}

func TestOutputTokensConditionSemantics(t *testing.T) {
	facts := selection.RequestFacts{OutputTokens: 4096}
	if !matchesCond(t, selection.Condition{Source: "output_tokens", Op: "exists"}, facts) {
		t.Fatal("output_tokens exists should be true when OutputTokens=4096")
	}
	checks := []struct {
		op    string
		value any
		want  bool
	}{
		{"eq", 4096, true},
		{"neq", 4096, false},
		{"neq", 1024, true},
		{"gt", 4095, true},
		{"gte", 4096, true},
		{"lt", 4096, false},
		{"lte", 4096, true},
	}
	for _, tc := range checks {
		if got := matchesCond(t, selection.Condition{Source: "output_tokens", Op: tc.op, Value: tc.value}, facts); got != tc.want {
			t.Fatalf("output_tokens %s %v = %v, want %v", tc.op, tc.value, got, tc.want)
		}
	}
	if !matchesCond(t, selection.Condition{Source: "output_tokens", Op: "in", Values: []any{1024, 4096}}, facts) {
		t.Fatal("output_tokens in [1024,4096] should match 4096")
	}

	missing := selection.RequestFacts{OutputTokens: 0}
	for _, cond := range []selection.Condition{
		{Source: "output_tokens", Op: "exists"},
		{Source: "output_tokens", Op: "eq", Value: 0},
		{Source: "output_tokens", Op: "neq", Value: 4096},
		{Source: "output_tokens", Op: "gte", Value: 0},
		{Source: "output_tokens", Op: "in", Values: []any{0, 4096}},
	} {
		if matchesCond(t, cond, missing) {
			t.Fatalf("undeclared output_tokens must make non-exists op false (including neq): %+v", cond)
		}
	}
}

func TestMessageCountConditionSemantics(t *testing.T) {
	cases := []struct {
		name  string
		body  map[string]any
		count int
		found bool
	}{
		{"chat 3 messages", map[string]any{"messages": []any{"a", "b", "c"}}, 3, true},
		{"chat empty messages", map[string]any{"messages": []any{}}, 0, true},
		{"redacted 3 items", map[string]any{"messages": "[3 items]"}, 3, true},
		{"redacted 1 item singular", map[string]any{"messages": "[1 item]"}, 1, true},
		{"redacted 0 items", map[string]any{"messages": "[0 items]"}, 0, true},
		{"messages priority over input", map[string]any{"messages": []any{"x", "y"}, "input": []any{"1", "2", "3", "4"}}, 2, true},
		{"responses input array", map[string]any{"input": []any{"a", "b", "c", "d"}}, 4, true},
		{"responses input text", map[string]any{"input": "hello"}, 1, true},
		{"responses input empty text", map[string]any{"input": ""}, 0, true},
		{"responses input redacted 1", map[string]any{"input": "[1 item]"}, 1, true},
		{"nil messages falls back to input", map[string]any{"messages": nil, "input": []any{"a"}}, 1, true},
		{"nil body", nil, 0, false},
		{"empty body", map[string]any{}, 0, false},
		{"non-countable messages", map[string]any{"messages": 42}, 0, false},
		{"overflow placeholder", map[string]any{"messages": "[99999999999999999999999999 items]"}, 0, false},
	}
	for _, tc := range cases {
		facts := selection.RequestFacts{Body: tc.body}
		gotExists := matchesCond(t, selection.Condition{Source: "message_count", Op: "exists"}, facts)
		if gotExists != tc.found {
			t.Fatalf("%s: exists = %v, want %v", tc.name, gotExists, tc.found)
		}
		eqFound := matchesCond(t, selection.Condition{Source: "message_count", Op: "eq", Value: tc.count}, facts)
		if eqFound != tc.found {
			t.Fatalf("%s: eq %d = %v, want %v", tc.name, tc.count, eqFound, tc.found)
		}
		neqFound := matchesCond(t, selection.Condition{Source: "message_count", Op: "neq", Value: 999}, facts)
		if neqFound != tc.found {
			t.Fatalf("%s: neq 999 = %v, want %v", tc.name, neqFound, tc.found)
		}
		if tc.found && tc.count != 0 {
			if !matchesCond(t, selection.Condition{Source: "message_count", Op: "gt", Value: tc.count - 1}, facts) {
				t.Fatalf("%s: gt %d should match", tc.name, tc.count-1)
			}
		}
	}
	if !matchesCond(t, selection.Condition{Source: "message_count", Op: "in", Values: []any{2, 4}}, selection.RequestFacts{Body: map[string]any{"input": []any{1, 2, 3, 4}}}) {
		t.Fatal("message_count in [2,4] should match 4")
	}
}

func TestThreeProtocolOutputTokensEndToEnd(t *testing.T) {
	cases := []struct {
		proto domain.Protocol
		body  string
		want  int64
	}{
		{domain.OpenAIChat, `{"model":"m","messages":[{"role":"user","content":"hi"}],"max_tokens":1024}`, 1024},
		{domain.OpenAIChat, `{"model":"m","messages":[{"role":"user","content":"hi"}],"max_tokens":1024,"max_completion_tokens":8192}`, 8192},
		{domain.OpenAIChat, `{"model":"m","messages":[{"role":"user","content":"hi"}]}`, 0},
		{domain.OpenAIResponses, `{"model":"m","input":"hi","max_output_tokens":2048}`, 2048},
		{domain.OpenAIResponses, `{"model":"m","input":"hi","max_tokens":9999}`, 0},
		{domain.Anthropic, `{"model":"m","max_tokens":6400,"messages":[{"role":"user","content":"hi"}]}`, 6400},
		{domain.Anthropic, `{"model":"m","messages":[{"role":"user","content":"hi"}]}`, 0},
	}
	cands := []selection.Candidate{{UpstreamID: "u1", Position: 0}}
	for _, tc := range cases {
		facts, err := gateway.BuildRequestFactsChecked([]byte(tc.body), tc.proto, false, http.Header{}, nil)
		if err != nil {
			t.Fatalf("BuildRequestFactsChecked %s: %v", tc.proto, err)
		}
		if facts.OutputTokens != tc.want {
			t.Fatalf("%s body %s: OutputTokens = %d, want %d", tc.proto, tc.body, facts.OutputTokens, tc.want)
		}
		cfg := conditionRule(selection.Condition{Source: "output_tokens", Op: "exists"})
		res, err := selection.Select(selection.OrderRuleBased, cands, facts, selection.Options{Rule: &cfg}, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		if got := res.MatchedRule == "r0"; got != (tc.want > 0) {
			t.Fatalf("%s exists rule matched=%v, want %v (OutputTokens=%d)", tc.proto, got, tc.want > 0, tc.want)
		}
	}
}

func TestMessageCountLiveVsRedactedParity(t *testing.T) {
	rawBodies := []string{
		`{"model":"m","messages":[{"role":"user","content":"a"},{"role":"assistant","content":"b"}]}`,
		`{"model":"m","messages":[{"role":"user","content":"a"}]}`,
		`{"model":"m","messages":[]}`,
		`{"model":"m","input":"hello world"}`,
		`{"model":"m","input":""}`,
		`{"model":"m","input":[{"role":"user","content":"a"},{"role":"user","content":"b"},{"role":"user","content":"c"}]}`,
	}
	for _, raw := range rawBodies {
		proto := domain.OpenAIChat
		if strings.Contains(raw, `"input"`) {
			proto = domain.OpenAIResponses
		}
		live, err := gateway.BuildRequestFactsChecked([]byte(raw), proto, false, http.Header{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		redactedRaw := reqlog.RedactRequest([]byte(raw))
		replayBody := map[string]any{}
		if err := json.Unmarshal(redactedRaw, &replayBody); err != nil {
			t.Fatalf("unmarshal redacted %s: %v", string(redactedRaw), err)
		}
		replay := selection.RequestFacts{Protocol: string(proto), Body: replayBody}

		for _, op := range []string{"exists", "eq", "gt", "gte", "lt", "lte", "neq"} {
			for _, n := range []int{0, 1, 2, 3, 5} {
				cond := selection.Condition{Source: "message_count", Op: op, Value: n}
				liveHit := matchesCond(t, cond, live)
				replayHit := matchesCond(t, cond, replay)
				if liveHit != replayHit {
					t.Fatalf("parity mismatch for %s op=%s value=%d: live=%v redacted=%v (redacted=%s)", raw, op, n, liveHit, replayHit, string(redactedRaw))
				}
			}
		}
	}
}

func TestExplainRuleTraceConsistencyWithSelect(t *testing.T) {
	baseCandidates := []selection.Candidate{
		{UpstreamID: "u-a", Name: "A", Position: 2, Routing: selection.Routing{Region: "cn", Capabilities: []string{"tools"}, Tags: map[string]string{"tier": "gold"}}},
		{UpstreamID: "u-b", Name: "B", Position: 0, Routing: selection.Routing{Region: "us", Capabilities: []string{"tools"}, Tags: map[string]string{"tier": "silver"}}},
		{UpstreamID: "u-c", Name: "C", Position: 1, Routing: selection.Routing{Region: "cn", Tags: map[string]string{"tier": "gold"}}},
	}
	sources := []string{"output_tokens", "message_count", "protocol", "header", "hour", "weekday", "time"}
	opsBySource := map[string][]string{
		"output_tokens": {"exists", "eq", "neq", "in", "gt", "gte", "lt", "lte"},
		"message_count": {"exists", "eq", "neq", "in", "gt", "gte", "lt", "lte"},
		"protocol":      {"exists", "eq", "neq", "in"},
		"header":        {"exists", "eq", "neq"},
		"hour":          {"exists", "eq", "gt", "lt"},
		"weekday":       {"exists", "eq", "neq", "in"},
		"time":          {"exists", "eq", "gt", "in"},
	}
	makeCondition := func(rng *rand.Rand) selection.Condition {
		src := sources[rng.Intn(len(sources))]
		ops := opsBySource[src]
		op := ops[rng.Intn(len(ops))]
		cond := selection.Condition{Source: src, Op: op}
		switch src {
		case "output_tokens", "message_count":
			cond.Value = []any{0, 1, 2, 5, 1024, 4096}[rng.Intn(6)]
			cond.Values = []any{0, 1024, 4096}
		case "protocol":
			cond.Value = "openai_chat"
			cond.Values = []any{"openai_chat", "anthropic"}
		case "header":
			cond.Key = "x-tier"
			cond.Value = "vip"
		case "hour":
			cond.Value = rng.Intn(24)
		case "weekday":
			cond.Value = []any{"monday", "tuesday", "wednesday"}[rng.Intn(3)]
			cond.Values = []any{"monday", "wednesday", 2}
		case "time":
			cond.Value = []string{"09:00", "12:30", "23:00"}[rng.Intn(3)]
			cond.Values = []any{"09:00", "12:30"}
		}
		return cond
	}

	rng := rand.New(rand.NewSource(20261225))
	fixedNow := time.Date(2026, 12, 25, 12, 30, 0, 0, time.UTC)
	for iter := 0; iter < 400; iter++ {
		ruleCount := rng.Intn(5)
		rules := make([]selection.Rule, 0, ruleCount)
		for r := 0; r < ruleCount; r++ {
			condCount := rng.Intn(4)
			conds := make([]selection.Condition, 0, condCount)
			for c := 0; c < condCount; c++ {
				conds = append(conds, makeCondition(rng))
			}
			where := selection.RuleWhere{}
			switch rng.Intn(4) {
			case 1:
				where.Regions = []string{"cn"}
			case 2:
				where.Tags = map[string]string{"tier": "gold"}
			case 3:
				where.Capabilities = []string{"nonexistent-cap"}
			}
			percents := []int{0, 1, 25, 50, 75, 100}
			rules = append(rules, selection.Rule{
				Name: fmt.Sprintf("rule-%d", r), When: conds, Where: where, Percent: percents[rng.Intn(len(percents))],
			})
		}
		unmatched := "reject"
		if rng.Intn(2) == 0 {
			unmatched = "all"
		}
		fallbackOrder := selection.OrderFailover
		if rng.Intn(2) == 0 {
			fallbackOrder = selection.OrderRoundRobin
		}
		cfg := &selection.RuleConfig{
			Rules: rules, Unmatched: unmatched, FallbackOrder: fallbackOrder,
			Timezone: "Asia/Shanghai", ContinueOnEmpty: rng.Intn(2) == 0,
		}
		if err := cfg.Validate(); err != nil {
			t.Fatalf("iter %d generated invalid config: %v", iter, err)
		}

		var body map[string]any
		switch rng.Intn(4) {
		case 0:
			body = map[string]any{"messages": []any{"m1", "m2", "m3"}}
		case 1:
			body = map[string]any{"messages": "[1 item]"}
		case 2:
			body = map[string]any{"input": "single"}
		default:
			body = map[string]any{}
		}
		headers := map[string]string{}
		if rng.Intn(2) == 0 {
			headers["X-Tier"] = "vip"
		}
		facts := selection.RequestFacts{
			Protocol: "openai_chat", Body: body, Headers: headers,
			OutputTokens: int64([]int{0, 512, 1024, 4096}[rng.Intn(4)]),
			SessionKey:   fmt.Sprintf("sess-%d", rng.Intn(3)), Now: fixedNow,
		}
		offset := int64(rng.Intn(20))
		seed := int64(rng.Intn(1000))

		plain, err := selection.Select(selection.OrderRuleBased, baseCandidates, facts, selection.Options{Rule: cfg, Explain: false}, offset, seed)
		if err != nil {
			t.Fatalf("iter %d plain Select: %v", iter, err)
		}
		explained, err := selection.Select(selection.OrderRuleBased, baseCandidates, facts, selection.Options{Rule: cfg, Explain: true}, offset, seed)
		if err != nil {
			t.Fatalf("iter %d explained Select: %v", iter, err)
		}
		if plain.RuleTrace != nil {
			t.Fatalf("iter %d: Explain=false must not build RuleTrace", iter)
		}
		if explained.MatchedRule != plain.MatchedRule ||
			!reflect.DeepEqual(explained.RuleIndex, plain.RuleIndex) ||
			!reflect.DeepEqual(explained.Fallback, plain.Fallback) ||
			!reflect.DeepEqual(explained.Candidates, plain.Candidates) ||
			!reflect.DeepEqual(explained.Excluded, plain.Excluded) {
			t.Fatalf("iter %d: Explain=true changed routing outcome!\nplain: rule=%q idx=%v fb=%+v\nexpl:  rule=%q idx=%v fb=%+v", iter, plain.MatchedRule, plain.RuleIndex, plain.Fallback, explained.MatchedRule, explained.RuleIndex, explained.Fallback)
		}

		trace := explained.RuleTrace
		if trace == nil || len(trace) != len(rules) {
			t.Fatalf("iter %d: trace len = %d, want %d (non-nil)", iter, len(trace), len(rules))
		}
		validOutcomes := map[string]bool{
			"matched": true, "empty_fallback": true, "empty_skipped": true,
			"condition_not_met": true, "percent_not_met": true, "not_reached": true,
		}
		matchedCount := 0
		emptyFallbackCount := 0
		for i, entry := range trace {
			if !validOutcomes[entry.Outcome] {
				t.Fatalf("iter %d entry %d unexpected outcome %q", iter, i, entry.Outcome)
			}
			if entry.RuleIndex != i || entry.RuleName != rules[i].Name {
				t.Fatalf("iter %d entry %d index/name mismatch: %+v", iter, i, entry)
			}
			if !entry.Reached && entry.Outcome != "not_reached" {
				t.Fatalf("iter %d entry %d: Reached=false but outcome=%s", iter, i, entry.Outcome)
			}
			if entry.Outcome == "not_reached" && entry.Reached {
				t.Fatalf("iter %d entry %d: outcome=not_reached but Reached=true", iter, i)
			}
			switch entry.Outcome {
			case "matched":
				matchedCount++
				if explained.RuleIndex == nil || *explained.RuleIndex != i || (explained.Fallback != nil && explained.Fallback.Used) {
					t.Fatalf("iter %d entry %d marked matched but Select gave idx=%v fb=%+v", iter, i, explained.RuleIndex, explained.Fallback)
				}
				if entry.WhereMatchedCount <= 0 || !entry.ConditionsMet || entry.PercentPassed == nil || !*entry.PercentPassed {
					t.Fatalf("iter %d entry %d matched with inconsistent gates: %+v", iter, i, entry)
				}
			case "empty_fallback":
				emptyFallbackCount++
				if explained.RuleIndex == nil || *explained.RuleIndex != i || explained.Fallback == nil || !explained.Fallback.Used {
					t.Fatalf("iter %d entry %d marked empty_fallback but Select gave idx=%v fb=%+v", iter, i, explained.RuleIndex, explained.Fallback)
				}
			default:
				if explained.RuleIndex != nil && *explained.RuleIndex == i {
					t.Fatalf("iter %d entry %d has outcome %s yet matches final RuleIndex %d", iter, i, entry.Outcome, *explained.RuleIndex)
				}
			}

			// Condition-level consistency with direct evaluation.
			for _, cond := range entry.Conditions {
				if cond.Op == "in" {
					if cond.Expected == nil {
						t.Fatalf("iter %d condition in Expected must not be nil", iter)
					}
				}
				if !cond.Found && cond.Reason != "eval_error" && cond.Reason != "value_missing" {
					t.Fatalf("iter %d condition !Found must have reason value_missing, got %+v", iter, cond)
				}
				if cond.Reason == "value_missing" && cond.Matched {
					t.Fatalf("iter %d condition reason=value_missing yet Matched=true: %+v", iter, cond)
				}
			}
		}
		if matchedCount > 1 || emptyFallbackCount > 1 {
			t.Fatalf("iter %d: matchedCount=%d emptyFallbackCount=%d, want <=1 each", iter, matchedCount, emptyFallbackCount)
		}
	}
}

func TestExplainRuleTraceDetails(t *testing.T) {
	now := time.Date(2026, 12, 25, 9, 30, 0, 0, time.UTC) // Friday in Asia/Shanghai -> 17:30
	cfg := &selection.RuleConfig{
		Unmatched: "reject", FallbackOrder: "failover", Timezone: "Asia/Shanghai",
		Rules: []selection.Rule{
			{
				Name: "unmatched-rule", Percent: 50,
				When: []selection.Condition{
					{Source: "output_tokens", Op: "gte", Value: 4096},
					{Source: "header", Key: "X-Missing", Op: "neq", Value: "x"},
				},
			},
			{
				Name: "percent-or-empty", Percent: 100,
				When:  []selection.Condition{{Source: "hour", Op: "exists"}},
				Where: selection.RuleWhere{Regions: []string{"mars"}},
			},
			{
				Name: "weekday-time-check",
				When: []selection.Condition{
					{Source: "weekday", Op: "eq", Value: "friday"},
					{Source: "time", Op: "gte", Value: "17:00"},
					{Source: "message_count", Op: "exists"},
				},
			},
		},
	}
	cands := []selection.Candidate{{UpstreamID: "u1", Position: 0, Routing: selection.Routing{Region: "cn"}}}
	req := selection.RequestFacts{OutputTokens: 2048, Body: map[string]any{"messages": []any{"a"}}, Now: now}
	res, err := selection.Select(selection.OrderRuleBased, cands, req, selection.Options{Rule: cfg, Explain: true}, 3, 9)
	if err != nil {
		t.Fatal(err)
	}
	trace := res.RuleTrace
	if len(trace) != 3 {
		t.Fatalf("trace len = %d, want 3", len(trace))
	}

	r0 := trace[0]
	if r0.Reached != true || r0.ConditionsMet || r0.Outcome != "condition_not_met" || r0.PercentPassed != nil {
		t.Fatalf("rule 0 trace mismatch: %+v", r0)
	}
	if r0.Conditions[0].Actual != int64(2048) || !r0.Conditions[0].Found || r0.Conditions[0].Matched || r0.Conditions[0].Reason != "comparison_false" {
		t.Fatalf("rule 0 cond 0 mismatch: %+v", r0.Conditions[0])
	}
	if r0.Conditions[1].Found || r0.Conditions[1].Matched || r0.Conditions[1].Reason != "value_missing" {
		t.Fatalf("rule 0 cond 1 (!found neq) mismatch: %+v", r0.Conditions[1])
	}

	r1 := trace[1]
	if !r1.Reached || !r1.ConditionsMet || r1.Outcome != "empty_fallback" || r1.WhereMatchedCount != 0 || r1.PercentPassed == nil || !*r1.PercentPassed {
		t.Fatalf("rule 1 trace mismatch: %+v", r1)
	}
	if res.RuleIndex == nil || *res.RuleIndex != 1 || res.MatchedRule != "percent-or-empty" || res.Fallback == nil || !res.Fallback.Used {
		t.Fatalf("expected empty fallback to rule 1, got rule=%q idx=%v fb=%+v", res.MatchedRule, res.RuleIndex, res.Fallback)
	}

	r2 := trace[2]
	if r2.Reached || r2.Outcome != "not_reached" {
		t.Fatalf("rule 2 should not be reached when continue_on_empty=false: %+v", r2)
	}
	if !r2.ConditionsMet {
		t.Fatalf("rule 2 conditions should still be evaluated as true (17:30 >= 17:00, friday, message_count exists): %+v", r2.Conditions)
	}
	if r2.Conditions[0].Actual != "friday" || r2.Conditions[1].Actual != "17:30" || r2.Conditions[1].Reason != "matched" {
		t.Fatalf("rule 2 time/weekday actuals mismatch: %+v", r2.Conditions)
	}
	if r2.Conditions[2].Reason != "exists_present" || !r2.Conditions[2].Found {
		t.Fatalf("rule 2 message_count exists trace mismatch: %+v", r2.Conditions[2])
	}

	// Percent gate branch: conditions met, percent < 100, find an offset whose bucket misses.
	missCfg := &selection.RuleConfig{
		Unmatched: "all", FallbackOrder: "failover", Timezone: "UTC",
		Rules: []selection.Rule{
			{Name: "gray", Percent: 1, When: []selection.Condition{{Source: "protocol", Op: "exists"}}},
			{Name: "after-gray", When: []selection.Condition{}},
		},
	}
	for off := int64(0); off < 1000; off++ {
		r, err := selection.Select(selection.OrderRuleBased, cands, selection.RequestFacts{Protocol: "openai_chat"}, selection.Options{Rule: missCfg, Explain: true}, off, 0)
		if err != nil {
			t.Fatal(err)
		}
		if r.RuleTrace[0].Outcome == "percent_not_met" {
			e := r.RuleTrace[0]
			if e.PercentPassed == nil || *e.PercentPassed || e.PercentBucket == nil || *e.PercentBucket < 1 {
				t.Fatalf("percent_not_met trace inconsistent: %+v", e)
			}
			if r.RuleTrace[1].Outcome != "matched" || r.MatchedRule != "after-gray" {
				t.Fatalf("expected fallback to after-gray, got %+v", r)
			}
			return
		}
	}
	t.Fatal("expected at least one offset to miss 1% gray rule within 1000 offsets")
}

func TestExplainRuleTraceEmptySkippedNotFinalFallback(t *testing.T) {
	cfg := &selection.RuleConfig{
		Unmatched: "reject", FallbackOrder: "failover", Timezone: "UTC", ContinueOnEmpty: true,
		Rules: []selection.Rule{
			{
				Name:  "empty-first",
				When:  []selection.Condition{{Source: "protocol", Op: "eq", Value: "openai_chat"}},
				Where: selection.RuleWhere{Regions: []string{"mars"}},
			},
			{
				Name: "second-wins",
				When: []selection.Condition{{Source: "message_count", Op: "gte", Value: 1}},
			},
		},
	}
	cands := []selection.Candidate{{UpstreamID: "u1", Position: 0, Routing: selection.Routing{Region: "cn"}}}
	req := selection.RequestFacts{Protocol: "openai_chat", Body: map[string]any{"messages": []any{"hi"}}}
	res, err := selection.Select(selection.OrderRuleBased, cands, req, selection.Options{Rule: cfg, Explain: true}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if res.MatchedRule != "second-wins" || res.RuleIndex == nil || *res.RuleIndex != 1 || (res.Fallback != nil && res.Fallback.Used) {
		t.Fatalf("expected second-wins direct match without fallback, got rule=%q idx=%v fb=%+v", res.MatchedRule, res.RuleIndex, res.Fallback)
	}
	if len(res.RuleTrace) != 2 {
		t.Fatalf("trace len = %d, want 2", len(res.RuleTrace))
	}
	if e0 := res.RuleTrace[0]; e0.Outcome != "empty_skipped" || !e0.Reached || !e0.ConditionsMet || e0.WhereMatchedCount != 0 {
		t.Fatalf("trace[0] must be empty_skipped: %+v", e0)
	}
	if e1 := res.RuleTrace[1]; e1.Outcome != "matched" || !e1.Reached || e1.WhereMatchedCount != 1 {
		t.Fatalf("trace[1] must be matched: %+v", e1)
	}
}

func TestRuleTraceSkippedForNonRuleBased(t *testing.T) {
	cands := []selection.Candidate{
		{UpstreamID: "u1", Position: 0, Weight: 1},
		{UpstreamID: "u2", Position: 1, Weight: 1},
	}
	for _, order := range []string{selection.OrderFailover, selection.OrderLeastInflight, selection.OrderRoundRobin} {
		res, err := selection.Select(order, cands, selection.RequestFacts{}, selection.Options{Explain: true}, 0, 1)
		if err != nil {
			t.Fatalf("%s Select: %v", order, err)
		}
		if res.RuleTrace != nil {
			t.Fatalf("%s with Explain=true must not build RuleTrace, got %d entries", order, len(res.RuleTrace))
		}
	}
}
