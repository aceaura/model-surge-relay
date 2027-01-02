package runtime

import (
	"context"
	"errors"
	"math"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

const (
	// HalfOpenProbeLease is the single-probe lease TTL for half-open upstreams.
	HalfOpenProbeLease = 30 * time.Second
	pgQueryTimeout     = 1500 * time.Millisecond
	flushBatchSize     = 50
)

type opKind int

const (
	opSuccess opKind = iota
	opFinal
	opUsageOnly
	opFailure
	opCommittedFailure
	opAddUsage
	opResetHealth
	opReleaseProbe
)

// localOp is one deterministic state mutation. All timestamps and probe flags
// are captured before enqueueing so replay during PG recovery applies the exact
// same transition that was applied to the local snapshot.
type localOp struct {
	kind            opKind
	at              time.Time
	usage           domain.Usage
	metrics         domain.AttemptMetrics
	retryAfter      *time.Time
	responded       bool
	permissionClass bool
	isProbe         bool
	reason          string
	startedAt       time.Time
	credentialFP    string
	suppressHealth  bool
	cooldownFloor   time.Duration
}

func (m *Manager) initLocalLocked() {
	if m.probeLeases == nil {
		m.probeLeases = make(map[string]time.Time)
	}
	if m.activeProbes == nil {
		m.activeProbes = make(map[string]time.Time)
	}
	if m.unflushed == nil {
		m.unflushed = make(map[string][]localOp)
	}
	if m.localStates == nil {
		m.localStates = make(map[string]domain.Runtime)
	}
	if m.credFingerprints == nil {
		m.credFingerprints = make(map[string]string)
	}
	if m.localWindows == nil {
		m.localWindows = make(map[string]UsageWindows)
	}
	if m.lastLocations == nil {
		m.lastLocations = make(map[string][]domain.Policy)
	}
}

// estimateUsage fills missing token counts from byte observations. Input tokens
// fall back to RawBytes/4 (rewritten upstream request bytes) and output tokens
// fall back to ResponseBytes/4 (upstream response bytes read); explicit upstream
// usage always wins when non-zero.
func estimateUsage(usage domain.Usage, metrics domain.AttemptMetrics) domain.Usage {
	u := cleanUsage(usage)
	if u.InputTokens == 0 && metrics.RawBytes > 0 {
		u.InputTokens = metrics.RawBytes / 4
	}
	if u.OutputTokens == 0 && metrics.ResponseBytes > 0 {
		u.OutputTokens = metrics.ResponseBytes / 4
	}
	return u
}

func nextSuccessEWMA(prev *float64, ok bool) *float64 {
	sample := 0.0
	if ok {
		sample = 1.0
	}
	var value float64
	if prev == nil {
		if ok {
			value = 1.0
		} else {
			value = 0.2
		}
	} else {
		value = performanceAlpha*sample + (1-performanceAlpha)*(*prev)
	}
	value = math.Max(0.01, math.Min(1.0, value))
	return &value
}

func effectiveCooldown(cooldown time.Duration) time.Duration {
	if cooldown <= 0 {
		return 30 * time.Second
	}
	return cooldown
}

// applyOpToState applies op to state and returns the window delta to persist.
// Failure mutations never touch TTFT/TPS EWMA or samples; RecordFinal stays
// neutral on health counters and SuccessEWMA for backward compatibility.
func (m *Manager) applyOpToState(state *domain.Runtime, op localOp, threshold int, cooldown time.Duration) (winUsage domain.Usage, winReq int64, touchWin bool) {
	now := op.at.UTC().Truncate(time.Microsecond)
	cooldown = effectiveCooldown(cooldown)
	reason := NormalizeCooldownReason(op.reason)
	isPermission := op.permissionClass || reason == CooldownReasonPermission
	if isPermission {
		reason = CooldownReasonPermission
	}

	switch op.kind {
	case opSuccess, opFinal, opUsageOnly:
		u := estimateUsage(op.usage, op.metrics)
		state.Usage.InputTokens += u.InputTokens
		state.Usage.OutputTokens += u.OutputTokens
		state.Usage.CacheReadTokens += u.CacheReadTokens
		state.Usage.RequestCount++
		state.UpdatedAt = now
		if op.kind == opSuccess && isStaleCredentialOp(state, op) {
			// Success from an attempt started under the previous credential must
			// not clear the new credential's cooldown or overwrite its fingerprint.
			return u, 1, true
		}
		if op.kind == opSuccess {
			state.CoolingUntil = nil
			state.ConsecutiveFailures = 0
			state.ProbeUntil = nil
			state.CooldownLevel = 0
			state.CooldownReason = ""
			state.CooldownBaseSeconds = 0
			if op.credentialFP != "" {
				state.CredentialFingerprint = op.credentialFP
			}
			applyPerformance(state, op.metrics, now)
			state.SuccessEWMA = nextSuccessEWMA(state.SuccessEWMA, true)
			anchor := now
			state.PerformanceUpdatedAt = &anchor
		} else if op.kind == opFinal {
			applyPerformance(state, op.metrics, now)
		}
		return u, 1, true

	case opAddUsage:
		u := cleanUsage(op.usage)
		state.Usage.InputTokens += u.InputTokens
		state.Usage.OutputTokens += u.OutputTokens
		state.Usage.CacheReadTokens += u.CacheReadTokens
		state.Usage.RequestCount += u.RequestCount
		state.UpdatedAt = now
		return u, u.RequestCount, true

	case opFailure, opCommittedFailure:
		responded := op.responded || op.kind == opCommittedFailure
		staleCredential := isStaleCredentialOp(state, op)
		if staleCredential {
			if responded {
				u := estimateUsage(op.usage, op.metrics)
				state.Usage.InputTokens += u.InputTokens
				state.Usage.OutputTokens += u.OutputTokens
				state.Usage.CacheReadTokens += u.CacheReadTokens
				state.Usage.RequestCount++
				return u, 1, true
			}
			return domain.Usage{}, 0, false
		}
		if op.credentialFP != "" && state.CredentialFingerprint == "" {
			state.CredentialFingerprint = op.credentialFP
		}

		prevCoolingUntil := cloneTime(state.CoolingUntil)
		wasCooling := prevCoolingUntil != nil && now.Before(*prevCoolingUntil)
		state.ConsecutiveFailures++
		state.SuccessEWMA = nextSuccessEWMA(state.SuccessEWMA, false)
		state.PerformanceUpdatedAt = &now
		state.UpdatedAt = now
		state.ProbeUntil = nil
		if state.CoolingUntil != nil && !now.Before(*state.CoolingUntil) {
			state.CoolingUntil = nil
		}

		retryAfterOK := trustedRetryAfter(now, op.retryAfter)
		switch {
		case op.isProbe:
			level := state.CooldownLevel
			if level < 0 {
				level = 0
			}
			until := now.Add(ladderCooldownDuration(cooldown, level, state.UpstreamID, now))
			state.CoolingUntil = later(state.CoolingUntil, &until)
			if retryAfterOK {
				state.CoolingUntil = later(state.CoolingUntil, op.retryAfter)
			}
			state.CooldownLevel = level
			if reason != "" {
				state.CooldownReason = reason
			}
			state.CooldownBaseSeconds = int(cooldown / time.Second)
		case isPermission:
			d := cooldown
			if d > 30*time.Second {
				d = 30 * time.Second
			}
			if d < 5*time.Second {
				d = 5 * time.Second
			}
			th := threshold
			if th < 2 {
				th = 2
			}
			if state.ConsecutiveFailures >= th {
				until := now.Add(d)
				state.CoolingUntil = later(state.CoolingUntil, &until)
			}
			if retryAfterOK {
				state.CoolingUntil = later(state.CoolingUntil, op.retryAfter)
			}
			if state.ConsecutiveFailures >= th || retryAfterOK {
				state.CooldownLevel = 0
				state.CooldownReason = CooldownReasonPermission
				state.CooldownBaseSeconds = int(d / time.Second)
			}
		default:
			if retryAfterOK {
				state.CoolingUntil = later(state.CoolingUntil, op.retryAfter)
				if reason != "" {
					state.CooldownReason = reason
				}
				state.CooldownBaseSeconds = int(cooldown / time.Second)
			} else if threshold > 0 && state.ConsecutiveFailures >= threshold {
				lateInflight := !op.startedAt.IsZero() && prevCoolingUntil != nil && op.startedAt.Before(*prevCoolingUntil)
				switch {
				case lateInflight:
					if wasCooling {
						state.CoolingUntil = later(state.CoolingUntil, prevCoolingUntil)
					}
				case wasCooling:
					d := ladderCooldownDuration(cooldown, state.CooldownLevel, state.UpstreamID, now)
					until := now.Add(d)
					state.CoolingUntil = later(state.CoolingUntil, &until)
					state.CooldownBaseSeconds = int(cooldown / time.Second)
				default:
					nextLevel := 0
					if prevCoolingUntil != nil && state.CooldownReason == reason {
						nextLevel = state.CooldownLevel + 1
						if nextLevel > maxCooldownLevel {
							nextLevel = maxCooldownLevel
						}
					}
					state.CooldownLevel = nextLevel
					state.CooldownReason = reason
					state.CooldownBaseSeconds = int(cooldown / time.Second)
					d := ladderCooldownDuration(cooldown, nextLevel, state.UpstreamID, now)
					until := now.Add(d)
					state.CoolingUntil = later(state.CoolingUntil, &until)
				}
			}
		}

		// Explicit cooldown floor (billing / min 429 / intermittent failure rate)
		// overrides consecutive-failure threshold and extends CoolingUntil.
		if op.cooldownFloor > 0 {
			until := now.Add(op.cooldownFloor)
			state.CoolingUntil = later(state.CoolingUntil, &until)
			if reason != "" {
				state.CooldownReason = reason
			}
			floorSecs := int(op.cooldownFloor / time.Second)
			if state.CooldownBaseSeconds < floorSecs {
				state.CooldownBaseSeconds = floorSecs
			}
		}

		if responded {
			u := estimateUsage(op.usage, op.metrics)
			state.Usage.InputTokens += u.InputTokens
			state.Usage.OutputTokens += u.OutputTokens
			state.Usage.CacheReadTokens += u.CacheReadTokens
			state.Usage.RequestCount++
			return u, 1, true
		}
		return domain.Usage{}, 0, false

	case opReleaseProbe:
		// Neutral release of a half-open probe lease: clear probe deadline only,
		// never touch failure counters, cooldown level, success EWMA or usage.
		state.ProbeUntil = nil
		return domain.Usage{}, 0, false

	case opResetHealth:
		state.CoolingUntil = nil
		state.ProbeUntil = nil
		state.ConsecutiveFailures = 0
		state.SuccessEWMA = nil
		state.CooldownLevel = 0
		state.CooldownReason = ""
		state.CooldownBaseSeconds = 0
		if !state.UpdatedAt.IsZero() {
			state.UpdatedAt = now
		}
		return domain.Usage{}, 0, false
	}
	return domain.Usage{}, 0, false
}

func isStaleCredentialOp(state *domain.Runtime, op localOp) bool {
	if op.suppressHealth {
		return true
	}
	return op.credentialFP != "" && state.CredentialFingerprint != "" && op.credentialFP != state.CredentialFingerprint
}

func (m *Manager) seedKnownCredentialFP(upstreamID string, state *domain.Runtime) {
	if state.CredentialFingerprint != "" {
		return
	}
	m.localMu.Lock()
	m.initLocalLocked()
	known := m.credFingerprints[upstreamID]
	m.localMu.Unlock()
	if known != "" {
		state.CredentialFingerprint = known
	}
}

func (m *Manager) applyOpInTx(ctx context.Context, tx pgx.Tx, upstreamID string, op localOp, threshold int, cooldown time.Duration, writeWindows bool) (domain.Runtime, bool, error) {
	if op.kind == opResetHealth {
		state, err := stateForUpdate(ctx, tx, upstreamID)
		if errors.Is(err, errNoRuntimeRow) {
			return domain.Runtime{UpstreamID: upstreamID}, false, nil
		}
		if err != nil {
			return domain.Runtime{}, false, err
		}
		m.seedKnownCredentialFP(upstreamID, &state)
		m.applyOpToState(&state, op, threshold, cooldown)
		if err := saveState(ctx, tx, state); err != nil {
			return domain.Runtime{}, false, err
		}
		return state, false, nil
	}
	if err := ensureState(ctx, tx, upstreamID, op.at); err != nil {
		return domain.Runtime{}, false, err
	}
	state, err := stateForUpdate(ctx, tx, upstreamID)
	if errors.Is(err, errNoRuntimeRow) {
		// Upstream deleted before/during offline queue replay: skip ops cleanly.
		return domain.Runtime{UpstreamID: upstreamID}, false, nil
	}
	if err != nil {
		return domain.Runtime{}, false, err
	}
	m.seedKnownCredentialFP(upstreamID, &state)
	if (op.kind == opFailure || op.kind == opCommittedFailure) && state.ProbeUntil != nil && state.ProbeUntil.After(op.at) {
		op.isProbe = true
	}
	staleBefore := isStaleCredentialOp(&state, op)
	winUsage, winReq, touchWin := m.applyOpToState(&state, op, threshold, cooldown)
	if err := saveState(ctx, tx, state); err != nil {
		return domain.Runtime{}, false, err
	}
	if writeWindows && touchWin {
		if err := addUsageWindows(ctx, tx, upstreamID, op.at, winUsage, winReq); err != nil {
			return domain.Runtime{}, false, err
		}
	}
	return state, op.isProbe && !staleBefore, nil
}

func (m *Manager) execOpsPG(ctx context.Context, upstreamID string, ops []localOp, threshold int, cooldown time.Duration, writeWindows bool) (domain.Runtime, bool, error) {
	qctx, cancel := context.WithTimeout(ctx, pgQueryTimeout)
	defer cancel()
	tx, err := m.Store.Pool().BeginTx(qctx, pgx.TxOptions{})
	if err != nil {
		return domain.Runtime{}, false, err
	}
	defer func() {
		rctx, rcancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer rcancel()
		_ = tx.Rollback(rctx)
	}()

	var lastState domain.Runtime
	var lastProbe bool
	for _, op := range ops {
		st, isProbe, err := m.applyOpInTx(qctx, tx, upstreamID, op, threshold, cooldown, writeWindows)
		if err != nil {
			return domain.Runtime{}, false, err
		}
		lastState, lastProbe = st, isProbe
	}
	if err := tx.Commit(qctx); err != nil {
		return domain.Runtime{}, false, err
	}
	return lastState, lastProbe, nil
}

// runWriteOp executes one mutation against PG with a bounded timeout, falling
// back to the local overlay and unflushed queue on any PG failure.
func (m *Manager) runWriteOp(ctx context.Context, upstreamID string, op localOp) (*time.Time, error) {
	if op.at.IsZero() {
		op.at = m.now()
	}
	op.at = op.at.UTC().Truncate(time.Microsecond)
	threshold, cooldown := m.cooldownConfig()
	// Sample the sliding failure-rate window once per operation before PG/local
	// dispatch so queued outage replay preserves deterministic cooling decisions.
	if floor, ok := m.sampleFailureRateWindow(upstreamID, op, threshold, cooldown); ok && floor > op.cooldownFloor {
		op.cooldownFloor = floor
	}

	m.localMu.Lock()
	m.initLocalLocked()
	if exp, ok := m.activeProbes[upstreamID]; ok && exp.After(op.at) &&
		(op.kind == opSuccess || op.kind == opFailure || op.kind == opCommittedFailure) {
		op.isProbe = true
	}
	m.localMu.Unlock()

	// Replay any outage backlog BEFORE committing this newer online op so each
	// upstream's ops apply in chronological order (an older queued success must
	// never clear a newer online failure's cooldown). Fast path is lock-free when
	// unflushedCount==0; a failed flush opens the PG breaker so the online write
	// below falls back to local enqueue instead of jumping the queue.
	if m.Store != nil {
		m.flushUnflushed(ctx)
	}

	var (
		pgErr        error
		committed    domain.Runtime
		committedPrb bool
	)
	if m.Store != nil && !m.Store.PGCircuitOpen() {
		committed, committedPrb, pgErr = m.execOpsPG(ctx, upstreamID, []localOp{op}, threshold, cooldown, false)
		if pgErr == nil {
			m.Store.NotePGSuccess()
		} else {
			m.Store.NotePGFailure(pgErr)
		}
	} else if m.Store == nil {
		pgErr = errors.New("store unavailable")
	} else {
		pgErr = errors.New("postgres circuit breaker open")
	}

	m.localMu.Lock()
	m.initLocalLocked()
	if pgErr == nil {
		if (op.isProbe || committedPrb || op.kind == opSuccess || op.kind == opReleaseProbe) && !isStaleCredentialOp(&committed, op) {
			delete(m.activeProbes, upstreamID)
			delete(m.probeLeases, upstreamID)
		}
	} else {
		localSt := m.localStates[upstreamID]
		if !isStaleCredentialOp(&localSt, op) && (op.isProbe || op.kind == opSuccess || op.kind == opReleaseProbe) {
			delete(m.activeProbes, upstreamID)
			delete(m.probeLeases, upstreamID)
		}
	}

	if pgErr == nil {
		m.addLocalWindowDeltaLocked(upstreamID, op, threshold, cooldown, op.at)
		var cooling *time.Time
		switch op.kind {
		case opResetHealth:
			st := m.localStates[upstreamID]
			st.UpstreamID = upstreamID
			m.applyOpToState(&st, op, threshold, cooldown)
			m.localStates[upstreamID] = st
		default:
			if len(m.unflushed[upstreamID]) == 0 {
				m.localStates[upstreamID] = cloneRuntime(committed)
				cooling = committed.CoolingUntil
			} else {
				st := cloneRuntime(m.localStates[upstreamID])
				st.UpstreamID = upstreamID
				_, _, _ = m.applyOpToState(&st, op, threshold, cooldown)
				m.localStates[upstreamID] = st
				cooling = st.CoolingUntil
			}
		}
		m.localMu.Unlock()
		// Online window observations are batched locally; replayed outage ops
		// write windows inside their replay transaction instead.
		if u, req, touchWin := applyPureWindowDelta(op, threshold, cooldown); touchWin {
			m.addPendingWindows(upstreamID, op.at, u, req)
		}
		// Best-effort drain of any backlog now that PG responded.
		m.flushUnflushed(ctx)
		if op.kind == opResetHealth {
			return nil, nil
		}
		if cooling == nil {
			return nil, nil
		}
		c := cooling.UTC().Truncate(time.Microsecond)
		return &c, nil
	}

	// PG failure: enqueue deterministic op and apply to local mirror.
	m.unflushed[upstreamID] = append(m.unflushed[upstreamID], op)
	m.unflushedCount.Add(1)
	st := cloneRuntime(m.localStates[upstreamID])
	st.UpstreamID = upstreamID
	_, _, _ = m.applyOpToState(&st, op, threshold, cooldown)
	m.localStates[upstreamID] = st
	m.addLocalWindowDeltaLocked(upstreamID, op, threshold, cooldown, op.at)
	cooling := cloneTime(st.CoolingUntil)
	m.localMu.Unlock()
	return cooling, nil
}

func (m *Manager) flushUnflushed(ctx context.Context) bool {
	// Lock-free fast path when no outage backlog exists: avoids hammering flushMu
	// on every hot-path state read and every online write.
	if m.unflushedCount.Load() == 0 {
		return true
	}
	m.flushMu.Lock()
	defer m.flushMu.Unlock()
	m.localMu.Lock()
	if len(m.unflushed) == 0 || m.Store == nil {
		m.localMu.Unlock()
		return true
	}
	ids := make([]string, 0, len(m.unflushed))
	for id, ops := range m.unflushed {
		if len(ops) > 0 {
			ids = append(ids, id)
		}
	}
	m.localMu.Unlock()
	sort.Strings(ids)
	for _, id := range ids {
		if ctx.Err() != nil {
			return false
		}
		if !m.flushUpstream(ctx, id) {
			return false
		}
	}
	return true
}

// flushUpstream drains queued ops for one upstream in bounded transactions.
// Replay deliberately does not short-circuit on PGCircuitOpen(): a committed
// batch calls NotePGSuccess and closes the shared breaker on recovery, whereas
// the first failed batch stops this pass before touching any further upstream.
func (m *Manager) flushUpstream(ctx context.Context, upstreamID string) bool {
	if m.Store == nil {
		return true
	}
	threshold, cooldown := m.cooldownConfig()
	for ctx.Err() == nil {
		m.localMu.Lock()
		queued := m.unflushed[upstreamID]
		n := len(queued)
		if n > flushBatchSize {
			n = flushBatchSize
		}
		batch := append([]localOp(nil), queued[:n]...)
		m.localMu.Unlock()
		if n == 0 {
			return true
		}
		// Commit bounded batches so each transaction fits within pgQueryTimeout.
		// Stop on the first failure and keep the uncommitted tail queued; never
		// blindly retry an uncertain commit or re-apply committed prefixes.
		if _, _, err := m.execOpsPG(ctx, upstreamID, batch, threshold, cooldown, true); err != nil {
			m.Store.NotePGFailure(err)
			return false
		}
		m.Store.NotePGSuccess()
		m.localMu.Lock()
		current := m.unflushed[upstreamID]
		removed := n
		if len(current) <= n {
			removed = len(current)
			delete(m.unflushed, upstreamID)
		} else {
			m.unflushed[upstreamID] = current[n:]
		}
		m.unflushedCount.Add(-int64(removed))
		m.localMu.Unlock()

		// Replay wrote window deltas straight to PG; invalidate routing window cache.
		m.winMu.Lock()
		m.routingWinSnap = nil
		m.winMu.Unlock()
	}
	return false
}

// rotateLocalWindowsLocked drops cached minute/day window values when the
// corresponding wall-clock window rolls over.
func (m *Manager) rotateLocalWindowsLocked(now time.Time) {
	minute := now.UTC().Truncate(time.Minute)
	day := now.UTC().Truncate(24 * time.Hour)
	if !m.localWindowsMin.IsZero() && !m.localWindowsMin.Equal(minute) {
		for id, w := range m.localWindows {
			w.Minute = nil
			m.localWindows[id] = w
		}
	}
	if !m.localWindowsDay.IsZero() && !m.localWindowsDay.Equal(day) {
		for id, w := range m.localWindows {
			w.Day = nil
			m.localWindows[id] = w
		}
	}
	m.localWindowsMin = minute
	m.localWindowsDay = day
}

func (m *Manager) addLocalWindowDeltaLocked(upstreamID string, op localOp, threshold int, cooldown time.Duration, now time.Time) {
	m.rotateLocalWindowsLocked(now)
	overlayWindowDelta(m.localWindows, upstreamID, op, threshold, cooldown, now)
}

func overlayWindowDelta(windows map[string]UsageWindows, upstreamID string, op localOp, threshold int, cooldown time.Duration, now time.Time) {
	u, req, ok := applyPureWindowDelta(op, threshold, cooldown)
	if !ok {
		return
	}
	minute := now.UTC().Truncate(time.Minute)
	day := now.UTC().Truncate(24 * time.Hour)
	w := windows[upstreamID]
	if op.at.UTC().Truncate(time.Minute).Equal(minute) {
		base := domain.Usage{}
		if w.Minute != nil {
			base = *w.Minute
		}
		base.InputTokens += u.InputTokens
		base.OutputTokens += u.OutputTokens
		base.CacheReadTokens += u.CacheReadTokens
		base.RequestCount += req
		w.Minute = &base
	}
	if op.at.UTC().Truncate(24 * time.Hour).Equal(day) {
		base := domain.Usage{}
		if w.Day != nil {
			base = *w.Day
		}
		base.InputTokens += u.InputTokens
		base.OutputTokens += u.OutputTokens
		base.CacheReadTokens += u.CacheReadTokens
		base.RequestCount += req
		w.Day = &base
	}
	windows[upstreamID] = w
}

func applyPureWindowDelta(op localOp, threshold int, cooldown time.Duration) (domain.Usage, int64, bool) {
	// Window deltas returned by applyOpToState depend only on op, not prior state.
	m := &Manager{}
	var st domain.Runtime
	u, req, ok := m.applyOpToState(&st, op, threshold, cooldown)
	return u, req, ok
}

func (m *Manager) readRuntimePG(ctx context.Context) (map[string]domain.Runtime, error) {
	rows, err := m.Store.Pool().Query(ctx, `SELECT upstream_id, cooling_until, consecutive_failures,
		input_tokens, output_tokens, cache_read_tokens, request_count, ttft_ewma_ms,
		throughput_ewma_tps, last_ttft_ms, last_throughput_tps, latency_samples,
		throughput_samples, performance_updated_at, updated_at, success_ewma, probe_until,
		cooldown_level, cooldown_reason, cooldown_base_seconds, credential_fingerprint
		FROM upstream_runtime`)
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
			&state.ThroughputSamples, &state.PerformanceUpdatedAt, &state.UpdatedAt, &state.SuccessEWMA, &state.ProbeUntil,
			&state.CooldownLevel, &state.CooldownReason, &state.CooldownBaseSeconds, &state.CredentialFingerprint); err != nil {
			return nil, err
		}
		state.TTFTEWMA = durationFromMilliseconds(ttftEWMAms)
		state.LastTTFT = durationFromMilliseconds(lastTTFTms)
		state.UpdatedAt = state.UpdatedAt.UTC()
		state.CoolingUntil = utcTimePtr(state.CoolingUntil)
		state.ProbeUntil = utcTimePtr(state.ProbeUntil)
		state.PerformanceUpdatedAt = utcTimePtr(state.PerformanceUpdatedAt)
		state.SuccessEWMA = cloneFloat(state.SuccessEWMA)
		states[state.UpstreamID] = state
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return states, nil
}

