package domain

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/selection"
)

func TestAdaptivePerformanceMarginDomainValidationAndStorageJSON(t *testing.T) {
	validCfg := func(margin int) *StrategyConfig {
		return &StrategyConfig{
			MaxAttempts: 1,
			Adaptive: &selection.AdaptiveConfig{
				MinSamples: 3, ExploreEvery: 16, DefaultOutputTokens: 1024, HalfLifeSeconds: 300,
				PerformanceMargin: margin,
			},
		}
	}

	for _, margin := range []int{0, 1, 5, 50} {
		in := validPolicyInput()
		in.Mode = OrderAdaptive
		in.Config = validCfg(margin)
		if err := ValidatePolicyInput(in.Normalized()); err != nil {
			t.Fatalf("margin %d rejected by ValidatePolicyInput: %v", margin, err)
		}
		// session_affinity -> adaptive fallback also accepts adaptive config.
		in.Mode = OrderSessionAffinity
		in.Config.Affinity = &selection.AffinityConfig{Fallback: string(OrderAdaptive)}
		if err := ValidatePolicyInput(in.Normalized()); err != nil {
			t.Fatalf("margin %d rejected for fallback adaptive: %v", margin, err)
		}
	}

	for _, bad := range []int{-1, 51} {
		in := validPolicyInput()
		in.Mode = OrderAdaptive
		in.Config = validCfg(bad)
		requirePolicyField(t, ValidatePolicyInput(in.Normalized()), "config.adaptive")

		in2 := validPolicyInput()
		in2.Mode = OrderRuleBased
		in2.Config = validCfg(bad)
		in2.Config.Rule = &selection.RuleConfig{Unmatched: "all", FallbackOrder: string(OrderAdaptive)}
		requirePolicyField(t, ValidatePolicyInput(in2.Normalized()), "config.adaptive")
	}

	// Zero margin is omitted from marshaled StrategyConfig JSON so legacy stored JSON stays unchanged.
	zeroJSON, err := json.Marshal(validCfg(0))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(zeroJSON), "performance_margin") {
		t.Fatalf("zero margin present in StrategyConfig JSON: %s", zeroJSON)
	}
	fiveJSON, err := json.Marshal(validCfg(5))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(fiveJSON), `"performance_margin":5`) {
		t.Fatalf("non-zero margin missing from JSON: %s", fiveJSON)
	}

	// CloneStrategyConfig deep-copies Adaptive including PerformanceMargin.
	orig := validCfg(12)
	cloned := CloneStrategyConfig(orig)
	cloned.Adaptive.PerformanceMargin = 40
	if orig.Adaptive.PerformanceMargin != 12 {
		t.Fatalf("CloneStrategyConfig aliased Adaptive: orig margin = %d", orig.Adaptive.PerformanceMargin)
	}
	if cloned.Adaptive.PerformanceMargin != 40 {
		t.Fatalf("cloned margin = %d, want 40", cloned.Adaptive.PerformanceMargin)
	}
}
