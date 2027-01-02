package store_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/cache"
	"github.com/aceaura/model-surge-relay/backend/domain"
)

type blackholeCacheBackend struct {
	gets atomic.Int32
}

func (b *blackholeCacheBackend) Get(context.Context, string) ([]byte, error) {
	b.gets.Add(1)
	time.Sleep(50 * time.Millisecond) // simulate blackholed Redis latency
	return nil, errors.New("redis timeout")
}
func (b *blackholeCacheBackend) Set(context.Context, string, []byte, time.Duration) error {
	time.Sleep(50 * time.Millisecond)
	return errors.New("redis timeout")
}
func (b *blackholeCacheBackend) Del(context.Context, string) error {
	time.Sleep(50 * time.Millisecond)
	return errors.New("redis timeout")
}
func (b *blackholeCacheBackend) Ready(context.Context) bool { return false }

func TestBlackholedRedisDoesNotSerializeAllRouteReadsUnderPGCacheLock(t *testing.T) {
	ctx := context.Background()
	backend := &blackholeCacheBackend{}
	st := testStore(t, cache.New(backend, time.Minute))
	upstream := createTestUpstream(t, st, testUpstreamInput("blackhole-up", domain.OpenAIChat))
	policy := createTestPolicy(t, st, "blackhole pol", domain.PolicyUpstreamBindingInput{UpstreamID: upstream.ID, Enabled: true})
	downstream := createTestDownstream(t, st, "blackhole.public", policy.ID)

	// Warm localRoutes snapshot once via non-erroring path not needed; Route reads PG.
	start := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 2; j++ {
				r, err := st.Route(ctx, downstream.Name)
				if err != nil || r.Downstream.ID != downstream.ID {
					t.Errorf("route read during Redis outage failed: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	gets := backend.gets.Load()
	t.Logf("16 route reads during blackholed Redis: gets=%d elapsed=%v", gets, elapsed)
	if gets >= 16 {
		t.Fatalf("Redis outage did not bypass cache probes/lock: got %d Redis Get calls for 16 route reads", gets)
	}
}
