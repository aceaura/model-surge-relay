// Package selection implements deterministic, side-effect-free upstream selection.
package selection

import (
	"fmt"
	"strings"
	"time"
)

// Selection order names accepted by Select.
const (
	OrderFailover           = "failover"
	OrderRoundRobin         = "round_robin"
	OrderRandom             = "random"
	OrderWeightedRandom     = "weighted_random"
	OrderWeightedRoundRobin = "weighted_round_robin"
	OrderLeastInflight      = "least_inflight"
	OrderAdaptive           = "adaptive"
	OrderQuotaAware         = "quota_aware"
	OrderCostFirst          = "cost_first"
	OrderSessionAffinity    = "session_affinity"
	OrderRuleBased          = "rule_based"
	OrderStickyFailover     = "sticky_failover"
)

// Routing contains upstream metadata and gateway-observed quota settings.
type Routing struct {
	Pricing      Pricing           `json:"pricing"`
	Quota        Quota             `json:"quota"`
	Region       string            `json:"region"`
	Compliance   []string          `json:"compliance"`
	Capabilities []string          `json:"capabilities"`
	Tags         map[string]string `json:"tags"`
}

// Pricing uses integer micros in Currency per million tokens, except RequestMicros.
type Pricing struct {
	Currency                  string `json:"currency"`
	InputMicrosPerMillion     uint64 `json:"input_micros_per_million"`
	OutputMicrosPerMillion    uint64 `json:"output_micros_per_million"`
	CacheReadMicrosPerMillion uint64 `json:"cache_read_micros_per_million"`
	RequestMicros             uint64 `json:"request_micros"`
}

// Quota limits are local gateway observations. A zero limit means unlimited.
type Quota struct {
	RequestsPerMinute int64 `json:"requests_per_minute"`
	TokensPerMinute   int64 `json:"tokens_per_minute"`
	RequestsPerDay    int64 `json:"requests_per_day"`
	TokensPerDay      int64 `json:"tokens_per_day"`
}

// AdaptiveConfig controls warm-up, exploration and output estimation.
type AdaptiveConfig struct {
	MinSamples          int64 `json:"min_samples"`
	ExploreEvery        int64 `json:"explore_every"`
	DefaultOutputTokens int64 `json:"default_output_tokens"`
	HalfLifeSeconds     int64 `json:"half_life_seconds"`
	PerformanceMargin   int   `json:"performance_margin,omitempty"`
}

// Normalize returns a copy with zero-valued settings replaced by their defaults.
func (config AdaptiveConfig) Normalize() AdaptiveConfig {
	if config.MinSamples == 0 {
		config.MinSamples = 3
	}
	if config.ExploreEvery == 0 {
		config.ExploreEvery = 16
	}
	if config.DefaultOutputTokens == 0 {
		config.DefaultOutputTokens = 1024
	}
	if config.HalfLifeSeconds == 0 {
		config.HalfLifeSeconds = 300
	}
	return config
}

// Validate rejects values that cannot define a meaningful adaptive strategy.
func (config AdaptiveConfig) Validate() error {
	if config.MinSamples < 1 {
		return fmt.Errorf("adaptive min_samples must be at least 1")
	}
	if config.ExploreEvery < 1 {
		return fmt.Errorf("adaptive explore_every must be at least 1")
	}
	if config.DefaultOutputTokens < 1 {
		return fmt.Errorf("adaptive default_output_tokens must be at least 1")
	}
	if config.HalfLifeSeconds < 1 || config.HalfLifeSeconds > 86400 {
		return fmt.Errorf("adaptive half_life_seconds must be between 1 and 86400")
	}
	if config.PerformanceMargin < 0 || config.PerformanceMargin > 50 {
		return fmt.Errorf("adaptive performance_margin must be between 0 and 50")
	}
	return nil
}

const (
	DefaultAffinityMinPrefixChars = 4000
	DefaultAffinityMaxPrefixChars = 32768
	DefaultAffinityIdleTTLSeconds = 3600

	minAffinityMinPrefixChars = 64
	maxAffinityMinPrefixChars = 262144
	minAffinityMaxPrefixChars = 64
	maxAffinityMaxPrefixChars = 1048576
	minAffinityIdleTTLSeconds = 60
	maxAffinityIdleTTLSeconds = 86400
)

