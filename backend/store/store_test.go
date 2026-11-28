package store_test

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/store"
)

func openTest(t *testing.T) *store.Store { return testenv.Store(t) }

func createGroup(t *testing.T, st *store.Store) domain.Group {
	t.Helper()
	group, err := st.CreateGroup(context.Background(), "public-model", "note", true)
	if err != nil {
		t.Fatal(err)
	}
	return group
}

func key(value string) *string { return &value }

func input(name string, protocol domain.Protocol) domain.MemberInput {
	return domain.MemberInput{Name: name, Protocol: protocol, BaseURL: "https://example.test/prefix/", NativeModel: "native", Headers: map[string]string{}, Enabled: true}
}

func TestGroupCRUDValidationAndRestartPersistence(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	group := createGroup(t, st)
	if _, err := st.CreateGroup(ctx, "bad name", "", true); err == nil {
		t.Fatal("invalid public name accepted")
	}
	if _, err := st.CreateGroup(ctx, group.Name, "", true); err == nil || apperr.Status(apperr.From(err).Code) != 409 {
		t.Fatalf("duplicate group error = %v", err)
	}
	updated, err := st.UpdateGroup(ctx, group.ID, "renamed.model", "new", false)
	if err != nil || updated.Name != "renamed.model" || updated.Enabled || !updated.CreatedAt.Equal(group.CreatedAt) {
		t.Fatalf("update = %+v, %v", updated, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = testenv.Open(t)
	persisted, err := st.GetGroupByName(ctx, "renamed.model")
	if err != nil || persisted.ID != group.ID || persisted.Note != "new" {
		t.Fatalf("persisted = %+v, %v", persisted, err)
	}
}

func TestReplaceMembersOrderingKeySemanticsAndNameSwap(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	group := createGroup(t, st)
	first := input("first", domain.OpenAIChat)
	first.APIKey = key("first-secret")
	second := input("second", domain.Anthropic)
	members, err := st.ReplaceMembers(ctx, group.ID, []domain.MemberInput{first, second})
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != 2 || members[0].Position != 0 || members[1].Position != 1 || members[0].APIKey != "first-secret" || members[1].APIKey != "" {
		t.Fatalf("created members = %+v", members)
	}
	read, _ := json.Marshal(members[0].Read())
	if string(read) == "" || contains(read, "first-secret") || contains(read, "api_key\"") {
		t.Fatalf("read DTO leaks key: %s", read)
	}
	first = input("second", domain.OpenAIResponses)
	first.ID = members[0].ID
	second = input("first", domain.Anthropic)
	second.ID = members[1].ID
	second.APIKey = key("")
	reordered, err := st.ReplaceMembers(ctx, group.ID, []domain.MemberInput{second, first})
	if err != nil {
		t.Fatal(err)
	}
	if reordered[0].ID != members[1].ID || reordered[1].ID != members[0].ID || reordered[1].APIKey != "first-secret" || reordered[1].Name != "second" {
		t.Fatalf("replacement = %+v", reordered)
	}
	cleared := input("second", domain.OpenAIResponses)
	cleared.ID = members[0].ID
	cleared.APIKey = key("")
	other := input("first", domain.Anthropic)
	other.ID = members[1].ID
	reordered, err = st.ReplaceMembers(ctx, group.ID, []domain.MemberInput{other, cleared})
	if err != nil || reordered[1].APIKey != "" {
		t.Fatalf("explicit key clear failed: %+v, %v", reordered, err)
	}
}

func TestMemberParamsRoundTripUpdateAndEmptyDefaults(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	group := createGroup(t, st)
	configured := input("configured", domain.OpenAIChat)
	configured.Defaults = map[string]any{"temperature": json.Number("0.2"), "integer": json.Number("9007199254740993"), "nested": map[string]any{"items": []any{json.Number("1"), "two"}}}
	configured.Overrides = map[string]any{"top_p": json.Number("0.8")}
	configured.Strip = []string{"metadata.remove", "obsolete"}
	empty := input("empty", domain.Anthropic)
	created, err := st.ReplaceMembers(ctx, group.ID, []domain.MemberInput{configured, empty})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(created[0].Defaults, configured.Defaults) || !reflect.DeepEqual(created[0].Overrides, configured.Overrides) || !reflect.DeepEqual(created[0].Strip, configured.Strip) {
		t.Fatalf("parameter round trip = %+v", created[0])
	}
	if created[1].Defaults == nil || created[1].Overrides == nil || created[1].Strip == nil || len(created[1].Defaults) != 0 || len(created[1].Overrides) != 0 || len(created[1].Strip) != 0 {
		t.Fatalf("empty parameter defaults = %+v", created[1])
	}
	stored, err := st.GetMember(ctx, created[0].ID)
	if err != nil || !reflect.DeepEqual(stored.Defaults, configured.Defaults) {
		t.Fatalf("GetMember parameters = %+v, %v", stored, err)
	}
	locations, err := st.ListMembersWithGroups(ctx)
	if err != nil || len(locations) != 2 || !reflect.DeepEqual(locations[0].Member.Defaults, configured.Defaults) {
		t.Fatalf("ListMembersWithGroups parameters = %+v, %v", locations, err)
	}

	updatedInput := input("configured", domain.OpenAIResponses)
	updatedInput.ID = created[0].ID
	updatedInput.Defaults = map[string]any{"replacement": true}
	updatedInput.Overrides = map[string]any{"integer": json.Number("7")}
	updatedInput.Strip = []string{"new.path"}
	emptyInput := input("empty", domain.Anthropic)
	emptyInput.ID = created[1].ID
	updated, err := st.ReplaceMembers(ctx, group.ID, []domain.MemberInput{updatedInput, emptyInput})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(updated[0].Defaults, updatedInput.Defaults) || !reflect.DeepEqual(updated[0].Overrides, updatedInput.Overrides) || !reflect.DeepEqual(updated[0].Strip, updatedInput.Strip) {
		t.Fatalf("updated parameters = %+v", updated[0])
	}
}

func TestOpenAddsMemberParamsColumnsToExistingSchema(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	group := createGroup(t, st)
	created, err := st.ReplaceMembers(ctx, group.ID, []domain.MemberInput{input("legacy", domain.OpenAIChat)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Pool().Exec(ctx, `ALTER TABLE members DROP COLUMN defaults, DROP COLUMN overrides, DROP COLUMN strip`); err != nil {
		t.Fatal(err)
	}
	reopened := testenv.Open(t)
	member, err := reopened.GetMember(ctx, created[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if member.Defaults == nil || member.Overrides == nil || member.Strip == nil || len(member.Defaults) != 0 || len(member.Overrides) != 0 || len(member.Strip) != 0 {
		t.Fatalf("legacy row did not receive empty parameters: %+v", member)
	}
	// A second startup proves CREATE plus ALTER remains idempotent.
	_ = testenv.Open(t)
}

func TestReplaceValidationRollsBackWholeDraft(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	group := createGroup(t, st)
	original := input("original", domain.OpenAIChat)
	original.APIKey = key("keep")
	if _, err := st.ReplaceMembers(ctx, group.ID, []domain.MemberInput{original}); err != nil {
		t.Fatal(err)
	}
	invalid := []domain.MemberInput{input("ok", domain.OpenAIChat), input("bad", "gemini")}
	if _, err := st.ReplaceMembers(ctx, group.ID, invalid); err == nil {
		t.Fatal("invalid protocol accepted")
	}
	members, _ := st.ListMembers(ctx, group.ID)
	if len(members) != 1 || members[0].Name != "original" || members[0].APIKey != "keep" {
		t.Fatalf("failed draft changed storage: %+v", members)
	}
	bad := input("bad", domain.OpenAIChat)
	bad.Headers = map[string]string{"aUtHoRiZaTiOn": "override"}
	if _, err := st.ReplaceMembers(ctx, group.ID, []domain.MemberInput{bad}); apperr.From(err).Field != "members[0].headers" {
		t.Fatalf("protected header error = %v", err)
	}
	for _, test := range []struct {
		field  string
		mutate func(*domain.MemberInput)
	}{
		{"defaults", func(m *domain.MemberInput) { m.Defaults = map[string]any{"bad": func() {}} }},
		{"overrides", func(m *domain.MemberInput) { m.Overrides = map[string]any{"bad": make(chan int)} }},
		{"strip", func(m *domain.MemberInput) { m.Strip = []string{"valid.path", "invalid..path"} }},
		{"strip", func(m *domain.MemberInput) { m.Strip = []string{""} }},
	} {
		candidate := input("bad-params", domain.OpenAIChat)
		test.mutate(&candidate)
		if _, err := st.ReplaceMembers(ctx, group.ID, []domain.MemberInput{candidate}); apperr.From(err).Field != "members[0]."+test.field {
			t.Fatalf("invalid %s error = %v", test.field, err)
		}
		members, _ := st.ListMembers(ctx, group.ID)
		if len(members) != 1 || members[0].Name != "original" {
			t.Fatalf("invalid %s changed the whole draft: %+v", test.field, members)
		}
	}
	for _, mutate := range []func(*domain.MemberInput){
		func(m *domain.MemberInput) { m.BaseURL = "ftp://example.test" },
		func(m *domain.MemberInput) { m.BaseURL = "https://user:pass@example.test" },
		func(m *domain.MemberInput) { m.NativeModel = " " },
	} {
		candidate := input("bad", domain.OpenAIChat)
		mutate(&candidate)
		if _, err := st.ReplaceMembers(ctx, group.ID, []domain.MemberInput{candidate}); err == nil {
			t.Fatalf("invalid member accepted: %+v", candidate)
		}
	}
}

func TestGroupDeleteCascadesMembersAndRuntime(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	group := createGroup(t, st)
	members, err := st.ReplaceMembers(ctx, group.ID, []domain.MemberInput{input("one", domain.OpenAIChat)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Pool().Exec(ctx, `INSERT INTO member_runtime
		(member_id, consecutive_failures, input_tokens, output_tokens, cache_read_tokens, request_count, updated_at)
		VALUES ($1, 2, 3, 4, 5, 6, $2)`, members[0].ID, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteGroup(ctx, group.ID); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"members", "member_runtime"} {
		var count int
		if err := st.Pool().QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("%s count = %d, %v", table, count, err)
		}
	}
	if err := st.DeleteGroup(ctx, group.ID); apperr.From(err).Code != apperr.NotFound {
		t.Fatalf("second delete = %v", err)
	}
}

func contains(raw []byte, value string) bool {
	return len(raw) >= len(value) && string(raw) != "" && (string(raw) == value || len(value) == 0 || stringIndex(string(raw), value) >= 0)
}
func stringIndex(raw, value string) int {
	for i := 0; i+len(value) <= len(raw); i++ {
		if raw[i:i+len(value)] == value {
			return i
		}
	}
	return -1
}
