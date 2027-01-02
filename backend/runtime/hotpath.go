package runtime

import (
	"context"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

const (
	inflightShardCount  = 32
	windowFlushInterval = 250 * time.Millisecond
	routingWindowsTTL   = 250 * time.Millisecond
)

type inflightCounters struct {
	count  atomic.Int64
	tokens atomic.Int64
}

type inflightShard struct {
	mu      sync.RWMutex
	entries map[string]*inflightCounters
}

func runtimeFNV1a32(s string) uint32 {
	h := uint32(2166136261)
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return h
}

func (m *Manager) inflightShardFor(upstreamID string) *inflightShard {
	return &m.inflightShards[runtimeFNV1a32(upstreamID)%inflightShardCount]
}

// inflightCountersFor returns a stable per-upstream counter pointer. Entries are
// never deleted from the shard map so lock-free atomic Add after RUnlock never
// races with entry recreation (no ABA on counter addresses).
func (m *Manager) inflightCountersFor(upstreamID string) *inflightCounters {
	sh := m.inflightShardFor(upstreamID)
	sh.mu.RLock()
	c := sh.entries[upstreamID]
	sh.mu.RUnlock()
	if c != nil {
		return c
	}
	sh.mu.Lock()
	if sh.entries == nil {
		sh.entries = make(map[string]*inflightCounters)
	}
	c = sh.entries[upstreamID]
	if c == nil {
		c = &inflightCounters{}
		sh.entries[upstreamID] = c
	}
	sh.mu.Unlock()
	return c
}

// BeginAttemptWithReservation reserves in-flight concurrency and estimated
// tokens; release is idempotent and decrements both atomically.
func (m *Manager) BeginAttemptWithReservation(upstreamID string, estimatedTokens int64) (release func()) {
	if estimatedTokens < 0 {
		estimatedTokens = 0
	}
	c := m.inflightCountersFor(upstreamID)
	c.count.Add(1)
	c.tokens.Add(estimatedTokens)

	var once sync.Once
	return func() {
		once.Do(func() {
			c.count.Add(-1)
			c.tokens.Add(-estimatedTokens)
		})
	}
}

func (m *Manager) ReservedTokensSnapshot() map[string]int64 {
	snapshot := make(map[string]int64)
	for i := range m.inflightShards {
		sh := &m.inflightShards[i]
		sh.mu.RLock()
		for upstreamID, c := range sh.entries {
			if tokens := c.tokens.Load(); tokens > 0 {
				snapshot[upstreamID] = tokens
			}
		}
		sh.mu.RUnlock()
	}
	return snapshot
}

type windowBucketKey struct {
	upstreamID string
	kind       string
	start      time.Time
}

type routingWindowsSnapshot struct {
	windows map[string]UsageWindows
	at      time.Time
}

// addPendingWindows aggregates pure window deltas locally by their originating
// UTC minute/day bucket so the 250ms batch writer never attributes tokens to the
// flush-time bucket and never overwrites another instance's counters.
func (m *Manager) addPendingWindows(upstreamID string, at time.Time, u domain.Usage, req int64) {
	minuteStart := at.UTC().Truncate(time.Minute)
	dayStart := at.UTC().Truncate(24 * time.Hour)
	m.winMu.Lock()
	if m.winClosed {
		m.winMu.Unlock()
		return
	}
	if m.pendingWindows == nil {
		m.pendingWindows = make(map[windowBucketKey]domain.Usage)
	}
	for _, bucket := range []struct {
		kind  string
		start time.Time
	}{{"minute", minuteStart}, {"day", dayStart}} {
		k := windowBucketKey{upstreamID: upstreamID, kind: bucket.kind, start: bucket.start}
		cur := m.pendingWindows[k]
		cur.InputTokens += u.InputTokens
		cur.OutputTokens += u.OutputTokens
		cur.CacheReadTokens += u.CacheReadTokens
		cur.RequestCount += req
		m.pendingWindows[k] = cur
	}
	startTicker := !m.winTickerRunning
	var stop chan struct{}
	var done chan struct{}
	if startTicker {
		m.winTickerRunning = true
		stop = make(chan struct{})
		done = make(chan struct{})
		m.winTickerStop = stop
		m.winTickerDone = done
	}
	m.winMu.Unlock()
	if startTicker {
		go m.runWindowFlushTicker(stop, done)
	}
}

// Close stops the background window flush ticker, waits for its in-flight tick to
// finish (bounded by PG timeout), then performs one best-effort final flush so
// shutdown or store cleanup never leaves a goroutine writing to a closed pool.
// Idempotent and safe to call multiple times.
func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.winMu.Lock()
	if m.winClosed {
		m.winMu.Unlock()
		return
	}
	m.winClosed = true
	stop := m.winTickerStop
	done := m.winTickerDone
	if stop != nil {
		close(stop)
	}
	m.winMu.Unlock()

	if done != nil {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	m.flushPendingWindows(ctx)
	cancel()
}

// NoteUpstreamDeleted drops in-memory unflushed ops, pending window deltas and
// failure-rate samples for a deleted upstream so they never become permanent
// poison rows failing FK constraints and repeatedly tripping the PG breaker.
// localMu and winMu are acquired sequentially and never nested.
func (m *Manager) NoteUpstreamDeleted(upstreamID string) {
	if upstreamID == "" {
		return
	}
	m.localMu.Lock()
	if ops, ok := m.unflushed[upstreamID]; ok {
		m.unflushedCount.Add(-int64(len(ops)))
		delete(m.unflushed, upstreamID)
	}
	m.localMu.Unlock()

	m.winMu.Lock()
	for k := range m.pendingWindows {
		if k.upstreamID == upstreamID {
			delete(m.pendingWindows, k)
		}
	}
	m.routingWinSnap = nil
	m.winMu.Unlock()

	m.clearFailureRateWindow(upstreamID)
}

func (m *Manager) runWindowFlushTicker(stop <-chan struct{}, done chan struct{}) {
	ticker := time.NewTicker(windowFlushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			m.winMu.Lock()
			m.winTickerRunning = false
			m.winMu.Unlock()
			close(done)
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), pgQueryTimeout)
			m.flushPendingWindows(ctx)
			cancel()

			if m.finishWindowTickerIfIdle() {
				close(done)
				return
			}
		}
	}
}

