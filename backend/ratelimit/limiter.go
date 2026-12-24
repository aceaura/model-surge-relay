package ratelimit

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/aceaura/model-surge-relay/backend/cache"
)

const rpmScript = `
local c = tonumber(redis.call('GET', KEYS[1]) or '0')
if c >= tonumber(ARGV[1]) then
  return -1
end
local n = redis.call('INCR', KEYS[1])
if n == 1 then
  redis.call('EXPIRE', KEYS[1], 70)
end
return n
`

type windowKey struct {
	downstreamID string
	minute       int64
}

// Limiter enforces downstream RPM (cross-instance via Redis, local fallback on
// Redis miss/failure) and per-instance concurrency limits.
type Limiter struct {
	backend cache.Backend

	mu            sync.Mutex
	active        map[string]int
	localCounts   map[windowKey]int
	lastSeenMinut int64
}

func New(backend cache.Backend) *Limiter {
	return &Limiter{
		backend:     backend,
		active:      make(map[string]int),
		localCounts: make(map[windowKey]int),
	}
}

// Acquire checks concurrency first, then RPM. The returned release function is
// always non-nil, safe to defer even when allowed is false, and idempotent.
func (l *Limiter) Acquire(ctx context.Context, downstreamID string, rpm, maxConcurrency int) (release func(), allowed bool, retryAfterSec int, remainingRPM int) {
	now := time.Now()
	minute := now.Unix() / 60
	nextMinuteUnix := (minute + 1) * 60
	retryAfterRPM := int(nextMinuteUnix - now.Unix())
	if retryAfterRPM < 1 {
		retryAfterRPM = 1
	}

	l.mu.Lock()
	if l.localCounts == nil {
		l.localCounts = make(map[windowKey]int)
	}
	if l.active == nil {
		l.active = make(map[string]int)
	}
	if minute != l.lastSeenMinut {
		for key := range l.localCounts {
			if key.minute < minute-1 {
				delete(l.localCounts, key)
			}
		}
		l.lastSeenMinut = minute
	}
	concurrencyHeld := false
	if maxConcurrency > 0 {
		if l.active[downstreamID] >= maxConcurrency {
			l.mu.Unlock()
			remaining := -1
			if rpm > 0 {
				remaining = 0
			}
			return noopRelease, false, 1, remaining
		}
		l.active[downstreamID]++
		concurrencyHeld = true
	}
	l.mu.Unlock()

	var once sync.Once
	release = func() {
		once.Do(func() {
			if !concurrencyHeld {
				return
			}
			l.mu.Lock()
			if l.active[downstreamID] <= 1 {
				delete(l.active, downstreamID)
			} else {
				l.active[downstreamID]--
			}
			l.mu.Unlock()
		})
	}

	if rpm <= 0 {
		return release, true, 0, -1
	}

	count, allowed, ok := l.redisCount(ctx, downstreamID, minute, rpm)
	if !ok {
		count, allowed = l.localAcquire(downstreamID, minute, rpm)
	}
	if !allowed {
		release()
		return release, false, retryAfterRPM, 0
	}
	return release, true, 0, rpm - count
}

func noopRelease() {}

func (l *Limiter) redisCount(ctx context.Context, downstreamID string, minute int64, rpm int) (int, bool, bool) {
	if l.backend == nil {
		return 0, false, false
	}
	key := "msr:ratelimit:rpm:" + downstreamID + ":" + strconv.FormatInt(minute, 10)
	res, err := cache.Eval(ctx, l.backend, rpmScript, []string{key}, rpm)
	if err != nil || errors.Is(err, cache.ErrMiss) || res == nil {
		return 0, false, false
	}
	var n int
	switch v := res.(type) {
	case int64:
		n = int(v)
	case int:
		n = v
	case string:
		parsed, err := strconv.Atoi(v)
		if err != nil {
			return 0, false, false
		}
		n = parsed
	default:
		return 0, false, false
	}
	if n < 0 {
		return rpm, false, true
	}
	return n, true, true
}

func (l *Limiter) localAcquire(downstreamID string, minute int64, rpm int) (int, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	key := windowKey{downstreamID: downstreamID, minute: minute}
	if l.localCounts[key] >= rpm {
		return rpm, false
	}
	l.localCounts[key]++
	return l.localCounts[key], true
}
