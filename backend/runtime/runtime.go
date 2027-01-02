// Package runtime owns upstream health, performance, and cumulative/windowed usage.
package runtime

import (
	"context"
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aceaura/model-surge-relay/backend/apperr"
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

	inflightShards [inflightShardCount]inflightShard

	flushMu          sync.Mutex
	localMu          sync.Mutex
	probeLeases      map[string]time.Time
	activeProbes     map[string]time.Time
	unflushed        map[string][]localOp
	unflushedCount   atomic.Int64
	localStates      map[string]domain.Runtime
	credFingerprints map[string]string
	localWindows     map[string]UsageWindows
	localWindowsMin  time.Time
	localWindowsDay  time.Time
	lastUpstreams    []domain.Upstream
	lastLocations    map[string][]domain.Policy

	// Sliding 60s failure-rate window for intermittent failure cooling. Guarded
	// solely by healthWinMu (never acquired inside localMu) and sampled once per
	// runWriteOp before ops are dispatched to PG or local overlay.
	healthWinMu sync.Mutex
	healthWin   map[string][]healthSample

	// Lock ordering for window state: winFlushMu -> winMu. Neither is ever
	// acquired while holding localMu; winMu is never held across PG network I/O.
	winFlushMu       sync.Mutex
	winMu            sync.Mutex
	pendingWindows   map[windowBucketKey]domain.Usage
	routingWinSnap   *routingWindowsSnapshot
	winTickerRunning bool
	winClosed        bool
	winTickerStop    chan struct{}
	winTickerDone    chan struct{}
}

// New accepts either the current CooldownFunc or the legacy threshold and
// duration pair. Keeping both forms allows older embedders to migrate without
// changing their construction path.
func New(st *store.Store, thresholdOrCooldown any, legacyCooldown ...time.Duration) *Manager {
	m := &Manager{Store: st, Now: func() time.Time { return time.Now().UTC() }}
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
	return m.BeginAttemptWithReservation(upstreamID, 0)
}

// InflightSnapshot returns an isolated point-in-time projection for routing.
func (m *Manager) InflightSnapshot() map[string]int64 {
	snapshot := make(map[string]int64)
	for i := range m.inflightShards {
		sh := &m.inflightShards[i]
		sh.mu.RLock()
		for upstreamID, c := range sh.entries {
			if count := c.count.Load(); count > 0 {
				snapshot[upstreamID] = count
			}
		}
		sh.mu.RUnlock()
	}
	return snapshot
}

func (m *Manager) now() time.Time {
	if m.Now == nil {
		return time.Now().UTC().Truncate(time.Microsecond)
	}
	return m.Now().UTC().Truncate(time.Microsecond)
}

// States and CurrentUsageWindows are implemented in local_overlay.go so they
// share PG snapshot + local overlay degradation semantics.

// RecordSuccess records one completed upstream response, accumulates its usage,
// and restores only that upstream's health.
func (m *Manager) RecordSuccess(ctx context.Context, upstreamID string, usage domain.Usage) error {
	return m.RecordSuccessWithMetrics(ctx, upstreamID, usage, domain.AttemptMetrics{})
}

// RecordSuccessWithMetrics additionally records independent TTFT and throughput
// samples. Invalid or incomplete observations leave existing samples untouched.
func (m *Manager) RecordSuccessWithMetrics(ctx context.Context, upstreamID string, usage domain.Usage, metrics domain.AttemptMetrics) error {
	return m.recordResponse(ctx, upstreamID, usage, metrics, true, "")
}

// RecordSuccessWithMetricsAndCredential records a success carrying the credential
// fingerprint of the attempt, so a late success started under a rotated-out key
// never clears the new credential's cooldown or probe lease.
func (m *Manager) RecordSuccessWithMetricsAndCredential(ctx context.Context, upstreamID string, usage domain.Usage, metrics domain.AttemptMetrics, credentialFP string) error {
	return m.recordResponse(ctx, upstreamID, usage, metrics, true, credentialFP)
}

// RecordFinal records a final response that is neither a health success nor a
// retryable failure (ordinary 4xx, redirects, or an interrupted 2xx stream).
func (m *Manager) RecordFinal(ctx context.Context, upstreamID string, usage domain.Usage) error {
	return m.RecordFinalWithMetrics(ctx, upstreamID, usage, domain.AttemptMetrics{})
}

