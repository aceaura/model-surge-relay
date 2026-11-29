// Package domain defines the standalone gateway's persistent and public models.
package domain

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

// Protocol identifies a native client/upstream wire protocol.
type Protocol string

const (
	OpenAIChat      Protocol = "openai_chat"
	OpenAIResponses Protocol = "openai_responses"
	Anthropic       Protocol = "anthropic"
)

func (p Protocol) Valid() bool {
	switch p {
	case OpenAIChat, OpenAIResponses, Anthropic:
		return true
	default:
		return false
	}
}

func (p Protocol) Path() string {
	switch p {
	case OpenAIChat:
		return "/v1/chat/completions"
	case OpenAIResponses:
		return "/v1/responses"
	case Anthropic:
		return "/v1/messages"
	default:
		return ""
	}
}

// Protocols is the canonical protocol order used by model discovery.
func Protocols() []Protocol {
	return []Protocol{OpenAIChat, OpenAIResponses, Anthropic}
}

// StrategyMode selects either a fixed relay strategy or a structured custom one.
type StrategyMode string

const (
	StrategyFailover   StrategyMode = "failover"
	StrategyRoundRobin StrategyMode = "round_robin"
	StrategyCustom     StrategyMode = "custom"
)

// SelectionOrder controls the order in which effective candidates are attempted.
type SelectionOrder string

const (
	OrderFailover           SelectionOrder = "failover"
	OrderRoundRobin         SelectionOrder = "round_robin"
	OrderRandom             SelectionOrder = "random"
	OrderWeightedRandom     SelectionOrder = "weighted_random"
	OrderWeightedRoundRobin SelectionOrder = "weighted_round_robin"
	OrderLeastInflight      SelectionOrder = "least_inflight"
	OrderAdaptive           SelectionOrder = "adaptive"
	OrderQuotaAware         SelectionOrder = "quota_aware"
	OrderCostFirst          SelectionOrder = "cost_first"
	OrderSessionAffinity    SelectionOrder = "session_affinity"
	OrderRuleBased          SelectionOrder = "rule_based"
)

// RetryCondition identifies a failure category that permits another attempt.
type RetryCondition string

const (
	RetryTransport RetryCondition = "transport"
	RetryStatus401 RetryCondition = "status_401"
	RetryStatus403 RetryCondition = "status_403"
	RetryStatus408 RetryCondition = "status_408"
	RetryStatus429 RetryCondition = "status_429"
	RetryStatus5xx RetryCondition = "status_5xx"
)

// CustomStrategy is the complete, non-scripted custom policy configuration.
type CustomStrategy struct {
	Order       SelectionOrder            `json:"order"`
	MaxAttempts int                       `json:"max_attempts"`
	RetryOn     []RetryCondition          `json:"retry_on"`
	Adaptive    *selection.AdaptiveConfig `json:"adaptive,omitempty"`
	Affinity    *selection.AffinityConfig `json:"affinity,omitempty"`
	Cost        *selection.CostConfig     `json:"cost,omitempty"`
	Rule        *selection.RuleConfig     `json:"rule,omitempty"`
}