func (m *Manager) readWindowsPG(ctx context.Context, now time.Time) (map[string]UsageWindows, error) {
	minute := now.UTC().Truncate(time.Minute)
	day := now.UTC().Truncate(24 * time.Hour)
	rows, err := m.Store.Pool().Query(ctx, `SELECT upstream_id, window_kind, input_tokens,
		output_tokens, cache_read_tokens, request_count FROM upstream_usage_windows
		WHERE (window_kind = 'minute' AND window_start = $1)
		OR (window_kind = 'day' AND window_start = $2)`, minute, day)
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
			u := usage
			window.Minute = &u
		case "day":
			u := usage
			window.Day = &u
		}
		windows[upstreamID] = window
	}
	return windows, rows.Err()
}

func (m *Manager) decorateHalfOpen(state *domain.Runtime, threshold int, now time.Time, leases map[string]time.Time) {
	state.HalfOpen = false
	if lease, ok := leases[state.UpstreamID]; ok && lease.After(now) {
		if state.ProbeUntil == nil || lease.After(*state.ProbeUntil) {
			p := lease.UTC().Truncate(time.Microsecond)
			state.ProbeUntil = &p
		}
	}
	if state.CoolingUntil != nil && state.CoolingUntil.After(now) {
		return
	}
	wasCooled := state.CoolingUntil != nil || (threshold > 0 && state.ConsecutiveFailures >= threshold)
	if !wasCooled {
		return
	}
	if state.ProbeUntil != nil && state.ProbeUntil.After(now) {
		p := state.ProbeUntil.UTC().Truncate(time.Microsecond)
		state.ProbeUntil = &p
		c := p
		state.CoolingUntil = &c
		return
	}
	state.HalfOpen = true
}

