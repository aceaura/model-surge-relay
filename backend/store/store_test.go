package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/cache"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/store"
	"github.com/jackc/pgx/v5"
)

func testUpstreamInput(name string, protocol domain.Protocol) domain.UpstreamInput {
	return domain.UpstreamInput{
		Name: name, Protocol: protocol, BaseURL: "https://example.test/prefix/",
		NativeModel: "native-" + name, Headers: map[string]string{}, Enabled: true,
	}
}

func stringPointer(value string) *string { return &value }

// testStore is local until the shared testenv fixture is migrated by the
// integration owner. In particular, it never truncates legacy Group tables.
func testStore(t *testing.T, caches ...*cache.Cache) *store.Store {
	t.Helper()
	// A previous test binary may have left intentionally invalid old N:N data.
	// Reset only this test binary's private schema before Open runs its preflight.
	testenv.DSN(t)
	admin, err := pgx.Connect(context.Background(), os.Getenv("TEST_PG_DSN"))
	if err != nil {
		t.Fatalf("connect to reset store test schema: %v", err)
	}
	schema := pgx.Identifier{testenv.SchemaName()}.Sanitize()
	if _, err := admin.Exec(context.Background(), `DROP SCHEMA IF EXISTS `+schema+` CASCADE`); err != nil {
		_ = admin.Close(context.Background())
		t.Fatalf("reset store test schema: %v", err)
	}
	if err := admin.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	st := testenv.Open(t, caches...)
	if _, err := st.Pool().Exec(context.Background(), `TRUNCATE upstream_runtime, policy_cursors,
		downstreams, policy_upstreams, policies, upstreams CASCADE`); err != nil {
		t.Fatalf("truncate policy test tables: %v", err)
	}
	return st
}

func createTestUpstream(t *testing.T, st *store.Store, input domain.UpstreamInput) domain.Upstream {
	t.Helper()
	upstream, err := st.CreateUpstream(context.Background(), input)
	if err != nil {
		t.Fatalf("create upstream %q: %v", input.Name, err)
	}
	return upstream
}

func createTestPolicy(t *testing.T, st *store.Store, name string, upstreams ...domain.PolicyUpstreamBindingInput) domain.PolicyDetail {
	t.Helper()
	detail, err := st.CreatePolicy(context.Background(), domain.PolicyInput{
		Name: name, Note: "policy note", Enabled: len(upstreams) > 0, Mode: domain.StrategyFailover, Upstreams: upstreams,
	})
	if err != nil {
		t.Fatalf("create policy %q: %v", name, err)
	}
	return detail
}

