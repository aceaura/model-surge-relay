package selection

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"math/big"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	maxRuleCount           = 64
	maxConditionsPerRule   = 32
	maxRuleRegexPatternLen = 512
)

var ruleTimePattern = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

// Normalize returns a copy with safe fail-closed defaults applied. It does not
// modify the rule slice or any nested condition value.
func (config RuleConfig) Normalize() RuleConfig {
	config.Unmatched = strings.ToLower(strings.TrimSpace(config.Unmatched))
	if config.Unmatched == "" {
		config.Unmatched = "reject"
	}
	config.FallbackOrder = strings.TrimSpace(config.FallbackOrder)
	if config.FallbackOrder == "" {
		config.FallbackOrder = OrderFailover
	}
	config.Timezone = strings.TrimSpace(config.Timezone)
	if config.Timezone == "" {
		config.Timezone = "Local"
	}
	return config
}

// Validate rejects malformed or unsafe rules before any request is evaluated.
func (config RuleConfig) Validate() error {
	config = config.Normalize()
	if _, err := time.LoadLocation(config.Timezone); err != nil {
		return fmt.Errorf("invalid rule timezone %q", config.Timezone)
	}
	if len(config.Rules) > maxRuleCount {
		return fmt.Errorf("rule count exceeds %d", maxRuleCount)
	}
	if config.Unmatched != "reject" && config.Unmatched != "all" {
		return fmt.Errorf("rule unmatched %q is not supported", config.Unmatched)
	}
	switch config.FallbackOrder {
	case OrderFailover, OrderRoundRobin, OrderRandom, OrderWeightedRandom,
		OrderWeightedRoundRobin, OrderLeastInflight, OrderAdaptive,
		OrderQuotaAware, OrderCostFirst, OrderSessionAffinity:
		// Ordinary fallback strategies, including affinity, cannot recursively
		// enter rule_based because AffinityConfig rejects that fallback.
	case OrderRuleBased:
		return fmt.Errorf("rule fallback_order cannot be rule_based")
	default:
		return fmt.Errorf("rule fallback_order %q is not supported", config.FallbackOrder)
	}

	names := make(map[string]struct{}, len(config.Rules))
	for _, rule := range config.Rules {
		name := strings.TrimSpace(rule.Name)
		if name == "" {
			return fmt.Errorf("rule name must not be empty")
		}
		if _, exists := names[name]; exists {
			return fmt.Errorf("duplicate rule name %q", name)
		}
		names[name] = struct{}{}
		if rule.Percent < 0 || rule.Percent > 100 {
			return fmt.Errorf("rule %q percent must be between 0 and 100", rule.Name)
		}
		for tagKey := range rule.Where.Tags {
			if strings.TrimSpace(tagKey) == "" {
				return fmt.Errorf("rule tag key must not be empty")
			}
		}
		if len(rule.When) > maxConditionsPerRule {
			return fmt.Errorf("rule %q has more than %d conditions", rule.Name, maxConditionsPerRule)
		}
		for _, condition := range rule.When {
			if err := validateRuleCondition(condition); err != nil {
				return fmt.Errorf("rule %q: %w", rule.Name, err)
			}
		}
	}
	return nil
}

