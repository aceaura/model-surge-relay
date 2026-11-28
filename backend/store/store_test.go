package store_test

import (
	"context"
	"encoding/json"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/store"
)

func testUpstreamInput(name string, protocol domain.Protocol) domain.UpstreamInput {
	return domain.UpstreamInput{
		Name: name, Protocol: protocol, BaseURL: "https://example.test/prefix/",
		NativeModel: "native-" + name, Headers: map[string]string{}, Enabled: true,
	}
}

func stringPointer(value string) *string { return &value }

func createTestGroup(t *testing.T, st *store.Store, name string) domain.Group {
	t.Helper()
	group, err := st.CreateGroup(context.Background(), name, "group note", true)
	if err != nil {
		t.Fatalf("create group %q: %v", name, err)
	}
	return group
}

func createTestDownstream(t *testing.T, st *store.Store, name string) domain.Downstream {
	t.Helper()
	downstream, err := st.CreateDownstream(context.Background(), name, "downstream note", true)
	if err != nil {
		t.Fatalf("create downstream %q: %v", name, err)
	}
	return downstream
}

func createTestUpstream(t *testing.T, st *store.Store, input domain.UpstreamInput) domain.Upstream {
	t.Helper()
	upstream, err := st.CreateUpstream(context.Background(), input)
	if err != nil {
		t.Fatalf("create upstream %q: %v", input.Name, err)
	}
	return upstream
}

func requireStoreError(t *testing.T, err error, code apperr.Code, field string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected %s error for field %q", code, field)
	}
	got := apperr.From(err)
	if got.Code != code || got.Field != field {
		t.Fatalf("error = %+v, want code=%s field=%q (original: %v)", got, code, field, err)
	}
}

func countStoreRows(t *testing.T, st *store.Store, query string, args ...any) int {
	t.Helper()
	var count int
	if err := st.Pool().QueryRow(context.Background(), query, args...).Scan(&count); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	return count
}

func requireGroupUpstreamOrder(t *testing.T, got []domain.GroupUpstreamBinding, want []domain.GroupUpstreamBindingInput) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("binding count = %d, want %d: %+v", len(got), len(want), got)
	}
	for index, expected := range want {
		if got[index].UpstreamID != expected.UpstreamID || got[index].Upstream.ID != expected.UpstreamID ||
			got[index].Position != index || got[index].Enabled != expected.Enabled {
			t.Fatalf("binding[%d] = %+v, want upstream=%s enabled=%v position=%d", index, got[index], expected.UpstreamID, expected.Enabled, index)
		}
	}
}

func requireDownstreamGroupOrder(t *testing.T, got []domain.DownstreamGroupBinding, want []domain.DownstreamGroupBindingInput) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("binding count = %d, want %d: %+v", len(got), len(want), got)
	}
	for index, expected := range want {
		if got[index].GroupID != expected.GroupID || got[index].Group.ID != expected.GroupID ||
			got[index].Position != index || got[index].Enabled != expected.Enabled {
			t.Fatalf("binding[%d] = %+v, want group=%s enabled=%v position=%d", index, got[index], expected.GroupID, expected.Enabled, index)
		}
	}
}

