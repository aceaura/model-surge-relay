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
		ID          string          `json:"id"`
		Name        string          `json:"name"`
		NativeModel string          `json:"native_model"`
		Protocol    domain.Protocol `json:"protocol"`
		Position    int             `json:"position"`
	} `json:"candidates"`
	Excluded []struct {
		MemberID string `json:"member_id"`
		Name     string `json:"name"`
		Reason   string `json:"reason"`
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

func TestGroupCRUDContractAndAuthentication(t *testing.T) {
	f := newFixture(t)
	if got := f.request(t, http.MethodGet, "/admin/groups", nil); got.Code != 200 || got.Body.String() != "{\"groups\":[]}\n" {
		t.Fatalf("empty groups = %d %s", got.Code, got.Body.String())
	}
	unauthorized := httptest.NewRequest(http.MethodGet, "/admin/groups", nil)
	unauthorized.Header.Set("Authorization", "Bearer wrong")
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, unauthorized)
	if recorder.Code != 401 || !strings.Contains(recorder.Body.String(), `"retryable":false`) {
		t.Fatalf("unauthorized = %d %s", recorder.Code, recorder.Body.String())
	}
	created := f.request(t, http.MethodPost, "/admin/groups", map[string]any{"name": "public.model", "note": "note", "enabled": true})
	if created.Code != 201 {
		t.Fatalf("create = %d %s", created.Code, created.Body.String())
	}
	group := decodeBody[domain.Group](t, created)
	if got := f.request(t, http.MethodGet, "/admin/groups/"+group.ID, nil); got.Code != 200 {
		t.Fatalf("get = %d %s", got.Code, got.Body.String())
	}
	updated := f.request(t, http.MethodPut, "/admin/groups/"+group.ID, group)
	if updated.Code != 200 {
		t.Fatalf("put = %d %s", updated.Code, updated.Body.String())
	}
	group.Note = "changed"
	group.Enabled = false
	updated = f.request(t, http.MethodPut, "/admin/groups/"+group.ID, group)
	if updated.Code != 200 || decodeBody[domain.Group](t, updated).Enabled {
		t.Fatalf("update = %d %s", updated.Code, updated.Body.String())
	}
	if got := f.request(t, http.MethodDelete, "/admin/groups/"+group.ID, nil); got.Code != 204 {
		t.Fatalf("delete = %d %s", got.Code, got.Body.String())
	}
	if got := f.request(t, http.MethodGet, "/admin/groups/"+group.ID, nil); got.Code != 404 || !strings.Contains(got.Body.String(), `"error"`) {
		t.Fatalf("deleted get = %d %s", got.Code, got.Body.String())
	}
}

func memberDraft(name string, protocol domain.Protocol) domain.MemberInput {
	return domain.MemberInput{Name: name, Protocol: protocol, BaseURL: "https://upstream.invalid/prefix", NativeModel: "native-" + name, Headers: map[string]string{}, Enabled: true}
}

func TestMemberContractKeyRetentionClearAndNoSecret(t *testing.T) {
	f := newFixture(t)
	group, err := f.store.CreateGroup(context.Background(), "model", "", true)
	if err != nil {
		t.Fatal(err)
	}
	secret := "member-super-secret"
	first := memberDraft("first", domain.OpenAIChat)
	first.APIKey = &secret
	first.Defaults = map[string]any{"temperature": json.Number("0.2")}
	first.Overrides = map[string]any{"top_p": json.Number("0.8")}
	first.Strip = []string{"metadata.remove"}
	second := memberDraft("second", domain.Anthropic)
	created := f.request(t, http.MethodPut, "/admin/groups/"+group.ID+"/members", map[string]any{"members": []domain.MemberInput{first, second}})
	if created.Code != 200 {
		t.Fatalf("put members = %d %s", created.Code, created.Body.String())
	}
	if strings.Contains(created.Body.String(), secret) || strings.Contains(created.Body.String(), `"api_key":`) {
		t.Fatalf("member response leaks key: %s", created.Body.String())
	}
	var list struct {
		Members []domain.MemberRead `json:"members"`
	}
	list = decodeBody[struct {
		Members []domain.MemberRead `json:"members"`
	}](t, created)
	if len(list.Members) != 2 || !list.Members[0].APIKeyConfigured || list.Members[1].APIKeyConfigured || list.Members[0].Position != 0 || list.Members[1].Position != 1 {
		t.Fatalf("member read = %+v", list.Members)
	}
	if list.Members[0].Defaults["temperature"] != 0.2 || list.Members[0].Overrides["top_p"] != 0.8 || len(list.Members[0].Strip) != 1 || list.Members[0].Strip[0] != "metadata.remove" {
		t.Fatalf("member parameters missing from read: %+v", list.Members[0])
	}
	if list.Members[1].Defaults == nil || list.Members[1].Overrides == nil || list.Members[1].Strip == nil {
		t.Fatalf("absent member parameters were not empty objects/array: %+v", list.Members[1])
	}
	// Reorder and omit the existing key: it must be retained.
	second.ID = list.Members[1].ID
	first.ID = list.Members[0].ID
	first.APIKey = nil
	updated := f.request(t, http.MethodPut, "/admin/groups/"+group.ID+"/members", map[string]any{"members": []domain.MemberInput{second, first}})
	if updated.Code != 200 || strings.Contains(updated.Body.String(), secret) {
		t.Fatalf("reorder = %d %s", updated.Code, updated.Body.String())
	}
	stored, _ := f.store.ListMembers(context.Background(), group.ID)
	if stored[1].APIKey != secret || stored[0].Position != 0 || stored[1].Position != 1 {
		t.Fatalf("key or position changed incorrectly: %+v", stored)
	}
	empty := ""
	first.APIKey = &empty
	cleared := f.request(t, http.MethodPut, "/admin/groups/"+group.ID+"/members", map[string]any{"members": []domain.MemberInput{second, first}})
	if cleared.Code != 200 {
		t.Fatalf("clear = %d %s", cleared.Code, cleared.Body.String())
	}
	stored, _ = f.store.ListMembers(context.Background(), group.ID)
	if stored[1].APIKey != "" {
		t.Fatal("explicit empty key did not clear")
	}
	bad := memberDraft("bad", domain.OpenAIChat)
	bad.Headers = map[string]string{"X-API-KEY": "override"}
	if got := f.request(t, http.MethodPut, "/admin/groups/"+group.ID+"/members", map[string]any{"members": []domain.MemberInput{bad}}); got.Code != 400 || !strings.Contains(got.Body.String(), "members[0].headers") {
		t.Fatalf("protected headers = %d %s", got.Code, got.Body.String())
	}
	bad = memberDraft("bad-strip", domain.OpenAIChat)
	bad.Strip = []string{"metadata..remove"}
	if got := f.request(t, http.MethodPut, "/admin/groups/"+group.ID+"/members", map[string]any{"members": []domain.MemberInput{bad}}); got.Code != 400 || !strings.Contains(got.Body.String(), "members[0].strip") {
		t.Fatalf("invalid strip = %d %s", got.Code, got.Body.String())
	}
}

