package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/proxy"
	"github.com/aceaura/model-surge-relay/backend/runtime"
	"github.com/aceaura/model-surge-relay/backend/settings"
	"github.com/aceaura/model-surge-relay/backend/store"
)

type fixture struct {
	store           *store.Store
	runtime         *runtime.Manager
	settingsService *settings.Service
	handler         http.Handler
}

func newTestStore(t *testing.T) *store.Store {
	t.Helper()
	st := testenv.Open(t)
	for attempt := 0; ; attempt++ {
		_, err := st.Pool().Exec(context.Background(), `TRUNCATE system_settings, upstream_runtime, policy_cursors, policy_upstreams, downstreams, upstreams, policies CASCADE`)
		if err == nil {
			break
		}
		if attempt >= 9 || !strings.Contains(err.Error(), "deadlock detected") {
			t.Fatalf("truncate policy test tables: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return st
}

func newFixture(t *testing.T, threshold int) *fixture {
	t.Helper()
	st := newTestStore(t)
	states := runtime.New(st, threshold, time.Minute)
	settingsService := testSettings(t, st, "gateway-secret")
	server := &Server{Store: st, Runtime: states, Client: proxy.NewClient(2 * time.Second), Settings: settingsService}
	return &fixture{store: st, runtime: states, settingsService: settingsService, handler: server.Handler()}
}

func testSettings(t *testing.T, st *store.Store, key string) *settings.Service {
	t.Helper()
	service, err := settings.Load(context.Background(), settings.NewRepo(st.Pool()), settings.Settings{
		GatewayKey: key, CooldownThreshold: 3, CooldownDuration: time.Minute,
		ResponseHeaderTimeout: 2 * time.Second,
	}, "admin-secret")
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func (f *fixture) route(t *testing.T, inputs ...domain.UpstreamInput) (domain.Downstream, []domain.Upstream) {
	t.Helper()
	return f.routeWithPolicy(t, domain.OrderFailover, nil, inputs...)
}

func (f *fixture) routeWithPolicy(t *testing.T, mode domain.SelectionOrder, config *domain.StrategyConfig, inputs ...domain.UpstreamInput) (domain.Downstream, []domain.Upstream) {
	t.Helper()
	upstreams := make([]domain.Upstream, 0, len(inputs))
	bindings := make([]domain.PolicyUpstreamBindingInput, 0, len(inputs))
	for _, input := range inputs {
		upstream, err := f.store.CreateUpstream(context.Background(), input)
		if err != nil {
			t.Fatal(err)
		}
		upstreams = append(upstreams, upstream)
		bindings = append(bindings, domain.PolicyUpstreamBindingInput{UpstreamID: upstream.ID, Enabled: true})
	}
	policy, err := f.store.CreatePolicy(context.Background(), domain.PolicyInput{
		Name: "internal", Enabled: true, Mode: mode, Config: config, Upstreams: bindings,
	})
	if err != nil {
		t.Fatal(err)
	}
	downstream, err := f.store.CreateDownstream(context.Background(), "public", "", true, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	return downstream, upstreams
}

func draft(name, baseURL string, protocol domain.Protocol) domain.UpstreamInput {
	return domain.UpstreamInput{Name: name, BaseURL: baseURL, Protocol: protocol, APIKey: stringPointer("member-secret"), NativeModel: "native-" + name, Headers: map[string]string{}, Enabled: true}
}

func stringPointer(value string) *string { return &value }

func (f *fixture) call(t *testing.T, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer gateway-secret")
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	return recorder
}

func nativeResponse(protocol domain.Protocol) string {
	switch protocol {
	case domain.OpenAIChat:
		return "{ \"id\":\"chat\", \"usage\":{\"prompt_tokens\":11,\"completion_tokens\":5,\"prompt_tokens_details\":{\"cached_tokens\":2}} }\n"
	case domain.OpenAIResponses:
		return `{"id":"responses","usage":{"input_tokens":12,"output_tokens":6,"input_tokens_details":{"cached_tokens":3}}}`
	default:
		return `{"id":"messages","usage":{"input_tokens":13,"output_tokens":7,"cache_read_input_tokens":4}}`
	}
}

func expectedUsage(protocol domain.Protocol) domain.Usage {
	switch protocol {
	case domain.OpenAIChat:
		return domain.Usage{InputTokens: 11, OutputTokens: 5, CacheReadTokens: 2, RequestCount: 1}
	case domain.OpenAIResponses:
		return domain.Usage{InputTokens: 12, OutputTokens: 6, CacheReadTokens: 3, RequestCount: 1}
	default:
		return domain.Usage{InputTokens: 13, OutputTokens: 7, CacheReadTokens: 4, RequestCount: 1}
	}
}

func TestRetryPolicyForSupportsEveryConfiguredCondition(t *testing.T) {
	policy := domain.Policy{Mode: domain.OrderFailover, Config: &domain.StrategyConfig{
		MaxAttempts: 6,
		RetryOn: []domain.RetryCondition{
			domain.RetryTransport, domain.RetryStatus401, domain.RetryStatus403,
			domain.RetryStatus408, domain.RetryStatus429, domain.RetryStatus5xx,
		},
	}}
	retry := retryPolicyFor(policy)
	if !retry.Transport {
		t.Fatal("transport condition was not applied")
	}
	for _, status := range []int{401, 403, 408, 429, 500, 599} {
		if !retry.RetryStatus(status) {
			t.Errorf("status %d was not applied", status)
		}
	}
	if retry.RetryStatus(400) || retry.RetryStatus(422) || maxAttemptsFor(policy) != 6 {
		t.Fatalf("custom policy mismatch: retry=%+v max=%d", retry, maxAttemptsFor(policy))
	}
	fixed := retryPolicyFor(domain.Policy{Mode: domain.OrderFailover})
	if !fixed.Transport || !fixed.RetryStatus(401) || !fixed.RetryStatus(403) || !fixed.RetryStatus(408) || !fixed.RetryStatus(429) || !fixed.RetryStatus(500) || maxAttemptsFor(domain.Policy{}) != 0 {
		t.Fatal("fixed policy defaults or unlimited attempts changed")
	}
}

func TestThreeProtocolsNativeNonStreamAndUsage(t *testing.T) {
	for _, p := range domain.Protocols() {
		t.Run(string(p), func(t *testing.T) {
			f := newFixture(t, 3)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != p.Path() {
					t.Errorf("path = %s, want %s", r.URL.Path, p.Path())
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["model"] != "native-member" || body["unknown"] != "preserved" {
					t.Errorf("native request = %v, %v", body, err)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, nativeResponse(p))
			}))
			defer upstream.Close()
			_, members := f.route(t, draft("member", upstream.URL, p))
			response := f.call(t, p.Path(), `{"model":"public","unknown":"preserved"}`)
			if response.Code != 200 || response.Body.String() != nativeResponse(p) {
				t.Fatalf("response = %d %q", response.Code, response.Body.String())
			}
			states, err := f.runtime.States(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if got := states[members[0].ID].Usage; got != expectedUsage(p) {
				t.Fatalf("usage = %+v, want %+v", got, expectedUsage(p))
			}
		})
	}
}

func TestThreeProtocolsApplyMemberParams(t *testing.T) {
	for _, p := range domain.Protocols() {
		t.Run(string(p), func(t *testing.T) {
			f := newFixture(t, 3)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				decoder := json.NewDecoder(r.Body)
				decoder.UseNumber()
				var body map[string]any
				if err := decoder.Decode(&body); err != nil {
					t.Errorf("decode upstream body: %v", err)
				}
				nested, _ := body["nested"].(map[string]any)
				if body["model"] != "native-member" || body["temperature"] != json.Number("0.7") ||
					body["max_tokens"] != json.Number("9007199254740993") || body["unknown"] != "preserved" {
					t.Errorf("%s defaults/overrides/model = %#v", p, body)
				}
				if _, exists := body["remove_after_override"]; exists {
					t.Errorf("%s strip did not run after overrides: %#v", p, body)
				}
				if _, exists := body["remove_root"]; exists {
					t.Errorf("%s root strip failed: %#v", p, body)
				}
				if nested["keep"] != true {
					t.Errorf("%s nested value was not retained: %#v", p, body)
				}
				if _, exists := nested["remove"]; exists {
					t.Errorf("%s nested strip failed: %#v", p, body)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, nativeResponse(p))
			}))
			defer upstream.Close()
			member := draft("member", upstream.URL, p)
			member.Defaults = map[string]any{"temperature": json.Number("0.2"), "max_tokens": json.Number("9007199254740993"), "model": "default-must-not-win"}
			member.Overrides = map[string]any{"temperature": json.Number("0.7"), "remove_after_override": true}
			member.Strip = []string{"nested.remove", "remove_root", "remove_after_override"}
			f.route(t, member)
			response := f.call(t, p.Path(), `{"model":"public","unknown":"preserved","nested":{"remove":1,"keep":true},"remove_root":true}`)
			if response.Code != 200 || response.Body.String() != nativeResponse(p) {
				t.Fatalf("%s response = %d %q", p, response.Code, response.Body.String())
			}
		})
	}
}

func TestRetryableFailureFailoverRetryAfterAndNoSecretLeak(t *testing.T) {
	f := newFixture(t, 3)
	var firstCalls atomic.Int32
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		firstCalls.Add(1)
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(500)
		_, _ = io.WriteString(w, "member-secret and private-upstream-body")
	}))
	defer first.Close()
	var secondCalls atomic.Int32
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secondCalls.Add(1)
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer second.Close()
	_, members := f.route(t, draft("first", first.URL, domain.OpenAIChat), draft("second", second.URL, domain.OpenAIChat))
	for i := 0; i < 2; i++ {
		response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
		if response.Code != 200 || response.Body.String() != nativeResponse(domain.OpenAIChat) || strings.Contains(response.Body.String(), "private-upstream") {
			t.Fatalf("failover response = %d %q", response.Code, response.Body.String())
		}
	}
	if firstCalls.Load() != 1 || secondCalls.Load() != 2 {
		t.Fatalf("calls first=%d second=%d; retry-after cooling not honored", firstCalls.Load(), secondCalls.Load())
	}
	states, _ := f.runtime.States(context.Background())
	if states[members[0].ID].ConsecutiveFailures != 1 || states[members[0].ID].CoolingUntil == nil || states[members[0].ID].Usage.RequestCount != 1 {
		t.Fatalf("failed member runtime = %+v", states[members[0].ID])
	}
	if states[members[1].ID].ConsecutiveFailures != 0 || states[members[1].ID].Usage.RequestCount != 2 {
		t.Fatalf("successful member runtime = %+v", states[members[1].ID])
	}
	offset, err := f.store.CurrentOffset(context.Background(), mustRoutePolicyID(t, f.store, "public"), domain.OpenAIChat)
	if err != nil || offset != 0 {
		t.Fatalf("failover touched round-robin cursor: offset=%d err=%v", offset, err)
	}
}

