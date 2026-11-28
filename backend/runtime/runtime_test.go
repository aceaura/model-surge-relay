package runtime

import (
	"context"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/store"
)

type fixture struct {
	store   *store.Store
	manager *Manager
	group   domain.Group
	member  domain.Member
	now     time.Time
}

func newFixture(t *testing.T, threshold int) *fixture {
	t.Helper()
	st, err := store.Open(context.Background(), ":memory:", "DELETE")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	group, err := st.CreateGroup(context.Background(), "model", "", true)
	if err != nil {
		t.Fatal(err)
	}
	members, err := st.ReplaceMembers(context.Background(), group.ID, []domain.MemberInput{{
		Name: "member", Protocol: domain.OpenAIChat, BaseURL: "https://example.test", NativeModel: "native", Headers: map[string]string{}, Enabled: true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{store: st, group: group, member: members[0], now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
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
	return states[f.member.ID]
}

func TestFailureThresholdSuccessAndUsage(t *testing.T) {
	f := newFixture(t, 2)
	ctx := context.Background()
	if err := f.manager.RecordFailure(ctx, f.member.ID, nil, false); err != nil {
		t.Fatal(err)
	}
	state := f.state(t)
	if state.ConsecutiveFailures != 1 || state.CoolingUntil != nil || state.Usage.RequestCount != 0 {
		t.Fatalf("transport failure = %+v", state)
	}
	if err := f.manager.RecordFailure(ctx, f.member.ID, nil, true); err != nil {
		t.Fatal(err)
	}
	state = f.state(t)
	if state.CoolingUntil == nil || !state.CoolingUntil.Equal(f.now.Add(time.Minute)) || state.Usage.RequestCount != 1 {
		t.Fatalf("threshold failure = %+v", state)
	}
	usage := domain.Usage{InputTokens: 10, OutputTokens: 5, CacheReadTokens: 2}
	if err := f.manager.RecordSuccess(ctx, f.member.ID, usage); err != nil {
		t.Fatal(err)
	}
	state = f.state(t)
	if state.ConsecutiveFailures != 0 || state.CoolingUntil != nil || state.Usage.InputTokens != 10 || state.Usage.OutputTokens != 5 || state.Usage.CacheReadTokens != 2 || state.Usage.RequestCount != 2 {
		t.Fatalf("success = %+v", state)
	}
	if err := f.manager.ResetHealth(ctx, f.member.ID); err != nil {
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
	if err := f.manager.RecordFailure(ctx, f.member.ID, &valid, true); err != nil {
		t.Fatal(err)
	}
	if got := f.state(t).CoolingUntil; got == nil || !got.Equal(valid) {
		t.Fatalf("explicit retry after = %v", got)
	}
	earlier := f.now.Add(10 * time.Second)
	if err := f.manager.RecordFailure(ctx, f.member.ID, &earlier, true); err != nil {
		t.Fatal(err)
	}
	if got := f.state(t).CoolingUntil; got == nil || !got.Equal(valid) {
		t.Fatalf("cooldown shortened to %v", got)
	}
	past := f.now.Add(-time.Second)
	tooLate := f.now.Add(24*time.Hour + time.Second)
	for _, candidate := range []*time.Time{&past, &tooLate} {
		if err := f.manager.RecordSuccess(ctx, f.member.ID, domain.Usage{}); err != nil {
			t.Fatal(err)
		}
		if err := f.manager.RecordFailure(ctx, f.member.ID, candidate, true); err != nil {
			t.Fatal(err)
		}
		if got := f.state(t).CoolingUntil; got != nil {
			t.Fatalf("untrusted retry after %v produced %v", candidate, got)
		}
	}
	boundary := f.now.Add(24 * time.Hour)
	if err := f.manager.RecordFailure(ctx, f.member.ID, &boundary, true); err != nil {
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
		if err := f.manager.RecordFailure(ctx, f.member.ID, nil, true); err != nil {
			t.Fatal(err)
		}
	}
	if f.state(t).CoolingUntil != nil {
		t.Fatal("heuristic cooling should be disabled")
	}
	until := f.now.Add(time.Second)
	if err := f.manager.RecordFailure(ctx, f.member.ID, &until, true); err != nil {
		t.Fatal(err)
	}
	if got := f.state(t).CoolingUntil; got == nil || !got.Equal(until) {
		t.Fatalf("explicit cooldown = %v", got)
	}
}

func TestFinalResponseCountsWithoutClearingFailure(t *testing.T) {
	f := newFixture(t, 5)
	ctx := context.Background()
	if err := f.manager.RecordFailure(ctx, f.member.ID, nil, false); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.RecordFinal(ctx, f.member.ID, domain.Usage{InputTokens: 2}); err != nil {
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
	if err != nil || len(views) != 1 || views[0].HasRecord || views[0].Usage.RequestCount != 0 || views[0].UpdatedAt != nil {
		t.Fatalf("empty views = %+v, %v", views, err)
	}
	if err := f.manager.ResetHealth(ctx, f.member.ID); err != nil {
		t.Fatal(err)
	}
	views, _ = f.manager.List(ctx)
	if views[0].HasRecord {
		t.Fatal("reset invented a runtime row")
	}
	if err := f.manager.ResetHealth(ctx, "missing"); err == nil {
		t.Fatal("unknown member reset accepted")
	}
}
