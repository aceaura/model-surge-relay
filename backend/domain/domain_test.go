package domain

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

func validPolicyInput() PolicyInput {
	return PolicyInput{Name: "primary", Enabled: true, Mode: OrderFailover,
		Upstreams: []PolicyUpstreamBindingInput{{UpstreamID: "upstream-1", Enabled: true}}}
}

func requirePolicyField(t *testing.T, err error, field string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected field error %q", field)
	}
	got := apperr.From(err)
	if got.Code != apperr.InvalidRequest || got.Field != field {
		t.Fatalf("error = %+v, want invalid_request field %q", got, field)
	}
}

func TestValidatePolicyInputModesMembersAndConfigBoundaries(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*PolicyInput)
		field  string
	}{
		{"name", func(input *PolicyInput) { input.Name = " " }, "name"},
		{"enabled nil members", func(input *PolicyInput) { input.Upstreams = nil }, "upstreams"},
		{"enabled empty members", func(input *PolicyInput) { input.Upstreams = []PolicyUpstreamBindingInput{} }, "upstreams"},
		{"missing member", func(input *PolicyInput) { input.Upstreams[0].UpstreamID = " " }, "upstreams[0].upstream_id"},
		{"duplicate member", func(input *PolicyInput) {
			input.Upstreams = append(input.Upstreams, PolicyUpstreamBindingInput{UpstreamID: " upstream-1 "})
		}, "upstreams[1].upstream_id"},
		{"unknown mode", func(input *PolicyInput) { input.Mode = "weighted" }, "mode"},
		{"legacy custom mode", func(input *PolicyInput) { input.Mode = "custom" }, "mode"},
		{"empty config needs conditions", func(input *PolicyInput) { input.Config = &StrategyConfig{} }, "config.retry_on"},
		{"attempts negative", func(input *PolicyInput) {
			input.Config = &StrategyConfig{MaxAttempts: -1, RetryOn: DefaultRetryConditions()}
		}, "config.max_attempts"},
		{"attempts high", func(input *PolicyInput) {
			input.Config = &StrategyConfig{MaxAttempts: 33, RetryOn: DefaultRetryConditions()}
		}, "config.max_attempts"},
		{"unlimited attempts needs conditions", func(input *PolicyInput) {
			input.Config = &StrategyConfig{MaxAttempts: 0}
		}, "config.retry_on"},
		{"multi attempt needs conditions", func(input *PolicyInput) {
			input.Mode = OrderRoundRobin
			input.Config = &StrategyConfig{MaxAttempts: 2}
		}, "config.retry_on"},
		{"unknown condition", func(input *PolicyInput) {
			input.Config = &StrategyConfig{MaxAttempts: 1, RetryOn: []RetryCondition{"status_400"}}
		}, "config.retry_on"},
		{"duplicate condition", func(input *PolicyInput) {
			input.Config = &StrategyConfig{MaxAttempts: 2,
				RetryOn: []RetryCondition{RetryTransport, RetryTransport}}
		}, "config.retry_on"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input := validPolicyInput()
			test.mutate(&input)
			requirePolicyField(t, ValidatePolicyInput(input), test.field)
		})
	}

	valid := []PolicyInput{
		{Name: "disabled-empty", Enabled: false, Mode: OrderFailover},
		validPolicyInput(),
		{Name: "round-robin", Enabled: true, Mode: OrderRoundRobin,
			Upstreams: []PolicyUpstreamBindingInput{{UpstreamID: "one"}}},
		{Name: "single-attempt", Enabled: true, Mode: OrderFailover,
			Config:    &StrategyConfig{MaxAttempts: 1, RetryOn: []RetryCondition{}},
			Upstreams: []PolicyUpstreamBindingInput{{UpstreamID: "one"}}},
		{Name: "unlimited-attempts", Enabled: true, Mode: OrderRandom,
			Config:    &StrategyConfig{MaxAttempts: 0, RetryOn: DefaultRetryConditions()},
			Upstreams: []PolicyUpstreamBindingInput{{UpstreamID: "one"}}},
		{Name: "all-conditions", Enabled: true, Mode: OrderRoundRobin,
			Config:    &StrategyConfig{MaxAttempts: 32, RetryOn: DefaultRetryConditions()},
			Upstreams: []PolicyUpstreamBindingInput{{UpstreamID: "one"}}},
	}
	for _, input := range valid {
		if err := ValidatePolicyInput(input); err != nil {
			t.Errorf("valid policy %q rejected: %v", input.Name, err)
		}
	}
}

