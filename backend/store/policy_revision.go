package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

func insertPolicyRevision(ctx context.Context, tx pgx.Tx, policyID string, input domain.PolicyInput, summary []string) error {
	normalized := input.Normalized()
	if len(summary) == 0 {
		summary = []string{"保存分组（配置无差异）"}
	}
	snapshot, err := json.Marshal(normalized)
	if err != nil {
		return err
	}
	summaryRaw, err := json.Marshal(summary)
	if err != nil {
		return err
	}
	id, err := domain.NewID()
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO policy_revisions
		(id, policy_id, revision, summary, snapshot, created_at)
		SELECT $1, $2, COALESCE(MAX(revision), 0) + 1, $3::jsonb, $4::jsonb, $5
		FROM policy_revisions WHERE policy_id = $2`,
		id, policyID, string(summaryRaw), string(snapshot), pgTime(time.Now()))
	return err
}

func policyDetailInput(detail domain.PolicyDetail) domain.PolicyInput {
	upstreams := make([]domain.PolicyUpstreamBindingInput, len(detail.Upstreams))
	for index, binding := range detail.Upstreams {
		upstreamID := binding.UpstreamID
		if upstreamID == "" {
			upstreamID = binding.Upstream.ID
		}
		upstreams[index] = domain.PolicyUpstreamBindingInput{
			UpstreamID: upstreamID, Enabled: binding.Enabled, Weight: binding.Weight,
		}
	}
	return domain.PolicyInput{
		Name: detail.Name, Note: detail.Note, Enabled: detail.Enabled, Mode: detail.Mode,
		Config: domain.CloneStrategyConfig(detail.Config), Upstreams: upstreams,
	}
}

// ListPolicyRevisions returns up to 100 newest revisions for an existing policy.
func (s *Store) ListPolicyRevisions(ctx context.Context, policyID string) ([]domain.PolicyRevision, error) {
	if _, err := s.GetPolicy(ctx, policyID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT id, policy_id, revision, summary, snapshot, created_at
		FROM policy_revisions WHERE policy_id = $1 ORDER BY revision DESC LIMIT 100`, policyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	revisions := make([]domain.PolicyRevision, 0)
	for rows.Next() {
		revision, err := scanPolicyRevision(rows)
		if err != nil {
			return nil, err
		}
		revisions = append(revisions, revision)
	}
	return revisions, rows.Err()
}

// GetPolicyRevision loads one exact revision of a policy.
func (s *Store) GetPolicyRevision(ctx context.Context, policyID string, revision int64) (domain.PolicyRevision, error) {
	row := s.pool.QueryRow(ctx, `SELECT id, policy_id, revision, summary, snapshot, created_at
		FROM policy_revisions WHERE policy_id = $1 AND revision = $2`, policyID, revision)
	result, err := scanPolicyRevision(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.PolicyRevision{}, apperr.New(apperr.NotFound, "policy revision not found")
	}
	if err != nil {
		return domain.PolicyRevision{}, err
	}
	return result, nil
}

func scanPolicyRevision(row scanner) (domain.PolicyRevision, error) {
	var revision domain.PolicyRevision
	var summaryRaw, snapshotRaw []byte
	if err := row.Scan(&revision.ID, &revision.PolicyID, &revision.Revision, &summaryRaw, &snapshotRaw, &revision.CreatedAt); err != nil {
		return domain.PolicyRevision{}, err
	}
	if err := json.Unmarshal(summaryRaw, &revision.Summary); err != nil {
		return domain.PolicyRevision{}, err
	}
	if revision.Summary == nil {
		revision.Summary = []string{}
	}
	if err := json.Unmarshal(snapshotRaw, &revision.Snapshot); err != nil {
		return domain.PolicyRevision{}, err
	}
	if revision.Snapshot.Upstreams == nil {
		revision.Snapshot.Upstreams = []domain.PolicyUpstreamBindingInput{}
	}
	revision.CreatedAt = revision.CreatedAt.UTC()
	return revision, nil
}