// finishWindowTickerIfIdle atomically checks that no pending buckets remain and
// clears winTickerRunning in the same critical section so addPendingWindows never
// observes running=true on a ticker that is already exiting.
func (m *Manager) finishWindowTickerIfIdle() bool {
	m.winMu.Lock()
	defer m.winMu.Unlock()
	if len(m.pendingWindows) == 0 {
		m.winTickerRunning = false
		return true
	}
	return false
}

func (m *Manager) flushPendingWindows(ctx context.Context) bool {
	m.winFlushMu.Lock()
	defer m.winFlushMu.Unlock()
	return m.flushPendingWindowsLocked(ctx)
}

// flushPendingWindowsLocked requires winFlushMu to be held. It snapshots current
// pending buckets without removing them, commits one additive upsert batch, and
// only then subtracts exactly the committed amounts under winMu. Concurrent
// increments arriving during the PG transaction stay in pendingWindows, and a
// failed transaction leaves the map untouched (nothing to merge back, nothing
// lost).
func (m *Manager) flushPendingWindowsLocked(ctx context.Context) bool {
	m.winMu.Lock()
	if len(m.pendingWindows) == 0 {
		m.winMu.Unlock()
		return true
	}
	batch := make(map[windowBucketKey]domain.Usage, len(m.pendingWindows))
	for k, u := range m.pendingWindows {
		batch[k] = u
	}
	m.winMu.Unlock()

	if m.Store == nil || m.Store.PGCircuitOpen() {
		return false
	}
	if err := m.upsertWindowBatch(ctx, batch); err != nil {
		m.Store.NotePGFailure(err)
		return false
	}
	m.Store.NotePGSuccess()

	m.winMu.Lock()
	for k, committed := range batch {
		cur, ok := m.pendingWindows[k]
		if !ok {
			continue
		}
		cur.InputTokens -= committed.InputTokens
		cur.OutputTokens -= committed.OutputTokens
		cur.CacheReadTokens -= committed.CacheReadTokens
		cur.RequestCount -= committed.RequestCount
		if cur == (domain.Usage{}) {
			delete(m.pendingWindows, k)
		} else {
			m.pendingWindows[k] = cur
		}
	}
	// Invalidate cached PG window base after commit + subtraction so readers
	// never see committed rows missing from both cache and pendingWindows.
	m.routingWinSnap = nil
	m.winMu.Unlock()
	return true
}

