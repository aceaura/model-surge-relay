package runtime

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/store"
)

func TestInflightReleaseIsIdempotentAndSnapshotIsIsolated(t *testing.T) {
	manager := &Manager{}
	releaseFirst := manager.BeginAttempt("upstream")
	releaseSecond := manager.BeginAttempt("upstream")
	releaseOther := manager.BeginAttempt("other")
	snapshot := manager.InflightSnapshot()
	if snapshot["upstream"] != 2 || snapshot["other"] != 1 {
		t.Fatalf("inflight snapshot = %+v", snapshot)
	}
	snapshot["upstream"] = 99
	if manager.InflightSnapshot()["upstream"] != 2 {
		t.Fatal("snapshot aliases manager state")
	}
	releaseFirst()
	releaseFirst()
	if got := manager.InflightSnapshot(); got["upstream"] != 1 || got["other"] != 1 {
		t.Fatalf("idempotent release = %+v", got)
	}
	releaseSecond()
	releaseOther()
	if got := manager.InflightSnapshot(); len(got) != 0 {
		t.Fatalf("released attempts left inflight entries: %+v", got)
	}
}

func TestCooldownGetterAppliesToNextFailureState(t *testing.T) {
	threshold := 3
	cooldown := time.Minute
	manager := New(nil, func() (int, time.Duration) { return threshold, cooldown })
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	state := domain.Runtime{UpstreamID: "upstream"}
	manager.applyFailure(&state, now, nil, false)
	if state.CoolingUntil != nil {
		t.Fatalf("failure below initial threshold cooled until %v", state.CoolingUntil)
	}
	threshold = 2
	cooldown = 2 * time.Minute
	manager.applyFailure(&state, now, nil, true)
	want := now.Add(2 * time.Minute)
	if state.CoolingUntil == nil || !state.CoolingUntil.Equal(want) {
		t.Fatalf("cooling deadline = %v, want %v", state.CoolingUntil, want)
	}
	if state.ConsecutiveFailures != 2 || state.Usage.RequestCount != 1 {
		t.Fatalf("failure state = %+v", state)
	}
}

func TestPerformanceEWMAFirstAndSubsequentSamples(t *testing.T) {
	state := domain.Runtime{}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	applyPerformance(&state, domain.AttemptMetrics{TTFT: 100 * time.Millisecond, ThroughputTPS: 50, FirstByte: true}, now)
	if state.LastTTFT == nil || *state.LastTTFT != 100*time.Millisecond || state.TTFTEWMA == nil || *state.TTFTEWMA != 100*time.Millisecond ||
		state.LastThroughputTPS == nil || *state.LastThroughputTPS != 50 || state.ThroughputEWMA == nil || *state.ThroughputEWMA != 50 ||
		state.LatencySamples != 1 || state.ThroughputSamples != 1 || state.PerformanceUpdatedAt == nil || !state.PerformanceUpdatedAt.Equal(now) {
		t.Fatalf("first performance sample = %+v", state)
	}
	applyPerformance(&state, domain.AttemptMetrics{TTFT: 200 * time.Millisecond, ThroughputTPS: 100, FirstByte: true}, now.Add(time.Second))
	if got := *state.TTFTEWMA; got != 120*time.Millisecond {
		t.Fatalf("TTFT EWMA = %v, want 120ms", got)
	}
	if got := *state.ThroughputEWMA; got != 60 {
		t.Fatalf("throughput EWMA = %v, want 60", got)
	}
	if *state.LastTTFT != 200*time.Millisecond || *state.LastThroughputTPS != 100 || state.LatencySamples != 2 || state.ThroughputSamples != 2 {
		t.Fatalf("second performance sample = %+v", state)
	}
}

