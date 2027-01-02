package runtime

import (
	"context"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestFailureRateWindowCatchesIntermittentFailures(t *testing.T) {
	m := New(nil, 3, 30*time.Second)
	ctx := context.Background()
	id := "up-intermittent"

	// threshold=3 consecutive failures never reached because a success resets
	// ConsecutiveFailures, but window failures reach 3/4 (>50%) -> must cool now.
	pattern := []bool{false, false, true, false} // true = success
	for _, okSample := range pattern {
		var err error
		if okSample {
			err = m.RecordSuccess(ctx, id, domain.Usage{InputTokens: 10})
		} else {
			_, err = m.RecordFailureWithContext(ctx, id, domain.Usage{}, domain.AttemptMetrics{}, nil, true,
				FailureContext{Reason: CooldownReasonUpstream5xx})
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	states, err := m.States(ctx)
	if err != nil {
		t.Fatal(err)
	}
	st := states[id]
	if st.CoolingUntil == nil {
		t.Fatal("intermittent failures (3 of 4 within window) must trigger rate-based cooling")
	}
	if st.ConsecutiveFailures >= 3 {
		t.Fatalf("expected consecutive failures below threshold (was reset by success), got %d", st.ConsecutiveFailures)
	}
}

func TestFailureRateWindowRespectsExplicitThresholdFloor(t *testing.T) {
	m := New(nil, 5, 30*time.Second)
	ctx := context.Background()
	id := "up-threshold-floor"
	// With threshold=5, the first 4 failures must NOT cool even though failure rate is 100%.
	for i := 1; i <= 4; i++ {
		_, err := m.RecordFailureWithContext(ctx, id, domain.Usage{}, domain.AttemptMetrics{}, nil, true,
			FailureContext{Reason: CooldownReasonUpstream5xx})
		if err != nil {
			t.Fatal(err)
		}
		states, _ := m.States(ctx)
		if st := states[id]; st.CoolingUntil != nil {
			t.Fatalf("failure #%d must not cool below explicit threshold=5", i)
		}
	}
}
