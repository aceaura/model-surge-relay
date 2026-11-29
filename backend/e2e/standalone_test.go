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
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/proxy"
	runtimepkg "github.com/aceaura/model-surge-relay/backend/runtime"
	"github.com/aceaura/model-surge-relay/backend/store"
)

const (
	gatewayKey = "e2e-gateway-secret"
	adminKey   = "e2e-admin-secret"
	bodyMarker = "CLIENT-BODY-MUST-NOT-BE-LOGGED"
)

func newTestStore(t *testing.T) *store.Store {
	t.Helper()
	st := testenv.Open(t)
	if _, err := st.Pool().Exec(context.Background(), `TRUNCATE upstream_runtime, policy_cursors, policy_upstreams, downstreams, upstreams, policies CASCADE`); err != nil {
		t.Fatalf("truncate policy test tables: %v", err)
	}
	return st
}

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
			if _, exists := request["reasoning_level"]; exists {
				t.Errorf("reasoning_level leaked for %s: %v", protocol, request)
			}
			switch protocol {
			case domain.OpenAIChat:
				if request["reasoning_effort"] != "high" {
					t.Errorf("chat effort = %v", request)
				}
			case domain.OpenAIResponses:
				if request["reasoning"].(map[string]any)["effort"] != "high" {
					t.Errorf("responses effort = %v", request)
				}
			case domain.Anthropic:
				if request["output_config"].(map[string]any)["effort"] != "high" {
					t.Errorf("anthropic effort = %v", request)
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, responses[protocol])
		}))
		defer upstreams[p].Close()
	}

	st := newTestStore(t)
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
	secret := "e2e-upstream-secret"
	bindings := make([]domain.PolicyUpstreamBindingInput, 0, 3)
	logos := make(map[string]domain.Logo, 3)
	vendors := map[domain.Protocol]string{domain.OpenAIChat: "openai", domain.OpenAIResponses: "ark", domain.Anthropic: "anthropic"}
	var response *http.Response
	for _, p := range domain.Protocols() {
		logo := domain.Logo{Kind: domain.LogoBuiltin, Vendor: vendors[p]}
		response = adminRequest(http.MethodPost, "/admin/upstreams", domain.UpstreamInput{
			Name: string(p), Protocol: p, BaseURL: upstreams[p].URL, APIKey: &secret, NativeModel: "native-" + string(p), Logo: logo,
			Headers: map[string]string{}, Efforts: []domain.EffortEntry{{Name: "high", Value: "high"}}, EffortEnabled: true, Enabled: true,
		})
		rawUpstream, _ := io.ReadAll(response.Body)
		response.Body.Close()
		if response.StatusCode != 201 || bytes.Contains(rawUpstream, []byte(secret)) || bytes.Contains(rawUpstream, []byte(`"api_key":`)) {
			t.Fatalf("upstream contract = %s %s", response.Status, rawUpstream)
		}
		var created domain.UpstreamRead
		if err := json.Unmarshal(rawUpstream, &created); err != nil {
			t.Fatal(err)
		}
		if created.Logo != logo || len(created.Efforts) != 1 || created.Efforts[0].Name != "high" || !created.EffortEnabled || created.EffortBudgets == nil {
			t.Fatalf("upstream effort/logo = %+v", created)
		}
		logos[created.ID] = logo
		bindings = append(bindings, domain.PolicyUpstreamBindingInput{UpstreamID: created.ID, Enabled: true})
	}
	response = adminRequest(http.MethodPost, "/admin/policies", domain.PolicyInput{
		Name: "internal-e2e", Enabled: true, Mode: domain.OrderFailover, Upstreams: bindings,
	})
	var policy domain.PolicyDetailRead
	if response.StatusCode != 201 || json.NewDecoder(response.Body).Decode(&policy) != nil {
		t.Fatalf("create policy = %s", response.Status)
	}
	response.Body.Close()
	response = adminRequest(http.MethodPost, "/admin/downstreams", map[string]any{
		"name": "public-e2e", "note": "", "enabled": true, "policy_id": policy.ID,
	})
	var downstream domain.Downstream
	if response.StatusCode != 201 || json.NewDecoder(response.Body).Decode(&downstream) != nil {
		t.Fatalf("create downstream = %s", response.Status)
	}
	response.Body.Close()

	for _, p := range domain.Protocols() {
		requestBody := `{"model":"public-e2e","prompt":"` + bodyMarker + `","reasoning_level":1}`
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
		if !view.HasRecord || view.Usage.RequestCount != 1 || view.Usage.InputTokens == 0 || view.Usage.OutputTokens != 2 || view.Usage.CacheReadTokens != 1 || len(view.PolicyIDs) != 1 || view.PolicyIDs[0] != policy.ID {
			t.Fatalf("runtime usage/policy ownership = %+v", view)
		}
	}
	if !strings.Contains(logs.String(), `"policy_id":"`+policy.ID+`"`) || strings.Contains(logs.String(), "group_id") {
		t.Fatalf("gateway logs do not use policy dimension: %s", logs.String())
	}
	server.Close()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st = testenv.Open(t)
	defer st.Close()
	states = runtimepkg.New(st, 3, time.Minute)
	for _, binding := range bindings {
		upstream, err := st.GetUpstream(context.Background(), binding.UpstreamID)
		if err != nil || upstream.Logo != logos[binding.UpstreamID] || len(upstream.Efforts) != 1 || upstream.Efforts[0].Value != "high" || !upstream.EffortEnabled {
			t.Fatalf("restart upstream effort/logo = %+v, %v", upstream, err)
		}
	}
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

