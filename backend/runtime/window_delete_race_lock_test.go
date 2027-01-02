package runtime

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestWindowUpsertParentRowLockAvoidsConcurrentDeleteFK(t *testing.T) {
	f := newFixture(t, 3)
	ctx := context.Background()
	keeper := createUpstream(t, f.store, "win-race-keeper", true)

	for round := 0; round < 25; round++ {
		victim := createUpstream(t, f.store, "win-race-victim", true)
		now := time.Now().UTC()
		batch := map[windowBucketKey]domain.Usage{
			{upstreamID: victim.ID, kind: "minute", start: now.Truncate(time.Minute)}: {InputTokens: 10, RequestCount: 1},
			{upstreamID: keeper.ID, kind: "minute", start: now.Truncate(time.Minute)}: {InputTokens: 5, RequestCount: 1},
		}
		var wg sync.WaitGroup
		errCh := make(chan error, 8)
		start := make(chan struct{})
		for g := 0; g < 6; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if err := f.manager.upsertWindowBatch(ctx, batch); err != nil {
					errCh <- err
				}
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_ = f.store.DeleteUpstream(ctx, victim.ID)
		}()
		close(start)
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("upsertWindowBatch hit FK error during concurrent upstream delete: %v", err)
		}
		if f.store.PGCircuitOpen() {
			t.Fatal("PG circuit opened during window/delete race")
		}
	}
}
