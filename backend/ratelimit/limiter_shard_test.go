package ratelimit

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
)

func TestLimiterFNV1aShardIndexContract(t *testing.T) {
	if got := fnv1a32(""); got != 2166136261 {
		t.Fatalf("fnv1a32 empty offset = %d, want 2166136261", got)
	}
	if got := fnv1a32("a"); got != 0xe40c292c {
		t.Fatalf("fnv1a32(a) = %#x, want 0xe40c292c", got)
	}
	if got := fnv1a32("foobar"); got != 0xbf9cf968 {
		t.Fatalf("fnv1a32(foobar) = %#x, want 0xbf9cf968", got)
	}

	seen := make(map[int]string)
	for i := 0; i < 2000; i++ {
		id := fmt.Sprintf("ds-hash-%d", i)
		idx := int(fnv1a32(id) % limiterShards)
		if l := New(nil); l.shardFor(id) != &l.shards[idx] {
			t.Fatalf("shardFor(%q) did not map to shard %d", id, idx)
		}
		seen[idx] = id
	}
	if len(seen) != limiterShards {
		t.Fatalf("2000 downstream IDs only hit %d/%d shards", len(seen), limiterShards)
	}
}

func TestLimiterSameShardDownstreamsStayIndependent(t *testing.T) {
	l := New(nil)
	var anchorID string
	var anchorShard *limiterShard
	byShard := make(map[*limiterShard]string)
	for i := 0; i < 20000; i++ {
		id := fmt.Sprintf("collide-candidate-%d", i)
		sh := l.shardFor(id)
		if anchorID == "" {
			anchorID = id
			anchorShard = sh
			byShard[sh] = id
			continue
		}
		if sh == anchorShard && id != anchorID {
			byShard[sh] = id
			break
		}
		byShard[sh] = id
	}
	otherID := byShard[anchorShard]
	if otherID == "" || otherID == anchorID {
		t.Fatal("failed to find colliding downstream IDs on one shard")
	}

	ctx := context.Background()
	// Exhaust anchor RPM with maxConcurrency=2 held so same-shard neighbor must be unaffected.
	held := make([]func(), 0, 2)
	for i := 0; i < 2; i++ {
		r, ok, _, _ := l.Acquire(ctx, anchorID, 0, 2)
		if !ok {
			t.Fatalf("anchor concurrency acquire %d rejected", i)
		}
		held = append(held, r)
	}
	if r, ok, _, _ := l.Acquire(ctx, anchorID, 0, 2); ok {
		r()
		t.Fatal("anchor maxConcurrency=2 did not reject third concurrent request")
	}
	for i := 0; i < 3; i++ {
		r, ok, _, _ := l.Acquire(ctx, anchorID, 3, 0)
		if !ok {
			t.Fatalf("anchor RPM acquire %d rejected", i)
		}
		r()
	}
	if r, ok, _, _ := l.Acquire(ctx, anchorID, 3, 0); ok {
		r()
		t.Fatal("anchor RPM=3 not exhausted")
	}
	for _, r := range held {
		r()
		r()
	}

	// Neighbor on the exact same mutex shard keeps full RPM and full concurrency budget.
	for i := 0; i < 3; i++ {
		r, ok, _, rem := l.Acquire(ctx, otherID, 3, 2)
		if !ok || rem != 3-(i+1) {
			t.Fatalf("neighbor acquire %d: ok=%v rem=%d", i, ok, rem)
		}
		r()
	}
	r, ok, _, _ := l.Acquire(ctx, otherID, 3, 0)
	r()
	if ok {
		t.Fatal("neighbor RPM should now be exhausted after 3 allowed requests")
	}

	sh := l.shardFor(anchorID)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.active[anchorID] != 0 {
		t.Fatalf("anchor active count leaked after release: %d", sh.active[anchorID])
	}
}

func TestLimiter64ShardConcurrentRPMExactness(t *testing.T) {
	l := New(nil)
	ctx := context.Background()
	const downstreams = 128
	const rpm = 25

	var wg sync.WaitGroup
	allowedByID := make([]atomic.Int64, downstreams)
	start := make(chan struct{})
	for d := 0; d < downstreams; d++ {
		id := fmt.Sprintf("ds-stress-%d", d)
		for g := 0; g < 4; g++ {
			wg.Add(1)
			go func(idx int, dsID string) {
				defer wg.Done()
				<-start
				for i := 0; i < 30; i++ {
					r, ok, _, _ := l.Acquire(ctx, dsID, rpm, 8)
					if ok {
						allowedByID[idx].Add(1)
					}
					r()
				}
			}(d, id)
		}
	}
	close(start)
	wg.Wait()

	for d := 0; d < downstreams; d++ {
		if got := allowedByID[d].Load(); got != rpm {
			t.Fatalf("downstream %d allowed total = %d, want exact %d", d, got, rpm)
		}
	}
	for i := range l.shards {
		l.shards[i].mu.Lock()
		for id, n := range l.shards[i].active {
			t.Errorf("shard %d leaked active[%s]=%d", i, id, n)
		}
		l.shards[i].mu.Unlock()
	}
}