func TestInvalidPerformanceMetricsDoNotInventSamples(t *testing.T) {
	state := domain.Runtime{}
	applyPerformance(&state, domain.AttemptMetrics{TTFT: time.Second, ThroughputTPS: 20}, time.Now())
	if state.TTFTEWMA != nil || state.ThroughputEWMA != nil || state.PerformanceUpdatedAt != nil {
		t.Fatalf("missing first byte invented samples: %+v", state)
	}
	applyPerformance(&state, domain.AttemptMetrics{TTFT: time.Second, ThroughputTPS: 20, FirstByte: true}, time.Now())
	applyPerformance(&state, domain.AttemptMetrics{TTFT: -time.Second, ThroughputTPS: -1, FirstByte: true}, time.Now())
	if state.LatencySamples != 1 || state.ThroughputSamples != 1 || *state.LastTTFT != time.Second || *state.LastThroughputTPS != 20 {
		t.Fatalf("invalid samples changed performance: %+v", state)
	}
}

type fixture struct {
	store    *store.Store
	manager  *Manager
	policy   domain.PolicyDetail
	upstream domain.Upstream
	now      time.Time
}

func createUpstream(t *testing.T, st *store.Store, name string, enabled bool) domain.Upstream {
	t.Helper()
	key := "runtime-secret"
	upstream, err := st.CreateUpstream(context.Background(), domain.UpstreamInput{
		Name: name, Protocol: domain.OpenAIChat, BaseURL: "https://example.test", NativeModel: "native",
		APIKey: &key, Headers: map[string]string{}, Enabled: enabled,
	})
	if err != nil {
		t.Fatal(err)
	}
	return upstream
}

