// Package domain defines the standalone gateway's persistent and public models.
package domain

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

// Protocol identifies a native client/upstream wire protocol.
type Protocol string

const (
	OpenAIChat      Protocol = "chat_completions"
	OpenAIResponses Protocol = "responses"
	Anthropic       Protocol = "anthropic"
)

// NormalizeProtocol maps legacy protocol enum aliases to canonical values.
func NormalizeProtocol(p Protocol) Protocol {
	switch p {
	case "openai_chat":
		return OpenAIChat
	case "openai_responses":
		return OpenAIResponses
	default:
		return p
	}
}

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

// SelectionOrder is the policy mode and controls the order in which effective
// candidates are attempted.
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
	OrderStickyFailover     SelectionOrder = "sticky_failover"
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

// StrategyConfig customizes attempts, retries and mode-specific behavior for
// any selection order.
type StrategyConfig struct {
	MaxAttempts    int                       `json:"max_attempts"`
	RetryOn        []RetryCondition          `json:"retry_on"`
	RetryBackoffMS int                       `json:"retry_backoff_ms,omitempty"`
	RetryPolicy    *RetryPolicyConfig        `json:"retry_policy,omitempty"`
	Adaptive       *selection.AdaptiveConfig `json:"adaptive,omitempty"`
	Affinity       *selection.AffinityConfig `json:"affinity,omitempty"`
	Cost           *selection.CostConfig     `json:"cost,omitempty"`
	Rule           *selection.RuleConfig     `json:"rule,omitempty"`
}

// Policy is both a reusable ordered upstream group and its relay strategy.
type Policy struct {
	ID            string          `json:"id"`
	Name          string          `json:"name"`
	Note          string          `json:"note"`
	Enabled       bool            `json:"enabled"`
	Mode          SelectionOrder  `json:"mode"`
	Config        *StrategyConfig `json:"config,omitempty"`
	Protocol      Protocol        `json:"protocol"`
	ProtocolMixed bool            `json:"protocol_mixed"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
}

func PolicyProtocol(protocols []Protocol) (Protocol, bool) {
	distinct := make(map[Protocol]bool)
	for _, p := range protocols {
		if p != "" {
			distinct[p] = true
		}
	}
	if len(distinct) == 1 {
		for p := range distinct {
			return p, false
		}
	}
	return "", len(distinct) > 1
}

// PolicyUpstreamBindingInput deliberately has no client-controlled position;
// its array index is the persisted position.
type PolicyUpstreamBindingInput struct {
	UpstreamID string `json:"upstream_id"`
	Enabled    bool   `json:"enabled"`
	Weight     int    `json:"weight"`
}

// UnmarshalJSON defaults omitted enabled to true while rejecting unknown fields.
func (b *PolicyUpstreamBindingInput) UnmarshalJSON(data []byte) error {
	var raw struct {
		UpstreamID string `json:"upstream_id"`
		Enabled    *bool  `json:"enabled"`
		Weight     int    `json:"weight"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&raw); err != nil {
		return err
	}
	enabled := true
	if raw.Enabled != nil {
		enabled = *raw.Enabled
	}
	*b = PolicyUpstreamBindingInput{UpstreamID: raw.UpstreamID, Enabled: enabled, Weight: raw.Weight}
	return nil
}

// DownstreamInput is the full administrative downstream write payload.
type DownstreamInput struct {
	Name           string `json:"name"`
	Note           string `json:"note"`
	Enabled        bool   `json:"enabled"`
	PolicyID       string `json:"policy_id"`
	RPM            int    `json:"rpm"`
	MaxConcurrency int    `json:"max_concurrency"`
}

func ValidateDownstreamLimits(rpm, maxConcurrency int) error {
	if rpm < 0 || rpm > 1_000_000 {
		return apperr.Field(apperr.InvalidRequest, "rpm", "rpm must be between 0 and 1000000")
	}
	if maxConcurrency < 0 || maxConcurrency > 100_000 {
		return apperr.Field(apperr.InvalidRequest, "max_concurrency", "max_concurrency must be between 0 and 100000")
	}
	return nil
}

