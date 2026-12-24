package chat

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/gateway"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/proxy"
	"github.com/aceaura/model-surge-relay/backend/reqlog"
	runtimepkg "github.com/aceaura/model-surge-relay/backend/runtime"
	"github.com/aceaura/model-surge-relay/backend/settings"
)

type chatLogCapture struct {
	logs []reqlog.RequestLog
}

func (c *chatLogCapture) Enqueue(log reqlog.RequestLog) bool {
	c.logs = append(c.logs, log)
	return true
}

func TestSendUsesRealGatewayAndWritesChatRequestLog(t *testing.T) {
	ctx := context.Background()
	st := testenv.Store(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"real gateway answer"}}],"usage":{"prompt_tokens":7,"completion_tokens":4}}`)
	}))
	defer upstream.Close()
	key := "upstream-secret"
	created, err := st.CreateUpstream(ctx, domain.UpstreamInput{
		Name: "chat-upstream", Protocol: domain.OpenAIChat, BaseURL: upstream.URL,
		APIKey: &key, NativeModel: "native-chat", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	policy, err := st.CreatePolicy(ctx, domain.PolicyInput{
		Name: "chat-policy", Enabled: true, Mode: domain.OrderFailover,
		Upstreams: []domain.PolicyUpstreamBindingInput{{UpstreamID: created.ID, Enabled: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	downstream, err := st.CreateDownstream(ctx, "chat-public", "", true, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	settingsService, err := settings.Load(ctx, settings.NewRepo(st.Pool()), settings.Settings{
		GatewayKey: "gateway-secret", CooldownThreshold: 3, CooldownDuration: time.Minute,
		ResponseHeaderTimeout: time.Second, LogRetentionDays: 7,
	}, "admin-secret")
	if err != nil {
		t.Fatal(err)
	}
	capture := &chatLogCapture{}
	dataPlane := &gateway.Server{
		Store: st, Runtime: runtimepkg.New(st, 3, time.Minute), Client: proxy.NewClient(time.Second),
		Settings: settingsService, Logs: capture,
	}
	service := New(st.Pool(), st, dataPlane)
	session, err := service.CreateSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := service.Send(ctx, session.ID, SendInput{DownstreamID: downstream.ID, Protocol: domain.OpenAIChat, Content: "route this through the real gateway"})
	if err != nil {
		t.Fatal(err)
	}
	if len(turn) != 2 || turn[1].Role != RoleAssistant || turn[1].Content != "real gateway answer" || turn[1].RequestID == "" {
		t.Fatalf("real gateway turn = %+v", turn)
	}
	if turn[1].Meta == nil || turn[1].Meta.InputTokens != 7 || turn[1].Meta.OutputTokens != 4 || turn[1].Meta.UpstreamName != "chat-upstream" {
		t.Fatalf("real gateway metadata = %+v", turn[1].Meta)
	}
	if len(capture.logs) != 1 {
		t.Fatalf("chat request logs = %+v", capture.logs)
	}
	log := capture.logs[0]
	if log.Source != "chat" || log.RequestID != turn[1].RequestID || log.Status != http.StatusOK ||
		log.DownstreamID != downstream.ID || log.PolicyID != policy.ID || log.UpstreamID != created.ID || len(log.Attempts) != 1 {
		t.Fatalf("chat request log = %+v", log)
	}
}
