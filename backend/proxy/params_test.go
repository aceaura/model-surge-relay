package proxy

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/capability"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/protocol"
)

func TestApplyParamsEmptyConfigurationReturnsOriginalBytes(t *testing.T) {
	raw := []byte("{ \n  \"model\" : \"native\", \"integer\" : 9007199254740993 }")
	got, err := ApplyParams(raw, nil, map[string]any{}, []string{})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, raw) {
		t.Fatalf("empty parameters changed body: %q", got)
	}
}

func TestApplyParamsDefaultsOverridesThenNestedStrip(t *testing.T) {
	raw := []byte(`{"model":"native","temperature":0.25,"nullable":null,"nested":{"remove":1,"keep":2},"obsolete":{"value":3},"integer":9007199254740993}`)
	defaults := map[string]any{
		"temperature": 0.9,
		"max_tokens":  100,
		"nullable":    "default must not replace null",
		"added":       "default",
		"obsolete":    map[string]any{"default": true},
		"model":       "default must not replace rewritten model",
	}
	overrides := map[string]any{
		"temperature": 0.75,
		"nested":      map[string]any{"remove": 4, "keep": 5, "override": 6},
		"added":       "override",
	}
	got, err := ApplyParams(raw, defaults, overrides, []string{"nested.remove", "obsolete.value", "max_tokens"})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"added":"override","integer":9007199254740993,"model":"native","nested":{"keep":5,"override":6},"nullable":null,"obsolete":{"default":true},"temperature":0.75}`
	if string(got) != want {
		t.Fatalf("transformed body = %s, want %s", got, want)
	}
}

func TestApplyParamsStripMissingAndNonObjectPathsAreNoops(t *testing.T) {
	got, err := ApplyParams([]byte(`{"model":"native","array":[{"secret":1}],"metadata":{"secret":2,"keep":3}}`),
		nil, nil, []string{"missing.path", "array.secret", "metadata.secret", "model"})
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	decoder := json.NewDecoder(bytes.NewReader(got))
	decoder.UseNumber()
	if err := decoder.Decode(&body); err != nil {
		t.Fatal(err)
	}
	if _, exists := body["model"]; exists {
		t.Fatal("root strip did not delete model")
	}
	metadata := body["metadata"].(map[string]any)
	if _, exists := metadata["secret"]; exists || metadata["keep"] != json.Number("3") {
		t.Fatalf("nested strip result = %#v", metadata)
	}
	if !strings.Contains(string(got), `"array":[{"secret":1}]`) {
		t.Fatalf("strip unexpectedly traversed an array: %s", got)
	}
}

func TestApplyParamsStripPrunesOnlyEmptiedParents(t *testing.T) {
	got, err := ApplyParams(
		[]byte(`{"obsolete":{"value":3},"nested":{"empty":{}},"keep":{"value":1}}`),
		nil,
		nil,
		[]string{"obsolete.value", "nested.empty.missing", "keep.missing"},
	)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"keep":{"value":1},"nested":{"empty":{}}}`
	if string(got) != want {
		t.Fatalf("strip empty-parent cleanup = %s, want %s", got, want)
	}
}

func TestApplyParamsRejectsInvalidStripPaths(t *testing.T) {
	for _, path := range []string{"", ".", ".nested", "nested.", "nested..value"} {
		t.Run(path, func(t *testing.T) {
			if _, err := ApplyParams([]byte(`{"model":"native"}`), nil, nil, []string{path}); err == nil {
				t.Fatalf("invalid strip path %q accepted", path)
			}
		})
	}
}

func decodeUpstreamBody(t *testing.T, raw []byte, upstream domain.Upstream) map[string]any {
	t.Helper()
	raw, err := ApplyUpstreamBody(raw, upstream)
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var body map[string]any
	if err := decoder.Decode(&body); err != nil {
		t.Fatal(err)
	}
	return body
}