func TestRoundRobinReservesOncePerRequestAndRetriesReuseOffset(t *testing.T) {
	f := newFixture(t, 10)
	var firstCalls, secondCalls atomic.Int32
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		firstCalls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer first.Close()
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secondCalls.Add(1)
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer second.Close()
	_, _ = f.routeWithPolicy(t, domain.OrderRoundRobin, nil,
		draft("first", first.URL, domain.OpenAIChat), draft("second", second.URL, domain.OpenAIChat))

	response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if response.Code != 200 || firstCalls.Load() != 1 || secondCalls.Load() != 1 {
		t.Fatalf("round-robin retry = %d %s calls=%d/%d", response.Code, response.Body.String(), firstCalls.Load(), secondCalls.Load())
	}
	policyID := mustRoutePolicyID(t, f.store, "public")
	offset, err := f.store.CurrentOffset(context.Background(), policyID, domain.OpenAIChat)
	if err != nil || offset != 1 {
		t.Fatalf("offset after one request with retry = %d, %v; want 1", offset, err)
	}

	response = f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if response.Code != 200 || firstCalls.Load() != 1 || secondCalls.Load() != 2 {
		t.Fatalf("second round-robin request = %d %s calls=%d/%d", response.Code, response.Body.String(), firstCalls.Load(), secondCalls.Load())
	}
	offset, err = f.store.CurrentOffset(context.Background(), policyID, domain.OpenAIChat)
	if err != nil || offset != 2 {
		t.Fatalf("offset after second request = %d, %v; want 2", offset, err)
	}
	otherOffset, err := f.store.CurrentOffset(context.Background(), policyID, domain.Anthropic)
	if err != nil || otherOffset != 0 {
		t.Fatalf("cursor was not protocol isolated: offset=%d err=%v", otherOffset, err)
	}
}

