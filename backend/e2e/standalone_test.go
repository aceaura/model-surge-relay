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
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/adminapi"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/gateway"
	"github.com/aceaura/model-surge-relay/backend/httpapi"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/proxy"
	runtimepkg "github.com/aceaura/model-surge-relay/backend/runtime"
	"github.com/aceaura/model-surge-relay/backend/settings"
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
	if _, err := st.Pool().Exec(context.Background(), `TRUNCATE policy_revisions, system_settings, upstream_runtime, policy_cursors, policy_upstreams, downstreams, upstreams, policies CASCADE`); err != nil {
		t.Fatalf("truncate policy test tables: %v", err)
	}
	return st
}

func assemble(t *testing.T, st *store.Store, states *runtimepkg.Manager, log *slog.Logger) http.Handler {
	t.Helper()
	settingsService, err := settings.Load(context.Background(), settings.NewRepo(st.Pool()), settings.Settings{
		GatewayKey: gatewayKey, CooldownThreshold: 3, CooldownDuration: time.Minute,
		ResponseHeaderTimeout: 2 * time.Second, LogRetentionDays: 7,
	}, adminKey)
	if err != nil {
		t.Fatal(err)
	}
	data := &gateway.Server{Store: st, Runtime: states, Client: proxy.NewClient(2 * time.Second), Settings: settingsService, Logger: httpapi.SlogLogger{Log: log}}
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
	server := httptest.NewServer(assemble(t, st, states, slog.New(slog.NewJSONHandler(&logs, nil))))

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
	policies := make(map[domain.Protocol]domain.PolicyDetailRead, 3)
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
		binding := domain.PolicyUpstreamBindingInput{UpstreamID: created.ID, Enabled: true}
		bindings = append(bindings, binding)
		response = adminRequest(http.MethodPost, "/admin/policies", domain.PolicyInput{
			Name: "internal-e2e-" + string(p), Enabled: true, Mode: domain.OrderFailover,
			Upstreams: []domain.PolicyUpstreamBindingInput{binding},
		})
		var policy domain.PolicyDetailRead
		if response.StatusCode != 201 || json.NewDecoder(response.Body).Decode(&policy) != nil {
			t.Fatalf("create %s policy = %s", p, response.Status)
		}
		response.Body.Close()
		policies[p] = policy
		response = adminRequest(http.MethodPost, "/admin/downstreams", map[string]any{
			"name": "public-e2e-" + string(p), "note": "", "enabled": true, "policy_id": policy.ID,
		})
		var downstream domain.Downstream
		if response.StatusCode != 201 || json.NewDecoder(response.Body).Decode(&downstream) != nil {
			t.Fatalf("create %s downstream = %s", p, response.Status)
		}
		response.Body.Close()
	}

	for _, p := range domain.Protocols() {
		requestBody := `{"model":"public-e2e-` + string(p) + `","prompt":"` + bodyMarker + `","reasoning_level":1}`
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
	expectedPolicies := make(map[string]bool, len(policies))
	for _, policy := range policies {
		expectedPolicies[policy.ID] = true
	}
	for _, view := range runtimeBody.Runtime {
		if !view.HasRecord || view.Usage.RequestCount != 1 || view.Usage.InputTokens == 0 || view.Usage.OutputTokens != 2 || view.Usage.CacheReadTokens != 1 || len(view.PolicyIDs) != 1 || !expectedPolicies[view.PolicyIDs[0]] {
			t.Fatalf("runtime usage/policy ownership = %+v", view)
		}
	}
	for _, policy := range policies {
		if !strings.Contains(logs.String(), `"policy_id":"`+policy.ID+`"`) {
			t.Fatalf("gateway logs missing policy dimension for %s: %s", policy.ID, logs.String())
		}
	}
	if strings.Contains(logs.String(), "group_id") {
		t.Fatalf("gateway logs must not use legacy group_id dimension: %s", logs.String())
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
	server := httptest.NewServer(assemble(t, st, states, nil))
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
	server = httptest.NewServer(assemble(t, st, states, nil))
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

func TestStickyFailoverPersistsLastSuccessfulUpstreamWithoutAutomaticFallback(t *testing.T) {
	newUpstream := func(id string) (*httptest.Server, *atomic.Int32, *atomic.Int32) {
		status := &atomic.Int32{}
		calls := &atomic.Int32{}
		status.Store(http.StatusOK)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if current := int(status.Load()); current != http.StatusOK {
				w.WriteHeader(current)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"`+id+`"}`)
		}))
		return server, status, calls
	}
	first, firstStatus, firstCalls := newUpstream("first")
	defer first.Close()
	second, secondStatus, secondCalls := newUpstream("second")
	defer second.Close()
	third, thirdStatus, thirdCalls := newUpstream("third")
	defer third.Close()

	st := newTestStore(t)
	server := httptest.NewServer(assemble(t, st, runtimepkg.New(st, 10, time.Minute), nil))
	policyID := configurePolicyRoute(t, server.Client(), server.URL, domain.OrderStickyFailover, nil, first.URL, second.URL, third.URL)
	route, err := st.Route(context.Background(), "public")
	if err != nil || len(route.Policy.Upstreams) != 3 {
		t.Fatalf("sticky route = %+v, %v", route, err)
	}
	firstID := route.Policy.Upstreams[0].Upstream.ID
	secondID := route.Policy.Upstreams[1].Upstream.ID
	thirdID := route.Policy.Upstreams[2].Upstream.ID
	requireActive := func(st *store.Store, want string) {
		t.Helper()
		active, err := st.ActiveUpstream(context.Background(), policyID, domain.OpenAIChat)
		if err != nil || active != want {
			t.Fatalf("active upstream = %q, want %q, err=%v", active, want, err)
		}
	}
	request := func(wantStatus int, wantBody string) {
		t.Helper()
		status, body := gatewayJSON(t, server.Client(), server.URL, "public")
		if status != wantStatus || (wantBody != "" && string(body) != wantBody) {
			t.Fatalf("sticky response = %d %s, want %d %s", status, body, wantStatus, wantBody)
		}
	}

	firstStatus.Store(http.StatusInternalServerError)
	request(http.StatusOK, `{"id":"second"}`)
	requireActive(st, secondID)
	request(http.StatusOK, `{"id":"second"}`)
	if firstCalls.Load() != 1 || secondCalls.Load() != 2 || thirdCalls.Load() != 0 {
		t.Fatalf("pin did not persist across requests: calls=%d/%d/%d", firstCalls.Load(), secondCalls.Load(), thirdCalls.Load())
	}

	firstStatus.Store(http.StatusOK)
	request(http.StatusOK, `{"id":"second"}`)
	secondStatus.Store(http.StatusInternalServerError)
	request(http.StatusOK, `{"id":"third"}`)
	requireActive(st, thirdID)
	secondStatus.Store(http.StatusOK)
	request(http.StatusOK, `{"id":"third"}`)
	if firstCalls.Load() != 1 || thirdCalls.Load() != 2 {
		t.Fatalf("recovered upstream automatically took over: calls=%d/%d/%d", firstCalls.Load(), secondCalls.Load(), thirdCalls.Load())
	}

	server.Close()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = testenv.Open(t)
	defer st.Close()
	server = httptest.NewServer(assemble(t, st, runtimepkg.New(st, 10, time.Minute), nil))
	defer server.Close()
	requireActive(st, thirdID)
	request(http.StatusOK, `{"id":"third"}`)
	if firstCalls.Load() != 1 || secondCalls.Load() != 4 || thirdCalls.Load() != 3 {
		t.Fatalf("restart changed sticky route: calls=%d/%d/%d", firstCalls.Load(), secondCalls.Load(), thirdCalls.Load())
	}

	thirdStatus.Store(http.StatusUnprocessableEntity)
	request(http.StatusUnprocessableEntity, "")
	requireActive(st, thirdID)
	if firstCalls.Load() != 1 || secondCalls.Load() != 4 {
		t.Fatal("ordinary 4xx unexpectedly failed over")
	}

	firstStatus.Store(http.StatusInternalServerError)
	secondStatus.Store(http.StatusInternalServerError)
	thirdStatus.Store(http.StatusInternalServerError)
	request(http.StatusServiceUnavailable, "")
	requireActive(st, thirdID)
	third.Close()
	request(http.StatusServiceUnavailable, "")
	requireActive(st, thirdID)
	if active, err := st.ActiveUpstream(context.Background(), policyID, domain.OpenAIChat); err != nil || active != thirdID {
		t.Fatalf("transport/final failures changed pin = %q, %v", active, err)
	}
	if firstID == secondID || secondID == thirdID {
		t.Fatal("test route reused upstream IDs")
	}
}

func TestStickyFailoverConcurrentLastCompleteSuccessWins(t *testing.T) {
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer first.Close()
	var secondCalls atomic.Int32
	firstSecondStarted := make(chan struct{})
	releaseFirstSecond := make(chan struct{})
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch secondCalls.Add(1) {
		case 1:
			close(firstSecondStarted)
			<-releaseFirstSecond
			_, _ = io.WriteString(w, `{"id":"second"}`)
		case 2:
			w.WriteHeader(http.StatusInternalServerError)
		default:
			_, _ = io.WriteString(w, `{"id":"second"}`)
		}
	}))
	defer second.Close()
	thirdStarted := make(chan struct{})
	releaseThird := make(chan struct{})
	third := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(thirdStarted)
		<-releaseThird
		_, _ = io.WriteString(w, `{"id":"third"}`)
	}))
	defer third.Close()

	st := newTestStore(t)
	defer st.Close()
	server := httptest.NewServer(assemble(t, st, runtimepkg.New(st, 10, time.Minute), nil))
	defer server.Close()
	policyID := configurePolicyRoute(t, server.Client(), server.URL, domain.OrderStickyFailover, nil, first.URL, second.URL, third.URL)
	route, err := st.Route(context.Background(), "public")
	if err != nil {
		t.Fatal(err)
	}
	secondID := route.Policy.Upstreams[1].Upstream.ID
	thirdID := route.Policy.Upstreams[2].Upstream.ID
	type response struct {
		status int
		body   string
	}
	firstResponse := make(chan response, 1)
	secondResponse := make(chan response, 1)
	go func() {
		status, body := gatewayJSON(t, server.Client(), server.URL, "public")
		firstResponse <- response{status: status, body: string(body)}
	}()
	select {
	case <-firstSecondStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("first request did not reach second upstream")
	}
	go func() {
		status, body := gatewayJSON(t, server.Client(), server.URL, "public")
		secondResponse <- response{status: status, body: string(body)}
	}()
	select {
	case <-thirdStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("second request did not reach third upstream")
	}

	close(releaseThird)
	if got := <-secondResponse; got.status != http.StatusOK || got.body != `{"id":"third"}` {
		t.Fatalf("third response = %+v", got)
	}
	if active, err := st.ActiveUpstream(context.Background(), policyID, domain.OpenAIChat); err != nil || active != thirdID {
		t.Fatalf("first completed success did not pin third = %q, %v", active, err)
	}
	close(releaseFirstSecond)
	if got := <-firstResponse; got.status != http.StatusOK || got.body != `{"id":"second"}` {
		t.Fatalf("second response = %+v", got)
	}
	if active, err := st.ActiveUpstream(context.Background(), policyID, domain.OpenAIChat); err != nil || active != secondID {
		t.Fatalf("last completed success did not win = %q, want %q, err=%v", active, secondID, err)
	}
	status, body := gatewayJSON(t, server.Client(), server.URL, "public")
	if status != http.StatusOK || string(body) != `{"id":"second"}` || secondCalls.Load() != 3 {
		t.Fatalf("request after concurrent successes = %d %s, second calls=%d", status, body, secondCalls.Load())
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
		server := httptest.NewServer(assemble(t, st, runtimepkg.New(st, 10, time.Minute), nil))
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
			server := httptest.NewServer(assemble(t, st, runtimepkg.New(st, 10, time.Minute), nil))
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