// RecordFinalWithMetrics preserves final-response health semantics while
// retaining any valid observations made before an interrupted response.
func (m *Manager) RecordFinalWithMetrics(ctx context.Context, upstreamID string, usage domain.Usage, metrics domain.AttemptMetrics) error {
	return m.recordResponse(ctx, upstreamID, usage, metrics, false, "")
}

func (m *Manager) recordResponse(ctx context.Context, upstreamID string, usage domain.Usage, metrics domain.AttemptMetrics, success bool, credentialFP string) error {
	kind := opFinal
	if success {
		kind = opSuccess
	}
	_, err := m.runWriteOp(ctx, upstreamID, localOp{
		kind: kind, at: m.now(), usage: usage, metrics: metrics, credentialFP: credentialFP,
	})
	return err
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
	return m.RecordFailureClass(ctx, upstreamID, domain.Usage{}, domain.AttemptMetrics{}, retryAfter, responded, false)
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
	// Only create runtime rows for upstreams that still exist in upstreams:
	// replaying queued outage ops for an upstream deleted meanwhile must skip,
	// never fail FK (23503) and poison-flap the global PG circuit breaker.
	_, err := tx.Exec(ctx, `INSERT INTO upstream_runtime
		(upstream_id, cooling_until, consecutive_failures, input_tokens, output_tokens, cache_read_tokens, request_count, updated_at)
		SELECT $1, NULL, 0, 0, 0, 0, 0, $2 FROM upstreams WHERE id = $1
		ON CONFLICT(upstream_id) DO NOTHING`, upstreamID, now)
	return err
}

var errNoRuntimeRow = errors.New("ensure upstream runtime row")

func stateForUpdate(ctx context.Context, tx pgx.Tx, upstreamID string) (domain.Runtime, error) {
	state := domain.Runtime{UpstreamID: upstreamID}
	var ttftEWMAms, lastTTFTms *float64
	err := tx.QueryRow(ctx, `SELECT cooling_until, consecutive_failures, input_tokens,
		output_tokens, cache_read_tokens, request_count, ttft_ewma_ms, throughput_ewma_tps,
		last_ttft_ms, last_throughput_tps, latency_samples, throughput_samples,
		performance_updated_at, updated_at, success_ewma, probe_until,
		cooldown_level, cooldown_reason, cooldown_base_seconds, credential_fingerprint
		FROM upstream_runtime WHERE upstream_id = $1 FOR UPDATE`, upstreamID).
		Scan(&state.CoolingUntil, &state.ConsecutiveFailures, &state.Usage.InputTokens, &state.Usage.OutputTokens,
			&state.Usage.CacheReadTokens, &state.Usage.RequestCount, &ttftEWMAms, &state.ThroughputEWMA,
			&lastTTFTms, &state.LastThroughputTPS, &state.LatencySamples, &state.ThroughputSamples,
			&state.PerformanceUpdatedAt, &state.UpdatedAt, &state.SuccessEWMA, &state.ProbeUntil,
			&state.CooldownLevel, &state.CooldownReason, &state.CooldownBaseSeconds, &state.CredentialFingerprint)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Runtime{}, errNoRuntimeRow
	}
	if err != nil {
		return domain.Runtime{}, err
	}
	state.TTFTEWMA = durationFromMilliseconds(ttftEWMAms)
	state.LastTTFT = durationFromMilliseconds(lastTTFTms)
	state.UpdatedAt = state.UpdatedAt.UTC()
	state.CoolingUntil = utcTimePtr(state.CoolingUntil)
	state.ProbeUntil = utcTimePtr(state.ProbeUntil)
	state.PerformanceUpdatedAt = utcTimePtr(state.PerformanceUpdatedAt)
	return state, nil
}