func validateRuleCondition(condition Condition) error {
	source := strings.ToLower(strings.TrimSpace(condition.Source))
	op := strings.ToLower(strings.TrimSpace(condition.Op))

	switch source {
	case "hour":
		switch op {
		case "exists":
			return nil
		case "eq", "neq", "gt", "gte", "lt", "lte":
			return validateHourValue(condition.Value)
		case "in":
			if len(condition.Values) == 0 {
				return fmt.Errorf("in condition values must not be empty")
			}
			for _, value := range condition.Values {
				if err := validateHourValue(value); err != nil {
					return err
				}
			}
			return nil
		default:
			return fmt.Errorf("unsupported condition op %q for source hour", condition.Op)
		}
	case "weekday":
		switch op {
		case "exists":
			return nil
		case "eq", "neq":
			return validateWeekdayValue(condition.Value)
		case "in":
			if len(condition.Values) == 0 {
				return fmt.Errorf("in condition values must not be empty")
			}
			for _, value := range condition.Values {
				if err := validateWeekdayValue(value); err != nil {
					return err
				}
			}
			return nil
		default:
			return fmt.Errorf("unsupported condition op %q for source weekday", condition.Op)
		}
	case "time":
		switch op {
		case "exists":
			return nil
		case "eq", "neq", "gt", "gte", "lt", "lte":
			return validateTimeValue(condition.Value)
		case "in":
			if len(condition.Values) == 0 {
				return fmt.Errorf("in condition values must not be empty")
			}
			for _, value := range condition.Values {
				if err := validateTimeValue(value); err != nil {
					return err
				}
			}
			return nil
		default:
			return fmt.Errorf("unsupported condition op %q for source time", condition.Op)
		}
	case "output_tokens", "message_count":
		switch op {
		case "exists":
			return nil
		case "eq", "neq", "gt", "gte", "lt", "lte":
			return validateNonNegativeIntValue(condition.Value, source)
		case "in":
			if len(condition.Values) == 0 {
				return fmt.Errorf("in condition values must not be empty")
			}
			for _, value := range condition.Values {
				if err := validateNonNegativeIntValue(value, source); err != nil {
					return err
				}
			}
			return nil
		default:
			return fmt.Errorf("unsupported condition op %q for source %s", condition.Op, source)
		}
	}

	switch source {
	case "protocol", "stream", "text":
	case "header":
		if strings.TrimSpace(condition.Key) == "" {
			return fmt.Errorf("header condition key must not be empty")
		}
		if sensitiveRuleHeader(condition.Key) {
			return fmt.Errorf("sensitive header %q cannot be used in rules", condition.Key)
		}
	case "body":
		if strings.TrimSpace(condition.Key) == "" {
			return fmt.Errorf("body condition key must not be empty")
		}
		if err := validateJSONPointer(condition.Key); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported condition source %q", condition.Source)
	}

	switch op {
	case "exists", "eq", "neq", "contains", "prefix", "suffix":
	case "in":
		if len(condition.Values) == 0 {
			return fmt.Errorf("in condition values must not be empty")
		}
	case "gt", "gte", "lt", "lte":
		if !ruleIsJSONNumber(condition.Value) {
			return fmt.Errorf("condition value must be numeric")
		}
	case "regex":
		pattern, ok := condition.Value.(string)
		if !ok {
			return fmt.Errorf("regex condition value must be a string")
		}
		if len(pattern) > maxRuleRegexPatternLen {
			return fmt.Errorf("regex pattern exceeds %d bytes", maxRuleRegexPatternLen)
		}
		if _, err := regexp.Compile(pattern); err != nil {
			return fmt.Errorf("invalid regex: %w", err)
		}
	default:
		return fmt.Errorf("unsupported condition op %q", condition.Op)
	}
	return nil
}

func ruleIsJSONNumber(value any) bool {
	rational, ok, err := ruleNumber(value)
	return err == nil && ok && rational != nil
}

func validateHourValue(value any) error {
	rational, ok, err := ruleNumber(value)
	if err != nil || !ok || rational == nil {
		return fmt.Errorf("condition value must be numeric")
	}
	if rational.Sign() < 0 || rational.Cmp(big.NewRat(23, 1)) > 0 {
		return fmt.Errorf("hour condition value must be between 0 and 23")
	}
	return nil
}

func validateWeekdayValue(value any) error {
	if name, ok := value.(string); ok {
		if validWeekdayName(name) {
			return nil
		}
		return fmt.Errorf("weekday condition value must be a weekday name or an integer 0..6")
	}
	rational, ok, err := ruleNumber(value)
	if err != nil || !ok || rational == nil || !rational.IsInt() ||
		rational.Sign() < 0 || rational.Cmp(big.NewRat(6, 1)) > 0 {
		return fmt.Errorf("weekday condition value must be a weekday name or an integer 0..6")
	}
	return nil
}