// AffinityConfig optionally derives a key when RequestFacts.SessionKey is empty.
// Zero values preserve the historical pure-rendezvous behavior byte for byte.
type AffinityConfig struct {
	Headers           []string `json:"headers"`
	BodyPaths         []string `json:"body_paths"`
	Fallback          string   `json:"fallback"`
	AutoPrefixHash    bool     `json:"auto_prefix_hash,omitempty"`
	MinPrefixChars    int      `json:"min_prefix_chars,omitempty"`
	MaxPrefixChars    int      `json:"max_prefix_chars,omitempty"`
	ScopeByDownstream *bool    `json:"scope_by_downstream,omitempty"`
	IdleTTLSeconds    int      `json:"idle_ttl_seconds,omitempty"`
	PinEnabled        *bool    `json:"pin_enabled,omitempty"`
}

// Normalize returns a copy with the default fallback applied.
func (config AffinityConfig) Normalize() AffinityConfig {
	config.Fallback = strings.TrimSpace(config.Fallback)
	if config.Fallback == "" {
		config.Fallback = OrderFailover
	}
	return config
}

func (config AffinityConfig) EffectiveMinPrefixChars() int {
	if config.MinPrefixChars <= 0 {
		return DefaultAffinityMinPrefixChars
	}
	return config.MinPrefixChars
}

func (config AffinityConfig) EffectiveMaxPrefixChars() int {
	if config.MaxPrefixChars <= 0 {
		return DefaultAffinityMaxPrefixChars
	}
	return config.MaxPrefixChars
}

func (config AffinityConfig) EffectiveIdleTTLSeconds() int {
	if config.IdleTTLSeconds <= 0 {
		return DefaultAffinityIdleTTLSeconds
	}
	return config.IdleTTLSeconds
}

func (config AffinityConfig) ScopeByDownstreamEnabled() bool {
	return config.ScopeByDownstream == nil || *config.ScopeByDownstream
}

// PinEnabledEffective defaults pin persistence to AutoPrefixHash unless explicitly set.
func (config AffinityConfig) PinEnabledEffective() bool {
	if config.PinEnabled != nil {
		return *config.PinEnabled
	}
	return config.AutoPrefixHash
}

func (config AffinityConfig) Clone() AffinityConfig {
	cloned := config
	if config.Headers != nil {
		cloned.Headers = append([]string{}, config.Headers...)
	}
	if config.BodyPaths != nil {
		cloned.BodyPaths = append([]string{}, config.BodyPaths...)
	}
	if config.ScopeByDownstream != nil {
		value := *config.ScopeByDownstream
		cloned.ScopeByDownstream = &value
	}
	if config.PinEnabled != nil {
		value := *config.PinEnabled
		cloned.PinEnabled = &value
	}
	return cloned
}

// Validate rejects fallbacks that could recurse or are not supported, plus
// sensitive/empty headers and invalid body JSON Pointers.
func (config AffinityConfig) Validate() error {
	switch config.Normalize().Fallback {
	case OrderFailover, OrderRoundRobin, OrderRandom, OrderWeightedRandom,
		OrderWeightedRoundRobin, OrderLeastInflight, OrderAdaptive,
		OrderQuotaAware, OrderCostFirst:
	default:
		return fmt.Errorf("affinity fallback %q is not supported", config.Fallback)
	}
	for _, header := range config.Headers {
		if strings.TrimSpace(header) == "" {
			return fmt.Errorf("affinity header must not be empty")
		}
		if sensitiveRuleHeader(header) {
			return fmt.Errorf("sensitive header %q cannot be used for affinity", header)
		}
	}
	if config.MinPrefixChars < 0 || (config.MinPrefixChars > 0 && (config.MinPrefixChars < minAffinityMinPrefixChars || config.MinPrefixChars > maxAffinityMinPrefixChars)) {
		return fmt.Errorf("affinity min_prefix_chars must be 0 (default %d) or between %d and %d", DefaultAffinityMinPrefixChars, minAffinityMinPrefixChars, maxAffinityMinPrefixChars)
	}
	if config.MaxPrefixChars < 0 || (config.MaxPrefixChars > 0 && (config.MaxPrefixChars < minAffinityMaxPrefixChars || config.MaxPrefixChars > maxAffinityMaxPrefixChars)) {
		return fmt.Errorf("affinity max_prefix_chars must be 0 (default %d) or between %d and %d", DefaultAffinityMaxPrefixChars, minAffinityMaxPrefixChars, maxAffinityMaxPrefixChars)
	}
	if config.EffectiveMinPrefixChars() > config.EffectiveMaxPrefixChars() {
		return fmt.Errorf("affinity min_prefix_chars must not exceed max_prefix_chars")
	}
	if config.IdleTTLSeconds < 0 || (config.IdleTTLSeconds > 0 && (config.IdleTTLSeconds < minAffinityIdleTTLSeconds || config.IdleTTLSeconds > maxAffinityIdleTTLSeconds)) {
		return fmt.Errorf("affinity idle_ttl_seconds must be 0 (default %d) or between %d and %d", DefaultAffinityIdleTTLSeconds, minAffinityIdleTTLSeconds, maxAffinityIdleTTLSeconds)
	}
	for _, pointer := range config.BodyPaths {
		if strings.TrimSpace(pointer) == "" {
			return fmt.Errorf("affinity body path must not be empty")
		}
		if err := validateJSONPointer(pointer); err != nil {
			return err
		}
	}
	return nil
}

