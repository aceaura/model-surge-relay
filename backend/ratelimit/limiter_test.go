package ratelimit

import (
	"context"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/cache"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
)

type nonRedisBackend struct{}

func (nonRedisBackend) Get(context.Context, string) ([]byte, error) { return nil, cache.ErrMiss }
func (nonRedisBackend) Set(context.Context, string, []byte, time.Duration) error {
	return nil
}
func (nonRedisBackend) Del(context.Context, string) error { return nil }
func (nonRedisBackend) Ready(context.Context) bool        { return true }

func TestLimiterLocalRPMWindowsAndRemaining(t *testing.T) {
	l := New(nil)
	ctx := context.Background()

	for i := 0; i < 2; i++ {
		release, allowed, retryAfter, remaining := l.Acquire(ctx, "ds-local", 2, 0)
		if release == nil || !allowed || retryAfter != 0 || remaining != 2-(i+1) {
			t.Fatalf("acquire %d: allowed=%v retryAfter=%d remaining=%d", i, allowed, retryAfter, remaining)
		}
		release()
		release()
	}

	release, allowed, retryAfter, remaining := l.Acquire(ctx, "ds-local", 2, 0)
	if release == nil {
		t.Fatal("release must be non-nil on rejection")
	}
	release()
	release()
	if allowed || retryAfter < 1 || retryAfter > 60 || remaining != 0 {
		t.Fatalf("rejected acquire: allowed=%v retryAfter=%d remaining=%d", allowed, retryAfter, remaining)
	}

	// Unlimited RPM never consumes or limits, and concurrency can still gate.
	r1, ok1, _, rem1 := l.Acquire(ctx, "ds-local", 0, 0)
	defer r1()
	if !ok1 || rem1 != -1 {
		t.Fatalf("unlimited rpm: ok=%v remaining=%d", ok1, rem1)
	}
}

func TestLimiterConcurrencyFirstAndRollback(t *testing.T) {
	l := New(nonRedisBackend{})
	ctx := context.Background()

	release1, allowed, _, _ := l.Acquire(ctx, "ds-conc", 10, 1)
	if !allowed {
		t.Fatal("first concurrent acquire should succeed")
	}
	// Concurrently calling release multiple times must be idempotent.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			release1()
		}()
	}
	wg.Wait()

	// Slot was released: re-acquire and hold it to verify gating.
	heldRelease, ok, _, _ := l.Acquire(ctx, "ds-conc", 10, 1)
	if !ok {
		t.Fatal("slot should have been freed by release")
	}
	defer heldRelease()

	_, allowed2, retryAfter, _ := l.Acquire(ctx, "ds-conc", 10, 1)
	if allowed2 || retryAfter < 1 {
		t.Fatalf("expected concurrency rejection, got allowed=%v retryAfter=%d", allowed2, retryAfter)
	}

	// Rejected-by-concurrency acquire must not consume RPM quota.
	// With rpm=2: hold consumes 1 RPM; after 3 concurrency rejections and releasing
	// hold, exactly 1 RPM token must remain (allowed with remaining=0), and the next
	// acquire must fail on RPM (not concurrency).
	l2 := New(nonRedisBackend{})
	hold, ok, _, _ := l2.Acquire(ctx, "ds-rollback", 2, 1)
	if !ok {
		t.Fatal("initial hold failed")
	}
	for i := 0; i < 3; i++ {
		r, ok, _, _ := l2.Acquire(ctx, "ds-rollback", 2, 1)
		r()
		if ok {
			t.Fatalf("iteration %d: expected concurrency rejection", i)
		}
	}
	hold()
	rLast, okLast, _, remLast := l2.Acquire(ctx, "ds-rollback", 2, 0)
	if !okLast || remLast != 0 {
		t.Fatalf("RPM leaked on concurrency rejection: ok=%v rem=%d, want 1 token left", okLast, remLast)
	}
	rLast()
	rOver, okOver, _, remOver := l2.Acquire(ctx, "ds-rollback", 2, 0)
	rOver()
	if okOver || remOver != 0 {
		t.Fatalf("expected RPM exhaustion after 2 accepted requests, got ok=%v rem=%d", okOver, remOver)
	}

	// RPM rejection rolls back concurrency slot: maxConcurrency=1, rpm=1.
	l3 := New(nil)
	rFirst, ok, _, _ := l3.Acquire(ctx, "ds-rpm-rollback", 1, 1)
	if !ok {
		t.Fatal("first rpm=1 acquire failed")
	}
	rFirst()
	rReject, ok, _, _ := l3.Acquire(ctx, "ds-rpm-rollback", 1, 1)
	if ok {
		rReject()
		t.Fatal("second rpm=1 acquire should be rejected")
	}
	rReject()
	// If RPM rejection leaked the concurrency slot, this concurrency-only acquire fails.
	rConc, okConc, _, _ := l3.Acquire(ctx, "ds-rpm-rollback", 0, 1)
	defer rConc()
	if !okConc {
		t.Fatal("RPM rejection leaked concurrency slot")
	}
}

