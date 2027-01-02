package runtime

import (
	"crypto/sha256"
	"encoding/binary"
	"net/http"
	"strconv"
	"time"
)

const (
	CooldownReasonRateLimit   = "rate_limit"
	CooldownReasonPermission  = "permission"
	CooldownReasonUpstream5xx = "upstream_5xx"
	CooldownReasonTransport   = "transport"
	CooldownReasonStreamIdle  = "stream_idle"
	CooldownReasonManual      = "manual"
)

const (
	maxCooldownLevel  = 8
	maxLadderCooldown = 15 * time.Minute
)

// NormalizeCooldownReason restricts stored reasons to the controlled enum and
// never persists raw upstream error text. Unknown values collapse to "".
func NormalizeCooldownReason(reason string) string {
	switch reason {
	case CooldownReasonRateLimit, CooldownReasonPermission, CooldownReasonUpstream5xx,
		CooldownReasonTransport, CooldownReasonStreamIdle, CooldownReasonManual:
		return reason
	default:
		return ""
	}
}

// CooldownReasonForStatus maps an upstream response status or transport failure
// to a controlled cooldown reason ("" for health-neutral/other statuses).
func CooldownReasonForStatus(status int, transport bool) string {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return CooldownReasonPermission
	case status == http.StatusTooManyRequests || status == http.StatusPaymentRequired:
		return CooldownReasonRateLimit
	case transport || status == 0:
		return CooldownReasonTransport
	case status >= 500 || status == http.StatusRequestTimeout:
		return CooldownReasonUpstream5xx
	default:
		return ""
	}
}

// ladderCooldownDuration computes the cooldown window for a given level.
// Level 0 is exact base cooldown with zero jitter (legacy-compatible); higher
// levels multiply the base (2x, 4x, 8x, 16x, 32x capped) plus deterministic
// [0, 20%) jitter derived only from upstreamID, level and op timestamp, capped
// at 15 minutes. Identical (upstreamID, level, at, base) always yields identical
// duration so local overlay and PG replay never diverge.
func ladderCooldownDuration(base time.Duration, level int, upstreamID string, at time.Time) time.Duration {
	base = effectiveCooldown(base)
	if level <= 0 {
		return base
	}
	if level > maxCooldownLevel {
		level = maxCooldownLevel
	}
	shift := level
	if shift > 5 {
		shift = 5
	}
	d := base * time.Duration(1<<shift)
	if d <= 0 || d > maxLadderCooldown {
		d = maxLadderCooldown
	}
	span := d / 5
	if span > 0 {
		seed := upstreamID + "|" + strconv.Itoa(level) + "|" + strconv.FormatInt(at.UTC().Unix(), 10)
		sum := sha256.Sum256([]byte(seed))
		j := int64(binary.BigEndian.Uint64(sum[:8]) % uint64(span.Nanoseconds()))
		d += time.Duration(j)
	}
	if d > maxLadderCooldown {
		d = maxLadderCooldown
	}
	return d
}