func TestEffectiveStrategyDefaultsAndConfigIsolation(t *testing.T) {
	fixed := Policy{Mode: OrderFailover}.EffectiveStrategy()
	if fixed.Mode != OrderFailover || fixed.Config.MaxAttempts != 0 || !reflect.DeepEqual(fixed.Config.RetryOn, DefaultRetryConditions()) {
		t.Fatalf("fixed failover = %+v", fixed)
	}
	roundRobin := Policy{Mode: OrderRoundRobin}.EffectiveStrategy()
	if roundRobin.Mode != OrderRoundRobin || roundRobin.Config.MaxAttempts != 0 || !reflect.DeepEqual(roundRobin.Config.RetryOn, DefaultRetryConditions()) {
		t.Fatalf("fixed round robin = %+v", roundRobin)
	}
	fixed.Config.RetryOn[0] = RetryStatus401
	if DefaultRetryConditions()[0] != RetryTransport {
		t.Fatal("default retry conditions share mutable storage")
	}
	policy := Policy{Mode: OrderRoundRobin, Config: &StrategyConfig{MaxAttempts: 3,
		RetryOn: []RetryCondition{RetryTransport, RetryStatus5xx}}}
	effective := policy.EffectiveStrategy()
	if effective.Mode != OrderRoundRobin || effective.Config.MaxAttempts != 3 || !reflect.DeepEqual(effective.Config.RetryOn, policy.Config.RetryOn) {
		t.Fatalf("configured effective strategy = %+v", effective)
	}
	effective.Config.RetryOn[0] = RetryStatus429
	if policy.Config.RetryOn[0] != RetryTransport {
		t.Fatal("effective strategy aliases policy retry conditions")
	}

	unlimited := Policy{Mode: OrderRandom, Config: &StrategyConfig{MaxAttempts: 0, RetryOn: DefaultRetryConditions()}}.EffectiveStrategy()
	if unlimited.Mode != OrderRandom || unlimited.Config.MaxAttempts != 0 || !reflect.DeepEqual(unlimited.Config.RetryOn, DefaultRetryConditions()) {
		t.Fatalf("explicit unlimited config = %+v", unlimited)
	}
}

func customLogo(mime string, decoded []byte) Logo {
	return Logo{Kind: LogoCustom, Data: base64.StdEncoding.EncodeToString(decoded), MIME: mime}
}

func TestLogoValidationDefaultsVendorsAndCustomFormats(t *testing.T) {
	legacy := Logo{}
	if got := legacy.Normalized(); got != (Logo{Kind: LogoDefault}) {
		t.Fatalf("normalized legacy logo = %+v", got)
	}
	if err := ValidateLogo(legacy); err != nil {
		t.Fatalf("legacy zero logo rejected: %v", err)
	}
	for _, vendor := range []string{"anthropic", "openai", "gemini", "kimi", "kiro", "deepseek", "opencode", "ark", "bailian"} {
		t.Run("builtin/"+vendor, func(t *testing.T) {
			if err := ValidateLogo(Logo{Kind: LogoBuiltin, Vendor: vendor}); err != nil {
				t.Fatalf("builtin vendor %q rejected: %v", vendor, err)
			}
		})
	}
	formats := []struct {
		mime string
		data []byte
	}{
		{"image/png", []byte("\x89PNG\r\n\x1a\n")},
		{"image/jpeg", []byte{0xff, 0xd8, 0xff}},
		{"image/webp", []byte("RIFF\x00\x00\x00\x00WEBP")},
	}
	for _, format := range formats {
		t.Run("custom/"+format.mime, func(t *testing.T) {
			if err := ValidateLogo(customLogo(format.mime, format.data)); err != nil {
				t.Fatalf("valid custom logo rejected: %v", err)
			}
			atLimit := make([]byte, 256<<10)
			copy(atLimit, format.data)
			if err := ValidateLogo(customLogo(format.mime, atLimit)); err != nil {
				t.Fatalf("256 KiB custom logo rejected: %v", err)
			}
		})
	}
	readJSON, err := json.Marshal((Upstream{}).Read())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readJSON), `"logo":{"kind":"default"}`) {
		t.Fatalf("zero upstream read did not normalize logo: %s", readJSON)
	}
}