// PolicyRevision is an immutable snapshot of a policy aggregate at one save.
type PolicyRevision struct {
	ID        string      `json:"id"`
	PolicyID  string      `json:"policy_id"`
	Revision  int64       `json:"revision"`
	Summary   []string    `json:"summary"`
	Snapshot  PolicyInput `json:"snapshot"`
	CreatedAt time.Time   `json:"created_at"`
}

type PolicyMemberExport struct {
	UpstreamID   string `json:"upstream_id,omitempty"`
	UpstreamName string `json:"upstream_name"`
	Enabled      bool   `json:"enabled"`
	Weight       int    `json:"weight"`
}

func (m *PolicyMemberExport) UnmarshalJSON(data []byte) error {
	var raw struct {
		UpstreamID   string `json:"upstream_id,omitempty"`
		UpstreamName string `json:"upstream_name"`
		Enabled      *bool  `json:"enabled"`
		Weight       int    `json:"weight"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&raw); err != nil {
		return err
	}
	enabled := true
	if raw.Enabled != nil {
		enabled = *raw.Enabled
	}
	*m = PolicyMemberExport{UpstreamID: raw.UpstreamID, UpstreamName: raw.UpstreamName, Enabled: enabled, Weight: raw.Weight}
	return nil
}

// PolicyExportItem contains no credentials; members resolve by upstream_name.
type PolicyExportItem struct {
	Name      string               `json:"name"`
	Note      string               `json:"note"`
	Enabled   bool                 `json:"enabled"`
	Mode      SelectionOrder       `json:"mode"`
	Config    *StrategyConfig      `json:"config,omitempty"`
	Upstreams []PolicyMemberExport `json:"upstreams"`
}

type PolicyExport struct {
	Version    int                `json:"version"`
	ExportedAt time.Time          `json:"exported_at"`
	Policies   []PolicyExportItem `json:"policies"`
}

type PolicyInput struct {
	Name      string                       `json:"name"`
	Note      string                       `json:"note"`
	Enabled   bool                         `json:"enabled"`
	Mode      SelectionOrder               `json:"mode"`
	Config    *StrategyConfig              `json:"config,omitempty"`
	Upstreams []PolicyUpstreamBindingInput `json:"upstreams"`
}

// Normalized returns a detached input with stable array and whitespace semantics.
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
	input.Config = CloneStrategyConfig(input.Config)
	if input.Config != nil {
		input.Config.RetryOn = append([]RetryCondition{}, input.Config.RetryOn...)
		if input.Config.Adaptive != nil {
			value := input.Config.Adaptive.Normalize()
			input.Config.Adaptive = &value
		}
		if input.Config.Affinity != nil {
			value := input.Config.Affinity.Clone().Normalize()
			input.Config.Affinity = &value
		}
		if input.Config.Cost != nil {
			value := input.Config.Cost.Normalize()
			input.Config.Cost = &value
		}
		if input.Config.Rule != nil {
			value := input.Config.Rule.Normalize()
			input.Config.Rule = &value
		}
		if input.Config.RetryPolicy != nil {
			value := input.Config.RetryPolicy.Normalize()
			input.Config.RetryPolicy = &value
		}
	}
	return input
}

// ValidatePolicyInput is the shared domain and persistence validation boundary.
func ValidatePolicyInput(input PolicyInput) error {
	if strings.TrimSpace(input.Name) == "" {
		return apperr.Field(apperr.InvalidRequest, "name", "name is required")
	}
	if !input.Mode.Valid() {
		return apperr.Field(apperr.InvalidRequest, "mode", "mode contains an unknown selection strategy")
	}
	if err := validateStrategyConfig(input.Mode, input.Config); err != nil {
		return err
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

func strategyConfigAssociations(mode SelectionOrder, config *StrategyConfig) (adaptive, affinity, cost bool) {
	adaptive = mode == OrderAdaptive
	affinity = mode == OrderSessionAffinity
	cost = mode == OrderCostFirst

	fallback := ""
	if mode == OrderSessionAffinity && config.Affinity != nil {
		fallback = config.Affinity.Normalize().Fallback
	}
	if mode == OrderRuleBased && config.Rule != nil {
		rule := config.Rule.Normalize()
		if rule.Unmatched == "all" {
			fallback = rule.FallbackOrder
			affinity = fallback == selection.OrderSessionAffinity
		}
	}
	nestedFallback := ""
	if mode == OrderRuleBased && fallback == selection.OrderSessionAffinity && config.Affinity != nil {
		nestedFallback = config.Affinity.Normalize().Fallback
	}
	adaptive = adaptive || fallback == selection.OrderAdaptive || nestedFallback == selection.OrderAdaptive
	cost = cost || fallback == selection.OrderCostFirst || nestedFallback == selection.OrderCostFirst
	return adaptive, affinity, cost
}

func validateStrategyConfig(mode SelectionOrder, config *StrategyConfig) error {
	if config == nil {
		return nil
	}
	adaptiveAllowed, affinityAllowed, costAllowed := strategyConfigAssociations(mode, config)
	if config.Adaptive != nil && !adaptiveAllowed {
		return apperr.Field(apperr.InvalidRequest, "config.adaptive", "adaptive config is not used by this mode or its fallback chain")
	}
	if config.Affinity != nil && !affinityAllowed {
		return apperr.Field(apperr.InvalidRequest, "config.affinity", "affinity config is not used by this mode or its fallback chain")
	}
	if config.Cost != nil && !costAllowed {
		return apperr.Field(apperr.InvalidRequest, "config.cost", "cost config is not used by this mode or its fallback chain")
	}
	if config.Rule != nil && mode != OrderRuleBased {
		return apperr.Field(apperr.InvalidRequest, "config.rule", "rule config is only valid for rule_based mode")
	}
	if config.Adaptive != nil {
		if err := config.Adaptive.Normalize().Validate(); err != nil {
			return apperr.Field(apperr.InvalidRequest, "config.adaptive", err.Error())
		}
	}
	if config.Affinity != nil {
		if err := config.Affinity.Normalize().Validate(); err != nil {
			return apperr.Field(apperr.InvalidRequest, "config.affinity", err.Error())
		}
	}
	if config.Cost != nil {
		if err := config.Cost.Normalize().Validate(); err != nil {
			return apperr.Field(apperr.InvalidRequest, "config.cost", err.Error())
		}
	}
	if config.Rule != nil {
		if err := config.Rule.Normalize().Validate(); err != nil {
			return apperr.Field(apperr.InvalidRequest, "config.rule", err.Error())
		}
	}
	if config.MaxAttempts < 0 || config.MaxAttempts > 32 {
		return apperr.Field(apperr.InvalidRequest, "config.max_attempts", "max_attempts must be between 0 and 32")
	}
	if config.RetryBackoffMS < 0 || config.RetryBackoffMS > 10000 {
		return apperr.Field(apperr.InvalidRequest, "config.retry_backoff_ms", "retry_backoff_ms must be between 0 and 10000")
	}
	if config.RetryPolicy != nil {
		if suffix, err := config.RetryPolicy.Normalize().Validate(); err != nil {
			return apperr.Field(apperr.InvalidRequest, "config.retry_policy"+suffix, err.Error())
		}
	}
	if config.MaxAttempts != 1 && len(config.RetryOn) == 0 {
		return apperr.Field(apperr.InvalidRequest, "config.retry_on", "retry_on is required when max_attempts is zero or greater than 1")
	}
	seen := make(map[RetryCondition]bool, len(config.RetryOn))
	for _, condition := range config.RetryOn {
		if !condition.Valid() {
			return apperr.Field(apperr.InvalidRequest, "config.retry_on", "retry_on contains an unknown condition")
		}
		if seen[condition] {
			return apperr.Field(apperr.InvalidRequest, "config.retry_on", "retry_on conditions must be unique")
		}
		seen[condition] = true
	}
	return nil
}

func (order SelectionOrder) Valid() bool {
	switch order {
	case OrderFailover, OrderRoundRobin, OrderRandom, OrderWeightedRandom, OrderWeightedRoundRobin,
		OrderLeastInflight, OrderAdaptive, OrderQuotaAware, OrderCostFirst, OrderSessionAffinity, OrderRuleBased,
		OrderStickyFailover:
		return true
	default:
		return false
	}
}

// CloneStrategyConfig returns a fully detached strategy without changing nil
// versus explicitly empty JSON collections.
func CloneStrategyConfig(config *StrategyConfig) *StrategyConfig {
	if config == nil {
		return nil
	}
	cloned := *config
	cloned.RetryOn = cloneSlice(config.RetryOn)
	cloned.RetryPolicy = cloneRetryPolicyConfig(config.RetryPolicy)
	if config.Adaptive != nil {
		value := *config.Adaptive
		cloned.Adaptive = &value
	}
	if config.Affinity != nil {
		value := config.Affinity.Clone()
		cloned.Affinity = &value
	}
	if config.Cost != nil {
		value := *config.Cost
		cloned.Cost = &value
	}
	if config.Rule != nil {
		value := *config.Rule
		value.Rules = cloneSlice(config.Rule.Rules)
		for index, rule := range config.Rule.Rules {
			clonedRule := rule
			clonedRule.When = cloneSlice(rule.When)
			for conditionIndex, condition := range rule.When {
				clonedCondition := condition
				clonedCondition.Value = cloneJSONValue(condition.Value)
				clonedCondition.Values = cloneJSONValues(condition.Values)
				clonedRule.When[conditionIndex] = clonedCondition
			}
			clonedRule.Where.Regions = cloneSlice(rule.Where.Regions)
			clonedRule.Where.Compliance = cloneSlice(rule.Where.Compliance)
			clonedRule.Where.Capabilities = cloneSlice(rule.Where.Capabilities)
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
	Mode   SelectionOrder `json:"mode"`
	Config StrategyConfig `json:"config"`
}

func (p Policy) EffectiveStrategy() EffectiveStrategy {
	config := CloneStrategyConfig(p.Config)
	if config == nil {
		config = &StrategyConfig{MaxAttempts: 0, RetryOn: DefaultRetryConditions()}
	}
	return EffectiveStrategy{Mode: p.Mode, Config: *config}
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
	protocols := make([]Protocol, 0, len(d.Upstreams))
	for _, binding := range d.Upstreams {
		upstreams = append(upstreams, binding.Read())
		protocols = append(protocols, binding.Upstream.Protocol)
	}
	policy := d.Policy
	policy.Config = CloneStrategyConfig(d.Policy.Config)
	policy.Protocol, policy.ProtocolMixed = PolicyProtocol(protocols)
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
	ID            string               `json:"id"`
	Name          string               `json:"name"`
	Protocol      Protocol             `json:"protocol"`
	BaseURL       string               `json:"base_url"`
	APIKey        string               `json:"-"`
	NativeModel   string               `json:"native_model"`
	Logo          Logo                 `json:"logo"`
	Routing       UpstreamRouting      `json:"routing"`
	Headers       map[string]string    `json:"headers"`
	Defaults      map[string]any       `json:"defaults"`
	Overrides     map[string]any       `json:"overrides"`
	Efforts       []EffortEntry        `json:"efforts"`
	EffortFormat  string               `json:"effort_format"`
	EffortIn      string               `json:"effort_in"`
	EffortOff     string               `json:"effort_off"`
	EffortBudgets map[string]int       `json:"effort_budgets"`
	EffortEnabled bool                 `json:"effort_enabled"`
	Capabilities  Capabilities         `json:"capabilities"`
	Strip         []string             `json:"strip"`
	Enabled       bool                 `json:"enabled"`
	CompatReport  *CompatibilityReport `json:"compat_report"`
	CreatedAt     time.Time            `json:"created_at"`
	UpdatedAt     time.Time            `json:"updated_at"`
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
	Capabilities  Capabilities      `json:"capabilities"`
	Strip         []string          `json:"strip"`
	Enabled       bool              `json:"enabled"`
}

type UpstreamRead struct {
	ID               string               `json:"id"`
	Name             string               `json:"name"`
	Protocol         Protocol             `json:"protocol"`
	BaseURL          string               `json:"base_url"`
	APIKeyConfigured bool                 `json:"api_key_configured"`
	NativeModel      string               `json:"native_model"`
	Logo             Logo                 `json:"logo"`
	Routing          UpstreamRouting      `json:"routing"`
	Headers          map[string]string    `json:"headers"`
	Defaults         map[string]any       `json:"defaults"`
	Overrides        map[string]any       `json:"overrides"`
	Efforts          []EffortEntry        `json:"efforts"`
	EffortFormat     string               `json:"effort_format"`
	EffortIn         string               `json:"effort_in"`
	EffortOff        string               `json:"effort_off"`
	EffortBudgets    map[string]int       `json:"effort_budgets"`
	EffortEnabled    bool                 `json:"effort_enabled"`
	Capabilities     Capabilities         `json:"capabilities"`
	Strip            []string             `json:"strip"`
	Enabled          bool                 `json:"enabled"`
	CompatReport     *CompatibilityReport `json:"compat_report"`
	CreatedAt        time.Time            `json:"created_at"`
	UpdatedAt        time.Time            `json:"updated_at"`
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
		EffortEnabled: u.EffortEnabled, Capabilities: CloneCapabilities(u.Capabilities),
		Strip: append([]string{}, u.Strip...), Enabled: u.Enabled,
		CompatReport: u.CompatReport.Clone(),
		CreatedAt:    u.CreatedAt, UpdatedAt: u.UpdatedAt,
	}
}

// Downstream owns the public model name and exactly one policy reference.
type Downstream struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Note           string    `json:"note"`
	Enabled        bool      `json:"enabled"`
	PolicyID       string    `json:"policy_id"`
	RPM            int       `json:"rpm"`
	MaxConcurrency int       `json:"max_concurrency"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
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

func cloneSlice[T any](values []T) []T {
	if values == nil {
		return nil
	}
	return append([]T{}, values...)
}

func cloneStringMap(values map[string]string) map[string]string {
	if values == nil {
		return nil
	}
	cloned := make(map[string]string, len(values))
	for key, value := range values {
		cloned[key] = value
	}
	return cloned
}

func cloneJSONValues(values []any) []any {
	if values == nil {
		return nil
	}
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
	RawBytes      int64
	ResponseBytes int64
}

type Runtime struct {
	UpstreamID            string
	CoolingUntil          *time.Time
	ConsecutiveFailures   int
	Usage                 Usage
	Inflight              int64
	TTFTEWMA              *time.Duration
	ThroughputEWMA        *float64
	LastTTFT              *time.Duration
	LastThroughputTPS     *float64
	LatencySamples        int64
	ThroughputSamples     int64
	PerformanceUpdatedAt  *time.Time
	WindowUsage           *Usage
	UpdatedAt             time.Time
	SuccessEWMA           *float64
	ProbeUntil            *time.Time
	CooldownLevel         int
	CooldownReason        string
	CooldownBaseSeconds   int
	CredentialFingerprint string
	// HalfOpen marks an upstream whose cooldown has expired and whose probe
	// lease is free; selecting it requires ClaimHalfOpenProbe before executing.
	HalfOpen bool
}

// RuntimeView is upstream-centric because health and usage are shared by every
// policy binding. Policy arrays contain all currently bound policies.
type RuntimeView struct {
	UpstreamID            string     `json:"upstream_id"`
	UpstreamName          string     `json:"upstream_name"`
	PolicyIDs             []string   `json:"policy_ids"`
	PolicyNames           []string   `json:"policy_names"`
	Enabled               bool       `json:"enabled"`
	HasRecord             bool       `json:"has_record"`
	Cooling               bool       `json:"cooling"`
	CoolingUntil          *time.Time `json:"cooling_until,omitempty"`
	ConsecutiveFailures   int        `json:"consecutive_failures"`
	Usage                 Usage      `json:"usage"`
	Inflight              int64      `json:"inflight,omitempty"`
	TTFTMS                *float64   `json:"ttft_ms,omitempty"`
	ThroughputTPS         *float64   `json:"throughput_tps,omitempty"`
	WindowUsage           *Usage     `json:"window_usage,omitempty"`
	UpdatedAt             *time.Time `json:"updated_at,omitempty"`
	SuccessRate           *float64   `json:"success_rate,omitempty"`
	HalfOpen              bool       `json:"half_open,omitempty"`
	ProbeUntil            *time.Time `json:"probe_until,omitempty"`
	CooldownLevel         int        `json:"cooldown_level"`
	CooldownReason        string     `json:"cooldown_reason,omitempty"`
	CooldownBaseSeconds   int        `json:"cooldown_base_seconds,omitempty"`
	CredentialFingerprint string     `json:"credential_fingerprint,omitempty"`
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
