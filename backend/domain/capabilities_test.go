package domain

import "testing"

func TestNormalizeAndCloneCapabilities(t *testing.T) {
	got, err := NormalizeCapabilities(Capabilities{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Vision != TriUnknown || got.Reasoning.Support != TriUnknown || got.Reasoning.SupportsOff != TriUnknown || got.Reasoning.SupportsBudget != TriUnknown || got.Reasoning.Levels != nil {
		t.Fatalf("default capabilities = %+v", got)
	}
	input := Capabilities{Vision: TriSupported, Reasoning: ReasoningCapabilities{
		Support: TriSupported, LevelsKnown: true, Levels: []string{"low", "low", " high "}, SupportsOff: TriUnsupported, SupportsBudget: TriSupported,
	}}
	normalized, err := NormalizeCapabilities(input)
	if err != nil {
		t.Fatal(err)
	}
	clone := CloneCapabilities(normalized)
	clone.Reasoning.Levels[0] = "changed"
	if normalized.Reasoning.Levels[0] != "low" || len(normalized.Reasoning.Levels) != 2 || normalized.Reasoning.Levels[1] != "high" {
		t.Fatalf("normalization or clone failed: %+v", normalized)
	}
	if _, err := NormalizeCapabilities(Capabilities{Reasoning: ReasoningCapabilities{LevelsKnown: false, Levels: []string{"low"}}}); err == nil {
		t.Fatal("expected levels rejected when levels_known is false")
	}
	if _, err := NormalizeCapabilities(Capabilities{Vision: TriState("yes")}); err == nil {
		t.Fatal("expected invalid tri-state")
	}
}
