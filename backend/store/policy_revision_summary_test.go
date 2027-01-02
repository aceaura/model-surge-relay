package store

import (
	"strings"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestStrategyConfigDiffSummaryCoversNewRetryFieldsAndIgnoresRetryOnOrder(t *testing.T) {
	// 1. Pure retry_on reordering is set-identical and must NOT emit a diff line.
	reorderA := &domain.StrategyConfig{RetryOn: []domain.RetryCondition{domain.RetryStatus429, domain.RetryStatus5xx}}
	reorderB := &domain.StrategyConfig{RetryOn: []domain.RetryCondition{domain.RetryStatus5xx, domain.RetryStatus429}}
	if out := strategyConfigDiffSummary(reorderA, reorderB); len(out) != 0 {
		t.Fatalf("retry_on set reorder must not produce diff summary, got %v", out)
	}

	// 2. Only retry_status_ranges changed -> must not report empty diff.
	r0 := &domain.StrategyConfig{RetryOn: domain.DefaultRetryConditions()}
	r1 := &domain.StrategyConfig{RetryOn: domain.DefaultRetryConditions(), RetryStatusRanges: "500-503"}
	outRanges := strategyConfigDiffSummary(r0, r1)
	if len(outRanges) == 0 {
		t.Fatal("retry_status_ranges change produced empty diff summary (misleading '配置无差异')")
	}

	// 3. Only retry_policy billing cooldown / rate-limit min / second pass changed -> non-empty summary.
	p0 := &domain.StrategyConfig{RetryOn: domain.DefaultRetryConditions()}
	p1 := &domain.StrategyConfig{RetryOn: domain.DefaultRetryConditions(), RetryPolicy: &domain.RetryPolicyConfig{BillingCooldownSeconds: intPtrTest(600), RateLimitCooldownSecs: intPtrTest(120), AllowSecondPass: boolPtrTest(false)}}
	outRP := strategyConfigDiffSummary(p0, p1)
	if len(outRP) == 0 || !strings.Contains(strings.Join(outRP, " "), "冷却") {
		t.Fatalf("retry_policy cooldown change must produce explicit summary, got %v", outRP)
	}
	// Explicit 1800 (default) vs nil must NOT be a false positive diff.
	p2 := &domain.StrategyConfig{RetryOn: domain.DefaultRetryConditions(), RetryPolicy: &domain.RetryPolicyConfig{BillingCooldownSeconds: intPtrTest(1800)}}
	if outSame := strategyConfigDiffSummary(&domain.StrategyConfig{RetryOn: domain.DefaultRetryConditions()}, p2); len(outSame) != 0 {
		t.Fatalf("nil billing cooldown vs explicit default 1800 must be equivalent, got %v", outSame)
	}
}

func intPtrTest(v int) *int    { return &v }
func boolPtrTest(v bool) *bool { return &v }
