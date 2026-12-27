package sqlitemigrate

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/cache"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/store"
)

const sqliteSchema = `
CREATE TABLE groups (id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE, note TEXT NOT NULL DEFAULT '', enabled INTEGER NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE members (id TEXT PRIMARY KEY, group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE, name TEXT NOT NULL, protocol TEXT NOT NULL, base_url TEXT NOT NULL, api_key TEXT NOT NULL DEFAULT '', native_model TEXT NOT NULL, headers_json TEXT NOT NULL DEFAULT '{}', enabled INTEGER NOT NULL, position INTEGER NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, UNIQUE(group_id, name));
CREATE INDEX members_group_position_idx ON members(group_id, position);
CREATE TABLE member_runtime (member_id TEXT PRIMARY KEY REFERENCES members(id) ON DELETE CASCADE, cooling_until TEXT, consecutive_failures INTEGER NOT NULL DEFAULT 0, input_tokens INTEGER NOT NULL DEFAULT 0, output_tokens INTEGER NOT NULL DEFAULT 0, cache_read_tokens INTEGER NOT NULL DEFAULT 0, request_count INTEGER NOT NULL DEFAULT 0, updated_at TEXT NOT NULL);`

const (
	policyID  = "11111111-1111-4111-8111-111111111111"
	memberOne = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	memberTwo = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
)

func newSQLite(t *testing.T) (string, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "relay-backup.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(sqliteSchema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return path, db
}