func adminJSON(t *testing.T, client *http.Client, baseURL, method, path string, body any) (int, []byte) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(method, baseURL+path, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+adminKey)
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, responseBody
}

func gatewayJSON(t *testing.T, client *http.Client, baseURL, model string) (int, []byte) {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, baseURL+domain.OpenAIChat.Path(), strings.NewReader(`{"model":"`+model+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+gatewayKey)
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, body
}

func configurePolicyRoute(t *testing.T, client *http.Client, baseURL string, mode domain.SelectionOrder, config *domain.StrategyConfig, upstreamURLs ...string) string {
	t.Helper()
	bindings := make([]domain.PolicyUpstreamBindingInput, 0, len(upstreamURLs))
	apiKey := "e2e-upstream-secret"
	for index, upstreamURL := range upstreamURLs {
		name := string(rune('a' + index))
		status, body := adminJSON(t, client, baseURL, http.MethodPost, "/admin/upstreams", domain.UpstreamInput{
			Name: name, Protocol: domain.OpenAIChat, BaseURL: upstreamURL, APIKey: &apiKey,
			NativeModel: "native-" + name, Headers: map[string]string{}, Enabled: true,
		})
		if status != http.StatusCreated {
			t.Fatalf("create upstream = %d %s", status, body)
		}
		var upstream domain.UpstreamRead
		if err := json.Unmarshal(body, &upstream); err != nil {
			t.Fatal(err)
		}
		bindings = append(bindings, domain.PolicyUpstreamBindingInput{UpstreamID: upstream.ID, Enabled: true})
	}
	status, body := adminJSON(t, client, baseURL, http.MethodPost, "/admin/policies", domain.PolicyInput{
		Name: "strategy", Enabled: true, Mode: mode, Config: config, Upstreams: bindings,
	})
	if status != http.StatusCreated {
		t.Fatalf("create policy = %d %s", status, body)
	}
	var policy domain.PolicyDetailRead
	if err := json.Unmarshal(body, &policy); err != nil {
		t.Fatal(err)
	}
	status, body = adminJSON(t, client, baseURL, http.MethodPost, "/admin/downstreams", map[string]any{
		"name": "public", "enabled": true, "policy_id": policy.ID,
	})
	if status != http.StatusCreated {
		t.Fatalf("create downstream = %d %s", status, body)
	}
	return policy.ID
}