// Policy is both a reusable ordered upstream group and its relay strategy.
type Policy struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Note      string          `json:"note"`
	Enabled   bool            `json:"enabled"`
	Mode      StrategyMode    `json:"mode"`
	Custom    *CustomStrategy `json:"custom,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// PolicyUpstreamBindingInput deliberately has no client-controlled position;
// its array index is the persisted position.
type PolicyUpstreamBindingInput struct {
	UpstreamID string `json:"upstream_id"`
	Enabled    bool   `json:"enabled"`
	Weight     int    `json:"weight"`
}

type PolicyInput struct {
	Name      string                       `json:"name"`
	Note      string                       `json:"note"`
	Enabled   bool                         `json:"enabled"`
	Mode      StrategyMode                 `json:"mode"`
	Custom    *CustomStrategy              `json:"custom,omitempty"`
	Upstreams []PolicyUpstreamBindingInput `json:"upstreams"`
}

// Normalized returns a detached input with stable array and whitespace semantics.
// It does not silently discard custom on fixed modes: validation must reject it.
func (input PolicyInput) Normalized() PolicyInput {
	input.Name = strings.TrimSpace(input.Name)
	upstreams := make([]PolicyUpstreamBindingInput, len(input.Upstreams))
	copy(upstreams, input.Upstreams)
	for index := range upstreams {
		upstreams[index].UpstreamID = strings.TrimSpace(upstreams[index].UpstreamID)
		if upstreams[index].Weight == 0 {
			upstreams[index].Weight = 1
		}
	}
	input.Upstreams = upstreams
	input.Custom = CloneCustomStrategy(input.Custom)
	return input
}

// ValidatePolicyInput is the shared domain and persistence validation boundary.
func ValidatePolicyInput(input PolicyInput) error {
	if strings.TrimSpace(input.Name) == "" {
		return apperr.Field(apperr.InvalidRequest, "name", "name is required")
	}
	switch input.Mode {
	case StrategyFailover, StrategyRoundRobin:
		if input.Custom != nil {
			return apperr.Field(apperr.InvalidRequest, "custom", "custom must be omitted for a fixed strategy")
		}
	case StrategyCustom:
		if err := validateCustomStrategy(input.Custom); err != nil {
			return err
		}
	default:
		return apperr.Field(apperr.InvalidRequest, "mode", "mode must be failover, round_robin or custom")
	}
	if input.Enabled && len(input.Upstreams) == 0 {
		return apperr.Field(apperr.InvalidRequest, "upstreams", "an enabled policy requires at least one upstream")
	}
	seen := make(map[string]bool, len(input.Upstreams))
	for index, binding := range input.Upstreams {
		field := fmt.Sprintf("upstreams[%d].upstream_id", index)
		if strings.TrimSpace(binding.UpstreamID) == "" {
			return apperr.Field(apperr.InvalidRequest, field, "upstream_id is required")
		}
		upstreamID := strings.TrimSpace(binding.UpstreamID)
		if seen[upstreamID] {
			return apperr.Field(apperr.InvalidRequest, field, "upstream binding is duplicated")
		}
		seen[upstreamID] = true
		if binding.Weight != 0 && (binding.Weight < 1 || binding.Weight > 10000) {
			return apperr.Field(apperr.InvalidRequest, fmt.Sprintf("upstreams[%d].weight", index), "weight must be between 1 and 10000")
		}
	}
	return nil
}

func validateCustomStrategy(custom *CustomStrategy) error {
	if custom == nil {
		return apperr.Field(apperr.InvalidRequest, "custom", "custom is required for a custom strategy")
	}
	if !custom.Order.Valid() {
		return apperr.Field(apperr.InvalidRequest, "custom.order", "order contains an unknown selection strategy")
	}
	if custom.Adaptive != nil && custom.Order != OrderAdaptive {
		return apperr.Field(apperr.InvalidRequest, "custom.adaptive", "adaptive config is only valid for adaptive order")
	}
	if custom.Affinity != nil && custom.Order != OrderSessionAffinity {
		return apperr.Field(apperr.InvalidRequest, "custom.affinity", "affinity config is only valid for session_affinity order")
	}
	if custom.Cost != nil && custom.Order != OrderCostFirst {
		return apperr.Field(apperr.InvalidRequest, "custom.cost", "cost config is only valid for cost_first order")
	}
	if custom.Rule != nil && custom.Order != OrderRuleBased {
		return apperr.Field(apperr.InvalidRequest, "custom.rule", "rule config is only valid for rule_based order")
	}
	if custom.Adaptive != nil {
		if err := custom.Adaptive.Normalize().Validate(); err != nil {
			return apperr.Field(apperr.InvalidRequest, "custom.adaptive", err.Error())
		}
	}
	if custom.Affinity != nil {
		if err := custom.Affinity.Normalize().Validate(); err != nil {
			return apperr.Field(apperr.InvalidRequest, "custom.affinity", err.Error())
		}
	}
	if custom.Cost != nil {
		if err := custom.Cost.Normalize().Validate(); err != nil {
			return apperr.Field(apperr.InvalidRequest, "custom.cost", err.Error())
		}
	}
	if custom.Rule != nil {
		if err := custom.Rule.Normalize().Validate(); err != nil {
			return apperr.Field(apperr.InvalidRequest, "custom.rule", err.Error())
		}
	}
	if custom.MaxAttempts < 1 || custom.MaxAttempts > 32 {
		return apperr.Field(apperr.InvalidRequest, "custom.max_attempts", "max_attempts must be between 1 and 32")
	}
	if custom.MaxAttempts > 1 && len(custom.RetryOn) == 0 {
		return apperr.Field(apperr.InvalidRequest, "custom.retry_on", "retry_on is required when max_attempts is greater than 1")
	}
	seen := make(map[RetryCondition]bool, len(custom.RetryOn))
	for _, condition := range custom.RetryOn {
		if !condition.Valid() {
			return apperr.Field(apperr.InvalidRequest, "custom.retry_on", "retry_on contains an unknown condition")
		}
		if seen[condition] {
			return apperr.Field(apperr.InvalidRequest, "custom.retry_on", "retry_on conditions must be unique")
		}
		seen[condition] = true
	}
	return nil
}

func (order SelectionOrder) Valid() bool {
	switch order {
	case OrderFailover, OrderRoundRobin, OrderRandom, OrderWeightedRandom, OrderWeightedRoundRobin,
		OrderLeastInflight, OrderAdaptive, OrderQuotaAware, OrderCostFirst, OrderSessionAffinity, OrderRuleBased:
		return true
	default:
		return false
	}
}

// CloneCustomStrategy returns a fully detached strategy, including rule values.
func CloneCustomStrategy(custom *CustomStrategy) *CustomStrategy {
	if custom == nil {
		return nil
	}
	cloned := *custom
	cloned.RetryOn = append([]RetryCondition{}, custom.RetryOn...)
	if custom.Adaptive != nil {
		value := *custom.Adaptive
		cloned.Adaptive = &value
	}
	if custom.Affinity != nil {
		value := *custom.Affinity
		value.Headers = append([]string{}, custom.Affinity.Headers...)
		value.BodyPaths = append([]string{}, custom.Affinity.BodyPaths...)
		cloned.Affinity = &value
	}
	if custom.Cost != nil {
		value := *custom.Cost
		cloned.Cost = &value
	}
	if custom.Rule != nil {
		value := *custom.Rule
		value.Rules = make([]selection.Rule, len(custom.Rule.Rules))
		for index, rule := range custom.Rule.Rules {
			clonedRule := rule
			clonedRule.When = make([]selection.Condition, len(rule.When))
			for conditionIndex, condition := range rule.When {
				clonedCondition := condition
				clonedCondition.Value = cloneJSONValue(condition.Value)
				clonedCondition.Values = cloneJSONValues(condition.Values)
				clonedRule.When[conditionIndex] = clonedCondition
			}
			clonedRule.Where.Regions = append([]string{}, rule.Where.Regions...)
			clonedRule.Where.Compliance = append([]string{}, rule.Where.Compliance...)
			clonedRule.Where.Capabilities = append([]string{}, rule.Where.Capabilities...)
			clonedRule.Where.Tags = cloneStringMap(rule.Where.Tags)
			value.Rules[index] = clonedRule
		}
		cloned.Rule = &value
	}
	return &cloned
}

func (condition RetryCondition) Valid() bool {
	switch condition {
	case RetryTransport, RetryStatus401, RetryStatus403, RetryStatus408, RetryStatus429, RetryStatus5xx:
		return true
	default:
		return false
	}
}

// DefaultRetryConditions returns a fresh slice so callers cannot mutate global
// fixed-policy behavior. MaxAttempts == 0 in EffectiveStrategy means unlimited
// (still bounded by the number of effective candidates).
func DefaultRetryConditions() []RetryCondition {
	return []RetryCondition{RetryTransport, RetryStatus401, RetryStatus403, RetryStatus408, RetryStatus429, RetryStatus5xx}
}

type EffectiveStrategy struct {
	Order       SelectionOrder   `json:"order"`
	MaxAttempts int              `json:"max_attempts"`
	RetryOn     []RetryCondition `json:"retry_on"`
}

func (p Policy) EffectiveStrategy() EffectiveStrategy {
	if p.Mode == StrategyCustom && p.Custom != nil {
		return EffectiveStrategy{Order: p.Custom.Order, MaxAttempts: p.Custom.MaxAttempts,
			RetryOn: append([]RetryCondition{}, p.Custom.RetryOn...)}
	}
	order := OrderFailover
	if p.Mode == StrategyRoundRobin {
		order = OrderRoundRobin
	}
	return EffectiveStrategy{Order: order, MaxAttempts: 0, RetryOn: DefaultRetryConditions()}
}

// PolicyUpstreamBinding is one ordered edge in a Policy aggregate.
type PolicyUpstreamBinding struct {
	UpstreamID string   `json:"upstream_id"`
	Enabled    bool     `json:"enabled"`
	Weight     int      `json:"weight"`
	Position   int      `json:"position"`
	Upstream   Upstream `json:"-"`
}

type PolicyUpstreamBindingRead struct {
	UpstreamID string       `json:"upstream_id"`
	Enabled    bool         `json:"enabled"`
	Weight     int          `json:"weight"`
	Position   int          `json:"position"`
	Upstream   UpstreamRead `json:"upstream"`
}

func (b PolicyUpstreamBinding) Read() PolicyUpstreamBindingRead {
	return PolicyUpstreamBindingRead{UpstreamID: b.UpstreamID, Enabled: b.Enabled, Weight: b.Weight,
		Position: b.Position, Upstream: b.Upstream.Read()}
}

type PolicyDetail struct {
	Policy
	Upstreams []PolicyUpstreamBinding `json:"upstreams"`
}

type PolicyDetailRead struct {
	Policy
	Upstreams []PolicyUpstreamBindingRead `json:"upstreams"`
}

func (d PolicyDetail) Read() PolicyDetailRead {
	upstreams := make([]PolicyUpstreamBindingRead, 0, len(d.Upstreams))
	for _, binding := range d.Upstreams {
		upstreams = append(upstreams, binding.Read())
	}
	policy := d.Policy
	policy.Custom = CloneCustomStrategy(d.Policy.Custom)
	return PolicyDetailRead{Policy: policy, Upstreams: upstreams}
}

type PolicySummary struct {
	Policy
	UpstreamCount   int `json:"upstream_count"`
	DownstreamCount int `json:"downstream_count"`
}

// LogoKind selects the shared default, a built-in vendor asset, or an uploaded image.
type LogoKind string

const (
	LogoDefault LogoKind = "default"
	LogoBuiltin LogoKind = "builtin"
	LogoCustom  LogoKind = "custom"
)

// Logo contains custom image data as strict base64 without a data URL prefix.
type Logo struct {
	Kind   LogoKind `json:"kind"`
	Vendor string   `json:"vendor,omitempty"`
	Data   string   `json:"data,omitempty"`
	MIME   string   `json:"mime,omitempty"`
}

// Normalized maps the zero value used by legacy inputs to the default logo.
func (logo Logo) Normalized() Logo {
	if logo.Kind == "" {
		logo.Kind = LogoDefault
	}
	return logo
}

// ValidateLogo enforces the public logo contract without echoing uploaded data.
func ValidateLogo(logo Logo) error {
	logo = logo.Normalized()
	switch logo.Kind {
	case LogoDefault:
		if logo.Vendor != "" || logo.Data != "" || logo.MIME != "" {
			return invalidLogo("default logo must not include vendor, data or mime")
		}
		return nil
	case LogoBuiltin:
		if !validBuiltinLogoVendor(logo.Vendor) {
			return invalidLogo("builtin logo vendor is invalid")
		}
		if logo.Data != "" || logo.MIME != "" {
			return invalidLogo("builtin logo must not include data or mime")
		}
		return nil
	case LogoCustom:
		if logo.Vendor != "" {
			return invalidLogo("custom logo vendor must be empty")
		}
		if logo.Data == "" || logo.MIME == "" {
			return invalidLogo("custom logo data and mime are required")
		}
		if logo.MIME != "image/png" && logo.MIME != "image/jpeg" && logo.MIME != "image/webp" {
			return invalidLogo("custom logo mime must be image/png, image/jpeg or image/webp")
		}
		decoded, err := base64.StdEncoding.Strict().DecodeString(logo.Data)
		if err != nil {
			return invalidLogo("custom logo data must be strict base64")
		}
		if len(decoded) > 256<<10 {
			return invalidLogo("custom logo data must not exceed 256 KiB")
		}
		if !validLogoMagic(logo.MIME, decoded) {
			return invalidLogo("custom logo data does not match its mime")
		}
		return nil
	default:
		return invalidLogo("logo kind must be default, builtin or custom")
	}
}

func invalidLogo(message string) error {
	return apperr.Field(apperr.InvalidRequest, "logo", message)
}

func validBuiltinLogoVendor(vendor string) bool {
	switch vendor {
	case "anthropic", "openai", "gemini", "kimi", "kiro", "deepseek", "opencode", "ark", "bailian":
		return true
	default:
		return false
	}
}

func validLogoMagic(mime string, decoded []byte) bool {
	switch mime {
	case "image/png":
		return bytes.HasPrefix(decoded, []byte("\x89PNG\r\n\x1a\n"))
	case "image/jpeg":
		return bytes.HasPrefix(decoded, []byte{0xff, 0xd8, 0xff})
	case "image/webp":
		return len(decoded) >= 12 && bytes.Equal(decoded[:4], []byte("RIFF")) && bytes.Equal(decoded[8:12], []byte("WEBP"))
	default:
		return false
	}
}

// Upstream is an independently managed native endpoint. APIKey must never be
// serialized by a read API; admin responses use UpstreamRead instead.
type Upstream struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Protocol      Protocol          `json:"protocol"`
	BaseURL       string            `json:"base_url"`
	APIKey        string            `json:"-"`
	NativeModel   string            `json:"native_model"`
	Logo          Logo              `json:"logo"`
	Routing       UpstreamRouting   `json:"routing"`
	Headers       map[string]string `json:"headers"`
	Defaults      map[string]any    `json:"defaults"`
	Overrides     map[string]any    `json:"overrides"`
	Efforts       []EffortEntry     `json:"efforts"`
	EffortFormat  string            `json:"effort_format"`
	EffortIn      string            `json:"effort_in"`
	EffortOff     string            `json:"effort_off"`
	EffortBudgets map[string]int    `json:"effort_budgets"`
	EffortEnabled bool              `json:"effort_enabled"`
	Strip         []string          `json:"strip"`
	Enabled       bool              `json:"enabled"`
	CreatedAt     time.Time         `json:"created_at"`
	UpdatedAt     time.Time         `json:"updated_at"`
}

// UpstreamInput is a complete upstream write. APIKey is required for both
// creation and replacement; enabled-only changes use a separate operation.
type UpstreamInput struct {
	ID            string            `json:"id,omitempty"`
	Name          string            `json:"name"`
	Protocol      Protocol          `json:"protocol"`
	BaseURL       string            `json:"base_url"`
	APIKey        *string           `json:"api_key,omitempty"`
	NativeModel   string            `json:"native_model"`
	Logo          Logo              `json:"logo"`
	Routing       UpstreamRouting   `json:"routing"`
	Headers       map[string]string `json:"headers"`
	Defaults      map[string]any    `json:"defaults"`
	Overrides     map[string]any    `json:"overrides"`
	Efforts       []EffortEntry     `json:"efforts"`
	EffortFormat  string            `json:"effort_format"`
	EffortIn      string            `json:"effort_in"`
	EffortOff     string            `json:"effort_off"`
	EffortBudgets map[string]int    `json:"effort_budgets"`
	EffortEnabled bool              `json:"effort_enabled"`
	Strip         []string          `json:"strip"`
	Enabled       bool              `json:"enabled"`
}

type UpstreamRead struct {
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	Protocol         Protocol          `json:"protocol"`
	BaseURL          string            `json:"base_url"`
	APIKeyConfigured bool              `json:"api_key_configured"`
	NativeModel      string            `json:"native_model"`
	Logo             Logo              `json:"logo"`
	Routing          UpstreamRouting   `json:"routing"`
	Headers          map[string]string `json:"headers"`
	Defaults         map[string]any    `json:"defaults"`
	Overrides        map[string]any    `json:"overrides"`
	Efforts          []EffortEntry     `json:"efforts"`
	EffortFormat     string            `json:"effort_format"`
	EffortIn         string            `json:"effort_in"`
	EffortOff        string            `json:"effort_off"`
	EffortBudgets    map[string]int    `json:"effort_budgets"`
	EffortEnabled    bool              `json:"effort_enabled"`
	Strip            []string          `json:"strip"`
	Enabled          bool              `json:"enabled"`
	CreatedAt        time.Time         `json:"created_at"`
	UpdatedAt        time.Time         `json:"updated_at"`
}

func (u Upstream) Read() UpstreamRead {
	headers := make(map[string]string, len(u.Headers))
	for key, value := range u.Headers {
		headers[key] = value
	}
	return UpstreamRead{
		ID: u.ID, Name: u.Name, Protocol: u.Protocol, BaseURL: u.BaseURL,
		APIKeyConfigured: u.APIKey != "", NativeModel: u.NativeModel, Logo: u.Logo.Normalized(),
		Routing: cloneUpstreamRouting(u.Routing), Headers: headers,
		Defaults: cloneObject(u.Defaults), Overrides: cloneObject(u.Overrides),
		Efforts: append([]EffortEntry{}, u.Efforts...), EffortFormat: u.EffortFormat,
		EffortIn: u.EffortIn, EffortOff: u.EffortOff, EffortBudgets: cloneBudgets(u.EffortBudgets),
		EffortEnabled: u.EffortEnabled, Strip: append([]string{}, u.Strip...), Enabled: u.Enabled,
		CreatedAt: u.CreatedAt, UpdatedAt: u.UpdatedAt,
	}
}

// Downstream owns the public model name and exactly one policy reference.
type Downstream struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Note      string    `json:"note"`
	Enabled   bool      `json:"enabled"`
	PolicyID  string    `json:"policy_id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Route is a fully resolved downstream snapshot through its only Policy.