func TestUpstreamCRUDKeyTriStateJSONAndPersistence(t *testing.T) {
	ctx := context.Background()
	st := testenv.Store(t)

	configured := testUpstreamInput("z-configured", domain.OpenAIChat)
	configured.BaseURL = "  https://example.test/prefix/  "
	configured.APIKey = stringPointer("upstream-secret")
	configured.Headers = map[string]string{"X-Team": "relay", "X-Unicode": "世界"}
	configured.Defaults = map[string]any{
		"temperature": json.Number("0.2"),
		"integer":     json.Number("9007199254740993"),
		"nested":      map[string]any{"items": []any{json.Number("1"), "two", true, nil}},
	}
	configured.Overrides = map[string]any{"top_p": json.Number("0.8")}
	configured.Strip = []string{"metadata.remove", "obsolete"}
	created := createTestUpstream(t, st, configured)
	if created.ID == "" || created.APIKey != "upstream-secret" || created.BaseURL != "https://example.test/prefix" ||
		created.CreatedAt.IsZero() || !created.CreatedAt.Equal(created.UpdatedAt) {
		t.Fatalf("created upstream = %+v", created)
	}
	if !reflect.DeepEqual(created.Headers, configured.Headers) || !reflect.DeepEqual(created.Defaults, configured.Defaults) ||
		!reflect.DeepEqual(created.Overrides, configured.Overrides) || !reflect.DeepEqual(created.Strip, configured.Strip) {
		t.Fatalf("JSON round trip = %+v, want %+v", created, configured)
	}

	readJSON, err := json.Marshal(created.Read())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(readJSON), "upstream-secret") || strings.Contains(string(readJSON), `"api_key":`) ||
		!strings.Contains(string(readJSON), `"api_key_configured":true`) {
		t.Fatalf("safe upstream read DTO = %s", readJSON)
	}

	empty := createTestUpstream(t, st, testUpstreamInput("a-empty", domain.Anthropic))
	if empty.APIKey != "" || empty.Headers == nil || empty.Defaults == nil || empty.Overrides == nil || empty.Strip == nil ||
		len(empty.Headers) != 0 || len(empty.Defaults) != 0 || len(empty.Overrides) != 0 || len(empty.Strip) != 0 {
		t.Fatalf("empty upstream defaults = %+v", empty)
	}
	stored, err := st.GetUpstream(ctx, created.ID)
	if err != nil || !reflect.DeepEqual(stored, created) {
		t.Fatalf("GetUpstream = %+v, %v; want %+v", stored, err, created)
	}
	listed, err := st.ListUpstreams(ctx)
	if err != nil || len(listed) != 2 || listed[0].ID != empty.ID || listed[1].ID != created.ID {
		t.Fatalf("ListUpstreams = %+v, %v", listed, err)
	}

	updatedInput := testUpstreamInput("configured-renamed", domain.OpenAIResponses)
	updatedInput.BaseURL = "https://new.example.test/root/"
	updatedInput.NativeModel = "native-renamed"
	updatedInput.Headers = map[string]string{"X-New": "value"}
	updatedInput.Defaults = map[string]any{"replacement": true, "integer": json.Number("7")}
	updatedInput.Overrides = map[string]any{"max_tokens": json.Number("1024")}
	updatedInput.Strip = []string{"new.path"}
	updatedInput.Enabled = false
	updatedInput.APIKey = nil
	updated, err := st.UpdateUpstream(ctx, created.ID, updatedInput)
	if err != nil || updated.APIKey != "upstream-secret" || updated.Protocol != domain.OpenAIResponses ||
		updated.Enabled || !updated.CreatedAt.Equal(created.CreatedAt) || !reflect.DeepEqual(updated.Defaults, updatedInput.Defaults) ||
		!reflect.DeepEqual(updated.Overrides, updatedInput.Overrides) || !reflect.DeepEqual(updated.Strip, updatedInput.Strip) {
		t.Fatalf("nil API key must retain secret and JSON must replace: %+v, %v", updated, err)
	}

	clearedInput := updatedInput
	clearedInput.APIKey = stringPointer("")
	cleared, err := st.UpdateUpstream(ctx, created.ID, clearedInput)
	if err != nil || cleared.APIKey != "" || cleared.Read().APIKeyConfigured {
		t.Fatalf("explicit API key clear = %+v, %v", cleared, err)
	}
	resetInput := clearedInput
	resetInput.APIKey = stringPointer("new-secret")
	reset, err := st.UpdateUpstream(ctx, created.ID, resetInput)
	if err != nil || reset.APIKey != "new-secret" {
		t.Fatalf("explicit API key replacement = %+v, %v", reset, err)
	}

	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = testenv.Open(t)
	persisted, err := st.GetUpstream(ctx, created.ID)
	if err != nil || !reflect.DeepEqual(persisted, reset) {
		t.Fatalf("reopened upstream = %+v, %v; want %+v", persisted, err, reset)
	}
	if err := st.DeleteUpstream(ctx, empty.ID); err != nil {
		t.Fatal(err)
	}
	_, err = st.GetUpstream(ctx, empty.ID)
	requireStoreError(t, err, apperr.NotFound, "")
}

func TestUpstreamValidationAndMissingIDs(t *testing.T) {
	ctx := context.Background()
	st := testenv.Store(t)
	tests := []struct {
		name   string
		field  string
		mutate func(*domain.UpstreamInput)
	}{
		{"required name", "name", func(input *domain.UpstreamInput) { input.Name = " " }},
		{"protocol", "protocol", func(input *domain.UpstreamInput) { input.Protocol = "gemini" }},
		{"URL scheme", "base_url", func(input *domain.UpstreamInput) { input.BaseURL = "ftp://example.test" }},
		{"URL credentials", "base_url", func(input *domain.UpstreamInput) { input.BaseURL = "https://user:pass@example.test" }},
		{"URL query", "base_url", func(input *domain.UpstreamInput) { input.BaseURL = "https://example.test?x=1" }},
		{"URL fragment", "base_url", func(input *domain.UpstreamInput) { input.BaseURL = "https://example.test#fragment" }},
		{"native model", "native_model", func(input *domain.UpstreamInput) { input.NativeModel = " " }},
		{"protected authorization", "headers", func(input *domain.UpstreamInput) { input.Headers = map[string]string{"aUtHoRiZaTiOn": "override"} }},
		{"protected anthropic key", "headers", func(input *domain.UpstreamInput) { input.Headers = map[string]string{"X-API-Key": "override"} }},
		{"header name", "headers", func(input *domain.UpstreamInput) { input.Headers = map[string]string{"Bad Header": "value"} }},
		{"header newline", "headers", func(input *domain.UpstreamInput) { input.Headers = map[string]string{"X-Test": "bad\r\nvalue"} }},
		{"defaults JSON", "defaults", func(input *domain.UpstreamInput) { input.Defaults = map[string]any{"bad": func() {}} }},
		{"overrides JSON", "overrides", func(input *domain.UpstreamInput) { input.Overrides = map[string]any{"bad": make(chan int)} }},
		{"strip empty segment", "strip", func(input *domain.UpstreamInput) { input.Strip = []string{"valid.path", "invalid..path"} }},
		{"strip empty path", "strip", func(input *domain.UpstreamInput) { input.Strip = []string{""} }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input := testUpstreamInput("invalid", domain.OpenAIChat)
			test.mutate(&input)
			_, err := st.CreateUpstream(ctx, input)
			requireStoreError(t, err, apperr.InvalidRequest, test.field)
		})
	}
	if count := countStoreRows(t, st, `SELECT count(*) FROM upstreams`); count != 0 {
		t.Fatalf("invalid creates persisted %d upstreams", count)
	}
	valid := testUpstreamInput("missing", domain.OpenAIChat)
	_, err := st.UpdateUpstream(ctx, "missing-upstream", valid)
	requireStoreError(t, err, apperr.NotFound, "")
	_, err = st.GetUpstream(ctx, "missing-upstream")
	requireStoreError(t, err, apperr.NotFound, "")
	requireStoreError(t, st.DeleteUpstream(ctx, "missing-upstream"), apperr.NotFound, "")
}

