package store

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/domain"
)

func openTest(t *testing.T, path string) *Store {
	t.Helper()
	st, err := Open(context.Background(), path, "DELETE")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	return st
}

func createGroup(t *testing.T, st *Store) domain.Group {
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
	path := filepath.Join(t.TempDir(), "data", "relay.db")
	st := openTest(t, path)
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
	st = openTest(t, path)
	defer st.Close()
	persisted, err := st.GetGroupByName(ctx, "renamed.model")
	if err != nil || persisted.ID != group.ID || persisted.Note != "new" {
		t.Fatalf("persisted = %+v, %v", persisted, err)
	}
}

func TestReplaceMembersOrderingKeySemanticsAndNameSwap(t *testing.T) {
	ctx := context.Background()
	st := openTest(t, ":memory:")
	defer st.Close()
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
	first.ID = members[0].ID // swap names; omitted key must retain
	second = input("first", domain.Anthropic)
	second.ID = members[1].ID
	second.APIKey = key("") // explicit empty clears (it was already empty)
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

func TestReplaceValidationRollsBackWholeDraft(t *testing.T) {
	ctx := context.Background()
	st := openTest(t, ":memory:")
	defer st.Close()
	group := createGroup(t, st)
	original := input("original", domain.OpenAIChat)
	original.APIKey = key("keep")
	if _, err := st.ReplaceMembers(ctx, group.ID, []domain.MemberInput{original}); err != nil {
		t.Fatal(err)
	}
	invalid := []domain.MemberInput{
		input("ok", domain.OpenAIChat),
		func() domain.MemberInput { m := input("bad", "gemini"); return m }(),
	}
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
	st := openTest(t, ":memory:")
	defer st.Close()
	group := createGroup(t, st)
	members, err := st.ReplaceMembers(ctx, group.ID, []domain.MemberInput{input("one", domain.OpenAIChat)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx, `INSERT INTO member_runtime
		(member_id, consecutive_failures, input_tokens, output_tokens, cache_read_tokens, request_count, updated_at)
		VALUES (?, 2, 3, 4, 5, 6, '2026-01-01T00:00:00Z')`, members[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteGroup(ctx, group.ID); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"members", "member_runtime"} {
		var count int
		if err := st.DB().QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("%s count = %d, %v", table, count, err)
		}
	}
	if err := st.DeleteGroup(ctx, group.ID); !errors.Is(err, apperr.From(err)) || apperr.From(err).Code != apperr.NotFound {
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