type Route struct {
	Downstream Downstream  `json:"downstream"`
	Policy     RoutePolicy `json:"policy"`
}

type RoutePolicy struct {
	Policy    Policy          `json:"policy"`
	Upstreams []RouteUpstream `json:"upstreams"`
}

type RouteUpstream struct {
	Upstream Upstream `json:"upstream"`
	Enabled  bool     `json:"enabled"`
	Weight   int      `json:"weight"`
	Position int      `json:"position"`
}

func cloneStringMap(values map[string]string) map[string]string {
	cloned := make(map[string]string, len(values))
	for key, value := range values {
		cloned[key] = value
	}
	return cloned
}

func cloneJSONValues(values []any) []any {
	cloned := make([]any, len(values))
	for index, value := range values {
		cloned[index] = cloneJSONValue(value)
	}
	return cloned
}

func cloneObject(object map[string]any) map[string]any {
	cloned := make(map[string]any, len(object))
	for key, value := range object {
		cloned[key] = cloneJSONValue(value)
	}
	return cloned
}

func cloneJSONValue(value any) any {
	switch value := value.(type) {
	case map[string]any:
		return cloneObject(value)
	case []any:
		cloned := make([]any, len(value))
		for index, item := range value {
			cloned[index] = cloneJSONValue(item)
		}
		return cloned
	default:
		return value
	}
}

