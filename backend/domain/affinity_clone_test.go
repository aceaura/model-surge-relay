package domain

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/selection"
)

func TestCloneStrategyConfigDeepCopiesAffinityFlags(t *testing.T) {
	scope := false
	pin := true
	original := &StrategyConfig{
		MaxAttempts: 3,
		Affinity: &selection.AffinityConfig{
			Headers:           []string{"x-session"},
			BodyPaths:         []string{},
			Fallback:          "failover",
			AutoPrefixHash:    true,
			MinPrefixChars:    128,
			MaxPrefixChars:    4096,
			ScopeByDownstream: &scope,
			IdleTTLSeconds:    120,
			PinEnabled:        &pin,
		},
	}
	cloned := CloneStrategyConfig(original)
	*cloned.Affinity.ScopeByDownstream = true
	*cloned.Affinity.PinEnabled = false
	cloned.Affinity.Headers[0] = "changed"
	if *original.Affinity.ScopeByDownstream || !*original.Affinity.PinEnabled || original.Affinity.Headers[0] != "x-session" {
		t.Fatalf("CloneStrategyConfig did not deep copy affinity: %+v", original.Affinity)
	}

	// Zero-value new fields must be omitted in JSON so legacy affinity JSON stays byte-identical.
	legacy, err := json.Marshal(selection.AffinityConfig{Headers: []string{"x-s"}, BodyPaths: []string{}, Fallback: "failover"})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"auto_prefix_hash", "min_prefix_chars", "max_prefix_chars", "scope_by_downstream", "idle_ttl_seconds", "pin_enabled"} {
		if strings.Contains(string(legacy), key) {
			t.Fatalf("zero-value affinity must omit %s, got %s", key, legacy)
		}
	}
	if string(legacy) != `{"headers":["x-s"],"body_paths":[],"fallback":"failover"}` {
		t.Fatalf("legacy affinity JSON shape changed: %s", legacy)
	}
}