func TestLeastInflightRetryRefreshesSnapshotReleasesAttemptsAndRecordsMetrics(t *testing.T) {
	f := newFixture(t, 10)
	order := make(chan string, 2)
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		order <- "first"
		time.Sleep(2 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer first.Close()
	var releaseFirst func()
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		order <- "second"
		releaseFirst()
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer second.Close()
	_, members := f.routeWithPolicy(t, domain.OrderLeastInflight, &domain.StrategyConfig{
		MaxAttempts: 2,
		RetryOn:     []domain.RetryCondition{domain.RetryStatus5xx},
	}, draft("first", first.URL, domain.OpenAIChat), draft("second", second.URL, domain.OpenAIChat))
	releaseFirst = f.runtime.BeginAttempt(members[0].ID)

	response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	nextAttempt := func() string {
		select {
		case upstream := <-order:
			return upstream
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for upstream attempt")
			return ""
		}
	}
	if response.Code != http.StatusOK {
		t.Fatalf("least-inflight retry = %d %s", response.Code, response.Body.String())
	}
	if firstAttempt, secondAttempt := nextAttempt(), nextAttempt(); firstAttempt != "second" || secondAttempt != "first" {
		t.Fatalf("attempt order = %s then %s", firstAttempt, secondAttempt)
	}
	if snapshot := f.runtime.InflightSnapshot(); len(snapshot) != 0 {
		t.Fatalf("attempt inflight was not released: %+v", snapshot)
	}
	states, err := f.runtime.States(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	success := states[members[0].ID]
	if success.Usage != expectedUsage(domain.OpenAIChat) || success.TTFTEWMA == nil || success.LatencySamples != 1 {
		t.Fatalf("success runtime metrics = %+v", success)
	}
	if failed := states[members[1].ID]; failed.ConsecutiveFailures != 1 || failed.LatencySamples != 0 || failed.ThroughputSamples != 0 {
		t.Fatalf("retryable failure runtime = %+v", failed)
	}
}

func mustRoutePolicyID(t *testing.T, st *store.Store, model string) string {
	t.Helper()
	route, err := st.Route(context.Background(), model)
	if err != nil {
		t.Fatal(err)
	}
	return route.Policy.Policy.ID
}

func TestOrdinary4xxPassesThroughWithoutRetryOrCooldown(t *testing.T) {
	f := newFixture(t, 1)
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Native-Error", "yes")
		w.WriteHeader(422)
		_, _ = io.WriteString(w, `{"error":{"message":"bad request"}}`)
	}))
	defer first.Close()
	var secondCalls atomic.Int32
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { secondCalls.Add(1) }))
	defer second.Close()
	_, members := f.route(t, draft("first", first.URL, domain.OpenAIChat), draft("second", second.URL, domain.OpenAIChat))
	response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if response.Code != 422 || response.Body.String() != `{"error":{"message":"bad request"}}` || response.Header().Get("X-Native-Error") != "yes" || secondCalls.Load() != 0 {
		t.Fatalf("4xx = %d %q calls=%d", response.Code, response.Body.String(), secondCalls.Load())
	}
	states, _ := f.runtime.States(context.Background())
	if states[members[0].ID].ConsecutiveFailures != 0 || states[members[0].ID].CoolingUntil != nil || states[members[0].ID].Usage.RequestCount != 1 {
		t.Fatalf("4xx runtime = %+v", states[members[0].ID])
	}
}