// CostConfig controls currency matching and default token estimation. Cached
// input is billed at CacheReadMicrosPerMillion instead of the ordinary input
// price; when CacheReadMicrosPerMillion is zero (unconfigured), cache read tokens
// fall back to InputMicrosPerMillion.
type CostConfig struct {
	Currency               string `json:"currency"`
	DefaultOutputTokens    int64  `json:"default_output_tokens"`
	DefaultCacheReadTokens int64  `json:"default_cache_read_tokens"`
}

// Normalize returns a copy with defaults and canonical whitespace applied.
func (config CostConfig) Normalize() CostConfig {
	config.Currency = strings.TrimSpace(config.Currency)
	if config.DefaultOutputTokens == 0 {
		config.DefaultOutputTokens = 1024
	}
	return config
}

// Validate rejects invalid default token estimates.
func (config CostConfig) Validate() error {
	if config.DefaultOutputTokens < 1 {
		return fmt.Errorf("cost default_output_tokens must be at least 1")
	}
	if config.DefaultCacheReadTokens < 0 {
		return fmt.Errorf("cost default_cache_read_tokens must not be negative")
	}
	return nil
}

// RuleConfig controls first-match rules and unmatched behavior.
type RuleConfig struct {
	Rules           []Rule `json:"rules"`
	Unmatched       string `json:"unmatched"`
	FallbackOrder   string `json:"fallback_order"`
	Timezone        string `json:"timezone,omitempty"`
	ContinueOnEmpty bool   `json:"continue_on_empty"`
}

// Rule matches all When conditions, then constrains candidates with Where.
// Percent 0 means full traffic (100%); 1..100 selects a deterministic bucket share.
type Rule struct {
	Name    string      `json:"name"`
	When    []Condition `json:"when"`
	Where   RuleWhere   `json:"where"`
	Percent int         `json:"percent"`
}

// Condition evaluates a fact extracted from the request.
type Condition struct {
	Source string `json:"source"`
	Key    string `json:"key"`
	Op     string `json:"op"`
	Value  any    `json:"value"`
	Values []any  `json:"values"`
}

// RuleWhere requires every specified metadata constraint to match.
type RuleWhere struct {
	Regions      []string          `json:"regions"`
	Compliance   []string          `json:"compliance"`
	Capabilities []string          `json:"capabilities"`
	Tags         map[string]string `json:"tags"`
}

// Candidate is a detached value used by the selector. Weight <= 0 defaults to 1.
type Candidate struct {
	UpstreamID string `json:"upstream_id"`
	Name       string `json:"name"`
	Position   int    `json:"position"`
	Active     bool   `json:"active"`
	// ActivePosition is retained even after the active candidate was tried or filtered.
	// A negative value means no active position exists.
	ActivePosition int          `json:"-"`
	Weight         int          `json:"weight"`
	Inflight       int64        `json:"inflight"`
	Routing        Routing      `json:"routing"`
	Performance    Performance  `json:"performance"`
	Usage          UsageWindows `json:"usage"`
}

