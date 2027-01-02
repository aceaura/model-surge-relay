package domain

import (
	"fmt"
	"math"
	"time"
)

// Retry condition categories for RetryPolicyConfig.PerConditionMaxRetries.
// Values only tighten the global max_attempts/retry_on budget; they never
// allow more attempts than retry_on and max_attempts already permit.
const (
	RetryCategoryRateLimit   = "rate_limit"
	RetryCategoryAuth        = "auth"
	RetryCategoryServerError = "server_error"
	RetryCategoryTransport   = "transport"
	RetryCategoryTimeout     = "timeout"

	DefaultRetryMaxWaitMS = 5000
	MaxRetryWaitMS        = 60000
	MaxRetryBackoffMS     = 60000
	MaxConditionRetries   = 32
)

// RetryBackoffConfig configures bounded exponential backoff between switches.
type RetryBackoffConfig struct {
	InitialMS   int     `json:"initial_ms"`
	MaxMS       int     `json:"max_ms,omitempty"`
	Multiplier  float64 `json:"multiplier,omitempty"`
	JitterRatio float64 `json:"jitter_ratio,omitempty"`
}

// RetryPolicyConfig optionally refines retry_on/max_attempts/retry_backoff_ms.
// When nil on StrategyConfig, the gateway keeps byte-identical legacy behavior.
type RetryPolicyConfig struct {
	PerConditionMaxRetries map[string]int      `json:"per_condition_max_retries,omitempty"`
	Backoff                *RetryBackoffConfig `json:"backoff,omitempty"`
	RespectRetryAfter      *bool               `json:"respect_retry_after,omitempty"`
	MaxWaitMS              int                 `json:"max_wait_ms,omitempty"`
	BillingCooldownSeconds *int                `json:"billing_cooldown_seconds,omitempty"`
	RateLimitCooldownSecs  *int                `json:"rate_limit_cooldown_seconds,omitempty"`
	AllowSecondPass        *bool               `json:"allow_second_pass,omitempty"`
}

const (
	// DefaultBillingCooldownSeconds is the long cooldown applied to HTTP 402 or
	// billing/quota keyword failures (30 minutes, auto-recovering).
	DefaultBillingCooldownSeconds = 1800
	MinBillingCooldownSeconds     = 60
	MaxBillingCooldownSeconds     = 86400
)

func validRetryCategory(key string) bool {
	switch key {
	case RetryCategoryRateLimit, RetryCategoryAuth, RetryCategoryServerError,
		RetryCategoryTransport, RetryCategoryTimeout:
		return true
	default:
		return false
	}
}

func (rp *RetryPolicyConfig) Normalize() RetryPolicyConfig {
	out := *rp
	if out.MaxWaitMS == 0 {
		out.MaxWaitMS = DefaultRetryMaxWaitMS
	}
	if rp.PerConditionMaxRetries != nil {
		out.PerConditionMaxRetries = make(map[string]int, len(rp.PerConditionMaxRetries))
		for key, value := range rp.PerConditionMaxRetries {
			out.PerConditionMaxRetries[key] = value
		}
	}
	if rp.Backoff != nil {
		backoff := *rp.Backoff
		if backoff.MaxMS == 0 {
			backoff.MaxMS = 5000
		}
		if backoff.Multiplier == 0 {
			backoff.Multiplier = 2
		}
		out.Backoff = &backoff
	}
	if rp.BillingCooldownSeconds != nil {
		v := *rp.BillingCooldownSeconds
		out.BillingCooldownSeconds = &v
	}
	if rp.RateLimitCooldownSecs != nil {
		v := *rp.RateLimitCooldownSecs
		out.RateLimitCooldownSecs = &v
	}
	if rp.AllowSecondPass != nil {
		v := *rp.AllowSecondPass
		out.AllowSecondPass = &v
	}
	return out
}

