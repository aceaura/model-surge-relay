package affinitypin

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/cache"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
)

type flakyBackend struct {
	inner cache.Backend
	mu    sync.RWMutex
	down  bool
}

func (f *flakyBackend) setDown(down bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down = down
}

func (f *flakyBackend) isDown() bool {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.down
}

func (f *flakyBackend) Get(ctx context.Context, key string) ([]byte, error) {
	if f.isDown() {
		return nil, errors.New("injected redis outage")
	}
	return f.inner.Get(ctx, key)
}

func (f *flakyBackend) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	if f.isDown() {
		return errors.New("injected redis outage")
	}
	return f.inner.Set(ctx, key, value, ttl)
}

func (f *flakyBackend) Del(ctx context.Context, key string) error {
	return f.inner.Del(ctx, key)
}

func (f *flakyBackend) Ready(ctx context.Context) bool { return !f.isDown() && f.inner.Ready(ctx) }

func redisTTL(t *testing.T, backend cache.Backend, key string) int64 {
	t.Helper()
	res, err := cache.Eval(context.Background(), backend, `return redis.call('TTL', KEYS[1])`, []string{key})
	if err != nil {
		t.Fatalf("TTL eval failed: %v", err)
	}
	value, ok := res.(int64)
	if !ok {
		t.Fatalf("unexpected TTL result type %T", res)
	}
	return value
}

func TestPinKeyScopeAndNoPlaintext(t *testing.T) {
	session := "secret-session-value-12345"
	keyA := Key("p1", "d1", true, session)
	if keyA != Key("p1", "d1", true, session) {
		t.Fatal("pin key must be deterministic")
	}
	if strings.Contains(keyA, session) || !strings.HasPrefix(keyA, redisKeyPrefix) || len(keyA) != len(redisKeyPrefix)+64 {
		t.Fatalf("pin key format/plaintext violation: %q", keyA)
	}
	if keyA == Key("p1", "d2", true, session) {
		t.Fatal("scope_by_downstream=true must isolate downstreams")
	}
	if Key("p1", "d1", false, session) != Key("p1", "d2", false, session) {
		t.Fatal("scope_by_downstream=false must share pin across downstreams within same policy")
	}
	if keyA == Key("p2", "d1", true, session) || keyA == Key("p1", "d1", false, session) {
		t.Fatal("policy scope or downstream scope flag not isolated")
	}
}

func TestRedisPinEstablishNXTouchTTLAndReadOnlyLookup(t *testing.T) {
	backend := testenv.RedisRequired(t)
	ctx := context.Background()
	store := New(backend)
	key := Key("policy-redis", "downstream-redis", true, "session-redis-1")
	t.Cleanup(func() { _ = backend.Del(context.Background(), key) })

	if _, found := store.Lookup(ctx, key); found {
		t.Fatal("unexpected pin before establishment")
	}
	if applied := store.EstablishOrTouch(ctx, key, "upstream-A", 20*time.Second); !applied {
		t.Fatal("expected Redis Lua script to run against real Redis")
	}
	raw, err := backend.Get(ctx, key)
	if err != nil || string(raw) != "upstream-A" {
		t.Fatalf("stored pin value = %q err=%v", raw, err)
	}

	// Second instance with a DIFFERENT local LRU cannot overwrite existing pin (NX).
	otherInstance := New(backend)
	otherInstance.EstablishOrTouch(ctx, key, "upstream-B", 20*time.Second)
	got, found := store.Lookup(ctx, key)
	if !found || got != "upstream-A" {
		t.Fatalf("NX violated: got %q found=%v", got, found)
	}

	// Advance toward expiry, Lookup must NOT refresh TTL, same-owner success must refresh.
	time.Sleep(1100 * time.Millisecond)
	ttlBefore := redisTTL(t, backend, key)
	if ttlBefore >= 20 {
		t.Fatalf("expected TTL to have ticked down below 20, got %d", ttlBefore)
	}
	store.mu.Lock()
	localBeforeLookup := len(store.items)
	store.mu.Unlock()
	if _, found := store.Lookup(ctx, key); !found {
		t.Fatal("pin disappeared during TTL window")
	}
	ttlAfterLookup := redisTTL(t, backend, key)
	if ttlAfterLookup > ttlBefore {
		t.Fatalf("Lookup extended TTL (read-only violated): before=%d after=%d", ttlBefore, ttlAfterLookup)
	}
	store.EstablishOrTouch(ctx, key, "upstream-A", 20*time.Second)
	ttlAfterTouch := redisTTL(t, backend, key)
	if ttlAfterTouch <= ttlAfterLookup || ttlAfterTouch > 20 {
		t.Fatalf("success touch did not refresh idle TTL: afterLookup=%d afterTouch=%d", ttlAfterLookup, ttlAfterTouch)
	}

	// Lookup on Redis hit must not add entries to local fallback map.
	store.mu.Lock()
	localAfterLookup := len(store.items)
	store.mu.Unlock()
	if localAfterLookup != localBeforeLookup {
		t.Fatalf("Redis Lookup mutated local fallback map: before=%d after=%d", localBeforeLookup, localAfterLookup)
	}
}