func TestCustomStatusWhitelistPassesThroughNonSwitchingResponse(t *testing.T) {
	f := newFixture(t, 10)
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Native-Error", "yes")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, `{"error":"native-502"}`)
	}))
	defer first.Close()
	var secondCalls atomic.Int32
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { secondCalls.Add(1) }))
	defer second.Close()
	config := &domain.StrategyConfig{MaxAttempts: 2,
		RetryOn: []domain.RetryCondition{domain.RetryStatus429}}
	f.routeWithPolicy(t, domain.OrderFailover, config,
		draft("first", first.URL, domain.OpenAIChat), draft("second", second.URL, domain.OpenAIChat))
	response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if response.Code != http.StatusBadGateway || response.Body.String() != `{"error":"native-502"}` ||
		response.Header().Get("X-Native-Error") != "yes" || secondCalls.Load() != 0 {
		t.Fatalf("custom non-switching response = %d %q second=%d", response.Code, response.Body.String(), secondCalls.Load())
	}
}

func TestCustomMaxAttemptsIsGlobalAndReturnsSafe503(t *testing.T) {
	f := newFixture(t, 10)
	var firstCalls, secondCalls, thirdCalls atomic.Int32
	newFailure := func(calls *atomic.Int32) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, "private upstream response")
		}))
	}
	first := newFailure(&firstCalls)
	defer first.Close()
	second := newFailure(&secondCalls)
	defer second.Close()
	third := newFailure(&thirdCalls)
	defer third.Close()
	config := &domain.StrategyConfig{MaxAttempts: 2,
		RetryOn: []domain.RetryCondition{domain.RetryStatus5xx}}
	f.routeWithPolicy(t, domain.OrderFailover, config,
		draft("first", first.URL, domain.OpenAIChat), draft("second", second.URL, domain.OpenAIChat),
		draft("third", third.URL, domain.OpenAIChat))
	response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), "no_available_upstream") ||
		strings.Contains(response.Body.String(), "private upstream") || firstCalls.Load() != 1 || secondCalls.Load() != 1 || thirdCalls.Load() != 0 {
		t.Fatalf("max attempts response = %d %q calls=%d/%d/%d", response.Code, response.Body.String(), firstCalls.Load(), secondCalls.Load(), thirdCalls.Load())
	}
}

