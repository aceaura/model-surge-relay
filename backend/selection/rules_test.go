package selection

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSelectRuleBasedFirstMatchLocksAndFiltersMetadata(t *testing.T) {
	candidates := []Candidate{
		{UpstreamID: "eu", Routing: Routing{Region: "eu", Compliance: []string{"gdpr"}, Capabilities: []string{"tools"}}},
		{UpstreamID: "us", Routing: Routing{Region: "us", Compliance: []string{"soc2", "hipaa"}, Capabilities: []string{"tools", "vision"}, Tags: map[string]string{"tier": "gold"}}},
	}
	config := &RuleConfig{Rules: []Rule{
		{
			Name: "first",
			When: []Condition{{Source: "protocol", Op: "eq", Value: "openai"}},
			Where: RuleWhere{
				Regions:      []string{"us"},
				Compliance:   []string{"soc2", "hipaa"},
				Capabilities: []string{"tools", "vision"},
				Tags:         map[string]string{"tier": "gold"},
			},
		},
		{Name: "second", When: []Condition{{Source: "protocol", Op: "eq", Value: "openai"}}},
	}}
	result, err := selectRuleBased(candidates, RequestFacts{Protocol: "openai"}, config, Options{}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if result.MatchedRule != "first" {
		t.Fatalf("matched rule = %q, want first", result.MatchedRule)
	}
	if got := ruleCandidateIDs(result.Candidates); !reflect.DeepEqual(got, []string{"us"}) {
		t.Fatalf("candidates = %v, want [us]", got)
	}
	if len(result.Excluded) != 1 || result.Excluded[0] != (Exclusion{UpstreamID: "eu", Reason: "upstream_metadata_mismatch"}) {
		t.Fatalf("excluded = %#v", result.Excluded)
	}

	// Without ContinueOnEmpty, an empty matched rule falls back via FallbackOrder
	// on the full candidate set while still reporting MatchedRule and RuleIndex.
	result, err = selectRuleBased(candidates[:1], RequestFacts{Protocol: "openai"}, config, Options{}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if result.MatchedRule != "first" || result.RuleIndex == nil || *result.RuleIndex != 0 {
		t.Fatalf("empty rule metadata = %#v", result)
	}
	if got := ruleCandidateIDs(result.Candidates); !reflect.DeepEqual(got, []string{"eu"}) {
		t.Fatalf("fallback candidates = %v, want [eu]", got)
	}
	if len(result.Excluded) != 0 {
		t.Fatalf("failover fallback exclusions = %#v, want none", result.Excluded)
	}
	if result.Fallback == nil || !result.Fallback.Used ||
		result.Fallback.Reason == nil || *result.Fallback.Reason != "rule_empty_candidates" ||
		result.Fallback.Order == nil || *result.Fallback.Order != OrderFailover {
		t.Fatalf("fallback info = %+v", result.Fallback)
	}

	// ContinueOnEmpty skips the empty rule and lets a later rule match.
	continued, err := selectRuleBased(candidates[:1], RequestFacts{Protocol: "openai"}, &RuleConfig{
		ContinueOnEmpty: true,
		Rules:           config.Rules,
	}, Options{}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if continued.MatchedRule != "second" || continued.Fallback == nil || continued.Fallback.Used ||
		!reflect.DeepEqual(ruleCandidateIDs(continued.Candidates), []string{"eu"}) {
		t.Fatalf("continue_on_empty result = %#v", continued)
	}
}

func TestSelectRuleBasedUnmatchedRejectsFailClosed(t *testing.T) {
	candidates := []Candidate{{UpstreamID: "a"}, {UpstreamID: "b"}}
	config := &RuleConfig{
		Unmatched: "reject",
		Rules: []Rule{{
			Name: "stream-only",
			When: []Condition{{Source: "stream", Op: "eq", Value: true}},
		}},
	}
	result, err := selectRuleBased(candidates, RequestFacts{Stream: false}, config, Options{}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if result.Candidates == nil || len(result.Candidates) != 0 {
		t.Fatalf("candidates = %#v, want non-nil empty", result.Candidates)
	}
	if len(result.Excluded) != len(candidates) {
		t.Fatalf("excluded = %#v", result.Excluded)
	}
	for i, exclusion := range result.Excluded {
		if exclusion.UpstreamID != candidates[i].UpstreamID || exclusion.Reason != "rule_unmatched" {
			t.Fatalf("exclusion %d = %#v", i, exclusion)
		}
	}
}

func TestSelectRuleBasedUnmatchedAllUsesFallback(t *testing.T) {
	candidates := []Candidate{{UpstreamID: "a"}, {UpstreamID: "b"}, {UpstreamID: "c"}}
	config := &RuleConfig{
		Unmatched:     "all",
		FallbackOrder: OrderRoundRobin,
		Rules: []Rule{{
			Name: "never",
			When: []Condition{{Source: "protocol", Op: "eq", Value: "anthropic"}},
		}},
	}
	first, err := selectRuleBased(candidates, RequestFacts{Protocol: "openai"}, config, Options{}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	second, err := selectRuleBased(candidates, RequestFacts{Protocol: "openai"}, config, Options{}, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if first.MatchedRule != "" || second.MatchedRule != "" {
		t.Fatal("fallback must not report a matched rule")
	}
	if first.Candidates[0].UpstreamID == second.Candidates[0].UpstreamID {
		t.Fatalf("fallback order did not advance: %q", first.Candidates[0].UpstreamID)
	}
}

func TestSelectRuleBasedUnmatchedAllUsesSessionAffinityFallback(t *testing.T) {
	candidates := []Candidate{{UpstreamID: "a"}, {UpstreamID: "b"}, {UpstreamID: "c"}}
	rule := &RuleConfig{Unmatched: "all", FallbackOrder: OrderSessionAffinity, Rules: []Rule{{
		Name: "never", When: []Condition{{Source: "protocol", Op: "eq", Value: "anthropic"}},
	}}}
	affinity := &AffinityConfig{Headers: []string{"X-Tenant-ID"}, Fallback: OrderRoundRobin}
	request := RequestFacts{Protocol: "openai", Headers: map[string]string{"x-tenant-id": "tenant-42"}}

	withKey, err := selectRuleBased(candidates, request, rule, Options{Affinity: affinity}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	explicit, err := selectSessionAffinity(candidates, RequestFacts{SessionKey: "tenant-42"}, affinity, Options{}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !withKey.SessionKeyFound || !reflect.DeepEqual(ruleCandidateIDs(withKey.Candidates), ruleCandidateIDs(explicit.Candidates)) {
		t.Fatalf("rule session fallback = %+v, explicit = %+v", withKey, explicit)
	}

	withoutKey, err := selectRuleBased(candidates, RequestFacts{Protocol: "openai"}, rule, Options{Affinity: affinity}, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if withoutKey.SessionKeyFound || withoutKey.Candidates[0].UpstreamID != "b" {
		t.Fatalf("nested round-robin fallback = %+v, want b first", withoutKey)
	}
}

func TestSelectRuleBasedRejectsRecursiveFallback(t *testing.T) {
	config := &RuleConfig{Unmatched: "all", FallbackOrder: OrderRuleBased}
	result, err := selectRuleBased([]Candidate{{UpstreamID: "a"}}, RequestFacts{}, config, Options{}, 0, 0)
	if err == nil {
		t.Fatal("expected rule_based fallback to be rejected")
	}
	if result.Candidates == nil || result.Excluded == nil {
		t.Fatalf("error result contains nil slices: %#v", result)
	}
}

func TestSelectRuleBasedRejectsSensitiveHeaders(t *testing.T) {
	for _, header := range []string{"Authorization", "authorization", "Proxy-Authorization", "Cookie", "X-API-Key"} {
		t.Run(header, func(t *testing.T) {
			config := &RuleConfig{Rules: []Rule{{
				Name: "sensitive",
				When: []Condition{{Source: "header", Key: header, Op: "exists"}},
			}}}
			result, err := selectRuleBased(nil, RequestFacts{}, config, Options{}, 0, 0)
			if err == nil {
				t.Fatalf("sensitive header %q was accepted", header)
			}
			if result.Candidates == nil || result.Excluded == nil {
				t.Fatal("error result contains nil slices")
			}
		})
	}
}

func TestSelectRuleBasedHeaderBodyAndTextConditions(t *testing.T) {
	config := &RuleConfig{Rules: []Rule{{
		Name: "all-request-facts",
		When: []Condition{
			{Source: "protocol", Op: "in", Values: []any{"openai", "anthropic"}},
			{Source: "stream", Op: "eq", Value: true},
			{Source: "header", Key: "X-Environment", Op: "prefix", Value: "prod"},
			{Source: "body", Key: "/input/tokens", Op: "gte", Value: json.Number("9007199254740993")},
			{Source: "body", Key: "/messages/0/content", Op: "contains", Value: "needle"},
			{Source: "body", Key: "/meta/a~1b", Op: "eq", Value: true},
			{Source: "text", Op: "regex", Value: `(?i)urgent`},
		},
	}}}
	request := RequestFacts{
		Protocol: "openai",
		Stream:   true,
		Headers:  map[string]string{"x-environment": "prod-us"},
		Body: map[string]any{
			"input":    map[string]any{"tokens": json.Number("9007199254740994")},
			"messages": []any{map[string]any{"content": "a needle in text"}},
			"meta":     map[string]any{"a/b": true},
		},
		Text: "URGENT request",
	}
	result, err := selectRuleBased([]Candidate{{UpstreamID: "a"}}, request, config, Options{}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if result.MatchedRule != "all-request-facts" || len(result.Candidates) != 1 {
		t.Fatalf("conditions did not match: %#v", result)
	}
}

func TestRuleConditionOperators(t *testing.T) {
	request := RequestFacts{
		Protocol: "openai-responses",
		Stream:   true,
		Headers:  map[string]string{"X-Mode": "production"},
		Body: map[string]any{
			"n":   json.Number("10"),
			"s":   "hello world",
			"arr": []any{json.Number("1"), "two", true},
		},
		Text: "suffix-text",
	}
	tests := []struct {
		name      string
		condition Condition
		want      bool
	}{
		{name: "exists present", condition: Condition{Source: "header", Key: "x-mode", Op: "exists"}, want: true},
		{name: "exists absent", condition: Condition{Source: "header", Key: "missing", Op: "exists"}, want: false},
		{name: "eq", condition: Condition{Source: "stream", Op: "eq", Value: true}, want: true},
		{name: "neq", condition: Condition{Source: "protocol", Op: "neq", Value: "anthropic"}, want: true},
		{name: "in", condition: Condition{Source: "body", Key: "/n", Op: "in", Values: []any{9, json.Number("10")}}, want: true},
		{name: "in value array", condition: Condition{Source: "body", Key: "/n", Op: "in", Value: []any{9, 10}}, want: true},
		{name: "contains string", condition: Condition{Source: "body", Key: "/s", Op: "contains", Value: "world"}, want: true},
		{name: "contains array", condition: Condition{Source: "body", Key: "/arr", Op: "contains", Value: "two"}, want: true},
		{name: "prefix", condition: Condition{Source: "header", Key: "X-Mode", Op: "prefix", Value: "prod"}, want: true},
		{name: "suffix", condition: Condition{Source: "text", Op: "suffix", Value: "text"}, want: true},
		{name: "regex", condition: Condition{Source: "protocol", Op: "regex", Value: `^openai-`}, want: true},
		{name: "gt", condition: Condition{Source: "body", Key: "/n", Op: "gt", Value: 9}, want: true},
		{name: "gte", condition: Condition{Source: "body", Key: "/n", Op: "gte", Value: json.Number("10")}, want: true},
		{name: "lt", condition: Condition{Source: "body", Key: "/n", Op: "lt", Value: 11}, want: true},
		{name: "lte", condition: Condition{Source: "body", Key: "/n", Op: "lte", Value: 10.0}, want: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := ruleConditionMatches(test.condition, request, time.Now(), time.Local)
			if err != nil {
				t.Fatal(err)
			}
			if got != test.want {
				t.Fatalf("match = %v, want %v", got, test.want)
			}
		})
	}
}

func TestRuleNumericComparisonDoesNotLoseJSONPrecision(t *testing.T) {
	request := RequestFacts{Body: map[string]any{"n": json.Number("9007199254740993")}}
	matched, err := ruleConditionMatches(Condition{
		Source: "body", Key: "/n", Op: "gt", Value: json.Number("9007199254740992"),
	}, request, time.Now(), time.Local)
	if err != nil {
		t.Fatal(err)
	}
	if !matched {
		t.Fatal("large json.Number comparison lost precision")
	}
}

func TestSelectRuleBasedValidation(t *testing.T) {
	validCondition := func() Condition { return Condition{Source: "protocol", Op: "eq", Value: "openai"} }
	tooManyConditions := make([]Condition, 33)
	for i := range tooManyConditions {
		tooManyConditions[i] = validCondition()
	}
	tooManyRules := make([]Rule, 65)
	for i := range tooManyRules {
		tooManyRules[i] = Rule{Name: fmt.Sprintf("rule-%d", i), When: []Condition{validCondition()}}
	}
	tests := []struct {
		name   string
		config RuleConfig
	}{
		{name: "empty rule name", config: RuleConfig{Rules: []Rule{{When: []Condition{validCondition()}}}}},
		{name: "duplicate rule name", config: RuleConfig{Rules: []Rule{{Name: "same", When: []Condition{validCondition()}}, {Name: "same", When: []Condition{validCondition()}}}}},
		{name: "unknown source", config: RuleConfig{Rules: []Rule{{Name: "bad", When: []Condition{{Source: "unknown", Op: "exists"}}}}}},
		{name: "unknown op", config: RuleConfig{Rules: []Rule{{Name: "bad", When: []Condition{{Source: "protocol", Op: "unknown"}}}}}},
		{name: "invalid regex", config: RuleConfig{Rules: []Rule{{Name: "bad", When: []Condition{{Source: "text", Op: "regex", Value: "["}}}}}},
		{name: "too many rules", config: RuleConfig{Rules: tooManyRules}},
		{name: "too many conditions", config: RuleConfig{Rules: []Rule{{Name: "bad", When: tooManyConditions}}}},
		{name: "pattern too long", config: RuleConfig{Rules: []Rule{{Name: "bad", When: []Condition{{Source: "text", Op: "regex", Value: strings.Repeat("a", 513)}}}}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result, err := selectRuleBased(nil, RequestFacts{}, &test.config, Options{}, 0, 0)
			if err == nil {
				t.Fatal("expected validation error")
			}
			if result.Candidates == nil || result.Excluded == nil {
				t.Fatal("error result contains nil slices")
			}
		})
	}
}

func TestSelectRuleBasedDoesNotModifyInputs(t *testing.T) {
	candidates, request, config := ruleImmutabilityFixture()
	beforeCandidates, beforeRequest, beforeConfig := ruleImmutabilityFixture()
	result, err := selectRuleBased(candidates, request, &config, Options{}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if result.Candidates == nil || result.Excluded == nil {
		t.Fatalf("result contains nil slices: %#v", result)
	}
	if !reflect.DeepEqual(candidates, beforeCandidates) {
		t.Fatal("candidates were modified")
	}
	if !reflect.DeepEqual(request, beforeRequest) {
		t.Fatal("request was modified")
	}
	if !reflect.DeepEqual(config, beforeConfig) {
		t.Fatalf("config was modified:\n got %#v\nwant %#v", config, beforeConfig)
	}
}

func ruleImmutabilityFixture() ([]Candidate, RequestFacts, RuleConfig) {
	return []Candidate{{
			UpstreamID: "a",
			Routing: Routing{
				Region:       "us",
				Compliance:   []string{"soc2"},
				Capabilities: []string{"tools"},
				Tags:         map[string]string{"tier": "gold"},
			},
		}}, RequestFacts{
			Protocol: "openai",
			Headers:  map[string]string{"X-Environment": "prod"},
			Body:     map[string]any{"nested": map[string]any{"enabled": true}},
			Text:     "request text",
		}, RuleConfig{
			Unmatched:     "reject",
			FallbackOrder: OrderFailover,
			Rules: []Rule{{
				Name: "immutable",
				When: []Condition{
					{Source: "header", Key: "X-Environment", Op: "eq", Value: "prod"},
					{Source: "body", Key: "/nested/enabled", Op: "eq", Value: true},
				},
				Where: RuleWhere{
					Regions:      []string{"us"},
					Compliance:   []string{"soc2"},
					Capabilities: []string{"tools"},
					Tags:         map[string]string{"tier": "gold"},
				},
			}},
		}
}

func ruleCandidateIDs(candidates []Candidate) []string {
	ids := make([]string, len(candidates))
	for i, candidate := range candidates {
		ids[i] = candidate.UpstreamID
	}
	return ids
}
