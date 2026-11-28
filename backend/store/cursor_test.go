package store_test

import (
	"context"
	"sync"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
)

func TestPolicyCursorConcurrentUniqueProtocolIsolationAndRestart(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	other := testenv.Open(t)
	upstream := createTestUpstream(t, st, testUpstreamInput("cursor", domain.OpenAIChat))
	policy := createTestPolicy(t, st, "cursor policy", domain.PolicyUpstreamBindingInput{UpstreamID: upstream.ID, Enabled: true})

	if offset, err := st.CurrentOffset(ctx, policy.ID, domain.OpenAIChat); err != nil || offset != 0 {
		t.Fatalf("initial current offset = %d, %v", offset, err)
	}
	if offset, err := st.CurrentOffset(ctx, policy.ID, domain.OpenAIChat); err != nil || offset != 0 {
		t.Fatalf("read advanced current offset = %d, %v", offset, err)
	}

	const workers = 32
	start := make(chan struct{})
	offsets := make(chan int64, workers)
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for index := 0; index < workers; index++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			writer := st
			if index%2 == 1 {
				writer = other
			}
			offset, err := writer.ReserveOffset(ctx, policy.ID, domain.OpenAIChat)
			if err != nil {
				errs <- err
				return
			}
			offsets <- offset
		}(index)
	}
	close(start)
	wg.Wait()
	close(offsets)
	close(errs)
	for err := range errs {
		t.Errorf("concurrent reserve: %v", err)
	}
	seen := make(map[int64]bool, workers)
	for offset := range offsets {
		if offset < 0 || offset >= workers || seen[offset] {
			t.Fatalf("duplicate or out-of-range reserved offset %d", offset)
		}
		seen[offset] = true
	}
	if len(seen) != workers {
		t.Fatalf("reserved %d unique offsets, want %d", len(seen), workers)
	}
	if next, err := st.CurrentOffset(ctx, policy.ID, domain.OpenAIChat); err != nil || next != workers {
		t.Fatalf("next offset after concurrency = %d, %v", next, err)
	}
	if next, err := st.CurrentOffset(ctx, policy.ID, domain.Anthropic); err != nil || next != 0 {
		t.Fatalf("protocol cursor was not isolated: %d, %v", next, err)
	}

	reopened := testenv.Open(t)
	if offset, err := reopened.ReserveOffset(ctx, policy.ID, domain.OpenAIChat); err != nil || offset != workers {
		t.Fatalf("offset after reopen = %d, %v; want %d", offset, err, workers)
	}
	if offset, err := reopened.ReserveOffset(ctx, policy.ID, domain.Anthropic); err != nil || offset != 0 {
		t.Fatalf("first Anthropic offset = %d, %v", offset, err)
	}
	if next, err := reopened.CurrentOffset(ctx, policy.ID, domain.OpenAIChat); err != nil || next != workers+1 {
		t.Fatalf("persisted next offset = %d, %v", next, err)
	}
}