func TestLogoValidationRejectsInvalidShapesWithoutLeakingData(t *testing.T) {
	tooLarge := bytes.Repeat([]byte{0x11}, 256<<10+1)
	copy(tooLarge, []byte("\x89PNG\r\n\x1a\n"))
	customWithVendor := customLogo("image/png", []byte("\x89PNG\r\n\x1a\n"))
	customWithVendor.Vendor = "openai"
	tests := []struct {
		name string
		logo Logo
	}{
		{"unknown kind", Logo{Kind: "other"}},
		{"default vendor", Logo{Kind: LogoDefault, Vendor: "openai"}},
		{"default data", Logo{Kind: LogoDefault, Data: "secret-data"}},
		{"default mime", Logo{Kind: LogoDefault, MIME: "image/png"}},
		{"builtin missing vendor", Logo{Kind: LogoBuiltin}},
		{"builtin unknown vendor", Logo{Kind: LogoBuiltin, Vendor: "unknown"}},
		{"builtin data", Logo{Kind: LogoBuiltin, Vendor: "openai", Data: "secret-data"}},
		{"builtin mime", Logo{Kind: LogoBuiltin, Vendor: "openai", MIME: "image/png"}},
		{"custom vendor", customWithVendor},
		{"custom missing data", Logo{Kind: LogoCustom, MIME: "image/png"}},
		{"custom missing mime", Logo{Kind: LogoCustom, Data: "secret-data"}},
		{"custom mime", Logo{Kind: LogoCustom, Data: "secret-data", MIME: "image/gif"}},
		{"invalid base64", Logo{Kind: LogoCustom, Data: "not-base64-secret!", MIME: "image/png"}},
		{"noncanonical base64", Logo{Kind: LogoCustom, Data: "Zh==", MIME: "image/jpeg"}},
		{"data URL", Logo{Kind: LogoCustom, Data: "data:image/png;base64,secret", MIME: "image/png"}},
		{"too large", customLogo("image/png", tooLarge)},
		{"PNG magic", customLogo("image/png", []byte("not a PNG secret"))},
		{"JPEG magic", customLogo("image/jpeg", []byte("not a JPEG secret"))},
		{"WebP magic", customLogo("image/webp", []byte("RIFF\x00\x00\x00\x00AVI "))},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateLogo(test.logo)
			got := apperr.From(err)
			if got.Code != apperr.InvalidRequest || got.Field != "logo" {
				t.Fatalf("logo error = %+v", got)
			}
			if test.logo.Data != "" && strings.Contains(got.Message, test.logo.Data) {
				t.Fatalf("logo error leaked data: %+v", got)
			}
		})
	}
}

func TestPolicyJSONNormalizationAndSinglePolicyRoute(t *testing.T) {
	input := PolicyInput{Name: "  primary  ", Mode: OrderFailover,
		Config: &StrategyConfig{MaxAttempts: 1}, Upstreams: nil}.Normalized()
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"upstreams":[]`) || !strings.Contains(string(raw), `"retry_on":[]`) ||
		!strings.Contains(string(raw), `"name":"primary"`) {
		t.Fatalf("normalized policy JSON = %s", raw)
	}

	route := Route{Downstream: Downstream{ID: "downstream", Name: "public", PolicyID: "policy"},
		Policy: RoutePolicy{Policy: Policy{ID: "policy", Mode: OrderFailover}, Upstreams: []RouteUpstream{}}}
	raw, err = json.Marshal(route)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"groups"`) || strings.Contains(string(raw), `"group_id"`) ||
		!strings.Contains(string(raw), `"policy_id":"policy"`) || !strings.Contains(string(raw), `"policy":{`) {
		t.Fatalf("single-policy route JSON = %s", raw)
	}
	runtimeJSON, err := json.Marshal(RuntimeView{PolicyIDs: []string{}, PolicyNames: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(runtimeJSON), "group_") || !strings.Contains(string(runtimeJSON), `"policy_ids":[]`) {
		t.Fatalf("runtime policy attribution JSON = %s", runtimeJSON)
	}
}

