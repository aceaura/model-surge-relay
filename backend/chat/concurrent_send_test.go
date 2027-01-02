package chat

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

type lockedMemRepo struct {
	mu sync.Mutex
	*memoryRepo
}

func (r *lockedMemRepo) appendMessage(ctx context.Context, m Message, t string) (Message, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.memoryRepo.appendMessage(ctx, m, t)
}

func (r *lockedMemRepo) listMessages(ctx context.Context, id string) ([]Message, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.memoryRepo.listMessages(ctx, id)
}

type slowConcurrentGateway struct {
	inFlight   atomic.Int32
	maxOverlap atomic.Int32
}

func (g *slowConcurrentGateway) ServeChat(ctx context.Context, proto domain.Protocol, body []byte) (int, []byte, string, error) {
	cur := g.inFlight.Add(1)
	for {
		mx := g.maxOverlap.Load()
		if cur <= mx || g.maxOverlap.CompareAndSwap(mx, cur) {
			break
		}
	}
	time.Sleep(60 * time.Millisecond)
	g.inFlight.Add(-1)
	return 200, []byte(`{"choices":[{"message":{"role":"assistant","content":"reply"}}]}`), "req", nil
}

func TestConcurrentSendSameSessionSerializesTurns(t *testing.T) {
	repo := &lockedMemRepo{memoryRepo: newMemoryRepo()}
	svc := newService(repo, &fakeRoutes{route: enabledRoute(domain.OpenAIChat)}, &slowConcurrentGateway{})
	ctx := context.Background()
	session, err := svc.CreateSession(ctx)
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	for i := 0; i < 2; i++ {
		go func(n int) {
			defer wg.Done()
			_, _ = svc.Send(ctx, session.ID, SendInput{Content: "q", DownstreamID: "downstream-1", Protocol: domain.OpenAIChat})
		}(i)
	}
	wg.Wait()

	gwMax := svc.gateway.(*slowConcurrentGateway).maxOverlap.Load()
	if gwMax != 1 {
		t.Fatalf("concurrent Send on same session overlapped upstream turns (%d), want serialized max=1", gwMax)
	}
	repo.mu.Lock()
	stored := append([]Message(nil), repo.messages[session.ID]...)
	repo.mu.Unlock()
	if len(stored) != 4 {
		t.Fatalf("stored messages = %d, want 4", len(stored))
	}
	for i, wantRole := range []Role{RoleUser, RoleAssistant, RoleUser, RoleAssistant} {
		if stored[i].Role != wantRole {
			t.Fatalf("message[%d].Role = %s, want %s (ordered u1,a1,u2,a2)", i, stored[i].Role, wantRole)
		}
	}
}
