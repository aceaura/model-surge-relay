package runtime

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestInflightShardedCountersConcurrentAndIdempotent(t *testing.T) {
	if got := runtimeFNV1a32("foobar"); got != 0xbf9cf968 {
		t.Fatalf("runtimeFNV1a32(foobar) = %#x, want 0xbf9cf968", got)
	}
	m := &Manager{}
	seenShards := make(map[*inflightShard]bool)
	for i := 0; i < 2000; i++ {
		id := string(rune('a'+i%26)) + "-" + time.Duration(i).String()
		seenShards[m.inflightShardFor(id)] = true
	}
	if len(seenShards) != inflightShardCount {
		t.Fatalf("inflight hash hit %d/%d shards", len(seenShards), inflightShardCount)
	}

	const upstreams = 64
	const workersPerUpstream = 32
	const iterations = 50

	var wg sync.WaitGroup
	start := make(chan struct{})
	for u := 0; u < upstreams; u++ {
		id := string(rune('A'+u%26)) + string(rune('a'+u/26)) + "-inflight"
		for w := 0; w < workersPerUpstream; w++ {
			wg.Add(1)
			go func(upID string) {
				defer wg.Done()
				<-start
				for i := 0; i < iterations; i++ {
					release := m.BeginAttemptWithReservation(upID, 40)
					release()
					release()
				}
			}(id)
		}
	}
	close(start)
	wg.Wait()

	// Hold one live attempt per upstream to verify exact counts and reservation sum.
	releases := make([]func(), 0, upstreams)
	for u := 0; u < upstreams; u++ {
		id := string(rune('A'+u%26)) + string(rune('a'+u/26)) + "-inflight"
		releases = append(releases, m.BeginAttemptWithReservation(id, 100))
	}
	inflightSnap := m.InflightSnapshot()
	reservedSnap := m.ReservedTokensSnapshot()
	if len(inflightSnap) != upstreams || len(reservedSnap) != upstreams {
		t.Fatalf("snapshot sizes = %d/%d, want %d", len(inflightSnap), len(reservedSnap), upstreams)
	}
	for u := 0; u < upstreams; u++ {
		id := string(rune('A'+u%26)) + string(rune('a'+u/26)) + "-inflight"
		if inflightSnap[id] != 1 || reservedSnap[id] != 100 {
			t.Fatalf("upstream %s snapshot inflight=%d reserved=%d, want 1/100", id, inflightSnap[id], reservedSnap[id])
		}
	}
	for _, r := range releases {
		r()
		r()
	}
	if got := m.InflightSnapshot(); len(got) != 0 {
		t.Fatalf("inflight snapshot not empty after release: %+v", got)
	}
	if got := m.ReservedTokensSnapshot(); len(got) != 0 {
		t.Fatalf("reserved snapshot not empty after release: %+v", got)
	}

	// Negative reservation clamped to 0.
	relNeg := m.BeginAttemptWithReservation("neg", -50)
	if got := m.ReservedTokensSnapshot()["neg"]; got != 0 {
		t.Fatalf("negative reservation stored tokens=%d", got)
	}
	relNeg()

	// Shard map distributes distinct upstream IDs across multiple shards.
	shardCountSeen := make(map[*inflightShard]bool)
	for u := 0; u < upstreams; u++ {
		id := string(rune('A'+u%26)) + string(rune('a'+u/26)) + "-inflight"
		shardCountSeen[m.inflightShardFor(id)] = true
	}
	if len(shardCountSeen) < 4 {
		t.Fatalf("upstreams landed on only %d shards", len(shardCountSeen))
	}
}