func TestApplyUpstreamBodyDefaultsEffortOverridesStripPriority(t *testing.T) {
	upstream := domain.Upstream{
		Protocol: domain.OpenAIChat, EffortEnabled: true,
		EffortIn: "openai_chat", EffortFormat: "anthropic_effort",
		Efforts: []domain.EffortEntry{{Name: "low", Value: "medium"}, {Name: "high", Value: "max"}},
		Defaults: map[string]any{
			"reasoning_effort": "high",
			"nested":           map[string]any{"default": true, "request": "default"},
		},
		Overrides: map[string]any{
			"reasoning_level": 2,
			"output_config":   map[string]any{"effort": "max", "remove": true},
			"nested":          map[string]any{"override": true},
			"array":           []any{"replacement"},
		},
		Strip: []string{"output_config.remove"},
	}
	body := decodeUpstreamBody(t, []byte(`{
		"reasoning_effort":"low", "reasoning_level":"2",
		"nested":{"request":"kept"}, "array":["original"]
	}`), upstream)
	if _, exists := body["reasoning_level"]; exists {
		t.Fatal("reasoning_level leaked upstream")
	}
	if _, exists := body["reasoning_effort"]; exists {
		t.Fatalf("old effort shape survived StripAll: %v", body)
	}
	output := body["output_config"].(map[string]any)
	if output["effort"] != "max" || len(output) != 1 {
		t.Fatalf("effort/overrides/strip priority = %v", output)
	}
	nested := body["nested"].(map[string]any)
	if nested["default"] != true || nested["request"] != "kept" || nested["override"] != true {
		t.Fatalf("recursive defaults/overrides = %v", nested)
	}
	if got := body["array"].([]any); len(got) != 1 || got[0] != "replacement" {
		t.Fatalf("array was not replaced as a whole: %v", got)
	}
}

func TestApplyUpstreamBodyLevelIndexStrictMapping(t *testing.T) {
	upstream := domain.Upstream{
		Protocol: domain.OpenAIChat, EffortEnabled: true, EffortFormat: "openai_chat",
		Efforts: []domain.EffortEntry{{Name: "low", Value: "medium"}, {Name: "high", Value: "max"}},
	}
	body := decodeUpstreamBody(t, []byte(`{"reasoning_level":99}`), upstream)
	if _, exists := body["reasoning_effort"]; exists {
		t.Fatalf("out-of-range level must not be clamped to another effort: %v", body)
	}
	if _, exists := body["reasoning_level"]; exists {
		t.Fatal("reasoning_level leaked after conversion")
	}
	body = decodeUpstreamBody(t, []byte(`{"reasoning_level":1}`), upstream)
	if body["reasoning_effort"] != "medium" {
		t.Fatalf("level index 1 = %v, want medium", body)
	}

	body = decodeUpstreamBody(t, []byte(`{"reasoning_name":"low"}`), upstream)
	if body["reasoning_effort"] != "medium" {
		t.Fatalf("name-based effort = %v, want medium", body)
	}
	if _, exists := body["reasoning_name"]; exists {
		t.Fatal("reasoning_name leaked after conversion")
	}

	upstream.EffortIn = "openai_chat"
	body = decodeUpstreamBody(t, []byte(`{"reasoning_effort":"xhigh","reasoning_level":1}`), upstream)
	if body["reasoning_effort"] != "medium" {
		t.Fatalf("level_index extension did not take precedence: %v", body)
	}
	body = decodeUpstreamBody(t, []byte(`{"reasoning_effort":"high","reasoning_name":"low"}`), upstream)
	if body["reasoning_effort"] != "medium" {
		t.Fatalf("chat name must override native/default effort: %v", body)
	}
}

func TestApplyUpstreamBodyDisabledPassesNativeEffortButConsumesLevel(t *testing.T) {
	upstream := domain.Upstream{
		Protocol: domain.OpenAIChat, EffortEnabled: false, EffortFormat: "openai_responses",
		Efforts: []domain.EffortEntry{{Name: "low", Value: "high"}},
	}
	passthrough := decodeUpstreamBody(t, []byte(`{"reasoning_effort":"low","reasoning":{"effort":"medium","summary":"auto"}}`), upstream)
	if passthrough["reasoning_effort"] != "low" || passthrough["reasoning"].(map[string]any)["effort"] != "medium" {
		t.Fatalf("native fields changed while conversion disabled: %v", passthrough)
	}
	raw := []byte(`{"reasoning_effort":"low","reasoning":{"effort":"medium","summary":"auto"},"reasoning_level":1,"reasoning_name":"low"}`)
	body := decodeUpstreamBody(t, raw, upstream)
	if body["reasoning"].(map[string]any)["effort"] != "high" || body["reasoning"].(map[string]any)["summary"] != "auto" {
		t.Fatalf("extension should write mapped value and preserve sibling keys: %v", body)
	}
	if _, exists := body["reasoning_effort"]; exists {
		t.Fatalf("old effort shape survived StripAll: %v", body)
	}
	if _, exists := body["reasoning_level"]; exists {
		t.Fatal("disabled conversion leaked reasoning_level")
	}
	if _, exists := body["reasoning_name"]; exists {
		t.Fatal("disabled conversion leaked reasoning_name")
	}

	unchanged := []byte("{ \n \"model\" : \"native\", \"integer\" : 9007199254740993 }")
	got, err := ApplyUpstreamBody(unchanged, domain.Upstream{})
	if err != nil || !bytes.Equal(got, unchanged) {
		t.Fatalf("zero configuration changed body: %q, %v", got, err)
	}
}