func (m *Manager) States(ctx context.Context) (map[string]domain.Runtime, error) {
	now := m.now()
	flushedOps := m.flushUnflushed(ctx)
	m.winFlushMu.Lock()
	// Window flush failure does not make PG state unreadable: pendingWindows (or
	// localWindows on !pgOK) already accounts for every uncommitted window delta,
	// and reading PG here lets a recovered database close the shared breaker.
	m.flushPendingWindowsLocked(ctx)
	skipPGRead := !flushedOps && ctx.Err() == nil
	threshold, cooldown := m.cooldownConfig()

	var pgStates map[string]domain.Runtime
	var pgWindows map[string]UsageWindows
	var pendingWindows map[windowBucketKey]domain.Usage
	pgOK := false
	if m.Store != nil && !skipPGRead {
		qctx, cancel := context.WithTimeout(ctx, pgQueryTimeout)
		s, sErr := m.readRuntimePG(qctx)
		var w map[string]UsageWindows
		var wErr error
		if sErr == nil {
			w, wErr = m.readWindowsPG(qctx, now)
		}
		cancel()
		if sErr == nil && wErr == nil {
			pgStates, pgWindows, pgOK = s, w, true
			pendingWindows = m.pendingWindowsSnapshot()
			m.Store.NotePGSuccess()
		} else if sErr != nil {
			m.Store.NotePGFailure(sErr)
		} else {
			m.Store.NotePGFailure(wErr)
		}
	}
	m.winFlushMu.Unlock()

	m.localMu.Lock()
	m.initLocalLocked()
	m.rotateLocalWindowsLocked(now)
	var (
		effStates  map[string]domain.Runtime
		effWindows map[string]UsageWindows
	)
	if pgOK {
		effStates = cloneRuntimeMap(pgStates)
		for upstreamID, ops := range m.unflushed {
			st := cloneRuntime(effStates[upstreamID])
			st.UpstreamID = upstreamID
			for _, op := range ops {
				m.applyOpToState(&st, op, threshold, cooldown)
			}
			effStates[upstreamID] = st
		}
		effWindows = cloneWindowsMap(pgWindows)
		overlayPendingWindows(effWindows, pendingWindows, now)
		for upstreamID, ops := range m.unflushed {
			for _, op := range ops {
				overlayWindowDelta(effWindows, upstreamID, op, threshold, cooldown, now)
			}
		}
	} else {
		// During PG outage m.localStates/m.localWindows already accumulate every
		// unflushed op incrementally in runWriteOp; never replay unflushed again.
		effStates = cloneRuntimeMap(m.localStates)
		effWindows = cloneWindowsMap(m.localWindows)
	}
	leases := make(map[string]time.Time, len(m.probeLeases))
	for id, exp := range m.probeLeases {
		if exp.After(now) {
			leases[id] = exp
		}
	}
	m.localMu.Unlock()

	inflight := m.InflightSnapshot()
	states := make(map[string]domain.Runtime, len(effStates)+len(inflight))
	for id, st := range effStates {
		st.UpstreamID = id
		m.decorateHalfOpen(&st, threshold, now, leases)
		if u, ok := effWindows[id]; ok {
			st.WindowUsage = cloneUsagePtr(u.Minute)
		}
		states[id] = st
	}
	for id, count := range inflight {
		st := states[id]
		st.UpstreamID = id
		st.Inflight = count
		states[id] = st
	}
	return states, nil
}

