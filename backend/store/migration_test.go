package store_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/store"
)

const legacyNNDDL = `
CREATE TABLE groups (
    id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE, note TEXT NOT NULL DEFAULT '',
    enabled BOOLEAN NOT NULL, created_at TIMESTAMPTZ NOT NULL, updated_at TIMESTAMPTZ NOT NULL
);
CREATE TABLE upstreams (
    id TEXT PRIMARY KEY, name TEXT NOT NULL, protocol TEXT NOT NULL, base_url TEXT NOT NULL,
    api_key TEXT NOT NULL DEFAULT '', native_model TEXT NOT NULL,
    headers_json JSONB NOT NULL DEFAULT '{}'::jsonb, defaults JSONB NOT NULL DEFAULT '{}'::jsonb,
    overrides JSONB NOT NULL DEFAULT '{}'::jsonb, strip JSONB NOT NULL DEFAULT '[]'::jsonb,
    enabled BOOLEAN NOT NULL, created_at TIMESTAMPTZ NOT NULL, updated_at TIMESTAMPTZ NOT NULL
);
CREATE TABLE downstreams (
    id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE, note TEXT NOT NULL DEFAULT '',
    enabled BOOLEAN NOT NULL, created_at TIMESTAMPTZ NOT NULL, updated_at TIMESTAMPTZ NOT NULL
);
CREATE TABLE group_upstreams (
    group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    upstream_id TEXT NOT NULL REFERENCES upstreams(id) ON DELETE CASCADE,
    enabled BOOLEAN NOT NULL, position INTEGER NOT NULL, PRIMARY KEY (group_id, upstream_id)
);
CREATE TABLE downstream_groups (
    downstream_id TEXT NOT NULL REFERENCES downstreams(id) ON DELETE CASCADE,
    group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    enabled BOOLEAN NOT NULL, position INTEGER NOT NULL, PRIMARY KEY (downstream_id, group_id)
);
CREATE TABLE upstream_runtime (
    upstream_id TEXT PRIMARY KEY REFERENCES upstreams(id) ON DELETE CASCADE,
    cooling_until TIMESTAMPTZ, consecutive_failures INTEGER NOT NULL DEFAULT 0,
    input_tokens BIGINT NOT NULL DEFAULT 0, output_tokens BIGINT NOT NULL DEFAULT 0,
    cache_read_tokens BIGINT NOT NULL DEFAULT 0, request_count BIGINT NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL
);`

func legacySchema(t *testing.T, suffix string) (*pgx.Conn, string, string) {
	t.Helper()
	ctx := context.Background()
	baseDSN := testenv.DSN(t)
	schemaName := testenv.SchemaName() + "_" + suffix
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
		_ = admin.Close(context.Background())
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
	legacyURL, err := url.Parse(baseDSN)
	if err != nil {
		t.Fatal(err)
	}
	query := legacyURL.Query()
	query.Set("search_path", schemaName)
	legacyURL.RawQuery = query.Encode()
	return admin, legacyURL.String(), quotedSchema
}