func (m *Manager) upsertWindowBatch(ctx context.Context, batch map[windowBucketKey]domain.Usage) error {
	keys := make([]windowBucketKey, 0, len(batch))
	for k := range batch {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].upstreamID != keys[j].upstreamID {
			return keys[i].upstreamID < keys[j].upstreamID
		}
		if keys[i].kind != keys[j].kind {
			return keys[i].kind < keys[j].kind
		}
		return keys[i].start.Before(keys[j].start)
	})

	ids := make([]string, 0, len(keys))
	kinds := make([]string, 0, len(keys))
	starts := make([]time.Time, 0, len(keys))
	inputs := make([]int64, 0, len(keys))
	outputs := make([]int64, 0, len(keys))
	caches := make([]int64, 0, len(keys))
	requests := make([]int64, 0, len(keys))
	for _, k := range keys {
		u := batch[k]
		ids = append(ids, k.upstreamID)
		kinds = append(kinds, k.kind)
		starts = append(starts, k.start)
		inputs = append(inputs, u.InputTokens)
		outputs = append(outputs, u.OutputTokens)
		caches = append(caches, u.CacheReadTokens)
		requests = append(requests, u.RequestCount)
	}

	qctx, cancel := context.WithTimeout(ctx, pgQueryTimeout)
	defer cancel()
	tx, err := m.Store.Pool().BeginTx(qctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() {
		rctx, rcancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer rcancel()
		_ = tx.Rollback(rctx)
	}()

	// Lock referenced parent rows FOR KEY SHARE inside this transaction so a concurrent
	// DELETE upstream blocks until commit instead of racing us into FK 23503 after the join.
	lockRows, err := tx.Query(qctx, `SELECT id FROM upstreams WHERE id = ANY($1::text[]) FOR KEY SHARE`, ids)
	if err != nil {
		return err
	}
	for lockRows.Next() {
		var id string
		if err := lockRows.Scan(&id); err != nil {
			lockRows.Close()
			return err
		}
	}
	if err := lockRows.Err(); err != nil {
		lockRows.Close()
		return err
	}
	lockRows.Close()

	if _, err := tx.Exec(qctx, `INSERT INTO upstream_usage_windows
		(upstream_id, window_kind, window_start, input_tokens, output_tokens, cache_read_tokens, request_count)
		SELECT v.upstream_id, v.window_kind, v.window_start, v.input_tokens, v.output_tokens, v.cache_read_tokens, v.request_count
		FROM UNNEST($1::text[], $2::text[], $3::timestamptz[], $4::bigint[], $5::bigint[], $6::bigint[], $7::bigint[])
			AS v(upstream_id, window_kind, window_start, input_tokens, output_tokens, cache_read_tokens, request_count)
		INNER JOIN upstreams u ON u.id = v.upstream_id
		ON CONFLICT(upstream_id, window_kind, window_start) DO UPDATE SET
		input_tokens = upstream_usage_windows.input_tokens + excluded.input_tokens,
		output_tokens = upstream_usage_windows.output_tokens + excluded.output_tokens,
		cache_read_tokens = upstream_usage_windows.cache_read_tokens + excluded.cache_read_tokens,
		request_count = upstream_usage_windows.request_count + excluded.request_count`,
		ids, kinds, starts, inputs, outputs, caches, requests); err != nil {
		return err
	}
	return tx.Commit(qctx)
}

