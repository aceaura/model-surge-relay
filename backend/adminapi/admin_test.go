package adminapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/runtime"
	"github.com/aceaura/model-surge-relay/backend/store"
)

type fixture struct {
	store   *store.Store
	runtime *runtime.Manager
	handler http.Handler
}

type dryResponse struct {
	Candidates []struct {
		ID               string          `json:"id"`
		Name             string          `json:"name"`
		NativeModel      string          `json:"native_model"`
		Protocol         domain.Protocol `json:"protocol"`
		Position         int             `json:"position"`
		GroupID          string          `json:"group_id"`
		GroupName        string          `json:"group_name"`
		GroupPosition    int             `json:"group_position"`
		UpstreamPosition int             `json:"upstream_position"`
	} `json:"candidates"`
	Excluded []struct {
		UpstreamID string `json:"upstream_id"`
		Name       string `json:"name"`
		GroupID    string `json:"group_id"`
		GroupName  string `json:"group_name"`
		Reason     string `json:"reason"`
	} `json:"excluded"`
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st := testenv.Store(t)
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
	return domain.UpstreamInput{Name: name, Protocol: protocol, BaseURL: "https://upstream.invalid/prefix", NativeModel: "native-" + name, Headers: map[string]string{}, Enabled: true}
}

func stringKey(value string) *string { return &value }

func TestEntityCRUDContractsAndAuthentication(t *testing.T) {
	f := newFixture(t)
	if got := f.request(t, http.MethodGet, "/admin/upstreams", nil); got.Code != 200 || got.Body.String() != "{\"upstreams\":[]}\n" {
		t.Fatalf("empty upstreams = %d %s", got.Code, got.Body.String())
	}
	unauthorized := httptest.NewRequest(http.MethodGet, "/admin/groups", nil)
	unauthorized.Header.Set("Authorization", "Bearer wrong")
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, unauthorized)
	if recorder.Code != 401 || !strings.Contains(recorder.Body.String(), `"retryable":false`) {
		t.Fatalf("unauthorized = %d %s", recorder.Code, recorder.Body.String())
	}
	createdGroup := f.request(t, http.MethodPost, "/admin/groups", map[string]any{"name": "内部 / 主备池", "note": "note", "enabled": true})
	if createdGroup.Code != 201 {
		t.Fatalf("create internal group = %d %s", createdGroup.Code, createdGroup.Body.String())
	}
	group := decodeBody[domain.Group](t, createdGroup)
	createdDownstream := f.request(t, http.MethodPost, "/admin/downstreams", map[string]any{"name": "public.model", "note": "note", "enabled": true})
	if createdDownstream.Code != 201 {
		t.Fatalf("create downstream = %d %s", createdDownstream.Code, createdDownstream.Body.String())
	}
	downstream := decodeBody[domain.Downstream](t, createdDownstream)
	if got := f.request(t, http.MethodPost, "/admin/downstreams", map[string]any{"name": "bad name", "enabled": true}); got.Code != 400 {
		t.Fatalf("invalid public name = %d %s", got.Code, got.Body.String())
	}
	group.Enabled = false
	if got := f.request(t, http.MethodPut, "/admin/groups/"+group.ID, group); got.Code != 200 || decodeBody[domain.Group](t, got).Enabled {
		t.Fatalf("update group = %d %s", got.Code, got.Body.String())
	}
	downstream.Enabled = false
	if got := f.request(t, http.MethodPut, "/admin/downstreams/"+downstream.ID, downstream); got.Code != 200 || decodeBody[domain.Downstream](t, got).Enabled {
		t.Fatalf("update downstream = %d %s", got.Code, got.Body.String())
	}
	for _, path := range []string{"/admin/groups/" + group.ID, "/admin/downstreams/" + downstream.ID} {
		if got := f.request(t, http.MethodDelete, path, nil); got.Code != 204 {
			t.Fatalf("delete %s = %d %s", path, got.Code, got.Body.String())
		}
	}
}

