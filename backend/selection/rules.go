package selection

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"regexp"
	"strconv"
	"strings"
)

const (
	maxRuleCount           = 64
	maxConditionsPerRule   = 32
	maxRuleRegexPatternLen = 512
)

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
	return config
}

// Validate rejects malformed or unsafe rules before any request is evaluated.
func (config RuleConfig) Validate() error {
	config = config.Normalize()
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
		if err := validateJSONPointer(condition.Key); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported condition source %q", condition.Source)
	}

	op := strings.ToLower(strings.TrimSpace(condition.Op))
	switch op {
	case "exists", "eq", "neq", "in", "contains", "prefix", "suffix", "gt", "gte", "lt", "lte":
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

func sensitiveRuleHeader(name string) bool {
	normalized := strings.ToLower(strings.TrimSpace(name))
	switch normalized {
	case "authorization", "proxy-authorization", "cookie", "set-cookie",
		"x-api-key", "api-key", "x-auth-token", "x-access-token":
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

// selectRuleBased applies the first matching rule and never falls through to a
// later rule, including when the selected rule filters out every upstream.
func selectRuleBased(candidates []Candidate, request RequestFacts, config *RuleConfig, options Options, randomSeed, sequence int64) (Result, error) {
	normalized := RuleConfig{}
	if config != nil {
		normalized = *config
	}
	normalized = normalized.Normalize()
	if err := normalized.Validate(); err != nil {
		return ruleEmptyResult(), err
	}
	if normalized.FallbackOrder == OrderRuleBased {
		return ruleEmptyResult(), fmt.Errorf("rule fallback_order cannot be rule_based")
	}

	matched := -1
	for i, rule := range normalized.Rules {
		matches := true
		for _, condition := range rule.When {
			conditionMatches, err := ruleConditionMatches(condition, request)
			if err != nil {
				return ruleEmptyResult(), fmt.Errorf("evaluate rule %q: %w", rule.Name, err)
			}
			if !conditionMatches {
				matches = false
				break
			}
		}
		if matches {
			matched = i
			break
		}
	}

	if matched < 0 {
		if normalized.Unmatched == "all" {
			if normalized.FallbackOrder == OrderRuleBased {
				return ruleEmptyResult(), fmt.Errorf("rule fallback_order cannot be rule_based")
			}
			result, err := Select(normalized.FallbackOrder, candidates, request, options, randomSeed, sequence)
			if result.Candidates == nil {
				result.Candidates = make([]Candidate, 0)
			}
			if result.Excluded == nil {
				result.Excluded = make([]Exclusion, 0)
			}
			return result, err
		}
		excluded := make([]Exclusion, len(candidates))
		for i, candidate := range candidates {
			excluded[i] = Exclusion{UpstreamID: candidate.UpstreamID, Reason: "rule_unmatched"}
		}
		return Result{Candidates: make([]Candidate, 0), Excluded: excluded}, nil
	}

	rule := normalized.Rules[matched]
	available := make([]Candidate, 0, len(candidates))
	excluded := make([]Exclusion, 0)
	for _, candidate := range candidates {
		if !ruleWhereMatches(rule.Where, candidate.Routing) {
			excluded = append(excluded, Exclusion{
				UpstreamID: candidate.UpstreamID,
				Reason:     "upstream_metadata_mismatch",
			})
			continue
		}
		available = append(available, candidate)
	}
	return Result{
		Candidates:  available,
		Excluded:    excluded,
		MatchedRule: rule.Name,
		RuleIndex:   &matched,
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

func ruleConditionMatches(condition Condition, request RequestFacts) (bool, error) {
	actual, found, err := ruleRequestFact(condition.Source, condition.Key, request)
	if err != nil {
		return false, err
	}
	op := strings.ToLower(strings.TrimSpace(condition.Op))
	if op == "exists" {
		return found, nil
	}
	if !found {
		return false, nil
	}

	switch op {
	case "eq":
		return ruleValuesEqual(actual, condition.Value)
	case "neq":
		equal, err := ruleValuesEqual(actual, condition.Value)
		return !equal, err
	case "in":
		expected := condition.Values
		if len(expected) == 0 {
			if values, ok := ruleValueSlice(condition.Value); ok {
				expected = values
			}
		}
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

func ruleRequestFact(source, key string, request RequestFacts) (any, bool, error) {
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "protocol":
		return request.Protocol, true, nil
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
	default:
		return nil, false, fmt.Errorf("unsupported condition source %q", source)
	}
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
	rational := new(big.Rat)
	if _, ok := rational.SetString(text); !ok {
		return nil, true, fmt.Errorf("invalid number %q", text)
	}
	return rational, true, nil
}

func ruleEmptyResult() Result {
	return Result{Candidates: make([]Candidate, 0), Excluded: make([]Exclusion, 0)}
}
