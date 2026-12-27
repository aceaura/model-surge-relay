package adminapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/runtime"
	"github.com/aceaura/model-surge-relay/backend/selection"
	"github.com/aceaura/model-surge-relay/backend/store"
	"github.com/aceaura/model-surge-relay/backend/trace"
)

type fixture struct {
	store   *store.Store
	runtime *runtime.Manager
	handler http.Handler
}

type dryResponse struct {
	PolicyID         string                           `json:"policy_id"`
	PolicyName       string                           `json:"policy_name"`
	Mode             domain.SelectionOrder            `json:"mode"`
	EffectiveOrder   domain.SelectionOrder            `json:"effective_order"`
	MaxAttempts      int                              `json:"max_attempts"`
	Offset           int64                            `json:"offset"`
	Seed             int64                            `json:"seed"`
	MatchedRule      string                           `json:"matched_rule"`
	SessionKeyFound  bool                             `json:"session_key_found"`
	ActiveUpstreamID string                           `json:"active_upstream_id"`
	Scores           map[string]selection.Explanation `json:"scores"`
	Fallback         *selection.FallbackInfo          `json:"fallback"`
	Trace            trace.Trace                      `json:"trace"`
	Candidates       []struct {
		ID          string          `json:"id"`
		Name        string          `json:"name"`
		NativeModel string          `json:"native_model"`
		Protocol    domain.Protocol `json:"protocol"`
		Position    int             `json:"position"`
		Active      bool            `json:"active"`
		Weight      int             `json:"weight"`
		Inflight    int64           `json:"inflight"`
		PolicyID    string          `json:"policy_id"`
		PolicyName  string          `json:"policy_name"`
	} `json:"candidates"`
	Excluded []struct {
		UpstreamID string `json:"upstream_id"`
		Name       string `json:"name"`
		PolicyID   string `json:"policy_id"`
		PolicyName string `json:"policy_name"`
		Reason     string `json:"reason"`
	} `json:"excluded"`
}

func newTestStore(t *testing.T) *store.Store {
	t.Helper()
	st := testenv.Open(t)
	if _, err := st.Pool().Exec(context.Background(), `TRUNCATE policy_revisions, upstream_runtime, policy_cursors, policy_upstreams, downstreams, upstreams, policies CASCADE`); err != nil {
		t.Fatalf("truncate policy test tables: %v", err)
	}
	return st
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st := newTestStore(t)
	states := runtime.New(st, 1, time.Minute)
	return &fixture{store: st, runtime: states, handler: (&Server{Store: st, Runtime: states, AdminKey: "admin-secret"}).Handler()}
}

func (f *fixture) request(t *testing.T, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	request := httptest.NewRequest(method, path, reader)
	request.Header.Set("Authorization", "Bearer admin-secret")
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	return recorder
}

func decodeBody[T any](t *testing.T, recorder *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(recorder.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %s: %v", recorder.Body.String(), err)
	}
	return out
}

func upstreamDraft(name string, protocol domain.Protocol) domain.UpstreamInput {
	return domain.UpstreamInput{Name: name, Protocol: protocol, BaseURL: "https://upstream.invalid/prefix", APIKey: stringKey("test-upstream-secret"), NativeModel: "native-" + name, Headers: map[string]string{}, Enabled: true}
}

func stringKey(value string) *string { return &value }

func policyInput(name string, mode domain.SelectionOrder, upstreams ...domain.Upstream) domain.PolicyInput {
	bindings := make([]domain.PolicyUpstreamBindingInput, 0, len(upstreams))
	for _, upstream := range upstreams {
		bindings = append(bindings, domain.PolicyUpstreamBindingInput{UpstreamID: upstream.ID, Enabled: true})
	}
	return domain.PolicyInput{Name: name, Note: "note", Enabled: true, Mode: mode, Upstreams: bindings}
}

func createPolicy(t *testing.T, f *fixture, input domain.PolicyInput) domain.PolicyDetailRead {
	t.Helper()
	response := f.request(t, http.MethodPost, "/admin/policies", input)
	if response.Code != http.StatusCreated {
		t.Fatalf("create policy = %d %s", response.Code, response.Body.String())
	}
	return decodeBody[domain.PolicyDetailRead](t, response)
}

func createDownstream(t *testing.T, f *fixture, name, policyID string) domain.Downstream {
	t.Helper()
	response := f.request(t, http.MethodPost, "/admin/downstreams", downstreamBody{Name: name, Enabled: true, PolicyID: policyID})
	if response.Code != http.StatusCreated {
		t.Fatalf("create downstream = %d %s", response.Code, response.Body.String())
	}
	return decodeBody[domain.Downstream](t, response)
}

