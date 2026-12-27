package store_test

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/cache"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/store"
)

func unknownCapabilities() domain.Capabilities {
	return domain.Capabilities{
		Vision: domain.TriUnknown,
		Reasoning: domain.ReasoningCapabilities{
			Support: domain.TriUnknown, LevelsKnown: false, Levels: nil,
			SupportsOff: domain.TriUnknown, SupportsBudget: domain.TriUnknown,
		},
	}
}

func sampleCapabilities() domain.Capabilities {
	return domain.Capabilities{
		Vision: domain.TriSupported,
		Reasoning: domain.ReasoningCapabilities{
			Support: domain.TriSupported, LevelsKnown: true, Levels: []string{"low", "high"},
			SupportsOff: domain.TriSupported, SupportsBudget: domain.TriUnsupported,
		},
	}
}

func TestUpstreamCapabilitiesCRUDDefaultsAndValidation(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)

	defaultCreated, err := st.CreateUpstream(ctx, testUpstreamInput("default-cap", domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(defaultCreated.Capabilities, unknownCapabilities()) {
		t.Fatalf("default created capabilities = %+v, want all unknown", defaultCreated.Capabilities)
	}
	readJSON, err := json.Marshal(defaultCreated.Read())
	if err != nil || !strings.Contains(string(readJSON), `"capabilities":{"vision":"unknown","reasoning":{"support":"unknown","levels_known":false,"levels":null,"supports_off":"unknown","supports_budget":"unknown"}}`) {
		t.Fatalf("default UpstreamRead capabilities JSON = %s, err=%v", readJSON, err)
	}
	var defaultShapeOK bool
	if err := st.Pool().QueryRow(ctx, `SELECT jsonb_typeof(capabilities) = 'object'
		AND capabilities->>'vision' = 'unknown'
		AND capabilities#>>'{reasoning,support}' = 'unknown'
		AND capabilities#>'{reasoning,levels}' = 'null'::jsonb
		FROM upstreams WHERE id = $1`, defaultCreated.ID).Scan(&defaultShapeOK); err != nil || !defaultShapeOK {
		t.Fatalf("stored default capabilities JSONB shape invalid: ok=%v err=%v", defaultShapeOK, err)
	}

	input := testUpstreamInput("custom-cap", domain.OpenAIChat)
	input.Capabilities = domain.Capabilities{
		Vision: domain.TriSupported,
		Reasoning: domain.ReasoningCapabilities{
			LevelsKnown: true, Levels: []string{" high ", "low", "high"}, SupportsBudget: domain.TriSupported,
		},
	}
	created, err := st.CreateUpstream(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	wantNormalized := domain.Capabilities{
		Vision: domain.TriSupported,
		Reasoning: domain.ReasoningCapabilities{
			Support: domain.TriUnknown, LevelsKnown: true, Levels: []string{"high", "low"},
			SupportsOff: domain.TriUnknown, SupportsBudget: domain.TriSupported,
		},
	}
	if !reflect.DeepEqual(created.Capabilities, wantNormalized) {
		t.Fatalf("created normalized capabilities = %+v, want %+v", created.Capabilities, wantNormalized)
	}
	if input.Capabilities.Reasoning.Levels[0] != " high " {
		t.Fatalf("CreateUpstream mutated caller levels slice: %v", input.Capabilities.Reasoning.Levels)
	}

	// Returned values must not alias stored state.
	created.Capabilities.Reasoning.Levels[0] = "caller-mutation"
	fetched, err := st.GetUpstream(ctx, created.ID)
	if err != nil || !reflect.DeepEqual(fetched.Capabilities, wantNormalized) {
		t.Fatalf("GetUpstream after mutating returned levels = %+v, %v", fetched.Capabilities, err)
	}
	read := fetched.Read()
	read.Capabilities.Reasoning.Levels[0] = "read-mutation"
	if fetched.Capabilities.Reasoning.Levels[0] != "high" {
		t.Fatalf("Upstream.Read aliased upstream levels: %+v", fetched.Capabilities)
	}

	updateInput := testUpstreamInput("custom-cap-updated", domain.OpenAIChat)
	updateInput.APIKey = stringPointer(fetched.APIKey)
	updateInput.Capabilities = domain.Capabilities{Vision: domain.TriUnsupported, Reasoning: domain.ReasoningCapabilities{
		Support: domain.TriSupported, LevelsKnown: true, Levels: []string{"medium"}, SupportsOff: domain.TriUnsupported, SupportsBudget: domain.TriSupported,
	}}
	updated, err := st.UpdateUpstream(ctx, fetched.ID, updateInput)
	if err != nil || !reflect.DeepEqual(updated.Capabilities, updateInput.Capabilities) {
		t.Fatalf("updated capabilities = %+v, %v", updated.Capabilities, err)
	}

	toggled, err := st.SetUpstreamEnabled(ctx, fetched.ID, false)
	if err != nil || toggled.Enabled || !reflect.DeepEqual(toggled.Capabilities, updateInput.Capabilities) {
		t.Fatalf("SetUpstreamEnabled changed capabilities = %+v, %v", toggled, err)
	}

	// Persistence across a fresh Store and ListUpstreams.
	reopened := testenv.Open(t)
	listed, err := reopened.ListUpstreams(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range listed {
		if item.ID == defaultCreated.ID {
			if !reflect.DeepEqual(item.Capabilities, unknownCapabilities()) {
				t.Fatalf("ListUpstreams default capabilities = %+v", item.Capabilities)
			}
		}
		if item.ID == updated.ID {
			found = true
			if !reflect.DeepEqual(item.Capabilities, updateInput.Capabilities) {
				t.Fatalf("ListUpstreams updated capabilities = %+v, want %+v", item.Capabilities, updateInput.Capabilities)
			}
		}
	}
	if !found {
		t.Fatalf("updated upstream %s missing from ListUpstreams", updated.ID)
	}

	invalidCapabilities := []domain.Capabilities{
		{Vision: domain.TriState("yes")},
		{Reasoning: domain.ReasoningCapabilities{Support: domain.TriState("always")}},
		{Reasoning: domain.ReasoningCapabilities{SupportsOff: domain.TriState("maybe")}},
		{Reasoning: domain.ReasoningCapabilities{SupportsBudget: domain.TriState("maybe")}},
		{Reasoning: domain.ReasoningCapabilities{LevelsKnown: false, Levels: []string{"low"}}},
		{Reasoning: domain.ReasoningCapabilities{LevelsKnown: true, Levels: []string{"   "}}},
	}
	beforeCount := countStoreRows(t, st, `SELECT count(*) FROM upstreams`)
	for _, bad := range invalidCapabilities {
		createBad := testUpstreamInput("bad-cap-create", domain.OpenAIChat)
		createBad.Capabilities = bad
		_, err := st.CreateUpstream(ctx, createBad)
		requireStoreError(t, err, apperr.InvalidRequest, "capabilities")

		updateBad := testUpstreamInput("custom-cap-updated", domain.OpenAIChat)
		updateBad.APIKey = updateInput.APIKey
		updateBad.Capabilities = bad
		_, err = st.UpdateUpstream(ctx, fetched.ID, updateBad)
		requireStoreError(t, err, apperr.InvalidRequest, "capabilities")
	}
	if count := countStoreRows(t, st, `SELECT count(*) FROM upstreams`); count != beforeCount {
		t.Fatalf("invalid capabilities creates persisted rows: %d, want %d", count, beforeCount)
	}
	afterInvalid, err := st.GetUpstream(ctx, fetched.ID)
	if err != nil || !reflect.DeepEqual(afterInvalid.Capabilities, updateInput.Capabilities) {
		t.Fatalf("invalid UpdateUpstream modified stored capabilities: %+v, %v", afterInvalid.Capabilities, err)
	}
}

func TestUpstreamCapabilitiesPolicyRouteAndV6Cache(t *testing.T) {
	if store.RoutesCacheKey != "msr:v7:routes" {
		t.Fatalf("RoutesCacheKey = %q, want msr:v7:routes", store.RoutesCacheKey)
	}

	ctx := context.Background()
	backend := newRouteCacheBackend()
	st := testStore(t, cache.New(backend, time.Minute))

	input := testUpstreamInput("route-cap", domain.OpenAIChat)
	input.Capabilities = sampleCapabilities()
	upstream := createTestUpstream(t, st, input)
	legacyUnknown := createTestUpstream(t, st, testUpstreamInput("route-cap-unknown", domain.OpenAIChat))

	policy := createTestPolicy(t, st, "capabilities policy",
		domain.PolicyUpstreamBindingInput{UpstreamID: upstream.ID, Enabled: true, Weight: 2},
		domain.PolicyUpstreamBindingInput{UpstreamID: legacyUnknown.ID, Enabled: true, Weight: 1})
	if len(policy.Upstreams) != 2 || !reflect.DeepEqual(policy.Upstreams[0].Upstream.Capabilities, sampleCapabilities()) ||
		!reflect.DeepEqual(policy.Upstreams[1].Upstream.Capabilities, unknownCapabilities()) {
		t.Fatalf("CreatePolicy upstream capabilities = %+v", policy.Upstreams)
	}
	gotPolicy, err := st.GetPolicy(ctx, policy.ID)
	if err != nil || len(gotPolicy.Upstreams) != 2 ||
		!reflect.DeepEqual(gotPolicy.Upstreams[0].Upstream.Capabilities, sampleCapabilities()) ||
		!reflect.DeepEqual(gotPolicy.Upstreams[1].Upstream.Capabilities, unknownCapabilities()) {
		t.Fatalf("GetPolicy upstream capabilities = %+v, %v", gotPolicy.Upstreams, err)
	}
	downstream := createTestDownstream(t, st, "cap.public", policy.ID)

	// A legacy v5 payload with different/missing capabilities must never be read as v6.
	backend.put("msr:v5:routes", []byte(`[{"downstream":{"name":"cap.public"},"policy":{"policy":{"id":"wrong"},"upstreams":[]}}]`))

	route, err := st.Route(ctx, downstream.Name)
	if err != nil || route.Policy.Policy.ID != policy.ID || len(route.Policy.Upstreams) != 2 ||
		!reflect.DeepEqual(route.Policy.Upstreams[0].Upstream.Capabilities, sampleCapabilities()) ||
		!reflect.DeepEqual(route.Policy.Upstreams[1].Upstream.Capabilities, unknownCapabilities()) {
		t.Fatalf("Route capabilities = %+v, %v", route.Policy.Upstreams, err)
	}
	byID, err := st.RouteByID(ctx, downstream.ID)
	if err != nil || !reflect.DeepEqual(byID, route) {
		t.Fatalf("RouteByID capabilities route = %+v, %v", byID, err)
	}
	allRoutes, err := st.Routes(ctx)
	if err != nil || len(allRoutes) != 1 || !reflect.DeepEqual(allRoutes[0], route) {
		t.Fatalf("Routes capabilities snapshot = %+v, %v", allRoutes, err)
	}

	// Mutating one returned Route must not poison subsequent cached Routes.
	route.Policy.Upstreams[0].Upstream.Capabilities.Reasoning.Levels[0] = "corrupted"
	again, err := st.Route(ctx, downstream.Name)
	if err != nil || !reflect.DeepEqual(again.Policy.Upstreams[0].Upstream.Capabilities, sampleCapabilities()) {
		t.Fatalf("mutating Route result leaked into cached snapshot: %+v, %v", again.Policy.Upstreams[0].Upstream.Capabilities, err)
	}
	raw, ok := backend.value(store.RoutesCacheKey)
	if !ok || !strings.Contains(string(raw), `"capabilities":{"vision":"supported"`) {
		t.Fatalf("v6 cache snapshot missing capabilities: present=%v raw=%s", ok, raw)
	}

	// Writes invalidate v6 and repopulate with new capabilities.
	updatedInput := testUpstreamInput("route-cap", domain.OpenAIChat)
	updatedInput.APIKey = input.APIKey
	updatedInput.Capabilities = domain.Capabilities{Vision: domain.TriUnsupported, Reasoning: domain.ReasoningCapabilities{
		Support: domain.TriUnsupported, LevelsKnown: false, SupportsOff: domain.TriUnsupported, SupportsBudget: domain.TriUnsupported,
	}}
	if _, err := st.UpdateUpstream(ctx, upstream.ID, updatedInput); err != nil {
		t.Fatal(err)
	}
	requireRouteCacheMiss(t, backend)
	afterUpdate, err := st.Route(ctx, downstream.Name)
	if err != nil || !reflect.DeepEqual(afterUpdate.Policy.Upstreams[0].Upstream.Capabilities, updatedInput.Capabilities) {
		t.Fatalf("Route after capabilities update = %+v, %v", afterUpdate.Policy.Upstreams[0].Upstream.Capabilities, err)
	}
	if _, err := st.SetUpstreamEnabled(ctx, legacyUnknown.ID, false); err != nil {
		t.Fatal(err)
	}
	afterToggle, err := st.Route(ctx, downstream.Name)
	if err != nil || !reflect.DeepEqual(afterToggle.Policy.Upstreams[1].Upstream.Capabilities, unknownCapabilities()) ||
		afterToggle.Policy.Upstreams[1].Upstream.Enabled {
		t.Fatalf("Route after SetUpstreamEnabled lost unknown capabilities: %+v, %v", afterToggle.Policy.Upstreams, err)
	}
}

func TestCapabilitiesAndAttachmentsMigrationConstraintsAndPreflight(t *testing.T) {
	t.Run("upgrade_backfill_constraints_and_idempotency", func(t *testing.T) {
		ctx := context.Background()
		admin, dsn, _ := legacySchema(t, "cap_attach_upgrade")
		first, err := store.Open(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		if err := first.Close(); err != nil {
			t.Fatal(err)
		}

		// Simulate a pre-capabilities, pre-attachments database that already has rows.
		if _, err := admin.Exec(ctx, `
ALTER TABLE upstreams DROP CONSTRAINT upstreams_capabilities_check;
ALTER TABLE upstreams DROP COLUMN capabilities;
ALTER TABLE chat_messages DROP CONSTRAINT chat_messages_attachments_check;
ALTER TABLE chat_messages DROP COLUMN attachments;
`); err != nil {
			t.Fatal(err)
		}
		now := time.Date(2025, 4, 1, 0, 0, 0, 0, time.UTC)
		if _, err := admin.Exec(ctx, `INSERT INTO upstreams (id, name, protocol, base_url, api_key, native_model, enabled, created_at, updated_at)
			VALUES ('legacy-up', 'legacy-up', 'openai_chat', 'https://legacy.example', 'legacy-key', 'legacy-native', TRUE, $1, $1)`, now); err != nil {
			t.Fatal(err)
		}
		if _, err := admin.Exec(ctx, `INSERT INTO chat_sessions (id, protocol) VALUES ('legacy-session', 'openai_chat')`); err != nil {
			t.Fatal(err)
		}
		if _, err := admin.Exec(ctx, `INSERT INTO chat_messages (session_id, role, content) VALUES ('legacy-session', 'user', 'old message')`); err != nil {
			t.Fatal(err)
		}

		st, err := store.Open(ctx, dsn)
		if err != nil {
			t.Fatalf("Open upgrade with pre-existing rows: %v", err)
		}
		defer st.Close()

		upstream, err := st.GetUpstream(ctx, "legacy-up")
		if err != nil || !reflect.DeepEqual(upstream.Capabilities, unknownCapabilities()) {
			t.Fatalf("upgraded legacy upstream capabilities = %+v, %v", upstream.Capabilities, err)
		}
		policy := createTestPolicy(t, st, "upgraded policy", domain.PolicyUpstreamBindingInput{UpstreamID: upstream.ID, Enabled: true, Weight: 1})
		createTestDownstream(t, st, "upgraded.public", policy.ID)
		route, err := st.Route(ctx, "upgraded.public")
		if err != nil || !reflect.DeepEqual(route.Policy.Upstreams[0].Upstream.Capabilities, unknownCapabilities()) {
			t.Fatalf("upgraded legacy route capabilities = %+v, %v", route.Policy.Upstreams, err)
		}
		gotPolicy, err := st.GetPolicy(ctx, policy.ID)
		if err != nil || !reflect.DeepEqual(gotPolicy.Upstreams[0].Upstream.Capabilities, unknownCapabilities()) {
			t.Fatalf("upgraded legacy policy capabilities = %+v, %v", gotPolicy.Upstreams, err)
		}

		var oldAttachmentsOK, columnTypesOK bool
		if err := st.Pool().QueryRow(ctx, `SELECT attachments = '[]'::jsonb AND jsonb_typeof(attachments) = 'array'
			FROM chat_messages WHERE session_id = 'legacy-session'`).Scan(&oldAttachmentsOK); err != nil || !oldAttachmentsOK {
			t.Fatalf("upgraded legacy message attachments not []: ok=%v err=%v", oldAttachmentsOK, err)
		}
		if err := st.Pool().QueryRow(ctx, `SELECT count(*) = 2 FROM information_schema.columns
			WHERE table_schema = current_schema() AND data_type = 'jsonb' AND is_nullable = 'NO'
			AND ((table_name = 'upstreams' AND column_name = 'capabilities' AND column_default LIKE '%{}%')
			  OR (table_name = 'chat_messages' AND column_name = 'attachments' AND column_default LIKE '%[]%'))`).Scan(&columnTypesOK); err != nil || !columnTypesOK {
			t.Fatalf("upgraded column definitions wrong: ok=%v err=%v", columnTypesOK, err)
		}

		// Reopening an already upgraded schema must not duplicate named constraints.
		second, err := store.Open(ctx, dsn)
		if err != nil {
			t.Fatalf("idempotent second Open: %v", err)
		}
		_ = second.Close()
		third, err := store.Open(ctx, dsn)
		if err != nil {
			t.Fatalf("idempotent third Open: %v", err)
		}
		_ = third.Close()
		for _, check := range []struct{ table, name string }{
			{"upstreams", "upstreams_capabilities_check"},
			{"chat_messages", "chat_messages_attachments_check"},
		} {
			var count int
			if err := st.Pool().QueryRow(ctx, `SELECT count(*) FROM pg_constraint WHERE conrelid = $1::regclass AND conname = $2`, check.table, check.name).Scan(&count); err != nil || count != 1 {
				t.Fatalf("constraint %s on %s count = %d, err=%v, want 1", check.name, check.table, count, err)
			}
		}

		// attachments defaults and CHECK on INSERT and UPDATE.
		var newID int64
		if err := st.Pool().QueryRow(ctx, `INSERT INTO chat_messages (session_id, role, content)
			VALUES ('legacy-session', 'assistant', 'new message') RETURNING id`).Scan(&newID); err != nil {
			t.Fatal(err)
		}
		var defaultAttachments string
		if err := st.Pool().QueryRow(ctx, `SELECT attachments::text FROM chat_messages WHERE id = $1`, newID).Scan(&defaultAttachments); err != nil || defaultAttachments != "[]" {
			t.Fatalf("default chat attachments = %q, err=%v", defaultAttachments, err)
		}
		for _, invalid := range []any{`{}`, `null`, `"text"`, `123`, nil} {
			if _, err := st.Pool().Exec(ctx, `INSERT INTO chat_messages (session_id, role, content, attachments)
				VALUES ('legacy-session', 'user', 'bad', $1::jsonb)`, invalid); err == nil {
				t.Fatalf("chat_messages accepted invalid attachments %v", invalid)
			}
			if _, err := st.Pool().Exec(ctx, `UPDATE chat_messages SET attachments = $1::jsonb WHERE id = $2`, invalid, newID); err == nil {
				t.Fatalf("chat_messages UPDATE accepted invalid attachments %v", invalid)
			}
		}
		if _, err := st.Pool().Exec(ctx, `UPDATE chat_messages SET attachments = '[{"type":"image","url":"https://example.test/a.png"}]'::jsonb WHERE id = $1`, newID); err != nil {
			t.Fatalf("valid attachments array rejected: %v", err)
		}

		// upstreams capabilities CHECK on INSERT and UPDATE.
		for _, invalid := range []any{`[]`, `null`, `"text"`, `123`, nil} {
			if _, err := st.Pool().Exec(ctx, `INSERT INTO upstreams
				(id, name, protocol, base_url, api_key, native_model, capabilities, enabled, created_at, updated_at)
				VALUES ('bad-cap-row', 'bad-cap-row', 'openai_chat', 'https://example.test', 'k', 'm', $1::jsonb, TRUE, now(), now())`, invalid); err == nil {
				t.Fatalf("upstreams accepted invalid capabilities %v", invalid)
			}
			if _, err := st.Pool().Exec(ctx, `UPDATE upstreams SET capabilities = $1::jsonb WHERE id = 'legacy-up'`, invalid); err == nil {
				t.Fatalf("upstreams UPDATE accepted invalid capabilities %v", invalid)
			}
		}
		if _, err := st.Pool().Exec(ctx, `UPDATE upstreams SET capabilities = '{"vision":"supported"}'::jsonb WHERE id = 'legacy-up'`); err != nil {
			t.Fatalf("valid capabilities object rejected: %v", err)
		}
		// Partial stored object still normalizes missing tri-states to unknown on read.
		partial, err := st.GetUpstream(ctx, "legacy-up")
		if err != nil || partial.Capabilities.Vision != domain.TriSupported ||
			partial.Capabilities.Reasoning.Support != domain.TriUnknown {
			t.Fatalf("partial stored capabilities read = %+v, %v", partial.Capabilities, err)
		}
	})

	t.Run("preflight_rejects_non_jsonb_types", func(t *testing.T) {
		for _, test := range []struct {
			name, alterSQL, wantColumn, wantActual string
		}{
			{
				name: "capabilities_json_not_jsonb",
				alterSQL: `ALTER TABLE upstreams DROP CONSTRAINT upstreams_capabilities_check;
					ALTER TABLE upstreams DROP COLUMN capabilities;
					ALTER TABLE upstreams ADD COLUMN capabilities JSON NOT NULL DEFAULT '{}'::json`,
				wantColumn: "capabilities", wantActual: "json",
			},
			{
				name: "attachments_text_not_jsonb",
				alterSQL: `ALTER TABLE chat_messages DROP CONSTRAINT chat_messages_attachments_check;
					ALTER TABLE chat_messages DROP COLUMN attachments;
					ALTER TABLE chat_messages ADD COLUMN attachments TEXT NOT NULL DEFAULT '[]'`,
				wantColumn: "attachments", wantActual: "text",
			},
		} {
			t.Run(test.name, func(t *testing.T) {
				ctx := context.Background()
				admin, dsn, _ := legacySchema(t, test.name)
				st, err := store.Open(ctx, dsn)
				if err != nil {
					t.Fatal(err)
				}
				if err := st.Close(); err != nil {
					t.Fatal(err)
				}
				if _, err := admin.Exec(ctx, test.alterSQL); err != nil {
					t.Fatal(err)
				}
				broken, err := store.Open(ctx, dsn)
				if err == nil {
					_ = broken.Close()
					t.Fatalf("migration accepted non-jsonb %s", test.wantColumn)
				}
				if !strings.Contains(err.Error(), "precheck") || !strings.Contains(err.Error(), test.wantColumn) ||
					!strings.Contains(err.Error(), "jsonb") || !strings.Contains(err.Error(), test.wantActual) {
					t.Fatalf("preflight error = %v, want column %s actual %s expected jsonb", err, test.wantColumn, test.wantActual)
				}
			})
		}
	})
}
