package domain

import (
	"testing"
	"time"
)

func TestStatusCodeRangesParsingAndMatching(t *testing.T) {
	got, err := NormalizeStatusCodeRanges(" 500-503, 402, 409 , 503-510,402 ")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "402,409,500-510" {
		t.Fatalf("normalized = %q, want 402,409,500-510", got)
	}
	ranges, err := ParseStatusCodeRanges(got)
	if err != nil {
		t.Fatal(err)
	}
	if !StatusCodeInRanges(ranges, 402) || !StatusCodeInRanges(ranges, 509) || StatusCodeInRanges(ranges, 404) || StatusCodeInRanges(ranges, 511) {
		t.Fatalf("range membership mismatch: %+v", ranges)
	}
	for _, bad := range []string{"99", "600", "500-400", "abc", "1-2-3", "0"} {
		if _, err := NormalizeStatusCodeRanges(bad); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
	if normalized, err := NormalizeStatusCodeRanges("   "); err != nil || normalized != "" {
		t.Fatalf("empty input must normalize to empty: %q %v", normalized, err)
	}
}

func TestExtendedRetryConditionsAndStatusRangeValidation(t *testing.T) {
	for _, cond := range []RetryCondition{RetryStatus402, RetryStatus409, RetryStatus404} {
		if !cond.Valid() {
			t.Fatalf("%s must be valid", cond)
		}
	}
	cfg := &StrategyConfig{MaxAttempts: 3, RetryOn: []RetryCondition{}, RetryStatusRanges: "402,409"}
	if err := validateStrategyConfig(OrderFailover, cfg); err != nil {
		t.Fatalf("ranges-only retry should pass validation: %v", err)
	}
	cfgBad := &StrategyConfig{MaxAttempts: 3, RetryOn: []RetryCondition{}, RetryStatusRanges: "999"}
	if err := validateStrategyConfig(OrderFailover, cfgBad); err == nil {
		t.Fatal("out-of-range retry_status_ranges must fail validation")
	}
}

func TestRetryPolicyNewKnobDefaultsAndValidation(t *testing.T) {
	var nilRP *RetryPolicyConfig
	if nilRP.BillingCooldownDuration() != 30*time.Minute {
		t.Fatalf("default billing cooldown = %v, want 30m", nilRP.BillingCooldownDuration())
	}
	if !nilRP.AllowSecondPassEnabled() {
		t.Fatal("second pass must default to enabled")
	}
	off := 0
	rp := &RetryPolicyConfig{BillingCooldownSeconds: &off, MaxWaitMS: 5000}
	if rp.BillingCooldownDuration() != 0 {
		t.Fatal("billing cooldown 0 must disable floor")
	}
	if _, err := rp.Normalize().Validate(); err != nil {
		t.Fatalf("0 billing cooldown is valid (off): %v", err)
	}
	bad := 10
	rpBad := &RetryPolicyConfig{BillingCooldownSeconds: &bad, MaxWaitMS: 5000}
	if _, err := rpBad.Validate(); err == nil {
		t.Fatal("billing cooldown below minimum must fail validation")
	}
	if RetryConditionCategory(false, 402) != RetryCategoryRateLimit {
		t.Fatal("402 must map to rate_limit retry budget category")
	}
}