func TestSelectionOrdersWeightsAndConfigAssociations(t *testing.T) {
	orders := []SelectionOrder{OrderFailover, OrderRoundRobin, OrderRandom, OrderWeightedRandom,
		OrderWeightedRoundRobin, OrderLeastInflight, OrderAdaptive, OrderQuotaAware, OrderCostFirst,
		OrderSessionAffinity, OrderRuleBased, OrderStickyFailover}
	for _, order := range orders {
		t.Run(string(order), func(t *testing.T) {
			input := validPolicyInput()
			input.Mode = order
			input.Config = &StrategyConfig{MaxAttempts: 1}
			input.Upstreams[0].Weight = 10000
			if err := ValidatePolicyInput(input); err != nil {
				t.Fatalf("valid order rejected: %v", err)
			}
		})
	}

	legacy := validPolicyInput()
	legacy.Upstreams[0].Weight = 0
	normalized := legacy.Normalized()
	if normalized.Upstreams[0].Weight != 1 || legacy.Upstreams[0].Weight != 0 {
		t.Fatalf("legacy weight normalization = %+v, original = %+v", normalized.Upstreams, legacy.Upstreams)
	}
	for _, weight := range []int{-1, 10001} {
		input := validPolicyInput()
		input.Upstreams[0].Weight = weight
		requirePolicyField(t, ValidatePolicyInput(input), "upstreams[0].weight")
	}

	configs := []struct {
		name   string
		order  SelectionOrder
		field  string
		assign func(*StrategyConfig)
	}{
		{"adaptive", OrderAdaptive, "config.adaptive", func(config *StrategyConfig) { config.Adaptive = &selection.AdaptiveConfig{} }},
		{"affinity", OrderSessionAffinity, "config.affinity", func(config *StrategyConfig) { config.Affinity = &selection.AffinityConfig{} }},
		{"cost", OrderCostFirst, "config.cost", func(config *StrategyConfig) { config.Cost = &selection.CostConfig{} }},
		{"rule", OrderRuleBased, "config.rule", func(config *StrategyConfig) { config.Rule = &selection.RuleConfig{} }},
	}
	for _, config := range configs {
		t.Run(config.name+" accepted", func(t *testing.T) {
			input := validPolicyInput()
			input.Mode = config.order
			input.Config = &StrategyConfig{MaxAttempts: 1}
			config.assign(input.Config)
			if err := ValidatePolicyInput(input); err != nil {
				t.Fatalf("associated config rejected: %v", err)
			}
		})
		t.Run(config.name+" rejected elsewhere", func(t *testing.T) {
			input := validPolicyInput()
			input.Mode = OrderFailover
			input.Config = &StrategyConfig{MaxAttempts: 1}
			config.assign(input.Config)
			requirePolicyField(t, ValidatePolicyInput(input), config.field)
		})
	}
}