func (m *Manager) CurrentUsageWindows(ctx context.Context) (map[string]UsageWindows, error) {
	now := m.now()
	flushedOps := m.flushUnflushed(ctx)
	m.winFlushMu.Lock()
	// Window flush failure does not make PG state unreadable: pendingWindows (or
	// localWindows on !pgOK) already accounts for every uncommitted window delta,
	// and reading PG here lets a recovered database close the shared breaker.
	m.flushPendingWindowsLocked(ctx)
	skipPGRead := !flushedOps && ctx.Err() == nil
	threshold, cooldown := m.cooldownConfig()

	var pgWindows map[string]UsageWindows
	var pendingWindows map[windowBucketKey]domain.Usage
	pgOK := false
	if m.Store != nil && !skipPGRead && !m.Store.PGCircuitOpen() {
		qctx, cancel := context.WithTimeout(ctx, pgQueryTimeout)
		w, err := m.readWindowsPG(qctx, now)
		cancel()
		if err == nil {
			pgWindows, pgOK = w, true
			pendingWindows = m.pendingWindowsSnapshot()
			m.Store.NotePGSuccess()
		} else {
			m.Store.NotePGFailure(err)
		}
	}
	m.winFlushMu.Unlock()

	m.localMu.Lock()
	defer m.localMu.Unlock()
	m.initLocalLocked()
	m.rotateLocalWindowsLocked(now)
	var eff map[string]UsageWindows
	if pgOK {
		eff = cloneWindowsMap(pgWindows)
		overlayPendingWindows(eff, pendingWindows, now)
		for upstreamID, ops := range m.unflushed {
			for _, op := range ops {
				overlayWindowDelta(eff, upstreamID, op, threshold, cooldown, now)
			}
		}
	} else {
		eff = cloneWindowsMap(m.localWindows)
	}
	return eff, nil
}