func createPolicy(t *testing.T, st *store.Store, name, upstreamID string) domain.PolicyDetail {
	t.Helper()
	policy, err := st.CreatePolicy(context.Background(), domain.PolicyInput{
		Name: name, Enabled: true, Mode: domain.OrderFailover,
		Upstreams: []domain.PolicyUpstreamBindingInput{{UpstreamID: upstreamID, Enabled: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return policy
}

func newFixture(t *testing.T, threshold int) *fixture {
	t.Helper()
	st := testenv.Open(t)
	if _, err := st.Pool().Exec(context.Background(), `TRUNCATE upstream_usage_windows, upstream_runtime, policy_cursors,
		downstreams, policy_upstreams, policies, upstreams CASCADE`); err != nil {
		t.Fatalf("truncate policy runtime tables: %v", err)
	}
	upstream := createUpstream(t, st, "upstream", true)
	policy := createPolicy(t, st, "model", upstream.ID)
	f := &fixture{
		store: st, policy: policy, upstream: upstream,
		now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
	f.manager = New(st, threshold, time.Minute)
	f.manager.Now = func() time.Time { return f.now }
	return f
}

func (f *fixture) state(t *testing.T) domain.Runtime {
	t.Helper()
	states, err := f.manager.States(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return states[f.upstream.ID]
}

func TestCooldownGetterAppliesToNextFailureAndReturnsDeadline(t *testing.T) {
	f := newFixture(t, 3)
	threshold := 3
	cooldown := time.Minute
	f.manager = New(f.store, func() (int, time.Duration) { return threshold, cooldown })
	f.manager.Now = func() time.Time { return f.now }
	ctx := context.Background()

	cooledUntil, err := f.manager.RecordFailureWithCooldown(ctx, f.upstream.ID, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if cooledUntil != nil {
		t.Fatalf("failure below initial threshold cooled until %v", cooledUntil)
	}

	threshold = 2
	cooldown = 2 * time.Minute
	cooledUntil, err = f.manager.RecordFailureWithCooldown(ctx, f.upstream.ID, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	want := f.now.Add(2 * time.Minute)
	if cooledUntil == nil || !cooledUntil.Equal(want) {
		t.Fatalf("cooling deadline = %v, want %v", cooledUntil, want)
	}
	if got := f.state(t).CoolingUntil; got == nil || !got.Equal(want) {
		t.Fatalf("persisted cooling deadline = %v, want %v", got, want)
	}
}

func TestFailureThresholdSuccessAndUsage(t *testing.T) {
	f := newFixture(t, 2)
	ctx := context.Background()
	if err := f.manager.RecordFailure(ctx, f.upstream.ID, nil, false); err != nil {
		t.Fatal(err)
	}
	state := f.state(t)
	if state.UpstreamID != f.upstream.ID || state.ConsecutiveFailures != 1 || state.CoolingUntil != nil || state.Usage.RequestCount != 0 {
		t.Fatalf("transport failure = %+v", state)
	}
	if err := f.manager.RecordFailure(ctx, f.upstream.ID, nil, true); err != nil {
		t.Fatal(err)
	}
	state = f.state(t)
	if state.CoolingUntil == nil || !state.CoolingUntil.Equal(f.now.Add(time.Minute)) || state.Usage.RequestCount != 1 {
		t.Fatalf("threshold failure = %+v", state)
	}
	usage := domain.Usage{InputTokens: 10, OutputTokens: 5, CacheReadTokens: 2}
	if err := f.manager.RecordSuccess(ctx, f.upstream.ID, usage); err != nil {
		t.Fatal(err)
	}
	state = f.state(t)
	if state.ConsecutiveFailures != 0 || state.CoolingUntil != nil || state.Usage.InputTokens != 10 || state.Usage.OutputTokens != 5 || state.Usage.CacheReadTokens != 2 || state.Usage.RequestCount != 2 {
		t.Fatalf("success = %+v", state)
	}
	if err := f.manager.ResetHealth(ctx, f.upstream.ID); err != nil {
		t.Fatal(err)
	}
	state = f.state(t)
	if state.Usage.InputTokens != 10 || state.Usage.RequestCount != 2 || state.ConsecutiveFailures != 0 {
		t.Fatalf("reset discarded usage: %+v", state)
	}
}

func TestRetryAfterBoundsAndExistingLaterCooldown(t *testing.T) {
	f := newFixture(t, 100)
	ctx := context.Background()
	valid := f.now.Add(30 * time.Second)
	if err := f.manager.RecordFailure(ctx, f.upstream.ID, &valid, true); err != nil {
		t.Fatal(err)
	}
	if got := f.state(t).CoolingUntil; got == nil || !got.Equal(valid) {
		t.Fatalf("explicit retry after = %v", got)
	}
	earlier := f.now.Add(10 * time.Second)
	if err := f.manager.RecordFailure(ctx, f.upstream.ID, &earlier, true); err != nil {
		t.Fatal(err)
	}
	if got := f.state(t).CoolingUntil; got == nil || !got.Equal(valid) {
		t.Fatalf("cooldown shortened to %v", got)
	}
	past := f.now.Add(-time.Second)
	tooLate := f.now.Add(24*time.Hour + time.Second)
	for _, candidate := range []*time.Time{&past, &tooLate} {
		if err := f.manager.RecordSuccess(ctx, f.upstream.ID, domain.Usage{}); err != nil {
			t.Fatal(err)
		}
		if err := f.manager.RecordFailure(ctx, f.upstream.ID, candidate, true); err != nil {
			t.Fatal(err)
		}
		if got := f.state(t).CoolingUntil; got != nil {
			t.Fatalf("untrusted retry after %v produced %v", candidate, got)
		}
	}
	boundary := f.now.Add(24 * time.Hour)
	if err := f.manager.RecordFailure(ctx, f.upstream.ID, &boundary, true); err != nil {
		t.Fatal(err)
	}
	if got := f.state(t).CoolingUntil; got == nil || !got.Equal(boundary) {
		t.Fatalf("24h boundary = %v", got)
	}
}

func TestThresholdZeroDisablesHeuristicButNotExplicitReset(t *testing.T) {
	f := newFixture(t, 0)
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		if err := f.manager.RecordFailure(ctx, f.upstream.ID, nil, true); err != nil {
			t.Fatal(err)
		}
	}
	if f.state(t).CoolingUntil != nil {
		t.Fatal("heuristic cooling should be disabled")
	}
	until := f.now.Add(time.Second)
	if err := f.manager.RecordFailure(ctx, f.upstream.ID, &until, true); err != nil {
		t.Fatal(err)
	}
	if got := f.state(t).CoolingUntil; got == nil || !got.Equal(until) {
		t.Fatalf("explicit cooldown = %v", got)
	}
}

func TestFinalResponseCountsWithoutClearingFailure(t *testing.T) {
	f := newFixture(t, 5)
	ctx := context.Background()
	if err := f.manager.RecordFailure(ctx, f.upstream.ID, nil, false); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.RecordFinal(ctx, f.upstream.ID, domain.Usage{InputTokens: 2}); err != nil {
		t.Fatal(err)
	}
	state := f.state(t)
	if state.ConsecutiveFailures != 1 || state.Usage.RequestCount != 1 || state.Usage.InputTokens != 2 {
		t.Fatalf("final response = %+v", state)
	}
}

func TestListIncludesDisabledAndNoRecordAndResetUnknown(t *testing.T) {
	f := newFixture(t, 3)
	ctx := context.Background()
	views, err := f.manager.List(ctx)
	if err != nil || len(views) != 1 || views[0].UpstreamID != f.upstream.ID || views[0].HasRecord || views[0].Usage.RequestCount != 0 || views[0].UpdatedAt != nil {
		t.Fatalf("empty views = %+v, %v", views, err)
	}
	if err := f.manager.ResetHealth(ctx, f.upstream.ID); err != nil {
		t.Fatal(err)
	}
	views, err = f.manager.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if views[0].HasRecord {
		t.Fatal("reset invented a runtime row")
	}
	if err := f.manager.ResetHealth(ctx, "missing"); err == nil {
		t.Fatal("unknown upstream reset accepted")
	}

	disabled := createUpstream(t, f.store, "disabled", false)
	views, err = f.manager.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, view := range views {
		if view.UpstreamID == disabled.ID {
			found = true
			if view.Enabled || view.HasRecord || view.PolicyIDs == nil || view.PolicyNames == nil {
				t.Fatalf("disabled upstream view = %+v", view)
			}
		}
	}
	if !found {
		t.Fatalf("disabled upstream missing from views: %+v", views)
	}
}

func TestRuntimeViewIncludesEveryPolicyForSharedUpstream(t *testing.T) {
	f := newFixture(t, 3)
	ctx := context.Background()
	another := createPolicy(t, f.store, "another", f.upstream.ID)
	usage := domain.Usage{InputTokens: 7, OutputTokens: 11, CacheReadTokens: 13, RequestCount: 17}
	if err := f.manager.AddUsage(ctx, f.upstream.ID, usage); err != nil {
		t.Fatal(err)
	}

	views, err := f.manager.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var matches []domain.RuntimeView
	for _, view := range views {
		if view.UpstreamID == f.upstream.ID {
			matches = append(matches, view)
		}
	}
	if len(matches) != 1 {
		t.Fatalf("shared upstream views = %+v, want one upstream-centric row", views)
	}
	view := matches[0]
	if view.UpstreamName != f.upstream.Name || !view.HasRecord || view.Usage != usage {
		t.Fatalf("shared runtime view = %+v", view)
	}
	wantIDs := []string{another.ID, f.policy.ID}
	wantNames := []string{"another", "model"}
	if !reflect.DeepEqual(view.PolicyIDs, wantIDs) || !reflect.DeepEqual(view.PolicyNames, wantNames) {
		t.Fatalf("policies = (%v, %v), want (%v, %v)", view.PolicyIDs, view.PolicyNames, wantIDs, wantNames)
	}
}

func TestConcurrentManagersFailureAndUsageDoNotLoseUpdates(t *testing.T) {
	f := newFixture(t, 1000)
	otherStore := testenv.Open(t)
	other := New(otherStore, 1000, time.Minute)
	other.Now = func() time.Time { return f.now }
	ctx := context.Background()
	const workers = 20
	start := make(chan struct{})
	errs := make(chan error, workers*2)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			manager := f.manager
			if i%2 == 1 {
				manager = other
			}
			if err := manager.RecordFailure(ctx, f.upstream.ID, nil, true); err != nil {
				errs <- err
			}
			usage := domain.Usage{InputTokens: 2, OutputTokens: 3, CacheReadTokens: 4, RequestCount: 5}
			if err := manager.AddUsage(ctx, f.upstream.ID, usage); err != nil {
				errs <- err
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent write: %v", err)
	}
	state := f.state(t)
	want := domain.Usage{InputTokens: workers * 2, OutputTokens: workers * 3, CacheReadTokens: workers * 4, RequestCount: workers * 6}
	if state.ConsecutiveFailures != workers || state.Usage != want {
		t.Fatalf("lost concurrent update: failures=%d usage=%+v, want failures=%d usage=%+v", state.ConsecutiveFailures, state.Usage, workers, want)
	}
	if err := f.manager.ResetHealth(ctx, f.upstream.ID); err != nil {
		t.Fatal(err)
	}
	state = f.state(t)
	if state.ConsecutiveFailures != 0 || state.CoolingUntil != nil || state.Usage != want {
		t.Fatalf("reset changed cumulative usage: %+v", state)
	}
}

func TestPerformancePersistenceNullableListAndReset(t *testing.T) {
	f := newFixture(t, 3)
	ctx := context.Background()
	views, err := f.manager.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if views[0].TTFTMS != nil || views[0].ThroughputTPS != nil || views[0].WindowUsage != nil {
		t.Fatalf("empty performance/window should be null: %+v", views[0])
	}
	if err := f.manager.RecordSuccessWithMetrics(ctx, f.upstream.ID, domain.Usage{InputTokens: 4, OutputTokens: 8},
		domain.AttemptMetrics{TTFT: 100 * time.Millisecond, ThroughputTPS: 40, FirstByte: true}); err != nil {
		t.Fatal(err)
	}
	state := f.state(t)
	if state.TTFTEWMA == nil || *state.TTFTEWMA != 100*time.Millisecond || state.LastTTFT == nil || *state.LastTTFT != 100*time.Millisecond ||
		state.ThroughputEWMA == nil || *state.ThroughputEWMA != 40 || state.LastThroughputTPS == nil || *state.LastThroughputTPS != 40 ||
		state.LatencySamples != 1 || state.ThroughputSamples != 1 || state.PerformanceUpdatedAt == nil {
		t.Fatalf("persisted first sample = %+v", state)
	}
	if err := f.manager.RecordFinalWithMetrics(ctx, f.upstream.ID, domain.Usage{},
		domain.AttemptMetrics{TTFT: 200 * time.Millisecond, ThroughputTPS: 80, FirstByte: true}); err != nil {
		t.Fatal(err)
	}
	state = f.state(t)
	if *state.TTFTEWMA != 120*time.Millisecond || *state.ThroughputEWMA != 48 || state.LatencySamples != 2 || state.ThroughputSamples != 2 {
		t.Fatalf("persisted EWMA = %+v", state)
	}
	views, err = f.manager.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if views[0].TTFTMS == nil || *views[0].TTFTMS != 120 || views[0].ThroughputTPS == nil || *views[0].ThroughputTPS != 48 ||
		views[0].WindowUsage == nil || views[0].WindowUsage.RequestCount != 2 {
		t.Fatalf("runtime performance view = %+v", views[0])
	}
	if err := f.manager.ResetHealth(ctx, f.upstream.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.state(t); got.TTFTEWMA == nil || *got.TTFTEWMA != 120*time.Millisecond || got.ThroughputEWMA == nil || *got.ThroughputEWMA != 48 ||
		got.WindowUsage == nil || got.WindowUsage.RequestCount != 2 {
		t.Fatalf("reset discarded performance/windows: %+v", got)
	}
}

func TestUsageWindowsAndRequestCountSemantics(t *testing.T) {
	f := newFixture(t, 100)
	ctx := context.Background()
	if err := f.manager.RecordFailure(ctx, f.upstream.ID, nil, false); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := f.store.Pool().QueryRow(ctx, `SELECT count(*) FROM upstream_usage_windows`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("transport failure created %d usage windows", rows)
	}
	// Response methods own request_count; a payload's RequestCount is ignored.
	if err := f.manager.RecordSuccess(ctx, f.upstream.ID, domain.Usage{InputTokens: 10, OutputTokens: 5, CacheReadTokens: 2, RequestCount: 99}); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.RecordFailure(ctx, f.upstream.ID, nil, true); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.AddUsage(ctx, f.upstream.ID, domain.Usage{InputTokens: 1, OutputTokens: 2, CacheReadTokens: 3, RequestCount: 4}); err != nil {
		t.Fatal(err)
	}
	windows, err := f.manager.CurrentUsageWindows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := windows[f.upstream.ID].Minute; got == nil || *got != (domain.Usage{InputTokens: 11, OutputTokens: 7, CacheReadTokens: 5, RequestCount: 6}) {
		t.Fatalf("initial minute window = %+v", got)
	}
	if got := windows[f.upstream.ID].Day; got == nil || *got != *windows[f.upstream.ID].Minute {
		t.Fatalf("initial day window = %+v", got)
	}

	f.now = f.now.Add(time.Minute)
	if err := f.manager.RecordFinal(ctx, f.upstream.ID, domain.Usage{OutputTokens: 1, RequestCount: 99}); err != nil {
		t.Fatal(err)
	}
	windows, err = f.manager.CurrentUsageWindows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := windows[f.upstream.ID].Minute; got == nil || *got != (domain.Usage{OutputTokens: 1, RequestCount: 1}) {
		t.Fatalf("next minute window = %+v", got)
	}
	if got := windows[f.upstream.ID].Day; got == nil || *got != (domain.Usage{InputTokens: 11, OutputTokens: 8, CacheReadTokens: 5, RequestCount: 7}) {
		t.Fatalf("aggregated UTC day window = %+v", got)
	}
	previousDay := f.now.UTC().Truncate(24 * time.Hour)
	f.now = f.now.Add(24 * time.Hour)
	if err := f.manager.RecordSuccess(ctx, f.upstream.ID, domain.Usage{}); err != nil {
		t.Fatal(err)
	}
	windows, err = f.manager.CurrentUsageWindows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := windows[f.upstream.ID].Day; got == nil || *got != (domain.Usage{RequestCount: 1}) {
		t.Fatalf("next UTC day window = %+v", got)
	}
	var previous domain.Usage
	if err := f.store.Pool().QueryRow(ctx, `SELECT input_tokens, output_tokens, cache_read_tokens, request_count
		FROM upstream_usage_windows WHERE upstream_id = $1 AND window_kind = 'day' AND window_start = $2`,
		f.upstream.ID, previousDay).Scan(&previous.InputTokens, &previous.OutputTokens, &previous.CacheReadTokens, &previous.RequestCount); err != nil {
		t.Fatal(err)
	}
	if previous != (domain.Usage{InputTokens: 11, OutputTokens: 8, CacheReadTokens: 5, RequestCount: 7}) {
		t.Fatalf("previous day was overwritten: %+v", previous)
	}
	if got := f.state(t).Usage.RequestCount; got != 8 {
		t.Fatalf("cumulative request count = %d, want 8", got)
	}
}

func TestOldCumulativeRowsDoNotInventWindows(t *testing.T) {
	f := newFixture(t, 3)
	if _, err := f.store.Pool().Exec(context.Background(), `INSERT INTO upstream_runtime
		(upstream_id, input_tokens, output_tokens, cache_read_tokens, request_count, updated_at)
		VALUES ($1, 100, 200, 300, 400, $2)`, f.upstream.ID, f.now); err != nil {
		t.Fatal(err)
	}
	windows, err := f.manager.CurrentUsageWindows(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(windows) != 0 {
		t.Fatalf("cumulative row invented current windows: %+v", windows)
	}
	state := f.state(t)
	if state.WindowUsage != nil || state.Usage.RequestCount != 400 {
		t.Fatalf("old cumulative state = %+v", state)
	}
}

func TestConcurrentPerformanceUpdatesKeepEverySample(t *testing.T) {
	f := newFixture(t, 3)
	other := New(testenv.Open(t), 3, time.Minute)
	other.Now = func() time.Time { return f.now }
	ctx := context.Background()
	const workers = 20
	start := make(chan struct{})
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			manager := f.manager
			if i%2 == 1 {
				manager = other
			}
			err := manager.RecordSuccessWithMetrics(ctx, f.upstream.ID, domain.Usage{InputTokens: 1},
				domain.AttemptMetrics{TTFT: 100 * time.Millisecond, ThroughputTPS: 25, FirstByte: true})
			errs <- err
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("concurrent performance update: %v", err)
		}
	}
	state := f.state(t)
	if state.LatencySamples != workers || state.ThroughputSamples != workers || state.TTFTEWMA == nil || *state.TTFTEWMA != 100*time.Millisecond ||
		state.ThroughputEWMA == nil || *state.ThroughputEWMA != 25 || state.Usage.RequestCount != workers || state.Usage.InputTokens != workers {
		t.Fatalf("concurrent performance samples lost: %+v", state)
	}
	// upstream_runtime above is synchronous across instances. Pure window
	// observations are buffered per Manager and batch-upserted additively (250ms
	// ticker or own Manager's CurrentUsageWindows); cross-instance visibility
	// converges once both Managers flush their pending buffers, without loss or
	// double counting. Each Manager immediately accounts for its own writes.
	ownWins, err := f.manager.CurrentUsageWindows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	otherWins, err := other.CurrentUsageWindows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := ownWins[f.upstream.ID].Minute; got == nil || got.RequestCount < workers/2 || got.InputTokens < workers/2 {
		t.Fatalf("own manager window missed local writes: %+v", got)
	}
	if got := otherWins[f.upstream.ID].Minute; got == nil || got.RequestCount < workers/2 || got.InputTokens < workers/2 {
		t.Fatalf("other manager window missed local writes: %+v", got)
	}
	windows, err := f.manager.CurrentUsageWindows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := windows[f.upstream.ID].Minute; got == nil || got.RequestCount != workers || got.InputTokens != workers {
		t.Fatalf("concurrent window updates lost after convergence: %+v", got)
	}
	again, err := f.manager.CurrentUsageWindows(ctx)
	if err != nil || again[f.upstream.ID].Minute == nil || *again[f.upstream.ID].Minute != *windows[f.upstream.ID].Minute {
		t.Fatalf("window double-counted on repeat read: %+v err=%v want %+v", again[f.upstream.ID].Minute, err, windows[f.upstream.ID].Minute)
	}
}

func TestStatesAndListProjectInflightWithoutRuntimeRecord(t *testing.T) {
	f := newFixture(t, 3)
	release := f.manager.BeginAttempt(f.upstream.ID)
	states, err := f.manager.States(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := states[f.upstream.ID].Inflight; got != 1 {
		t.Fatalf("states inflight = %d, want 1", got)
	}
	views, err := f.manager.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if views[0].Inflight != 1 || views[0].HasRecord || views[0].UpdatedAt != nil {
		t.Fatalf("inflight-only view = %+v", views[0])
	}
	release()
	release()
	views, err = f.manager.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if views[0].Inflight != 0 {
		t.Fatalf("released inflight view = %+v", views[0])
	}
}

func TestConcurrentSuccessAndFinalCounters(t *testing.T) {
	f := newFixture(t, 3)
	otherStore := testenv.Open(t)
	other := New(otherStore, 3, time.Minute)
	other.Now = func() time.Time { return f.now }
	ctx := context.Background()
	const workers = 16
	start := make(chan struct{})
	errs := make(chan error, workers*2)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			<-start
			manager := f.manager
			if i%2 == 1 {
				manager = other
			}
			if err := manager.RecordSuccess(ctx, f.upstream.ID, domain.Usage{InputTokens: 1}); err != nil {
				errs <- err
			}
		}(i)
		go func(i int) {
			defer wg.Done()
			<-start
			manager := other
			if i%2 == 1 {
				manager = f.manager
			}
			if err := manager.RecordFinal(ctx, f.upstream.ID, domain.Usage{OutputTokens: 2}); err != nil {
				errs <- err
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent write: %v", err)
	}
	state := f.state(t)
	if state.Usage.RequestCount != workers*2 || state.Usage.InputTokens != workers || state.Usage.OutputTokens != workers*2 {
		t.Fatalf("success/final counters lost updates: %+v", state.Usage)
	}
}