// RollbackPolicy re-applies a historical snapshot as a new revision without
// mutating or deleting any historical revision rows.
func (s *Store) RollbackPolicy(ctx context.Context, policyID string, revision int64) (domain.PolicyDetail, error) {
	target, err := s.GetPolicyRevision(ctx, policyID, revision)
	if err != nil {
		return domain.PolicyDetail{}, err
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return domain.PolicyDetail{}, err
	}
	defer tx.Rollback(ctx)
	prefix := []string{"回滚到版本 " + strconv.FormatInt(revision, 10)}
	detail, err := updatePolicyTx(ctx, tx, policyID, target.Snapshot, prefix)
	if err != nil {
		return domain.PolicyDetail{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.PolicyDetail{}, err
	}
	s.invalidateRoutes(ctx)
	return detail, nil
}

func policyDiffSummary(before *domain.PolicyInput, after domain.PolicyInput, upstreamNames map[string]string) []string {
	after = after.Normalized()
	if before == nil {
		return []string{"创建分组「" + after.Name + "」，模式 " + string(after.Mode) + "，成员 " + strconv.Itoa(len(after.Upstreams)) + " 个"}
	}
	beforeNormalized := before.Normalized()
	b := &beforeNormalized
	out := make([]string, 0)
	if b.Name != after.Name {
		out = append(out, fmt.Sprintf("名称由 %s 改为 %s", b.Name, after.Name))
	}
	if b.Note != after.Note {
		out = append(out, fmt.Sprintf("备注由「%s」改为「%s」", b.Note, after.Note))
	}
	if b.Enabled != after.Enabled {
		if after.Enabled {
			out = append(out, "启用分组")
		} else {
			out = append(out, "停用分组")
		}
	}
	if b.Mode != after.Mode {
		out = append(out, fmt.Sprintf("模式由 %s 改为 %s", string(b.Mode), string(after.Mode)))
	}
	out = append(out, strategyConfigDiffSummary(b.Config, after.Config)...)
	out = append(out, memberDiffSummary(b.Upstreams, after.Upstreams, upstreamNames)...)
	return out
}

func strategyConfigDiffSummary(before, after *domain.StrategyConfig) []string {
	b := domain.StrategyConfig{}
	if before != nil {
		b = *before
	}
	a := domain.StrategyConfig{}
	if after != nil {
		a = *after
	}
	out := make([]string, 0)
	if b.MaxAttempts != a.MaxAttempts {
		out = append(out, fmt.Sprintf("最大尝试次数由 %d 改为 %d", b.MaxAttempts, a.MaxAttempts))
	}
	if b.RetryBackoffMS != a.RetryBackoffMS {
		out = append(out, fmt.Sprintf("切换退避由 %d ms 改为 %d ms", b.RetryBackoffMS, a.RetryBackoffMS))
	}
	if !sameRetryConditionSet(b.RetryOn, a.RetryOn) {
		out = append(out, fmt.Sprintf("重试条件由 %s 改为 %s", retryOnLabel(b.RetryOn), retryOnLabel(a.RetryOn)))
	}
	bRanges, aRanges := normRangesLabel(b.RetryStatusRanges), normRangesLabel(a.RetryStatusRanges)
	if bRanges != aRanges {
		out = append(out, fmt.Sprintf("额外重试状态码区间由 %s 改为 %s", bRanges, aRanges))
	}
	bp, ap := normRetryPolicyForDiff(b.RetryPolicy), normRetryPolicyForDiff(a.RetryPolicy)
	if bp.BillingCooldownDuration() != ap.BillingCooldownDuration() {
		out = append(out, fmt.Sprintf("欠费长冷却由 %d 秒改为 %d 秒", int(bp.BillingCooldownDuration().Seconds()), int(ap.BillingCooldownDuration().Seconds())))
	}
	if bp.RateLimitMinCooldown() != ap.RateLimitMinCooldown() {
		out = append(out, fmt.Sprintf("429 最小冷却由 %d 秒改为 %d 秒", int(bp.RateLimitMinCooldown().Seconds()), int(ap.RateLimitMinCooldown().Seconds())))
	}
	if bp.AllowSecondPassEnabled() != ap.AllowSecondPassEnabled() {
		out = append(out, fmt.Sprintf("二轮重试由 %t 改为 %t", bp.AllowSecondPassEnabled(), ap.AllowSecondPassEnabled()))
	}
	if bp.MaxWaitMS != ap.MaxWaitMS || bp.RespectRetryAfterEnabled() != ap.RespectRetryAfterEnabled() ||
		!sameJSON(bp.PerConditionMaxRetries, ap.PerConditionMaxRetries) || !sameJSON(bp.Backoff, ap.Backoff) {
		out = append(out, "细粒度重试退避与类别预算配置已调整")
	}
	if !sameJSON(b.Adaptive, a.Adaptive) {
		out = append(out, "adaptive 配置已调整")
		var bAdaptive, aAdaptive selection.AdaptiveConfig
		if b.Adaptive != nil {
			bAdaptive = b.Adaptive.Normalize()
		}
		if a.Adaptive != nil {
			aAdaptive = a.Adaptive.Normalize()
		}
		if bAdaptive.HalfLifeSeconds != aAdaptive.HalfLifeSeconds {
			out = append(out, fmt.Sprintf("config.adaptive.half_life_seconds 由 %d 改为 %d", bAdaptive.HalfLifeSeconds, aAdaptive.HalfLifeSeconds))
		}
		if bAdaptive.MinSamples != aAdaptive.MinSamples {
			out = append(out, fmt.Sprintf("config.adaptive.min_samples 由 %d 改为 %d", bAdaptive.MinSamples, aAdaptive.MinSamples))
		}
		if bAdaptive.ExploreEvery != aAdaptive.ExploreEvery {
			out = append(out, fmt.Sprintf("config.adaptive.explore_every 由 %d 改为 %d", bAdaptive.ExploreEvery, aAdaptive.ExploreEvery))
		}
		if bAdaptive.DefaultOutputTokens != aAdaptive.DefaultOutputTokens {
			out = append(out, fmt.Sprintf("config.adaptive.default_output_tokens 由 %d 改为 %d", bAdaptive.DefaultOutputTokens, aAdaptive.DefaultOutputTokens))
		}
	}
	if !sameJSON(b.Affinity, a.Affinity) {
		out = append(out, "affinity 配置已调整")
		var bAffinity, aAffinity selection.AffinityConfig
		if b.Affinity != nil {
			bAffinity = b.Affinity.Normalize()
		}
		if a.Affinity != nil {
			aAffinity = a.Affinity.Normalize()
		}
		if bAffinity.Fallback != aAffinity.Fallback {
			out = append(out, fmt.Sprintf("config.affinity.fallback 由 %s 改为 %s", bAffinity.Fallback, aAffinity.Fallback))
		}
	}
	if !sameJSON(b.Cost, a.Cost) {
		out = append(out, "cost 配置已调整")
	}
	if !sameJSON(b.Rule, a.Rule) {
		out = append(out, "rule 配置已调整")
		var bRule, aRule selection.RuleConfig
		if b.Rule != nil {
			bRule = b.Rule.Normalize()
		}
		if a.Rule != nil {
			aRule = a.Rule.Normalize()
		}
		if bRule.Timezone != aRule.Timezone {
			out = append(out, fmt.Sprintf("config.rule.timezone 由 %s 改为 %s", bRule.Timezone, aRule.Timezone))
		}
		if bRule.ContinueOnEmpty != aRule.ContinueOnEmpty {
			out = append(out, fmt.Sprintf("config.rule.continue_on_empty 由 %t 改为 %t", bRule.ContinueOnEmpty, aRule.ContinueOnEmpty))
		}
		if bRule.Unmatched != aRule.Unmatched {
			out = append(out, fmt.Sprintf("config.rule.unmatched 由 %s 改为 %s", bRule.Unmatched, aRule.Unmatched))
		}
	}
	return out
}

func memberDiffSummary(before, after []domain.PolicyUpstreamBindingInput, upstreamNames map[string]string) []string {
	out := make([]string, 0)
	beforeByID := make(map[string]domain.PolicyUpstreamBindingInput, len(before))
	afterByID := make(map[string]domain.PolicyUpstreamBindingInput, len(after))
	for _, binding := range before {
		beforeByID[binding.UpstreamID] = binding
	}
	for _, binding := range after {
		afterByID[binding.UpstreamID] = binding
	}
	nameOf := func(id string) string {
		if name, ok := upstreamNames[id]; ok && name != "" {
			return name
		}
		return id
	}
	added := make([]string, 0)
	for _, binding := range after {
		if _, exists := beforeByID[binding.UpstreamID]; !exists {
			added = append(added, nameOf(binding.UpstreamID))
		}
	}
	removed := make([]string, 0)
	for _, binding := range before {
		if _, exists := afterByID[binding.UpstreamID]; !exists {
			removed = append(removed, nameOf(binding.UpstreamID))
		}
	}
	if len(added) > 0 {
		out = append(out, fmt.Sprintf("新增 %d 个成员（%s）", len(added), strings.Join(added, "、")))
	}
	if len(removed) > 0 {
		out = append(out, fmt.Sprintf("移除 %d 个成员（%s）", len(removed), strings.Join(removed, "、")))
	}
	if len(before) != len(after) {
		out = append(out, fmt.Sprintf("上游成员数由 %d 变为 %d", len(before), len(after)))
	}
	commonBefore := make([]string, 0)
	for _, binding := range before {
		if _, exists := afterByID[binding.UpstreamID]; exists {
			commonBefore = append(commonBefore, binding.UpstreamID)
		}
	}
	commonAfter := make([]string, 0, len(commonBefore))
	for _, binding := range after {
		if _, exists := beforeByID[binding.UpstreamID]; exists {
			commonAfter = append(commonAfter, binding.UpstreamID)
		}
	}
	if !sameStrings(commonBefore, commonAfter) {
		out = append(out, "成员顺序调整")
	}
	for _, binding := range after {
		beforeBinding, exists := beforeByID[binding.UpstreamID]
		if !exists {
			continue
		}
		label := nameOf(binding.UpstreamID)
		if beforeBinding.Weight != binding.Weight {
			out = append(out, fmt.Sprintf("成员 %s 权重由 %d 改为 %d", label, beforeBinding.Weight, binding.Weight))
		}
		if beforeBinding.Enabled != binding.Enabled {
			out = append(out, fmt.Sprintf("成员 %s 绑定启用改为 %t", label, binding.Enabled))
		}
	}
	return out
}

func sameRetryConditionSet(a, b []domain.RetryCondition) bool {
	if len(a) != len(b) {
		return false
	}
	set := make(map[domain.RetryCondition]bool, len(a))
	for _, c := range a {
		set[c] = true
	}
	for _, c := range b {
		if !set[c] {
			return false
		}
	}
	return true
}

func normRangesLabel(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return "（无）"
	}
	if normalized, err := domain.NormalizeStatusCodeRanges(raw); err == nil && normalized != "" {
		return normalized
	}
	return strings.TrimSpace(raw)
}

func normRetryPolicyForDiff(rp *domain.RetryPolicyConfig) domain.RetryPolicyConfig {
	if rp == nil {
		rp = &domain.RetryPolicyConfig{}
	}
	out := rp.Normalize()
	if out.PerConditionMaxRetries == nil {
		out.PerConditionMaxRetries = map[string]int{}
	}
	return out
}

func sameStrings[T ~string](left, right []T) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func sameJSON(left, right any) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	leftRaw, leftErr := json.Marshal(left)
	rightRaw, rightErr := json.Marshal(right)
	if leftErr != nil || rightErr != nil {
		return false
	}
	return bytes.Equal(leftRaw, rightRaw)
}

func retryOnLabel(conditions []domain.RetryCondition) string {
	parts := make([]string, len(conditions))
	for index, condition := range conditions {
		parts[index] = string(condition)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}
