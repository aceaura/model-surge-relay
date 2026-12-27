package domain

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestRetryPolicyValidationAndDefaults(t *testing.T) {
	validBase := func() PolicyInput {
		input := validPolicyInput()
		input.Config = &StrategyConfig{MaxAttempts: 3, RetryOn: DefaultRetryConditions()}
		return input
	}

	for _, tc := range []struct {
		name string
		rp   *RetryPolicyConfig
	}{
		{"nil", nil},
		{"empty defaults", &RetryPolicyConfig{}},
		{"limits zero and max", &RetryPolicyConfig{PerConditionMaxRetries: map[string]int{
			RetryCategoryRateLimit: 0, RetryCategoryAuth: 32, RetryCategoryServerError: 2,
		}}},
		{"full backoff", &RetryPolicyConfig{
			Backoff: &RetryBackoffConfig{InitialMS: 0, MaxMS: 1000, Multiplier: 1.5, JitterRatio: 0.5},
		}},
	} {
		t.Run("valid/"+tc.name, func(t *testing.T) {
			input := validBase()
			input.Config.RetryPolicy = tc.rp
			if err := ValidatePolicyInput(input.Normalized()); err != nil {
				t.Fatalf("expected valid, got %v", err)
			}
		})
	}

	invalid := []struct {
		name  string
		rp    *RetryPolicyConfig
		field string
	}{
		{"negative max wait", &RetryPolicyConfig{MaxWaitMS: -5}, "config.retry_policy.max_wait_ms"},
		{"too large max wait", &RetryPolicyConfig{MaxWaitMS: MaxRetryWaitMS + 1}, "config.retry_policy.max_wait_ms"},
		{"unknown category", &RetryPolicyConfig{PerConditionMaxRetries: map[string]int{"other": 1}}, "config.retry_policy.per_condition_max_retries"},
		{"negative limit", &RetryPolicyConfig{PerConditionMaxRetries: map[string]int{RetryCategoryAuth: -1}}, "config.retry_policy.per_condition_max_retries"},
		{"limit above 32", &RetryPolicyConfig{PerConditionMaxRetries: map[string]int{RetryCategoryAuth: 33}}, "config.retry_policy.per_condition_max_retries"},
		{"initial negative", &RetryPolicyConfig{Backoff: &RetryBackoffConfig{InitialMS: -1}}, "config.retry_policy.backoff.initial_ms"},
		{"initial too high", &RetryPolicyConfig{Backoff: &RetryBackoffConfig{InitialMS: 10001}}, "config.retry_policy.backoff.initial_ms"},
		{"max ms negative", &RetryPolicyConfig{Backoff: &RetryBackoffConfig{MaxMS: -10}}, "config.retry_policy.backoff.max_ms"},
		{"max ms too high", &RetryPolicyConfig{Backoff: &RetryBackoffConfig{MaxMS: MaxRetryBackoffMS + 1}}, "config.retry_policy.backoff.max_ms"},
		{"multiplier below 1", &RetryPolicyConfig{Backoff: &RetryBackoffConfig{Multiplier: 0.5}}, "config.retry_policy.backoff.multiplier"},
		{"multiplier above 10", &RetryPolicyConfig{Backoff: &RetryBackoffConfig{Multiplier: 10.5}}, "config.retry_policy.backoff.multiplier"},
		{"jitter negative", &RetryPolicyConfig{Backoff: &RetryBackoffConfig{JitterRatio: -0.1}}, "config.retry_policy.backoff.jitter_ratio"},
		{"jitter above 1", &RetryPolicyConfig{Backoff: &RetryBackoffConfig{JitterRatio: 1.1}}, "config.retry_policy.backoff.jitter_ratio"},
	}
	for _, tc := range invalid {
		t.Run("invalid/"+tc.name, func(t *testing.T) {
			input := validBase()
			input.Config.RetryPolicy = tc.rp
			requirePolicyField(t, ValidatePolicyInput(input.Normalized()), tc.field)
		})
	}

	norm := (&RetryPolicyConfig{Backoff: &RetryBackoffConfig{InitialMS: 100}}).Normalize()
	if norm.MaxWaitMS != DefaultRetryMaxWaitMS || norm.Backoff.MaxMS != 5000 || norm.Backoff.Multiplier != 2 {
		t.Fatalf("unexpected normalized defaults: %+v", norm)
	}
	if !norm.RespectRetryAfterEnabled() {
		t.Fatal("respect_retry_after must default to true")
	}
	off := false
	if (&RetryPolicyConfig{RespectRetryAfter: &off}).RespectRetryAfterEnabled() {
		t.Fatal("explicit respect_retry_after=false must win")
	}

	legacyJSON, err := json.Marshal(StrategyConfig{MaxAttempts: 2, RetryOn: DefaultRetryConditions()})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(legacyJSON), "retry_policy") {
		t.Fatalf("nil retry_policy must be omitted for byte-compatible JSON: %s", legacyJSON)
	}

	original := &StrategyConfig{RetryPolicy: &RetryPolicyConfig{
		PerConditionMaxRetries: map[string]int{RetryCategoryRateLimit: 2},
		Backoff:                &RetryBackoffConfig{InitialMS: 100},
	}}
	cloned := CloneStrategyConfig(original)
	cloned.RetryPolicy.PerConditionMaxRetries[RetryCategoryRateLimit] = 9
	cloned.RetryPolicy.Backoff.InitialMS = 999
	if cloned.RetryPolicy == original.RetryPolicy || cloned.RetryPolicy.Backoff == original.RetryPolicy.Backoff {
		t.Fatal("CloneStrategyConfig must return detached pointers")
	}
	if original.RetryPolicy.PerConditionMaxRetries[RetryCategoryRateLimit] != 2 ||
		original.RetryPolicy.Backoff.InitialMS != 100 {
		t.Fatal("CloneStrategyConfig must deep-copy retry_policy map and backoff")
	}
}

