// Package runtime owns upstream health, performance, and cumulative/windowed usage.
package runtime

import (
	"context"
	"errors"
	"math"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/store"
)

// UsageWindows contains the two independent quota windows at one instant.
// Nil means no usage has been recorded in that window.
type UsageWindows struct {
	Minute *domain.Usage
	Day    *domain.Usage
}

// CooldownFunc returns the cooldown policy for the next recorded failure.
type CooldownFunc func() (int, time.Duration)

type Manager struct {
	Store            *store.Store
	FailureThreshold int
	CooldownDuration time.Duration
	Now              func() time.Time
	cooldown         CooldownFunc

	inflightMu sync.RWMutex
	inflight   map[string]int64
}

// New accepts either the current CooldownFunc or the legacy threshold and
// duration pair. Keeping both forms allows older embedders to migrate without
// changing their construction path.
func New(st *store.Store, thresholdOrCooldown any, legacyCooldown ...time.Duration) *Manager {
	m := &Manager{Store: st, Now: func() time.Time { return time.Now().UTC() }, inflight: make(map[string]int64)}
	switch value := thresholdOrCooldown.(type) {
	case CooldownFunc:
		m.cooldown = value
	case func() (int, time.Duration):
		m.cooldown = CooldownFunc(value)
	case int:
		m.FailureThreshold = value
		if len(legacyCooldown) > 0 {
			m.CooldownDuration = legacyCooldown[0]
		}
		m.cooldown = func() (int, time.Duration) {
			return m.FailureThreshold, m.CooldownDuration
		}
	default:
		panic("runtime.New expects a cooldown function or threshold and duration")
	}
	return m
}

func (m *Manager) cooldownConfig() (int, time.Duration) {
	if m.cooldown != nil {
		return m.cooldown()
	}
	return m.FailureThreshold, m.CooldownDuration
}

// BeginAttempt accounts for exactly one upstream attempt. The returned release
// function is idempotent so every gateway return path can safely defer it.
func (m *Manager) BeginAttempt(upstreamID string) (release func()) {
	m.inflightMu.Lock()
	if m.inflight == nil {
		m.inflight = make(map[string]int64)
	}
	m.inflight[upstreamID]++
	m.inflightMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			m.inflightMu.Lock()
			defer m.inflightMu.Unlock()
			if m.inflight[upstreamID] <= 1 {
				delete(m.inflight, upstreamID)
			} else {
				m.inflight[upstreamID]--
			}
		})
	}
}

// InflightSnapshot returns an isolated point-in-time projection for routing.
func (m *Manager) InflightSnapshot() map[string]int64 {
	m.inflightMu.RLock()
	defer m.inflightMu.RUnlock()
	snapshot := make(map[string]int64, len(m.inflight))
	for upstreamID, count := range m.inflight {
		snapshot[upstreamID] = count
	}
	return snapshot
}

func (m *Manager) now() time.Time {
	if m.Now == nil {
		return time.Now().UTC().Truncate(time.Microsecond)
	}
	return m.Now().UTC().Truncate(time.Microsecond)
}