func TestGroupInternalNamesAndDownstreamPublicNames(t *testing.T) {
	ctx := context.Background()
	st := testenv.Store(t)

	group := createTestGroup(t, st, "  internal team / 华北  ")
	if group.Name != "internal team / 华北" {
		t.Fatalf("internal group name was not trimmed/preserved: %q", group.Name)
	}
	_, err := st.CreateGroup(ctx, " ", "", true)
	requireStoreError(t, err, apperr.InvalidRequest, "name")
	_, err = st.CreateGroup(ctx, group.Name, "", true)
	requireStoreError(t, err, apperr.Conflict, "name")
	otherGroup := createTestGroup(t, st, "other internal")
	_, err = st.UpdateGroup(ctx, group.ID, otherGroup.Name, "", true)
	requireStoreError(t, err, apperr.Conflict, "name")
	updatedGroup, err := st.UpdateGroup(ctx, group.ID, "renamed internal / still private", "new group note", false)
	if err != nil || updatedGroup.Name != "renamed internal / still private" || updatedGroup.Enabled ||
		updatedGroup.Note != "new group note" || !updatedGroup.CreatedAt.Equal(group.CreatedAt) {
		t.Fatalf("UpdateGroup = %+v, %v", updatedGroup, err)
	}
	groups, err := st.ListGroups(ctx)
	if err != nil || len(groups) != 2 {
		t.Fatalf("ListGroups = %+v, %v", groups, err)
	}
	storedGroup, err := st.GetGroup(ctx, group.ID)
	if err != nil || !reflect.DeepEqual(storedGroup, updatedGroup) {
		t.Fatalf("GetGroup = %+v, %v", storedGroup, err)
	}

	_, err = st.CreateDownstream(ctx, group.Name, "", true)
	requireStoreError(t, err, apperr.InvalidRequest, "name")
	downstream := createTestDownstream(t, st, "  public.Model_1-us  ")
	if downstream.Name != "public.Model_1-us" {
		t.Fatalf("public downstream name = %q", downstream.Name)
	}
	_, err = st.CreateDownstream(ctx, downstream.Name, "", true)
	requireStoreError(t, err, apperr.Conflict, "name")
	otherDownstream := createTestDownstream(t, st, "other.model")
	_, err = st.UpdateDownstream(ctx, downstream.ID, otherDownstream.Name, "", true)
	requireStoreError(t, err, apperr.Conflict, "name")
	for _, invalid := range []string{"", "bad name", "bad/name", "bad:name", "bad+name", "模型"} {
		_, err := st.CreateDownstream(ctx, invalid, "", true)
		requireStoreError(t, err, apperr.InvalidRequest, "name")
		_, err = st.UpdateDownstream(ctx, downstream.ID, invalid, "", true)
		requireStoreError(t, err, apperr.InvalidRequest, "name")
	}
	updatedDownstream, err := st.UpdateDownstream(ctx, downstream.ID, "renamed.model-2", "new downstream note", false)
	if err != nil || updatedDownstream.Name != "renamed.model-2" || updatedDownstream.Enabled ||
		updatedDownstream.Note != "new downstream note" || !updatedDownstream.CreatedAt.Equal(downstream.CreatedAt) {
		t.Fatalf("UpdateDownstream = %+v, %v", updatedDownstream, err)
	}
	storedDownstream, err := st.GetDownstream(ctx, downstream.ID)
	if err != nil || !reflect.DeepEqual(storedDownstream, updatedDownstream) {
		t.Fatalf("GetDownstream = %+v, %v", storedDownstream, err)
	}
	downstreams, err := st.ListDownstreams(ctx)
	if err != nil || len(downstreams) != 2 {
		t.Fatalf("ListDownstreams = %+v, %v", downstreams, err)
	}

	// The internal and public namespaces are independent even for equal names.
	sharedName := createTestDownstream(t, st, "shared.name")
	sharedGroup := createTestGroup(t, st, "shared.name")
	if sharedName.ID == sharedGroup.ID {
		t.Fatal("downstream and group unexpectedly share identity")
	}
	_, err = st.GetGroup(ctx, "missing-group")
	requireStoreError(t, err, apperr.NotFound, "")
	_, err = st.GetDownstream(ctx, "missing-downstream")
	requireStoreError(t, err, apperr.NotFound, "")
}

