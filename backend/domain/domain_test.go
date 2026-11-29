package domain

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/apperr"
)

func validPolicyInput() PolicyInput {
	return PolicyInput{Name: "primary", Enabled: true, Mode: StrategyFailover,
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

func TestValidatePolicyInputModesMembersAndCustomBoundaries(t *testing.T) {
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
		{"failover hidden custom", func(input *PolicyInput) { input.Custom = &CustomStrategy{} }, "custom"},
		{"round robin hidden custom", func(input *PolicyInput) {
			input.Mode = StrategyRoundRobin
			input.Custom = &CustomStrategy{}
		}, "custom"},
		{"custom required", func(input *PolicyInput) { input.Mode = StrategyCustom }, "custom"},
		{"custom order", func(input *PolicyInput) {
			input.Mode = StrategyCustom
			input.Custom = &CustomStrategy{Order: "random", MaxAttempts: 1}
		}, "custom.order"},
		{"attempts zero", func(input *PolicyInput) {
			input.Mode = StrategyCustom
			input.Custom = &CustomStrategy{Order: OrderFailover}
		}, "custom.max_attempts"},
		{"attempts high", func(input *PolicyInput) {
			input.Mode = StrategyCustom
			input.Custom = &CustomStrategy{Order: OrderFailover, MaxAttempts: 33, RetryOn: DefaultRetryConditions()}
		}, "custom.max_attempts"},
		{"multi attempt needs conditions", func(input *PolicyInput) {
			input.Mode = StrategyCustom
			input.Custom = &CustomStrategy{Order: OrderRoundRobin, MaxAttempts: 2}
		}, "custom.retry_on"},
		{"unknown condition", func(input *PolicyInput) {
			input.Mode = StrategyCustom
			input.Custom = &CustomStrategy{Order: OrderFailover, MaxAttempts: 1, RetryOn: []RetryCondition{"status_400"}}
		}, "custom.retry_on"},
		{"duplicate condition", func(input *PolicyInput) {
			input.Mode = StrategyCustom
			input.Custom = &CustomStrategy{Order: OrderFailover, MaxAttempts: 2,
				RetryOn: []RetryCondition{RetryTransport, RetryTransport}}
		}, "custom.retry_on"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input := validPolicyInput()
			test.mutate(&input)
			requirePolicyField(t, ValidatePolicyInput(input), test.field)
		})
	}

	valid := []PolicyInput{
		{Name: "disabled-empty", Enabled: false, Mode: StrategyFailover},
		validPolicyInput(),
		{Name: "round-robin", Enabled: true, Mode: StrategyRoundRobin,
			Upstreams: []PolicyUpstreamBindingInput{{UpstreamID: "one"}}},
		{Name: "single-attempt", Enabled: true, Mode: StrategyCustom,
			Custom:    &CustomStrategy{Order: OrderFailover, MaxAttempts: 1, RetryOn: []RetryCondition{}},
			Upstreams: []PolicyUpstreamBindingInput{{UpstreamID: "one"}}},
		{Name: "all-conditions", Enabled: true, Mode: StrategyCustom,
			Custom:    &CustomStrategy{Order: OrderRoundRobin, MaxAttempts: 32, RetryOn: DefaultRetryConditions()},
			Upstreams: []PolicyUpstreamBindingInput{{UpstreamID: "one"}}},
	}
	for _, input := range valid {
		if err := ValidatePolicyInput(input); err != nil {
			t.Errorf("valid policy %q rejected: %v", input.Name, err)
		}
	}
}

func TestEffectiveStrategyDefaultsAndCustomIsolation(t *testing.T) {
	fixed := Policy{Mode: StrategyFailover}.EffectiveStrategy()
	if fixed.Order != OrderFailover || fixed.MaxAttempts != 0 || !reflect.DeepEqual(fixed.RetryOn, DefaultRetryConditions()) {
		t.Fatalf("fixed failover = %+v", fixed)
	}
	roundRobin := Policy{Mode: StrategyRoundRobin}.EffectiveStrategy()
	if roundRobin.Order != OrderRoundRobin || roundRobin.MaxAttempts != 0 || !reflect.DeepEqual(roundRobin.RetryOn, DefaultRetryConditions()) {
		t.Fatalf("fixed round robin = %+v", roundRobin)
	}
	fixed.RetryOn[0] = RetryStatus401
	if DefaultRetryConditions()[0] != RetryTransport {
		t.Fatal("default retry conditions share mutable storage")
	}
	policy := Policy{Mode: StrategyCustom, Custom: &CustomStrategy{Order: OrderRoundRobin, MaxAttempts: 3,
		RetryOn: []RetryCondition{RetryTransport, RetryStatus5xx}}}
	effective := policy.EffectiveStrategy()
	if effective.Order != OrderRoundRobin || effective.MaxAttempts != 3 || !reflect.DeepEqual(effective.RetryOn, policy.Custom.RetryOn) {
		t.Fatalf("custom effective strategy = %+v", effective)
	}
	effective.RetryOn[0] = RetryStatus429
	if policy.Custom.RetryOn[0] != RetryTransport {
		t.Fatal("effective custom strategy aliases policy retry conditions")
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
	input := PolicyInput{Name: "  primary  ", Mode: StrategyCustom,
		Custom: &CustomStrategy{Order: OrderFailover, MaxAttempts: 1}, Upstreams: nil}.Normalized()
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"upstreams":[]`) || !strings.Contains(string(raw), `"retry_on":[]`) ||
		!strings.Contains(string(raw), `"name":"primary"`) {
		t.Fatalf("normalized policy JSON = %s", raw)
	}

	route := Route{Downstream: Downstream{ID: "downstream", Name: "public", PolicyID: "policy"},
		Policy: RoutePolicy{Policy: Policy{ID: "policy", Mode: StrategyFailover}, Upstreams: []RouteUpstream{}}}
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