func TestFallbackStrategyConfigAssociations(t *testing.T) {
	adaptive := func() *selection.AdaptiveConfig {
		return &selection.AdaptiveConfig{MinSamples: 2, ExploreEvery: 4, DefaultOutputTokens: 128}
	}
	cost := func() *selection.CostConfig {
		return &selection.CostConfig{Currency: "USD", DefaultOutputTokens: 256, DefaultCacheReadTokens: 64}
	}
	tests := []struct {
		name   string
		mode   SelectionOrder
		config *StrategyConfig
	}{
		{"session adaptive", OrderSessionAffinity, &StrategyConfig{MaxAttempts: 1,
			Adaptive: adaptive(), Affinity: &selection.AffinityConfig{Fallback: selection.OrderAdaptive}}},
		{"session cost", OrderSessionAffinity, &StrategyConfig{MaxAttempts: 1,
			Cost: cost(), Affinity: &selection.AffinityConfig{Fallback: selection.OrderCostFirst}}},
		{"rule adaptive", OrderRuleBased, &StrategyConfig{MaxAttempts: 1,
			Adaptive: adaptive(), Rule: &selection.RuleConfig{Unmatched: "all", FallbackOrder: selection.OrderAdaptive}}},
		{"rule cost", OrderRuleBased, &StrategyConfig{MaxAttempts: 1,
			Cost: cost(), Rule: &selection.RuleConfig{Unmatched: "all", FallbackOrder: selection.OrderCostFirst}}},
		{"rule session nested adaptive", OrderRuleBased, &StrategyConfig{MaxAttempts: 1,
			Adaptive: adaptive(), Affinity: &selection.AffinityConfig{Fallback: selection.OrderAdaptive},
			Rule: &selection.RuleConfig{Unmatched: "all", FallbackOrder: selection.OrderSessionAffinity}}},
		{"rule session nested cost", OrderRuleBased, &StrategyConfig{MaxAttempts: 1,
			Cost: cost(), Affinity: &selection.AffinityConfig{Fallback: selection.OrderCostFirst},
			Rule: &selection.RuleConfig{Unmatched: "all", FallbackOrder: selection.OrderSessionAffinity}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input := validPolicyInput()
			input.Mode = test.mode
			input.Config = test.config
			if err := ValidatePolicyInput(input.Normalized()); err != nil {
				t.Fatalf("fallback config rejected: %v", err)
			}
		})
	}

	unrelated := []struct {
		name   string
		mode   SelectionOrder
		config *StrategyConfig
		field  string
	}{
		{"unused session adaptive", OrderSessionAffinity, &StrategyConfig{MaxAttempts: 1,
			Adaptive: adaptive(), Affinity: &selection.AffinityConfig{Fallback: selection.OrderRoundRobin}}, "config.adaptive"},
		{"unused rule affinity", OrderRuleBased, &StrategyConfig{MaxAttempts: 1,
			Affinity: &selection.AffinityConfig{}, Rule: &selection.RuleConfig{FallbackOrder: selection.OrderFailover}}, "config.affinity"},
		{"unused nested cost", OrderRuleBased, &StrategyConfig{MaxAttempts: 1,
			Cost: cost(), Affinity: &selection.AffinityConfig{Fallback: selection.OrderFailover},
			Rule: &selection.RuleConfig{Unmatched: "all", FallbackOrder: selection.OrderSessionAffinity}}, "config.cost"},
		{"reject rule adaptive", OrderRuleBased, &StrategyConfig{MaxAttempts: 1,
			Adaptive: adaptive(), Rule: &selection.RuleConfig{Unmatched: "reject", FallbackOrder: selection.OrderAdaptive}}, "config.adaptive"},
		{"reject nested affinity", OrderRuleBased, &StrategyConfig{MaxAttempts: 1,
			Cost: cost(), Affinity: &selection.AffinityConfig{Fallback: selection.OrderCostFirst},
			Rule: &selection.RuleConfig{Unmatched: "reject", FallbackOrder: selection.OrderSessionAffinity}}, "config.affinity"},
	}
	for _, test := range unrelated {
		t.Run(test.name, func(t *testing.T) {
			input := validPolicyInput()
			input.Mode = test.mode
			input.Config = test.config
			requirePolicyField(t, ValidatePolicyInput(input.Normalized()), test.field)
		})
	}
}

