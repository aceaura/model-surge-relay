package store_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/cache"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/selection"
	"github.com/aceaura/model-surge-relay/backend/store"
	"github.com/jackc/pgx/v5"
)

func testUpstreamInput(name string, protocol domain.Protocol) domain.UpstreamInput {
	return domain.UpstreamInput{
		Name: name, Protocol: protocol, BaseURL: "https://example.test/prefix/", APIKey: stringPointer("test-upstream-secret"),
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
		Name: name, Note: "policy note", Enabled: len(upstreams) > 0, Mode: domain.OrderFailover, Upstreams: upstreams,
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
		expectedWeight := expected.Weight
		if expectedWeight == 0 {
			expectedWeight = 1
		}
		if got[index].UpstreamID != expected.UpstreamID || got[index].Upstream.ID != expected.UpstreamID ||
			got[index].Position != index || got[index].Enabled != expected.Enabled || got[index].Weight != expectedWeight {
			t.Fatalf("binding[%d] = %+v, want upstream=%s enabled=%v weight=%d position=%d", index, got[index], expected.UpstreamID, expected.Enabled, expectedWeight, index)
		}
	}
}

func TestUpstreamCRUDKeyReplacementJSONAndPersistence(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)

	configured := testUpstreamInput("z-configured", domain.OpenAIChat)
	configured.BaseURL = "  https://example.test/prefix/  "
	configured.APIKey = stringPointer("upstream-secret")
	configured.NativeModel = "native-z-configured"
	configured.Logo = domain.Logo{Kind: domain.LogoCustom, Data: base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nstore")), MIME: "image/png"}
	configured.Routing = domain.UpstreamRouting{
		Pricing: selection.Pricing{Currency: "USD", InputMicrosPerMillion: 125, OutputMicrosPerMillion: 500, RequestMicros: 3},
		Quota:   selection.Quota{RequestsPerMinute: 60, TokensPerDay: 100000}, Region: "cn-north",
		Compliance: []string{"pii", "gdpr"}, Capabilities: []string{"tools", "vision"}, Tags: map[string]string{"quality_tier": "gold"},
	}
	configured.Headers = map[string]string{"X-Team": "relay", "X-Unicode": "世界"}
	configured.Defaults = map[string]any{
		"temperature": json.Number("0.2"),
		"integer":     json.Number("9007199254740993"),
		"nested":      map[string]any{"items": []any{json.Number("1"), "two", true, nil}},
	}
	configured.Overrides = map[string]any{"top_p": json.Number("0.8")}
	configured.Efforts = []domain.EffortEntry{{Name: "low", Value: "medium"}, {Name: "high", Value: "max"}}
	configured.EffortFormat = "openai_responses"
	configured.EffortIn = "openai_chat"
	configured.EffortOff = "between_tools"
	configured.EffortBudgets = map[string]int{"medium": 5000, "max": 30000}
	configured.EffortEnabled = true
	configured.Strip = []string{"metadata.remove", "obsolete"}
	created := createTestUpstream(t, st, configured)
	if created.ID == "" || created.APIKey != "upstream-secret" || created.BaseURL != "https://example.test/prefix" ||
		!reflect.DeepEqual(created.Logo, configured.Logo) || !reflect.DeepEqual(created.Routing, configured.Routing) ||
		created.CreatedAt.IsZero() || !created.CreatedAt.Equal(created.UpdatedAt) {
		t.Fatalf("created upstream = %+v", created)
	}
	if !reflect.DeepEqual(created.Headers, configured.Headers) || !reflect.DeepEqual(created.Defaults, configured.Defaults) ||
		!reflect.DeepEqual(created.Overrides, configured.Overrides) || !reflect.DeepEqual(created.Efforts, configured.Efforts) ||
		created.EffortFormat != configured.EffortFormat || created.EffortIn != configured.EffortIn || created.EffortOff != configured.EffortOff ||
		!reflect.DeepEqual(created.EffortBudgets, configured.EffortBudgets) || !created.EffortEnabled || !reflect.DeepEqual(created.Strip, configured.Strip) {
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

	defaults := createTestUpstream(t, st, testUpstreamInput("a-defaults", domain.Anthropic))
	if defaults.APIKey != "test-upstream-secret" || defaults.Logo != (domain.Logo{Kind: domain.LogoDefault}) || defaults.Headers == nil || defaults.Defaults == nil || defaults.Overrides == nil || defaults.Strip == nil ||
		defaults.Efforts == nil || defaults.EffortBudgets == nil || defaults.EffortEnabled || defaults.EffortFormat != "" || defaults.EffortIn != "" || defaults.EffortOff != "" ||
		len(defaults.Headers) != 0 || len(defaults.Defaults) != 0 || len(defaults.Overrides) != 0 || len(defaults.Strip) != 0 || len(defaults.Efforts) != 0 || len(defaults.EffortBudgets) != 0 {
		t.Fatalf("upstream defaults = %+v", defaults)
	}
	stored, err := st.GetUpstream(ctx, created.ID)
	if err != nil || !reflect.DeepEqual(stored, created) {
		t.Fatalf("GetUpstream = %+v, %v; want %+v", stored, err, created)
	}
	policy := createTestPolicy(t, st, "effort member policy", domain.PolicyUpstreamBindingInput{UpstreamID: created.ID, Enabled: true})
	member := policy.Upstreams[0].Upstream
	if !reflect.DeepEqual(member.Routing, configured.Routing) || !reflect.DeepEqual(member.Efforts, configured.Efforts) || member.EffortFormat != configured.EffortFormat ||
		member.EffortIn != configured.EffortIn || member.EffortOff != configured.EffortOff ||
		!reflect.DeepEqual(member.EffortBudgets, configured.EffortBudgets) || !member.EffortEnabled {
		t.Fatalf("policy member lost effort configuration: %+v", member)
	}
	listed, err := st.ListUpstreams(ctx)
	if err != nil || len(listed) != 2 || listed[0].ID != defaults.ID || listed[1].ID != created.ID {
		t.Fatalf("ListUpstreams = %+v, %v", listed, err)
	}

	updatedInput := testUpstreamInput("configured-renamed", domain.OpenAIResponses)
	updatedInput.BaseURL = "https://new.example.test/root/"
	updatedInput.APIKey = stringPointer("replacement-secret")
	updatedInput.NativeModel = "native-renamed"
	updatedInput.Logo = domain.Logo{Kind: domain.LogoBuiltin, Vendor: "ark"}
	updatedInput.Routing = domain.UpstreamRouting{Region: "us-west", Tags: map[string]string{"quality_tier": "silver"},
		Pricing: selection.Pricing{Currency: "USD", InputMicrosPerMillion: 200}}
	updatedInput.Headers = map[string]string{"X-New": "value"}
	updatedInput.Defaults = map[string]any{"replacement": true, "integer": json.Number("7")}
	updatedInput.Overrides = map[string]any{"max_tokens": json.Number("1024")}
	updatedInput.Efforts = []domain.EffortEntry{{Name: "high", Value: "high"}}
	updatedInput.EffortFormat = "openai_chat"
	updatedInput.EffortIn = "openai_responses"
	updatedInput.EffortOff = "omit"
	updatedInput.EffortBudgets = map[string]int{"high": 12000}
	updatedInput.EffortEnabled = true
	updatedInput.Strip = []string{"new.path"}
	updatedInput.Enabled = false
	updated, err := st.UpdateUpstream(ctx, created.ID, updatedInput)
	if err != nil || updated.APIKey != "replacement-secret" || updated.Protocol != domain.OpenAIResponses ||
		!reflect.DeepEqual(updated.Logo, updatedInput.Logo) || !reflect.DeepEqual(updated.Routing, updatedInput.Routing) ||
		updated.Enabled || !updated.CreatedAt.Equal(created.CreatedAt) || !reflect.DeepEqual(updated.Defaults, updatedInput.Defaults) ||
		!reflect.DeepEqual(updated.Overrides, updatedInput.Overrides) || !reflect.DeepEqual(updated.Efforts, updatedInput.Efforts) ||
		updated.EffortFormat != updatedInput.EffortFormat || updated.EffortIn != updatedInput.EffortIn || updated.EffortOff != updatedInput.EffortOff ||
		!reflect.DeepEqual(updated.EffortBudgets, updatedInput.EffortBudgets) || !updated.EffortEnabled || !reflect.DeepEqual(updated.Strip, updatedInput.Strip) {
		t.Fatalf("complete update must replace key and JSON: %+v, %v", updated, err)
	}

	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = testenv.Open(t)
	persisted, err := st.GetUpstream(ctx, created.ID)
	if err != nil || !reflect.DeepEqual(persisted, updated) {
		t.Fatalf("reopened upstream = %+v, %v; want %+v", persisted, err, updated)
	}
	if err := st.DeleteUpstream(ctx, defaults.ID); err != nil {
		t.Fatal(err)
	}
	_, err = st.GetUpstream(ctx, defaults.ID)
	requireStoreError(t, err, apperr.NotFound, "")
}

func TestUpstreamAPIKeyRequiredForCreateAndCompleteUpdate(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	original := createTestUpstream(t, st, testUpstreamInput("original", domain.OpenAIChat))
	tests := []struct {
		name   string
		value  string
		mutate func(*domain.UpstreamInput)
	}{
		{"nil", "", func(input *domain.UpstreamInput) { input.APIKey = nil }},
		{"empty", "", func(input *domain.UpstreamInput) { input.APIKey = stringPointer("") }},
		{"whitespace", " \t\r\n ", func(input *domain.UpstreamInput) { input.APIKey = stringPointer(" \t\r\n ") }},
	}
	for _, operation := range []string{"create", "update"} {
		for _, test := range tests {
			t.Run(operation+"/"+test.name, func(t *testing.T) {
				input := testUpstreamInput("required-key", domain.OpenAIChat)
				test.mutate(&input)
				var err error
				if operation == "create" {
					_, err = st.CreateUpstream(ctx, input)
				} else {
					_, err = st.UpdateUpstream(ctx, original.ID, input)
				}
				requireStoreError(t, err, apperr.InvalidRequest, "api_key")
				if got := apperr.From(err); got.Message != "api_key is required" || (test.value != "" && strings.Contains(got.Message, test.value)) {
					t.Fatalf("API key error leaks input or has wrong message: %+v", got)
				}
			})
		}
	}
	stored, err := st.GetUpstream(ctx, original.ID)
	if err != nil || !reflect.DeepEqual(stored, original) {
		t.Fatalf("rejected complete update changed upstream: %+v, %v", stored, err)
	}
	if count := countStoreRows(t, st, `SELECT count(*) FROM upstreams`); count != 1 {
		t.Fatalf("rejected creates persisted rows: %d", count)
	}
}

func TestSetUpstreamEnabledPreservesSecretAndConfiguration(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	input := testUpstreamInput("toggle", domain.OpenAIChat)
	input.Logo = domain.Logo{Kind: domain.LogoCustom, Data: base64.StdEncoding.EncodeToString([]byte{0xff, 0xd8, 0xff, 0x01}), MIME: "image/jpeg"}
	input.Efforts = []domain.EffortEntry{{Name: "low", Value: "medium"}}
	input.EffortFormat = "openai_chat"
	input.EffortBudgets = map[string]int{"medium": 5000}
	input.EffortEnabled = true
	created := createTestUpstream(t, st, input)

	disabled, err := st.SetUpstreamEnabled(ctx, created.ID, false)
	if err != nil || disabled.Enabled || disabled.APIKey != created.APIKey || disabled.Name != created.Name ||
		!reflect.DeepEqual(disabled.Logo, created.Logo) || !reflect.DeepEqual(disabled.Efforts, created.Efforts) ||
		disabled.EffortFormat != created.EffortFormat || !reflect.DeepEqual(disabled.EffortBudgets, created.EffortBudgets) || !disabled.EffortEnabled ||
		!disabled.CreatedAt.Equal(created.CreatedAt) || disabled.UpdatedAt.Before(created.UpdatedAt) {
		t.Fatalf("disable upstream = %+v, %v", disabled, err)
	}
	enabled, err := st.SetUpstreamEnabled(ctx, created.ID, true)
	if err != nil || !enabled.Enabled || enabled.APIKey != created.APIKey || enabled.Name != created.Name ||
		!reflect.DeepEqual(enabled.Logo, created.Logo) || !reflect.DeepEqual(enabled.Efforts, created.Efforts) ||
		enabled.EffortFormat != created.EffortFormat || !reflect.DeepEqual(enabled.EffortBudgets, created.EffortBudgets) || !enabled.EffortEnabled ||
		!enabled.CreatedAt.Equal(created.CreatedAt) || enabled.UpdatedAt.Before(disabled.UpdatedAt) {
		t.Fatalf("enable upstream = %+v, %v", enabled, err)
	}
	_, err = st.SetUpstreamEnabled(ctx, "missing-upstream", true)
	requireStoreError(t, err, apperr.NotFound, "")
}

func TestLegacyEmptyAPIKeyRemainsReadableAndToggleable(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := st.Pool().Exec(ctx, `INSERT INTO upstreams
		(id, name, protocol, base_url, api_key, native_model, enabled, created_at, updated_at)
		VALUES ('legacy-empty', 'legacy empty', 'openai_chat', 'https://legacy.example', '', 'native', TRUE, $1, $1)`, now); err != nil {
		t.Fatal(err)
	}
	legacy, err := st.GetUpstream(ctx, "legacy-empty")
	if err != nil || legacy.APIKey != "" || legacy.Logo != (domain.Logo{Kind: domain.LogoDefault}) || legacy.Read().APIKeyConfigured {
		t.Fatalf("read legacy empty API key = %+v, %v", legacy, err)
	}
	listed, err := st.ListUpstreams(ctx)
	if err != nil || len(listed) != 1 || listed[0].Read().APIKeyConfigured {
		t.Fatalf("list legacy empty API key = %+v, %v", listed, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = testenv.Open(t)
	legacy, err = st.SetUpstreamEnabled(ctx, "legacy-empty", false)
	if err != nil || legacy.Enabled || legacy.APIKey != "" || legacy.Read().APIKeyConfigured {
		t.Fatalf("toggle legacy empty API key after migration = %+v, %v", legacy, err)
	}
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
		{"logo", "logo", func(input *domain.UpstreamInput) {
			input.Logo = domain.Logo{Kind: domain.LogoBuiltin, Vendor: "invalid"}
		}},
		{"routing quota", "routing", func(input *domain.UpstreamInput) {
			input.Routing.Quota.RequestsPerMinute = -1
		}},
		{"protected authorization", "headers", func(input *domain.UpstreamInput) { input.Headers = map[string]string{"aUtHoRiZaTiOn": "override"} }},
		{"protected anthropic key", "headers", func(input *domain.UpstreamInput) { input.Headers = map[string]string{"X-API-Key": "override"} }},
		{"header name", "headers", func(input *domain.UpstreamInput) { input.Headers = map[string]string{"Bad Header": "value"} }},
		{"header newline", "headers", func(input *domain.UpstreamInput) { input.Headers = map[string]string{"X-Test": "bad\r\nvalue"} }},
		{"defaults JSON", "defaults", func(input *domain.UpstreamInput) { input.Defaults = map[string]any{"bad": func() {}} }},
		{"overrides JSON", "overrides", func(input *domain.UpstreamInput) { input.Overrides = map[string]any{"bad": make(chan int)} }},
		{"strip empty segment", "strip", func(input *domain.UpstreamInput) { input.Strip = []string{"valid.path", "invalid..path"} }},
		{"strip empty path", "strip", func(input *domain.UpstreamInput) { input.Strip = []string{""} }},
		{"effort format", "effort_format", func(input *domain.UpstreamInput) { input.EffortFormat = "unknown" }},
		{"effort input", "effort_in", func(input *domain.UpstreamInput) { input.EffortIn = "gemini_level" }},
		{"effort mapping", "efforts", func(input *domain.UpstreamInput) {
			input.EffortFormat = "openai_chat"
			input.Efforts = []domain.EffortEntry{{Name: "low", Value: "ultra"}}
		}},
		{"effort budget override", "effort_budgets", func(input *domain.UpstreamInput) { input.EffortBudgets = map[string]int{"low": 0} }},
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
	initialMembers := []domain.PolicyUpstreamBindingInput{{UpstreamID: second.ID, Enabled: false, Weight: 7}, {UpstreamID: first.ID, Enabled: true}}

	created, err := st.CreatePolicy(ctx, domain.PolicyInput{Name: "  primary / 华北  ", Note: "note", Enabled: true,
		Mode: domain.OrderFailover, Upstreams: initialMembers})
	if err != nil {
		t.Fatal(err)
	}
	if created.ID == "" || created.Name != "primary / 华北" || created.Mode != domain.OrderFailover || created.Config != nil ||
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
	_, err = st.CreatePolicy(ctx, domain.PolicyInput{Name: created.Name, Enabled: false, Mode: domain.OrderFailover})
	requireStoreError(t, err, apperr.Conflict, "name")
	_, err = st.CreatePolicy(ctx, domain.PolicyInput{Name: "enabled-empty", Enabled: true, Mode: domain.OrderFailover})
	requireStoreError(t, err, apperr.InvalidRequest, "upstreams")
	_, err = st.CreatePolicy(ctx, domain.PolicyInput{Name: "missing-member", Enabled: true, Mode: domain.OrderFailover,
		Upstreams: []domain.PolicyUpstreamBindingInput{{UpstreamID: "missing", Enabled: true}}})
	requireStoreError(t, err, apperr.InvalidRequest, "upstreams[0].upstream_id")
	for _, weight := range []int{-1, 10001} {
		_, err = st.CreatePolicy(ctx, domain.PolicyInput{Name: fmt.Sprintf("invalid-weight-%d", weight), Enabled: true,
			Mode: domain.OrderFailover, Upstreams: []domain.PolicyUpstreamBindingInput{{UpstreamID: first.ID, Enabled: true, Weight: weight}}})
		requireStoreError(t, err, apperr.InvalidRequest, "upstreams[0].weight")
	}

	updatedMembers := []domain.PolicyUpstreamBindingInput{{UpstreamID: first.ID, Enabled: true, Weight: 9}, {UpstreamID: third.ID, Enabled: false, Weight: 10000}}
	config := &domain.StrategyConfig{MaxAttempts: 3,
		RetryOn:  []domain.RetryCondition{domain.RetryTransport, domain.RetryStatus429, domain.RetryStatus5xx},
		Adaptive: &selection.AdaptiveConfig{MinSamples: 5, ExploreEvery: 11, DefaultOutputTokens: 512}}
	wantConfig := domain.PolicyInput{Config: config}.Normalized().Config
	updated, err := st.UpdatePolicy(ctx, created.ID, domain.PolicyInput{Name: "adaptive primary", Note: "new note", Enabled: true,
		Mode: domain.OrderAdaptive, Config: config, Upstreams: updatedMembers})
	if err != nil || !reflect.DeepEqual(updated.Config, wantConfig) || updated.Name != "adaptive primary" || updated.Note != "new note" ||
		!updated.CreatedAt.Equal(created.CreatedAt) || updated.UpdatedAt.Equal(created.UpdatedAt) {
		t.Fatalf("updated configured policy = %+v, %v", updated, err)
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
	badUpdate := domain.PolicyInput{Name: "must roll back", Note: "bad", Enabled: true, Mode: domain.OrderFailover,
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
	if err != nil || len(summaries) != 1 || summaries[0].ID != created.ID || summaries[0].Mode != domain.OrderAdaptive ||
		summaries[0].UpstreamCount != 2 || summaries[0].DownstreamCount != 1 || !reflect.DeepEqual(summaries[0].Config, wantConfig) {
		t.Fatalf("policy summaries = %+v, %v", summaries, err)
	}
	locations, err := st.UpstreamPolicies(ctx)
	if err != nil || len(locations) != 3 || len(locations[first.ID]) != 1 || locations[first.ID][0].ID != created.ID ||
		len(locations[third.ID]) != 1 || len(locations[second.ID]) != 0 {
		t.Fatalf("UpstreamPolicies = %+v, %v", locations, err)
	}

	_, err = st.UpdatePolicy(ctx, created.ID, domain.PolicyInput{Name: "disabled empty", Enabled: false,
		Mode: domain.OrderRoundRobin, Upstreams: nil})
	var disableRefErr *store.PolicyReferenceError
	if !errors.As(err, &disableRefErr) || disableRefErr.Kind != "disable" {
		t.Fatalf("disable referenced policy error = %v, want disable PolicyReferenceError", err)
	}
	if _, err := st.UpdateDownstream(ctx, downstream.ID, downstream.Name, downstream.Note, false, created.ID); err != nil {
		t.Fatal(err)
	}
	disabled, err := st.UpdatePolicy(ctx, created.ID, domain.PolicyInput{Name: "disabled empty", Enabled: false,
		Mode: domain.OrderRoundRobin, Upstreams: nil})
	if err != nil || disabled.Upstreams == nil || len(disabled.Upstreams) != 0 || disabled.Config != nil {
		t.Fatalf("disabled policy empty normalization = %+v, %v", disabled, err)
	}
	_, err = st.UpdatePolicy(ctx, "missing-policy", domain.PolicyInput{Name: "missing", Enabled: false, Mode: domain.OrderFailover})
	requireStoreError(t, err, apperr.NotFound, "")
	_, err = st.GetPolicy(ctx, "missing-policy")
	requireStoreError(t, err, apperr.NotFound, "")
}

func TestPolicyAllSelectionModesRoundTripConfig(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	upstream := createTestUpstream(t, st, testUpstreamInput("shared", domain.OpenAIChat))
	orders := []domain.SelectionOrder{
		domain.OrderFailover, domain.OrderRoundRobin, domain.OrderRandom,
		domain.OrderWeightedRandom, domain.OrderWeightedRoundRobin, domain.OrderLeastInflight,
		domain.OrderAdaptive, domain.OrderQuotaAware, domain.OrderCostFirst,
		domain.OrderSessionAffinity, domain.OrderRuleBased, domain.OrderStickyFailover,
	}
	for _, order := range orders {
		t.Run(string(order), func(t *testing.T) {
			config := &domain.StrategyConfig{MaxAttempts: 1, RetryOn: []domain.RetryCondition{}}
			switch order {
			case domain.OrderAdaptive:
				config.Adaptive = &selection.AdaptiveConfig{MinSamples: 2, ExploreEvery: 4, DefaultOutputTokens: 128}
			case domain.OrderSessionAffinity:
				config.Affinity = &selection.AffinityConfig{Headers: []string{"X-Session-ID"}, BodyPaths: []string{}, Fallback: selection.OrderFailover}
			case domain.OrderCostFirst:
				config.Cost = &selection.CostConfig{Currency: "USD", DefaultOutputTokens: 256}
			case domain.OrderRuleBased:
				config.Rule = &selection.RuleConfig{Rules: []selection.Rule{{Name: "all"}}, Unmatched: "all", FallbackOrder: selection.OrderFailover}
			}
			input := domain.PolicyInput{Name: "policy-" + string(order), Note: "round trip", Enabled: true, Mode: order, Config: config,
				Upstreams: []domain.PolicyUpstreamBindingInput{{UpstreamID: upstream.ID, Enabled: true, Weight: 17}}}
			input = input.Normalized()
			config = input.Config
			created, err := st.CreatePolicy(ctx, input)
			if err != nil || created.Mode != order || !reflect.DeepEqual(created.Config, config) || created.Upstreams[0].Weight != 17 {
				t.Fatalf("create %s = %+v, %v", order, created, err)
			}
			stored, err := st.GetPolicy(ctx, created.ID)
			if err != nil || !reflect.DeepEqual(stored, created) {
				t.Fatalf("read %s = %+v, %v", order, stored, err)
			}
			publicJSON, err := json.Marshal(created.Read())
			if err != nil || !strings.Contains(string(publicJSON), `"config":`) || strings.Contains(string(publicJSON), `"custom":`) || strings.Contains(string(publicJSON), `"order":`) {
				t.Fatalf("public %s JSON = %s, %v", order, publicJSON, err)
			}
			var physical string
			if err := st.Pool().QueryRow(ctx, `SELECT custom::text FROM policies WHERE id = $1`, created.ID).Scan(&physical); err != nil || strings.Contains(physical, `"order":`) {
				t.Fatalf("physical %s config = %s, %v", order, physical, err)
			}

			updatedConfig := domain.CloneStrategyConfig(config)
			updatedConfig.MaxAttempts = 2
			updatedConfig.RetryOn = []domain.RetryCondition{domain.RetryTransport}
			input.Note = "updated"
			input.Config = updatedConfig
			updated, err := st.UpdatePolicy(ctx, created.ID, input)
			if err != nil || updated.Mode != order || !reflect.DeepEqual(updated.Config, updatedConfig) || updated.Upstreams[0].Weight != 17 {
				t.Fatalf("update %s = %+v, %v", order, updated, err)
			}
			summaries, err := st.ListPolicies(ctx)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, summary := range summaries {
				if summary.ID == created.ID {
					found = true
					if summary.Mode != order || !reflect.DeepEqual(summary.Config, updatedConfig) {
						t.Fatalf("summary %s = %+v", order, summary)
					}
				}
			}
			if !found {
				t.Fatalf("summary missing %s", order)
			}
			if err := st.DeletePolicy(ctx, created.ID); err != nil {
				t.Fatal(err)
			}
			_, err = st.GetPolicy(ctx, created.ID)
			requireStoreError(t, err, apperr.NotFound, "")
		})
	}
}

func TestActiveUpstreamPersistenceProtocolIsolationAndCascade(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	first := createTestUpstream(t, st, testUpstreamInput("first", domain.OpenAIChat))
	second := createTestUpstream(t, st, testUpstreamInput("second", domain.OpenAIChat))
	policy, err := st.CreatePolicy(ctx, domain.PolicyInput{
		Name: "sticky", Enabled: true, Mode: domain.OrderStickyFailover,
		Upstreams: []domain.PolicyUpstreamBindingInput{
			{UpstreamID: first.ID, Enabled: true}, {UpstreamID: second.ID, Enabled: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if active, err := st.ActiveUpstream(ctx, policy.ID, domain.OpenAIChat); err != nil || active != "" {
		t.Fatalf("empty active upstream = %q, %v", active, err)
	}
	if err := st.PinActiveUpstream(ctx, policy.ID, domain.OpenAIChat, first.ID); err != nil {
		t.Fatal(err)
	}
	if active, err := st.ActiveUpstream(ctx, policy.ID, domain.OpenAIChat); err != nil || active != first.ID {
		t.Fatalf("first pin = %q, %v", active, err)
	}
	if active, err := st.ActiveUpstream(ctx, policy.ID, domain.Anthropic); err != nil || active != "" {
		t.Fatalf("protocol leaked active upstream = %q, %v", active, err)
	}
	if err := st.PinActiveUpstream(ctx, policy.ID, domain.OpenAIChat, second.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.PinActiveUpstream(ctx, policy.ID, domain.OpenAIChat, "missing-upstream"); err == nil {
		t.Fatal("pin accepted a missing upstream")
	}
	if active, err := st.ActiveUpstream(ctx, policy.ID, domain.OpenAIChat); err != nil || active != second.ID {
		t.Fatalf("missing target changed pin = %q, %v", active, err)
	}
	var updatedAt time.Time
	if err := st.Pool().QueryRow(ctx, `SELECT updated_at FROM policy_active_upstreams
		WHERE policy_id = $1 AND protocol = $2`, policy.ID, domain.OpenAIChat).Scan(&updatedAt); err != nil || updatedAt.IsZero() {
		t.Fatalf("active upstream timestamp = %v, %v", updatedAt, err)
	}

	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = testenv.Open(t)
	if active, err := st.ActiveUpstream(ctx, policy.ID, domain.OpenAIChat); err != nil || active != second.ID {
		t.Fatalf("active upstream after restart = %q, %v", active, err)
	}

	if err := st.PinActiveUpstream(ctx, policy.ID, domain.OpenAIChat, first.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteUpstream(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if active, err := st.ActiveUpstream(ctx, policy.ID, domain.OpenAIChat); err != nil || active != "" {
		t.Fatalf("upstream delete did not cascade pin = %q, %v", active, err)
	}
	if err := st.PinActiveUpstream(ctx, policy.ID, domain.OpenAIChat, second.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeletePolicy(ctx, policy.ID); err != nil {
		t.Fatal(err)
	}
	if count := countStoreRows(t, st, `SELECT count(*) FROM policy_active_upstreams WHERE policy_id = $1`, policy.ID); count != 0 {
		t.Fatalf("policy delete retained %d active rows", count)
	}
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
	if _, err := st.Pool().Exec(ctx, `INSERT INTO upstream_usage_windows
		(upstream_id, window_kind, window_start, request_count) VALUES ($1, 'minute', $2, 3)`, upstream.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteUpstream(ctx, upstream.ID); err != nil {
		t.Fatal(err)
	}
	if count := countStoreRows(t, st, `SELECT count(*) FROM policy_upstreams WHERE upstream_id = $1`, upstream.ID); count != 0 ||
		countStoreRows(t, st, `SELECT count(*) FROM upstream_runtime WHERE upstream_id = $1`, upstream.ID) != 0 ||
		countStoreRows(t, st, `SELECT count(*) FROM upstream_usage_windows WHERE upstream_id = $1`, upstream.ID) != 0 {
		t.Fatal("upstream delete did not cascade only its member edges, runtime and usage windows")
	}
}

func TestRouteUsesOnlyUniquePolicyAndMemberPositions(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	chat := createTestUpstream(t, st, testUpstreamInput("chat", domain.OpenAIChat))
	responses := createTestUpstream(t, st, testUpstreamInput("responses", domain.OpenAIResponses))
	anthropic := createTestUpstream(t, st, testUpstreamInput("anthropic", domain.Anthropic))
	config := &domain.StrategyConfig{MaxAttempts: 4,
		RetryOn: []domain.RetryCondition{domain.RetryTransport, domain.RetryStatus5xx},
		Cost:    &selection.CostConfig{Currency: "USD", DefaultOutputTokens: 256}}
	policy, err := st.CreatePolicy(ctx, domain.PolicyInput{Name: "route policy", Enabled: true, Mode: domain.OrderCostFirst, Config: config,
		Upstreams: []domain.PolicyUpstreamBindingInput{{UpstreamID: anthropic.ID, Enabled: false, Weight: 2},
			{UpstreamID: chat.ID, Enabled: true, Weight: 3}, {UpstreamID: responses.ID, Enabled: true, Weight: 4}}})
	if err != nil {
		t.Fatal(err)
	}
	downstream := createTestDownstream(t, st, "public.model", policy.ID)
	route, err := st.Route(ctx, downstream.Name)
	if err != nil || route.Downstream.PolicyID != policy.ID || route.Policy.Policy.ID != policy.ID ||
		!reflect.DeepEqual(route.Policy.Policy.Config, config) || len(route.Policy.Upstreams) != 3 {
		t.Fatalf("Route = %+v, %v", route, err)
	}
	if route.Policy.Upstreams[0].Upstream.ID != anthropic.ID || route.Policy.Upstreams[0].Position != 0 || route.Policy.Upstreams[0].Enabled || route.Policy.Upstreams[0].Weight != 2 ||
		route.Policy.Upstreams[1].Upstream.ID != chat.ID || route.Policy.Upstreams[1].Position != 1 || !route.Policy.Upstreams[1].Enabled || route.Policy.Upstreams[1].Weight != 3 ||
		route.Policy.Upstreams[2].Upstream.ID != responses.ID || route.Policy.Upstreams[2].Position != 2 || route.Policy.Upstreams[2].Weight != 4 {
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
