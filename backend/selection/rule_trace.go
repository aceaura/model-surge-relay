package selection

import (
	"fmt"
	"strings"
	"time"
)

// RuleConditionTrace explains one condition's observed value and boolean result.
type RuleConditionTrace struct {
	Source   string `json:"source"`
	Key      string `json:"key"`
	Op       string `json:"op"`
	Expected any    `json:"expected"`
	Actual   any    `json:"actual"`
	Found    bool   `json:"found"`
	Matched  bool   `json:"matched"`
	Reason   string `json:"reason"`
}

// RuleTraceEntry explains why one rule in rule_based matched or did not match.
// Only "matched" and "empty_fallback" can correspond to Result.RuleIndex.
type RuleTraceEntry struct {
	RuleIndex         int                  `json:"rule_index"`
	RuleName          string               `json:"rule_name"`
	Percent           int                  `json:"percent"`
	Reached           bool                 `json:"reached"`
	ConditionsMet     bool                 `json:"conditions_met"`
	PercentPassed     *bool                `json:"percent_passed"`
	PercentBucket     *int                 `json:"percent_bucket"`
	WhereMatchedCount int                  `json:"where_matched_count"`
	Outcome           string               `json:"outcome"`
	Conditions        []RuleConditionTrace `json:"conditions"`
}

// ExplainRuleTrace mirrors selectRuleBased's decision flow read-only. It is only
// invoked on the Explain path so request serving never pays for trace building.
func ExplainRuleTrace(config *RuleConfig, candidates []Candidate, request RequestFacts, offset int64) []RuleTraceEntry {
	normalized := RuleConfig{}
	if config != nil {
		normalized = *config
	}
	normalized = normalized.Normalize()

	loc, err := time.LoadLocation(normalized.Timezone)
	if err != nil || loc == nil {
		loc = time.Local
	}
	now := request.Now
	if now.IsZero() {
		now = time.Now()
	}

	entries := make([]RuleTraceEntry, len(normalized.Rules))
	terminated := false
	directMatched := false
	sawEmpty := false
	emptyIndex := -1

	for i, rule := range normalized.Rules {
		conditions := make([]RuleConditionTrace, 0, len(rule.When))
		conditionsMet := true
		for _, condition := range rule.When {
			trace := explainRuleCondition(condition, request, now, loc)
			conditions = append(conditions, trace)
			if !trace.Matched {
				conditionsMet = false
			}
		}

		whereCount := 0
		for _, candidate := range candidates {
			if ruleWhereMatches(rule.Where, candidate.Routing) {
				whereCount++
			}
		}

		entry := RuleTraceEntry{
			RuleIndex:         i,
			RuleName:          rule.Name,
			Percent:           rule.Percent,
			Reached:           !terminated,
			ConditionsMet:     conditionsMet,
			WhereMatchedCount: whereCount,
			Conditions:        conditions,
		}

		switch {
		case terminated:
			entry.Outcome = "not_reached"
		case !conditionsMet:
			entry.Outcome = "condition_not_met"
		default:
			if rule.Percent > 0 && rule.Percent < 100 {
				bucket := rulePercentBucket(offset, i, rule.Name, request.SessionKey)
				entry.PercentBucket = &bucket
				if bucket >= rule.Percent {
					passed := false
					entry.PercentPassed = &passed
					entry.Outcome = "percent_not_met"
					entries[i] = entry
					continue
				}
			}
			passed := true
			entry.PercentPassed = &passed
			if whereCount > 0 {
				entry.Outcome = "matched"
				directMatched = true
				terminated = true
			} else {
				entry.Outcome = "empty_skipped"
				sawEmpty = true
				emptyIndex = i
				if !normalized.ContinueOnEmpty {
					terminated = true
				}
			}
		}
		entries[i] = entry
	}

	if sawEmpty && !directMatched && emptyIndex >= 0 && emptyIndex < len(entries) {
		entries[emptyIndex].Outcome = "empty_fallback"
	}
	return entries
}

func explainRuleCondition(condition Condition, request RequestFacts, now time.Time, loc *time.Location) RuleConditionTrace {
	op := strings.ToLower(strings.TrimSpace(condition.Op))
	source := strings.ToLower(strings.TrimSpace(condition.Source))

	expected := condition.Value
	if op == "in" {
		expected = ruleExpectedValues(condition)
		if expected == nil {
			expected = []any{}
		}
	}

	matched, err := ruleConditionMatches(condition, request, now, loc)
	actual, found := ruleConditionActual(source, condition.Key, now, loc, request)
	if source == "protocol" {
		expected = normalizeProtocolRuleValue(expected)
		actual = normalizeProtocolRuleValue(actual)
	}

	reason := "comparison_false"
	switch {
	case err != nil:
		reason = "eval_error"
	case op == "exists" && matched:
		reason = "exists_present"
	case !found:
		reason = "value_missing"
	case matched:
		reason = "matched"
	}

	return RuleConditionTrace{
		Source:   condition.Source,
		Key:      condition.Key,
		Op:       condition.Op,
		Expected: expected,
		Actual:   actual,
		Found:    found,
		Matched:  matched && err == nil,
		Reason:   reason,
	}
}

func ruleConditionActual(source, key string, now time.Time, loc *time.Location, request RequestFacts) (any, bool) {
	switch source {
	case "hour", "weekday", "time":
		if now.IsZero() {
			now = time.Now()
		}
		if loc == nil {
			loc = time.Local
		}
		localNow := now.In(loc)
		switch source {
		case "hour":
			return float64(localNow.Hour()), true
		case "weekday":
			return strings.ToLower(localNow.Weekday().String()), true
		default:
			return fmt.Sprintf("%02d:%02d", localNow.Hour(), localNow.Minute()), true
		}
	default:
		actual, found, err := ruleRequestFact(source, key, request)
		if err != nil {
			return nil, false
		}
		return actual, found
	}
}
