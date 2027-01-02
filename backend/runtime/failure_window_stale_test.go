package runtime

import (
	"context"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestFailureRateWindowIgnoresStaleCredentialFailures(t *testing.T) {
	m := New(nil, 3, 30*time.Second)
	ctx := context.Background()
	id := "up-stale-win"

	// New credential fp-new is established.
	m.NoteCredentialChanged(id, "fp-new")

	// Two late failures started under old credential fp-old: health state ignores
	// them, so the sliding failure-rate window must ignore them too.
	for i := 0; i < 2; i++ {
		if _, err := m.RecordFailureWithContext(ctx, id, domain.Usage{}, domain.AttemptMetrics{}, nil, true,
			FailureContext{Reason: CooldownReasonUpstream5xx, CredentialFP: "fp-old"}); err != nil {
			t.Fatal(err)
		}
	}
	// New credential's very first failure must not trigger window-based cooling.
	if _, err := m.RecordFailureWithContext(ctx, id, domain.Usage{}, domain.AttemptMetrics{}, nil, true,
		FailureContext{Reason: CooldownReasonUpstream5xx, CredentialFP: "fp-new"}); err != nil {
		t.Fatal(err)
	}
	states, err := m.States(ctx)
	if err != nil {
		t.Fatal(err)
	}
	st := states[id]
	if st.ConsecutiveFailures != 1 || st.CoolingUntil != nil {
		t.Fatalf("stale credential failures must not feed failure-rate window (new key failure #1 must not cool): %+v", st)
	}
}

func TestFailureRateWindowSkipsSuppressHealthOps(t *testing.T) {
	m := New(nil, 3, 30*time.Second)
	m.NoteCredentialChanged("up-suppress", "fp-new")
	floor, ok := m.sampleFailureRateWindow("up-suppress", localOp{
		kind: opFailure, at: time.Now(), reason: CooldownReasonUpstream5xx, suppressHealth: true,
	}, 3, 30*time.Second)
	if ok || floor != 0 || len(m.healthWin["up-suppress"]) != 0 {
		t.Fatalf("suppressHealth op must never be sampled into failure-rate window: floor=%v ok=%v win=%v", floor, ok, m.healthWin["up-suppress"])
	}
}