func (m *Manager) pendingWindowsSnapshot() map[windowBucketKey]domain.Usage {
	m.winMu.Lock()
	defer m.winMu.Unlock()
	out := make(map[windowBucketKey]domain.Usage, len(m.pendingWindows))
	for k, u := range m.pendingWindows {
		out[k] = u
	}
	return out
}

// overlayPendingWindows adds unflushed batch deltas that belong to the current
// UTC minute/day buckets, mirroring readWindowsPG's current-window filter.
func overlayPendingWindows(windows map[string]UsageWindows, pending map[windowBucketKey]domain.Usage, now time.Time) {
	minute := now.UTC().Truncate(time.Minute)
	day := now.UTC().Truncate(24 * time.Hour)
	for k, delta := range pending {
		w := windows[k.upstreamID]
		switch {
		case k.kind == "minute" && k.start.Equal(minute):
			base := domain.Usage{}
			if w.Minute != nil {
				base = *w.Minute
			}
			base.InputTokens += delta.InputTokens
			base.OutputTokens += delta.OutputTokens
			base.CacheReadTokens += delta.CacheReadTokens
			base.RequestCount += delta.RequestCount
			w.Minute = &base
		case k.kind == "day" && k.start.Equal(day):
			base := domain.Usage{}
			if w.Day != nil {
				base = *w.Day
			}
			base.InputTokens += delta.InputTokens
			base.OutputTokens += delta.OutputTokens
			base.CacheReadTokens += delta.CacheReadTokens
			base.RequestCount += delta.RequestCount
			w.Day = &base
		default:
			continue
		}
		windows[k.upstreamID] = w
	}
}

