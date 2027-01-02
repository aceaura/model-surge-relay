package runtime

import (
	"context"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestResetHealthClearsFailureRateWindow(t *testing.T) {
	m := New(nil, 3, 30*time.Second)
	ctx := context.Background()
	id := "up-reset-win"
	for i := 0; i < 2; i++ {
		if _, err := m.RecordFailureWithContext(ctx, id, domain.Usage{}, domain.AttemptMetrics{}, nil, true,
			FailureContext{Reason: CooldownReasonUpstream5xx}); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.ResetHealth(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := m.RecordFailureWithContext(ctx, id, domain.Usage{}, domain.AttemptMetrics{}, nil, true,
		FailureContext{Reason: CooldownReasonUpstream5xx}); err != nil {
		t.Fatal(err)
	}
	states, _ := m.States(ctx)
	st := states[id]
	if st.ConsecutiveFailures != 1 || st.CoolingUntil != nil {
		t.Fatalf("after ResetHealth failure-rate window must restart clean (1 failure must not cool): %+v", st)
	}
}

func TestNoteCredentialChangedClearsFailureRateWindow(t *testing.T) {
	m := New(nil, 3, 30*time.Second)
	ctx := context.Background()
	id := "up-rotate-win"
	for i := 0; i < 2; i++ {
		if _, err := m.RecordFailureWithContext(ctx, id, domain.Usage{}, domain.AttemptMetrics{}, nil, true,
			FailureContext{Reason: CooldownReasonUpstream5xx, CredentialFP: "fpA"}); err != nil {
			t.Fatal(err)
		}
	}
	m.NoteCredentialChanged(id, "fpB")
	if _, err := m.RecordFailureWithContext(ctx, id, domain.Usage{}, domain.AttemptMetrics{}, nil, true,
		FailureContext{Reason: CooldownReasonUpstream5xx, CredentialFP: "fpB"}); err != nil {
		t.Fatal(err)
	}
	states, _ := m.States(ctx)
	st := states[id]
	if st.ConsecutiveFailures != 1 || st.CoolingUntil != nil {
		t.Fatalf("after credential rotation window must restart for new key (1 failure must not cool): %+v", st)
	}
}