// Validate returns a StrategyConfig-relative field suffix (e.g. ".max_wait_ms")
// and error so callers can report precise apperr field paths.
func (rp RetryPolicyConfig) Validate() (string, error) {
	if rp.MaxWaitMS < 1 || rp.MaxWaitMS > MaxRetryWaitMS {
		return ".max_wait_ms", fmt.Errorf("max_wait_ms must be between 1 and %d", MaxRetryWaitMS)
	}
	for key, value := range rp.PerConditionMaxRetries {
		if !validRetryCategory(key) {
			return ".per_condition_max_retries", fmt.Errorf("unknown retry condition category %q (allowed: rate_limit, auth, server_error, transport, timeout)", key)
		}
		if value < 0 || value > MaxConditionRetries {
			return ".per_condition_max_retries", fmt.Errorf("per-condition retry limit for %s must be between 0 and %d", key, MaxConditionRetries)
		}
	}
	if rp.Backoff != nil {
		b := rp.Backoff
		if b.InitialMS < 0 || b.InitialMS > 10000 {
			return ".backoff.initial_ms", fmt.Errorf("initial_ms must be between 0 and 10000")
		}
		if b.MaxMS < 1 || b.MaxMS > MaxRetryBackoffMS {
			return ".backoff.max_ms", fmt.Errorf("max_ms must be between 1 and %d", MaxRetryBackoffMS)
		}
		if b.Multiplier < 1 || b.Multiplier > 10 || math.IsNaN(b.Multiplier) || math.IsInf(b.Multiplier, 0) {
			return ".backoff.multiplier", fmt.Errorf("multiplier must be between 1 and 10")
		}
		if b.JitterRatio < 0 || b.JitterRatio > 1 || math.IsNaN(b.JitterRatio) {
			return ".backoff.jitter_ratio", fmt.Errorf("jitter_ratio must be between 0 and 1")
		}
	}
	if rp.BillingCooldownSeconds != nil {
		v := *rp.BillingCooldownSeconds
		if v != 0 && (v < MinBillingCooldownSeconds || v > MaxBillingCooldownSeconds) {
			return ".billing_cooldown_seconds", fmt.Errorf("billing_cooldown_seconds must be 0 (off) or between %d and %d", MinBillingCooldownSeconds, MaxBillingCooldownSeconds)
		}
	}
	if rp.RateLimitCooldownSecs != nil {
		v := *rp.RateLimitCooldownSecs
		if v < 0 || v > MaxBillingCooldownSeconds {
			return ".rate_limit_cooldown_seconds", fmt.Errorf("rate_limit_cooldown_seconds must be between 0 and %d", MaxBillingCooldownSeconds)
		}
	}
	return "", nil
}

func (rp *RetryPolicyConfig) RespectRetryAfterEnabled() bool {
	return rp == nil || rp.RespectRetryAfter == nil || *rp.RespectRetryAfter
}

// BillingCooldownDuration returns the auto-recovering long cooldown for HTTP 402
// or billing-keyword failures. Zero disables the special long cooldown.
func (rp *RetryPolicyConfig) BillingCooldownDuration() time.Duration {
	if rp == nil || rp.BillingCooldownSeconds == nil {
		return time.Duration(DefaultBillingCooldownSeconds) * time.Second
	}
	return time.Duration(*rp.BillingCooldownSeconds) * time.Second
}

// RateLimitMinCooldown returns an optional minimum cooldown override for HTTP 429
// (0 means keep the normal cooldown ladder / Retry-After behavior).
func (rp *RetryPolicyConfig) RateLimitMinCooldown() time.Duration {
	if rp == nil || rp.RateLimitCooldownSecs == nil {
		return 0
	}
	return time.Duration(*rp.RateLimitCooldownSecs) * time.Second
}

// AllowSecondPassEnabled allows 429/408/5xx/transport errors to revisit already
// tried candidates once all candidates were tried, bounded by max_attempts.
func (rp *RetryPolicyConfig) AllowSecondPassEnabled() bool {
	return rp == nil || rp.AllowSecondPass == nil || *rp.AllowSecondPass
}

