package proxy

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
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
	want := `{"added":"override","integer":9007199254740993,"model":"native","nested":{"keep":5,"override":6},"nullable":null,"obsolete":{},"temperature":0.75}`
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

func TestApplyParamsRejectsInvalidStripPaths(t *testing.T) {
	for _, path := range []string{"", ".", ".nested", "nested.", "nested..value"} {
		t.Run(path, func(t *testing.T) {
			if _, err := ApplyParams([]byte(`{"model":"native"}`), nil, nil, []string{path}); err == nil {
				t.Fatalf("invalid strip path %q accepted", path)
			}
		})
	}
}