func TestUpstreamContractKeyRetentionClearParamsAndNoSecret(t *testing.T) {
	f := newFixture(t)
	secret := "upstream-super-secret"
	first := upstreamDraft("first", domain.OpenAIChat)
	first.APIKey = stringKey(secret)
	first.Defaults = map[string]any{"temperature": json.Number("0.2")}
	first.Overrides = map[string]any{"top_p": json.Number("0.8")}
	first.Strip = []string{"metadata.remove"}
	created := f.request(t, http.MethodPost, "/admin/upstreams", first)
	if created.Code != 201 || strings.Contains(created.Body.String(), secret) || strings.Contains(created.Body.String(), `"api_key":`) || strings.Contains(created.Body.String(), `"group_id"`) {
		t.Fatalf("create upstream = %d %s", created.Code, created.Body.String())
	}
	read := decodeBody[domain.UpstreamRead](t, created)
	if !read.APIKeyConfigured || read.Defaults["temperature"] != 0.2 || read.Overrides["top_p"] != 0.8 || len(read.Strip) != 1 {
		t.Fatalf("upstream read = %+v", read)
	}
	first.APIKey = nil
	updated := f.request(t, http.MethodPut, "/admin/upstreams/"+read.ID, first)
	if updated.Code != 200 || strings.Contains(updated.Body.String(), secret) {
		t.Fatalf("update = %d %s", updated.Code, updated.Body.String())
	}
	stored, _ := f.store.GetUpstream(context.Background(), read.ID)
	if stored.APIKey != secret {
		t.Fatal("omitted key was not retained")
	}
	first.APIKey = stringKey("")
	if got := f.request(t, http.MethodPut, "/admin/upstreams/"+read.ID, first); got.Code != 200 {
		t.Fatalf("clear = %d %s", got.Code, got.Body.String())
	}
	stored, _ = f.store.GetUpstream(context.Background(), read.ID)
	if stored.APIKey != "" {
		t.Fatal("explicit empty key did not clear")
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

func TestNNBindingContractsAndDryRun(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	groupA, _ := f.store.CreateGroup(ctx, "group-a", "", true)
	groupB, _ := f.store.CreateGroup(ctx, "group-b", "", true)
	downstream, _ := f.store.CreateDownstream(ctx, "public", "", true)
	one, _ := f.store.CreateUpstream(ctx, upstreamDraft("one", domain.OpenAIChat))
	two, _ := f.store.CreateUpstream(ctx, upstreamDraft("two", domain.OpenAIChat))
	other, _ := f.store.CreateUpstream(ctx, upstreamDraft("other", domain.Anthropic))
	put := f.request(t, http.MethodPut, "/admin/groups/"+groupA.ID+"/upstreams", map[string]any{"bindings": []domain.GroupUpstreamBindingInput{
		{UpstreamID: two.ID, Enabled: true}, {UpstreamID: one.ID, Enabled: true}, {UpstreamID: other.ID, Enabled: true},
	}})
	if put.Code != 200 || strings.Contains(put.Body.String(), `"api_key":`) || !strings.Contains(put.Body.String(), "base_url") {
		t.Fatalf("put group bindings = %d %s", put.Code, put.Body.String())
	}
	var bindingBody struct {
		Bindings []domain.GroupUpstreamBindingRead `json:"bindings"`
	}
	bindingBody = decodeBody[struct {
		Bindings []domain.GroupUpstreamBindingRead `json:"bindings"`
	}](t, put)
	if len(bindingBody.Bindings) != 3 || bindingBody.Bindings[0].UpstreamID != two.ID || bindingBody.Bindings[0].Position != 0 || bindingBody.Bindings[0].Upstream.NativeModel != "native-two" {
		t.Fatalf("binding reads = %+v", bindingBody.Bindings)
	}
	if got := f.request(t, http.MethodPut, "/admin/groups/"+groupB.ID+"/upstreams", map[string]any{"bindings": []domain.GroupUpstreamBindingInput{{UpstreamID: one.ID, Enabled: true}}}); got.Code != 200 {
		t.Fatalf("shared upstream second group = %d %s", got.Code, got.Body.String())
	}
	if got := f.request(t, http.MethodPut, "/admin/downstreams/"+downstream.ID+"/groups", map[string]any{"bindings": []domain.DownstreamGroupBindingInput{
		{GroupID: groupB.ID, Enabled: true}, {GroupID: groupA.ID, Enabled: true},
	}}); got.Code != 200 {
		t.Fatalf("put downstream groups = %d %s", got.Code, got.Body.String())
	}
	dry := f.request(t, http.MethodPost, "/admin/downstreams/"+downstream.ID+"/dry-run", map[string]any{"protocol": domain.OpenAIChat, "tried_ids": []string{one.ID}})
	if dry.Code != 200 {
		t.Fatalf("dry run = %d %s", dry.Code, dry.Body.String())
	}
	body := decodeBody[dryResponse](t, dry)
	// one is shared but already_tried at its first occurrence in group-b; group-a
	// then contributes two, while other is excluded by protocol.
	if len(body.Candidates) != 1 || body.Candidates[0].ID != two.ID || body.Candidates[0].GroupID != groupA.ID || len(body.Excluded) != 2 {
		t.Fatalf("dry run body = %+v", body)
	}
	if got := f.request(t, http.MethodDelete, "/admin/groups/"+groupA.ID, nil); got.Code != 204 {
		t.Fatalf("delete group = %d %s", got.Code, got.Body.String())
	}
	for _, id := range []string{one.ID, two.ID, other.ID} {
		if _, err := f.store.GetUpstream(ctx, id); err != nil {
			t.Fatalf("group delete removed shared upstream %s: %v", id, err)
		}
	}
}

func TestBindingValidationRollsBackAndRuntimeUsesUpstream(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	group, _ := f.store.CreateGroup(ctx, "group", "", true)
	one, _ := f.store.CreateUpstream(ctx, upstreamDraft("one", domain.OpenAIChat))
	two, _ := f.store.CreateUpstream(ctx, upstreamDraft("two", domain.OpenAIChat))
	if _, err := f.store.ReplaceGroupUpstreams(ctx, group.ID, []domain.GroupUpstreamBindingInput{{UpstreamID: one.ID, Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	response := f.request(t, http.MethodPut, "/admin/groups/"+group.ID+"/upstreams", map[string]any{"bindings": []domain.GroupUpstreamBindingInput{
		{UpstreamID: two.ID, Enabled: true}, {UpstreamID: two.ID, Enabled: false},
	}})
	if response.Code != 400 {
		t.Fatalf("duplicate binding = %d %s", response.Code, response.Body.String())
	}
	bindings, _ := f.store.ListGroupUpstreams(ctx, group.ID)
	if len(bindings) != 1 || bindings[0].UpstreamID != one.ID {
		t.Fatalf("invalid replacement changed bindings: %+v", bindings)
	}
	if err := f.runtime.RecordFailure(ctx, one.ID, nil, true); err != nil {
		t.Fatal(err)
	}
	runtimeResponse := f.request(t, http.MethodGet, "/admin/runtime", nil)
	var body struct {
		Runtime []domain.RuntimeView `json:"runtime"`
	}
	body = decodeBody[struct {
		Runtime []domain.RuntimeView `json:"runtime"`
	}](t, runtimeResponse)
	if len(body.Runtime) != 2 || body.Runtime[0].UpstreamID != one.ID || len(body.Runtime[0].GroupIDs) != 1 || !body.Runtime[0].Cooling {
		t.Fatalf("runtime = %+v", body.Runtime)
	}
	if got := f.request(t, http.MethodDelete, "/admin/runtime/"+one.ID, nil); got.Code != 204 {
		t.Fatalf("reset = %d %s", got.Code, got.Body.String())
	}
	state, _ := f.runtime.States(ctx)
	if state[one.ID].ConsecutiveFailures != 0 || state[one.ID].Usage.RequestCount != 1 {
		t.Fatalf("reset state = %+v", state[one.ID])
	}
}

func TestLegacyRoutesAreNotMounted(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{"/admin/collections", "/admin/user-models", "/admin/migrate-policies", "/admin/groups/g1/members", "/admin/groups/g1/dry-run"} {
		if got := f.request(t, http.MethodGet, path, nil); got.Code != 404 {
			t.Errorf("%s = %d, want 404", path, got.Code)
		}
	}
}