func validWeekdayName(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday":
		return true
	default:
		return false
	}
}

func validateTimeValue(value any) error {
	text, ok := value.(string)
	if !ok || !ruleTimePattern.MatchString(text) {
		return fmt.Errorf("time condition value must be HH:MM (00:00-23:59)")
	}
	return nil
}

func validateNonNegativeIntValue(value any, source string) error {
	rational, ok, err := ruleNumber(value)
	if err != nil || !ok || rational == nil || !rational.IsInt() || rational.Sign() < 0 {
		return fmt.Errorf("%s condition value must be a non-negative integer", source)
	}
	return nil
}

func sensitiveRuleHeader(name string) bool {
	normalized := strings.ToLower(strings.TrimSpace(name))
	switch normalized {
	case "authorization", "proxy-authorization", "cookie", "set-cookie",
		"x-api-key", "api-key", "x-auth-token", "x-access-token",
		"x-csrf-token", "x-xsrf-token", "csrf-token", "xsrf-token",
		"x-session-token", "session-token", "access-token", "refresh-token", "x-refresh-token",
		"id-token", "x-api-token", "api-token", "x-token", "auth-token",
		"x-auth", "bearer-token", "x-bearer-token", "x-access-key", "access-key",
		"secret-key", "x-secret-key", "client-secret", "x-client-secret",
		"x-amz-security-token", "x-amz-session-token", "x-goog-api-key",
		"ocp-apim-subscription-key", "private-token", "x-gitlab-token",
		"x-github-token", "x-hub-signature", "x-hub-signature-256":
		return true
	default:
		return false
	}
}

func validateJSONPointer(pointer string) error {
	if pointer == "" {
		return nil
	}
	if !strings.HasPrefix(pointer, "/") {
		return fmt.Errorf("body key %q is not a JSON Pointer", pointer)
	}
	for _, token := range strings.Split(pointer[1:], "/") {
		if _, err := decodeJSONPointerToken(token); err != nil {
			return err
		}
	}
	return nil
}

// mergeFallback combines an outer fallback reason with an inner fallback so
// multi-level fallbacks report the final effective order and a chained reason.
func mergeFallback(baseOrder *string, outerReason string, inner *FallbackInfo) *FallbackInfo {
	effectiveOrder := ""
	if baseOrder != nil {
		effectiveOrder = *baseOrder
	}
	reasonChain := outerReason
	if inner != nil && inner.Used {
		if inner.Reason != nil && *inner.Reason != "" {
			if reasonChain != "" {
				reasonChain = reasonChain + " -> " + *inner.Reason
			} else {
				reasonChain = *inner.Reason
			}
		}
		if inner.Order != nil && *inner.Order != "" {
			effectiveOrder = *inner.Order
		}
	}
	return &FallbackInfo{Used: true, Order: &effectiveOrder, Reason: &reasonChain}
}

func rulePercentBucket(randomSeed int64, ruleIndex int, ruleName, sessionKey string) int {
	hash := fnv.New64a()
	_, _ = hash.Write([]byte(fmt.Sprintf("%d|%d|%s|%s", randomSeed, ruleIndex, ruleName, sessionKey)))
	return int(hash.Sum64() % 100)
}