// CurrentQuotaUsage returns current window usage with in-flight token
// reservations merged into both Minute and Day input tokens (windowTokens sums
// input+output tokens for quota decisions).
func (m *Manager) CurrentQuotaUsage(ctx context.Context) (map[string]UsageWindows, error) {
	windows, _ := m.CurrentUsageWindows(ctx)
	return mergeReservedIntoWindows(windows, m.ReservedTokensSnapshot()), nil
}

// ClaimHalfOpenProbe atomically acquires the half-open single-probe lease via PG
// and mirrors it locally so in-process callers never race during PG flaps.
func (m *Manager) ClaimHalfOpenProbe(ctx context.Context, upstreamID string) (bool, error) {
	now := m.now()
	probeUntil := now.Add(HalfOpenProbeLease)

	m.localMu.Lock()
	m.initLocalLocked()
	if exp, ok := m.probeLeases[upstreamID]; ok && exp.After(now) {
		m.localMu.Unlock()
		return false, nil
	}
	m.localMu.Unlock()

	if m.Store != nil && !m.Store.PGCircuitOpen() {
		qctx, cancel := context.WithTimeout(ctx, pgQueryTimeout)
		var got *time.Time
		err := m.Store.Pool().QueryRow(qctx, `UPDATE upstream_runtime
			SET probe_until = $2, updated_at = $3
			WHERE upstream_id = $1
			  AND (cooling_until IS NULL OR cooling_until <= $3)
			  AND (probe_until IS NULL OR probe_until <= $3)
			RETURNING probe_until`, upstreamID, probeUntil, now).Scan(&got)
		if err == nil {
			cancel()
			m.Store.NotePGSuccess()
			m.localMu.Lock()
			m.probeLeases[upstreamID] = probeUntil
			m.activeProbes[upstreamID] = probeUntil
			m.localMu.Unlock()
			return true, nil
		}
		if errors.Is(err, pgx.ErrNoRows) {
			tag, insErr := m.Store.Pool().Exec(qctx, `INSERT INTO upstream_runtime
				(upstream_id, probe_until, updated_at) VALUES ($1, $2, $3)
				ON CONFLICT (upstream_id) DO NOTHING`, upstreamID, probeUntil, now)
			cancel()
			if insErr == nil {
				m.Store.NotePGSuccess()
			}
			if insErr == nil && tag.RowsAffected() == 1 {
				m.localMu.Lock()
				m.probeLeases[upstreamID] = probeUntil
				m.activeProbes[upstreamID] = probeUntil
				m.localMu.Unlock()
				return true, nil
			}
			return false, nil
		}
		cancel()
	}

	// PG failure: local lease fallback.
	m.localMu.Lock()
	defer m.localMu.Unlock()
	m.initLocalLocked()
	if exp, ok := m.probeLeases[upstreamID]; ok && exp.After(now) {
		return false, nil
	}
	m.probeLeases[upstreamID] = probeUntil
	m.activeProbes[upstreamID] = probeUntil
	return true, nil
}