func TestApplyUpstreamBodyBudgetReadWriteAndMaxTokensClamp(t *testing.T) {
	upstream := domain.Upstream{
		Protocol: domain.Anthropic, EffortEnabled: true,
		EffortIn: "anthropic_budget", EffortFormat: "anthropic_budget",
		Efforts: []domain.EffortEntry{{Name: "1024", Value: "2048"}, {Name: "4000", Value: "12000"}},
	}
	body := decodeUpstreamBody(t, []byte(`{
		"max_tokens":8000,
		"thinking":{"type":"enabled","budget_tokens":5000,"display":"summarized"}
	}`), upstream)
	thinking := body["thinking"].(map[string]any)
	if thinking["type"] != "enabled" || thinking["budget_tokens"] != json.Number("7999") || thinking["display"] != "summarized" {
		t.Fatalf("budget conversion/clamp = %v", thinking)
	}
}

func TestApplyUpstreamBodyNativeProtocolsAndOutputDialects(t *testing.T) {
	tests := []struct {
		name     string
		protocol domain.Protocol
		format   string
		value    string
		assert   func(*testing.T, map[string]any)
	}{
		{name: "chat", protocol: domain.OpenAIChat, value: "high", assert: func(t *testing.T, body map[string]any) {
			if body["reasoning_effort"] != "high" {
				t.Fatalf("chat body = %v", body)
			}
		}},
		{name: "responses", protocol: domain.OpenAIResponses, value: "high", assert: func(t *testing.T, body map[string]any) {
			if body["reasoning"].(map[string]any)["effort"] != "high" {
				t.Fatalf("responses body = %v", body)
			}
		}},
		{name: "anthropic", protocol: domain.Anthropic, value: "high", assert: func(t *testing.T, body map[string]any) {
			if body["output_config"].(map[string]any)["effort"] != "high" {
				t.Fatalf("anthropic body = %v", body)
			}
		}},
		{name: "gemini level dialect", protocol: domain.OpenAIChat, format: "gemini_level", value: "high", assert: func(t *testing.T, body map[string]any) {
			generation := body["generationConfig"].(map[string]any)
			if generation["thinkingConfig"].(map[string]any)["thinkingLevel"] != "HIGH" {
				t.Fatalf("gemini dialect body = %v", body)
			}
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			upstream := domain.Upstream{Protocol: test.protocol, EffortEnabled: true, EffortFormat: test.format,
				Efforts: []domain.EffortEntry{{Name: "high", Value: test.value}}}
			body := decodeUpstreamBody(t, []byte(`{"reasoning_level":1}`), upstream)
			test.assert(t, body)
		})
	}
}

