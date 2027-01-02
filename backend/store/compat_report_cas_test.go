package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestSaveUpstreamCompatibilityReportIfTargetMatchesAtomicGuard(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	u := createTestUpstream(t, st, testUpstreamInput("cas-u", domain.OpenAIChat))

	rep := domain.CompatibilityReport{
		CheckedAt: time.Now().UTC(), OverallStatus: domain.CompatOverallCompatible, Protocol: u.Protocol,
		Summary: "probed on old target", Source: "manual",
	}
	// Wrong target (simulating edit between checker check and write) must NOT save.
	changedTarget := u
	changedTarget.NativeModel = u.NativeModel + "-new"
	saved, err := st.SaveUpstreamCompatibilityReportIfTargetMatches(ctx, u.ID, changedTarget, rep)
	if err != nil {
		t.Fatal(err)
	}
	if saved {
		t.Fatal("conditional save succeeded for non-matching probe target")
	}

	// Matching target saves atomically.
	saved, err = st.SaveUpstreamCompatibilityReportIfTargetMatches(ctx, u.ID, u, rep)
	if err != nil || !saved {
		t.Fatalf("conditional save on matching target failed: saved=%v err=%v", saved, err)
	}

	// Edit native_model (clears report) then try to write stale report from old snapshot -> must be rejected.
	input := testUpstreamInput("cas-u", domain.OpenAIChat)
	input.BaseURL = u.BaseURL
	key := u.APIKey
	input.APIKey = &key
	input.NativeModel = u.NativeModel + "-v2"
	got, err := st.UpdateUpstream(ctx, u.ID, input)
	if err != nil || got.CompatReport != nil {
		t.Fatalf("precondition: UpdateUpstream must clear report, got=%+v err=%v", got.CompatReport, err)
	}
	saved, err = st.SaveUpstreamCompatibilityReportIfTargetMatches(ctx, u.ID, u, rep)
	if err != nil || saved {
		t.Fatalf("stale report overwrote cleared report after concurrent edit: saved=%v err=%v", saved, err)
	}
	after, err := st.GetUpstream(ctx, u.ID)
	if err != nil || after.CompatReport != nil {
		t.Fatalf("stale compat_report present after target edit: %+v err=%v", after.CompatReport, err)
	}
}
