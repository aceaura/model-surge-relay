package ratelimit

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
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

const limiterShards = 64

type windowKey struct {
	downstreamID string
	minute       int64
}

type limiterShard struct {
	mu             sync.Mutex
	active         map[string]int
	localCounts    map[windowKey]int
	lastSeenMinute int64
}

// Limiter enforces downstream RPM (cross-instance via Redis, local fallback on
// Redis miss/failure) and per-instance concurrency limits. Local state is
// partitioned into fixed FNV-hashed buckets so unrelated downstreams never
// contend on a single mutex.
type Limiter struct {
	backend       cache.Backend
	shards        [limiterShards]limiterShard
	redisFallback atomic.Bool
}

func New(backend cache.Backend) *Limiter {
	l := &Limiter{backend: backend}
	for i := range l.shards {
		l.shards[i].active = make(map[string]int)
		l.shards[i].localCounts = make(map[windowKey]int)
	}
	return l
}

func fnv1a32(s string) uint32 {
	h := uint32(2166136261)
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return h
}

func (l *Limiter) shardFor(downstreamID string) *limiterShard {
	return &l.shards[fnv1a32(downstreamID)%limiterShards]
}

func (s *limiterShard) rotateMinuteLocked(minute int64) {
	if s.localCounts == nil {
		s.localCounts = make(map[windowKey]int)
	}
	if s.active == nil {
		s.active = make(map[string]int)
	}
	if minute != s.lastSeenMinute {
		for key := range s.localCounts {
			if key.minute < minute-1 {
				delete(s.localCounts, key)
			}
		}
		s.lastSeenMinute = minute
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

	sh := l.shardFor(downstreamID)
	sh.mu.Lock()
	sh.rotateMinuteLocked(minute)
	concurrencyHeld := false
	if maxConcurrency > 0 {
		if sh.active[downstreamID] >= maxConcurrency {
			sh.mu.Unlock()
			remaining := -1
			if rpm > 0 {
				remaining = 0
			}
			return noopRelease, false, 1, remaining
		}
		sh.active[downstreamID]++
		concurrencyHeld = true
	}
	sh.mu.Unlock()

	var once sync.Once
	release = func() {
		once.Do(func() {
			if !concurrencyHeld {
				return
			}
			sh.mu.Lock()
			if sh.active[downstreamID] <= 1 {
				delete(sh.active, downstreamID)
			} else {
				sh.active[downstreamID]--
			}
			sh.mu.Unlock()
		})
	}

	if rpm <= 0 {
		return release, true, 0, -1
	}

	count, allowed, ok := l.redisCount(ctx, downstreamID, minute, rpm)
	l.noteRedisResult(ok)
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
	sh := l.shardFor(downstreamID)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.localCounts == nil {
		sh.localCounts = make(map[windowKey]int)
	}
	key := windowKey{downstreamID: downstreamID, minute: minute}
	if sh.localCounts[key] >= rpm {
		return rpm, false
	}
	sh.localCounts[key]++
	return sh.localCounts[key], true
}

func (l *Limiter) noteRedisResult(ok bool) {
	if l.backend == nil {
		return
	}
	if !ok && l.redisFallback.CompareAndSwap(false, true) {
		slog.Warn("redis rate limit unavailable; falling back to local rpm", "component", "misc")
	} else if ok && l.redisFallback.CompareAndSwap(true, false) {
		slog.Info("redis rate limit recovered; using redis rpm", "component", "misc")
	}
}