// FailureContext carries attempt provenance for cooldown attribution. All
// timestamps and fingerprints are captured at request/attempt start so queued
// ops replay deterministically across PG outages and credential changes.
type FailureContext struct {
	Reason       string
	StartedAt    time.Time
	CredentialFP string
	// CooldownFloor, when > 0, immediately cools the upstream for at least this
	// duration regardless of consecutive-failure threshold (billing / min 429).
	CooldownFloor time.Duration
}

func legacyFailureContext(permissionClass bool) FailureContext {
	if permissionClass {
		return FailureContext{Reason: CooldownReasonPermission}
	}
	return FailureContext{}
}

func (m *Manager) RecordCommittedFailure(ctx context.Context, upstreamID string, usage domain.Usage, metrics domain.AttemptMetrics, retryAfter *time.Time, permissionClass bool) (coolingUntil *time.Time, err error) {
	return m.RecordCommittedFailureWithContext(ctx, upstreamID, usage, metrics, retryAfter, legacyFailureContext(permissionClass))
}

func (m *Manager) RecordCommittedFailureWithContext(ctx context.Context, upstreamID string, usage domain.Usage, metrics domain.AttemptMetrics, retryAfter *time.Time, fctx FailureContext) (coolingUntil *time.Time, err error) {
	return m.runWriteOp(ctx, upstreamID, localOp{
		kind: opCommittedFailure, at: m.now(), usage: usage, metrics: metrics,
		retryAfter: retryAfter, responded: true, permissionClass: fctx.Reason == CooldownReasonPermission,
		reason: fctx.Reason, startedAt: fctx.StartedAt, credentialFP: fctx.CredentialFP,
		cooldownFloor: fctx.CooldownFloor,
	})
}