func TestCustomTransportSwitchCanBeDisabled(t *testing.T) {
	f := newFixture(t, 10)
	closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closedURL := closed.URL
	closed.Close()
	var secondCalls atomic.Int32
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { secondCalls.Add(1) }))
	defer second.Close()
	config := &domain.StrategyConfig{MaxAttempts: 2,
		RetryOn: []domain.RetryCondition{domain.RetryStatus5xx}}
	f.routeWithPolicy(t, domain.OrderFailover, config,
		draft("first", closedURL, domain.OpenAIChat), draft("second", second.URL, domain.OpenAIChat))
	response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if response.Code != http.StatusServiceUnavailable || secondCalls.Load() != 0 {
		t.Fatalf("disabled transport switch = %d %s second=%d", response.Code, response.Body.String(), secondCalls.Load())
	}
}

func TestCustomConfiguredStatusSwitchesToNextUpstream(t *testing.T) {
	f := newFixture(t, 10)
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, "private rate-limit response")
	}))
	defer first.Close()
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer second.Close()
	config := &domain.StrategyConfig{MaxAttempts: 2,
		RetryOn: []domain.RetryCondition{domain.RetryStatus429}}
	f.routeWithPolicy(t, domain.OrderFailover, config,
		draft("first", first.URL, domain.OpenAIChat), draft("second", second.URL, domain.OpenAIChat))
	response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if response.Code != http.StatusOK || response.Body.String() != nativeResponse(domain.OpenAIChat) {
		t.Fatalf("custom retry = %d %q", response.Code, response.Body.String())
	}
}

