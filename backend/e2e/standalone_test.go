package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/adminapi"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/gateway"
	"github.com/aceaura/model-surge-relay/backend/httpapi"
	"github.com/aceaura/model-surge-relay/backend/proxy"
	runtimepkg "github.com/aceaura/model-surge-relay/backend/runtime"
	"github.com/aceaura/model-surge-relay/backend/store"
)

const (
	gatewayKey = "e2e-gateway-secret"
	adminKey   = "e2e-admin-secret"
	bodyMarker = "CLIENT-BODY-MUST-NOT-BE-LOGGED"
)

func assemble(st *store.Store, states *runtimepkg.Manager, log *slog.Logger) http.Handler {
	data := &gateway.Server{Store: st, Runtime: states, Client: proxy.NewClient(2 * time.Second), GatewayKey: gatewayKey, Logger: httpapi.SlogLogger{Log: log}}
	admin := &adminapi.Server{Store: st, Runtime: states, AdminKey: adminKey}
	return (&httpapi.Server{Gateway: data.Handler(), Admin: admin.Handler(), Store: st, ConfigurationReady: true}).Handler()
}

func TestStandaloneThreeProtocolStackUsageRestartAndSafeLogs(t *testing.T) {
	upstreams := make(map[domain.Protocol]*httptest.Server)
	responses := map[domain.Protocol]string{
		domain.OpenAIChat:      `{"usage":{"prompt_tokens":3,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":1}}}`,
		domain.OpenAIResponses: `{"usage":{"input_tokens":4,"output_tokens":2,"input_tokens_details":{"cached_tokens":1}}}`,
		domain.Anthropic:       `{"usage":{"input_tokens":5,"output_tokens":2,"cache_read_input_tokens":1}}`,
	}
	for _, p := range domain.Protocols() {
		protocol := p
		upstreams[p] = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != protocol.Path() {
				t.Errorf("path = %s, want %s", r.URL.Path, protocol.Path())
			}
			var request map[string]any
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request["model"] != "native-"+string(protocol) || request["prompt"] != bodyMarker {
				t.Errorf("upstream request = %v, %v", request, err)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, responses[protocol])
		}))
		defer upstreams[p].Close()
	}

	path := filepath.Join(t.TempDir(), "relay.db")
	st, err := store.Open(context.Background(), path, "DELETE")
	if err != nil {
		t.Fatal(err)
	}
	states := runtimepkg.New(st, 3, time.Minute)
	var logs bytes.Buffer
	server := httptest.NewServer(assemble(st, states, slog.New(slog.NewJSONHandler(&logs, nil))))

	adminRequest := func(method, path string, body any) *http.Response {
		raw, _ := json.Marshal(body)
		request, _ := http.NewRequest(method, server.URL+path, bytes.NewReader(raw))
		request.Header.Set("Authorization", "Bearer "+adminKey)
		request.Header.Set("Content-Type", "application/json")
		response, err := server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		return response
	}
	response := adminRequest(http.MethodPost, "/admin/groups", map[string]any{"name": "public-e2e", "note": "", "enabled": true})
	var group domain.Group
	if response.StatusCode != 201 || json.NewDecoder(response.Body).Decode(&group) != nil {
		t.Fatalf("create group = %s", response.Status)
	}
	response.Body.Close()
	secret := "e2e-member-secret"
	drafts := make([]domain.MemberInput, 0, 3)
	for _, p := range domain.Protocols() {
		drafts = append(drafts, domain.MemberInput{Name: string(p), Protocol: p, BaseURL: upstreams[p].URL, APIKey: &secret, NativeModel: "native-" + string(p), Headers: map[string]string{}, Enabled: true})
	}
	response = adminRequest(http.MethodPut, "/admin/groups/"+group.ID+"/members", map[string]any{"members": drafts})
	rawMembers, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != 200 || bytes.Contains(rawMembers, []byte(secret)) || bytes.Contains(rawMembers, []byte(`"api_key":`)) {
		t.Fatalf("member contract = %s %s", response.Status, rawMembers)
	}

	for _, p := range domain.Protocols() {
		requestBody := `{"model":"public-e2e","prompt":"` + bodyMarker + `"}`
		request, _ := http.NewRequest(http.MethodPost, server.URL+p.Path(), strings.NewReader(requestBody))
		request.Header.Set("Authorization", "Bearer "+gatewayKey)
		request.Header.Set("Content-Type", "application/json")
		response, err := server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(response.Body)
		response.Body.Close()
		if response.StatusCode != 200 || string(raw) != responses[p] {
			t.Fatalf("%s response = %s %s", p, response.Status, raw)
		}
	}
	response = adminRequest(http.MethodGet, "/admin/runtime", nil)
	var runtimeBody struct {
		Runtime []domain.RuntimeView `json:"runtime"`
	}
	if err := json.NewDecoder(response.Body).Decode(&runtimeBody); err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 200 || len(runtimeBody.Runtime) != 3 {
		t.Fatalf("runtime = %s %+v", response.Status, runtimeBody.Runtime)
	}
	for _, view := range runtimeBody.Runtime {
		if !view.HasRecord || view.Usage.RequestCount != 1 || view.Usage.InputTokens == 0 || view.Usage.OutputTokens != 2 || view.Usage.CacheReadTokens != 1 {
			t.Fatalf("runtime usage = %+v", view)
		}
	}
	server.Close()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st, err = store.Open(context.Background(), path, "DELETE")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	states = runtimepkg.New(st, 3, time.Minute)
	persisted, err := states.List(context.Background())
	if err != nil || len(persisted) != 3 {
		t.Fatalf("restart runtime = %+v, %v", persisted, err)
	}
	for _, view := range persisted {
		if view.Usage.RequestCount != 1 || view.Usage.InputTokens == 0 {
			t.Fatalf("usage did not survive restart: %+v", view)
		}
	}
	for _, banned := range []string{gatewayKey, adminKey, secret, bodyMarker, "authorization", "x-api-key"} {
		if strings.Contains(strings.ToLower(logs.String()), strings.ToLower(banned)) {
			t.Errorf("logs contain %q: %s", banned, logs.String())
		}
	}
}
