package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/cache"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/gateway"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
)

func TestHealthReportsDatabaseAndConfiguration(t *testing.T) {
	st := testenv.Open(t)
	api := &Server{Gateway: http.NotFoundHandler(), Admin: http.NotFoundHandler(), Store: st, Cache: cache.New(&healthBackend{}, time.Minute), ConfigurationReady: true}
	handler := api.Handler()
	request := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != 200 || !strings.Contains(recorder.Body.String(), `"database":true`) || !strings.Contains(recorder.Body.String(), `"cache":false`) || !strings.Contains(recorder.Body.String(), `"process":true`) || strings.Contains(recorder.Body.String(), "authorization") {
		t.Fatalf("health = %d %s", recorder.Code, recorder.Body.String())
	}
	api.Cache = cache.New(&healthBackend{ready: true}, time.Minute)
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != 200 || !strings.Contains(recorder.Body.String(), `"cache":true`) {
		t.Fatalf("ready cache health = %d %s", recorder.Code, recorder.Body.String())
	}
	st.Close()
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != 503 || !strings.Contains(recorder.Body.String(), `"database":false`) {
		t.Fatalf("closed DB health = %d %s", recorder.Code, recorder.Body.String())
	}
}

type healthBackend struct{ ready bool }

func (b *healthBackend) Get(context.Context, string) ([]byte, error)              { return nil, nil }
func (b *healthBackend) Set(context.Context, string, []byte, time.Duration) error { return nil }
func (b *healthBackend) Del(context.Context, string) error                        { return nil }
func (b *healthBackend) Ready(context.Context) bool                               { return b.ready }

func TestSplitHandlersKeepManagementAndGatewayRoutesSeparate(t *testing.T) {
	api := &Server{
		Gateway: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }),
		Admin:   http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }),
	}
	tests := []struct {
		name    string
		handler http.Handler
		path    string
		want    int
	}{
		{name: "admin route on admin listener", handler: api.AdminHandler(), path: "/admin/policies", want: http.StatusNoContent},
		{name: "gateway route rejected by admin listener", handler: api.AdminHandler(), path: "/v1/models", want: http.StatusNotFound},
		{name: "gateway route on gateway listener", handler: api.GatewayHandler(), path: "/v1/models", want: http.StatusNoContent},
		{name: "admin route rejected by gateway listener", handler: api.GatewayHandler(), path: "/admin/policies", want: http.StatusNotFound},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			test.handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, test.path, nil))
			if recorder.Code != test.want {
				t.Fatalf("status = %d, want %d", recorder.Code, test.want)
			}
		})
	}
}

func TestStructuredGatewayLogIsCompleteAndSecretFree(t *testing.T) {
	var buffer bytes.Buffer
	logger := SlogLogger{Log: slog.New(slog.NewJSONHandler(&buffer, nil))}
	logger.GatewayRequest(gateway.LogEntry{
		RequestID: "request-id", Model: "public", Protocol: domain.OpenAIChat,
		PolicyID: "policy-id", UpstreamID: "upstream-id", Attempts: 2, Status: 200, Duration: 12 * time.Millisecond,
	})
	raw := buffer.String()
	var fields map[string]any
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"request_id", "model", "protocol", "policy_id", "upstream_id", "attempts", "status", "duration_ms"} {
		if _, ok := fields[name]; !ok {
			t.Errorf("missing log field %s: %s", name, raw)
		}
	}
	for _, banned := range []string{"gateway-secret", "admin-secret", "upstream-secret", "request body", "authorization", "x-api-key", "upstream_url"} {
		if strings.Contains(strings.ToLower(raw), banned) {
			t.Errorf("log contains %q: %s", banned, raw)
		}
	}
	buffer.Reset()
	logger.GatewayRequest(gateway.LogEntry{RequestID: "request-id", Status: 503, Error: "no_available_upstream"})
	if !strings.Contains(buffer.String(), `"level":"ERROR"`) || !strings.Contains(buffer.String(), "no_available_upstream") {
		t.Fatalf("failure log = %s", buffer.String())
	}
}

func TestLivezIsProcessOnlyAndMetricsScopeMatchesPlanes(t *testing.T) {
	st := testenv.Open(t)
	st.Close()
	metricsHit := 0
	api := &Server{
		Gateway: http.NotFoundHandler(), Admin: http.NotFoundHandler(),
		Store: st, Cache: nil, ConfigurationReady: true,
		Metrics: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			metricsHit++
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("msr_up 1\n"))
		}),
	}
	handlers := map[string]http.Handler{
		"combined": api.Handler(),
		"admin":    api.AdminHandler(),
		"gateway":  api.GatewayHandler(),
	}
	for name, handler := range handlers {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/livez", nil))
		if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"status":"ok"`) || !strings.Contains(recorder.Body.String(), `"process":true`) {
			t.Fatalf("%s /livez with closed DB = %d %s", name, recorder.Code, recorder.Body.String())
		}
	}
	for name, want := range map[string]int{"combined": http.StatusOK, "admin": http.StatusOK, "gateway": http.StatusNotFound} {
		recorder := httptest.NewRecorder()
		handlers[name].ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if recorder.Code != want {
			t.Fatalf("%s /metrics status = %d, want %d", name, recorder.Code, want)
		}
	}
	if metricsHit != 2 {
		t.Fatalf("metrics handler invoked %d times, want 2", metricsHit)
	}
}