// selectRuleBased evaluates rules in order and applies inline fallback ordering
// when rules are unmatched or matched rules filter out every candidate.
func selectRuleBased(candidates []Candidate, request RequestFacts, config *RuleConfig, options Options, randomSeed, sequence int64) (Result, error) {
	normalized := RuleConfig{}
	if config != nil {
		normalized = *config
	}
	normalized = normalized.Normalize()
	if err := normalized.Validate(); err != nil {
		return ruleEmptyResult(), err
	}

	loc, err := time.LoadLocation(normalized.Timezone)
	if err != nil || loc == nil {
		loc = time.Local
	}
	now := request.Now
	if now.IsZero() {
		now = time.Now()
	}

	sawEmpty := false
	emptyRule := ""
	emptyIndex := -1

	for i, rule := range normalized.Rules {
		matches := true
		for _, condition := range rule.When {
			conditionMatches, err := ruleConditionMatches(condition, request, now, loc)
			if err != nil {
				return ruleEmptyResult(), fmt.Errorf("evaluate rule %q: %w", rule.Name, err)
			}
			if !conditionMatches {
				matches = false
				break
			}
		}
		if !matches {
			continue
		}
		if rule.Percent > 0 && rule.Percent < 100 {
			if rulePercentBucket(randomSeed, i, rule.Name, request.SessionKey) >= rule.Percent {
				continue
			}
		}

		available := make([]Candidate, 0, len(candidates))
		whereExcluded := make([]Exclusion, 0)
		for _, candidate := range candidates {
			if !ruleWhereMatches(rule.Where, candidate.Routing) {
				whereExcluded = append(whereExcluded, Exclusion{
					UpstreamID: candidate.UpstreamID,
					Reason:     "upstream_metadata_mismatch",
				})
				continue
			}
			available = append(available, candidate)
		}

		if len(available) > 0 {
			index := i
			return Result{
				Candidates:  available,
				Excluded:    whereExcluded,
				MatchedRule: rule.Name,
				RuleIndex:   &index,
				Fallback:    &FallbackInfo{Used: false},
			}, nil
		}

		sawEmpty = true
		emptyRule = rule.Name
		emptyIndex = i
		if !normalized.ContinueOnEmpty {
			break
		}
	}

	if sawEmpty {
		result, err := Select(normalized.FallbackOrder, candidates, request, options, randomSeed, sequence)
		if result.Candidates == nil {
			result.Candidates = make([]Candidate, 0)
		}
		if result.Excluded == nil {
			result.Excluded = make([]Exclusion, 0)
		}
		result.MatchedRule = emptyRule
		index := emptyIndex
		result.RuleIndex = &index
		result.Fallback = mergeFallback(&normalized.FallbackOrder, "rule_empty_candidates", result.Fallback)
		return result, err
	}

	if normalized.Unmatched == "all" {
		result, err := Select(normalized.FallbackOrder, candidates, request, options, randomSeed, sequence)
		if result.Candidates == nil {
			result.Candidates = make([]Candidate, 0)
		}
		if result.Excluded == nil {
			result.Excluded = make([]Exclusion, 0)
		}
		result.MatchedRule = ""
		result.RuleIndex = nil
		result.Fallback = mergeFallback(&normalized.FallbackOrder, "rule_unmatched", result.Fallback)
		return result, err
	}

	excluded := make([]Exclusion, len(candidates))
	for i, candidate := range candidates {
		excluded[i] = Exclusion{UpstreamID: candidate.UpstreamID, Reason: "rule_unmatched"}
	}
	return Result{
		Candidates:  make([]Candidate, 0),
		Excluded:    excluded,
		MatchedRule: "",
		RuleIndex:   nil,
		Fallback:    &FallbackInfo{Used: false},
	}, nil
}

func ruleWhereMatches(where RuleWhere, routing Routing) bool {
	if len(where.Regions) > 0 && !ruleStringIn(routing.Region, where.Regions) {
		return false
	}
	for _, required := range where.Compliance {
		if !ruleStringIn(required, routing.Compliance) {
			return false
		}
	}
	for _, required := range where.Capabilities {
		if !ruleStringIn(required, routing.Capabilities) {
			return false
		}
	}
	for key, expected := range where.Tags {
		actual, ok := routing.Tags[key]
		if !ok || actual != expected {
			return false
		}
	}
	return true
}

func ruleStringIn(value string, values []string) bool {
	for _, candidate := range values {
		if value == candidate {
			return true
		}
	}
	return false
}