// RecordFailureClass records a failed attempt (committed or withheld) with
// explicit token-estimating metrics and permission-class cooldown separation.
func (m *Manager) RecordFailureClass(ctx context.Context, upstreamID string, usage domain.Usage, metrics domain.AttemptMetrics, retryAfter *time.Time, responded bool, permissionClass bool) (coolingUntil *time.Time, err error) {
	return m.RecordFailureWithContext(ctx, upstreamID, usage, metrics, retryAfter, responded, legacyFailureContext(permissionClass))
}

func (m *Manager) RecordFailureWithContext(ctx context.Context, upstreamID string, usage domain.Usage, metrics domain.AttemptMetrics, retryAfter *time.Time, responded bool, fctx FailureContext) (coolingUntil *time.Time, err error) {
	return m.runWriteOp(ctx, upstreamID, localOp{
		kind: opFailure, at: m.now(), usage: usage, metrics: metrics,
		retryAfter: retryAfter, responded: responded, permissionClass: fctx.Reason == CooldownReasonPermission,
		reason: fctx.Reason, startedAt: fctx.StartedAt, credentialFP: fctx.CredentialFP,
		cooldownFloor: fctx.CooldownFloor,
	})
}

// NoteCredentialChanged drops local probe leases and mirrored cooldown state
// after the upstream credential fingerprint changed, and marks queued failure
// ops so replay only accounts their observed usage without re-cooling the new key.
func (m *Manager) NoteCredentialChanged(upstreamID string, fingerprint string) {
	m.localMu.Lock()
	m.initLocalLocked()
	delete(m.probeLeases, upstreamID)
	delete(m.activeProbes, upstreamID)
	if fingerprint != "" {
		m.credFingerprints[upstreamID] = fingerprint
	}
	st := m.localStates[upstreamID]
	st.UpstreamID = upstreamID
	st.CoolingUntil = nil
	st.ProbeUntil = nil
	st.ConsecutiveFailures = 0
	st.SuccessEWMA = nil
	st.CooldownLevel = 0
	st.CooldownReason = ""
	st.CooldownBaseSeconds = 0
	st.CredentialFingerprint = fingerprint
	m.localStates[upstreamID] = st
	ops := m.unflushed[upstreamID]
	for i := range ops {
		if ops[i].kind == opFailure || ops[i].kind == opCommittedFailure {
			ops[i].suppressHealth = true
		}
	}
	if len(ops) > 0 {
		m.unflushed[upstreamID] = ops
	}
	m.localMu.Unlock()
	m.clearFailureRateWindow(upstreamID)
}