// Performance contains gateway-observed latency and throughput EWMA values.
type Performance struct {
	TTFTEWMA          float64   `json:"ttft_ewma"`
	ThroughputEWMA    float64   `json:"throughput_ewma"`
	LatencySamples    int64     `json:"latency_samples"`
	ThroughputSamples int64     `json:"throughput_samples"`
	SuccessEWMA       float64   `json:"success_ewma"`
	UpdatedAt         time.Time `json:"-"`
}

// UsageWindows contains the current local minute and day counters.
type UsageWindows struct {
	MinuteRequests int64 `json:"minute_requests"`
	MinuteTokens   int64 `json:"minute_tokens"`
	DayRequests    int64 `json:"day_requests"`
	DayTokens      int64 `json:"day_tokens"`
}

// RequestFacts is the complete, already-decoded input needed by every strategy.
type RequestFacts struct {
	Protocol         string              `json:"protocol"`
	Stream           bool                `json:"stream"`
	Headers          map[string]string   `json:"headers"`
	Body             map[string]any      `json:"body"`
	Text             string              `json:"text"`
	RawBytes         int64               `json:"raw_bytes"`
	OutputTokens     int64               `json:"output_tokens"`
	SessionKey       string              `json:"session_key"`
	SessionKeySource string              `json:"session_key_source,omitempty"`
	Requirements     RequestRequirements `json:"requirements"`
	Now              time.Time           `json:"-"`
}

// Options contains independent strategy configuration. Nil pointers use defaults.
type Options struct {
	Adaptive *AdaptiveConfig `json:"adaptive,omitempty"`
	Affinity *AffinityConfig `json:"affinity,omitempty"`
	Cost     *CostConfig     `json:"cost,omitempty"`
	Rule     *RuleConfig     `json:"rule,omitempty"`

	// PinnedUpstreamID is a read-only pin lookup result supplied by the caller;
	// when present among the candidates it is placed first without disabling
	// normal failover. It never bypasses health/cooldown/tried filtering.
	PinnedUpstreamID string `json:"-"`

	// Explain enables observation-only scoring metadata. It never participates
	// in candidate ordering and false does not allocate a Scores map.
	Explain bool `json:"-"`
}

// Explanation describes the inputs and ordering key for one candidate. Numeric
// pointers preserve meaningful zero values while omitting inapplicable fields.
type Explanation struct {
	Score               *float64 `json:"score,omitempty"`
	EstimatedCost       *float64 `json:"estimated_cost,omitempty"`
	QuotaUtilization    *float64 `json:"quota_utilization,omitempty"`
	EstimatedTTFT       *float64 `json:"estimated_ttft,omitempty"`
	EstimatedThroughput *float64 `json:"estimated_throughput,omitempty"`
	ColdStart           *bool    `json:"cold_start,omitempty"`
	Explore             *bool    `json:"explore,omitempty"`
	AffinityHit         *bool    `json:"affinity_hit,omitempty"`
	WeightShare         *float64 `json:"weight_share,omitempty"`
	SuccessRate         *float64 `json:"success_rate,omitempty"`
	Bucket              *int     `json:"bucket,omitempty"`
	NearOptimal         *bool    `json:"near_optimal,omitempty"`
	Note                string   `json:"note,omitempty"`
}

// FallbackInfo identifies a fallback strategy and why it was entered. Order
// and Reason deliberately serialize as null when no fallback was used.
type FallbackInfo struct {
	Used   bool    `json:"used"`
	Order  *string `json:"order"`
	Reason *string `json:"reason"`
}

// Exclusion records why an upstream is absent from Candidates.
type Exclusion struct {
	UpstreamID string `json:"upstream_id"`
	Reason     string `json:"reason"`
}

// Result always contains non-nil Candidates and Excluded slices.
type Result struct {
	Candidates      []Candidate            `json:"candidates"`
	Excluded        []Exclusion            `json:"excluded"`
	MatchedRule     string                 `json:"matched_rule,omitempty"`
	RuleIndex       *int                   `json:"rule_index,omitempty"`
	SessionKeyFound bool                   `json:"session_key_found"`
	Scores          map[string]Explanation `json:"scores,omitempty"`
	Fallback        *FallbackInfo          `json:"fallback,omitempty"`
	RuleTrace       []RuleTraceEntry       `json:"-"`
}