func TestParamsThinWrapperMatchesCapabilityPipeline(t *testing.T) {
	raw := []byte(`{"model":"m","big":9007199254740993,"nested":{"keep":1,"drop":2}}`)
	defaults := map[string]any{
		"big_default": json.Number("9007199254740993"),
		"nested":      map[string]any{"from_default": json.Number("10000000000000001")},
	}
	overrides := map[string]any{
		"override_num": json.Number("9007199254740995"),
		"nested":       map[string]any{"drop": 3},
	}
	strip := []string{"nested.keep"}
	u := domain.Upstream{
		Protocol: domain.OpenAIChat, Defaults: defaults, Overrides: overrides, Strip: strip,
	}

	defaultsBefore := capability.CloneValue(defaults)
	overridesBefore := capability.CloneValue(overrides)

	parsed, err := decodeBody(raw)
	if err != nil {
		t.Fatal(err)
	}
	pipelineOut, err := capability.ApplyBodyPipeline(parsed, defaults, overrides, strip, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantParams, err := json.Marshal(pipelineOut)
	if err != nil {
		t.Fatal(err)
	}
	gotParams, err := ApplyParams(raw, defaults, overrides, strip)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotParams) != string(wantParams) {
		t.Fatalf("ApplyParams = %s, want %s", gotParams, wantParams)
	}
	if !strings.Contains(string(gotParams), "9007199254740993") ||
		!strings.Contains(string(gotParams), "10000000000000001") ||
		!strings.Contains(string(gotParams), "9007199254740995") {
		t.Fatalf("large json.Number values lost precision: %s", gotParams)
	}

	pipelineUpstream, err := capability.ApplyBodyPipeline(parsed, defaults, overrides, strip, &u)
	if err != nil {
		t.Fatal(err)
	}
	wantUpstream, err := json.Marshal(pipelineUpstream)
	if err != nil {
		t.Fatal(err)
	}
	gotUpstream, err := ApplyUpstreamBody(raw, u)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotUpstream) != string(wantUpstream) {
		t.Fatalf("ApplyUpstreamBody = %s, want %s", gotUpstream, wantUpstream)
	}
	if !reflect.DeepEqual(defaults, defaultsBefore) || !reflect.DeepEqual(overrides, overridesBefore) {
		t.Fatal("params maps were mutated")
	}

	// Strip path validation precedence is preserved even for invalid JSON.
	if _, err := ApplyParams([]byte("not-json"), nil, nil, []string{"a..b"}); err == nil ||
		err.Error() != "strip path segments must not be empty" {
		t.Fatalf("strip validation error = %v", err)
	}
	// decodeBody single-JSON and object checks stay intact.
	for _, invalid := range [][]byte{[]byte(`{"a":1} {"b":2}`), []byte(`[1,2]`), []byte(`null`)} {
		if _, err := decodeBody(invalid); err == nil {
			t.Fatalf("decodeBody accepted %s", invalid)
		}
	}
}

func TestPlanForBodyPreflightMatchesApplyUpstreamBodyForwarding(t *testing.T) {
	levels := []string{"low", "medium", "high", "max"}
	base := domain.Upstream{
		Protocol: domain.OpenAIChat, EffortEnabled: false, EffortFormat: "openai_chat",
		Capabilities: domain.Capabilities{Reasoning: domain.ReasoningCapabilities{
			Support: domain.TriSupported, LevelsKnown: true, Levels: levels,
		}},
	}

	cases := []struct {
		name     string
		mutate   func(*domain.Upstream)
		raw      string
		wantPlan capability.Status
	}{
		{
			name: "overrides inject unsupported effort",
			mutate: func(u *domain.Upstream) {
				u.Overrides = map[string]any{"reasoning_effort": "ultra-unsupported"}
			},
			raw: `{"model":"m"}`, wantPlan: capability.StatusUnsupported,
		},
		{
			name: "overrides lower default effort to supported",
			mutate: func(u *domain.Upstream) {
				u.Defaults = map[string]any{"reasoning_effort": "high"}
				u.Overrides = map[string]any{"reasoning_effort": "low"}
			},
			raw: `{"model":"m"}`, wantPlan: capability.StatusOK,
		},
		{
			name: "strip removes unsupported native effort",
			mutate: func(u *domain.Upstream) {
				u.Strip = []string{"reasoning_effort"}
			},
			raw: `{"model":"m","reasoning_effort":"ultra-unsupported"}`, wantPlan: capability.StatusOK,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u := base
			tc.mutate(&u)
			rawBytes := []byte(tc.raw)
			rawBody, err := decodeBody(rawBytes)
			if err != nil {
				t.Fatal(err)
			}
			req, err := protocol.ExtractRequirements(u.Protocol, rawBody)
			if err != nil {
				t.Fatal(err)
			}
			plan := capability.PlanForBody(u, u.Protocol, req, rawBody)
			if plan.Status != tc.wantPlan {
				t.Fatalf("PlanForBody status = %q (%q), want %q", plan.Status, plan.Dimension, tc.wantPlan)
			}

			forwardedRaw, err := ApplyUpstreamBody(rawBytes, u)
			if err != nil {
				t.Fatal(err)
			}
			forwardedBody, err := decodeBody(forwardedRaw)
			if err != nil {
				t.Fatal(err)
			}
			forwardedReq, err := protocol.ExtractRequirements(u.Protocol, forwardedBody)
			if err != nil {
				t.Fatal(err)
			}
			if got := capability.Plan(u, forwardedReq, forwardedBody); got.Status != plan.Status {
				t.Fatalf("forwarded body plan status = %q, preflight status = %q (forwarded=%s)",
					got.Status, plan.Status, forwardedRaw)
			}
		})
	}
}