func TestPolicyAndDownstreamCRUDContractsAndAuthentication(t *testing.T) {
	f := newFixture(t)
	if got := f.request(t, http.MethodGet, "/admin/policies", nil); got.Code != 200 || got.Body.String() != "{\"policies\":[]}\n" {
		t.Fatalf("empty policies = %d %s", got.Code, got.Body.String())
	}
	unauthorized := httptest.NewRequest(http.MethodGet, "/admin/policies", nil)
	unauthorized.Header.Set("Authorization", "Bearer wrong")
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, unauthorized)
	if recorder.Code != 401 || !strings.Contains(recorder.Body.String(), `"retryable":false`) {
		t.Fatalf("unauthorized = %d %s", recorder.Code, recorder.Body.String())
	}

	upstream, err := f.store.CreateUpstream(context.Background(), upstreamDraft("member", domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}
	policy := createPolicy(t, f, policyInput("主策略", domain.OrderFailover, upstream))
	if len(policy.Upstreams) != 1 || policy.Upstreams[0].Position != 0 || policy.Upstreams[0].Upstream.NativeModel != "native-member" {
		t.Fatalf("policy detail = %+v", policy)
	}
	created := f.request(t, http.MethodPost, "/admin/downstreams", downstreamBody{Name: "public.model", Note: "note", Enabled: true, PolicyID: policy.ID})
	if created.Code != 201 {
		t.Fatalf("create downstream = %d %s", created.Code, created.Body.String())
	}
	var read struct {
		domain.Downstream
		Policy downstreamPolicySummary `json:"policy"`
	}
	read = decodeBody[struct {
		domain.Downstream
		Policy downstreamPolicySummary `json:"policy"`
	}](t, created)
	if read.PolicyID != policy.ID || read.Policy.Name != policy.Name || read.Policy.Mode != domain.OrderFailover || read.Policy.UpstreamCount != 1 {
		t.Fatalf("downstream read = %+v", read)
	}
	if got := f.request(t, http.MethodPost, "/admin/downstreams", downstreamBody{Name: "bad name", Enabled: true, PolicyID: policy.ID}); got.Code != 400 {
		t.Fatalf("invalid public name = %d %s", got.Code, got.Body.String())
	}
	if got := f.request(t, http.MethodPost, "/admin/downstreams", downstreamBody{Name: "missing-policy", Enabled: true}); got.Code != 400 || !strings.Contains(got.Body.String(), "policy_id") {
		t.Fatalf("missing policy_id = %d %s", got.Code, got.Body.String())
	}
	if got := f.request(t, http.MethodPost, "/admin/downstreams", downstreamBody{Name: "unknown-policy", Enabled: true, PolicyID: "unknown"}); got.Code != 400 || !strings.Contains(got.Body.String(), "policy_id") {
		t.Fatalf("unknown policy_id = %d %s", got.Code, got.Body.String())
	}

	input := policyInput("主策略-更新", domain.OrderRoundRobin, upstream)
	updated := f.request(t, http.MethodPut, "/admin/policies/"+policy.ID, input)
	if updated.Code != 200 || decodeBody[domain.PolicyDetailRead](t, updated).Mode != domain.OrderRoundRobin {
		t.Fatalf("update policy = %d %s", updated.Code, updated.Body.String())
	}
	downstreamUpdate := downstreamBody{Name: read.Name, Note: read.Note, Enabled: false, PolicyID: policy.ID}
	if got := f.request(t, http.MethodPut, "/admin/downstreams/"+read.ID, downstreamUpdate); got.Code != 200 || decodeBody[domain.Downstream](t, got).Enabled {
		t.Fatalf("update downstream = %d %s", got.Code, got.Body.String())
	}
	list := f.request(t, http.MethodGet, "/admin/downstreams", nil)
	if list.Code != 200 || !strings.Contains(list.Body.String(), `"policy":{"name":"主策略-更新","mode":"round_robin","upstream_count":1}`) {
		t.Fatalf("downstream list = %d %s", list.Code, list.Body.String())
	}
	for _, path := range []string{"/admin/downstreams/" + read.ID, "/admin/policies/" + policy.ID} {
		if got := f.request(t, http.MethodDelete, path, nil); got.Code != 204 {
			t.Fatalf("delete %s = %d %s", path, got.Code, got.Body.String())
		}
	}
}