func TestTransportFailureFailsOverWithoutRequestCount(t *testing.T) {
	f := newFixture(t, 3)
	closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closedURL := closed.URL
	closed.Close()
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer second.Close()
	_, members := f.route(t, draft("first", closedURL, domain.OpenAIChat), draft("second", second.URL, domain.OpenAIChat))
	response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if response.Code != 200 {
		t.Fatalf("transport failover = %d %s", response.Code, response.Body.String())
	}
	states, _ := f.runtime.States(context.Background())
	if states[members[0].ID].ConsecutiveFailures != 1 || states[members[0].ID].Usage.RequestCount != 0 {
		t.Fatalf("transport runtime = %+v", states[members[0].ID])
	}
}

func TestSameProtocolRequiredAndNativeErrors(t *testing.T) {
	f := newFixture(t, 1)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer upstream.Close()
	downstream, _ := f.route(t, draft("anthropic", upstream.URL, domain.Anthropic))
	response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if response.Code != 503 || calls.Load() != 0 || !strings.Contains(response.Body.String(), "no_available_upstream") {
		t.Fatalf("cross-protocol = %d %s calls=%d", response.Code, response.Body.String(), calls.Load())
	}
	response = f.call(t, domain.Anthropic.Path(), `{"model":"missing"}`)
	if response.Code != 404 || !strings.Contains(response.Body.String(), `"type":"error"`) {
		t.Fatalf("missing downstream = %d %s", response.Code, response.Body.String())
	}
	response = f.call(t, domain.Anthropic.Path(), `{"model":`)
	if response.Code != 400 {
		t.Fatalf("malformed JSON = %d %s", response.Code, response.Body.String())
	}
	request := httptest.NewRequest(http.MethodPost, domain.Anthropic.Path(), strings.NewReader(`{"model":"public"}`))
	request.Header.Set("Authorization", "Bearer wrong")
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	if recorder.Code != 401 || strings.Contains(recorder.Body.String(), "gateway-secret") {
		t.Fatalf("auth = %d %s", recorder.Code, recorder.Body.String())
	}
	if _, err := f.store.UpdateDownstream(context.Background(), downstream.ID, downstream.Name, downstream.Note, false, downstream.PolicyID); err != nil {
		t.Fatal(err)
	}
	response = f.call(t, domain.Anthropic.Path(), `{"model":"public"}`)
	if response.Code != 403 {
		t.Fatalf("disabled downstream = %d %s", response.Code, response.Body.String())
	}
}

func TestAllRetryableCandidatesExhaustedReturnsSafe503(t *testing.T) {
	f := newFixture(t, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		_, _ = io.WriteString(w, "member-secret https://private.invalid/?api_key=secret")
	}))
	defer upstream.Close()
	f.route(t, draft("member", upstream.URL, domain.OpenAIChat))
	response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	for _, banned := range []string{"member-secret", "private.invalid", "api_key=secret"} {
		if strings.Contains(response.Body.String(), banned) {
			t.Fatalf("503 leaks %q: %s", banned, response.Body.String())
		}
	}
	if response.Code != 503 || !strings.Contains(response.Body.String(), "no_available_upstream") {
		t.Fatalf("exhausted = %d %s", response.Code, response.Body.String())
	}
}

