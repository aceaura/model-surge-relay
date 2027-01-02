package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/adminapi"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/gateway"
	"github.com/aceaura/model-surge-relay/backend/httpapi"
	"github.com/aceaura/model-surge-relay/backend/proxy"
	"github.com/aceaura/model-surge-relay/backend/reqlog"
	runtimepkg "github.com/aceaura/model-surge-relay/backend/runtime"
	"github.com/aceaura/model-surge-relay/backend/settings"
)

func TestSystemSettingsHotReloadAndLogWriterShutdown(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	settingsService, err := settings.Load(ctx, settings.NewRepo(st.Pool()), settings.Settings{
		GatewayKey: gatewayKey, CooldownThreshold: 3, CooldownDuration: time.Minute,
		ResponseHeaderTimeout: 2 * time.Second, LogRetentionDays: 7,
	}, adminKey)
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":2,"completion_tokens":1}}`)
	}))
	defer upstream.Close()
	key := "upstream-secret"
	member, err := st.CreateUpstream(ctx, domain.UpstreamInput{Name: "e2e-system", Protocol: domain.OpenAIChat, BaseURL: upstream.URL, APIKey: &key, NativeModel: "native", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	policy, err := st.CreatePolicy(ctx, domain.PolicyInput{Name: "e2e-system", Enabled: true, Mode: domain.OrderFailover, Upstreams: []domain.PolicyUpstreamBindingInput{{UpstreamID: member.ID, Enabled: true}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateDownstream(ctx, "public-system-e2e", "", true, policy.ID); err != nil {
		t.Fatal(err)
	}

	logRepo := reqlog.NewRepo(st.Pool())
	var baseline int
	if err := st.Pool().QueryRow(ctx, `SELECT count(*) FROM request_logs`).Scan(&baseline); err != nil {
		t.Fatal(err)
	}
	writer := reqlog.NewWriter(logRepo, slog.New(slog.NewTextHandler(io.Discard, nil)), reqlog.WriterOptions{FlushInterval: time.Hour})
	go writer.Run(context.Background())
	// Wire runtime cooldown and HTTP client timeout through live settings closures
	// exactly like cmd/server/main.go so this E2E verifies hot-reload end to end.
	states := runtimepkg.New(st, runtimepkg.CooldownFunc(func() (int, time.Duration) {
		c := settingsService.Current()
		return c.CooldownThreshold, c.CooldownDuration
	}))
	dataPlane := &gateway.Server{Store: st, Runtime: states, Client: proxy.NewClient(func() time.Duration {
		return settingsService.Current().ResponseHeaderTimeout
	}), Settings: settingsService, Logs: writer}
	admin := &adminapi.Server{Store: st, Runtime: states, AdminKey: adminKey, Settings: settingsService, Logs: logRepo}
	server := httptest.NewServer((&httpapi.Server{Gateway: dataPlane.Handler(), Admin: admin.Handler(), Store: st, ConfigurationReady: true}).Handler())

	response, err := server.Client().Do(mustSystemRequest(t, http.MethodGet, server.URL+"/admin/settings", adminKey, nil))
	if err != nil {
		t.Fatal(err)
	}
	var current struct {
		Settings settings.Input `json:"settings"`
	}
	if err := json.NewDecoder(response.Body).Decode(&current); err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	current.Settings.GatewayKey = "rotated-e2e-gateway-key"
	current.Settings.CooldownThreshold = 8
	raw, err := json.Marshal(current.Settings)
	if err != nil {
		t.Fatal(err)
	}
	response, err = server.Client().Do(mustSystemRequest(t, http.MethodPut, server.URL+"/admin/settings", adminKey, raw))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK || settingsService.Current().GatewayKey != "rotated-e2e-gateway-key" {
		t.Fatalf("hot settings response = %s", response.Status)
	}

	gatewayCall := func(key string) int {
		response, err := server.Client().Do(mustSystemRequest(t, http.MethodPost, server.URL+domain.OpenAIChat.Path(), key, []byte(`{"model":"public-system-e2e"}`)))
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		return response.StatusCode
	}
	if status := gatewayCall(gatewayKey); status != http.StatusUnauthorized {
		t.Fatalf("old gateway key status = %d", status)
	}
	if status := gatewayCall("rotated-e2e-gateway-key"); status != http.StatusOK {
		t.Fatalf("new gateway key status = %d", status)
	}

	// Threshold was hot-updated to 8: 4 failures on the member must NOT cool it
	// (would cool at legacy threshold 3). Proves runtime cooldown config is live.
	for i := 0; i < 4; i++ {
		if _, err := states.RecordFailureWithContext(ctx, member.ID, domain.Usage{}, domain.AttemptMetrics{}, nil, true,
			runtimepkg.FailureContext{Reason: runtimepkg.CooldownReasonUpstream5xx}); err != nil {
			t.Fatal(err)
		}
	}
	runtimeStates, err := states.States(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stAfter := runtimeStates[member.ID]; stAfter.CoolingUntil != nil || stAfter.ConsecutiveFailures != 4 {
		t.Fatalf("hot cooldown_threshold=8 not honored by runtime: %+v", stAfter)
	}

	server.Close()
	closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := writer.Close(closeCtx); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := st.Pool().QueryRow(ctx, `SELECT count(*) FROM request_logs`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count-baseline != 2 || writer.Stats().Written != 2 || writer.Stats().Dropped != 0 || writer.Stats().FailedBatches != 0 {
		t.Fatalf("flushed request logs = %d stats=%+v", count, writer.Stats())
	}
}

func mustSystemRequest(t *testing.T, method, url, key string, body []byte) *http.Request {
	t.Helper()
	request, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+strings.TrimSpace(key))
	request.Header.Set("Content-Type", "application/json")
	return request
}
