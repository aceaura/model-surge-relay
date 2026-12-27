package selection

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"reflect"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"
)

func TestRuleConditionValidationMatrix61(t *testing.T) {
	tests := []struct {
		name    string
		cond    Condition
		wantErr string
	}{
		// hour
		{name: "hour eq valid", cond: Condition{Source: "hour", Op: "eq", Value: 14}},
		{name: "hour json number valid", cond: Condition{Source: "hour", Op: "eq", Value: json.Number("23")}},
		{name: "hour in valid", cond: Condition{Source: "hour", Op: "in", Values: []any{0, json.Number("12"), 23.0}}},
		{name: "hour exists ignores value", cond: Condition{Source: "hour", Op: "exists", Value: "not-a-number"}},
		{name: "hour string number rejected", cond: Condition{Source: "hour", Op: "eq", Value: "12"}, wantErr: "condition value must be numeric"},
		{name: "hour negative rejected", cond: Condition{Source: "hour", Op: "gte", Value: -1}, wantErr: "between 0 and 23"},
		{name: "hour 24 rejected", cond: Condition{Source: "hour", Op: "lt", Value: 24}, wantErr: "between 0 and 23"},
		{name: "hour in empty values", cond: Condition{Source: "hour", Op: "in", Values: []any{}}, wantErr: "values must not be empty"},
		{name: "hour in string element", cond: Condition{Source: "hour", Op: "in", Values: []any{8, "9"}}, wantErr: "condition value must be numeric"},
		{name: "hour in out of range element", cond: Condition{Source: "hour", Op: "in", Values: []any{8, 24}}, wantErr: "between 0 and 23"},
		{name: "hour regex rejected", cond: Condition{Source: "hour", Op: "regex", Value: "1"}, wantErr: "unsupported condition op"},
		{name: "hour contains rejected", cond: Condition{Source: "hour", Op: "contains", Value: 1}, wantErr: "unsupported condition op"},
		// weekday
		{name: "weekday name lower", cond: Condition{Source: "weekday", Op: "eq", Value: "monday"}},
		{name: "weekday name mixed case", cond: Condition{Source: "weekday", Op: "neq", Value: "Sunday"}},
		{name: "weekday int zero", cond: Condition{Source: "weekday", Op: "eq", Value: 0}},
		{name: "weekday json number six", cond: Condition{Source: "weekday", Op: "eq", Value: json.Number("6")}},
		{name: "weekday in mixed", cond: Condition{Source: "weekday", Op: "in", Values: []any{"Friday", 6}}},
		{name: "weekday exists ignores value", cond: Condition{Source: "weekday", Op: "exists", Value: true}},
		{name: "weekday gt rejected", cond: Condition{Source: "weekday", Op: "gt", Value: 1}, wantErr: "unsupported condition op"},
		{name: "weekday string number rejected", cond: Condition{Source: "weekday", Op: "eq", Value: "1"}, wantErr: "weekday condition value"},
		{name: "weekday seven rejected", cond: Condition{Source: "weekday", Op: "eq", Value: 7}, wantErr: "weekday condition value"},
		{name: "weekday negative rejected", cond: Condition{Source: "weekday", Op: "eq", Value: -1}, wantErr: "weekday condition value"},
		{name: "weekday fractional rejected", cond: Condition{Source: "weekday", Op: "eq", Value: 1.5}, wantErr: "weekday condition value"},
		{name: "weekday in empty", cond: Condition{Source: "weekday", Op: "in"}, wantErr: "values must not be empty"},
		{name: "weekday in bad element", cond: Condition{Source: "weekday", Op: "in", Values: []any{"monday", "funday"}}, wantErr: "weekday condition value"},
		// time
		{name: "time eq valid", cond: Condition{Source: "time", Op: "eq", Value: "09:30"}},
		{name: "time gt valid", cond: Condition{Source: "time", Op: "gt", Value: "00:00"}},
		{name: "time lte 2359 valid", cond: Condition{Source: "time", Op: "lte", Value: "23:59"}},
		{name: "time in valid", cond: Condition{Source: "time", Op: "in", Values: []any{"00:00", "12:00", "23:59"}}},
		{name: "time exists ignores value", cond: Condition{Source: "time", Op: "exists", Value: 123}},
		{name: "time missing leading zero", cond: Condition{Source: "time", Op: "eq", Value: "9:30"}, wantErr: "HH:MM"},
		{name: "time hour 24", cond: Condition{Source: "time", Op: "eq", Value: "24:00"}, wantErr: "HH:MM"},
		{name: "time minute 60", cond: Condition{Source: "time", Op: "eq", Value: "12:60"}, wantErr: "HH:MM"},
		{name: "time integer rejected", cond: Condition{Source: "time", Op: "eq", Value: 930}, wantErr: "HH:MM"},
		{name: "time in empty", cond: Condition{Source: "time", Op: "in"}, wantErr: "values must not be empty"},
		{name: "time in bad element", cond: Condition{Source: "time", Op: "in", Values: []any{"10:00", "25:00"}}, wantErr: "HH:MM"},
		{name: "time contains rejected", cond: Condition{Source: "time", Op: "contains", Value: "10"}, wantErr: "unsupported condition op"},
		// body / header / original sources
		{name: "body empty key", cond: Condition{Source: "body", Key: "  ", Op: "exists"}, wantErr: "body condition key must not be empty"},
		{name: "body pointer without slash", cond: Condition{Source: "body", Key: "a.b", Op: "eq", Value: 1}, wantErr: "JSON Pointer"},
		{name: "body pointer escaped tokens", cond: Condition{Source: "body", Key: "/a~1b/c~0d", Op: "eq", Value: 1}},
		{name: "body pointer bad escape", cond: Condition{Source: "body", Key: "/a~2b", Op: "eq", Value: 1}, wantErr: "escape"},
		{name: "body pointer empty root rejected in rule", cond: Condition{Source: "body", Key: "", Op: "exists"}, wantErr: "body condition key must not be empty"},
		{name: "body gt string number rejected", cond: Condition{Source: "body", Key: "/n", Op: "gt", Value: "10"}, wantErr: "condition value must be numeric"},
		{name: "body lte json number accepted", cond: Condition{Source: "body", Key: "/n", Op: "lte", Value: json.Number("10")}},
		{name: "body in empty values", cond: Condition{Source: "body", Key: "/n", Op: "in"}, wantErr: "values must not be empty"},
		{name: "exists ignores arbitrary value", cond: Condition{Source: "protocol", Op: "exists", Value: "anything"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			config := RuleConfig{Rules: []Rule{{Name: "r", When: []Condition{test.cond}}}}
			err := config.Validate()
			if test.wantErr == "" {
				if err != nil {
					t.Fatalf("expected valid condition, got %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("error = %v, want substring %q", err, test.wantErr)
			}
		})
	}

	if err := validateJSONPointer(""); err != nil {
		t.Fatalf("validateJSONPointer(empty) must return nil: %v", err)
	}
}

func TestRuleAndAffinitySensitiveHeadersAndTimezoneConfig(t *testing.T) {
	for _, header := range []string{
		"Authorization", "AUTHORIZATION", "cookie", "Set-Cookie", "X-Api-Key",
		"x-csrf-token", "X-Refresh-Token", "access-token", "client-secret", "ocp-apim-subscription-key",
	} {
		rule := RuleConfig{Rules: []Rule{{Name: "r", When: []Condition{{Source: "header", Key: header, Op: "eq", Value: "x"}}}}}
		if err := rule.Validate(); err == nil {
			t.Fatalf("sensitive rule header %q accepted", header)
		}
		affinity := AffinityConfig{Headers: []string{header}}
		if err := affinity.Validate(); err == nil {
			t.Fatalf("sensitive affinity header %q accepted", header)
		}
	}
	if err := (AffinityConfig{Headers: []string{"X-Session-ID"}, BodyPaths: []string{"/session/id"}}).Validate(); err != nil {
		t.Fatalf("non-sensitive affinity keys rejected: %v", err)
	}
	if err := (AffinityConfig{BodyPaths: []string{"session/id"}}).Validate(); err == nil {
		t.Fatal("non-pointer affinity body path accepted")
	}

	badTimezone := RuleConfig{Timezone: "Mars/Olympus", Rules: []Rule{{Name: "r"}}}
	if err := badTimezone.Validate(); err == nil || !strings.Contains(err.Error(), "invalid rule timezone") {
		t.Fatalf("bad timezone error = %v", err)
	}
	for _, percent := range []int{-1, 101} {
		cfg := RuleConfig{Rules: []Rule{{Name: "r", Percent: percent}}}
		if err := cfg.Validate(); err == nil {
			t.Fatalf("percent %d accepted", percent)
		}
	}
	blankTag := RuleConfig{Rules: []Rule{{Name: "r", Where: RuleWhere{Tags: map[string]string{"  ": "x"}}}}}
	if err := blankTag.Validate(); err == nil || !strings.Contains(err.Error(), "rule tag key must not be empty") {
		t.Fatalf("blank tag key error = %v", err)
	}
	normalized := (RuleConfig{}).Normalize()
	if normalized.Timezone != "Local" || normalized.Unmatched != "reject" || normalized.FallbackOrder != OrderFailover {
		t.Fatalf("unexpected normalize defaults: %+v", normalized)
	}
}

func TestRuleTimeSourcesRespectTimezone(t *testing.T) {
	if _, err := time.LoadLocation("Asia/Shanghai"); err != nil {
		t.Fatalf("load Asia/Shanghai: %v", err)
	}
	if _, err := time.LoadLocation("UTC"); err != nil {
		t.Fatalf("load UTC: %v", err)
	}
	// 2026-01-05 is Monday; 16:30 UTC is Tuesday 00:30 in Asia/Shanghai.
	now := time.Date(2026, 1, 5, 16, 30, 0, 0, time.UTC)
	conditions := []struct {
		source string
		op     string
		value  any
		values []any
		want   bool
	}{
		{source: "hour", op: "eq", value: 0, want: true},
		{source: "hour", op: "neq", value: 16, want: true},
		{source: "hour", op: "in", values: []any{0, 1}, want: true},
		{source: "hour", op: "lt", value: 1, want: true},
		{source: "weekday", op: "eq", value: "TUESDAY", want: true},
		{source: "weekday", op: "eq", value: int(time.Tuesday), want: true},
		{source: "weekday", op: "in", values: []any{"monday", int(time.Tuesday)}, want: true},
		{source: "time", op: "eq", value: "00:30", want: true},
		{source: "time", op: "gt", value: "00:00", want: true},
		{source: "time", op: "lt", value: "01:00", want: true},
	}
	cfg := RuleConfig{Timezone: "Asia/Shanghai"}
	loc, err := time.LoadLocation(cfg.Timezone)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range conditions {
		cond := Condition{Source: item.source, Op: item.op, Value: item.value, Values: item.values}
		got, err := ruleConditionMatches(cond, RequestFacts{Now: now}, now, loc)
		if err != nil || got != item.want {
			t.Fatalf("Shanghai condition %+v = %v, %v; want %v", cond, got, err, item.want)
		}
	}
	utcLoc, err := time.LoadLocation("UTC")
	if err != nil {
		t.Fatal(err)
	}
	for _, cond := range []Condition{
		{Source: "hour", Op: "eq", Value: 16},
		{Source: "weekday", Op: "eq", Value: "Monday"},
		{Source: "weekday", Op: "eq", Value: int(time.Monday)},
		{Source: "time", Op: "eq", Value: "16:30"},
	} {
		got, err := ruleConditionMatches(cond, RequestFacts{Now: now}, now, utcLoc)
		if err != nil || !got {
			t.Fatalf("UTC condition %+v = %v, %v", cond, got, err)
		}
	}
	// exists on time sources always matches without evaluating value.
	got, err := ruleConditionMatches(Condition{Source: "time", Op: "exists"}, RequestFacts{}, time.Time{}, nil)
	if err != nil || !got {
		t.Fatalf("time exists = %v, %v", got, err)
	}
}

func TestRulePercentGrayDeterminismAndContinuation(t *testing.T) {
	candidates := []Candidate{{UpstreamID: "a", Position: 0}, {UpstreamID: "b", Position: 1}}
	cfg := &RuleConfig{
		Unmatched:     "all",
		FallbackOrder: OrderRoundRobin,
		Rules: []Rule{
			{Name: "zero", Percent: 0, When: []Condition{{Source: "protocol", Op: "eq", Value: "never"}}},
			{Name: "gray", Percent: 50, When: []Condition{{Source: "protocol", Op: "eq", Value: "openai"}}},
		},
	}

	hits := 0
	const total = 2000
	for i := 0; i < total; i++ {
		key := fmt.Sprintf("session-%d", i)
		request := RequestFacts{Protocol: "openai", SessionKey: key}
		result, err := selectRuleBased(candidates, request, cfg, Options{}, 7, 0)
		if err != nil {
			t.Fatal(err)
		}
		h := fnv.New64a()
		_, _ = h.Write([]byte(fmt.Sprintf("%d|%d|%s|%s", 7, 1, "gray", key)))
		wantHit := h.Sum64()%100 < 50
		gotHit := result.MatchedRule == "gray"
		if gotHit != wantHit {
			t.Fatalf("key %s: matched=%v, want gray hit=%v", key, gotHit, wantHit)
		}
		if gotHit {
			hits++
			if result.Fallback == nil || result.Fallback.Used {
				t.Fatalf("gray hit must not be a fallback: %+v", result.Fallback)
			}
			full, err := Select(OrderRuleBased, candidates, request, Options{Rule: cfg, Explain: true}, 7, 0)
			if err != nil {
				t.Fatal(err)
			}
			if full.Scores["a"].Bucket == nil || *full.Scores["a"].Bucket != int(h.Sum64()%100) {
				t.Fatalf("explanation bucket = %+v, want %d", full.Scores["a"].Bucket, h.Sum64()%100)
			}
			if full.Fallback == nil || full.Fallback.Used {
				t.Fatalf("full explain fallback = %+v", full.Fallback)
			}
		} else {
			// Gray miss continues to Unmatched=all fallback and is NOT sawEmpty.
			if result.MatchedRule != "" || result.Fallback == nil || !result.Fallback.Used ||
				result.Fallback.Reason == nil || *result.Fallback.Reason != "rule_unmatched" {
				t.Fatalf("gray miss must fall back with rule_unmatched (not rule_empty_candidates): %+v", result)
			}
		}
	}
	if hits < 800 || hits > 1200 {
		t.Fatalf("50%% bucket hits = %d/%d, outside expected bounds", hits, total)
	}

	// Percent 0 and 100 never gray-filter.
	fullRule := &RuleConfig{Rules: []Rule{{Name: "all-traffic", Percent: 0}}}
	res, err := selectRuleBased(candidates, RequestFacts{SessionKey: "s"}, fullRule, Options{}, 123, 0)
	if err != nil || res.MatchedRule != "all-traffic" {
		t.Fatalf("percent 0 result = %+v, %v", res, err)
	}
	gray100 := &RuleConfig{Rules: []Rule{{Name: "gray100", Percent: 100}}}
	res, err = Select(OrderRuleBased, candidates, RequestFacts{SessionKey: "s"}, Options{Rule: gray100, Explain: true}, 123, 0)
	if err != nil || res.MatchedRule != "gray100" {
		t.Fatalf("percent 100 result = %+v, %v", res, err)
	}
	if res.Scores["a"].Bucket != nil {
		t.Fatalf("percent 100 must not report gray bucket: %+v", res.Scores["a"])
	}

	// Percent 0 means full traffic and rule order still applies: put a percent 0 rule first.
	fullFirst := &RuleConfig{Rules: []Rule{{Name: "first-full", Percent: 0}, {Name: "second-full", Percent: 100}}}
	res, err = selectRuleBased(candidates, RequestFacts{}, fullFirst, Options{}, 0, 0)
	if err != nil || res.MatchedRule != "first-full" {
		t.Fatalf("percent 0 full-traffic order = %+v, %v", res, err)
	}
}

func TestRuleFallbackChainsAndSawEmptySemantics(t *testing.T) {
	candidates := []Candidate{
		{UpstreamID: "a", Position: 0, Routing: Routing{Region: "us"}},
		{UpstreamID: "b", Position: 1, Routing: Routing{Region: "eu"}},
		{UpstreamID: "c", Position: 2, Routing: Routing{Region: "eu"}},
	}

	// Chained rule_unmatched -> session_key_not_found (final order round_robin).
	chained := &RuleConfig{
		Unmatched: "all", FallbackOrder: OrderSessionAffinity,
		Rules: []Rule{{Name: "never", When: []Condition{{Source: "protocol", Op: "eq", Value: "nope"}}}},
	}
	res, err := Select(OrderRuleBased, candidates, RequestFacts{Protocol: "openai"}, Options{
		Rule: chained, Affinity: &AffinityConfig{Fallback: OrderRoundRobin},
	}, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	assertFallback(t, res.Fallback, OrderRoundRobin, "rule_unmatched -> session_key_not_found")
	if got := ruleCandidateIDs(res.Candidates); !reflect.DeepEqual(got, []string{"b", "c", "a"}) {
		t.Fatalf("nested round_robin order = %v", got)
	}

	// sawEmpty wins over Unmatched=reject and still uses FallbackOrder.
	sawEmpty := &RuleConfig{
		Unmatched: "reject", FallbackOrder: OrderSessionAffinity, ContinueOnEmpty: true,
		Rules: []Rule{
			{Name: "empty-one", Where: RuleWhere{Regions: []string{"mars"}}},
			{Name: "empty-two", Where: RuleWhere{Regions: []string{"venus"}}},
		},
	}
	res, err = Select(OrderRuleBased, candidates, RequestFacts{}, Options{
		Rule: sawEmpty, Affinity: &AffinityConfig{Fallback: OrderRoundRobin}, Explain: true,
	}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	assertFallback(t, res.Fallback, OrderRoundRobin, "rule_empty_candidates -> session_key_not_found")
	if res.MatchedRule != "empty-two" || res.RuleIndex == nil || *res.RuleIndex != 1 {
		t.Fatalf("ContinueOnEmpty must report last empty rule: %+v", res)
	}
	for _, candidate := range res.Candidates {
		explanation := res.Scores[candidate.UpstreamID]
		if !strings.Contains(explanation.Note, "rule_empty_candidates -> session_key_not_found") {
			t.Fatalf("fallback explanation note = %q", explanation.Note)
		}
	}

	// Without ContinueOnEmpty the loop breaks at the first empty rule.
	sawEmpty.ContinueOnEmpty = false
	res, err = selectRuleBased(candidates, RequestFacts{}, sawEmpty, Options{Affinity: &AffinityConfig{Fallback: OrderFailover}}, 0, 0)
	if err != nil || res.MatchedRule != "empty-one" || (res.RuleIndex == nil || *res.RuleIndex != 0) {
		t.Fatalf("stop-on-empty rule = %+v, %v", res, err)
	}
	assertFallback(t, res.Fallback, OrderFailover, "rule_empty_candidates -> session_key_not_found")

	// Pure unmatched with Unmatched=reject rejects every candidate with rule_unmatched.
	reject := &RuleConfig{Unmatched: "reject", Rules: []Rule{{
		Name: "never", When: []Condition{{Source: "stream", Op: "eq", Value: true}},
	}}}
	res, err = Select(OrderRuleBased, candidates, RequestFacts{Stream: false}, Options{Rule: reject}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if res.Candidates == nil || len(res.Candidates) != 0 || res.Fallback == nil || res.Fallback.Used {
		t.Fatalf("reject result = %+v", res)
	}
	for i, exclusion := range res.Excluded {
		if exclusion.Reason != "rule_unmatched" || exclusion.UpstreamID != candidates[i].UpstreamID {
			t.Fatalf("reject exclusion = %+v", exclusion)
		}
	}

	// Explain must not change candidates or nested fallback chain.
	options := Options{Rule: sawEmpty, Affinity: &AffinityConfig{Fallback: OrderRoundRobin}}
	sawEmpty.ContinueOnEmpty = true
	plain, err := Select(OrderRuleBased, candidates, RequestFacts{}, options, 3, 5)
	if err != nil {
		t.Fatal(err)
	}
	options.Explain = true
	explained, err := Select(OrderRuleBased, candidates, RequestFacts{}, options, 3, 5)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(plain.Candidates, explained.Candidates) ||
		!reflect.DeepEqual(plain.Fallback, explained.Fallback) || plain.MatchedRule != explained.MatchedRule {
		t.Fatalf("Explain mutated fallback behavior:\nplain=%+v\nexplained=%+v", plain, explained)
	}
}

func TestSessionAffinityNeverFakesKeyAndFallbackNonNilEverywhere(t *testing.T) {
	candidates := []Candidate{{UpstreamID: "a", Position: 0, Weight: 1}, {UpstreamID: "b", Position: 1, Weight: 2}}
	options := Options{
		Adaptive: &AdaptiveConfig{},
		Affinity: &AffinityConfig{
			Headers: []string{"X-Session-ID"}, BodyPaths: []string{"/session/id"}, Fallback: OrderFailover,
		},
		Rule: &RuleConfig{Unmatched: "all", FallbackOrder: OrderFailover},
	}
	orders := []string{
		OrderFailover, OrderStickyFailover, OrderRoundRobin, OrderWeightedRandom,
		OrderWeightedRoundRobin, OrderRandom, OrderLeastInflight, OrderAdaptive,
		OrderQuotaAware, OrderCostFirst, OrderSessionAffinity, OrderRuleBased,
	}
	for _, order := range orders {
		res, err := Select(order, candidates, RequestFacts{}, options, 0, 1)
		if err != nil {
			t.Fatalf("%s returned error: %v", order, err)
		}
		if res.Candidates == nil || res.Excluded == nil || res.Fallback == nil {
			t.Fatalf("%s returned nil slice/fallback: %+v", order, res)
		}
		if order != OrderSessionAffinity && order != OrderRuleBased && res.Fallback.Used {
			t.Fatalf("%s unexpectedly used fallback: %+v", order, res.Fallback)
		}
	}

	// IP headers and first message text must never be used as a synthetic session key.
	request := RequestFacts{
		Headers: map[string]string{"X-Forwarded-For": "203.0.113.1", "X-Real-IP": "203.0.113.1"},
		Text:    "first message text",
		Body:    map[string]any{"messages": []any{map[string]any{"role": "user", "content": "hello"}}},
	}
	aff, err := Select(OrderSessionAffinity, candidates, request, options, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if aff.SessionKeyFound {
		t.Fatal("session affinity faked a session key from IP or message text")
	}
	assertFallback(t, aff.Fallback, OrderFailover, "session_key_not_found")
}

func TestExplainNeverMutatesScoresOnlyAndFillsNotes(t *testing.T) {
	candidates := []Candidate{
		{UpstreamID: "a", Position: 0, Weight: 1, Routing: Routing{Pricing: Pricing{Currency: "USD", RequestMicros: 10}}},
		{UpstreamID: "b", Position: 1, Weight: 3, Routing: Routing{Pricing: Pricing{Currency: "EUR", RequestMicros: 1}}},
	}
	options := Options{
		Affinity: &AffinityConfig{Fallback: OrderRoundRobin},
		Rule: &RuleConfig{
			Rules:     []Rule{{Name: "empty", Where: RuleWhere{Regions: []string{"nowhere"}}}},
			Unmatched: "reject", FallbackOrder: OrderRoundRobin,
		},
	}
	for _, order := range explanationOrders {
		plain, err := Select(order, candidates, RequestFacts{}, options, 2, 9)
		if err != nil {
			t.Fatalf("%s: %v", order, err)
		}
		options.Explain = true
		explained, err := Select(order, candidates, RequestFacts{}, options, 2, 9)
		options.Explain = false
		if err != nil {
			t.Fatalf("%s explain: %v", order, err)
		}
		if !reflect.DeepEqual(plain.Candidates, explained.Candidates) ||
			!reflect.DeepEqual(plain.Excluded, explained.Excluded) ||
			!reflect.DeepEqual(plain.Fallback, explained.Fallback) ||
			plain.MatchedRule != explained.MatchedRule {
			t.Fatalf("%s: Explain changed selection result", order)
		}
		if plain.Scores != nil {
			t.Fatalf("%s: Explain=false allocated Scores", order)
		}
		for _, candidate := range explained.Candidates {
			if explained.Scores[candidate.UpstreamID].Note == "" {
				t.Fatalf("%s: empty Note for %s", order, candidate.UpstreamID)
			}
			if order == OrderFailover && explained.Scores[candidate.UpstreamID].Score != nil {
				t.Fatalf("failover must keep Score nil: %+v", explained.Scores[candidate.UpstreamID])
			}
		}
	}
}
