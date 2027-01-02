package runtime

import (
	"time"
)

const failureRateWindowDuration = 60 * time.Second

type healthSample struct {
	at time.Time
	ok bool
}

// sampleFailureRateWindow records a real attempt outcome (success or failure) in
// an in-memory 60s sliding window and returns the base cooldown duration as a
// floor when intermittent failures exceed both the configured failure-count
// threshold and 50% failure rate. It returns ok=false when no floor applies.
func (m *Manager) sampleFailureRateWindow(upstreamID string, op localOp, threshold int, cooldown time.Duration) (time.Duration, bool) {
	if upstreamID == "" || threshold <= 0 {
		return 0, false
	}
	// Permission failures (401/403) have their own dedicated cooldown rule and
	// must not be stretched by the generic failure-rate window.
	if op.permissionClass || NormalizeCooldownReason(op.reason) == CooldownReasonPermission {
		return 0, false
	}
	if op.kind != opSuccess && op.kind != opFailure && op.kind != opCommittedFailure {
		return 0, false
	}
	now := op.at.UTC().Truncate(time.Microsecond)
	m.healthWinMu.Lock()
	defer m.healthWinMu.Unlock()
	if m.healthWin == nil {
		m.healthWin = make(map[string][]healthSample)
	}
	cutoff := now.Add(-failureRateWindowDuration)
	kept := m.healthWin[upstreamID][:0]
	fails := 0
	for _, s := range m.healthWin[upstreamID] {
		if s.at.Before(cutoff) || s.at.After(now.Add(failureRateWindowDuration)) {
			continue
		}
		kept = append(kept, s)
		if !s.ok {
			fails++
		}
	}
	okSample := op.kind == opSuccess
	kept = append(kept, healthSample{at: now, ok: okSample})
	if !okSample {
		fails++
	}
	m.healthWin[upstreamID] = kept

	total := len(kept)
	// Require accumulated failures within the window to reach the configured
	// consecutive-failure threshold, so lowering failure-rate detection never
	// shortens an operator's explicit threshold floor.
	if !okSample && fails >= threshold && total >= threshold && fails*2 > total {
		return effectiveCooldown(cooldown), true
	}
	return 0, false
}
