package capability

import (
	"reflect"
	"testing"
)

func TestMergeDefaultsSemanticsAndIsolation(t *testing.T) {
	body := map[string]any{
		"keep":    "request",
		"nullKey": nil,
		"scalar":  1.0,
		"arr":     []any{"a"},
		"nested":  map[string]any{"present": "req", "nullChild": nil},
	}
	defaults := map[string]any{
		"keep":    "default",
		"nullKey": "should-not-overwrite-null",
		"scalar":  map[string]any{"x": 1.0},
		"arr":     []any{"b", "c"},
		"added":   map[string]any{"deep": []any{map[string]any{"k": "v"}}},
		"nested":  map[string]any{"present": "def", "filled": "yes", "nullChild": "no"},
	}
	bodyCopy := MergeDefaults(nil, body)
	defCopy := MergeDefaults(nil, defaults)

	got := MergeDefaults(body, defaults)

	if got["keep"] != "request" {
		t.Fatalf("existing string should win: %#v", got)
	}
	if v, exists := got["nullKey"]; !exists || v != nil {
		t.Fatalf("explicit null key must win: %#v", got)
	}
	if got["scalar"] != 1.0 {
		t.Fatalf("scalar must not be replaced by object: %#v", got["scalar"])
	}
	if !reflect.DeepEqual(got["arr"], []any{"a"}) {
		t.Fatalf("array must win whole: %#v", got["arr"])
	}
	nested := got["nested"].(map[string]any)
	if nested["present"] != "req" || nested["filled"] != "yes" || nested["nullChild"] != nil {
		t.Fatalf("nested recursive fill mismatch: %#v", nested)
	}

	// Returned map and nested maps/slices are detached from both inputs.
	gotNested := got["added"].(map[string]any)
	gotNested["mutated"] = true
	got["nested"].(map[string]any)["newKey"] = 1
	got["arr"].([]any)[0] = "changed"

	if !reflect.DeepEqual(body, bodyCopy) {
		t.Fatalf("input body was mutated: %#v", body)
	}
	if !reflect.DeepEqual(defaults, defCopy) {
		t.Fatalf("input defaults was mutated: %#v", defaults)
	}

	// Non-nil result even for nil inputs.
	empty := MergeDefaults(nil, nil)
	if empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty map, got %#v", empty)
	}
}