func TestPendingWindowsLocalAggregationBeforeFlush(t *testing.T) {
	f := newFixture(t, 100)
	m := f.manager
	ctx := context.Background()
	uid := f.upstream.ID

	// Freeze ticker flush without blocking online RecordSuccess.
	m.winFlushMu.Lock()
	winFlushHeld := true
	defer func() {
		if winFlushHeld {
			m.winFlushMu.Unlock()
		}
	}()

	const n = 12
	for i := 0; i < n; i++ {
		if err := m.RecordSuccess(ctx, uid, domain.Usage{InputTokens: 10, OutputTokens: 4, CacheReadTokens: 2, RequestCount: 99}); err != nil {
			t.Fatalf("RecordSuccess %d: %v", i, err)
		}
	}

	m.winMu.Lock()
	pendingLen := len(m.pendingWindows)
	minBucket, minOK := m.pendingWindows[windowBucketKey{upstreamID: uid, kind: "minute", start: f.now.UTC().Truncate(time.Minute)}]
	dayBucket, dayOK := m.pendingWindows[windowBucketKey{upstreamID: uid, kind: "day", start: f.now.UTC().Truncate(24 * time.Hour)}]
	m.winMu.Unlock()

	if pendingLen != 2 || !minOK || !dayOK {
		t.Fatalf("pendingWindows not aggregated into 2 origin buckets: len=%d minOK=%v dayOK=%v", pendingLen, minOK, dayOK)
	}
	want := domain.Usage{InputTokens: 10 * n, OutputTokens: 4 * n, CacheReadTokens: 2 * n, RequestCount: n}
	if minBucket != want || dayBucket != want {
		t.Fatalf("pending bucket values = %+v / %+v, want %+v", minBucket, dayBucket, want)
	}

	// Online ops must NOT have written window rows synchronously to PG.
	var rows int
	if err := f.store.Pool().QueryRow(ctx, `SELECT count(*) FROM upstream_usage_windows`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("online RecordSuccess wrote %d synchronous window rows; want 0 before batch flush", rows)
	}

	// Non-blocking routing window read falls back to local windows while flusher is busy,
	// still returning exact local totals without blocking on winFlushMu.
	type qres struct {
		w   map[string]UsageWindows
		err error
	}
	ch := make(chan qres, 1)
	go func() {
		w, err := m.QuotaUsageForRouting(ctx)
		ch <- qres{w, err}
	}()
	select {
	case got := <-ch:
		if got.err != nil || got.w[uid].Minute == nil || *got.w[uid].Minute != want {
			t.Fatalf("QuotaUsageForRouting during busy flush = %+v err=%v, want %+v", got.w[uid], got.err, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("QuotaUsageForRouting blocked behind winFlushMu on hot path")
	}

	// Hot-path routing state read also avoids WindowUsage PG query and sets WindowUsage nil.
	rs, err := m.StatesForRouting(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if rs[uid].WindowUsage != nil || rs[uid].Usage.RequestCount != n {
		t.Fatalf("StatesForRouting runtime usage/window = %+v, want WindowUsage nil and req %d", rs[uid], n)
	}

	m.winFlushMu.Unlock()
	winFlushHeld = false
	// Explicit strong-consistency read flushes pending windows and returns exact totals.
	windows, err := m.CurrentUsageWindows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if windows[uid].Minute == nil || *windows[uid].Minute != want || windows[uid].Day == nil || *windows[uid].Day != want {
		t.Fatalf("CurrentUsageWindows after flush = %+v, want %+v", windows[uid], want)
	}
	m.winMu.Lock()
	remaining := len(m.pendingWindows)
	m.winMu.Unlock()
	if remaining != 0 {
		t.Fatalf("pendingWindows still has %d entries after CurrentUsageWindows flush", remaining)
	}
	// Repeat flush must be idempotent (subtract committed amounts, never re-upsert).
	if !m.flushPendingWindows(ctx) {
		t.Fatal("repeat flushPendingWindows failed")
	}
	if err := f.store.Pool().QueryRow(ctx, `SELECT count(*) FROM upstream_usage_windows WHERE input_tokens = $1 AND request_count = $2`,
		want.InputTokens, want.RequestCount).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 2 {
		t.Fatalf("minute/day rows with expected totals = %d, want 2", rows)
	}
	states, err := m.States(ctx)
	if err != nil || states[uid].WindowUsage == nil || *states[uid].WindowUsage != want {
		t.Fatalf("States WindowUsage after flush = %+v err=%v, want %+v", states[uid].WindowUsage, err, want)
	}
}

func TestWindowBatchTickerAutoFlushAndIdleStop(t *testing.T) {
	f := newFixture(t, 100)
	m := f.manager
	ctx := context.Background()
	uid := f.upstream.ID

	if err := m.RecordSuccess(ctx, uid, domain.Usage{InputTokens: 33, OutputTokens: 7, CacheReadTokens: 3}); err != nil {
		t.Fatal(err)
	}
	minStart := f.now.UTC().Truncate(time.Minute)
	dayStart := f.now.UTC().Truncate(24 * time.Hour)

	deadline := time.Now().Add(3 * time.Second)
	for {
		var in, out, cache, req int64
		err := f.store.Pool().QueryRow(ctx, `SELECT input_tokens, output_tokens, cache_read_tokens, request_count
			FROM upstream_usage_windows WHERE upstream_id = $1 AND window_kind = 'minute' AND window_start = $2`, uid, minStart).
			Scan(&in, &out, &cache, &req)
		if err == nil && in == 33 && out == 7 && cache == 3 && req == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("250ms ticker did not flush window row in time: in=%d out=%d req=%d err=%v", in, out, req, err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	stopDeadline := time.Now().Add(2 * time.Second)
	for {
		m.winMu.Lock()
		running := m.winTickerRunning
		pending := len(m.pendingWindows)
		m.winMu.Unlock()
		if !running && pending == 0 {
			break
		}
		if time.Now().After(stopDeadline) {
			t.Fatalf("window ticker did not stop when idle: running=%v pending=%d", running, pending)
		}
		time.Sleep(20 * time.Millisecond)
	}

	var dayReq int64
	if err := f.store.Pool().QueryRow(ctx, `SELECT request_count FROM upstream_usage_windows
		WHERE upstream_id = $1 AND window_kind = 'day' AND window_start = $2`, uid, dayStart).Scan(&dayReq); err != nil || dayReq != 1 {
		t.Fatalf("day window row not flushed by ticker: req=%d err=%v", dayReq, err)
	}
}

func TestWindowBatchCrossMinuteDayOriginPreserved(t *testing.T) {
	f := newFixture(t, 100)
	m := f.manager
	ctx := context.Background()
	uid := f.upstream.ID

	f.now = time.Date(2026, 3, 10, 23, 59, 40, 0, time.UTC)
	m.winFlushMu.Lock()
	if err := m.RecordSuccess(ctx, uid, domain.Usage{InputTokens: 10, OutputTokens: 5}); err != nil {
		m.winFlushMu.Unlock()
		t.Fatal(err)
	}
	f.now = f.now.Add(40 * time.Second) // day 2 00:00:20
	if err := m.RecordSuccess(ctx, uid, domain.Usage{InputTokens: 7, OutputTokens: 3}); err != nil {
		m.winFlushMu.Unlock()
		t.Fatal(err)
	}

	m.winMu.Lock()
	count := len(m.pendingWindows)
	m.winMu.Unlock()
	if count != 4 {
		m.winFlushMu.Unlock()
		t.Fatalf("pendingWindows buckets across boundary = %d, want 4 distinct origin buckets", count)
	}
	m.winFlushMu.Unlock()

	windows, err := m.CurrentUsageWindows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if windows[uid].Minute == nil || *windows[uid].Minute != (domain.Usage{InputTokens: 7, OutputTokens: 3, RequestCount: 1}) {
		t.Fatalf("current minute window = %+v", windows[uid].Minute)
	}
	if windows[uid].Day == nil || *windows[uid].Day != (domain.Usage{InputTokens: 7, OutputTokens: 3, RequestCount: 1}) {
		t.Fatalf("current day window = %+v", windows[uid].Day)
	}

	readBucket := func(kind string, start time.Time) domain.Usage {
		t.Helper()
		var u domain.Usage
		err := f.store.Pool().QueryRow(ctx, `SELECT input_tokens, output_tokens, request_count
			FROM upstream_usage_windows WHERE upstream_id = $1 AND window_kind = $2 AND window_start = $3`, uid, kind, start).
			Scan(&u.InputTokens, &u.OutputTokens, &u.RequestCount)
		if err != nil {
			t.Fatalf("query %s %v: %v", kind, start, err)
		}
		return u
	}
	day1 := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	day2 := time.Date(2026, 3, 11, 0, 0, 0, 0, time.UTC)
	if got := readBucket("minute", day1.Add(23*time.Hour+59*time.Minute)); got != (domain.Usage{InputTokens: 10, OutputTokens: 5, RequestCount: 1}) {
		t.Fatalf("previous minute bucket = %+v", got)
	}
	if got := readBucket("day", day1); got != (domain.Usage{InputTokens: 10, OutputTokens: 5, RequestCount: 1}) {
		t.Fatalf("previous day bucket = %+v", got)
	}
	if got := readBucket("minute", day2); got != (domain.Usage{InputTokens: 7, OutputTokens: 3, RequestCount: 1}) {
		t.Fatalf("new minute bucket = %+v", got)
	}
	if got := readBucket("day", day2); got != (domain.Usage{InputTokens: 7, OutputTokens: 3, RequestCount: 1}) {
		t.Fatalf("new day bucket = %+v", got)
	}
}

func TestWindowBatchFailureRetainsPendingAndRecovers(t *testing.T) {
	f := newFixture(t, 100)
	m := f.manager
	ctx := context.Background()
	uid := f.upstream.ID

	if err := m.RecordSuccess(ctx, uid, domain.Usage{InputTokens: 12, OutputTokens: 6}); err != nil {
		t.Fatal(err)
	}

	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if ok := m.flushPendingWindows(cctx); ok {
		t.Fatal("flushPendingWindows with canceled context unexpectedly succeeded")
	}
	if m.Store.PGCircuitOpen() {
		t.Fatal("context.Canceled must not trip PG circuit breaker")
	}
	m.winMu.Lock()
	minBucket := m.pendingWindows[windowBucketKey{upstreamID: uid, kind: "minute", start: f.now.UTC().Truncate(time.Minute)}]
	m.winMu.Unlock()
	if minBucket.InputTokens != 12 || minBucket.OutputTokens != 6 || minBucket.RequestCount != 1 {
		t.Fatalf("failed flush lost or altered pending batch: %+v", minBucket)
	}

	// Unflushed local batch is immediately visible on routing quota read even without flushing.
	qw, err := m.QuotaUsageForRouting(ctx)
	if err != nil || qw[uid].Minute == nil || qw[uid].Minute.InputTokens != 12 || qw[uid].Minute.RequestCount != 1 {
		t.Fatalf("QuotaUsageForRouting missing unflushed pending batch: %+v err=%v", qw[uid], err)
	}

	if ok := m.flushPendingWindows(ctx); !ok {
		t.Fatal("flushPendingWindows after recovery failed")
	}
	m.winMu.Lock()
	left := len(m.pendingWindows)
	m.winMu.Unlock()
	if left != 0 {
		t.Fatalf("pendingWindows not drained after recovery flush: %d", left)
	}
	var in, out, req int64
	if err := f.store.Pool().QueryRow(ctx, `SELECT input_tokens, output_tokens, request_count FROM upstream_usage_windows
		WHERE upstream_id = $1 AND window_kind = 'minute' AND window_start = $2`, uid, f.now.UTC().Truncate(time.Minute)).
		Scan(&in, &out, &req); err != nil || in != 12 || out != 6 || req != 1 {
		t.Fatalf("PG window after recovery = (%d,%d,%d) err=%v", in, out, req, err)
	}
}

func TestWindowBatchConcurrentFlushExactTotals(t *testing.T) {
	f := newFixture(t, 1000)
	m := f.manager
	ctx := context.Background()
	uid := f.upstream.ID

	const workers = 8
	const perWorker = 30

	stopFlush := make(chan struct{})
	flushDone := make(chan struct{})
	go func() {
		defer close(flushDone)
		for {
			select {
			case <-stopFlush:
				return
			default:
				m.flushPendingWindows(ctx)
			}
		}
	}()

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				if err := m.RecordSuccess(ctx, uid, domain.Usage{InputTokens: 10, OutputTokens: 5, CacheReadTokens: 2}); err != nil {
					t.Errorf("RecordSuccess: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()
	close(stopFlush)
	<-flushDone

	want := domain.Usage{InputTokens: 2400, OutputTokens: 1200, CacheReadTokens: 480, RequestCount: workers * perWorker}
	windows, err := m.CurrentUsageWindows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if windows[uid].Minute == nil || *windows[uid].Minute != want || windows[uid].Day == nil || *windows[uid].Day != want {
		t.Fatalf("windows after concurrent flush = %+v, want %+v", windows[uid], want)
	}
	qw, err := m.QuotaUsageForRouting(ctx)
	if err != nil || qw[uid].Minute == nil || *qw[uid].Minute != want {
		t.Fatalf("QuotaUsageForRouting after concurrent flush = %+v err=%v, want %+v", qw[uid], err, want)
	}
	var in, out, req int64
	if err := f.store.Pool().QueryRow(ctx, `SELECT input_tokens, output_tokens, request_count FROM upstream_usage_windows
		WHERE upstream_id = $1 AND window_kind = 'minute' AND window_start = $2`, uid, f.now.UTC().Truncate(time.Minute)).
		Scan(&in, &out, &req); err != nil || in != want.InputTokens || out != want.OutputTokens || req != want.RequestCount {
		t.Fatalf("PG minute row after concurrent flush = (%d,%d,%d) err=%v, want %+v", in, out, req, err, want)
	}
}

func TestWindowBatchMixedOnlineOutageReplayNoDoubleCount(t *testing.T) {
	f := newFixture(t, 1000)
	m := f.manager
	ctx := context.Background()
	uid := f.upstream.ID

	// Freeze ticker during deterministic phase to control exact flush order.
	m.winFlushMu.Lock()
	for i := 0; i < 5; i++ {
		if err := m.RecordSuccess(ctx, uid, domain.Usage{InputTokens: 6, OutputTokens: 3}); err != nil {
			m.winFlushMu.Unlock()
			t.Fatal(err)
		}
	}
	if m.unflushedCount.Load() != 0 {
		t.Fatalf("online ops entered unflushed queue: %d", m.unflushedCount.Load())
	}

	m.Store = nil
	for i := 0; i < 3; i++ {
		if err := m.RecordFailure(ctx, uid, nil, true); err != nil {
			m.Store = f.store
			m.winFlushMu.Unlock()
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		// Transport failures (responded=false) have zero window delta even after replay.
		if err := m.RecordFailure(ctx, uid, nil, false); err != nil {
			m.Store = f.store
			m.winFlushMu.Unlock()
			t.Fatal(err)
		}
	}
	if got := m.unflushedCount.Load(); got != 5 {
		t.Fatalf("unflushedCount = %d, want 5", got)
	}
	m.Store = f.store
	m.winFlushMu.Unlock()

	if !m.flushUnflushed(ctx) {
		t.Fatal("flushUnflushed failed after PG restored")
	}
	if got := m.unflushedCount.Load(); got != 0 {
		t.Fatalf("unflushedCount after flush = %d, want 0", got)
	}
	// Repeated flushes and strong reads must never double count online or replayed windows.
	for i := 0; i < 3; i++ {
		if !m.flushPendingWindows(ctx) {
			t.Fatal("flushPendingWindows failed")
		}
		if _, err := m.States(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := m.CurrentUsageWindows(ctx); err != nil {
			t.Fatal(err)
		}
	}

	// Responded failures add request_count=1 with 0 token delta; transport failures add neither.
	want := domain.Usage{InputTokens: 30, OutputTokens: 15, RequestCount: 8}
	windows, err := m.CurrentUsageWindows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if windows[uid].Minute == nil || *windows[uid].Minute != want || windows[uid].Day == nil || *windows[uid].Day != want {
		t.Fatalf("mixed online/outage window = %+v, want %+v", windows[uid], want)
	}
	var pgIn, pgOut, pgReq int64
	qErr := f.store.Pool().QueryRow(ctx, `SELECT input_tokens, output_tokens, request_count FROM upstream_usage_windows
		WHERE upstream_id = $1 AND window_kind = 'minute' AND window_start = $2`, uid, f.now.UTC().Truncate(time.Minute)).
		Scan(&pgIn, &pgOut, &pgReq)
	pgWin := domain.Usage{InputTokens: pgIn, OutputTokens: pgOut, RequestCount: pgReq}
	if qErr != nil || pgWin != want {
		t.Fatalf("raw PG window = (%d,%d,%d) err=%v, want %+v", pgIn, pgOut, pgReq, qErr, want)
	}
	// upstream_runtime cumulative usage also counts exactly 8 requests once.
	st, err := m.StatesForRouting(ctx)
	if err != nil || st[uid].Usage.RequestCount != 8 {
		t.Fatalf("upstream_runtime request_count = %d err=%v, want 8", st[uid].Usage.RequestCount, err)
	}
}

func TestMultiInstanceConcurrentWindowBatchAdditiveUpsert(t *testing.T) {
	f := newFixture(t, 1000)
	ctx := context.Background()
	uid := f.upstream.ID
	m1 := New(f.store, 1000, time.Minute)
	m2 := New(f.store, 1000, time.Minute)
	m1.Now = func() time.Time { return f.now }
	m2.Now = func() time.Time { return f.now }

	const perInstance = 120
	var wg sync.WaitGroup
	for inst, m := range []*Manager{m1, m2} {
		tok := int64(10 * (inst + 1)) // m1=10, m2=20
		for g := 0; g < 3; g++ {
			wg.Add(1)
			go func(mm *Manager, delta int64) {
				defer wg.Done()
				for i := 0; i < perInstance/3; i++ {
					if err := mm.RecordSuccess(ctx, uid, domain.Usage{InputTokens: delta, OutputTokens: 2}); err != nil {
						t.Errorf("instance RecordSuccess: %v", err)
						return
					}
				}
			}(m, tok)
		}
		wg.Add(1)
		go func(mm *Manager) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				mm.flushPendingWindows(ctx)
			}
		}(m)
	}
	wg.Wait()

	want := domain.Usage{InputTokens: 120*10 + 120*20, OutputTokens: (120 + 120) * 2, RequestCount: 240}
	// Drain both instances' remaining local buffers first, then read converged PG
	// windows from each instance (pure window counts converge cross-instance after
	// both flush; upstream_runtime cumulative RequestCount is synchronous).
	for _, mm := range []*Manager{m1, m2} {
		if _, err := mm.CurrentUsageWindows(ctx); err != nil {
			t.Fatal(err)
		}
	}
	w1, err := m1.CurrentUsageWindows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	w2, err := m2.CurrentUsageWindows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if w1[uid].Minute == nil || *w1[uid].Minute != want || w1[uid].Day == nil || *w1[uid].Day != want ||
		w2[uid].Minute == nil || *w2[uid].Minute != want || w2[uid].Day == nil || *w2[uid].Day != want {
		t.Fatalf("multi-instance windows = m1:%+v m2:%+v, want %+v", w1[uid], w2[uid], want)
	}
	st, err := m1.StatesForRouting(ctx)
	if err != nil || st[uid].Usage.RequestCount != 240 {
		t.Fatalf("upstream_runtime cumulative request count = %d err=%v, want 240", st[uid].Usage.RequestCount, err)
	}
}

func TestStatesForRoutingFreshHalfOpenInflightAndCircuitFallback(t *testing.T) {
	f := newFixture(t, 1)
	m := f.manager
	ctx := context.Background()
	uid := f.upstream.ID

	// Warm call before external SQL mutation.
	if _, err := m.StatesForRouting(ctx); err != nil {
		t.Fatal(err)
	}
	base := time.Now().UTC().Truncate(time.Microsecond)
	f.now = base
	if err := m.RecordFailure(ctx, uid, nil, false); err != nil {
		t.Fatal(err)
	}
	st, err := m.StatesForRouting(ctx)
	if err != nil || st[uid].HalfOpen || st[uid].CoolingUntil == nil {
		t.Fatalf("expected cooling upstream: %+v err=%v", st[uid], err)
	}

	// Direct SQL moves cooldown into past: very next StatesForRouting must see half-open immediately.
	past := base.Add(-2 * time.Second)
	if _, err := f.store.Pool().Exec(ctx, `UPDATE upstream_runtime SET cooling_until = $2, probe_until = NULL WHERE upstream_id = $1`, uid, past); err != nil {
		t.Fatal(err)
	}
	st, err = m.StatesForRouting(ctx)
	if err != nil || !st[uid].HalfOpen || st[uid].WindowUsage != nil {
		t.Fatalf("StatesForRouting did not reflect fresh half-open SQL state: %+v err=%v", st[uid], err)
	}

	// Advance local clock instead of SQL: HalfOpen must use current m.now(), not cached timestamp.
	f.now = base
	future := base.Add(30 * time.Second)
	if _, err := f.store.Pool().Exec(ctx, `UPDATE upstream_runtime SET cooling_until = $2, probe_until = NULL WHERE upstream_id = $1`, uid, future); err != nil {
		t.Fatal(err)
	}
	f.now = base
	if st, _ = m.StatesForRouting(ctx); st[uid].HalfOpen {
		t.Fatal("upstream with cooling_until in future reported HalfOpen")
	}
	f.now = base.Add(31 * time.Second)
	if st, _ = m.StatesForRouting(ctx); !st[uid].HalfOpen {
		t.Fatal("HalfOpen was not re-evaluated with advanced current clock")
	}
	f.now = base

	// Inflight from sharded atomics appears in StatesForRouting.
	rel := m.BeginAttemptWithReservation(uid, 10)
	if st, _ = m.StatesForRouting(ctx); st[uid].Inflight != 1 {
		t.Fatalf("StatesForRouting inflight = %d, want 1", st[uid].Inflight)
	}
	rel()
	if st, _ = m.StatesForRouting(ctx); st[uid].Inflight != 0 {
		t.Fatalf("StatesForRouting inflight after release = %d, want 0", st[uid].Inflight)
	}

	// Circuit-open short-circuits PG and serves local mirror without error.
	if err := m.RecordSuccess(ctx, uid, domain.Usage{InputTokens: 5}); err != nil {
		t.Fatal(err)
	}
	localWins, err := m.CurrentUsageWindows(ctx)
	if err != nil || localWins[uid].Minute == nil {
		t.Fatalf("baseline CurrentUsageWindows: %v", err)
	}
	winInBefore := localWins[uid].Minute.InputTokens
	m.localMu.Lock()
	localCumIn := m.localStates[uid].Usage.InputTokens
	m.localMu.Unlock()

	m.Store.NotePGFailure(errors.New("injected outage for circuit open test"))
	defer m.Store.NotePGSuccess()
	if !m.Store.PGCircuitOpen() {
		t.Fatal("PG circuit should be open after NotePGFailure")
	}
	// External SQL writes while circuit is open must be invisible to routing reads
	// (proves both functions skip PG rather than accidentally re-reading PG).
	if _, err := f.store.Pool().Exec(ctx, `UPDATE upstream_runtime SET input_tokens = input_tokens + 9999 WHERE upstream_id = $1`, uid); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Pool().Exec(ctx, `UPDATE upstream_usage_windows SET input_tokens = input_tokens + 9999 WHERE upstream_id = $1 AND window_kind = 'minute'`, uid); err != nil {
		t.Fatal(err)
	}
	st, err = m.StatesForRouting(ctx)
	if err != nil || st[uid].UpstreamID != uid || st[uid].Usage.InputTokens != localCumIn {
		t.Fatalf("StatesForRouting during circuit open = %+v err=%v, want local input %d", st[uid], err, localCumIn)
	}
	qw, err := m.QuotaUsageForRouting(ctx)
	if err != nil || qw[uid].Minute == nil || qw[uid].Minute.InputTokens != winInBefore {
		t.Fatalf("QuotaUsageForRouting during circuit open = %+v err=%v, want local minute input %d", qw[uid], err, winInBefore)
	}
	m.Store.NotePGSuccess()

	// WindowUsage equivalence with States for routing selection via options.Usage.
	statesStrong, err := m.States(ctx)
	if err != nil {
		t.Fatal(err)
	}
	quotaWin, err := m.QuotaUsageForRouting(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for id, s := range statesStrong {
		if s.WindowUsage != nil {
			u := quotaWin[id].Minute
			if u == nil || *u != *s.WindowUsage {
				t.Fatalf("quota window mismatch for %s: got %+v want %+v", id, u, s.WindowUsage)
			}
		}
	}
	for id, w := range quotaWin {
		if w.Minute != nil {
			s, ok := statesStrong[id]
			if !ok || s.WindowUsage == nil || *s.WindowUsage != *w.Minute {
				t.Fatalf("extra/mismatched quota window key %s: %+v vs %+v", id, w.Minute, statesStrong[id].WindowUsage)
			}
		}
	}
}

func TestQuotaUsageForRoutingCacheMergeExactAndNoFlush(t *testing.T) {
	f := newFixture(t, 100)
	m := f.manager
	ctx := context.Background()
	uid := f.upstream.ID
	minuteStart := f.now.UTC().Truncate(time.Minute)

	// Pre-warm PG window snapshot via normal call so cache exists.
	baseWin, err := m.QuotaUsageForRouting(ctx)
	if err != nil {
		t.Fatal(err)
	}
	baseMinute := domain.Usage{}
	if baseWin[uid].Minute != nil {
		baseMinute = *baseWin[uid].Minute
	}

	// Add two deltas directly to pendingWindows; both cache and pending overlay must combine once.
	m.addPendingWindows(uid, f.now, domain.Usage{InputTokens: 25, OutputTokens: 5}, 1)
	m.addPendingWindows(uid, f.now, domain.Usage{InputTokens: 15, OutputTokens: 7}, 2)

	qw, err := m.QuotaUsageForRouting(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantMinute := baseMinute
	wantMinute.InputTokens += 40
	wantMinute.OutputTokens += 12
	wantMinute.RequestCount += 3
	if qw[uid].Minute == nil || *qw[uid].Minute != wantMinute {
		t.Fatalf("QuotaUsageForRouting cache+pending merge = %+v, want %+v", qw[uid].Minute, wantMinute)
	}

	// Concurrent refresh holding winFlushMu: QuotaUsageForRouting must serve stale cache + pending
	// without blocking and without flushing pendingWindows. Expire TTL (keep snapshot
	// non-nil) so quotaFromFreshCache does not short-circuit before TryLock.
	m.winMu.Lock()
	if m.routingWinSnap == nil {
		m.winMu.Unlock()
		t.Fatal("expected warm routingWinSnap cache before stale-while-revalidate phase")
	}
	m.routingWinSnap.at = time.Now().Add(-time.Second)
	m.winMu.Unlock()
	m.winFlushMu.Lock()
	type res struct {
		w   map[string]UsageWindows
		err error
	}
	ch := make(chan res, 1)
	go func() {
		w, err := m.QuotaUsageForRouting(ctx)
		ch <- res{w, err}
	}()
	select {
	case got := <-ch:
		if got.err != nil || got.w[uid].Minute == nil || *got.w[uid].Minute != wantMinute {
			m.winFlushMu.Unlock()
			t.Fatalf("stale-while-revalidate QuotaUsageForRouting = %+v err=%v, want %+v", got.w[uid].Minute, got.err, wantMinute)
		}
	case <-time.After(2 * time.Second):
		m.winFlushMu.Unlock()
		t.Fatal("QuotaUsageForRouting blocked on winFlushMu while another refresh is running")
	}
	m.winFlushMu.Unlock()

	// pendingWindows was never synchronously flushed by QuotaUsageForRouting.
	m.winMu.Lock()
	pending := m.pendingWindows[windowBucketKey{upstreamID: uid, kind: "minute", start: minuteStart}]
	m.winMu.Unlock()
	if pending.InputTokens != 40 || pending.RequestCount != 3 {
		t.Fatalf("QuotaUsageForRouting flushed or altered pendingWindows: %+v", pending)
	}

	// Strong CurrentUsageWindows flushes pending and returns exact total (base + 40).
	full, err := m.CurrentUsageWindows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if full[uid].Minute == nil || *full[uid].Minute != wantMinute {
		t.Fatalf("CurrentUsageWindows after pending overlay = %+v, want %+v", full[uid].Minute, wantMinute)
	}
}

func TestRoutingReadsOverlayUnflushedWithoutFlushing(t *testing.T) {
	f := newFixture(t, 1000)
	m := f.manager
	ctx := context.Background()
	uid := f.upstream.ID

	if err := m.RecordSuccess(ctx, uid, domain.Usage{InputTokens: 10}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CurrentUsageWindows(ctx); err != nil {
		t.Fatal(err)
	}

	// Outage ops are queued in unflushed (not pendingWindows) and applied locally.
	m.Store = nil
	if err := m.RecordSuccess(ctx, uid, domain.Usage{InputTokens: 7}); err != nil {
		t.Fatal(err)
	}
	if err := m.RecordFailure(ctx, uid, nil, true); err != nil {
		t.Fatal(err)
	}
	if m.unflushedCount.Load() != 2 {
		t.Fatalf("unflushedCount during outage = %d, want 2", m.unflushedCount.Load())
	}

	m.Store = f.store
	m.Store.NotePGSuccess()

	st, err := m.StatesForRouting(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// PG has baseline req=1 fail=0; overlay of unflushed gives req=3 fail=1.
	if st[uid].Usage.RequestCount != 3 || st[uid].ConsecutiveFailures != 1 {
		t.Fatalf("StatesForRouting unflushed overlay = req=%d fail=%d, want req=3 fail=1",
			st[uid].Usage.RequestCount, st[uid].ConsecutiveFailures)
	}
	if m.unflushedCount.Load() != 2 {
		t.Fatalf("StatesForRouting flushed unflushed queue: count=%d, want 2", m.unflushedCount.Load())
	}

	qw, err := m.QuotaUsageForRouting(ctx)
	if err != nil || qw[uid].Minute == nil || qw[uid].Minute.InputTokens != 17 || qw[uid].Minute.RequestCount != 3 {
		t.Fatalf("QuotaUsageForRouting pgBase unflushed overlay = %+v err=%v, want in=17 req=3", qw[uid].Minute, err)
	}
	if m.unflushedCount.Load() != 2 {
		t.Fatalf("QuotaUsageForRouting flushed unflushed queue: count=%d, want 2", m.unflushedCount.Load())
	}

	// With circuit open, QuotaUsageForRouting falls back to localWindows (pgBase=false)
	// which ALREADY includes unflushed deltas: they must never be overlaid twice.
	m.Store.NotePGFailure(errors.New("force circuit open for pgBase=false check"))
	defer m.Store.NotePGSuccess()
	m.winMu.Lock()
	m.routingWinSnap = nil
	m.winMu.Unlock()

	qwLocal, err := m.QuotaUsageForRouting(ctx)
	if err != nil || qwLocal[uid].Minute == nil || *qwLocal[uid].Minute != *qw[uid].Minute {
		t.Fatalf("QuotaUsageForRouting pgBase=false localWindows = %+v err=%v, want %+v (no double unflushed overlay)",
			qwLocal[uid].Minute, err, qw[uid].Minute)
	}
	if m.unflushedCount.Load() != 2 {
		t.Fatalf("local fallback altered unflushed queue: count=%d, want 2", m.unflushedCount.Load())
	}
}

func TestQuotaUsageForRoutingCacheTTLAndFreshness(t *testing.T) {
	f := newFixture(t, 100)
	m := f.manager
	ctx := context.Background()
	uid := f.upstream.ID
	minuteStart := f.now.UTC().Truncate(time.Minute)

	if _, err := m.QuotaUsageForRouting(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Pool().Exec(ctx, `INSERT INTO upstream_usage_windows
		(upstream_id, window_kind, window_start, input_tokens, output_tokens, cache_read_tokens, request_count)
		VALUES ($1, 'minute', $2, 77, 0, 0, 1)`, uid, minuteStart); err != nil {
		t.Fatal(err)
	}

	// Fresh cache (< routingWindowsTTL) serves cached PG snapshot without re-reading PG.
	m.winMu.Lock()
	m.routingWinSnap.at = time.Now()
	m.winMu.Unlock()
	qw, err := m.QuotaUsageForRouting(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if w, ok := qw[uid]; ok && w.Minute != nil {
		t.Fatalf("fresh routing window cache did not short-circuit PG read: %+v", w.Minute)
	}

	// Expired TTL must re-read PG and observe the external window change.
	m.winMu.Lock()
	m.routingWinSnap.at = time.Now().Add(-time.Second)
	m.winMu.Unlock()
	qw, err = m.QuotaUsageForRouting(ctx)
	if err != nil || qw[uid].Minute == nil || qw[uid].Minute.InputTokens != 77 || qw[uid].Minute.RequestCount != 1 {
		t.Fatalf("expired routing window cache did not refresh from PG: %+v err=%v", qw[uid].Minute, err)
	}
}

func TestQuotaUsageForRoutingReplayInvalidatesWindowCache(t *testing.T) {
	f := newFixture(t, 1000)
	m := f.manager
	ctx := context.Background()
	uid := f.upstream.ID

	if err := m.RecordSuccess(ctx, uid, domain.Usage{InputTokens: 3}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CurrentUsageWindows(ctx); err != nil {
		t.Fatal(err)
	}
	warm, err := m.QuotaUsageForRouting(ctx)
	if err != nil || warm[uid].Minute == nil || warm[uid].Minute.InputTokens != 3 {
		t.Fatalf("warm routing window cache = %+v err=%v", warm[uid].Minute, err)
	}

	// Queue an outage op locally, then replay it to PG via flushUnflushed.
	m.Store = nil
	if err := m.RecordSuccess(ctx, uid, domain.Usage{InputTokens: 11}); err != nil {
		t.Fatal(err)
	}
	m.Store = f.store
	m.Store.NotePGSuccess()
	if !m.flushUnflushed(ctx) {
		t.Fatal("flushUnflushed failed after recovery")
	}
	if m.unflushedCount.Load() != 0 {
		t.Fatalf("unflushed not drained: %d", m.unflushedCount.Load())
	}

	// Simulate a snapshot that is still well within TTL; replay must have invalidated it.
	m.winMu.Lock()
	if m.routingWinSnap != nil {
		m.routingWinSnap.at = time.Now()
	}
	m.winMu.Unlock()

	qw, err := m.QuotaUsageForRouting(ctx)
	if err != nil || qw[uid].Minute == nil || qw[uid].Minute.InputTokens != 14 || qw[uid].Minute.RequestCount != 2 {
		t.Fatalf("routing window after outage replay = %+v err=%v, want in=14 req=2", qw[uid].Minute, err)
	}
	if qw[uid].Day == nil || qw[uid].Day.InputTokens != 14 || qw[uid].Day.RequestCount != 2 {
		t.Fatalf("routing day window after outage replay = %+v", qw[uid].Day)
	}
}

func TestWindowBatchFlushPreservesConcurrentArrivalsDuringCommit(t *testing.T) {
	f := newFixture(t, 1000)
	m := f.manager
	ctx := context.Background()
	uid := f.upstream.ID

	// Prevent the background ticker from flushing behind our assertions: set the
	// running flag up front so addPendingWindows never spawns the ticker goroutine.
	m.winMu.Lock()
	m.winTickerRunning = true
	m.winMu.Unlock()
	defer func() {
		m.winMu.Lock()
		m.winTickerRunning = false
		m.winMu.Unlock()
	}()

	const lockKey1, lockKey2 = 917351, 1
	conn, err := f.store.Pool().Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var unlockOnce sync.Once
	unlock := func() {
		unlockOnce.Do(func() {
			uctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = conn.Exec(uctx, `SELECT pg_advisory_unlock($1, $2)`, lockKey1, lockKey2)
			conn.Release()
		})
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1, $2)`, lockKey1, lockKey2); err != nil {
		unlock()
		t.Fatal(err)
	}

	if _, err := f.store.Pool().Exec(ctx, `CREATE OR REPLACE FUNCTION msr_test_win_lock_fn() RETURNS trigger
		LANGUAGE plpgsql AS $$
		BEGIN
			PERFORM pg_advisory_xact_lock(917351, 1);
			RETURN NEW;
		END;
		$$`); err != nil {
		unlock()
		t.Fatal(err)
	}
	if _, err := f.store.Pool().Exec(ctx, `DROP TRIGGER IF EXISTS msr_test_win_lock_trg ON upstream_usage_windows`); err != nil {
		unlock()
		t.Fatal(err)
	}
	if _, err := f.store.Pool().Exec(ctx, `CREATE TRIGGER msr_test_win_lock_trg
		BEFORE INSERT OR UPDATE ON upstream_usage_windows
		FOR EACH ROW EXECUTE FUNCTION msr_test_win_lock_fn()`); err != nil {
		unlock()
		t.Fatal(err)
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = f.store.Pool().Exec(cctx, `DROP TRIGGER IF EXISTS msr_test_win_lock_trg ON upstream_usage_windows`)
		_, _ = f.store.Pool().Exec(cctx, `DROP FUNCTION IF EXISTS msr_test_win_lock_fn()`)
	}()
	defer unlock()

	// Seed initial pending delta directly without PG round trip.
	m.addPendingWindows(uid, f.now, domain.Usage{InputTokens: 5, OutputTokens: 2}, 1)

	done := make(chan bool, 1)
	go func() { done <- m.flushPendingWindows(ctx) }()

	// Wait until the flush transaction is blocked on our advisory lock inside the
	// trigger (after snapshot copy, before commit and subtraction). Because it is
	// blocked on a lock held by this test, it cannot finish until we unlock below.
	deadline := time.Now().Add(5 * time.Second)
	for {
		var blocked int
		if err := f.store.Pool().QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE state = 'active' AND wait_event_type = 'Lock' AND wait_event = 'advisory'
			AND query LIKE 'INSERT INTO upstream_usage_windows%'`).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked > 0 {
			break
		}
		select {
		case ok := <-done:
			t.Fatalf("first flush finished before advisory lock block was observed (ok=%v)", ok)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for window upsert advisory lock block")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Concurrent arrival while PG upsert transaction is blocked and uncommitted.
	m.addPendingWindows(uid, f.now, domain.Usage{InputTokens: 99, OutputTokens: 7, CacheReadTokens: 3}, 2)

	// Release advisory lock so the first flush transaction commits.
	unlock()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("first flushPendingWindows returned false")
		}
	case <-time.After(8 * time.Second):
		t.Fatal("first flushPendingWindows did not finish")
	}

	// Before a second flush, the concurrent arrival must remain pending unmodified
	// (committed snapshot amounts only were subtracted).
	m.winMu.Lock()
	rem := m.pendingWindows[windowBucketKey{upstreamID: uid, kind: "minute", start: f.now.UTC().Truncate(time.Minute)}]
	m.winMu.Unlock()
	wantRem := domain.Usage{InputTokens: 99, OutputTokens: 7, CacheReadTokens: 3, RequestCount: 2}
	if rem != wantRem {
		t.Fatalf("concurrent arrival during commit lost or corrupted: got %+v, want %+v", rem, wantRem)
	}

	if !m.flushPendingWindows(ctx) {
		t.Fatal("second flushPendingWindows failed")
	}
	var u domain.Usage
	err = f.store.Pool().QueryRow(ctx, `SELECT input_tokens, output_tokens, cache_read_tokens, request_count
		FROM upstream_usage_windows WHERE upstream_id = $1 AND window_kind = 'minute' AND window_start = $2`,
		uid, f.now.UTC().Truncate(time.Minute)).Scan(&u.InputTokens, &u.OutputTokens, &u.CacheReadTokens, &u.RequestCount)
	wantPG := domain.Usage{InputTokens: 104, OutputTokens: 9, CacheReadTokens: 3, RequestCount: 3}
	if err != nil || u != wantPG {
		t.Fatalf("PG minute window after two flushes = %+v err=%v, want %+v", u, err, wantPG)
	}
}