func seedSQLite(t *testing.T, db *sql.DB) {
	t.Helper()
	created := "2025-01-02T03:04:05.123456Z"
	updated := "2025-02-03T04:05:06.654321Z"
	if _, err := db.Exec(`INSERT INTO groups VALUES (?, ?, ?, ?, ?, ?)`, policyID, "public.model", "note with unicode 世界", true, created, updated); err != nil {
		t.Fatal(err)
	}
	members := []struct {
		id, name, protocol, base, key, native, headers string
		enabled                                        bool
		position                                       int
	}{
		{memberOne, "first", "openai_chat", "https://one.example/prefix/", "one-secret", "native-one", `{"X-Z":"last","X-A":"first"}`, true, 7},
		{memberTwo, "second", "anthropic", "https://two.example", "", "native-two", `{}`, false, 19},
	}
	for _, member := range members {
		if _, err := db.Exec(`INSERT INTO members VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, member.id, policyID, member.name,
			member.protocol, member.base, member.key, member.native, member.headers, member.enabled, member.position, created, updated); err != nil {
			t.Fatal(err)
		}
	}
	cooling := "2026-03-04T05:06:07.123456Z"
	if _, err := db.Exec(`INSERT INTO member_runtime VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, memberOne, cooling, 4, int64(100), int64(200), int64(300), int64(400), updated); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO member_runtime VALUES (?, NULL, ?, ?, ?, ?, ?, ?)`, memberTwo, 2, int64(10), int64(20), int64(30), int64(40), updated); err != nil {
		t.Fatal(err)
	}
}

func TestBackupAndReadSnapshotAllFields(t *testing.T) {
	path, db := newSQLite(t)
	seedSQLite(t, db)
	beforeRaw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	before := sha256.Sum256(beforeRaw)
	backup := filepath.Join(t.TempDir(), "consistent.db")
	if err := Backup(context.Background(), path, backup); err != nil {
		t.Fatal(err)
	}
	afterRaw, _ := os.ReadFile(path)
	if after := sha256.Sum256(afterRaw); before != after {
		t.Fatal("backup modified the SQLite source")
	}
	snapshot, err := ReadSnapshot(context.Background(), backup)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Policies) != 1 || len(snapshot.Upstreams) != 2 || len(snapshot.PolicyUpstreams) != 2 ||
		len(snapshot.Downstreams) != 1 || len(snapshot.Runtime) != 2 {
		t.Fatalf("snapshot counts = %+v", snapshot)
	}
	policy := snapshot.Policies[0]
	if policy.ID != policyID || policy.Mode != domain.OrderFailover || policy.Config != nil {
		t.Fatalf("legacy group did not become a default failover policy: %+v", policy)
	}
	if snapshot.PolicyUpstreams[0].Position != 7 || snapshot.PolicyUpstreams[1].Position != 19 ||
		snapshot.PolicyUpstreams[0].Weight != 1 || snapshot.PolicyUpstreams[1].Weight != 1 ||
		snapshot.PolicyUpstreams[0].PolicyID != policyID || !snapshot.PolicyUpstreams[0].Enabled || !snapshot.PolicyUpstreams[1].Enabled ||
		snapshot.Upstreams[0].APIKey != "one-secret" || snapshot.Upstreams[0].Headers["X-A"] != "first" {
		t.Fatalf("snapshot did not retain policy binding positions, key or headers")
	}
	if snapshot.Upstreams[0].ID != memberOne || snapshot.Upstreams[1].ID != memberTwo ||
		snapshot.Runtime[0].UpstreamID != memberOne || snapshot.Runtime[1].UpstreamID != memberTwo {
		t.Fatal("member IDs were not preserved as upstream IDs")
	}
	if snapshot.Downstreams[0].ID != policyID || snapshot.Downstreams[0].Name != policy.Name ||
		snapshot.Downstreams[0].PolicyID != policyID || snapshot.Downstreams[0].Enabled != policy.Enabled {
		t.Fatal("legacy group was not converted to a downstream with a direct policy reference")
	}
	if snapshot.Upstreams[0].Routing.Region != "" || len(snapshot.Upstreams[0].Routing.Tags) != 0 {
		t.Fatalf("legacy SQLite routing was not empty: %+v", snapshot.Upstreams[0].Routing)
	}
	if snapshot.Upstreams[0].Defaults == nil || snapshot.Upstreams[0].Overrides == nil || snapshot.Upstreams[0].Strip == nil ||
		len(snapshot.Upstreams[0].Defaults) != 0 || len(snapshot.Upstreams[0].Overrides) != 0 || len(snapshot.Upstreams[0].Strip) != 0 {
		t.Fatalf("legacy SQLite parameters were not empty: %+v", snapshot.Upstreams[0])
	}
	if snapshot.Runtime[0].CoolingUntil == nil || snapshot.Runtime[1].CoolingUntil != nil {
		t.Fatal("cooling nullability changed")
	}
	if err := Backup(context.Background(), path, backup); err == nil {
		t.Fatal("existing backup was overwritten")
	}
}

func TestReadSnapshotNormalizesSubMicroseconds(t *testing.T) {
	path, db := newSQLite(t)
	seedSQLite(t, db)
	if _, err := db.Exec(`UPDATE groups SET created_at = '2025-01-02T03:04:05.123456789Z'`); err != nil {
		t.Fatal(err)
	}
	snapshot, err := ReadSnapshot(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if got := snapshot.Policies[0].CreatedAt.Nanosecond(); got != 123456000 {
		t.Fatalf("created_at nanoseconds = %d, want microsecond normalization", got)
	}
}

func TestSQLiteLegacyCustomOrderBecomesUnifiedModeConfig(t *testing.T) {
	path, db := newSQLite(t)
	seedSQLite(t, db)
	if _, err := db.Exec(`ALTER TABLE groups ADD COLUMN mode TEXT NOT NULL DEFAULT 'failover';
		ALTER TABLE groups ADD COLUMN custom TEXT;
		UPDATE groups SET mode = 'custom', custom = '{"order":"adaptive","max_attempts":4,"retry_on":["transport","status_5xx"],"adaptive":{"min_samples":5,"explore_every":9,"default_output_tokens":512}}';`); err != nil {
		t.Fatal(err)
	}
	snapshot, err := ReadSnapshot(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	policy := snapshot.Policies[0]
	if policy.Mode != domain.OrderAdaptive || policy.Config == nil || policy.Config.MaxAttempts != 4 ||
		len(policy.Config.RetryOn) != 2 || policy.Config.Adaptive == nil || policy.Config.Adaptive.MinSamples != 5 ||
		policy.Config.Adaptive.ExploreEvery != 9 || policy.Config.Adaptive.DefaultOutputTokens != 512 {
		t.Fatalf("SQLite unified policy = %+v", policy)
	}
	raw, err := json.Marshal(policy)
	if err != nil || !strings.Contains(string(raw), `"mode":"adaptive"`) || !strings.Contains(string(raw), `"config":`) ||
		strings.Contains(string(raw), `"custom":`) || strings.Contains(string(raw), `"order":`) {
		t.Fatalf("SQLite public policy JSON = %s, %v", raw, err)
	}

	target := testenv.Store(t)
	result, err := Migrate(context.Background(), path, testenv.DSN(t))
	if err != nil || result.PoliciesInserted != 1 {
		t.Fatalf("migrate unified SQLite policy = %+v, %v", result, err)
	}
	stored, err := target.GetPolicy(context.Background(), policyID)
	if err != nil || stored.Mode != domain.OrderAdaptive || stored.Config == nil || stored.Config.MaxAttempts != 4 ||
		stored.Config.Adaptive == nil || stored.Config.Adaptive.ExploreEvery != 9 {
		t.Fatalf("migrated SQLite policy = %+v, %v", stored, err)
	}
}

func TestReadSnapshotRejectsBadData(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*sql.DB) error
	}{
		{"headers array", func(db *sql.DB) error {
			_, err := db.Exec(`UPDATE members SET headers_json = '[]' WHERE id = ?`, memberOne)
			return err
		}},
		{"headers non-string", func(db *sql.DB) error {
			_, err := db.Exec(`UPDATE members SET headers_json = '{"X":1}' WHERE id = ?`, memberOne)
			return err
		}},
		{"bad timestamp", func(db *sql.DB) error { _, err := db.Exec(`UPDATE groups SET created_at = 'yesterday'`); return err }},
		{"bad protocol", func(db *sql.DB) error {
			_, err := db.Exec(`UPDATE members SET protocol = 'gemini' WHERE id = ?`, memberOne)
			return err
		}},
		{"foreign key", func(db *sql.DB) error {
			_, err := db.Exec(`INSERT INTO member_runtime VALUES ('orphan', NULL, 0, 0, 0, 0, 0, '2025-01-02T03:04:05Z')`)
			return err
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			path, db := newSQLite(t)
			seedSQLite(t, db)
			if err := test.mutate(db); err != nil {
				t.Fatal(err)
			}
			if _, err := ReadSnapshot(context.Background(), path); err == nil {
				t.Fatal("bad SQLite snapshot accepted")
			}
		})
	}
}

func TestMigrateAllFieldsSumsAndIdempotence(t *testing.T) {
	path, db := newSQLite(t)
	seedSQLite(t, db)
	target := testenv.Store(t)
	ctx := context.Background()
	result, err := Migrate(ctx, path, testenv.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	if result.PoliciesInserted != 1 || result.UpstreamsInserted != 2 || result.DownstreamsInserted != 1 ||
		result.PolicyUpstreamsInserted != 2 || result.RuntimeInserted != 2 || result.Modified != 0 {
		t.Fatalf("insert result = %+v", result)
	}
	policy, err := target.GetPolicy(ctx, policyID)
	if err != nil || policy.Name != "public.model" || policy.Note != "note with unicode 世界" ||
		policy.Mode != domain.OrderFailover || policy.Config != nil || policy.CreatedAt.Nanosecond() != 123456000 {
		t.Fatalf("policy migration = %+v, %v", policy, err)
	}
	first, err := target.GetUpstream(ctx, memberOne)
	if err != nil || first.APIKey != "one-secret" || first.BaseURL != "https://one.example/prefix/" || first.Headers["X-Z"] != "last" {
		t.Fatalf("upstream migration lost fields: %+v, %v", first, err)
	}
	if first.Routing.Region != "" || len(first.Routing.Tags) != 0 {
		t.Fatalf("legacy SQLite migration populated routing: %+v", first.Routing)
	}
	var rawRouting string
	if err := target.Pool().QueryRow(ctx, `SELECT routing::text FROM upstreams WHERE id = $1`, memberOne).Scan(&rawRouting); err != nil {
		t.Fatal(err)
	}
	if rawRouting != "{}" {
		t.Fatalf("SQLite migration routing default = %s, want {}", rawRouting)
	}
	if first.Defaults == nil || first.Overrides == nil || first.Strip == nil || len(first.Defaults) != 0 || len(first.Overrides) != 0 || len(first.Strip) != 0 {
		t.Fatalf("legacy SQLite migration did not default parameters: %+v", first)
	}
	second, _ := target.GetUpstream(ctx, memberTwo)
	if second.Enabled {
		t.Fatalf("upstream enabled changed: %+v", second)
	}
	bindings := policy.Upstreams
	if len(bindings) != 2 || bindings[0].Position != 7 || bindings[0].UpstreamID != memberOne ||
		bindings[1].Position != 19 || bindings[1].UpstreamID != memberTwo || bindings[0].Weight != 1 || bindings[1].Weight != 1 ||
		!bindings[0].Enabled || !bindings[1].Enabled {
		t.Fatalf("policy upstream bindings changed: %+v", bindings)
	}
	downstream, err := target.GetDownstream(ctx, policyID)
	if err != nil || downstream.Name != policy.Name || downstream.Note != policy.Note || downstream.Enabled != policy.Enabled ||
		downstream.PolicyID != policyID || !downstream.CreatedAt.Equal(policy.CreatedAt) || !downstream.UpdatedAt.Equal(policy.UpdatedAt) {
		t.Fatalf("downstream does not mirror legacy group and reference its policy: %+v, %v", downstream, err)
	}
	var input, output, cacheRead, requests int64
	if err := target.Pool().QueryRow(ctx, `SELECT SUM(input_tokens), SUM(output_tokens), SUM(cache_read_tokens), SUM(request_count) FROM upstream_runtime`).Scan(&input, &output, &cacheRead, &requests); err != nil {
		t.Fatal(err)
	}
	if input != 110 || output != 220 || cacheRead != 330 || requests != 440 {
		t.Fatalf("usage sums = %d %d %d %d", input, output, cacheRead, requests)
	}
	var performanceValues int
	if err := target.Pool().QueryRow(ctx, `SELECT COUNT(*) FROM upstream_runtime
		WHERE ttft_ewma_ms IS NOT NULL OR throughput_ewma_tps IS NOT NULL OR last_ttft_ms IS NOT NULL
		OR last_throughput_tps IS NOT NULL OR performance_updated_at IS NOT NULL
		OR latency_samples <> 0 OR throughput_samples <> 0`).Scan(&performanceValues); err != nil {
		t.Fatal(err)
	}
	if performanceValues != 0 {
		t.Fatal("SQLite migration fabricated runtime performance observations")
	}
	var windows int
	if err := target.Pool().QueryRow(ctx, `SELECT COUNT(*) FROM upstream_usage_windows`).Scan(&windows); err != nil {
		t.Fatal(err)
	}
	if windows != 0 {
		t.Fatalf("SQLite migration fabricated %d usage windows", windows)
	}
	result, err = Migrate(ctx, path, testenv.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	if result.PoliciesInserted != 0 || result.UpstreamsInserted != 0 || result.DownstreamsInserted != 0 ||
		result.PolicyUpstreamsInserted != 0 || result.RuntimeInserted != 0 ||
		result.PoliciesSkipped != 1 || result.UpstreamsSkipped != 2 || result.DownstreamsSkipped != 1 ||
		result.PolicyUpstreamsSkipped != 2 || result.RuntimeSkipped != 2 || result.Modified != 0 {
		t.Fatalf("idempotent result = %+v", result)
	}
}

func TestMigrateExtendedMemberParamsAndComparison(t *testing.T) {
	path, db := newSQLite(t)
	seedSQLite(t, db)
	if _, err := db.Exec(`ALTER TABLE members ADD COLUMN defaults TEXT NOT NULL DEFAULT '{}';
		ALTER TABLE members ADD COLUMN overrides TEXT NOT NULL DEFAULT '{}';
		ALTER TABLE members ADD COLUMN strip TEXT NOT NULL DEFAULT '[]';`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE members SET defaults = ?, overrides = ?, strip = ? WHERE id = ?`,
		`{"temperature":0.2,"integer":9007199254740993}`, `{"metadata":{"forced":true}}`, `["metadata.remove","obsolete"]`, memberOne); err != nil {
		t.Fatal(err)
	}
	target := testenv.Store(t)
	ctx := context.Background()
	if _, err := Migrate(ctx, path, testenv.DSN(t)); err != nil {
		t.Fatal(err)
	}
	member, err := target.GetUpstream(ctx, memberOne)
	if err != nil {
		t.Fatal(err)
	}
	if member.Defaults["temperature"] != json.Number("0.2") || member.Defaults["integer"] != json.Number("9007199254740993") ||
		member.Overrides["metadata"].(map[string]any)["forced"] != true || len(member.Strip) != 2 || member.Strip[0] != "metadata.remove" {
		t.Fatalf("extended SQLite parameters changed during migration: %+v", member)
	}
	result, err := Migrate(ctx, path, testenv.DSN(t))
	if err != nil || result.UpstreamsSkipped != 2 || result.UpstreamsInserted != 0 {
		t.Fatalf("extended migration was not idempotent: %+v, %v", result, err)
	}
	if _, err := db.Exec(`UPDATE members SET overrides = '{"changed":true}' WHERE id = ?`, memberOne); err != nil {
		t.Fatal(err)
	}
	if _, err := Migrate(ctx, path, testenv.DSN(t)); err == nil {
		t.Fatal("member parameter conflict was not detected")
	}
}