func TestUpstreamContractKeyReplacementParamsAndNoSecret(t *testing.T) {
	f := newFixture(t)
	secret := "upstream-super-secret"
	first := upstreamDraft("first", domain.OpenAIChat)
	first.APIKey = stringKey(secret)
	first.Logo = domain.Logo{Kind: domain.LogoCustom, Data: base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nadmin")), MIME: "image/png"}
	first.Defaults = map[string]any{"temperature": json.Number("0.2")}
	first.Overrides = map[string]any{"top_p": json.Number("0.8")}
	first.Efforts = []domain.EffortEntry{{Name: "low", Value: "medium"}}
	first.EffortFormat = "openai_responses"
	first.EffortIn = "openai_chat"
	first.EffortOff = "between_tools"
	first.EffortBudgets = map[string]int{"medium": 5000}
	first.EffortEnabled = true
	first.Strip = []string{"metadata.remove"}
	created := f.request(t, http.MethodPost, "/admin/upstreams", first)
	if created.Code != 201 || strings.Contains(created.Body.String(), secret) || strings.Contains(created.Body.String(), `"api_key":`) || strings.Contains(created.Body.String(), `"group_id"`) {
		t.Fatalf("create upstream = %d %s", created.Code, created.Body.String())
	}
	read := decodeBody[domain.UpstreamRead](t, created)
	if !read.APIKeyConfigured || read.Logo != first.Logo || read.Defaults["temperature"] != 0.2 || read.Overrides["top_p"] != 0.8 || len(read.Strip) != 1 ||
		!reflect.DeepEqual(read.Efforts, first.Efforts) || read.EffortFormat != first.EffortFormat || read.EffortIn != first.EffortIn ||
		read.EffortOff != first.EffortOff || !reflect.DeepEqual(read.EffortBudgets, first.EffortBudgets) || !read.EffortEnabled {
		t.Fatalf("upstream read = %+v", read)
	}
	first.APIKey = stringKey("replacement-secret")
	first.Logo = domain.Logo{Kind: domain.LogoBuiltin, Vendor: "kimi"}
	updated := f.request(t, http.MethodPut, "/admin/upstreams/"+read.ID, first)
	updatedRead := decodeBody[domain.UpstreamRead](t, updated)
	if updated.Code != 200 || updatedRead.Logo != first.Logo || !reflect.DeepEqual(updatedRead.Efforts, first.Efforts) ||
		updatedRead.EffortFormat != first.EffortFormat || updatedRead.EffortIn != first.EffortIn || updatedRead.EffortOff != first.EffortOff ||
		!reflect.DeepEqual(updatedRead.EffortBudgets, first.EffortBudgets) || !updatedRead.EffortEnabled ||
		strings.Contains(updated.Body.String(), secret) || strings.Contains(updated.Body.String(), "replacement-secret") {
		t.Fatalf("update = %d %s", updated.Code, updated.Body.String())
	}
	stored, err := f.store.GetUpstream(context.Background(), read.ID)
	if err != nil || stored.APIKey != "replacement-secret" || stored.Logo != first.Logo {
		t.Fatalf("complete update did not replace key: %q, %v", stored.APIKey, err)
	}
	bad := upstreamDraft("bad", domain.OpenAIChat)
	bad.Headers = map[string]string{"X-API-KEY": "override"}
	if got := f.request(t, http.MethodPost, "/admin/upstreams", bad); got.Code != 400 || !strings.Contains(got.Body.String(), "headers") {
		t.Fatalf("protected headers = %d %s", got.Code, got.Body.String())
	}
	bad = upstreamDraft("bad-strip", domain.OpenAIChat)
	bad.Strip = []string{"metadata..remove"}
	if got := f.request(t, http.MethodPost, "/admin/upstreams", bad); got.Code != 400 || !strings.Contains(got.Body.String(), "strip") {
		t.Fatalf("invalid strip = %d %s", got.Code, got.Body.String())
	}
	if got := f.request(t, http.MethodDelete, "/admin/upstreams/"+read.ID, nil); got.Code != 204 {
		t.Fatalf("delete = %d %s", got.Code, got.Body.String())
	}
}

func TestUpstreamAPIKeyRequiredForCreateAndCompleteUpdate(t *testing.T) {
	f := newFixture(t)
	created, err := f.store.CreateUpstream(context.Background(), upstreamDraft("existing", domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		value  string
		mutate func(*domain.UpstreamInput)
	}{
		{"missing nil", "", func(input *domain.UpstreamInput) { input.APIKey = nil }},
		{"explicit empty", "", func(input *domain.UpstreamInput) { input.APIKey = stringKey("") }},
		{"whitespace", " \t\r\n ", func(input *domain.UpstreamInput) { input.APIKey = stringKey(" \t\r\n ") }},
	}
	for _, operation := range []string{"create", "update"} {
		for _, test := range tests {
			t.Run(operation+"/"+test.name, func(t *testing.T) {
				input := upstreamDraft("required-key", domain.OpenAIChat)
				test.mutate(&input)
				method, path := http.MethodPost, "/admin/upstreams"
				if operation == "update" {
					method, path = http.MethodPut, "/admin/upstreams/"+created.ID
				}
				response := f.request(t, method, path, input)
				body := decodeBody[struct {
					Error struct {
						Code    string `json:"code"`
						Message string `json:"message"`
						Field   string `json:"field"`
					} `json:"error"`
				}](t, response)
				if response.Code != http.StatusBadRequest || body.Error.Code != "invalid_request" || body.Error.Field != "api_key" ||
					body.Error.Message != "api_key is required" || (test.value != "" && strings.Contains(response.Body.String(), test.value)) {
					t.Fatalf("required API key response = %d %s", response.Code, response.Body.String())
				}
			})
		}
	}
	stored, err := f.store.GetUpstream(context.Background(), created.ID)
	if err != nil || stored.APIKey != "test-upstream-secret" {
		t.Fatalf("rejected complete update changed key: %q, %v", stored.APIKey, err)
	}
}

func TestUpstreamLogoLegacyDefaultAndValidationErrors(t *testing.T) {
	f := newFixture(t)
	legacy := map[string]any{
		"name": "legacy-default", "protocol": domain.OpenAIChat, "base_url": "https://upstream.invalid",
		"api_key": "legacy-logo-secret", "native_model": "native", "headers": map[string]string{}, "enabled": true,
	}
	created := f.request(t, http.MethodPost, "/admin/upstreams", legacy)
	read := decodeBody[domain.UpstreamRead](t, created)
	if created.Code != http.StatusCreated || read.Logo != (domain.Logo{Kind: domain.LogoDefault}) ||
		read.Efforts == nil || len(read.Efforts) != 0 || read.EffortBudgets == nil || len(read.EffortBudgets) != 0 || read.EffortEnabled ||
		!strings.Contains(created.Body.String(), `"efforts":[]`) || !strings.Contains(created.Body.String(), `"effort_budgets":{}`) ||
		strings.Contains(created.Body.String(), "legacy-logo-secret") || strings.Contains(created.Body.String(), `"api_key":`) {
		t.Fatalf("legacy logo create = %d %+v", created.Code, read)
	}

	tooLarge := make([]byte, 256<<10+1)
	copy(tooLarge, []byte("\x89PNG\r\n\x1a\n"))
	tests := []struct {
		name string
		logo domain.Logo
	}{
		{"base64", domain.Logo{Kind: domain.LogoCustom, Data: "invalid-base64-secret!", MIME: "image/png"}},
		{"mime", domain.Logo{Kind: domain.LogoCustom, Data: base64.StdEncoding.EncodeToString([]byte("GIF89a-secret")), MIME: "image/gif"}},
		{"magic", domain.Logo{Kind: domain.LogoCustom, Data: base64.StdEncoding.EncodeToString([]byte("wrong-magic-secret")), MIME: "image/png"}},
		{"size", domain.Logo{Kind: domain.LogoCustom, Data: base64.StdEncoding.EncodeToString(tooLarge), MIME: "image/png"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input := upstreamDraft("invalid-logo-"+test.name, domain.OpenAIChat)
			input.Logo = test.logo
			response := f.request(t, http.MethodPost, "/admin/upstreams", input)
			body := decodeBody[struct {
				Error struct {
					Code  string `json:"code"`
					Field string `json:"field"`
				} `json:"error"`
			}](t, response)
			if response.Code != http.StatusBadRequest || body.Error.Code != "invalid_request" || body.Error.Field != "logo" ||
				strings.Contains(response.Body.String(), test.logo.Data) {
				t.Fatalf("invalid logo response = %d %+v", response.Code, body.Error)
			}
		})
	}
}

func TestSetUpstreamEnabledContractNeedsNoAPIKey(t *testing.T) {
	f := newFixture(t)
	input := upstreamDraft("toggle", domain.OpenAIChat)
	input.Logo = domain.Logo{Kind: domain.LogoBuiltin, Vendor: "bailian"}
	input.Efforts = []domain.EffortEntry{{Name: "low", Value: "medium"}}
	input.EffortFormat = "openai_chat"
	input.EffortBudgets = map[string]int{"medium": 5000}
	input.EffortEnabled = true
	created, err := f.store.CreateUpstream(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{false, true} {
		response := f.request(t, http.MethodPatch, "/admin/upstreams/"+created.ID+"/enabled", map[string]any{"enabled": enabled})
		read := decodeBody[domain.UpstreamRead](t, response)
		if response.Code != http.StatusOK || read.Enabled != enabled || !read.APIKeyConfigured || read.Logo != input.Logo ||
			!reflect.DeepEqual(read.Efforts, input.Efforts) || read.EffortFormat != input.EffortFormat ||
			!reflect.DeepEqual(read.EffortBudgets, input.EffortBudgets) || !read.EffortEnabled ||
			strings.Contains(response.Body.String(), "test-upstream-secret") || strings.Contains(response.Body.String(), `"api_key":`) {
			t.Fatalf("set enabled=%v = %d %s", enabled, response.Code, response.Body.String())
		}
		stored, err := f.store.GetUpstream(context.Background(), created.ID)
		if err != nil || stored.Enabled != enabled || stored.APIKey != "test-upstream-secret" || stored.Logo != input.Logo ||
			!reflect.DeepEqual(stored.Efforts, input.Efforts) || stored.EffortFormat != input.EffortFormat ||
			!reflect.DeepEqual(stored.EffortBudgets, input.EffortBudgets) || !stored.EffortEnabled {
			t.Fatalf("stored toggle = %+v, %v", stored, err)
		}
	}
	response := f.request(t, http.MethodPatch, "/admin/upstreams/"+created.ID+"/enabled", map[string]any{
		"enabled": false, "api_key": "client-supplied-secret",
	})
	if response.Code != http.StatusBadRequest || strings.Contains(response.Body.String(), "client-supplied-secret") {
		t.Fatalf("enabled endpoint accepted extra API key = %d %s", response.Code, response.Body.String())
	}
	stored, err := f.store.GetUpstream(context.Background(), created.ID)
	if err != nil || !stored.Enabled || stored.APIKey != "test-upstream-secret" || stored.Logo != input.Logo {
		t.Fatalf("rejected enabled request changed upstream: %+v, %v", stored, err)
	}
	response = f.request(t, http.MethodPatch, "/admin/upstreams/missing/enabled", map[string]any{"enabled": false})
	if response.Code != http.StatusNotFound {
		t.Fatalf("missing enabled upstream = %d %s", response.Code, response.Body.String())
	}
}

func TestPolicyAggregateValidationAndListSummary(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	one, _ := f.store.CreateUpstream(ctx, upstreamDraft("one", domain.OpenAIChat))
	two, _ := f.store.CreateUpstream(ctx, upstreamDraft("two", domain.OpenAIChat))
	input := policyInput("configured", domain.OrderRoundRobin, two, one)
	input.Config = &domain.StrategyConfig{MaxAttempts: 2,
		RetryOn: []domain.RetryCondition{domain.RetryTransport, domain.RetryStatus5xx}}
	policy := createPolicy(t, f, input)
	createDownstream(t, f, "public", policy.ID)

	list := f.request(t, http.MethodGet, "/admin/policies", nil)
	var body struct {
		Policies []domain.PolicySummary `json:"policies"`
	}
	body = decodeBody[struct {
		Policies []domain.PolicySummary `json:"policies"`
	}](t, list)
	if list.Code != 200 || len(body.Policies) != 1 || body.Policies[0].UpstreamCount != 2 || body.Policies[0].DownstreamCount != 1 || body.Policies[0].Mode != domain.OrderRoundRobin {
		t.Fatalf("policy summary = %d %s %+v", list.Code, list.Body.String(), body.Policies)
	}
	duplicate := policyInput("duplicate", domain.OrderFailover, one, one)
	if got := f.request(t, http.MethodPost, "/admin/policies", duplicate); got.Code != 400 || !strings.Contains(got.Body.String(), "upstreams[1].upstream_id") {
		t.Fatalf("duplicate member = %d %s", got.Code, got.Body.String())
	}
	empty := policyInput("empty", domain.OrderFailover)
	if got := f.request(t, http.MethodPost, "/admin/policies", empty); got.Code != 400 || !strings.Contains(got.Body.String(), `"field":"upstreams"`) {
		t.Fatalf("empty enabled policy = %d %s", got.Code, got.Body.String())
	}
	configured := policyInput("fixed-config", domain.OrderFailover, one)
	configured.Config = input.Config
	created := createPolicy(t, f, configured)
	if created.Mode != domain.OrderFailover || !reflect.DeepEqual(created.Config, input.Config) {
		t.Fatalf("fixed mode did not retain shared config: %+v", created)
	}
	legacyConfig := map[string]any{
		"name": "legacy-field", "enabled": true, "mode": "failover",
		"custom":    map[string]any{"order": "failover", "max_attempts": 1, "retry_on": []string{}},
		"upstreams": []any{map[string]any{"upstream_id": one.ID, "enabled": true, "weight": 1}},
	}
	if got := f.request(t, http.MethodPost, "/admin/policies", legacyConfig); got.Code != 400 {
		t.Fatalf("public custom field was accepted = %d %s", got.Code, got.Body.String())
	}
	legacyMode := policyInput("legacy-mode", domain.SelectionOrder("custom"), one)
	if got := f.request(t, http.MethodPost, "/admin/policies", legacyMode); got.Code != 400 || !strings.Contains(got.Body.String(), `"field":"mode"`) {
		t.Fatalf("legacy custom mode = %d %s", got.Code, got.Body.String())
	}
	legacyOrder := map[string]any{
		"name": "legacy-order", "enabled": true, "mode": "failover",
		"config":    map[string]any{"order": "random", "max_attempts": 1, "retry_on": []string{}},
		"upstreams": []any{map[string]any{"upstream_id": one.ID, "enabled": true, "weight": 1}},
	}
	if got := f.request(t, http.MethodPost, "/admin/policies", legacyOrder); got.Code != 400 {
		t.Fatalf("nested legacy order was accepted = %d %s", got.Code, got.Body.String())
	}
}

func TestPolicyDeleteConflictListsReferencingDownstreams(t *testing.T) {
	f := newFixture(t)
	upstream, _ := f.store.CreateUpstream(context.Background(), upstreamDraft("one", domain.OpenAIChat))
	policyDraft := policyInput("shared", domain.OrderRandom, upstream)
	policyDraft.Config = &domain.StrategyConfig{MaxAttempts: 1, RetryOn: []domain.RetryCondition{}}
	policy := createPolicy(t, f, policyDraft)
	one := createDownstream(t, f, "public-one", policy.ID)
	two := createDownstream(t, f, "public-two", policy.ID)

	response := f.request(t, http.MethodDelete, "/admin/policies/"+policy.ID, nil)
	if response.Code != http.StatusConflict {
		t.Fatalf("delete referenced policy = %d %s", response.Code, response.Body.String())
	}
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Details struct {
				Downstreams []downstreamReference `json:"downstreams"`
			} `json:"details"`
		} `json:"error"`
	}
	body = decodeBody[struct {
		Error struct {
			Code    string `json:"code"`
			Details struct {
				Downstreams []downstreamReference `json:"downstreams"`
			} `json:"details"`
		} `json:"error"`
	}](t, response)
	if body.Error.Code != "conflict" || len(body.Error.Details.Downstreams) != 2 {
		t.Fatalf("conflict body = %+v", body)
	}
	stored, err := f.store.GetPolicy(context.Background(), policy.ID)
	if err != nil || stored.Mode != domain.OrderRandom || !reflect.DeepEqual(stored.Config, policyDraft.Config) {
		t.Fatalf("delete conflict changed policy config: %+v, %v", stored, err)
	}
	for _, id := range []string{one.ID, two.ID} {
		if got := f.request(t, http.MethodDelete, "/admin/downstreams/"+id, nil); got.Code != 204 {
			t.Fatalf("delete downstream = %d %s", got.Code, got.Body.String())
		}
	}
	if got := f.request(t, http.MethodDelete, "/admin/policies/"+policy.ID, nil); got.Code != 204 {
		t.Fatalf("delete unreferenced policy = %d %s", got.Code, got.Body.String())
	}
	if _, err := f.store.GetUpstream(context.Background(), upstream.ID); err != nil {
		t.Fatalf("policy delete removed upstream: %v", err)
	}
}

func TestDryRunUsesCurrentOffsetWithoutSideEffects(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	var calls atomic.Int32
	upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer upstreamServer.Close()
	makeUpstream := func(name string, protocol domain.Protocol) domain.Upstream {
		input := upstreamDraft(name, protocol)
		input.BaseURL = upstreamServer.URL
		upstream, err := f.store.CreateUpstream(ctx, input)
		if err != nil {
			t.Fatal(err)
		}
		return upstream
	}
	one := makeUpstream("one", domain.OpenAIChat)
	two := makeUpstream("two", domain.OpenAIChat)
	three := makeUpstream("three", domain.OpenAIChat)
	other := makeUpstream("other", domain.Anthropic)
	policy := createPolicy(t, f, policyInput("round-robin", domain.OrderRoundRobin, one, two, three))
	// Seed a legacy mixed-protocol membership directly in SQL (store guard now
	// forbids new mixed writes) so dry-run still exercises protocol_mismatch.
	if _, err := f.store.Pool().Exec(ctx, `INSERT INTO policy_upstreams (policy_id, upstream_id, enabled, weight, position)
		VALUES ($1, $2, TRUE, 1, 3)`, policy.ID, other.ID); err != nil {
		t.Fatal(err)
	}
	downstream := createDownstream(t, f, "public", policy.ID)
	if _, err := f.store.ReserveOffset(ctx, policy.ID, domain.OpenAIChat); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ReserveOffset(ctx, policy.ID, domain.OpenAIChat); err != nil {
		t.Fatal(err)
	}
	before, err := f.store.CurrentOffset(ctx, policy.ID, domain.OpenAIChat)
	if err != nil || before != 2 {
		t.Fatalf("current offset = %d, %v", before, err)
	}
	beforeStates, err := f.runtime.States(ctx)
	if err != nil {
		t.Fatal(err)
	}

	request := map[string]any{"protocol": domain.OpenAIChat}
	first := f.request(t, http.MethodPost, "/admin/downstreams/"+downstream.ID+"/dry-run", request)
	second := f.request(t, http.MethodPost, "/admin/downstreams/"+downstream.ID+"/dry-run", request)
	firstBody := decodeBody[dryResponse](t, first)
	if first.Code != 200 || firstBody.PolicyID != policy.ID || firstBody.PolicyName != policy.Name || firstBody.Mode != domain.OrderRoundRobin || firstBody.EffectiveOrder != domain.OrderRoundRobin || firstBody.Offset != 2 || firstBody.MaxAttempts != 3 {
		t.Fatalf("dry-run metadata = %d %s", first.Code, first.Body.String())
	}
	if len(firstBody.Candidates) != 3 || firstBody.Candidates[0].ID != three.ID || firstBody.Candidates[1].ID != one.ID || firstBody.Candidates[2].ID != two.ID || len(firstBody.Excluded) != 1 || firstBody.Excluded[0].Reason != "protocol_mismatch" {
		t.Fatalf("dry-run candidates = %+v excluded=%+v", firstBody.Candidates, firstBody.Excluded)
	}
	if len(firstBody.Scores) != 3 || firstBody.Scores[three.ID].Note == "" || firstBody.Fallback == nil ||
		firstBody.Trace.Schema != trace.SchemaVersion || firstBody.Trace.Route.Downstream.ID != downstream.ID ||
		len(firstBody.Trace.Attempts) != 1 || firstBody.Trace.Attempts[0].Chosen != three.ID {
		t.Fatalf("dry-run explanations/trace = %+v", firstBody)
	}
	if first.Body.String() != second.Body.String() {
		t.Fatalf("consecutive dry-runs differ:\n%s\n%s", first.Body.String(), second.Body.String())
	}
	after, err := f.store.CurrentOffset(ctx, policy.ID, domain.OpenAIChat)
	if err != nil || after != before {
		t.Fatalf("dry-run advanced cursor: before=%d after=%d err=%v", before, after, err)
	}
	afterStates, err := f.runtime.States(ctx)
	if err != nil || len(afterStates) != len(beforeStates) || calls.Load() != 0 {
		t.Fatalf("dry-run side effects: states=%d/%d upstream calls=%d err=%v", len(beforeStates), len(afterStates), calls.Load(), err)
	}
	if strings.Contains(first.Body.String(), upstreamServer.URL) || strings.Contains(first.Body.String(), "api_key") || strings.Contains(first.Body.String(), "authorization") {
		t.Fatalf("dry-run leaks sensitive configuration: %s", first.Body.String())
	}

	tried := f.request(t, http.MethodPost, "/admin/downstreams/"+downstream.ID+"/dry-run", map[string]any{"protocol": domain.OpenAIChat, "tried_ids": []string{one.ID}})
	triedBody := decodeBody[dryResponse](t, tried)
	if len(triedBody.Candidates) != 2 || triedBody.Candidates[0].ID != two.ID || triedBody.Candidates[1].ID != three.ID || triedBody.MaxAttempts != 2 || len(triedBody.Excluded) != 2 {
		t.Fatalf("tried dry-run = %s", tried.Body.String())
	}

	configuredInput := policyInput("round-robin", domain.OrderRoundRobin, one, two, three)
	configuredInput.Config = &domain.StrategyConfig{MaxAttempts: 2,
		RetryOn: []domain.RetryCondition{domain.RetryStatus429}}
	if got := f.request(t, http.MethodPut, "/admin/policies/"+policy.ID, configuredInput); got.Code != 200 {
		t.Fatalf("update configured policy = %d %s", got.Code, got.Body.String())
	}
	configured := f.request(t, http.MethodPost, "/admin/downstreams/"+downstream.ID+"/dry-run", request)
	configuredBody := decodeBody[dryResponse](t, configured)
	if configuredBody.Mode != domain.OrderRoundRobin || configuredBody.EffectiveOrder != domain.OrderRoundRobin || configuredBody.MaxAttempts != 2 || configuredBody.Offset != 2 {
		t.Fatalf("configured dry-run = %s", configured.Body.String())
	}
	finalOffset, err := f.store.CurrentOffset(ctx, policy.ID, domain.OpenAIChat)
	if err != nil || finalOffset != before || calls.Load() != 0 {
		t.Fatalf("configured dry-run side effects: offset=%d calls=%d err=%v", finalOffset, calls.Load(), err)
	}
	configuredInput.Config = &domain.StrategyConfig{MaxAttempts: 0, RetryOn: domain.DefaultRetryConditions()}
	if got := f.request(t, http.MethodPut, "/admin/policies/"+policy.ID, configuredInput); got.Code != 200 {
		t.Fatalf("update unlimited config = %d %s", got.Code, got.Body.String())
	}
	unlimited := f.request(t, http.MethodPost, "/admin/downstreams/"+downstream.ID+"/dry-run", request)
	unlimitedBody := decodeBody[dryResponse](t, unlimited)
	if unlimited.Code != 200 || unlimitedBody.Mode != domain.OrderRoundRobin || unlimitedBody.EffectiveOrder != domain.OrderRoundRobin || unlimitedBody.MaxAttempts != 3 {
		t.Fatalf("unlimited dry-run = %d %s", unlimited.Code, unlimited.Body.String())
	}
}

func TestDryRunStickyFailoverUsesActiveSnapshotWithoutSideEffects(t *testing.T) {
	f := newFixture(t)
	first, err := f.store.CreateUpstream(context.Background(), upstreamDraft("first", domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.store.CreateUpstream(context.Background(), upstreamDraft("second", domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}
	policy := createPolicy(t, f, policyInput("sticky", domain.OrderStickyFailover, first, second))
	downstream := createDownstream(t, f, "sticky-public", policy.ID)
	if err := f.store.PinActiveUpstream(context.Background(), policy.ID, domain.OpenAIChat, second.ID); err != nil {
		t.Fatal(err)
	}
	var before time.Time
	if err := f.store.Pool().QueryRow(context.Background(), `SELECT updated_at FROM policy_active_upstreams
		WHERE policy_id = $1 AND protocol = $2`, policy.ID, domain.OpenAIChat).Scan(&before); err != nil {
		t.Fatal(err)
	}

	response := f.request(t, http.MethodPost, "/admin/downstreams/"+downstream.ID+"/dry-run", map[string]any{
		"protocol": domain.OpenAIChat, "body": map[string]any{"model": downstream.Name},
	})
	body := decodeBody[dryResponse](t, response)
	if response.Code != http.StatusOK || body.ActiveUpstreamID != second.ID || len(body.Candidates) != 2 ||
		body.Candidates[0].ID != second.ID || !body.Candidates[0].Active || body.Candidates[1].ID != first.ID || body.Candidates[1].Active {
		t.Fatalf("sticky dry-run = %d %s", response.Code, response.Body.String())
	}
	if strings.Contains(response.Body.String(), "test-upstream-secret") || strings.Contains(response.Body.String(), "api_key") {
		t.Fatalf("sticky dry-run leaked secrets: %s", response.Body.String())
	}

	tried := f.request(t, http.MethodPost, "/admin/downstreams/"+downstream.ID+"/dry-run", map[string]any{
		"protocol": domain.OpenAIChat, "tried_ids": []string{second.ID},
	})
	triedBody := decodeBody[dryResponse](t, tried)
	if tried.Code != http.StatusOK || triedBody.ActiveUpstreamID != second.ID || len(triedBody.Candidates) != 1 ||
		triedBody.Candidates[0].ID != first.ID || triedBody.Candidates[0].Active || len(triedBody.Excluded) != 1 ||
		triedBody.Excluded[0].Reason != "already_tried" {
		t.Fatalf("sticky tried dry-run = %d %s", tried.Code, tried.Body.String())
	}
	active, err := f.store.ActiveUpstream(context.Background(), policy.ID, domain.OpenAIChat)
	if err != nil || active != second.ID {
		t.Fatalf("dry-run changed active upstream = %q, %v", active, err)
	}
	var after time.Time
	if err := f.store.Pool().QueryRow(context.Background(), `SELECT updated_at FROM policy_active_upstreams
		WHERE policy_id = $1 AND protocol = $2`, policy.ID, domain.OpenAIChat).Scan(&after); err != nil || !after.Equal(before) {
		t.Fatalf("dry-run rewrote active upstream: before=%v after=%v err=%v", before, after, err)
	}
	if states, err := f.runtime.States(context.Background()); err != nil || len(states) != 0 {
		t.Fatalf("dry-run changed runtime: %+v, %v", states, err)
	}
}

func TestDryRunSessionAndRuleUseRequestFactsWithoutSideEffectsOrEcho(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	var upstreamCalls atomic.Int32
	upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
	}))
	defer upstreamServer.Close()
	makeUpstream := func(name, tier string) domain.Upstream {
		input := upstreamDraft(name, domain.OpenAIChat)
		input.BaseURL = upstreamServer.URL
		input.Routing.Tags = map[string]string{"route": tier}
		upstream, err := f.store.CreateUpstream(ctx, input)
		if err != nil {
			t.Fatal(err)
		}
		return upstream
	}
	green := makeUpstream("green", "green")
	blue := makeUpstream("blue", "blue")
	input := policyInput("facts", domain.OrderSessionAffinity, green, blue)
	input.Config = &domain.StrategyConfig{
		MaxAttempts: 2,
		RetryOn:     []domain.RetryCondition{domain.RetryStatus429},
		Affinity:    &selection.AffinityConfig{Fallback: selection.OrderRoundRobin},
	}
	policy := createPolicy(t, f, input)
	downstream := createDownstream(t, f, "public-facts", policy.ID)
	for i := 0; i < 2; i++ {
		if _, err := f.store.ReserveOffset(ctx, policy.ID, domain.OpenAIChat); err != nil {
			t.Fatal(err)
		}
	}
	release := f.runtime.BeginAttempt(green.ID)

	sessionRequest := map[string]any{
		"protocol": domain.OpenAIChat, "seed": int64(77),
		"headers": map[string]string{"X-Session-ID": "session-secret", "Authorization": "header-secret"},
		"body":    map[string]any{"model": "public-facts", "messages": []any{map[string]any{"content": "body-secret"}}},
	}
	response := f.request(t, http.MethodPost, "/admin/downstreams/"+downstream.ID+"/dry-run", sessionRequest)
	body := decodeBody[dryResponse](t, response)
	if response.Code != http.StatusOK || body.Seed != 77 || !body.SessionKeyFound || body.MatchedRule != "" || len(body.Candidates) != 2 {
		t.Fatalf("session dry-run = %d %s", response.Code, response.Body.String())
	}
	for _, candidate := range body.Candidates {
		if candidate.Weight != 1 || (candidate.ID == green.ID && candidate.Inflight != 1) || (candidate.ID == blue.ID && candidate.Inflight != 0) {
			t.Errorf("dry-run candidate metadata = %+v", candidate)
		}
	}
	for _, secret := range []string{"session-secret", "header-secret", "body-secret", upstreamServer.URL, "test-upstream-secret", "api_key"} {
		if strings.Contains(response.Body.String(), secret) {
			t.Fatalf("session dry-run echoed %q: %s", secret, response.Body.String())
		}
	}
	if got := f.runtime.InflightSnapshot()[green.ID]; got != 1 || upstreamCalls.Load() != 0 {
		t.Fatalf("session dry-run side effects: inflight=%d upstream calls=%d", got, upstreamCalls.Load())
	}

	fallback := f.request(t, http.MethodPost, "/admin/downstreams/"+downstream.ID+"/dry-run", map[string]any{
		"protocol": domain.OpenAIChat, "body": map[string]any{"model": "public-facts"},
	})
	fallbackBody := decodeBody[dryResponse](t, fallback)
	if fallback.Code != http.StatusOK || fallbackBody.SessionKeyFound || fallbackBody.Offset != 2 || len(fallbackBody.Candidates) != 2 {
		t.Fatalf("session fallback dry-run = %d %s", fallback.Code, fallback.Body.String())
	}

	input.Mode = domain.OrderRuleBased
	input.Config = &domain.StrategyConfig{
		MaxAttempts: 2,
		RetryOn:     []domain.RetryCondition{domain.RetryStatus429},
		Rule: &selection.RuleConfig{Unmatched: "reject", FallbackOrder: selection.OrderRoundRobin, Rules: []selection.Rule{{
			Name:  "stream-green",
			When:  []selection.Condition{{Source: "stream", Op: "eq", Value: true}},
			Where: selection.RuleWhere{Tags: map[string]string{"route": "green"}},
		}}},
	}
	if updated := f.request(t, http.MethodPut, "/admin/policies/"+policy.ID, input); updated.Code != http.StatusOK {
		t.Fatalf("update rule policy = %d %s", updated.Code, updated.Body.String())
	}
	rule := f.request(t, http.MethodPost, "/admin/downstreams/"+downstream.ID+"/dry-run", map[string]any{
		"protocol": domain.OpenAIChat, "seed": int64(88),
		"headers": map[string]string{"X-Unused": "header-secret"},
		"body":    map[string]any{"model": "public-facts", "stream": true, "messages": []any{map[string]any{"content": "body-secret"}}},
	})
	ruleBody := decodeBody[dryResponse](t, rule)
	if rule.Code != http.StatusOK || ruleBody.Seed != 88 || ruleBody.MatchedRule != "stream-green" || ruleBody.SessionKeyFound || len(ruleBody.Candidates) != 1 || ruleBody.Candidates[0].ID != green.ID || len(ruleBody.Excluded) != 1 || ruleBody.Excluded[0].Reason != "upstream_metadata_mismatch" {
		t.Fatalf("rule dry-run = %d %s", rule.Code, rule.Body.String())
	}
	if strings.Contains(rule.Body.String(), "body-secret") || strings.Contains(rule.Body.String(), "header-secret") {
		t.Fatalf("rule dry-run echoed request facts: %s", rule.Body.String())
	}
	unmatched := f.request(t, http.MethodPost, "/admin/downstreams/"+downstream.ID+"/dry-run", map[string]any{
		"protocol": domain.OpenAIChat, "body": map[string]any{"model": "public-facts", "stream": false},
	})
	unmatchedBody := decodeBody[dryResponse](t, unmatched)
	if unmatched.Code != http.StatusOK || unmatchedBody.MatchedRule != "" || len(unmatchedBody.Candidates) != 0 || len(unmatchedBody.Excluded) != 2 {
		t.Fatalf("unmatched rule dry-run = %d %s", unmatched.Code, unmatched.Body.String())
	}
	for _, excluded := range unmatchedBody.Excluded {
		if excluded.Reason != "rule_unmatched" {
			t.Errorf("unmatched exclusion = %+v", excluded)
		}
	}
	invalid := f.request(t, http.MethodPost, "/admin/downstreams/"+downstream.ID+"/dry-run", map[string]any{
		"protocol": domain.OpenAIChat,
		"body":     map[string]any{"model": "public-facts", "stream": "invalid-body-secret"},
	})
	if invalid.Code != http.StatusBadRequest || strings.Contains(invalid.Body.String(), "invalid-body-secret") {
		t.Fatalf("invalid dry-run body leaked input = %d %s", invalid.Code, invalid.Body.String())
	}

	offset, err := f.store.CurrentOffset(ctx, policy.ID, domain.OpenAIChat)
	if err != nil || offset != 2 || f.runtime.InflightSnapshot()[green.ID] != 1 || upstreamCalls.Load() != 0 {
		t.Fatalf("dry-run side effects: offset=%d inflight=%d calls=%d err=%v", offset, f.runtime.InflightSnapshot()[green.ID], upstreamCalls.Load(), err)
	}
	release()
	if got := f.runtime.InflightSnapshot()[green.ID]; got != 0 {
		t.Fatalf("test inflight release = %d", got)
	}
}

func TestRuntimeUsesPolicyOwnership(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	one, _ := f.store.CreateUpstream(ctx, upstreamDraft("one", domain.OpenAIChat))
	two, _ := f.store.CreateUpstream(ctx, upstreamDraft("two", domain.OpenAIChat))
	policy := createPolicy(t, f, policyInput("policy", domain.OrderFailover, one))
	if err := f.runtime.RecordFailure(ctx, one.ID, nil, true); err != nil {
		t.Fatal(err)
	}
	response := f.request(t, http.MethodGet, "/admin/runtime", nil)
	var body struct {
		Runtime []domain.RuntimeView `json:"runtime"`
	}
	body = decodeBody[struct {
		Runtime []domain.RuntimeView `json:"runtime"`
	}](t, response)
	if len(body.Runtime) != 2 || body.Runtime[0].UpstreamID != one.ID || len(body.Runtime[0].PolicyIDs) != 1 || body.Runtime[0].PolicyIDs[0] != policy.ID || !body.Runtime[0].Cooling {
		t.Fatalf("runtime = %d %s", response.Code, response.Body.String())
	}
	if strings.Contains(response.Body.String(), "group_id") || strings.Contains(response.Body.String(), "group_name") {
		t.Fatalf("runtime contains legacy ownership: %s", response.Body.String())
	}
	if got := f.request(t, http.MethodDelete, "/admin/runtime/"+one.ID, nil); got.Code != 204 {
		t.Fatalf("reset = %d %s", got.Code, got.Body.String())
	}
	state, _ := f.runtime.States(ctx)
	if state[one.ID].ConsecutiveFailures != 0 || state[one.ID].Usage.RequestCount != 1 {
		t.Fatalf("reset state = %+v", state[one.ID])
	}
	_ = two
}

func TestLegacyRoutesAreNotMounted(t *testing.T) {
	f := newFixture(t)
	paths := []string{
		"/admin/collections", "/admin/user-models", "/admin/migrate-policies",
		"/admin/groups", "/admin/groups/g1", "/admin/groups/g1/upstreams",
		"/admin/groups/g1/members", "/admin/groups/g1/dry-run", "/admin/downstreams/d1/groups",
	}
	for _, path := range paths {
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete} {
			body := any(nil)
			if method == http.MethodPost || method == http.MethodPut {
				body = map[string]any{}
			}
			if got := f.request(t, method, path, body); got.Code != 404 {
				t.Errorf("%s %s = %d, want 404", method, path, got.Code)
			}
		}
	}
}