func TestRejectsInvalidStrategyConfigAtWriteBoundary(t *testing.T) {
	tests := []struct {
		name   string
		order  SelectionOrder
		field  string
		assign func(*StrategyConfig)
	}{
		{"adaptive", OrderAdaptive, "config.adaptive", func(config *StrategyConfig) {
			config.Adaptive = &selection.AdaptiveConfig{MinSamples: -1, ExploreEvery: 1, DefaultOutputTokens: 1}
		}},
		{"affinity recursion", OrderSessionAffinity, "config.affinity", func(config *StrategyConfig) {
			config.Affinity = &selection.AffinityConfig{Fallback: string(OrderRuleBased)}
		}},
		{"cost output", OrderCostFirst, "config.cost", func(config *StrategyConfig) {
			config.Cost = &selection.CostConfig{DefaultOutputTokens: -1}
		}},
		{"cost cache read", OrderCostFirst, "config.cost", func(config *StrategyConfig) {
			config.Cost = &selection.CostConfig{DefaultCacheReadTokens: -1}
		}},
		{"rule regex", OrderRuleBased, "config.rule", func(config *StrategyConfig) {
			config.Rule = &selection.RuleConfig{Rules: []selection.Rule{{Name: "bad-regex", When: []selection.Condition{{Source: "text", Op: "regex", Value: "["}}}}}
		}},
		{"rule unmatched", OrderRuleBased, "config.rule", func(config *StrategyConfig) {
			config.Rule = &selection.RuleConfig{Unmatched: "fallback"}
		}},
		{"sensitive header", OrderRuleBased, "config.rule", func(config *StrategyConfig) {
			config.Rule = &selection.RuleConfig{Rules: []selection.Rule{{Name: "secret", When: []selection.Condition{{Source: "header", Key: "Authorization", Op: "exists"}}}}}
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input := validPolicyInput()
			input.Mode = test.order
			input.Config = &StrategyConfig{MaxAttempts: 1}
			test.assign(input.Config)
			requirePolicyField(t, ValidatePolicyInput(input.Normalized()), test.field)
		})
	}
}

func TestConfigAndRoutingReadDeepCopies(t *testing.T) {
	config := &StrategyConfig{MaxAttempts: 1, Rule: &selection.RuleConfig{
		Rules: []selection.Rule{{Where: selection.RuleWhere{Tags: map[string]string{"quality_tier": "declared"}}}},
	}}
	detail := PolicyDetail{Policy: Policy{Mode: OrderRuleBased, Config: config}}
	read := detail.Read()
	read.Config.Rule.Rules[0].Where.Tags["quality_tier"] = "changed"
	if config.Rule.Rules[0].Where.Tags["quality_tier"] != "declared" {
		t.Fatal("PolicyDetail.Read aliased rule configuration")
	}

	routing := UpstreamRouting{Region: "  cn-north  ", Compliance: []string{" gdpr ", "", "gdpr", "pii"},
		Capabilities: []string{"tools", "tools", " "}, Tags: map[string]string{"quality_tier": "gold"},
		Pricing: selection.Pricing{Currency: "USD", InputMicrosPerMillion: 25},
		Quota:   selection.Quota{RequestsPerMinute: 0}}
	normalized, err := NormalizeUpstreamRouting(routing)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(normalized.Compliance, []string{"gdpr", "pii"}) ||
		!reflect.DeepEqual(normalized.Capabilities, []string{"tools"}) || normalized.Region != routing.Region {
		t.Fatalf("normalized routing = %+v", normalized)
	}
	normalized.Tags["quality_tier"] = "silver"
	if routing.Tags["quality_tier"] != "gold" {
		t.Fatal("normalization aliased routing tags")
	}
	upstream := Upstream{Routing: routing}
	readUpstream := upstream.Read()
	readUpstream.Routing.Tags["quality_tier"] = "bronze"
	if upstream.Routing.Tags["quality_tier"] != "gold" {
		t.Fatal("Upstream.Read aliased routing tags")
	}
}

func TestRoutingValidationRejectsNegativeLimitsAndAcceptsUnknownOrUnlimitedZero(t *testing.T) {
	if err := ValidateUpstreamRouting(UpstreamRouting{}); err != nil {
		t.Fatalf("zero routing rejected: %v", err)
	}
	if err := ValidateUpstreamRouting(UpstreamRouting{Quota: selection.Quota{RequestsPerMinute: -1}}); err == nil {
		t.Fatal("negative quota accepted")
	} else {
		requirePolicyField(t, err, "routing")
	}
	var routing UpstreamRouting
	if err := json.Unmarshal([]byte(`{"pricing":{"input_micros_per_million":-1}}`), &routing); err == nil {
		t.Fatal("negative pricing decoded into unsigned pricing")
	}
}