func TestPinOutageFallbackLocalLRUAndRecoveryAuthoritativeMiss(t *testing.T) {
	realRedis := testenv.RedisRequired(t)
	backend := &flakyBackend{inner: realRedis}
	store := New(backend)
	ctx := context.Background()
	key := Key("policy-failover", "d1", true, "session-outage")
	t.Cleanup(func() { _ = realRedis.Del(context.Background(), key) })

	// Clean Redis miss is authoritative and does NOT serve stale local entries.
	store.touchLocal(key, "stale-local", time.Minute)
	if got, found := store.Lookup(ctx, key); found {
		t.Fatalf("clean Redis miss must not serve local fallback: %q", got)
	}

	// Outage: local fallback accepts first writer and serves it on a fresh key.
	outageKey := Key("policy-failover", "d1", true, "session-outage-fresh")
	backend.setDown(true)
	store.EstablishOrTouch(ctx, outageKey, "local-A", 30*time.Second)
	if got, found := store.Lookup(ctx, outageKey); !found || got != "local-A" {
		t.Fatalf("expected local fallback pin during outage, got %q %v", got, found)
	}
	store.EstablishOrTouch(ctx, outageKey, "local-B", 30*time.Second)
	if got, _ := store.Lookup(ctx, outageKey); got != "local-A" {
		t.Fatalf("local fallback must not overwrite other owner's pin: %q", got)
	}

	// Recovery: Redis authoritative (still empty -> miss), even though local LRU holds entries.
	backend.setDown(false)
	if _, found := store.Lookup(ctx, outageKey); found {
		t.Fatal("recovery must respect authoritative Redis state rather than stale local pin")
	}
}

func TestLocalLRUEvictionAndSlidingExpiry(t *testing.T) {
	store := newStore(nil, 4)
	current := time.Unix(1000, 0)
	store.now = func() time.Time { return current }
	ctx := context.Background()

	store.EstablishOrTouch(ctx, "k1", "u1", 100*time.Second)
	current = current.Add(50 * time.Second)
	store.EstablishOrTouch(ctx, "k1", "u1", 100*time.Second) // expires at 1000+150
	current = current.Add(90 * time.Second)                  // t=1140 (>1150? no, <1150)
	if got, found := store.Lookup(ctx, "k1"); !found || got != "u1" {
		t.Fatal("sliding TTL refresh on touch not applied")
	}
	current = current.Add(11 * time.Second) // t=1151 > 1150
	if _, found := store.Lookup(ctx, "k1"); found {
		t.Fatal("expired local entry must be evicted")
	}

	store.EstablishOrTouch(ctx, "a", "u", time.Minute)
	store.EstablishOrTouch(ctx, "b", "u", time.Minute)
	store.EstablishOrTouch(ctx, "c", "u", time.Minute)
	store.EstablishOrTouch(ctx, "d", "u", time.Minute)
	store.EstablishOrTouch(ctx, "a", "u", time.Minute) // touch moves "a" to MRU
	store.EstablishOrTouch(ctx, "e", "u", time.Minute) // evicts LRU "b"
	if _, found := store.Lookup(ctx, "b"); found {
		t.Fatal("LRU oldest entry should have been evicted at capacity")
	}
	for _, k := range []string{"a", "c", "d", "e"} {
		if _, found := store.Lookup(ctx, k); !found {
			t.Fatalf("retained entry %s missing", k)
		}
	}
}