func requireLegacySchemaUnchanged(t *testing.T, conn *pgx.Conn, downstreamName string) {
	t.Helper()
	ctx := context.Background()
	for _, table := range []string{"groups", "downstream_groups", "group_upstreams"} {
		var regclass *string
		if err := conn.QueryRow(ctx, `SELECT to_regclass($1)`, table).Scan(&regclass); err != nil {
			t.Fatal(err)
		}
		if regclass == nil {
			t.Fatalf("failed preflight removed legacy table %s", table)
		}
	}
	for _, table := range []string{"policies", "policy_upstreams", "policy_cursors", "policy_active_upstreams"} {
		var regclass *string
		if err := conn.QueryRow(ctx, `SELECT to_regclass($1)`, table).Scan(&regclass); err != nil {
			t.Fatal(err)
		}
		if regclass != nil {
			t.Fatalf("failed preflight created %s", table)
		}
	}
	var policyColumn bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = 'downstreams' AND column_name = 'policy_id')`).Scan(&policyColumn); err != nil {
		t.Fatal(err)
	}
	if policyColumn {
		t.Fatal("failed preflight added downstreams.policy_id")
	}
	var name string
	if err := conn.QueryRow(ctx, `SELECT name FROM downstreams WHERE name = $1`, downstreamName).Scan(&name); err != nil || name != downstreamName {
		t.Fatalf("legacy downstream changed: %q, %v", name, err)
	}
}

func TestMigrationRejectsZeroOrMultipleGroupsWithoutSchemaChanges(t *testing.T) {
	for _, test := range []struct {
		name     string
		bindings int
	}{
		{"zero", 0},
		{"multiple", 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			admin, dsn, _ := legacySchema(t, "invalid_"+test.name)
			if _, err := admin.Exec(ctx, legacyNNDDL); err != nil {
				t.Fatal(err)
			}
			now := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
			for _, group := range []struct{ id, name string }{{"group-one", "one"}, {"group-two", "two"}} {
				if _, err := admin.Exec(ctx, `INSERT INTO groups (id, name, enabled, created_at, updated_at)
					VALUES ($1, $2, TRUE, $3, $3)`, group.id, group.name, now); err != nil {
					t.Fatal(err)
				}
			}
			downstreamName := test.name + ".public"
			if _, err := admin.Exec(ctx, `INSERT INTO downstreams (id, name, enabled, created_at, updated_at)
				VALUES ('downstream', $1, TRUE, $2, $2)`, downstreamName, now); err != nil {
				t.Fatal(err)
			}
			for index := 0; index < test.bindings; index++ {
				groupID := []string{"group-one", "group-two"}[index]
				if _, err := admin.Exec(ctx, `INSERT INTO downstream_groups (downstream_id, group_id, enabled, position)
					VALUES ('downstream', $1, TRUE, $2)`, groupID, index); err != nil {
					t.Fatal(err)
				}
			}
			st, err := store.Open(ctx, dsn)
			if err == nil {
				_ = st.Close()
				t.Fatal("migration accepted downstream without exactly one group")
			}
			if !strings.Contains(err.Error(), downstreamName) || !strings.Contains(err.Error(), "precheck") {
				t.Fatalf("migration error must identify downstream and precheck: %v", err)
			}
			requireLegacySchemaUnchanged(t, admin, downstreamName)
		})
	}
}

func TestMigrationPromotesFixedAndEveryLegacyCustomOrder(t *testing.T) {
	ctx := context.Background()
	admin, dsn, _ := legacySchema(t, "unified_modes")
	if _, err := admin.Exec(ctx, `