func TestGroupUpstreamBindingsOrderSharingValidationAndRollback(t *testing.T) {
	ctx := context.Background()
	st := testenv.Store(t)
	groupOne := createTestGroup(t, st, "a-shared")
	groupTwo := createTestGroup(t, st, "z-shared")
	first := createTestUpstream(t, st, testUpstreamInput("first", domain.OpenAIChat))
	second := createTestUpstream(t, st, testUpstreamInput("second", domain.Anthropic))
	third := createTestUpstream(t, st, testUpstreamInput("third", domain.OpenAIResponses))

	initial := []domain.GroupUpstreamBindingInput{{UpstreamID: second.ID, Enabled: false}, {UpstreamID: first.ID, Enabled: true}}
	bindings, err := st.ReplaceGroupUpstreams(ctx, groupOne.ID, initial)
	if err != nil {
		t.Fatal(err)
	}
	requireGroupUpstreamOrder(t, bindings, initial)
	listed, err := st.ListGroupUpstreams(ctx, groupOne.ID)
	if err != nil {
		t.Fatal(err)
	}
	requireGroupUpstreamOrder(t, listed, initial)
	shared := []domain.GroupUpstreamBindingInput{{UpstreamID: first.ID, Enabled: false}}
	bindings, err = st.ReplaceGroupUpstreams(ctx, groupTwo.ID, shared)
	if err != nil {
		t.Fatal(err)
	}
	requireGroupUpstreamOrder(t, bindings, shared)
	locations, err := st.UpstreamGroups(ctx)
	if err != nil || len(locations) != 3 || len(locations[first.ID]) != 2 ||
		locations[first.ID][0].ID != groupOne.ID || locations[first.ID][1].ID != groupTwo.ID ||
		len(locations[second.ID]) != 1 || locations[second.ID][0].ID != groupOne.ID || len(locations[third.ID]) != 0 {
		t.Fatalf("UpstreamGroups = %+v, %v", locations, err)
	}

	reordered := []domain.GroupUpstreamBindingInput{{UpstreamID: first.ID, Enabled: false}, {UpstreamID: second.ID, Enabled: true}}
	bindings, err = st.ReplaceGroupUpstreams(ctx, groupOne.ID, reordered)
	if err != nil {
		t.Fatal(err)
	}
	requireGroupUpstreamOrder(t, bindings, reordered)

	_, err = st.ReplaceGroupUpstreams(ctx, groupOne.ID, nil)
	requireStoreError(t, err, apperr.InvalidRequest, "bindings")
	_, err = st.ReplaceGroupUpstreams(ctx, groupOne.ID, []domain.GroupUpstreamBindingInput{{Enabled: true}})
	requireStoreError(t, err, apperr.InvalidRequest, "bindings[0].upstream_id")
	_, err = st.ReplaceGroupUpstreams(ctx, groupOne.ID, []domain.GroupUpstreamBindingInput{{UpstreamID: first.ID}, {UpstreamID: first.ID}})
	requireStoreError(t, err, apperr.InvalidRequest, "bindings[1].upstream_id")
	_, err = st.ReplaceGroupUpstreams(ctx, groupOne.ID, []domain.GroupUpstreamBindingInput{{UpstreamID: second.ID}, {UpstreamID: "missing-upstream"}})
	requireStoreError(t, err, apperr.InvalidRequest, "bindings[1].upstream_id")
	_, err = st.ReplaceGroupUpstreams(ctx, "missing-group", []domain.GroupUpstreamBindingInput{})
	requireStoreError(t, err, apperr.NotFound, "")
	_, err = st.ListGroupUpstreams(ctx, "missing-group")
	requireStoreError(t, err, apperr.NotFound, "")

	afterFailure, err := st.ListGroupUpstreams(ctx, groupOne.ID)
	if err != nil {
		t.Fatal(err)
	}
	requireGroupUpstreamOrder(t, afterFailure, reordered)
	cleared, err := st.ReplaceGroupUpstreams(ctx, groupOne.ID, []domain.GroupUpstreamBindingInput{})
	if err != nil || len(cleared) != 0 {
		t.Fatalf("clear bindings = %+v, %v", cleared, err)
	}
	if _, err := st.GetUpstream(ctx, first.ID); err != nil {
		t.Fatalf("clearing bindings deleted upstream: %v", err)
	}
	remaining, err := st.ListGroupUpstreams(ctx, groupTwo.ID)
	if err != nil {
		t.Fatal(err)
	}
	requireGroupUpstreamOrder(t, remaining, shared)
}

func TestDownstreamGroupBindingsOrderSharingValidationAndRollback(t *testing.T) {
	ctx := context.Background()
	st := testenv.Store(t)
	downstreamOne := createTestDownstream(t, st, "one.public")
	downstreamTwo := createTestDownstream(t, st, "two.public")
	groupOne := createTestGroup(t, st, "group one")
	groupTwo := createTestGroup(t, st, "group two")
	groupThree := createTestGroup(t, st, "group three")

	initial := []domain.DownstreamGroupBindingInput{{GroupID: groupTwo.ID, Enabled: false}, {GroupID: groupOne.ID, Enabled: true}}
	bindings, err := st.ReplaceDownstreamGroups(ctx, downstreamOne.ID, initial)
	if err != nil {
		t.Fatal(err)
	}
	requireDownstreamGroupOrder(t, bindings, initial)
	listed, err := st.ListDownstreamGroups(ctx, downstreamOne.ID)
	if err != nil {
		t.Fatal(err)
	}
	requireDownstreamGroupOrder(t, listed, initial)
	shared := []domain.DownstreamGroupBindingInput{{GroupID: groupOne.ID, Enabled: false}}
	bindings, err = st.ReplaceDownstreamGroups(ctx, downstreamTwo.ID, shared)
	if err != nil {
		t.Fatal(err)
	}
	requireDownstreamGroupOrder(t, bindings, shared)

	reordered := []domain.DownstreamGroupBindingInput{{GroupID: groupOne.ID, Enabled: false}, {GroupID: groupTwo.ID, Enabled: true}}
	bindings, err = st.ReplaceDownstreamGroups(ctx, downstreamOne.ID, reordered)
	if err != nil {
		t.Fatal(err)
	}
	requireDownstreamGroupOrder(t, bindings, reordered)

	_, err = st.ReplaceDownstreamGroups(ctx, downstreamOne.ID, nil)
	requireStoreError(t, err, apperr.InvalidRequest, "bindings")
	_, err = st.ReplaceDownstreamGroups(ctx, downstreamOne.ID, []domain.DownstreamGroupBindingInput{{Enabled: true}})
	requireStoreError(t, err, apperr.InvalidRequest, "bindings[0].group_id")
	_, err = st.ReplaceDownstreamGroups(ctx, downstreamOne.ID, []domain.DownstreamGroupBindingInput{{GroupID: groupOne.ID}, {GroupID: groupOne.ID}})
	requireStoreError(t, err, apperr.InvalidRequest, "bindings[1].group_id")
	_, err = st.ReplaceDownstreamGroups(ctx, downstreamOne.ID, []domain.DownstreamGroupBindingInput{{GroupID: groupTwo.ID}, {GroupID: "missing-group"}})
	requireStoreError(t, err, apperr.InvalidRequest, "bindings[1].group_id")
	_, err = st.ReplaceDownstreamGroups(ctx, "missing-downstream", []domain.DownstreamGroupBindingInput{})
	requireStoreError(t, err, apperr.NotFound, "")
	_, err = st.ListDownstreamGroups(ctx, "missing-downstream")
	requireStoreError(t, err, apperr.NotFound, "")

	afterFailure, err := st.ListDownstreamGroups(ctx, downstreamOne.ID)
	if err != nil {
		t.Fatal(err)
	}
	requireDownstreamGroupOrder(t, afterFailure, reordered)
	cleared, err := st.ReplaceDownstreamGroups(ctx, downstreamOne.ID, []domain.DownstreamGroupBindingInput{})
	if err != nil || len(cleared) != 0 {
		t.Fatalf("clear bindings = %+v, %v", cleared, err)
	}
	for _, group := range []domain.Group{groupOne, groupTwo, groupThree} {
		if _, err := st.GetGroup(ctx, group.ID); err != nil {
			t.Fatalf("clearing downstream bindings deleted group %s: %v", group.ID, err)
		}
	}
	remaining, err := st.ListDownstreamGroups(ctx, downstreamTwo.ID)
	if err != nil {
		t.Fatal(err)
	}
	requireDownstreamGroupOrder(t, remaining, shared)
}