func ruleConditionMatches(condition Condition, request RequestFacts, now time.Time, loc *time.Location) (bool, error) {
	op := strings.ToLower(strings.TrimSpace(condition.Op))
	source := strings.ToLower(strings.TrimSpace(condition.Source))

	switch source {
	case "hour", "weekday", "time":
		if op == "exists" {
			return true, nil
		}
		if now.IsZero() {
			now = time.Now()
		}
		if loc == nil {
			loc = time.Local
		}
		localNow := now.In(loc)
		switch source {
		case "hour":
			actual := float64(localNow.Hour())
			switch op {
			case "eq":
				return ruleValuesEqual(actual, condition.Value)
			case "neq":
				equal, err := ruleValuesEqual(actual, condition.Value)
				return !equal, err
			case "in":
				return ruleValueIn(actual, ruleExpectedValues(condition))
			case "gt", "gte", "lt", "lte":
				return ruleNumericComparison(actual, condition.Value, op)
			default:
				return false, fmt.Errorf("unsupported condition op %q for source hour", condition.Op)
			}
		case "weekday":
			weekday := localNow.Weekday()
			switch op {
			case "eq":
				return ruleWeekdayMatches(weekday, condition.Value), nil
			case "neq":
				return !ruleWeekdayMatches(weekday, condition.Value), nil
			case "in":
				for _, expected := range ruleExpectedValues(condition) {
					if ruleWeekdayMatches(weekday, expected) {
						return true, nil
					}
				}
				return false, nil
			default:
				return false, fmt.Errorf("unsupported condition op %q for source weekday", condition.Op)
			}
		case "time":
			actual := fmt.Sprintf("%02d:%02d", localNow.Hour(), localNow.Minute())
			switch op {
			case "eq":
				expected, ok := condition.Value.(string)
				return ok && actual == expected, nil
			case "neq":
				expected, ok := condition.Value.(string)
				return ok && actual != expected, nil
			case "in":
				for _, item := range ruleExpectedValues(condition) {
					if expected, ok := item.(string); ok && actual == expected {
						return true, nil
					}
				}
				return false, nil
			case "gt", "gte", "lt", "lte":
				expected, ok := condition.Value.(string)
				if !ok {
					return false, nil
				}
				comparison := strings.Compare(actual, expected)
				switch op {
				case "gt":
					return comparison > 0, nil
				case "gte":
					return comparison >= 0, nil
				case "lt":
					return comparison < 0, nil
				default:
					return comparison <= 0, nil
				}
			default:
				return false, fmt.Errorf("unsupported condition op %q for source time", condition.Op)
			}
		}
	}

	actual, found, err := ruleRequestFact(condition.Source, condition.Key, request)
	if err != nil {
		return false, err
	}
	if op == "exists" {
		return found, nil
	}
	if !found {
		return false, nil
	}
	if source == "protocol" {
		condition.Value = normalizeProtocolRuleValue(condition.Value)
		if len(condition.Values) > 0 {
			values := make([]any, len(condition.Values))
			for i, item := range condition.Values {
				values[i] = normalizeProtocolRuleValue(item)
			}
			condition.Values = values
		}
	}

	switch op {
	case "eq":
		return ruleValuesEqual(actual, condition.Value)
	case "neq":
		equal, err := ruleValuesEqual(actual, condition.Value)
		return !equal, err
	case "in":
		expected := ruleExpectedValues(condition)
		if actualValues, ok := ruleValueSlice(actual); ok {
			for _, actualValue := range actualValues {
				in, err := ruleValueIn(actualValue, expected)
				if err != nil || in {
					return in, err
				}
			}
			return false, nil
		}
		return ruleValueIn(actual, expected)
	case "contains":
		return ruleContains(actual, condition)
	case "prefix", "suffix":
		actualString, actualOK := actual.(string)
		expectedString, expectedOK := condition.Value.(string)
		if !actualOK || !expectedOK {
			return false, nil
		}
		if op == "prefix" {
			return strings.HasPrefix(actualString, expectedString), nil
		}
		return strings.HasSuffix(actualString, expectedString), nil
	case "regex":
		actualString, actualOK := actual.(string)
		pattern, patternOK := condition.Value.(string)
		if !actualOK || !patternOK {
			return false, nil
		}
		expression, err := regexp.Compile(pattern)
		if err != nil {
			return false, fmt.Errorf("invalid regex: %w", err)
		}
		return expression.MatchString(actualString), nil
	case "gt", "gte", "lt", "lte":
		return ruleNumericComparison(actual, condition.Value, op)
	default:
		return false, fmt.Errorf("unsupported condition op %q", condition.Op)
	}
}