CREATE TABLE policies (
    id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE, note TEXT NOT NULL DEFAULT '',
    enabled BOOLEAN NOT NULL, mode TEXT NOT NULL DEFAULT 'failover', custom JSONB,
    created_at TIMESTAMPTZ NOT NULL, updated_at TIMESTAMPTZ NOT NULL,
    CONSTRAINT policies_mode_check CHECK (mode IN ('failover', 'round_robin', 'custom')),
    CONSTRAINT policies_custom_check CHECK ((mode = 'custom') = (custom IS NOT NULL))
);
CREATE TABLE downstreams (
    id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE, note TEXT NOT NULL DEFAULT '',
    enabled BOOLEAN NOT NULL, policy_id TEXT, created_at TIMESTAMPTZ NOT NULL, updated_at TIMESTAMPTZ NOT NULL
);`); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, mode := range []string{"failover", "round_robin"} {
		if _, err := admin.Exec(ctx, `INSERT INTO policies (id, name, enabled, mode, custom, created_at, updated_at)
			VALUES ($1, $2, TRUE, $3, NULL, $4, $4)`, "fixed-"+mode, mode, mode, now); err != nil {
			t.Fatal(err)
		}
	}
	orders := []domain.SelectionOrder{
		domain.OrderFailover, domain.OrderRoundRobin, domain.OrderRandom,
		domain.OrderWeightedRandom, domain.OrderWeightedRoundRobin, domain.OrderLeastInflight,
		domain.OrderAdaptive, domain.OrderQuotaAware, domain.OrderCostFirst,
		domain.OrderSessionAffinity, domain.OrderRuleBased, domain.OrderStickyFailover,
	}
	for index, order := range orders {
		config := map[string]any{"order": order, "max_attempts": 1, "retry_on": []string{}}
		switch order {
		case domain.OrderAdaptive:
			config["adaptive"] = map[string]any{"min_samples": 5, "explore_every": 7, "default_output_tokens": 512}
		case domain.OrderSessionAffinity:
			config["affinity"] = map[string]any{"headers": []string{"X-Session-ID"}, "body_paths": []string{"/session"}, "fallback": "round_robin"}
		case domain.OrderCostFirst:
			config["cost"] = map[string]any{"currency": "USD", "default_output_tokens": 256}
		case domain.OrderRuleBased:
			config["rule"] = map[string]any{"rules": []any{map[string]any{"name": "all", "when": []any{}, "where": map[string]any{"regions": []string{}}}}, "unmatched": "all", "fallback_order": "round_robin"}
		}
		raw, err := json.Marshal(config)
		if err != nil {
			t.Fatal(err)
		}
		id := fmt.Sprintf("legacy-%02d", index)
		if _, err := admin.Exec(ctx, `INSERT INTO policies (id, name, enabled, mode, custom, created_at, updated_at)
			VALUES ($1, $2, TRUE, 'custom', $3::jsonb, $4, $4)`, id, "legacy-"+string(order), raw, now); err != nil {
			t.Fatal(err)
		}
	}

	st, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open legacy fixed/custom schema: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	for _, order := range []domain.SelectionOrder{domain.OrderFailover, domain.OrderRoundRobin} {
		policy, err := st.GetPolicy(ctx, "fixed-"+string(order))
		if err != nil || policy.Mode != order || policy.Config != nil {
			t.Fatalf("fixed migration %s = %+v, %v", order, policy, err)
		}
	}
	for index, order := range orders {
		policy, err := st.GetPolicy(ctx, fmt.Sprintf("legacy-%02d", index))
		if err != nil || policy.Mode != order || policy.Config == nil || policy.Config.MaxAttempts != 1 || len(policy.Config.RetryOn) != 0 {
			t.Fatalf("legacy order migration %s = %+v, %v", order, policy, err)
		}
		switch order {
		case domain.OrderAdaptive:
			if policy.Config.Adaptive == nil || policy.Config.Adaptive.MinSamples != 5 || policy.Config.Adaptive.ExploreEvery != 7 || policy.Config.Adaptive.DefaultOutputTokens != 512 {
				t.Fatalf("adaptive config lost: %+v", policy.Config)
			}
		case domain.OrderSessionAffinity:
			if policy.Config.Affinity == nil || len(policy.Config.Affinity.Headers) != 1 || len(policy.Config.Affinity.BodyPaths) != 1 || policy.Config.Affinity.Fallback != "round_robin" {
				t.Fatalf("affinity config lost: %+v", policy.Config)
			}
		case domain.OrderCostFirst:
			if policy.Config.Cost == nil || policy.Config.Cost.Currency != "USD" || policy.Config.Cost.DefaultOutputTokens != 256 {
				t.Fatalf("cost config lost: %+v", policy.Config)
			}
		case domain.OrderRuleBased:
			if policy.Config.Rule == nil || len(policy.Config.Rule.Rules) != 1 || policy.Config.Rule.Rules[0].Name != "all" || policy.Config.Rule.FallbackOrder != "round_robin" {
				t.Fatalf("rule config lost: %+v", policy.Config)
			}
		}
		raw, err := json.Marshal(policy)
		if err != nil || !strings.Contains(string(raw), `"config":`) || strings.Contains(string(raw), `"custom":`) || strings.Contains(string(raw), `"order":`) {
			t.Fatalf("migrated public policy JSON = %s, %v", raw, err)
		}
	}
	var legacyChecks int
	if err := st.Pool().QueryRow(ctx, `SELECT count(*) FROM pg_constraint
		WHERE conrelid = 'policies'::regclass AND conname = 'policies_custom_check'`).Scan(&legacyChecks); err != nil || legacyChecks != 0 {
		t.Fatalf("legacy custom CHECK survived: %d, %v", legacyChecks, err)
	}
	if _, err := st.Pool().Exec(ctx, `INSERT INTO policies (id, name, enabled, mode, custom, created_at, updated_at)
		VALUES ('invalid-custom', 'invalid-custom', TRUE, 'custom', NULL, $1, $1)`, now); err == nil {
		t.Fatal("rebuilt mode CHECK accepted custom")
	}
	if _, err := st.Pool().Exec(ctx, `INSERT INTO policies (id, name, enabled, mode, custom, created_at, updated_at)
		VALUES ('nullable-config', 'nullable-config', TRUE, 'random', NULL, $1, $1),
		('nonnull-config', 'nonnull-config', TRUE, 'failover', '{"max_attempts":0,"retry_on":["transport"]}', $1, $1)`, now); err != nil {
		t.Fatalf("unified CHECK restricted config nullability: %v", err)
	}
	again, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("idempotent unified migration: %v", err)
	}
	t.Cleanup(func() { _ = again.Close() })
}

func TestMigrationPreservesSingleGroupIdentityOrderAndRuntime(t *testing.T) {
	ctx := context.Background()
	admin, dsn, _ := legacySchema(t, "single")
	if _, err := admin.Exec(ctx, legacyNNDDL); err != nil {
		t.Fatal(err)
	}
	createdAt := time.Date(2025, 1, 2, 3, 4, 5, 123456000, time.UTC)
	updatedAt := time.Date(2025, 2, 3, 4, 5, 6, 654321000, time.UTC)
	if _, err := admin.Exec(ctx, `INSERT INTO groups (id, name, note, enabled, created_at, updated_at)
		VALUES ('group-id', 'internal policy', 'legacy note', TRUE, $1, $2)`, createdAt, updatedAt); err != nil {
		t.Fatal(err)
	}
	for _, upstream := range []struct {
		id, name, protocol, apiKey string
		position                   int
		enabled                    bool
	}{{"upstream-late", "late", "openai_chat", "legacy-secret", 9, true}, {"upstream-early", "early", "anthropic", "", 2, false}} {
		if _, err := admin.Exec(ctx, `INSERT INTO upstreams
			(id, name, protocol, base_url, api_key, native_model, enabled, created_at, updated_at)
			VALUES ($1, $2, $3, 'https://legacy.example', $4, 'native', TRUE, $5, $6)`,
			upstream.id, upstream.name, upstream.protocol, upstream.apiKey, createdAt, updatedAt); err != nil {
			t.Fatal(err)
		}
		if _, err := admin.Exec(ctx, `INSERT INTO group_upstreams (group_id, upstream_id, enabled, position)
			VALUES ('group-id', $1, $2, $3)`, upstream.id, upstream.enabled, upstream.position); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := admin.Exec(ctx, `INSERT INTO downstreams (id, name, note, enabled, created_at, updated_at)
		VALUES ('downstream-id', 'public.model', 'downstream note', TRUE, $1, $2)`, createdAt, updatedAt); err != nil {
		t.Fatal(err)
	}
	// A disabled old binding disables the migrated downstream, not the Policy.
	if _, err := admin.Exec(ctx, `INSERT INTO downstream_groups (downstream_id, group_id, enabled, position)
		VALUES ('downstream-id', 'group-id', FALSE, 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, `INSERT INTO upstream_runtime
		(upstream_id, consecutive_failures, input_tokens, output_tokens, cache_read_tokens, request_count, updated_at)
		VALUES ('upstream-late', 4, 100, 200, 300, 400, $1)`, updatedAt); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open legacy N:N schema: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	policy, err := st.GetPolicy(ctx, "group-id")
	if err != nil || policy.ID != "group-id" || policy.Name != "internal policy" || policy.Mode != domain.OrderFailover ||
		policy.Config != nil || !policy.CreatedAt.Equal(createdAt) || !policy.UpdatedAt.Equal(updatedAt) {
		t.Fatalf("migrated policy = %+v, %v", policy, err)
	}
	if len(policy.Upstreams) != 2 || policy.Upstreams[0].UpstreamID != "upstream-early" || policy.Upstreams[0].Position != 2 ||
		policy.Upstreams[0].Weight != 1 || policy.Upstreams[1].Weight != 1 ||
		policy.Upstreams[0].Enabled || policy.Upstreams[0].Upstream.APIKey != "" || policy.Upstreams[0].Upstream.Read().APIKeyConfigured ||
		policy.Upstreams[0].Upstream.Logo != (domain.Logo{Kind: domain.LogoDefault}) ||
		policy.Upstreams[1].UpstreamID != "upstream-late" || policy.Upstreams[1].Position != 9 ||
		!policy.Upstreams[1].Enabled || policy.Upstreams[1].Upstream.APIKey != "legacy-secret" ||
		policy.Upstreams[1].Upstream.Logo != (domain.Logo{Kind: domain.LogoDefault}) {
		t.Fatalf("migrated member order = %+v", policy.Upstreams)
	}
	for _, binding := range policy.Upstreams {
		upstream := binding.Upstream
		if upstream.Routing.Region != "" || upstream.Routing.Pricing.InputMicrosPerMillion != 0 ||
			upstream.Routing.Quota.RequestsPerMinute != 0 || len(upstream.Routing.Tags) != 0 {
			t.Fatalf("legacy migration populated routing facts: %+v", upstream.Routing)
		}
		if upstream.Efforts == nil || len(upstream.Efforts) != 0 || upstream.EffortBudgets == nil || len(upstream.EffortBudgets) != 0 ||
			upstream.EffortFormat != "" || upstream.EffortIn != "" || upstream.EffortOff != "" || upstream.EffortEnabled {
			t.Fatalf("legacy migration enabled or dropped effort defaults: %+v", upstream)
		}
		caps := upstream.Capabilities
		if caps.Vision != domain.TriUnknown || caps.Reasoning.Support != domain.TriUnknown ||
			caps.Reasoning.SupportsOff != domain.TriUnknown || caps.Reasoning.SupportsBudget != domain.TriUnknown ||
			caps.Reasoning.LevelsKnown || caps.Reasoning.Levels != nil {
			t.Fatalf("legacy migration capabilities not all unknown: %+v", caps)
		}
	}
	downstream, err := st.GetDownstream(ctx, "downstream-id")
	if err != nil || downstream.ID != "downstream-id" || downstream.PolicyID != "group-id" || downstream.Enabled ||
		downstream.Note != "downstream note" || !downstream.CreatedAt.Equal(createdAt) {
		t.Fatalf("migrated downstream = %+v, %v", downstream, err)
	}
	var usage domain.Usage
	var failures int
	if err := st.Pool().QueryRow(ctx, `SELECT consecutive_failures, input_tokens, output_tokens, cache_read_tokens, request_count
		FROM upstream_runtime WHERE upstream_id = 'upstream-late'`).Scan(&failures, &usage.InputTokens, &usage.OutputTokens,
		&usage.CacheReadTokens, &usage.RequestCount); err != nil {
		t.Fatal(err)
	}
	if failures != 4 || usage != (domain.Usage{InputTokens: 100, OutputTokens: 200, CacheReadTokens: 300, RequestCount: 400}) {
		t.Fatalf("migrated runtime = failures %d usage %+v", failures, usage)
	}
	var ttft, throughput, lastTTFT, lastThroughput *float64
	var latencySamples, throughputSamples int64
	var performanceUpdated *time.Time
	if err := st.Pool().QueryRow(ctx, `SELECT ttft_ewma_ms, throughput_ewma_tps, last_ttft_ms,
		last_throughput_tps, latency_samples, throughput_samples, performance_updated_at
		FROM upstream_runtime WHERE upstream_id = 'upstream-late'`).Scan(&ttft, &throughput, &lastTTFT,
		&lastThroughput, &latencySamples, &throughputSamples, &performanceUpdated); err != nil {
		t.Fatal(err)
	}
	if ttft != nil || throughput != nil || lastTTFT != nil || lastThroughput != nil || performanceUpdated != nil ||
		latencySamples != 0 || throughputSamples != 0 {
		t.Fatal("legacy cumulative usage was converted into performance observations")
	}
	if count := countStoreRows(t, st, `SELECT count(*) FROM upstream_usage_windows`); count != 0 {
		t.Fatalf("legacy cumulative usage was backfilled into %d windows", count)
	}
	if _, err := st.Pool().Exec(ctx, `UPDATE policy_upstreams SET weight = 0 WHERE policy_id = 'group-id' AND upstream_id = 'upstream-late'`); err == nil {
		t.Fatal("weight CHECK accepted zero")
	}
	for _, oldTable := range []string{"groups", "group_upstreams", "downstream_groups"} {
		var regclass *string
		if err := st.Pool().QueryRow(ctx, `SELECT to_regclass($1)`, oldTable).Scan(&regclass); err != nil {
			t.Fatal(err)
		}
		if regclass != nil {
			t.Fatalf("legacy table %s survived successful migration", oldTable)
		}
	}
	var cursorTable *string
	if err := st.Pool().QueryRow(ctx, `SELECT to_regclass('policy_cursors')`).Scan(&cursorTable); err != nil || cursorTable == nil {
		t.Fatalf("policy cursor table missing: %v", err)
	}
	if _, err := st.Pool().Exec(ctx, `INSERT INTO policy_cursors (policy_id, protocol, next_offset)
		VALUES ('group-id', 'openai_chat', -1)`); err == nil {
		t.Fatal("cursor accepted a negative offset")
	}

	again, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("second Open after migration: %v", err)
	}
	t.Cleanup(func() { _ = again.Close() })
	if count := countStoreRows(t, again, `SELECT count(*) FROM policies`); count != 1 {
		t.Fatalf("second Open duplicated policies: %d", count)
	}
	if count := countStoreRows(t, again, `SELECT count(*) FROM policy_upstreams`); count != 2 {
		t.Fatalf("second Open duplicated members: %d", count)
	}
	if count := countStoreRows(t, again, `SELECT count(*) FROM upstream_runtime`); count != 1 {
		t.Fatalf("second Open duplicated runtime: %d", count)
	}
}
