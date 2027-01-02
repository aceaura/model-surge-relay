package selection

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestRuleNumberRejectsExtremeExponentAndLength(t *testing.T) {
	// 1e6 exponent is ~415KB bigint (fast and safe to compute) yet must be rejected by
	// the guard so billion-exponent payloads cannot reach big.Rat.SetString.
	for _, raw := range []string{"1e1000000", "-3e-1000000", "9e-1000000"} {
		matched, err := ruleConditionMatches(Condition{
			Source: "body", Key: "/n", Op: "gt", Value: json.Number("10"),
		}, RequestFacts{Body: map[string]any{"n": json.Number(raw)}}, time.Now(), time.Local)
		if err == nil || matched {
			t.Fatalf("extreme exponent %s must fail closed with error, got matched=%v err=%v", raw, matched, err)
		}
	}
	if _, ok, err := ruleNumber(json.Number(strings.Repeat("9", 300))); err == nil || !ok {
		t.Fatalf("overlong numeric literal must fail closed, ok=%v err=%v", ok, err)
	}
	for _, okNum := range []string{"1e6", "1e10000", "9007199254740993", "-0.125"} {
		if _, ok, err := ruleNumber(json.Number(okNum)); err != nil || !ok {
			t.Fatalf("normal number %s should parse, ok=%v err=%v", okNum, ok, err)
		}
	}
}