func TestModelsListsEnabledPoliciesAndProtocolArrays(t *testing.T) {
	f := newFixture(t, 1)
	f.route(t, draft("chat", "https://unused.invalid", domain.OpenAIChat), draft("chat-two", "https://unused.invalid", domain.OpenAIChat))
	request := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	request.Header.Set("Authorization", "Bearer gateway-secret")
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	if recorder.Code != 200 || !strings.Contains(recorder.Body.String(), `"id":"public"`) || !strings.Contains(recorder.Body.String(), `"protocols":["chat_completions"]`) || strings.Contains(recorder.Body.String(), "unused.invalid") {
		t.Fatalf("models = %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestNoLegacyDispatchOrResultsRoutes(t *testing.T) {
	f := newFixture(t, 1)
	for _, path := range []string{"/v1/dispatch", "/v1/results"} {
		response := f.call(t, path, `{}`)
		if response.Code != 404 {
			t.Errorf("%s = %d, want 404", path, response.Code)
		}
	}
}

func TestCommittedInterruptedStreamNeverRetries(t *testing.T) {
	f := newFixture(t, 10)
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hijacker := w.(http.Hijacker)
		connection, _, err := hijacker.Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = fmt.Fprintf(connection, "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nTransfer-Encoding: chunked\r\n\r\nD\r\ndata: first\n\n\r\n")
		connection.Close()
	}))
	defer first.Close()
	var secondCalls atomic.Int32
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { secondCalls.Add(1) }))
	defer second.Close()
	_, members := f.route(t, draft("first", first.URL, domain.OpenAIChat), draft("second", second.URL, domain.OpenAIChat))
	if err := f.runtime.RecordFailure(context.Background(), members[0].ID, nil, false); err != nil {
		t.Fatal(err)
	}
	beforeStates, err := f.runtime.States(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	before := beforeStates[members[0].ID]
	response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public","stream":true}`)
	if response.Code != 200 || !strings.Contains(response.Body.String(), "data: first") || secondCalls.Load() != 0 {
		t.Fatalf("interrupted stream = %d %q second=%d", response.Code, response.Body.String(), secondCalls.Load())
	}
	// CONTRACTS 3.5 新口径：已提交后断流属于上游失败（RecordCommittedFailure），
	// 失败计数在原有基础上 +1，已消耗的响应请求数 +1，且不切换上游。
	states, _ := f.runtime.States(context.Background())
	if states[members[0].ID].ConsecutiveFailures != before.ConsecutiveFailures+1 || states[members[0].ID].Usage.RequestCount != before.Usage.RequestCount+1 {
		t.Fatalf("interrupted runtime = %+v, before=%+v", states[members[0].ID], before)
	}
}

func TestThreeProtocolsNativeStreamingUsage(t *testing.T) {
	for _, p := range domain.Protocols() {
		t.Run(string(p), func(t *testing.T) {
			f := newFixture(t, 3)
			streamBody := nativeStream(p)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				for _, chunk := range strings.SplitAfter(streamBody, "\n\n") {
					_, _ = io.WriteString(w, chunk)
					w.(http.Flusher).Flush()
				}
			}))
			defer upstream.Close()
			_, members := f.route(t, draft("member", upstream.URL, p))
			response := f.call(t, p.Path(), `{"model":"public","stream":true}`)
			want := streamBody
			if p == domain.OpenAIChat {
				// 客户端没要求 include_usage：网关代为向上游索取用量用于记账，
				// 但多出的 usage-only 帧对客户端隐藏，其余字节仍原样透传。
				want = "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}],\"usage\":null}\n\ndata: [DONE]\n\n"
			}
			if response.Code != 200 || !bytes.Equal(response.Body.Bytes(), []byte(want)) {
				t.Fatalf("stream = %d %q, want %q", response.Code, response.Body.String(), want)
			}
			states, _ := f.runtime.States(context.Background())
			if got := states[members[0].ID].Usage; got != expectedUsage(p) {
				t.Fatalf("stream usage = %+v, want %+v", got, expectedUsage(p))
			}
		})
	}
}