func TestMigrateConflictAndExtraTargetRollBack(t *testing.T) {
	t.Run("same id different content", func(t *testing.T) {
		path, db := newSQLite(t)
		seedSQLite(t, db)
		target := testenv.Store(t)
		if _, err := Migrate(context.Background(), path, testenv.DSN(t)); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`UPDATE members SET api_key = 'changed-secret' WHERE id = ?`, memberOne); err != nil {
			t.Fatal(err)
		}
		if _, err := Migrate(context.Background(), path, testenv.DSN(t)); err == nil {
			t.Fatal("conflicting member overwritten")
		}
		member, err := target.GetUpstream(context.Background(), memberOne)
		if err != nil || member.APIKey != "one-secret" {
			t.Fatal("conflict changed PostgreSQL")
		}
	})
	t.Run("transaction rolls back earlier inserts", func(t *testing.T) {
		path, db := newSQLite(t)
		seedSQLite(t, db)
		target := testenv.Store(t)
		ctx := context.Background()
		created := time.Date(2025, 1, 2, 3, 4, 5, 123456000, time.UTC)
		updated := time.Date(2025, 2, 3, 4, 5, 6, 654321000, time.UTC)
		if _, err := target.Pool().Exec(ctx, `INSERT INTO policies (id, name, note, enabled, mode, custom, created_at, updated_at)
			VALUES ($1, $2, $3, $4, 'failover', NULL, $5, $6)`, policyID, "public.model", "note with unicode 世界", true, created, updated); err != nil {
			t.Fatal(err)
		}
		if _, err := target.Pool().Exec(ctx, `INSERT INTO upstreams
			(id, name, protocol, base_url, api_key, native_model, headers_json, enabled, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8, $9, $10)`,
			memberTwo, "second", "anthropic", "https://two.example", "target-newer", "native-two", `{}`, false, created, updated); err != nil {
			t.Fatal(err)
		}
		if _, err := Migrate(ctx, path, testenv.DSN(t)); err == nil {
			t.Fatal("conflicting target member accepted")
		}
		if _, err := target.GetUpstream(ctx, memberOne); err == nil {
			t.Fatal("member inserted before a later conflict survived rollback")
		}
		member, err := target.GetUpstream(ctx, memberTwo)
		if err != nil || member.APIKey != "target-newer" {
			t.Fatal("conflict overwrote target member")
		}
	})
	t.Run("extra target", func(t *testing.T) {
		path, db := newSQLite(t)
		seedSQLite(t, db)
		target := testenv.Store(t)
		if _, err := Migrate(context.Background(), path, testenv.DSN(t)); err != nil {
			t.Fatal(err)
		}
		extra, err := target.CreatePolicy(context.Background(), domain.PolicyInput{
			Name: "new-production", Note: "do not overwrite", Enabled: false, Mode: domain.OrderFailover,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Migrate(context.Background(), path, testenv.DSN(t)); err == nil {
			t.Fatal("extra target row accepted")
		}
		got, err := target.GetPolicy(context.Background(), extra.ID)
		if err != nil || got.Note != "do not overwrite" {
			t.Fatal("failed migration removed or changed extra target row")
		}
	})
}

func TestMigrateInvalidatesRouteCacheAfterCommit(t *testing.T) {
	path, db := newSQLite(t)
	seedSQLite(t, db)
	target := testenv.Store(t)
	backend := testenv.RedisRequired(t)
	configured := cache.New(backend, time.Minute)
	ctx := context.Background()
	if err := backend.Set(ctx, cache.RoutesKey(), []byte("stale"), time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := backend.Set(ctx, store.RoutesCacheKey, []byte("stale-v5"), time.Minute); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"msr:v6:routes": "stale-v6",
		"msr:v5:routes": "stale-v5",
		"msr:v4:routes": "stale-v4",
	} {
		if err := backend.Set(ctx, key, []byte(value), time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, key := range []string{store.RoutesCacheKey, "msr:v6:routes", "msr:v5:routes", "msr:v4:routes"} {
			_ = backend.Del(context.Background(), key)
		}
	})
	if _, err := Migrate(ctx, path, testenv.DSN(t), configured); err != nil {
		t.Fatal(err)
	}
	if raw, err := backend.Get(ctx, cache.RoutesKey()); err == nil || len(raw) != 0 {
		t.Fatalf("legacy route cache was not invalidated after commit: %q, %v", raw, err)
	}
	for _, key := range []string{store.RoutesCacheKey, "msr:v6:routes", "msr:v5:routes", "msr:v4:routes"} {
		if raw, err := backend.Get(ctx, key); err == nil || len(raw) != 0 {
			t.Fatalf("route cache %s was not invalidated after commit: %q, %v", key, raw, err)
		}
	}
	if _, err := target.GetPolicy(ctx, policyID); err != nil {
		t.Fatalf("migration did not commit before cache validation: %v", err)
	}
}

func TestResultOutputContainsOnlyPolicyCounts(t *testing.T) {
	result := Result{
		PoliciesInserted: 1, PoliciesSkipped: 2, UpstreamsInserted: 3, UpstreamsSkipped: 4,
		DownstreamsInserted: 5, DownstreamsSkipped: 6, PolicyUpstreamsInserted: 7, PolicyUpstreamsSkipped: 8,
		RuntimeInserted: 9, RuntimeSkipped: 10, Modified: 11,
	}
	want := "policies=1/2 downstreams=5/6 upstreams=3/4 policy_upstreams=7/8 runtime=9/10 modified=11"
	if got := result.String(); got != want {
		t.Fatalf("Result.String() = %q, want %q", got, want)
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	for _, legacy := range []string{"groups_inserted", "groups_skipped", "group_upstreams", "downstream_groups"} {
		if strings.Contains(string(raw), legacy) {
			t.Fatalf("CLI JSON contains legacy count %q: %s", legacy, raw)
		}
	}
	var counts map[string]int
	if err := json.Unmarshal(raw, &counts); err != nil {
		t.Fatal(err)
	}
	if len(counts) != 11 || counts["policies_inserted"] != 1 || counts["policies_skipped"] != 2 ||
		counts["policy_upstreams_inserted"] != 7 || counts["policy_upstreams_skipped"] != 8 || counts["modified"] != 11 {
		t.Fatalf("CLI JSON counts = %s", raw)
	}
}