// ReleaseHalfOpenProbe releases a held half-open probe lease after a non-fault
// termination (client cancel, local parameter failure, or health-neutral client
// error) without altering failure counters, cooldown level, or success EWMA.
func (m *Manager) ReleaseHalfOpenProbe(ctx context.Context, upstreamID string) error {
	if upstreamID == "" {
		return nil
	}
	_, err := m.runWriteOp(ctx, upstreamID, localOp{
		kind: opReleaseProbe, at: m.now(),
	})
	return err
}

func (m *Manager) RecordUsageOnly(ctx context.Context, upstreamID string, usage domain.Usage, metrics domain.AttemptMetrics) error {
	_, err := m.runWriteOp(ctx, upstreamID, localOp{
		kind: opUsageOnly, at: m.now(), usage: usage, metrics: metrics,
	})
	return err
}

func utcTimePtr(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	utc := value.UTC()
	return &utc
}

func cloneTime(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	v := *value
	return &v
}

func cloneFloat(value *float64) *float64 {
	if value == nil {
		return nil
	}
	v := *value
	return &v
}

func cloneDuration(value *time.Duration) *time.Duration {
	if value == nil {
		return nil
	}
	v := *value
	return &v
}

func cloneUsagePtr(value *domain.Usage) *domain.Usage {
	if value == nil {
		return nil
	}
	v := *value
	return &v
}

func cloneRuntime(state domain.Runtime) domain.Runtime {
	out := state
	out.CoolingUntil = cloneTime(state.CoolingUntil)
	out.ProbeUntil = cloneTime(state.ProbeUntil)
	out.TTFTEWMA = cloneDuration(state.TTFTEWMA)
	out.ThroughputEWMA = cloneFloat(state.ThroughputEWMA)
	out.LastTTFT = cloneDuration(state.LastTTFT)
	out.LastThroughputTPS = cloneFloat(state.LastThroughputTPS)
	out.PerformanceUpdatedAt = cloneTime(state.PerformanceUpdatedAt)
	out.WindowUsage = cloneUsagePtr(state.WindowUsage)
	out.SuccessEWMA = cloneFloat(state.SuccessEWMA)
	return out
}

func cloneRuntimeMap(in map[string]domain.Runtime) map[string]domain.Runtime {
	out := make(map[string]domain.Runtime, len(in))
	for id, st := range in {
		out[id] = cloneRuntime(st)
	}
	return out
}

func cloneWindowsMap(in map[string]UsageWindows) map[string]UsageWindows {
	out := make(map[string]UsageWindows, len(in))
	for id, w := range in {
		out[id] = UsageWindows{Minute: cloneUsagePtr(w.Minute), Day: cloneUsagePtr(w.Day)}
	}
	return out
}