func ruleExpectedValues(condition Condition) []any {
	if len(condition.Values) > 0 {
		return condition.Values
	}
	if values, ok := ruleValueSlice(condition.Value); ok {
		return values
	}
	return nil
}

func ruleWeekdayMatches(actual time.Weekday, expected any) bool {
	if name, ok := expected.(string); ok {
		return strings.ToLower(strings.TrimSpace(name)) == strings.ToLower(actual.String())
	}
	rational, ok, err := ruleNumber(expected)
	if err != nil || !ok || rational == nil {
		return false
	}
	return rational.Cmp(big.NewRat(int64(actual), 1)) == 0
}

func normalizeProtocolRuleValue(value any) any {
	switch v := value.(type) {
	case string:
		switch v {
		case "openai_chat":
			return "chat_completions"
		case "openai_responses":
			return "responses"
		}
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = normalizeProtocolRuleValue(item)
		}
		return out
	}
	return value
}

func ruleRequestFact(source, key string, request RequestFacts) (any, bool, error) {
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "protocol":
		return normalizeProtocolRuleValue(request.Protocol), true, nil
	case "stream":
		return request.Stream, true, nil
	case "text":
		return request.Text, true, nil
	case "header":
		value, ok := ruleHeaderValue(request.Headers, key)
		return value, ok, nil
	case "body":
		value, ok, err := jsonPointerValue(request.Body, key)
		return value, ok, err
	case "output_tokens":
		if request.OutputTokens > 0 {
			return request.OutputTokens, true, nil
		}
		return nil, false, nil
	case "message_count":
		count, ok := ruleMessageCount(request.Body)
		if !ok {
			return nil, false, nil
		}
		return count, true, nil
	default:
		return nil, false, fmt.Errorf("unsupported condition source %q", source)
	}
}

var ruleItemPlaceholderPattern = regexp.MustCompile(`^\[([0-9]+) items?\]$`)

// ruleMessageCount mirrors itemPlaceholder redaction so live bodies and redacted
// replay summaries resolve to the exact same message count.
func ruleMessageCount(body map[string]any) (int, bool) {
	if body == nil {
		return 0, false
	}
	if raw, ok := body["messages"]; ok {
		if count, valid := ruleMessageCountValue(raw); valid {
			return count, true
		}
	}
	if raw, ok := body["input"]; ok {
		if count, valid := ruleMessageCountValue(raw); valid {
			return count, true
		}
	}
	return 0, false
}

func ruleMessageCountValue(value any) (int, bool) {
	if values, ok := ruleValueSlice(value); ok {
		return len(values), true
	}
	text, ok := value.(string)
	if !ok {
		return 0, false
	}
	if match := ruleItemPlaceholderPattern.FindStringSubmatch(text); match != nil {
		count, err := strconv.Atoi(match[1])
		if err != nil {
			return 0, false
		}
		return count, true
	}
	if text == "" {
		return 0, true
	}
	return 1, true
}