func cloneRetryPolicyConfig(rp *RetryPolicyConfig) *RetryPolicyConfig {
	if rp == nil {
		return nil
	}
	cloned := *rp
	if rp.PerConditionMaxRetries != nil {
		cloned.PerConditionMaxRetries = make(map[string]int, len(rp.PerConditionMaxRetries))
		for key, value := range rp.PerConditionMaxRetries {
			cloned.PerConditionMaxRetries[key] = value
		}
	}
	if rp.Backoff != nil {
		backoff := *rp.Backoff
		cloned.Backoff = &backoff
	}
	if rp.RespectRetryAfter != nil {
		value := *rp.RespectRetryAfter
		cloned.RespectRetryAfter = &value
	}
	if rp.BillingCooldownSeconds != nil {
		v := *rp.BillingCooldownSeconds
		cloned.BillingCooldownSeconds = &v
	}
	if rp.RateLimitCooldownSecs != nil {
		v := *rp.RateLimitCooldownSecs
		cloned.RateLimitCooldownSecs = &v
	}
	if rp.AllowSecondPass != nil {
		v := *rp.AllowSecondPass
		cloned.AllowSecondPass = &v
	}
	return &cloned
}

// RetryConditionCategory maps an uncommitted attempt failure to one of the five
// controlled categories. Returns "" when the failure is not retryable.
func RetryConditionCategory(transport bool, status int) string {
	if transport || status == 0 {
		return RetryCategoryTransport
	}
	switch {
	case status == 429 || status == 402:
		return RetryCategoryRateLimit
	case status == 401 || status == 403:
		return RetryCategoryAuth
	case status == 408:
		return RetryCategoryTimeout
	case status >= 500 && status <= 599:
		return RetryCategoryServerError
	default:
		return ""
	}
}

// ConditionRetryAllowed reports whether another retry caused by category may be
// taken, given how many condition-triggered retries were already taken. A limit
// of 0 forbids that category entirely; an omitted category is unconstrained.
func (rp *RetryPolicyConfig) ConditionRetryAllowed(category string, usedRetries int) bool {
	if rp == nil || category == "" || rp.PerConditionMaxRetries == nil {
		return true
	}
	limit, configured := rp.PerConditionMaxRetries[category]
	if !configured {
		return true
	}
	return usedRetries < limit
}

// NextBackoff computes the wait before switching to a different upstream.
// attempts is the number of attempts completed so far (>=1 after a failure).
// legacyBackoffMS is the precomputed linear backoff (used when Backoff==nil).
// jitterSample in [0,1) is injected by the caller so tests stay deterministic.
// Hard invariants: auth (401/403) never waits; no wait exceeds MaxWaitMS.
func (rp *RetryPolicyConfig) NextBackoff(legacyBackoffMS, attempts int, category string, retryAfter *time.Time, now time.Time, jitterSample float64) time.Duration {
	if category == RetryCategoryAuth {
		return 0
	}
	maxWait := time.Duration(rp.MaxWaitMS) * time.Millisecond
	if maxWait <= 0 {
		maxWait = DefaultRetryMaxWaitMS * time.Millisecond
	}
	if rp.RespectRetryAfterEnabled() && retryAfter != nil {
		wait := retryAfter.Sub(now)
		if wait <= 0 || wait > maxWait {
			return 0
		}
		return wait
	}

	var delay time.Duration
	if rp.Backoff != nil {
		b := rp.Backoff
		shift := attempts - 1
		if shift < 0 {
			shift = 0
		}
		if shift > 20 {
			shift = 20
		}
		baseMS := float64(b.InitialMS) * math.Pow(b.Multiplier, float64(shift))
		if math.IsNaN(baseMS) || math.IsInf(baseMS, 0) || baseMS > float64(b.MaxMS) {
			baseMS = float64(b.MaxMS)
		}
		if jitterSample < 0 {
			jitterSample = 0
		} else if jitterSample >= 1 {
			jitterSample = 0.999999
		}
		if b.JitterRatio > 0 {
			low := baseMS * (1 - b.JitterRatio)
			baseMS = low + (baseMS-low)*jitterSample
		}
		delay = time.Duration(baseMS * float64(time.Millisecond))
	} else {
		ms := legacyBackoffMS
		if ms < 0 {
			ms = 0
		}
		delay = time.Duration(ms) * time.Millisecond
	}
	if delay < 0 {
		delay = 0
	}
	if delay > maxWait {
		delay = maxWait
	}
	return delay
}