func TestRetryPolicyConditionAllowedAndCategory(t *testing.T) {
	if got := RetryConditionCategory(true, 0); got != RetryCategoryTransport {
		t.Fatalf("transport category = %q", got)
	}
	cases := map[int]string{
		429: RetryCategoryRateLimit, 401: RetryCategoryAuth, 403: RetryCategoryAuth,
		408: RetryCategoryTimeout, 500: RetryCategoryServerError, 503: RetryCategoryServerError,
		400: "",
	}
	for status, want := range cases {
		if got := RetryConditionCategory(false, status); got != want {
			t.Fatalf("status %d category = %q, want %q", status, got, want)
		}
	}

	var nilRP *RetryPolicyConfig
	if !nilRP.ConditionRetryAllowed(RetryCategoryRateLimit, 100) {
		t.Fatal("nil retry_policy must never restrict retries")
	}
	rp := &RetryPolicyConfig{PerConditionMaxRetries: map[string]int{
		RetryCategoryRateLimit: 1, RetryCategoryAuth: 0,
	}}
	if !rp.ConditionRetryAllowed(RetryCategoryRateLimit, 0) {
		t.Fatal("first rate_limit retry must be allowed at limit 1")
	}
	if rp.ConditionRetryAllowed(RetryCategoryRateLimit, 1) {
		t.Fatal("second rate_limit retry must be blocked at limit 1")
	}
	if rp.ConditionRetryAllowed(RetryCategoryAuth, 0) {
		t.Fatal("limit 0 must block category from the start")
	}
	if !rp.ConditionRetryAllowed(RetryCategoryServerError, 5) {
		t.Fatal("unlisted category must remain unconstrained by condition limits")
	}
}

func TestRetryPolicyNextBackoffMatrix(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	after2s := now.Add(2 * time.Second)
	after8s := now.Add(8 * time.Second)
	off := false

	rp := &RetryPolicyConfig{MaxWaitMS: 5000}
	if got := rp.NextBackoff(300, 1, RetryCategoryAuth, &after2s, now, 0); got != 0 {
		t.Fatalf("auth backoff = %v, want 0 even with Retry-After and legacy backoff", got)
	}
	if got := rp.NextBackoff(0, 1, RetryCategoryRateLimit, &after2s, now, 0); got != 2*time.Second {
		t.Fatalf("respect_retry_after default = %v, want 2s", got)
	}
	if got := rp.NextBackoff(0, 1, RetryCategoryRateLimit, &after8s, now, 0); got != 0 {
		t.Fatalf("Retry-After above max_wait_ms = %v, want 0 immediate switch", got)
	}
	alreadyPast := now.Add(-time.Second)
	if got := rp.NextBackoff(0, 1, RetryCategoryRateLimit, &alreadyPast, now, 0); got != 0 {
		t.Fatalf("past Retry-After = %v, want 0", got)
	}

	backoffBase := &RetryPolicyConfig{
		MaxWaitMS: 5000, RespectRetryAfter: &off,
		Backoff: &RetryBackoffConfig{InitialMS: 100, MaxMS: 500, Multiplier: 2, JitterRatio: 0},
	}
	noRespectValue := backoffBase.Normalize()
	noRespect := &noRespectValue
	wantByAttempt := map[int]time.Duration{1: 100 * time.Millisecond, 2: 200 * time.Millisecond, 3: 400 * time.Millisecond, 4: 500 * time.Millisecond, 10: 500 * time.Millisecond}
	for attempt, want := range wantByAttempt {
		if got := noRespect.NextBackoff(9999, attempt, RetryCategoryServerError, &after2s, now, 0); got != want {
			t.Fatalf("exponential attempt %d = %v, want %v", attempt, got, want)
		}
	}

	jitterRP := &RetryPolicyConfig{MaxWaitMS: 5000, Backoff: &RetryBackoffConfig{InitialMS: 100, MaxMS: 100, Multiplier: 1, JitterRatio: 0.5}}
	if got := jitterRP.NextBackoff(0, 1, RetryCategoryServerError, nil, now, 0); got != 50*time.Millisecond {
		t.Fatalf("jitter sample 0 = %v, want 50ms", got)
	}
	if got := jitterRP.NextBackoff(0, 1, RetryCategoryServerError, nil, now, 0.5); got != 75*time.Millisecond {
		t.Fatalf("jitter sample 0.5 = %v, want 75ms", got)
	}

	linearFallback := &RetryPolicyConfig{MaxWaitMS: 400}
	if got := linearFallback.NextBackoff(600, 2, RetryCategoryTransport, nil, now, 0.5); got != 400*time.Millisecond {
		t.Fatalf("retry_policy without backoff must use legacy linear capped by max_wait_ms: got %v", got)
	}
	if got := linearFallback.NextBackoff(300, 1, RetryCategoryTransport, nil, now, 0.5); got != 300*time.Millisecond {
		t.Fatalf("legacy linear within max_wait_ms = %v, want 300ms", got)
	}
}