func TestDeleteTopologyPreservesUpstreamsAndUpstreamDeleteCascades(t *testing.T) {
	ctx := context.Background()
	st := testenv.Store(t)
	groupOne := createTestGroup(t, st, "delete group one")
	groupTwo := createTestGroup(t, st, "delete group two")
	downstreamOne := createTestDownstream(t, st, "delete-one.public")
	downstreamTwo := createTestDownstream(t, st, "delete-two.public")
	shared := createTestUpstream(t, st, testUpstreamInput("shared", domain.OpenAIChat))
	other := createTestUpstream(t, st, testUpstreamInput("other", domain.Anthropic))
	if _, err := st.ReplaceGroupUpstreams(ctx, groupOne.ID, []domain.GroupUpstreamBindingInput{{UpstreamID: shared.ID, Enabled: true}, {UpstreamID: other.ID, Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ReplaceGroupUpstreams(ctx, groupTwo.ID, []domain.GroupUpstreamBindingInput{{UpstreamID: shared.ID, Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ReplaceDownstreamGroups(ctx, downstreamOne.ID, []domain.DownstreamGroupBindingInput{{GroupID: groupOne.ID, Enabled: true}, {GroupID: groupTwo.ID, Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ReplaceDownstreamGroups(ctx, downstreamTwo.ID, []domain.DownstreamGroupBindingInput{{GroupID: groupOne.ID, Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, upstream := range []domain.Upstream{shared, other} {
		if _, err := st.Pool().Exec(ctx, `INSERT INTO upstream_runtime
			(upstream_id, consecutive_failures, input_tokens, output_tokens, cache_read_tokens, request_count, updated_at)
			VALUES ($1, 2, 3, 4, 5, 6, $2)`, upstream.ID, now); err != nil {
			t.Fatal(err)
		}
	}

	if err := st.DeleteGroup(ctx, groupOne.ID); err != nil {
		t.Fatal(err)
	}
	requireStoreError(t, st.DeleteGroup(ctx, groupOne.ID), apperr.NotFound, "")
	for _, upstream := range []domain.Upstream{shared, other} {
		if _, err := st.GetUpstream(ctx, upstream.ID); err != nil {
			t.Fatalf("group delete removed upstream %s: %v", upstream.ID, err)
		}
		if count := countStoreRows(t, st, `SELECT count(*) FROM upstream_runtime WHERE upstream_id = $1`, upstream.ID); count != 1 {
			t.Fatalf("group delete removed runtime for %s: count=%d", upstream.ID, count)
		}
	}
	if count := countStoreRows(t, st, `SELECT count(*) FROM group_upstreams WHERE group_id = $1`, groupOne.ID); count != 0 {
		t.Fatalf("deleted group retains %d upstream bindings", count)
	}
	if count := countStoreRows(t, st, `SELECT count(*) FROM downstream_groups WHERE group_id = $1`, groupOne.ID); count != 0 {
		t.Fatalf("deleted group retains %d downstream bindings", count)
	}
	remaining, err := st.ListDownstreamGroups(ctx, downstreamOne.ID)
	if err != nil || len(remaining) != 1 || remaining[0].GroupID != groupTwo.ID || remaining[0].Position != 1 {
		t.Fatalf("remaining downstream bindings = %+v, %v", remaining, err)
	}
	empty, err := st.ListDownstreamGroups(ctx, downstreamTwo.ID)
	if err != nil || len(empty) != 0 {
		t.Fatalf("downstream with deleted group = %+v, %v", empty, err)
	}

	if err := st.DeleteDownstream(ctx, downstreamOne.ID); err != nil {
		t.Fatal(err)
	}
	requireStoreError(t, st.DeleteDownstream(ctx, downstreamOne.ID), apperr.NotFound, "")
	if _, err := st.GetGroup(ctx, groupTwo.ID); err != nil {
		t.Fatalf("downstream delete removed group: %v", err)
	}
	if _, err := st.GetUpstream(ctx, shared.ID); err != nil {
		t.Fatalf("downstream delete removed upstream: %v", err)
	}
	if count := countStoreRows(t, st, `SELECT count(*) FROM upstream_runtime WHERE upstream_id = $1`, shared.ID); count != 1 {
		t.Fatalf("downstream delete removed runtime: count=%d", count)
	}

	if err := st.DeleteUpstream(ctx, shared.ID); err != nil {
		t.Fatal(err)
	}
	requireStoreError(t, st.DeleteUpstream(ctx, shared.ID), apperr.NotFound, "")
	if count := countStoreRows(t, st, `SELECT count(*) FROM group_upstreams WHERE upstream_id = $1`, shared.ID); count != 0 {
		t.Fatalf("upstream delete retains %d group bindings", count)
	}
	if count := countStoreRows(t, st, `SELECT count(*) FROM upstream_runtime WHERE upstream_id = $1`, shared.ID); count != 0 {
		t.Fatalf("upstream delete retains %d runtime rows", count)
	}
	if _, err := st.GetUpstream(ctx, other.ID); err != nil {
		t.Fatalf("deleting one upstream removed another: %v", err)
	}
	if count := countStoreRows(t, st, `SELECT count(*) FROM upstream_runtime WHERE upstream_id = $1`, other.ID); count != 1 {
		t.Fatalf("deleting one upstream removed another runtime: count=%d", count)
	}
}

func TestRouteUsesDownstreamGroupAndUpstreamPositions(t *testing.T) {
	ctx := context.Background()
	st := testenv.Store(t)
	groupA := createTestGroup(t, st, "aaa-group")
	groupZ := createTestGroup(t, st, "zzz-group")
	upstreamA := createTestUpstream(t, st, testUpstreamInput("aaa-upstream", domain.OpenAIChat))
	upstreamM := createTestUpstream(t, st, testUpstreamInput("mmm-upstream", domain.OpenAIResponses))
	upstreamZ := createTestUpstream(t, st, testUpstreamInput("zzz-upstream", domain.Anthropic))
	downstream := createTestDownstream(t, st, "public.model")
	createTestDownstream(t, st, "a-empty.model")

	groupZUpstreams := []domain.GroupUpstreamBindingInput{{UpstreamID: upstreamZ.ID, Enabled: false}, {UpstreamID: upstreamA.ID, Enabled: true}}
	if _, err := st.ReplaceGroupUpstreams(ctx, groupZ.ID, groupZUpstreams); err != nil {
		t.Fatal(err)
	}
	groupAUpstreams := []domain.GroupUpstreamBindingInput{{UpstreamID: upstreamM.ID, Enabled: false}}
	if _, err := st.ReplaceGroupUpstreams(ctx, groupA.ID, groupAUpstreams); err != nil {
		t.Fatal(err)
	}
	downstreamGroups := []domain.DownstreamGroupBindingInput{{GroupID: groupZ.ID, Enabled: false}, {GroupID: groupA.ID, Enabled: true}}
	if _, err := st.ReplaceDownstreamGroups(ctx, downstream.ID, downstreamGroups); err != nil {
		t.Fatal(err)
	}

	route, err := st.Route(ctx, downstream.Name)
	if err != nil || route.Downstream.ID != downstream.ID || len(route.Groups) != 2 {
		t.Fatalf("Route = %+v, %v", route, err)
	}
	if route.Groups[0].Group.ID != groupZ.ID || route.Groups[0].Position != 0 || route.Groups[0].Enabled ||
		route.Groups[1].Group.ID != groupA.ID || route.Groups[1].Position != 1 || !route.Groups[1].Enabled {
		t.Fatalf("group route order = %+v", route.Groups)
	}
	if len(route.Groups[0].Upstreams) != 2 || route.Groups[0].Upstreams[0].Upstream.ID != upstreamZ.ID ||
		route.Groups[0].Upstreams[0].Position != 0 || route.Groups[0].Upstreams[0].Enabled ||
		route.Groups[0].Upstreams[1].Upstream.ID != upstreamA.ID || route.Groups[0].Upstreams[1].Position != 1 ||
		!route.Groups[0].Upstreams[1].Enabled || len(route.Groups[1].Upstreams) != 1 ||
		route.Groups[1].Upstreams[0].Upstream.ID != upstreamM.ID || route.Groups[1].Upstreams[0].Enabled {
		t.Fatalf("upstream route order = %+v", route.Groups)
	}
	byID, err := st.RouteByID(ctx, downstream.ID)
	if err != nil || !reflect.DeepEqual(byID, route) {
		t.Fatalf("RouteByID = %+v, %v; want %+v", byID, err, route)
	}
	routes, err := st.Routes(ctx)
	if err != nil || len(routes) != 2 || routes[0].Downstream.Name != "a-empty.model" || routes[0].Groups == nil ||
		len(routes[0].Groups) != 0 || routes[1].Downstream.ID != downstream.ID {
		t.Fatalf("Routes = %+v, %v", routes, err)
	}
	_, err = st.Route(ctx, "missing.model")
	requireStoreError(t, err, apperr.NotFound, "")
	_, err = st.RouteByID(ctx, "missing-downstream")
	requireStoreError(t, err, apperr.NotFound, "")
}

func TestOpenUpgradesLegacyPGMembersWithParamsAndRuntime(t *testing.T) {
	ctx := context.Background()
	baseDSN := testenv.DSN(t)
	schemaName := testenv.SchemaName() + "_legacy_upgrade"
	quotedSchema := pgx.Identifier{schemaName}.Sanitize()
	admin, err := pgx.Connect(ctx, baseDSN)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, `DROP SCHEMA IF EXISTS `+quotedSchema+` CASCADE`); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, `CREATE SCHEMA `+quotedSchema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		conn, err := pgx.Connect(context.Background(), baseDSN)
		if err != nil {
			t.Errorf("connect for legacy schema cleanup: %v", err)
			return
		}
		defer conn.Close(context.Background())
		if _, err := conn.Exec(context.Background(), `DROP SCHEMA IF EXISTS `+quotedSchema+` CASCADE`); err != nil {
			t.Errorf("drop legacy schema: %v", err)
		}
	})
	if _, err := admin.Exec(ctx, `SET search_path TO `+quotedSchema); err != nil {
		t.Fatal(err)
	}

	// Deliberately create only the old PG schema. Store.Open has not run in this
	// isolated schema, so the upgrade cannot pass by pre-creating new tables.
	const legacyDDL = `
CREATE TABLE groups (
    id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE, note TEXT NOT NULL DEFAULT '',
    enabled BOOLEAN NOT NULL, created_at TIMESTAMPTZ NOT NULL, updated_at TIMESTAMPTZ NOT NULL
);
CREATE TABLE members (
    id TEXT PRIMARY KEY, group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    name TEXT NOT NULL, protocol TEXT NOT NULL, base_url TEXT NOT NULL,
    api_key TEXT NOT NULL DEFAULT '', native_model TEXT NOT NULL,
    headers_json JSONB NOT NULL DEFAULT '{}'::jsonb, enabled BOOLEAN NOT NULL,
    position INTEGER NOT NULL, created_at TIMESTAMPTZ NOT NULL, updated_at TIMESTAMPTZ NOT NULL,
    defaults JSONB NOT NULL DEFAULT '{}'::jsonb, overrides JSONB NOT NULL DEFAULT '{}'::jsonb,
    strip JSONB NOT NULL DEFAULT '[]'::jsonb, UNIQUE(group_id, name)
);
CREATE TABLE member_runtime (
    member_id TEXT PRIMARY KEY REFERENCES members(id) ON DELETE CASCADE,
    cooling_until TIMESTAMPTZ, consecutive_failures INTEGER NOT NULL DEFAULT 0,
    input_tokens BIGINT NOT NULL DEFAULT 0, output_tokens BIGINT NOT NULL DEFAULT 0,
    cache_read_tokens BIGINT NOT NULL DEFAULT 0, request_count BIGINT NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL
);`
	if _, err := admin.Exec(ctx, legacyDDL); err != nil {
		t.Fatalf("create legacy schema: %v", err)
	}

	const (
		groupOneID = "11111111-1111-4111-8111-111111111111"
		groupTwoID = "22222222-2222-4222-8222-222222222222"
		memberOne  = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		memberTwo  = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	)
	createdAt := time.Date(2025, 1, 2, 3, 4, 5, 123456000, time.UTC)
	updatedAt := time.Date(2025, 2, 3, 4, 5, 6, 654321000, time.UTC)
	coolingUntil := time.Date(2026, 3, 4, 5, 6, 7, 123456000, time.UTC)
	for _, group := range []struct {
		id, name, note string
		enabled        bool
	}{{groupOneID, "legacy.model", "legacy note 世界", true}, {groupTwoID, "legacy-empty", "", false}} {
		if _, err := admin.Exec(ctx, `INSERT INTO groups (id, name, note, enabled, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6)`, group.id, group.name, group.note, group.enabled, createdAt, updatedAt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := admin.Exec(ctx, `INSERT INTO members
		(id, group_id, name, protocol, base_url, api_key, native_model, headers_json,
		 enabled, position, created_at, updated_at, defaults, overrides, strip)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb, $9, $10, $11, $12, $13::jsonb, $14::jsonb, $15::jsonb)`,
		memberOne, groupOneID, "legacy first", "openai_chat", "https://legacy.example/prefix/", "legacy-secret", "legacy-native",
		`{"X-Legacy":"yes"}`, true, 9, createdAt, updatedAt,
		`{"temperature":0.25,"big":9007199254740993,"nested":[1,"two"]}`, `{"top_p":0.75}`, `["metadata.remove","old"]`); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, `INSERT INTO members
		(id, group_id, name, protocol, base_url, api_key, native_model, headers_json,
		 enabled, position, created_at, updated_at, defaults, overrides, strip)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb, $9, $10, $11, $12, $13::jsonb, $14::jsonb, $15::jsonb)`,
		memberTwo, groupOneID, "legacy second", "anthropic", "https://second.example", "", "second-native",
		`{}`, false, 2, createdAt, updatedAt, `{}`, `{}`, `[]`); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, `INSERT INTO member_runtime
		(member_id, cooling_until, consecutive_failures, input_tokens, output_tokens, cache_read_tokens, request_count, updated_at)
		VALUES ($1, $2, 4, 100, 200, 300, 400, $3)`, memberOne, coolingUntil, updatedAt); err != nil {
		t.Fatal(err)
	}
	if err := admin.Close(ctx); err != nil {
		t.Fatal(err)
	}

	legacyURL, err := url.Parse(baseDSN)
	if err != nil {
		t.Fatal(err)
	}
	query := legacyURL.Query()
	query.Set("search_path", schemaName)
	legacyURL.RawQuery = query.Encode()
	legacyDSN := legacyURL.String()
	st, err := store.Open(ctx, legacyDSN)
	if err != nil {
		t.Fatalf("open legacy PG schema: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	groups, err := st.ListGroups(ctx)
	if err != nil || len(groups) != 2 {
		t.Fatalf("migrated groups = %+v, %v", groups, err)
	}
	downstreams, err := st.ListDownstreams(ctx)
	if err != nil || len(downstreams) != 2 {
		t.Fatalf("generated downstreams = %+v, %v", downstreams, err)
	}
	for _, id := range []string{groupOneID, groupTwoID} {
		group, err := st.GetGroup(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		downstream, err := st.GetDownstream(ctx, id)
		if err != nil || downstream.ID != group.ID || downstream.Name != group.Name || downstream.Note != group.Note ||
			downstream.Enabled != group.Enabled || !downstream.CreatedAt.Equal(group.CreatedAt) || !downstream.UpdatedAt.Equal(group.UpdatedAt) {
			t.Fatalf("same-ID downstream = %+v, %v; group = %+v", downstream, err, group)
		}
		bindings, err := st.ListDownstreamGroups(ctx, id)
		if err != nil || len(bindings) != 1 || bindings[0].GroupID != id || bindings[0].Group.ID != id ||
			bindings[0].Position != 0 || !bindings[0].Enabled {
			t.Fatalf("generated downstream binding = %+v, %v", bindings, err)
		}
	}

	first, err := st.GetUpstream(ctx, memberOne)
	if err != nil || first.ID != memberOne || first.APIKey != "legacy-secret" || first.Name != "legacy first" ||
		first.BaseURL != "https://legacy.example/prefix/" || first.Headers["X-Legacy"] != "yes" || !first.Enabled ||
		!first.CreatedAt.Equal(createdAt) || !first.UpdatedAt.Equal(updatedAt) {
		t.Fatalf("migrated first upstream = %+v, %v", first, err)
	}
	wantDefaults := map[string]any{"temperature": json.Number("0.25"), "big": json.Number("9007199254740993"), "nested": []any{json.Number("1"), "two"}}
	wantOverrides := map[string]any{"top_p": json.Number("0.75")}
	if !reflect.DeepEqual(first.Defaults, wantDefaults) || !reflect.DeepEqual(first.Overrides, wantOverrides) ||
		!reflect.DeepEqual(first.Strip, []string{"metadata.remove", "old"}) {
		t.Fatalf("migrated parameters = %+v", first)
	}
	second, err := st.GetUpstream(ctx, memberTwo)
	if err != nil || second.APIKey != "" || second.Enabled || second.Defaults == nil || second.Overrides == nil || second.Strip == nil {
		t.Fatalf("migrated second upstream = %+v, %v", second, err)
	}
	upstreamBindings, err := st.ListGroupUpstreams(ctx, groupOneID)
	if err != nil || len(upstreamBindings) != 2 || upstreamBindings[0].UpstreamID != memberTwo || upstreamBindings[0].Position != 2 ||
		upstreamBindings[1].UpstreamID != memberOne || upstreamBindings[1].Position != 9 || !upstreamBindings[0].Enabled || !upstreamBindings[1].Enabled {
		t.Fatalf("migrated group/upstream bindings = %+v, %v", upstreamBindings, err)
	}
	route, err := st.Route(ctx, "legacy.model")
	if err != nil || route.Downstream.ID != groupOneID || len(route.Groups) != 1 || route.Groups[0].Group.ID != groupOneID ||
		len(route.Groups[0].Upstreams) != 2 || route.Groups[0].Upstreams[0].Upstream.ID != memberTwo || route.Groups[0].Upstreams[1].Upstream.APIKey != "legacy-secret" {
		t.Fatalf("migrated route = %+v, %v", route, err)
	}

	var state domain.Runtime
	if err := st.Pool().QueryRow(ctx, `SELECT upstream_id, cooling_until, consecutive_failures,
		input_tokens, output_tokens, cache_read_tokens, request_count, updated_at FROM upstream_runtime WHERE upstream_id = $1`, memberOne).
		Scan(&state.UpstreamID, &state.CoolingUntil, &state.ConsecutiveFailures, &state.Usage.InputTokens,
			&state.Usage.OutputTokens, &state.Usage.CacheReadTokens, &state.Usage.RequestCount, &state.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	if state.UpstreamID != memberOne || state.CoolingUntil == nil || !state.CoolingUntil.Equal(coolingUntil) ||
		state.ConsecutiveFailures != 4 || state.Usage != (domain.Usage{InputTokens: 100, OutputTokens: 200, CacheReadTokens: 300, RequestCount: 400}) ||
		!state.UpdatedAt.Equal(updatedAt) {
		t.Fatalf("migrated runtime = %+v", state)
	}
	for _, oldTable := range []string{"members", "member_runtime"} {
		var regclass *string
		if err := st.Pool().QueryRow(ctx, `SELECT to_regclass($1)`, oldTable).Scan(&regclass); err != nil {
			t.Fatal(err)
		}
		if regclass != nil {
			t.Fatalf("legacy table %s still exists as %s", oldTable, *regclass)
		}
	}

	again, err := store.Open(ctx, legacyDSN)
	if err != nil {
		t.Fatalf("second Open after upgrade: %v", err)
	}
	t.Cleanup(func() { _ = again.Close() })
	if count := countStoreRows(t, again, `SELECT count(*) FROM upstreams`); count != 2 {
		t.Fatalf("second Open duplicated upstreams: %d", count)
	}
	if count := countStoreRows(t, again, `SELECT count(*) FROM downstreams`); count != 2 {
		t.Fatalf("second Open duplicated downstreams: %d", count)
	}
	if count := countStoreRows(t, again, `SELECT count(*) FROM group_upstreams`); count != 2 {
		t.Fatalf("second Open duplicated group/upstream bindings: %d", count)
	}
	if count := countStoreRows(t, again, `SELECT count(*) FROM downstream_groups`); count != 2 {
		t.Fatalf("second Open duplicated downstream/group bindings: %d", count)
	}
	if count := countStoreRows(t, again, `SELECT count(*) FROM upstream_runtime`); count != 1 {
		t.Fatalf("second Open duplicated runtime: %d", count)
	}
}