func nativeStream(protocol domain.Protocol) string {
	switch protocol {
	case domain.OpenAIChat:
		return "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}],\"usage\":null}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":5,\"prompt_tokens_details\":{\"cached_tokens\":2}}}\n\ndata: [DONE]\n\n"
	case domain.OpenAIResponses:
		return "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\nevent: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":12,\"output_tokens\":6,\"input_tokens_details\":{\"cached_tokens\":3}}}}\n\n"
	default:
		return "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":13,\"output_tokens\":1,\"cache_read_input_tokens\":4}}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"text\":\"hi\"}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":7}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	}
}

type logCapture struct{ entries []LogEntry }

func (c *logCapture) GatewayRequest(entry LogEntry) { c.entries = append(c.entries, entry) }

func TestUnknownModelCannotInjectSecretsIntoLogs(t *testing.T) {
	f := newFixture(t, 3)
	capture := &logCapture{}
	f.handler = (&Server{Store: f.store, Runtime: f.runtime, Client: proxy.NewClient(time.Second), Settings: f.settingsService, Logger: capture}).Handler()
	response := f.call(t, domain.OpenAIChat.Path(), `{"model":"gateway-secret admin-secret member-secret CLIENT-BODY"}`)
	if response.Code != 404 || len(capture.entries) != 1 {
		t.Fatalf("response/log entries = %d %+v", response.Code, capture.entries)
	}
	if capture.entries[0].Model != "" {
		t.Fatalf("unknown raw model reached log DTO: %+v", capture.entries[0])
	}
	if raw := fmt.Sprintf("%+v", capture.entries); strings.Contains(raw, "admin-secret") || strings.Contains(raw, "CLIENT-BODY") {
		t.Fatalf("log DTO contains attacker-controlled secret/body: %s", raw)
	}
}

func TestGatewayLogUsesPolicyDimension(t *testing.T) {
	f := newFixture(t, 3)
	capture := &logCapture{}
	f.handler = (&Server{Store: f.store, Runtime: f.runtime, Client: proxy.NewClient(time.Second), Settings: f.settingsService, Logger: capture}).Handler()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer upstream.Close()
	f.route(t, draft("member", upstream.URL, domain.OpenAIChat))
	response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if response.Code != http.StatusOK || len(capture.entries) != 1 {
		t.Fatalf("response/log entries = %d %+v", response.Code, capture.entries)
	}
	if capture.entries[0].PolicyID != mustRoutePolicyID(t, f.store, "public") || capture.entries[0].Model != "public" {
		t.Fatalf("log entry = %+v", capture.entries[0])
	}
}

func TestClientCancellationCancelsUpstreamAndDoesNotInventUsage(t *testing.T) {
	f := newFixture(t, 3)
	started := make(chan struct{})
	canceled := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
		close(canceled)
	}))
	defer upstream.Close()
	_, members := f.route(t, draft("member", upstream.URL, domain.OpenAIChat))
	gatewayServer := httptest.NewServer(f.handler)
	defer gatewayServer.Close()
	ctx, cancel := context.WithCancel(context.Background())
	request, _ := http.NewRequestWithContext(ctx, http.MethodPost, gatewayServer.URL+domain.OpenAIChat.Path(), strings.NewReader(`{"model":"public","stream":true}`))
	request.Header.Set("Authorization", "Bearer gateway-secret")
	response, err := gatewayServer.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	cancel()
	response.Body.Close()
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream did not observe cancellation")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		states, _ := f.runtime.States(context.Background())
		state := states[members[0].ID]
		if state.Usage.RequestCount == 1 {
			if state.Usage.InputTokens != 0 || state.Usage.OutputTokens != 0 || state.ConsecutiveFailures != 0 {
				t.Fatalf("cancellation invented state: %+v", state)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("cancelled response was not recorded: %+v", state)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