func createTestDownstream(t *testing.T, st *store.Store, name, policyID string) domain.Downstream {
	t.Helper()
	downstream, err := st.CreateDownstream(context.Background(), name, "downstream note", true, policyID)
	if err != nil {
		t.Fatalf("create downstream %q: %v", name, err)
	}
	return downstream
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

func requirePolicyUpstreamOrder(t *testing.T, got []domain.PolicyUpstreamBinding, want []domain.PolicyUpstreamBindingInput) {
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

func TestUpstreamCRUDKeyTriStateJSONAndPersistence(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)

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
	st := testStore(t)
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

func TestPolicyAggregateCRUDOrderingCustomAndRollback(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	firstInput := testUpstreamInput("first", domain.OpenAIChat)
	firstInput.APIKey = stringPointer("policy-member-secret")
	first := createTestUpstream(t, st, firstInput)
	second := createTestUpstream(t, st, testUpstreamInput("second", domain.Anthropic))
	third := createTestUpstream(t, st, testUpstreamInput("third", domain.OpenAIResponses))
	initialMembers := []domain.PolicyUpstreamBindingInput{{UpstreamID: second.ID, Enabled: false}, {UpstreamID: first.ID, Enabled: true}}

	created, err := st.CreatePolicy(ctx, domain.PolicyInput{Name: "  primary / 华北  ", Note: "note", Enabled: true,
		Mode: domain.StrategyFailover, Upstreams: initialMembers})
	if err != nil {
		t.Fatal(err)
	}
	if created.ID == "" || created.Name != "primary / 华北" || created.Mode != domain.StrategyFailover || created.Custom != nil ||
		created.CreatedAt.IsZero() || !created.CreatedAt.Equal(created.UpdatedAt) {
		t.Fatalf("created policy = %+v", created)
	}
	requirePolicyUpstreamOrder(t, created.Upstreams, initialMembers)
	safeJSON, err := json.Marshal(created.Read())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(safeJSON), "policy-member-secret") || strings.Contains(string(safeJSON), `"api_key":`) ||
		!strings.Contains(string(safeJSON), `"api_key_configured":true`) {
		t.Fatalf("policy detail leaked member API key: %s", safeJSON)
	}
	_, err = st.CreatePolicy(ctx, domain.PolicyInput{Name: created.Name, Enabled: false, Mode: domain.StrategyFailover})
	requireStoreError(t, err, apperr.Conflict, "name")
	_, err = st.CreatePolicy(ctx, domain.PolicyInput{Name: "enabled-empty", Enabled: true, Mode: domain.StrategyFailover})
	requireStoreError(t, err, apperr.InvalidRequest, "upstreams")
	_, err = st.CreatePolicy(ctx, domain.PolicyInput{Name: "missing-member", Enabled: true, Mode: domain.StrategyFailover,
		Upstreams: []domain.PolicyUpstreamBindingInput{{UpstreamID: "missing", Enabled: true}}})
	requireStoreError(t, err, apperr.InvalidRequest, "upstreams[0].upstream_id")

	updatedMembers := []domain.PolicyUpstreamBindingInput{{UpstreamID: first.ID, Enabled: true}, {UpstreamID: third.ID, Enabled: false}}
	custom := &domain.CustomStrategy{Order: domain.OrderRoundRobin, MaxAttempts: 3,
		RetryOn: []domain.RetryCondition{domain.RetryTransport, domain.RetryStatus429, domain.RetryStatus5xx}}
	updated, err := st.UpdatePolicy(ctx, created.ID, domain.PolicyInput{Name: "custom primary", Note: "new note", Enabled: true,
		Mode: domain.StrategyCustom, Custom: custom, Upstreams: updatedMembers})
	if err != nil || !reflect.DeepEqual(updated.Custom, custom) || updated.Name != "custom primary" || updated.Note != "new note" ||
		!updated.CreatedAt.Equal(created.CreatedAt) || updated.UpdatedAt.Equal(created.UpdatedAt) {
		t.Fatalf("updated custom policy = %+v, %v", updated, err)
	}
	requirePolicyUpstreamOrder(t, updated.Upstreams, updatedMembers)
	stored, err := st.GetPolicy(ctx, created.ID)
	if err != nil || !reflect.DeepEqual(stored, updated) {
		t.Fatalf("GetPolicy = %+v, %v; want %+v", stored, err, updated)
	}

	// Both replacement members pass the preflight existence checks. The trigger
	// rejects the second INSERT, after the old bindings were already deleted.
	if _, err := st.Pool().Exec(ctx, `CREATE FUNCTION fail_second_policy_member_insert() RETURNS trigger
		LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.position = 1 THEN
				RAISE EXCEPTION 'forced second policy member insert failure';
			END IF;
			RETURN NEW;
		END
		$$;
		CREATE TRIGGER fail_second_policy_member_insert BEFORE INSERT ON policy_upstreams
		FOR EACH ROW EXECUTE FUNCTION fail_second_policy_member_insert()`); err != nil {
		t.Fatalf("install member failure trigger: %v", err)
	}
	t.Cleanup(func() {
		_, _ = st.Pool().Exec(context.Background(), `DROP TRIGGER IF EXISTS fail_second_policy_member_insert ON policy_upstreams;
			DROP FUNCTION IF EXISTS fail_second_policy_member_insert()`)
	})
	badUpdate := domain.PolicyInput{Name: "must roll back", Note: "bad", Enabled: true, Mode: domain.StrategyFailover,
		Upstreams: []domain.PolicyUpstreamBindingInput{{UpstreamID: second.ID, Enabled: true}, {UpstreamID: third.ID, Enabled: true}}}
	_, err = st.UpdatePolicy(ctx, created.ID, badUpdate)
	if err == nil || !strings.Contains(err.Error(), "forced second policy member insert failure") {
		t.Fatalf("second member INSERT error = %v", err)
	}
	afterFailure, err := st.GetPolicy(ctx, created.ID)
	if err != nil || !reflect.DeepEqual(afterFailure, updated) {
		t.Fatalf("post-DELETE aggregate failure changed old body or members: %+v, %v; want %+v", afterFailure, err, updated)
	}
	requirePolicyUpstreamOrder(t, afterFailure.Upstreams, updatedMembers)
	if _, err := st.Pool().Exec(ctx, `DROP TRIGGER fail_second_policy_member_insert ON policy_upstreams;
		DROP FUNCTION fail_second_policy_member_insert()`); err != nil {
		t.Fatalf("remove member failure trigger: %v", err)
	}

	downstream := createTestDownstream(t, st, "public.model", created.ID)
	if downstream.PolicyID != created.ID {
		t.Fatalf("downstream policy = %q", downstream.PolicyID)
	}
	summaries, err := st.ListPolicies(ctx)
	if err != nil || len(summaries) != 1 || summaries[0].ID != created.ID || summaries[0].Mode != domain.StrategyCustom ||
		summaries[0].UpstreamCount != 2 || summaries[0].DownstreamCount != 1 || !reflect.DeepEqual(summaries[0].Custom, custom) {
		t.Fatalf("policy summaries = %+v, %v", summaries, err)
	}
	locations, err := st.UpstreamPolicies(ctx)
	if err != nil || len(locations) != 3 || len(locations[first.ID]) != 1 || locations[first.ID][0].ID != created.ID ||
		len(locations[third.ID]) != 1 || len(locations[second.ID]) != 0 {
		t.Fatalf("UpstreamPolicies = %+v, %v", locations, err)
	}

	disabled, err := st.UpdatePolicy(ctx, created.ID, domain.PolicyInput{Name: "disabled empty", Enabled: false,
		Mode: domain.StrategyRoundRobin, Upstreams: nil})
	if err != nil || disabled.Upstreams == nil || len(disabled.Upstreams) != 0 || disabled.Custom != nil {
		t.Fatalf("disabled policy empty normalization = %+v, %v", disabled, err)
	}
	_, err = st.UpdatePolicy(ctx, "missing-policy", domain.PolicyInput{Name: "missing", Enabled: false, Mode: domain.StrategyFailover})
	requireStoreError(t, err, apperr.NotFound, "")
	_, err = st.GetPolicy(ctx, "missing-policy")
	requireStoreError(t, err, apperr.NotFound, "")
}

func TestDownstreamSinglePolicyReferenceAndDeleteSemantics(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	upstreamInput := testUpstreamInput("shared", domain.OpenAIChat)
	upstreamInput.APIKey = stringPointer("still-secret")
	upstream := createTestUpstream(t, st, upstreamInput)
	one := createTestPolicy(t, st, "one", domain.PolicyUpstreamBindingInput{UpstreamID: upstream.ID, Enabled: true})
	two := createTestPolicy(t, st, "two", domain.PolicyUpstreamBindingInput{UpstreamID: upstream.ID, Enabled: true})
	if _, err := st.Pool().Exec(ctx, `INSERT INTO policy_cursors (policy_id, protocol, next_offset) VALUES ($1, $2, 9)`, one.ID, domain.OpenAIChat); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Pool().Exec(ctx, `INSERT INTO upstream_runtime
		(upstream_id, consecutive_failures, input_tokens, request_count, updated_at) VALUES ($1, 2, 10, 3, $2)`, upstream.ID, time.Now()); err != nil {
		t.Fatal(err)
	}

	_, err := st.CreateDownstream(ctx, "missing-policy", "", true, "missing")
	requireStoreError(t, err, apperr.InvalidRequest, "policy_id")
	_, err = st.CreateDownstream(ctx, "empty-policy", "", true, "")
	requireStoreError(t, err, apperr.InvalidRequest, "policy_id")
	downstream := createTestDownstream(t, st, "public.model", one.ID)
	_, err = st.CreateDownstream(ctx, downstream.Name, "", true, one.ID)
	requireStoreError(t, err, apperr.Conflict, "name")
	updated, err := st.UpdateDownstream(ctx, downstream.ID, "renamed.model", "new note", false, two.ID)
	if err != nil || updated.PolicyID != two.ID || updated.Name != "renamed.model" || updated.Enabled || updated.Note != "new note" {
		t.Fatalf("UpdateDownstream = %+v, %v", updated, err)
	}
	_, err = st.UpdateDownstream(ctx, downstream.ID, "bad.model", "", true, "missing")
	requireStoreError(t, err, apperr.InvalidRequest, "policy_id")
	stored, err := st.GetDownstream(ctx, downstream.ID)
	if err != nil || !reflect.DeepEqual(stored, updated) {
		t.Fatalf("downstream changed after invalid policy update: %+v, %v", stored, err)
	}

	// Policy one is no longer referenced: only its own edges and cursor cascade.
	if err := st.DeletePolicy(ctx, one.ID); err != nil {
		t.Fatal(err)
	}
	if count := countStoreRows(t, st, `SELECT count(*) FROM policy_upstreams WHERE policy_id = $1`, one.ID); count != 0 {
		t.Fatalf("deleted policy retains %d members", count)
	}
	if count := countStoreRows(t, st, `SELECT count(*) FROM policy_cursors WHERE policy_id = $1`, one.ID); count != 0 {
		t.Fatalf("deleted policy retains %d cursors", count)
	}
	if _, err := st.GetUpstream(ctx, upstream.ID); err != nil {
		t.Fatalf("policy delete removed upstream: %v", err)
	}
	if count := countStoreRows(t, st, `SELECT count(*) FROM upstream_runtime WHERE upstream_id = $1`, upstream.ID); count != 1 {
		t.Fatal("policy delete removed global runtime")
	}

	err = st.DeletePolicy(ctx, two.ID)
	requireStoreError(t, err, apperr.Conflict, "")
	var referenceErr *store.PolicyReferenceError
	if !errors.As(err, &referenceErr) || len(referenceErr.Downstreams) != 1 || referenceErr.Downstreams[0].ID != downstream.ID ||
		referenceErr.Downstreams[0].Name != "renamed.model" {
		t.Fatalf("policy reference conflict = %#v (error %v)", referenceErr, err)
	}
	if _, err := st.GetPolicy(ctx, two.ID); err != nil {
		t.Fatalf("referenced policy was deleted: %v", err)
	}
	if err := st.DeleteDownstream(ctx, downstream.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeletePolicy(ctx, two.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteUpstream(ctx, upstream.ID); err != nil {
		t.Fatal(err)
	}
	if count := countStoreRows(t, st, `SELECT count(*) FROM policy_upstreams WHERE upstream_id = $1`, upstream.ID); count != 0 ||
		countStoreRows(t, st, `SELECT count(*) FROM upstream_runtime WHERE upstream_id = $1`, upstream.ID) != 0 {
		t.Fatal("upstream delete did not cascade only its member edges and runtime")
	}
}

func TestRouteUsesOnlyUniquePolicyAndMemberPositions(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	chat := createTestUpstream(t, st, testUpstreamInput("chat", domain.OpenAIChat))
	responses := createTestUpstream(t, st, testUpstreamInput("responses", domain.OpenAIResponses))
	anthropic := createTestUpstream(t, st, testUpstreamInput("anthropic", domain.Anthropic))
	custom := &domain.CustomStrategy{Order: domain.OrderRoundRobin, MaxAttempts: 4,
		RetryOn: []domain.RetryCondition{domain.RetryTransport, domain.RetryStatus5xx}}
	policy, err := st.CreatePolicy(ctx, domain.PolicyInput{Name: "route policy", Enabled: true, Mode: domain.StrategyCustom, Custom: custom,
		Upstreams: []domain.PolicyUpstreamBindingInput{{UpstreamID: anthropic.ID, Enabled: false},
			{UpstreamID: chat.ID, Enabled: true}, {UpstreamID: responses.ID, Enabled: true}}})
	if err != nil {
		t.Fatal(err)
	}
	downstream := createTestDownstream(t, st, "public.model", policy.ID)
	route, err := st.Route(ctx, downstream.Name)
	if err != nil || route.Downstream.PolicyID != policy.ID || route.Policy.Policy.ID != policy.ID ||
		!reflect.DeepEqual(route.Policy.Policy.Custom, custom) || len(route.Policy.Upstreams) != 3 {
		t.Fatalf("Route = %+v, %v", route, err)
	}
	if route.Policy.Upstreams[0].Upstream.ID != anthropic.ID || route.Policy.Upstreams[0].Position != 0 || route.Policy.Upstreams[0].Enabled ||
		route.Policy.Upstreams[1].Upstream.ID != chat.ID || route.Policy.Upstreams[1].Position != 1 || !route.Policy.Upstreams[1].Enabled ||
		route.Policy.Upstreams[2].Upstream.ID != responses.ID || route.Policy.Upstreams[2].Position != 2 {
		t.Fatalf("route member order = %+v", route.Policy.Upstreams)
	}
	byID, err := st.RouteByID(ctx, downstream.ID)
	if err != nil || !reflect.DeepEqual(byID, route) {
		t.Fatalf("RouteByID = %+v, %v", byID, err)
	}
	routes, err := st.Routes(ctx)
	if err != nil || len(routes) != 1 || !reflect.DeepEqual(routes[0], route) {
		t.Fatalf("Routes = %+v, %v", routes, err)
	}
	_, err = st.Route(ctx, "missing.model")
	requireStoreError(t, err, apperr.NotFound, "")
	_, err = st.RouteByID(ctx, "missing-downstream")
	requireStoreError(t, err, apperr.NotFound, "")
}