// StatesForRouting reads upstream_runtime fresh from PG (cooling and half-open
// state must never be served stale) without taking flushMu or querying
// upstream_usage_windows: gateway quota selection supplies Usage from
// QuotaUsageForRouting for every windowed upstream. WindowUsage is intentionally
// left nil; unflushed outage ops, probe leases and in-flight counts are overlaid.
func (m *Manager) StatesForRouting(ctx context.Context) (map[string]domain.Runtime, error) {
	now := m.now()
	threshold, cooldown := m.cooldownConfig()

	var pgStates map[string]domain.Runtime
	pgOK := false
	if m.Store != nil && !m.Store.PGCircuitOpen() {
		qctx, cancel := context.WithTimeout(ctx, pgQueryTimeout)
		s, sErr := m.readRuntimePG(qctx)
		cancel()
		if sErr == nil {
			pgStates, pgOK = s, true
			m.Store.NotePGSuccess()
		} else {
			m.Store.NotePGFailure(sErr)
		}
	}

	m.localMu.Lock()
	m.initLocalLocked()
	var effStates map[string]domain.Runtime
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
	} else {
		effStates = cloneRuntimeMap(m.localStates)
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
		st.WindowUsage = nil
		m.decorateHalfOpen(&st, threshold, now, leases)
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

// QuotaUsageForRouting serves quota windows on the hot path without forcing a
// synchronous window flush per request: a short-TTL PG window snapshot (refreshed
// under winFlushMu, non-blocking TryLock stale-while-revalidate under concurrency)
// is combined under winMu with local pendingWindows so this instance's deltas are
// never double-counted or lost, then overlaid with unflushed outage deltas and
// in-flight token reservations. Read-only/admin paths keep using CurrentUsageWindows.
func (m *Manager) QuotaUsageForRouting(ctx context.Context) (map[string]UsageWindows, error) {
	now := m.now()
	threshold, cooldown := m.cooldownConfig()

	if eff, ok := m.quotaFromFreshCache(now); ok {
		return m.finishRoutingWindows(eff, true, now, threshold, cooldown), nil
	}

	if m.winFlushMu.TryLock() {
		eff, ok := m.loadRoutingWindowsLocked(ctx, now)
		m.winFlushMu.Unlock()
		if ok {
			return m.finishRoutingWindows(eff, true, now, threshold, cooldown), nil
		}
		// fall through to local mirror fallback
		return m.finishRoutingWindows(m.localWindowsClone(now), false, now, threshold, cooldown), nil
	}

	// Another goroutine is refreshing PG windows right now: serve existing
	// snapshot if present rather than queuing behind its PG round trip.
	m.winMu.Lock()
	if snap := m.routingWinSnap; snap != nil {
		eff := cloneWindowsMap(snap.windows)
		overlayPendingWindows(eff, m.pendingWindows, now)
		m.winMu.Unlock()
		return m.finishRoutingWindows(eff, true, now, threshold, cooldown), nil
	}
	m.winMu.Unlock()
	return m.finishRoutingWindows(m.localWindowsClone(now), false, now, threshold, cooldown), nil
}

func (m *Manager) quotaFromFreshCache(now time.Time) (map[string]UsageWindows, bool) {
	m.winMu.Lock()
	defer m.winMu.Unlock()
	snap := m.routingWinSnap
	if snap == nil || time.Since(snap.at) >= routingWindowsTTL {
		return nil, false
	}
	eff := cloneWindowsMap(snap.windows)
	overlayPendingWindows(eff, m.pendingWindows, now)
	return eff, true
}

// loadRoutingWindowsLocked requires winFlushMu to be held. Holding winFlushMu
// across readWindowsPG and the winMu critical section prevents a concurrent
// flush from committing between the PG read and pendingWindows snapshot.
func (m *Manager) loadRoutingWindowsLocked(ctx context.Context, now time.Time) (map[string]UsageWindows, bool) {
	if m.Store == nil || m.Store.PGCircuitOpen() {
		return nil, false
	}
	qctx, cancel := context.WithTimeout(ctx, pgQueryTimeout)
	w, err := m.readWindowsPG(qctx, now)
	cancel()
	if err != nil {
		m.Store.NotePGFailure(err)
		return nil, false
	}
	m.Store.NotePGSuccess()

	m.winMu.Lock()
	m.routingWinSnap = &routingWindowsSnapshot{windows: w, at: time.Now()}
	eff := cloneWindowsMap(w)
	overlayPendingWindows(eff, m.pendingWindows, now)
	m.winMu.Unlock()
	return eff, true
}

func (m *Manager) localWindowsClone(now time.Time) map[string]UsageWindows {
	m.localMu.Lock()
	defer m.localMu.Unlock()
	m.initLocalLocked()
	m.rotateLocalWindowsLocked(now)
	return cloneWindowsMap(m.localWindows)
}

func (m *Manager) finishRoutingWindows(eff map[string]UsageWindows, pgBase bool, now time.Time, threshold int, cooldown time.Duration) map[string]UsageWindows {
	if pgBase {
		m.localMu.Lock()
		for upstreamID, ops := range m.unflushed {
			for _, op := range ops {
				overlayWindowDelta(eff, upstreamID, op, threshold, cooldown, now)
			}
		}
		m.localMu.Unlock()
	}
	return mergeReservedIntoWindows(eff, m.ReservedTokensSnapshot())
}

func mergeReservedIntoWindows(windows map[string]UsageWindows, reserved map[string]int64) map[string]UsageWindows {
	if windows == nil {
		windows = make(map[string]UsageWindows)
	}
	for upstreamID, tokens := range reserved {
		if tokens <= 0 {
			continue
		}
		w := windows[upstreamID]
		minute := domain.Usage{}
		if w.Minute != nil {
			minute = *w.Minute
		}
		minute.InputTokens += tokens
		w.Minute = &minute

		day := domain.Usage{}
		if w.Day != nil {
			day = *w.Day
		}
		day.InputTokens += tokens
		w.Day = &day
		windows[upstreamID] = w
	}
	return windows
}