func TestRoundRobinCursorSurvivesServiceRestart(t *testing.T) {
	newUpstream := func(id string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"`+id+`"}`)
		}))
	}
	first := newUpstream("first")
	defer first.Close()
	second := newUpstream("second")
	defer second.Close()
	st := newTestStore(t)
	states := runtimepkg.New(st, 10, time.Minute)
	server := httptest.NewServer(assemble(st, states, nil))
	policyID := configurePolicyRoute(t, server.Client(), server.URL, domain.OrderRoundRobin, nil, first.URL, second.URL)

	for index, want := range []string{`{"id":"first"}`, `{"id":"second"}`, `{"id":"first"}`} {
		status, body := gatewayJSON(t, server.Client(), server.URL, "public")
		if status != http.StatusOK || string(body) != want {
			t.Fatalf("request %d = %d %s, want %s", index, status, body, want)
		}
	}
	offset, err := st.CurrentOffset(context.Background(), policyID, domain.OpenAIChat)
	if err != nil || offset != 3 {
		t.Fatalf("offset before restart = %d, %v", offset, err)
	}
	server.Close()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st = testenv.Open(t)
	defer st.Close()
	states = runtimepkg.New(st, 10, time.Minute)
	server = httptest.NewServer(assemble(st, states, nil))
	defer server.Close()
	status, body := gatewayJSON(t, server.Client(), server.URL, "public")
	if status != http.StatusOK || string(body) != `{"id":"second"}` {
		t.Fatalf("request after restart = %d %s", status, body)
	}
	offset, err = st.CurrentOffset(context.Background(), policyID, domain.OpenAIChat)
	if err != nil || offset != 4 {
		t.Fatalf("offset after restart = %d, %v", offset, err)
	}
}

func TestFixedFailoverAndConfiguredAttemptLimitsEndToEnd(t *testing.T) {
	t.Run("fixed failover", func(t *testing.T) {
		first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, "private failure")
		}))
		defer first.Close()
		second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"id":"second"}`)
		}))
		defer second.Close()
		st := newTestStore(t)
		server := httptest.NewServer(assemble(st, runtimepkg.New(st, 10, time.Minute), nil))
		defer server.Close()
		configurePolicyRoute(t, server.Client(), server.URL, domain.OrderFailover, nil, first.URL, second.URL)
		status, body := gatewayJSON(t, server.Client(), server.URL, "public")
		if status != http.StatusOK || string(body) != `{"id":"second"}` {
			t.Fatalf("fixed failover = %d %s", status, body)
		}
	})

	for _, test := range []struct {
		name        string
		maxAttempts int
		wantCalls   [3]int
	}{
		{"configured global max attempts", 2, [3]int{1, 1, 0}},
		{"zero attempts uses every candidate", 0, [3]int{1, 1, 1}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls [3]int
			servers := make([]*httptest.Server, 0, 3)
			for index := range calls {
				index := index
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls[index]++
					w.WriteHeader(http.StatusBadGateway)
					_, _ = io.WriteString(w, "private failure")
				}))
				defer server.Close()
				servers = append(servers, server)
			}
			st := newTestStore(t)
			server := httptest.NewServer(assemble(st, runtimepkg.New(st, 10, time.Minute), nil))
			defer server.Close()
			config := &domain.StrategyConfig{MaxAttempts: test.maxAttempts,
				RetryOn: []domain.RetryCondition{domain.RetryStatus5xx}}
			configurePolicyRoute(t, server.Client(), server.URL, domain.OrderFailover, config, servers[0].URL, servers[1].URL, servers[2].URL)
			status, body := gatewayJSON(t, server.Client(), server.URL, "public")
			if status != http.StatusServiceUnavailable || !strings.Contains(string(body), "no_available_upstream") || strings.Contains(string(body), "private failure") || calls != test.wantCalls {
				t.Fatalf("configured attempts = %d %s calls=%v, want %v", status, body, calls, test.wantCalls)
			}
		})
	}
}
