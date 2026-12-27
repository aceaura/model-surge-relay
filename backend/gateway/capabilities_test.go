package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/proxy"
)

func TestServeChatReturnsCleanEffectiveEffortValue(t *testing.T) {
	f := newFixture(t, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
	}))
	defer server.Close()
	input := draft("effort-meta", server.URL, domain.OpenAIChat)
	input.Capabilities.Reasoning = domain.ReasoningCapabilities{Support: domain.TriSupported, LevelsKnown: true, Levels: []string{"low"}}
	input.EffortEnabled = true
	input.EffortIn = "openai_chat"
	input.EffortFormat = "openai_chat"
	input.Efforts = []domain.EffortEntry{{Name: "low", Value: "low"}}
	_, _ = f.routeWithPolicy(t, domain.OrderFailover, nil, input)

	gw := &Server{Store: f.store, Runtime: f.runtime, Client: proxy.NewClient(2 * time.Second), Settings: f.settingsService}
	status, body, _, err := gw.ServeChat(context.Background(), domain.OpenAIChat, []byte(`{"model":"public","reasoning_name":"low","messages":[{"role":"user","content":"hi"}]}`))
	if err != nil || status != 200 {
		t.Fatalf("ServeChat = %d %v %s", status, err, body)
	}
	var parsed map[string]any
	if json.Unmarshal(body, &parsed) != nil || parsed["effective_effort"] != "low" {
		t.Fatalf("effective_effort should be clean value low: %s", body)
	}
}