func ruleHeaderValue(headers map[string]string, name string) (string, bool) {
	if value, ok := headers[name]; ok {
		return value, true
	}
	matchedKey := ""
	for key := range headers {
		if strings.EqualFold(key, name) && (matchedKey == "" || key < matchedKey) {
			matchedKey = key
		}
	}
	if matchedKey == "" {
		return "", false
	}
	return headers[matchedKey], true
}

// jsonPointerValue implements RFC 6901 lookup without modifying the body.
func jsonPointerValue(document any, pointer string) (any, bool, error) {
	if pointer == "" {
		return document, document != nil, nil
	}
	if !strings.HasPrefix(pointer, "/") {
		return nil, false, fmt.Errorf("body key %q is not a JSON Pointer", pointer)
	}
	current := document
	for _, rawToken := range strings.Split(pointer[1:], "/") {
		token, err := decodeJSONPointerToken(rawToken)
		if err != nil {
			return nil, false, err
		}
		switch value := current.(type) {
		case map[string]any:
			var ok bool
			current, ok = value[token]
			if !ok {
				return nil, false, nil
			}
		case []any:
			if token == "" || (len(token) > 1 && token[0] == '0') {
				return nil, false, nil
			}
			index, err := strconv.ParseUint(token, 10, 63)
			if err != nil || index >= uint64(len(value)) {
				return nil, false, nil
			}
			current = value[index]
		default:
			return nil, false, nil
		}
	}
	return current, true, nil
}

func decodeJSONPointerToken(token string) (string, error) {
	if !strings.Contains(token, "~") {
		return token, nil
	}
	var decoded strings.Builder
	decoded.Grow(len(token))
	for i := 0; i < len(token); i++ {
		if token[i] != '~' {
			decoded.WriteByte(token[i])
			continue
		}
		if i+1 >= len(token) {
			return "", fmt.Errorf("invalid JSON Pointer escape in %q", token)
		}
		i++
		switch token[i] {
		case '0':
			decoded.WriteByte('~')
		case '1':
			decoded.WriteByte('/')
		default:
			return "", fmt.Errorf("invalid JSON Pointer escape in %q", token)
		}
	}
	return decoded.String(), nil
}

func ruleValueIn(actual any, expected []any) (bool, error) {
	for _, expectedValue := range expected {
		equal, err := ruleValuesEqual(actual, expectedValue)
		if err != nil {
			return false, err
		}
		if equal {
			return true, nil
		}
	}
	return false, nil
}

func ruleContains(actual any, condition Condition) (bool, error) {
	expected := condition.Value
	if expected == nil && len(condition.Values) > 0 {
		expected = condition.Values
	}
	if actualString, ok := actual.(string); ok {
		expectedString, ok := expected.(string)
		return ok && strings.Contains(actualString, expectedString), nil
	}
	actualValues, ok := ruleValueSlice(actual)
	if !ok {
		return false, nil
	}
	if expectedValues, ok := ruleValueSlice(expected); ok {
		for _, expectedValue := range expectedValues {
			in, err := ruleValueIn(expectedValue, actualValues)
			if err != nil || !in {
				return false, err
			}
		}
		return true, nil
	}
	return ruleValueIn(expected, actualValues)
}

func ruleValueSlice(value any) ([]any, bool) {
	if values, ok := value.([]any); ok {
		return values, true
	}
	if value == nil {
		return nil, false
	}
	reflected := reflect.ValueOf(value)
	if reflected.Kind() != reflect.Slice && reflected.Kind() != reflect.Array {
		return nil, false
	}
	values := make([]any, reflected.Len())
	for i := range values {
		values[i] = reflected.Index(i).Interface()
	}
	return values, true
}

