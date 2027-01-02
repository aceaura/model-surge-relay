package chat

import (
	"context"
	"errors"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

type ctxStrictRepo struct {
	*memoryRepo
}

func (r *ctxStrictRepo) appendMessage(ctx context.Context, message Message, autoTitle string) (Message, error) {
	if err := ctx.Err(); err != nil {
		return Message{}, err
	}
	return r.memoryRepo.appendMessage(ctx, message, autoTitle)
}

type ctxCancelGateway struct {
	cancel context.CancelFunc
	asErr  bool
}

func (g *ctxCancelGateway) ServeChat(ctx context.Context, proto domain.Protocol, body []byte) (int, []byte, string, error) {
	g.cancel()
	if g.asErr {
		return 0, nil, "req-1", errors.New("upstream request canceled")
	}
	return 200, []byte(`{"choices":[{"message":{"role":"assistant","content":"reply after cancel"}}]}`), "req-1", nil
}

func TestChatSendPersistsResultAndErrorAfterRequestContextCancel(t *testing.T) {
	for _, tc := range []struct {
		name  string
		asErr bool
	}{
		{"assistant_row_after_client_cancel", false},
		{"error_row_after_client_cancel", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			baseRepo := newMemoryRepo()
			repo := &ctxStrictRepo{memoryRepo: baseRepo}
			gw := &ctxCancelGateway{asErr: tc.asErr}
			svc := newService(repo, &fakeRoutes{route: enabledRoute(domain.OpenAIChat)}, gw)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			gw.cancel = cancel

			session, err := svc.CreateSession(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			msgs, err := svc.Send(ctx, session.ID, SendInput{
				Content: "hello", DownstreamID: "downstream-1", Protocol: domain.OpenAIChat,
			})
			if err != nil {
				t.Fatalf("Send failed due to canceled persistence ctx: %v", err)
			}
			if len(msgs) != 2 || msgs[0].Role != RoleUser || msgs[1].Role == RoleUser {
				t.Fatalf("expected committed user + companion row, got %+v", msgs)
			}
			stored := baseRepo.messages[session.ID]
			if len(stored) != 2 {
				t.Fatalf("session has %d persisted messages, want 2 (no orphan user row)", len(stored))
			}
		})
	}
}