func (m *Manager) States(ctx context.Context) (map[string]domain.Runtime, error) {
	rows, err := m.Store.Pool().Query(ctx, `SELECT upstream_id, cooling_until, consecutive_failures,
		input_tokens, output_tokens, cache_read_tokens, request_count, ttft_ewma_ms,
		throughput_ewma_tps, last_ttft_ms, last_throughput_tps, latency_samples,
		throughput_samples, performance_updated_at, updated_at FROM upstream_runtime`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	states := make(map[string]domain.Runtime)
	for rows.Next() {
		var state domain.Runtime
		var ttftEWMAms, lastTTFTms *float64
		if err := rows.Scan(&state.UpstreamID, &state.CoolingUntil, &state.ConsecutiveFailures, &state.Usage.InputTokens,
			&state.Usage.OutputTokens, &state.Usage.CacheReadTokens, &state.Usage.RequestCount, &ttftEWMAms,
			&state.ThroughputEWMA, &lastTTFTms, &state.LastThroughputTPS, &state.LatencySamples,
			&state.ThroughputSamples, &state.PerformanceUpdatedAt, &state.UpdatedAt); err != nil {
			return nil, err
		}
		state.TTFTEWMA = durationFromMilliseconds(ttftEWMAms)
		state.LastTTFT = durationFromMilliseconds(lastTTFTms)
		state.UpdatedAt = state.UpdatedAt.UTC()
		if state.CoolingUntil != nil {
			cooling := state.CoolingUntil.UTC()
			state.CoolingUntil = &cooling
		}
		if state.PerformanceUpdatedAt != nil {
			updated := state.PerformanceUpdatedAt.UTC()
			state.PerformanceUpdatedAt = &updated
		}
		states[state.UpstreamID] = state
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for upstreamID, inflight := range m.InflightSnapshot() {
		state := states[upstreamID]
		state.UpstreamID = upstreamID
		state.Inflight = inflight
		states[upstreamID] = state
	}
	windows, err := m.CurrentUsageWindows(ctx)
	if err != nil {
		return nil, err
	}
	for upstreamID, window := range windows {
		state := states[upstreamID]
		state.UpstreamID = upstreamID
		state.WindowUsage = window.Minute
		states[upstreamID] = state
	}
	return states, nil
}

// CurrentUsageWindows reads the current minute and UTC-day quota projections.
// It never derives historical windows from cumulative runtime counters.
func (m *Manager) CurrentUsageWindows(ctx context.Context) (map[string]UsageWindows, error) {
	now := m.now()
	rows, err := m.Store.Pool().Query(ctx, `SELECT upstream_id, window_kind, input_tokens,
		output_tokens, cache_read_tokens, request_count FROM upstream_usage_windows
		WHERE (window_kind = 'minute' AND window_start = $1)
		OR (window_kind = 'day' AND window_start = $2)`, now.UTC().Truncate(time.Minute), now.UTC().Truncate(24*time.Hour))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	windows := make(map[string]UsageWindows)
	for rows.Next() {
		var upstreamID, kind string
		var usage domain.Usage
		if err := rows.Scan(&upstreamID, &kind, &usage.InputTokens, &usage.OutputTokens,
			&usage.CacheReadTokens, &usage.RequestCount); err != nil {
			return nil, err
		}
		window := windows[upstreamID]
		switch kind {
		case "minute":
			window.Minute = &usage
		case "day":
			window.Day = &usage
		}
		windows[upstreamID] = window
	}
	return windows, rows.Err()
}

// RecordSuccess records one completed upstream response, accumulates its usage,
// and restores only that upstream's health.
func (m *Manager) RecordSuccess(ctx context.Context, upstreamID string, usage domain.Usage) error {
	return m.RecordSuccessWithMetrics(ctx, upstreamID, usage, domain.AttemptMetrics{})
}

// RecordSuccessWithMetrics additionally records independent TTFT and throughput
// samples. Invalid or incomplete observations leave existing samples untouched.
func (m *Manager) RecordSuccessWithMetrics(ctx context.Context, upstreamID string, usage domain.Usage, metrics domain.AttemptMetrics) error {
	return m.recordResponse(ctx, upstreamID, usage, metrics, true)
}

// RecordFinal records a final response that is neither a health success nor a
// retryable failure (ordinary 4xx, redirects, or an interrupted 2xx stream).
func (m *Manager) RecordFinal(ctx context.Context, upstreamID string, usage domain.Usage) error {
	return m.RecordFinalWithMetrics(ctx, upstreamID, usage, domain.AttemptMetrics{})
}

// RecordFinalWithMetrics preserves final-response health semantics while
// retaining any valid observations made before an interrupted response.
func (m *Manager) RecordFinalWithMetrics(ctx context.Context, upstreamID string, usage domain.Usage, metrics domain.AttemptMetrics) error {
	return m.recordResponse(ctx, upstreamID, usage, metrics, false)
}

func (m *Manager) recordResponse(ctx context.Context, upstreamID string, usage domain.Usage, metrics domain.AttemptMetrics, success bool) error {
	usage = cleanUsage(usage)
	now := m.now()
	tx, err := m.Store.Pool().BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := ensureState(ctx, tx, upstreamID, now); err != nil {
		return err
	}
	state, err := stateForUpdate(ctx, tx, upstreamID)
	if err != nil {
		return err
	}
	state.Usage.InputTokens += usage.InputTokens
	state.Usage.OutputTokens += usage.OutputTokens
	state.Usage.CacheReadTokens += usage.CacheReadTokens
	state.Usage.RequestCount++
	state.UpdatedAt = now
	if success {
		state.CoolingUntil = nil
		state.ConsecutiveFailures = 0
	}
	applyPerformance(&state, metrics, now)
	if err := saveState(ctx, tx, state); err != nil {
		return err
	}
	if err := addUsageWindows(ctx, tx, upstreamID, now, usage, 1); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// RecordFailure preserves the original error-only API for gateway callers.
func (m *Manager) RecordFailure(ctx context.Context, upstreamID string, retryAfter *time.Time, responded bool) error {
	_, err := m.RecordFailureWithCooldown(ctx, upstreamID, retryAfter, responded)
	return err
}

// RecordFailureWithCooldown also returns the committed cooling deadline. The
// cooldown getter is evaluated once per failure so a settings update affects the
// next failure without changing an already running transaction.
func (m *Manager) RecordFailureWithCooldown(ctx context.Context, upstreamID string, retryAfter *time.Time, responded bool) (*time.Time, error) {
	tx, err := m.Store.Pool().BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	now := m.now()
	if err := ensureState(ctx, tx, upstreamID, now); err != nil {
		return nil, err
	}
	state, err := stateForUpdate(ctx, tx, upstreamID)
	if err != nil {
		return nil, err
	}
	m.applyFailure(&state, now, retryAfter, responded)
	if err := saveState(ctx, tx, state); err != nil {
		return nil, err
	}
	if responded {
		if err := addUsageWindows(ctx, tx, upstreamID, now, domain.Usage{}, 1); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return state.CoolingUntil, nil
}

func (m *Manager) applyFailure(state *domain.Runtime, now time.Time, retryAfter *time.Time, responded bool) {
	threshold, cooldown := m.cooldownConfig()
	state.ConsecutiveFailures++
	state.UpdatedAt = now
	if state.CoolingUntil != nil && !now.Before(*state.CoolingUntil) {
		state.CoolingUntil = nil
	}
	if responded {
		state.Usage.RequestCount++
	}
	if trustedRetryAfter(now, retryAfter) {
		state.CoolingUntil = later(state.CoolingUntil, retryAfter)
	} else if threshold > 0 && state.ConsecutiveFailures >= threshold {
		until := now.Add(cooldown)
		state.CoolingUntil = later(state.CoolingUntil, &until)
	}
}

func trustedRetryAfter(now time.Time, retryAfter *time.Time) bool {
	return retryAfter != nil && retryAfter.After(now) && !retryAfter.After(now.Add(24*time.Hour))
}

func later(current, candidate *time.Time) *time.Time {
	if candidate == nil {
		return current
	}
	if current != nil && current.After(*candidate) {
		return current
	}
	value := candidate.UTC().Truncate(time.Microsecond)
	return &value
}

func ensureState(ctx context.Context, tx pgx.Tx, upstreamID string, now time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO upstream_runtime
		(upstream_id, cooling_until, consecutive_failures, input_tokens, output_tokens, cache_read_tokens, request_count, updated_at)
		VALUES ($1, NULL, 0, 0, 0, 0, 0, $2) ON CONFLICT(upstream_id) DO NOTHING`, upstreamID, now)
	return err
}

func stateForUpdate(ctx context.Context, tx pgx.Tx, upstreamID string) (domain.Runtime, error) {
	state := domain.Runtime{UpstreamID: upstreamID}
	var ttftEWMAms, lastTTFTms *float64
	err := tx.QueryRow(ctx, `SELECT cooling_until, consecutive_failures, input_tokens,
		output_tokens, cache_read_tokens, request_count, ttft_ewma_ms, throughput_ewma_tps,
		last_ttft_ms, last_throughput_tps, latency_samples, throughput_samples,
		performance_updated_at, updated_at FROM upstream_runtime WHERE upstream_id = $1 FOR UPDATE`, upstreamID).
		Scan(&state.CoolingUntil, &state.ConsecutiveFailures, &state.Usage.InputTokens, &state.Usage.OutputTokens,
			&state.Usage.CacheReadTokens, &state.Usage.RequestCount, &ttftEWMAms, &state.ThroughputEWMA,
			&lastTTFTms, &state.LastThroughputTPS, &state.LatencySamples, &state.ThroughputSamples,
			&state.PerformanceUpdatedAt, &state.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Runtime{}, errors.New("ensure upstream runtime row")
	}
	if err != nil {
		return domain.Runtime{}, err
	}
	state.TTFTEWMA = durationFromMilliseconds(ttftEWMAms)
	state.LastTTFT = durationFromMilliseconds(lastTTFTms)
	state.UpdatedAt = state.UpdatedAt.UTC()
	if state.CoolingUntil != nil {
		cooling := state.CoolingUntil.UTC()
		state.CoolingUntil = &cooling
	}
	if state.PerformanceUpdatedAt != nil {
		updated := state.PerformanceUpdatedAt.UTC()
		state.PerformanceUpdatedAt = &updated
	}
	return state, nil
}

func saveState(ctx context.Context, tx pgx.Tx, state domain.Runtime) error {
	_, err := tx.Exec(ctx, `UPDATE upstream_runtime SET cooling_until = $2,
		consecutive_failures = $3, input_tokens = $4, output_tokens = $5,
		cache_read_tokens = $6, request_count = $7, ttft_ewma_ms = $8,
		throughput_ewma_tps = $9, last_ttft_ms = $10, last_throughput_tps = $11,
		latency_samples = $12, throughput_samples = $13, performance_updated_at = $14,
		updated_at = $15 WHERE upstream_id = $1`,
		state.UpstreamID, state.CoolingUntil, state.ConsecutiveFailures, state.Usage.InputTokens, state.Usage.OutputTokens,
		state.Usage.CacheReadTokens, state.Usage.RequestCount, millisecondsFromDuration(state.TTFTEWMA), state.ThroughputEWMA,
		millisecondsFromDuration(state.LastTTFT), state.LastThroughputTPS, state.LatencySamples, state.ThroughputSamples,
		state.PerformanceUpdatedAt, state.UpdatedAt)
	return err
}

const performanceAlpha = 0.2

func applyPerformance(state *domain.Runtime, metrics domain.AttemptMetrics, now time.Time) {
	updated := false
	if metrics.FirstByte && metrics.TTFT > 0 {
		sample := metrics.TTFT
		ewma := sample
		if state.LatencySamples > 0 && state.TTFTEWMA != nil {
			ewma = time.Duration(math.Round(performanceAlpha*float64(sample) + (1-performanceAlpha)*float64(*state.TTFTEWMA)))
		}
		state.LastTTFT = durationPointer(sample)
		state.TTFTEWMA = durationPointer(ewma)
		state.LatencySamples++
		updated = true
	}
	if metrics.FirstByte && metrics.ThroughputTPS > 0 && !math.IsNaN(metrics.ThroughputTPS) && !math.IsInf(metrics.ThroughputTPS, 0) {
		sample := metrics.ThroughputTPS
		ewma := sample
		if state.ThroughputSamples > 0 && state.ThroughputEWMA != nil {
			ewma = performanceAlpha*sample + (1-performanceAlpha)*(*state.ThroughputEWMA)
		}
		state.LastThroughputTPS = floatPointer(sample)
		state.ThroughputEWMA = floatPointer(ewma)
		state.ThroughputSamples++
		updated = true
	}
	if updated {
		performanceUpdatedAt := now.UTC()
		state.PerformanceUpdatedAt = &performanceUpdatedAt
	}
}

func durationPointer(value time.Duration) *time.Duration { return &value }
func floatPointer(value float64) *float64                { return &value }

func millisecondsFromDuration(value *time.Duration) *float64 {
	if value == nil {
		return nil
	}
	milliseconds := float64(*value) / float64(time.Millisecond)
	return &milliseconds
}

func durationFromMilliseconds(value *float64) *time.Duration {
	if value == nil || math.IsNaN(*value) || math.IsInf(*value, 0) {
		return nil
	}
	duration := time.Duration(math.Round(*value * float64(time.Millisecond)))
	return &duration
}

func (m *Manager) AddUsage(ctx context.Context, upstreamID string, usage domain.Usage) error {
	usage = cleanUsage(usage)
	now := m.now()
	tx, err := m.Store.Pool().BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := ensureState(ctx, tx, upstreamID, now); err != nil {
		return err
	}
	state, err := stateForUpdate(ctx, tx, upstreamID)
	if err != nil {
		return err
	}
	state.Usage.InputTokens += usage.InputTokens
	state.Usage.OutputTokens += usage.OutputTokens
	state.Usage.CacheReadTokens += usage.CacheReadTokens
	state.Usage.RequestCount += usage.RequestCount
	state.UpdatedAt = now
	if err := saveState(ctx, tx, state); err != nil {
		return err
	}
	if err := addUsageWindows(ctx, tx, upstreamID, now, usage, usage.RequestCount); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func addUsageWindows(ctx context.Context, tx pgx.Tx, upstreamID string, now time.Time, usage domain.Usage, requestCount int64) error {
	minute := now.UTC().Truncate(time.Minute)
	day := now.UTC().Truncate(24 * time.Hour)
	for _, window := range []struct {
		kind  string
		start time.Time
	}{{kind: "minute", start: minute}, {kind: "day", start: day}} {
		if _, err := tx.Exec(ctx, `INSERT INTO upstream_usage_windows
			(upstream_id, window_kind, window_start, input_tokens, output_tokens, cache_read_tokens, request_count)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT(upstream_id, window_kind, window_start) DO UPDATE SET
			input_tokens = upstream_usage_windows.input_tokens + excluded.input_tokens,
			output_tokens = upstream_usage_windows.output_tokens + excluded.output_tokens,
			cache_read_tokens = upstream_usage_windows.cache_read_tokens + excluded.cache_read_tokens,
			request_count = upstream_usage_windows.request_count + excluded.request_count`,
			upstreamID, window.kind, window.start, usage.InputTokens, usage.OutputTokens, usage.CacheReadTokens, requestCount); err != nil {
			return err
		}
	}
	return nil
}

// ResetHealth preserves all usage and does not invent a row for an untouched upstream.
func (m *Manager) ResetHealth(ctx context.Context, upstreamID string) error {
	if _, err := m.Store.GetUpstream(ctx, upstreamID); err != nil {
		return err
	}
	_, err := m.Store.Pool().Exec(ctx, `UPDATE upstream_runtime SET cooling_until = NULL,
		consecutive_failures = 0, updated_at = $1 WHERE upstream_id = $2`, m.now(), upstreamID)
	return err
}

func (m *Manager) List(ctx context.Context) ([]domain.RuntimeView, error) {
	upstreams, err := m.Store.ListUpstreams(ctx)
	if err != nil {
		return nil, err
	}
	locations, err := m.Store.UpstreamPolicies(ctx)
	if err != nil {
		return nil, err
	}
	states, err := m.States(ctx)
	if err != nil {
		return nil, err
	}
	now := m.now()
	views := make([]domain.RuntimeView, 0, len(upstreams))
	for _, upstream := range upstreams {
		policies := locations[upstream.ID]
		view := domain.RuntimeView{UpstreamID: upstream.ID, UpstreamName: upstream.Name,
			PolicyIDs: make([]string, 0, len(policies)), PolicyNames: make([]string, 0, len(policies)),
			Enabled: upstream.Enabled, Usage: domain.Usage{}}
		for _, policy := range policies {
			view.PolicyIDs = append(view.PolicyIDs, policy.ID)
			view.PolicyNames = append(view.PolicyNames, policy.Name)
		}
		if state, ok := states[upstream.ID]; ok {
			view.HasRecord = !state.UpdatedAt.IsZero()
			view.ConsecutiveFailures = state.ConsecutiveFailures
			view.Usage = state.Usage
			view.Inflight = state.Inflight
			view.WindowUsage = state.WindowUsage
			if state.TTFTEWMA != nil {
				milliseconds := float64(*state.TTFTEWMA) / float64(time.Millisecond)
				view.TTFTMS = &milliseconds
			}
			if state.ThroughputEWMA != nil {
				throughput := *state.ThroughputEWMA
				view.ThroughputTPS = &throughput
			}
			if !state.UpdatedAt.IsZero() {
				updated := state.UpdatedAt
				view.UpdatedAt = &updated
			}
			if state.CoolingUntil != nil && now.Before(*state.CoolingUntil) {
				view.Cooling = true
				until := *state.CoolingUntil
				view.CoolingUntil = &until
			}
		}
		views = append(views, view)
	}
	return views, nil
}

func cleanUsage(usage domain.Usage) domain.Usage {
	if usage.InputTokens < 0 {
		usage.InputTokens = 0
	}
	if usage.OutputTokens < 0 {
		usage.OutputTokens = 0
	}
	if usage.CacheReadTokens < 0 {
		usage.CacheReadTokens = 0
	}
	if usage.RequestCount < 0 {
		usage.RequestCount = 0
	}
	return usage
}