func ruleValuesEqual(left, right any) (bool, error) {
	leftNumber, leftIsNumber, err := ruleNumber(left)
	if err != nil {
		return false, err
	}
	rightNumber, rightIsNumber, err := ruleNumber(right)
	if err != nil {
		return false, err
	}
	if leftIsNumber || rightIsNumber {
		return leftIsNumber && rightIsNumber && leftNumber.Cmp(rightNumber) == 0, nil
	}
	leftValues, leftIsSlice := ruleValueSlice(left)
	rightValues, rightIsSlice := ruleValueSlice(right)
	if leftIsSlice || rightIsSlice {
		if !leftIsSlice || !rightIsSlice || len(leftValues) != len(rightValues) {
			return false, nil
		}
		for i := range leftValues {
			equal, err := ruleValuesEqual(leftValues[i], rightValues[i])
			if err != nil || !equal {
				return false, err
			}
		}
		return true, nil
	}
	return reflect.DeepEqual(left, right), nil
}

func ruleNumericComparison(left, right any, op string) (bool, error) {
	leftNumber, leftOK, err := ruleNumber(left)
	if err != nil {
		return false, err
	}
	rightNumber, rightOK, err := ruleNumber(right)
	if err != nil {
		return false, err
	}
	if !leftOK || !rightOK {
		return false, nil
	}
	comparison := leftNumber.Cmp(rightNumber)
	switch op {
	case "gt":
		return comparison > 0, nil
	case "gte":
		return comparison >= 0, nil
	case "lt":
		return comparison < 0, nil
	case "lte":
		return comparison <= 0, nil
	default:
		return false, fmt.Errorf("unsupported numeric comparison %q", op)
	}
}

// ruleNumber uses exact rational arithmetic so large JSON integers and
// decimals do not lose precision through a float64 conversion.
func ruleNumber(value any) (*big.Rat, bool, error) {
	var text string
	switch number := value.(type) {
	case json.Number:
		text = number.String()
	case int:
		text = strconv.FormatInt(int64(number), 10)
	case int8:
		text = strconv.FormatInt(int64(number), 10)
	case int16:
		text = strconv.FormatInt(int64(number), 10)
	case int32:
		text = strconv.FormatInt(int64(number), 10)
	case int64:
		text = strconv.FormatInt(number, 10)
	case uint:
		text = strconv.FormatUint(uint64(number), 10)
	case uint8:
		text = strconv.FormatUint(uint64(number), 10)
	case uint16:
		text = strconv.FormatUint(uint64(number), 10)
	case uint32:
		text = strconv.FormatUint(uint64(number), 10)
	case uint64:
		text = strconv.FormatUint(number, 10)
	case float32:
		converted := float64(number)
		if math.IsNaN(converted) || math.IsInf(converted, 0) {
			return nil, true, fmt.Errorf("non-finite number is not supported")
		}
		text = strconv.FormatFloat(converted, 'g', -1, 32)
	case float64:
		if math.IsNaN(number) || math.IsInf(number, 0) {
			return nil, true, fmt.Errorf("non-finite number is not supported")
		}
		text = strconv.FormatFloat(number, 'g', -1, 64)
	default:
		return nil, false, nil
	}
	// Guard against decimal expansion bombs like 1e1000000000 reaching big.Rat.SetString
	// (which materializes 10^exp as an integer of exp digits).
	if len(text) > 128 {
		return nil, true, fmt.Errorf("numeric literal too long for rule comparison")
	}
	if idx := strings.IndexAny(text, "eE"); idx >= 0 {
		exp, err := strconv.ParseInt(text[idx+1:], 10, 32)
		if err != nil || exp > 10000 || exp < -10000 {
			return nil, true, fmt.Errorf("numeric exponent out of supported range")
		}
	}
	rational := new(big.Rat)
	if _, ok := rational.SetString(text); !ok {
		return nil, true, fmt.Errorf("invalid number %q", text)
	}
	if rational.Num().BitLen() > 131072 || rational.Denom().BitLen() > 131072 {
		return nil, true, fmt.Errorf("numeric magnitude out of supported range")
	}
	return rational, true, nil
}

func ruleEmptyResult() Result {
	return Result{
		Candidates: make([]Candidate, 0),
		Excluded:   make([]Exclusion, 0),
		Fallback:   &FallbackInfo{Used: false},
	}
}