func TestCapabilityPreflightReturnsProtocolErrorsBeforeOffset(t *testing.T) {
	f := newFixture(t, 3)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer server.Close()
	input := draft("text-only", server.URL, domain.OpenAIChat)
	input.Capabilities.Vision = domain.TriUnsupported
	input.Capabilities.Reasoning.Support = domain.TriSupported
	_, _ = f.routeWithPolicy(t, domain.OrderRoundRobin, nil, input)

	before, err := f.store.CurrentOffset(context.Background(), policyIDForPublic(t, f), domain.OpenAIChat)
	if err != nil {
		t.Fatal(err)
	}
	response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://img.invalid/a.png"}}]}]}`)
	if response.Code != http.StatusBadRequest || calls.Load() != 0 {
		t.Fatalf("preflight response/calls = %d/%d, body=%s", response.Code, calls.Load(), response.Body.String())
	}
	var body struct {
		Error map[string]any `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body.Error["code"] != "capability_unsupported" || body.Error["param"] != "content" {
		t.Fatalf("OpenAI error shape = %+v, err=%v", body, err)
	}
	after, err := f.store.CurrentOffset(context.Background(), policyIDForPublic(t, f), domain.OpenAIChat)
	if err != nil || after != before {
		t.Fatalf("offset moved on rejected request: before=%d after=%d err=%v", before, after, err)
	}

	f2 := newFixture(t, 3)
	anthropicServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	defer anthropicServer.Close()
	anthropicInput := draft("text-claude", anthropicServer.URL, domain.Anthropic)
	anthropicInput.Capabilities.Vision = domain.TriUnsupported
	_, _ = f2.routeWithPolicy(t, domain.OrderFailover, nil, anthropicInput)
	anthropicResponse := f2.call(t, domain.Anthropic.Path(), `{"model":"public","max_tokens":32,"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AAAA"}}]}]}`)
	var anthropicBody struct {
		Error map[string]any `json:"error"`
	}
	if anthropicResponse.Code != http.StatusBadRequest || json.Unmarshal(anthropicResponse.Body.Bytes(), &anthropicBody) != nil ||
		anthropicBody.Error["type"] != "invalid_request_error" || anthropicBody.Error["code"] != "capability_unsupported" || anthropicBody.Error["param"] != "content" {
		t.Fatalf("Anthropic error = %d %s", anthropicResponse.Code, anthropicResponse.Body.String())
	}
}

func TestMixedPoolRoutesAndRetriesOnlyCompatibleUpstreams(t *testing.T) {
	f := newFixture(t, 3)
	bodiesA, bodiesB, bodiesC := new(atomic.Int32), new(atomic.Int32), new(atomic.Int32)
	lastA := new(atomic.Value)
	lastA.Store("")
	makeServer := func(counter *atomic.Int32, status int, capture *atomic.Value) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			if capture != nil {
				capture.Store(string(raw))
			}
			counter.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`)
		}))
	}
	serverA := makeServer(bodiesA, 200, lastA)
	defer serverA.Close()
	serverB := makeServer(bodiesB, 200, nil)
	defer serverB.Close()
	serverC := makeServer(bodiesC, 200, nil)
	defer serverC.Close()

	inputA := draft("A", serverA.URL, domain.OpenAIChat)
	inputA.Capabilities.Vision = domain.TriSupported
	inputA.Capabilities.Reasoning = domain.ReasoningCapabilities{Support: domain.TriSupported, LevelsKnown: true, Levels: []string{"low", "high"}, SupportsOff: domain.TriSupported, SupportsBudget: domain.TriSupported}
	inputA.EffortEnabled = true
	inputA.EffortIn = "openai_chat"
	inputA.EffortFormat = "openai_chat"
	inputA.Efforts = []domain.EffortEntry{{Name: "low", Value: "medium"}, {Name: "high", Value: "high"}}

	inputB := draft("B", serverB.URL, domain.OpenAIChat)
	inputB.Capabilities.Vision = domain.TriUnsupported
	inputB.Capabilities.Reasoning = inputA.Capabilities.Reasoning
	inputB.EffortEnabled = true
	inputB.EffortIn = "openai_chat"
	inputB.EffortFormat = "openai_chat"
	inputB.Efforts = []domain.EffortEntry{{Name: "low", Value: "low"}}

	inputC := draft("C", serverC.URL, domain.OpenAIChat)
	inputC.Capabilities = inputA.Capabilities
	inputC.EffortEnabled = true
	inputC.EffortIn = "openai_chat"
	inputC.EffortFormat = "openai_chat"
	inputC.Efforts = []domain.EffortEntry{{Name: "medium", Value: "medium"}}

	_, _ = f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{MaxAttempts: 3, RetryOn: []domain.RetryCondition{domain.RetryStatus429}}, inputA, inputB, inputC)

	lowResponse := f.call(t, domain.OpenAIChat.Path(), `{"model":"public","reasoning_name":"low","messages":[{"role":"user","content":"map"}]}`)
	if lowResponse.Code != http.StatusOK || !strings.Contains(lastA.Load().(string), `"reasoning_effort":"medium"`) {
		t.Fatalf("explicit mapping result = %d %s", lowResponse.Code, lastA.Load())
	}
	if bodiesB.Load() != 0 {
		t.Fatalf("unselected B received requests: %d", bodiesB.Load())
	}

	imageLow := f.call(t, domain.OpenAIChat.Path(), `{"model":"public","reasoning_name":"low","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA"}}]}]}`)
	if imageLow.Code != http.StatusOK {
		t.Fatalf("image+low should succeed via A: %d %s", imageLow.Code, imageLow.Body.String())
	}

	imageMedium := f.call(t, domain.OpenAIChat.Path(), `{"model":"public","reasoning_name":"medium","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://img.invalid/a.png"}}]}]}`)
	if imageMedium.Code != http.StatusOK || bodiesC.Load() != 1 {
		t.Fatalf("image+medium should only use C: code=%d callsC=%d body=%s", imageMedium.Code, bodiesC.Load(), imageMedium.Body.String())
	}
	impossible := f.call(t, domain.OpenAIChat.Path(), `{"model":"public","reasoning_name":"xhigh","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://img.invalid/a.png"}}]}]}`)
	if impossible.Code != http.StatusBadRequest || bodiesB.Load() != 0 {
		t.Fatalf("impossible pair called incompatible upstreams: %d callsB=%d", impossible.Code, bodiesB.Load())
	}

	retryFixture := newFixture(t, 3)
	serverFailC := makeServer(new(atomic.Int32), 429, nil)
	defer serverFailC.Close()
	var retryCalls atomic.Int32
	serverOKC := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), `"reasoning_name"`) {
			t.Errorf("reasoning_name leaked: %s", raw)
		}
		retryCalls.Add(1)
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"retried"}}]}`)
	}))
	defer serverOKC.Close()
	fFail := inputC
	fFail.Name = "fail-c"
	fFail.BaseURL = serverFailC.URL
	okC := inputC
	okC.Name = "ok-c"
	okC.BaseURL = serverOKC.URL
	_, _ = retryFixture.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{MaxAttempts: 3, RetryOn: []domain.RetryCondition{domain.RetryStatus429}}, fFail, inputB, okC)
	retryResponse := retryFixture.call(t, domain.OpenAIChat.Path(), `{"model":"public","reasoning_name":"medium","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://img.invalid/a.png"}}]}]}`)
	if retryResponse.Code != http.StatusOK || retryCalls.Load() != 1 {
		t.Fatalf("compatible retry failed: code=%d calls=%d body=%s", retryResponse.Code, retryCalls.Load(), retryResponse.Body.String())
	}
}

func TestCapabilityBypassDoesNotOverwriteStickyPin(t *testing.T) {
	f := newFixture(t, 3)
	serverA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"A"}}]}`)
	}))
	defer serverA.Close()
	serverB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"B"}}]}`)
	}))
	defer serverB.Close()
	inA := draft("pinA", serverA.URL, domain.OpenAIChat)
	inA.Capabilities.Vision = domain.TriSupported
	inA.Efforts = []domain.EffortEntry{{Name: "low", Value: "low"}}
	inA.EffortFormat = "openai_chat"
	inA.Capabilities.Reasoning = domain.ReasoningCapabilities{Support: domain.TriSupported, LevelsKnown: true, Levels: []string{"low"}}
	inB := draft("pinB", serverB.URL, domain.OpenAIChat)
	inB.Capabilities.Vision = domain.TriUnsupported
	inB.Efforts = []domain.EffortEntry{{Name: "low", Value: "low"}}
	inB.EffortFormat = "openai_chat"
	inB.Capabilities.Reasoning = inA.Capabilities.Reasoning
	_, upstreams := f.routeWithPolicy(t, domain.OrderStickyFailover, nil, inA, inB)
	policyID := policyIDForPublic(t, f)
	if err := f.store.PinActiveUpstream(context.Background(), policyID, domain.OpenAIChat, upstreams[1].ID); err != nil {
		t.Fatal(err)
	}
	response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public","reasoning_name":"low","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://img.invalid/a.png"}}]}]}`)
	if response.Code != http.StatusOK {
		t.Fatalf("pin bypass request failed: %d %s", response.Code, response.Body.String())
	}
	pin, err := f.store.ActiveUpstream(context.Background(), policyID, domain.OpenAIChat)
	if err != nil || pin != upstreams[1].ID {
		t.Fatalf("persistent pin overwritten by capability bypass: pin=%s err=%v want=%s", pin, err, upstreams[1].ID)
	}
}

func TestLocalPlanWriteErrorReturns500WithoutCooldown(t *testing.T) {
	f := newFixture(t, 1)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer server.Close()
	_, upstreams := f.route(t, draft("local-bad", server.URL, domain.OpenAIChat))
	if _, err := f.store.Pool().Exec(context.Background(), `UPDATE upstreams SET strip = '["bad..path"]'::jsonb WHERE id = $1`, upstreams[0].ID); err != nil {
		t.Fatal(err)
	}
	response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public","messages":[{"role":"user","content":"hi"}]}`)
	if response.Code != http.StatusInternalServerError || calls.Load() != 0 {
		t.Fatalf("local error response/calls = %d/%d body=%s", response.Code, calls.Load(), response.Body.String())
	}
	states, err := f.runtime.States(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if state := states[upstreams[0].ID]; state.ConsecutiveFailures != 0 || state.CoolingUntil != nil {
		t.Fatalf("local error penalized upstream runtime: %+v", state)
	}
}

func policyIDForPublic(t *testing.T, f *fixture) string {
	t.Helper()
	route, err := f.store.Route(context.Background(), "public")
	if err != nil {
		t.Fatal(err)
	}
	return route.Policy.Policy.ID
}
