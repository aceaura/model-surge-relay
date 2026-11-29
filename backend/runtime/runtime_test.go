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
		Name: name, Enabled: true, Mode: domain.StrategyFailover,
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
	if _, err := st.Pool().Exec(context.Background(), `TRUNCATE upstream_runtime, policy_cursors,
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