func TestDryRunUsesRouterAndHasNoRuntimeSideEffects(t *testing.T) {
	f := newFixture(t)
	group, _ := f.store.CreateGroup(context.Background(), "model", "", true)
	candidate := memberDraft("candidate", domain.OpenAIChat)
	cool := memberDraft("cool", domain.OpenAIChat)
	tried := memberDraft("tried", domain.OpenAIChat)
	disabled := memberDraft("disabled", domain.OpenAIChat)
	disabled.Enabled = false
	other := memberDraft("other", domain.Anthropic)
	members, err := f.store.ReplaceMembers(context.Background(), group.ID, []domain.MemberInput{candidate, cool, tried, disabled, other})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.runtime.RecordFailure(context.Background(), members[1].ID, nil, true); err != nil {
		t.Fatal(err)
	}
	before, _ := f.runtime.States(context.Background())
	response := f.request(t, http.MethodPost, "/admin/groups/"+group.ID+"/dry-run", map[string]any{"protocol": domain.OpenAIChat, "tried_ids": []string{members[2].ID}})
	if response.Code != 200 {
		t.Fatalf("dry run = %d %s", response.Code, response.Body.String())
	}
	body := decodeBody[dryResponse](t, response)
	if len(body.Candidates) != 1 || body.Candidates[0].ID != members[0].ID || body.Candidates[0].NativeModel != "native-candidate" || len(body.Excluded) != 4 {
		t.Fatalf("dry run body = %+v", body)
	}
	if strings.Contains(response.Body.String(), "upstream.invalid") || strings.Contains(response.Body.String(), "api_key") {
		t.Fatalf("dry run exposes endpoint/key: %s", response.Body.String())
	}
	after, _ := f.runtime.States(context.Background())
	if len(after) != len(before) || !after[members[1].ID].UpdatedAt.Equal(before[members[1].ID].UpdatedAt) {
		t.Fatalf("dry run changed runtime: before=%v after=%v", before, after)
	}
}

func TestRuntimeListAllAndHealthOnlyReset(t *testing.T) {
	f := newFixture(t)
	group, _ := f.store.CreateGroup(context.Background(), "model", "", true)
	one := memberDraft("one", domain.OpenAIChat)
	two := memberDraft("two", domain.OpenAIChat)
	two.Enabled = false
	members, _ := f.store.ReplaceMembers(context.Background(), group.ID, []domain.MemberInput{one, two})
	if err := f.runtime.RecordFailure(context.Background(), members[0].ID, nil, true); err != nil {
		t.Fatal(err)
	}
	response := f.request(t, http.MethodGet, "/admin/runtime", nil)
	if response.Code != 200 {
		t.Fatalf("runtime = %d %s", response.Code, response.Body.String())
	}
	var body struct {
		Runtime []domain.RuntimeView `json:"runtime"`
	}
	body = decodeBody[struct {
		Runtime []domain.RuntimeView `json:"runtime"`
	}](t, response)
	if len(body.Runtime) != 2 || !body.Runtime[0].HasRecord || !body.Runtime[0].Cooling || body.Runtime[1].HasRecord || body.Runtime[1].Enabled {
		t.Fatalf("runtime views = %+v", body.Runtime)
	}
	if got := f.request(t, http.MethodDelete, "/admin/runtime/"+members[0].ID, nil); got.Code != 204 {
		t.Fatalf("reset = %d %s", got.Code, got.Body.String())
	}
	state, _ := f.runtime.States(context.Background())
	if state[members[0].ID].ConsecutiveFailures != 0 || state[members[0].ID].CoolingUntil != nil || state[members[0].ID].Usage.RequestCount != 1 {
		t.Fatalf("reset state = %+v", state[members[0].ID])
	}
}

func TestLegacyRoutesAreNotMounted(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{"/admin/collections", "/admin/user-models", "/admin/migrate-policies"} {
		if got := f.request(t, http.MethodGet, path, nil); got.Code != 404 {
			t.Errorf("%s = %d, want 404", path, got.Code)
		}
	}
}