type Usage struct {
	InputTokens     int64 `json:"input_tokens"`
	OutputTokens    int64 `json:"output_tokens"`
	CacheReadTokens int64 `json:"cache_read_tokens"`
	RequestCount    int64 `json:"request_count"`
}

// AttemptMetrics contains per-attempt observations for runtime performance
// updates. It is internal and deliberately has no administrative JSON contract.
type AttemptMetrics struct {
	TTFT          time.Duration
	ThroughputTPS float64
	FirstByte     bool
}

type Runtime struct {
	UpstreamID           string
	CoolingUntil         *time.Time
	ConsecutiveFailures  int
	Usage                Usage
	Inflight             int64
	TTFTEWMA             *time.Duration
	ThroughputEWMA       *float64
	LastTTFT             *time.Duration
	LastThroughputTPS    *float64
	LatencySamples       int64
	ThroughputSamples    int64
	PerformanceUpdatedAt *time.Time
	WindowUsage          *Usage
	UpdatedAt            time.Time
}

// RuntimeView is upstream-centric because health and usage are shared by every
// policy binding. Policy arrays contain all currently bound policies.
type RuntimeView struct {
	UpstreamID          string     `json:"upstream_id"`
	UpstreamName        string     `json:"upstream_name"`
	PolicyIDs           []string   `json:"policy_ids"`
	PolicyNames         []string   `json:"policy_names"`
	Enabled             bool       `json:"enabled"`
	HasRecord           bool       `json:"has_record"`
	Cooling             bool       `json:"cooling"`
	CoolingUntil        *time.Time `json:"cooling_until,omitempty"`
	ConsecutiveFailures int        `json:"consecutive_failures"`
	Usage               Usage      `json:"usage"`
	Inflight            int64      `json:"inflight,omitempty"`
	TTFTMS              *float64   `json:"ttft_ms,omitempty"`
	ThroughputTPS       *float64   `json:"throughput_tps,omitempty"`
	WindowUsage         *Usage     `json:"window_usage,omitempty"`
	UpdatedAt           *time.Time `json:"updated_at,omitempty"`
}

// NewID returns a random RFC 4122 version 4 UUID without another dependency.
func NewID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate id: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