func saveState(ctx context.Context, tx pgx.Tx, state domain.Runtime) error {
	_, err := tx.Exec(ctx, `UPDATE upstream_runtime SET cooling_until = $2,
		consecutive_failures = $3, input_tokens = $4, output_tokens = $5,
		cache_read_tokens = $6, request_count = $7, ttft_ewma_ms = $8,
		throughput_ewma_tps = $9, last_ttft_ms = $10, last_throughput_tps = $11,
		latency_samples = $12, throughput_samples = $13, performance_updated_at = $14,
		updated_at = $15, success_ewma = $16, probe_until = $17,
		cooldown_level = $18, cooldown_reason = $19, cooldown_base_seconds = $20,
		credential_fingerprint = $21 WHERE upstream_id = $1`,
		state.UpstreamID, state.CoolingUntil, state.ConsecutiveFailures, state.Usage.InputTokens, state.Usage.OutputTokens,
		state.Usage.CacheReadTokens, state.Usage.RequestCount, millisecondsFromDuration(state.TTFTEWMA), state.ThroughputEWMA,
		millisecondsFromDuration(state.LastTTFT), state.LastThroughputTPS, state.LatencySamples, state.ThroughputSamples,
		state.PerformanceUpdatedAt, state.UpdatedAt, state.SuccessEWMA, state.ProbeUntil,
		state.CooldownLevel, state.CooldownReason, state.CooldownBaseSeconds, state.CredentialFingerprint)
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
	_, err := m.runWriteOp(ctx, upstreamID, localOp{
		kind: opAddUsage, at: m.now(), usage: cleanUsage(usage),
	})
	return err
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
// It also clears probe leases and SuccessEWMA, locally and in PostgreSQL.
func (m *Manager) ResetHealth(ctx context.Context, upstreamID string) error {
	m.localMu.Lock()
	m.initLocalLocked()
	delete(m.probeLeases, upstreamID)
	delete(m.activeProbes, upstreamID)
	m.localMu.Unlock()
	m.clearFailureRateWindow(upstreamID)

	if m.Store != nil {
		// Flush any pending usage writes first so reset never discards recorded tokens.
		m.flushPendingWindows(ctx)
		// flushUpstream drains unflushed queues and removes committed prefixes;
		// it must hold flushMu like flushUnflushed so concurrent replays never
		// double-apply a batch or delete newly queued ops.
		m.flushMu.Lock()
		m.flushUpstream(ctx, upstreamID)
		m.flushMu.Unlock()
		qctx, cancel := context.WithTimeout(ctx, pgQueryTimeout)
		var one int
		err := m.Store.Pool().QueryRow(qctx, `SELECT 1 FROM upstreams WHERE id = $1`, upstreamID).Scan(&one)
		cancel()
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.New(apperr.NotFound, "upstream not found")
		}
	}
	_, err := m.runWriteOp(ctx, upstreamID, localOp{kind: opResetHealth, at: m.now()})
	return err
}

func (m *Manager) List(ctx context.Context) ([]domain.RuntimeView, error) {
	var (
		upstreams []domain.Upstream
		locations map[string][]domain.Policy
		pgOK      bool
	)
	if m.Store != nil {
		qctx, cancel := context.WithTimeout(ctx, pgQueryTimeout)
		u, uErr := m.Store.ListUpstreams(qctx)
		var loc map[string][]domain.Policy
		var lErr error
		if uErr == nil {
			loc, lErr = m.Store.UpstreamPolicies(qctx)
		}
		cancel()
		if uErr == nil && lErr == nil {
			upstreams, locations, pgOK = u, loc, true
		}
	}
	if pgOK {
		m.localMu.Lock()
		m.initLocalLocked()
		m.lastUpstreams = append([]domain.Upstream(nil), upstreams...)
		m.lastLocations = make(map[string][]domain.Policy, len(locations))
		for id, policies := range locations {
			m.lastLocations[id] = append([]domain.Policy(nil), policies...)
		}
		m.localMu.Unlock()
	} else {
		m.localMu.Lock()
		upstreams = append([]domain.Upstream(nil), m.lastUpstreams...)
		locations = make(map[string][]domain.Policy, len(m.lastLocations))
		for id, policies := range m.lastLocations {
			locations[id] = append([]domain.Policy(nil), policies...)
		}
		m.localMu.Unlock()
	}

	states, _ := m.States(ctx)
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
			view.SuccessRate = cloneFloat(state.SuccessEWMA)
			view.HalfOpen = state.HalfOpen
			view.ProbeUntil = cloneTime(state.ProbeUntil)
			view.CooldownLevel = state.CooldownLevel
			view.CooldownReason = state.CooldownReason
			view.CooldownBaseSeconds = state.CooldownBaseSeconds
			view.CredentialFingerprint = state.CredentialFingerprint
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