func TestLimiterFallbackOnNonRedisBackend(t *testing.T) {
	l := New(nonRedisBackend{})
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		r, ok, _, _ := l.Acquire(ctx, "ds-fallback", 3, 0)
		r()
		if !ok {
			t.Fatalf("request %d should pass in fallback", i)
		}
	}
	r, ok, retryAfter, rem := l.Acquire(ctx, "ds-fallback", 3, 0)
	defer r()
	if ok || retryAfter < 1 || rem != 0 {
		t.Fatalf("fallback did not enforce RPM: ok=%v retryAfter=%d rem=%d", ok, retryAfter, rem)
	}
}

func TestLimiterConcurrentSafety(t *testing.T) {
	l := New(nil)
	ctx := context.Background()
	var allowedCount atomic.Int32
	for batch := 0; batch < 50 && allowedCount.Load() < 10; batch++ {
		var wg sync.WaitGroup
		for i := 0; i < 20; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				release, allowed, _, _ := l.Acquire(ctx, "ds-race", 10, 5)
				defer release()
				if allowed {
					allowedCount.Add(1)
				}
			}()
		}
		wg.Wait()
	}
	if got := allowedCount.Load(); got != 10 {
		t.Fatalf("expected exactly 10 allowed within RPM=10, got %d", got)
	}
	r, ok, _, rem := l.Acquire(ctx, "ds-race", 10, 0)
	r()
	if ok || rem != 0 {
		t.Fatalf("expected RPM exhausted after 10 allowed, got ok=%v rem=%d", ok, rem)
	}
}

func TestLimiterRPMRejectionDoesNotConsumeQuotaLocal(t *testing.T) {
	for _, tc := range []struct {
		name string
		l    *Limiter
	}{
		{"nil-backend", New(nil)},
		{"non-redis-backend", New(nonRedisBackend{})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			minute := time.Now().Unix() / 60
			key := windowKey{downstreamID: "ds-reject-local", minute: minute}
			for i := 0; i < 3; i++ {
				r, ok, _, rem := tc.l.Acquire(ctx, "ds-reject-local", 3, 0)
				r()
				if !ok || rem != 3-(i+1) {
					t.Fatalf("acquire %d: ok=%v rem=%d", i, ok, rem)
				}
			}
			for i := 0; i < 10; i++ {
				r, ok, retryAfter, rem := tc.l.Acquire(ctx, "ds-reject-local", 3, 0)
				r()
				r()
				if ok || retryAfter < 1 || retryAfter > 60 || rem != 0 {
					t.Fatalf("rejected #%d: ok=%v retryAfter=%d rem=%d", i, ok, retryAfter, rem)
				}
			}
			sh := tc.l.shardFor("ds-reject-local")
			sh.mu.Lock()
			gotCount := sh.localCounts[key]
			sh.mu.Unlock()
			if gotCount != 3 {
				t.Fatalf("local counter grew on rejection: got %d, want 3", gotCount)
			}
		})
	}
}

func TestLimiterRPMRejectionDoesNotConsumeQuotaRedis(t *testing.T) {
	backend := testenv.RedisRequired(t)
	ctx := context.Background()
	l := New(backend)
	id, err := domain.NewID()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		r, ok, _, _ := l.Acquire(ctx, id, 3, 0)
		r()
		if !ok {
			t.Fatalf("acquire %d should pass", i)
		}
	}
	minute := time.Now().Unix() / 60
	key := "msr:ratelimit:rpm:" + id + ":" + strconv.FormatInt(minute, 10)
	for i := 0; i < 8; i++ {
		r, ok, _, rem := l.Acquire(ctx, id, 3, 0)
		r()
		if ok || rem != 0 {
			t.Fatalf("rejected #%d: ok=%v rem=%d", i, ok, rem)
		}
		raw, err := backend.Get(ctx, key)
		if err != nil {
			t.Fatalf("GET %s: %v", key, err)
		}
		if string(raw) != "3" {
			t.Fatalf("redis counter after rejection #%d = %q, want %q (rejections must not INCR)", i, string(raw), "3")
		}
	}
}

func TestLimiterRedisSharedAcrossInstances(t *testing.T) {
	backend := testenv.RedisRequired(t)
	ctx := context.Background()
	l1 := New(backend)
	l2 := New(backend)
	id, err := domain.NewID()
	if err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 4; i++ {
		l := l1
		if i%2 == 1 {
			l = l2
		}
		release, allowed, _, remaining := l.Acquire(ctx, id, 4, 0)
		if !allowed || remaining != 4-(i+1) {
			t.Fatalf("acquire %d: allowed=%v remaining=%d", i, allowed, remaining)
		}
		release()
	}
	for _, l := range []*Limiter{l1, l2} {
		release, allowed, retryAfter, remaining := l.Acquire(ctx, id, 4, 0)
		release()
		if allowed || retryAfter < 1 || remaining != 0 {
			t.Fatalf("shared limit not enforced: allowed=%v retryAfter=%d remaining=%d", allowed, retryAfter, remaining)
		}
	}
}
