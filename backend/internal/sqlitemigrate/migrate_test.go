package sqlitemigrate

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
)

const sqliteSchema = `
CREATE TABLE groups (id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE, note TEXT NOT NULL DEFAULT '', enabled INTEGER NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE members (id TEXT PRIMARY KEY, group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE, name TEXT NOT NULL, protocol TEXT NOT NULL, base_url TEXT NOT NULL, api_key TEXT NOT NULL DEFAULT '', native_model TEXT NOT NULL, headers_json TEXT NOT NULL DEFAULT '{}', enabled INTEGER NOT NULL, position INTEGER NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, UNIQUE(group_id, name));
CREATE INDEX members_group_position_idx ON members(group_id, position);
CREATE TABLE member_runtime (member_id TEXT PRIMARY KEY REFERENCES members(id) ON DELETE CASCADE, cooling_until TEXT, consecutive_failures INTEGER NOT NULL DEFAULT 0, input_tokens INTEGER NOT NULL DEFAULT 0, output_tokens INTEGER NOT NULL DEFAULT 0, cache_read_tokens INTEGER NOT NULL DEFAULT 0, request_count INTEGER NOT NULL DEFAULT 0, updated_at TEXT NOT NULL);`

const (
	groupID   = "11111111-1111-4111-8111-111111111111"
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
	if _, err := db.Exec(`INSERT INTO groups VALUES (?, ?, ?, ?, ?, ?)`, groupID, "public.model", "note with unicode 世界", true, created, updated); err != nil {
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
		if _, err := db.Exec(`INSERT INTO members VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, member.id, groupID, member.name,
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
	if len(snapshot.Groups) != 1 || len(snapshot.Upstreams) != 2 || len(snapshot.GroupUpstreams) != 2 ||
		len(snapshot.Downstreams) != 1 || len(snapshot.DownstreamGroups) != 1 || len(snapshot.Runtime) != 2 {
		t.Fatalf("snapshot counts = %+v", snapshot)
	}
	if snapshot.GroupUpstreams[0].Position != 7 || snapshot.GroupUpstreams[1].Position != 19 ||
		snapshot.GroupUpstreams[0].GroupID != groupID || !snapshot.GroupUpstreams[0].Enabled || !snapshot.GroupUpstreams[1].Enabled ||
		snapshot.Upstreams[0].APIKey != "one-secret" || snapshot.Upstreams[0].Headers["X-A"] != "first" {
		t.Fatalf("snapshot did not retain binding positions, key or headers")
	}
	if snapshot.Upstreams[0].ID != memberOne || snapshot.Upstreams[1].ID != memberTwo ||
		snapshot.Runtime[0].UpstreamID != memberOne || snapshot.Runtime[1].UpstreamID != memberTwo {
		t.Fatal("member IDs were not preserved as upstream IDs")
	}
	if snapshot.Downstreams[0].ID != groupID || snapshot.Downstreams[0].Name != snapshot.Groups[0].Name ||
		snapshot.DownstreamGroups[0].DownstreamID != groupID || snapshot.DownstreamGroups[0].GroupID != groupID ||
		!snapshot.DownstreamGroups[0].Enabled || snapshot.DownstreamGroups[0].Position != 0 {
		t.Fatal("legacy group was not converted to its downstream and binding")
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
	if got := snapshot.Groups[0].CreatedAt.Nanosecond(); got != 123456000 {
		t.Fatalf("created_at nanoseconds = %d, want microsecond normalization", got)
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
	if result.GroupsInserted != 1 || result.UpstreamsInserted != 2 || result.DownstreamsInserted != 1 ||
		result.GroupUpstreamsInserted != 2 || result.DownstreamGroupsInserted != 1 || result.RuntimeInserted != 2 || result.Modified != 0 {
		t.Fatalf("insert result = %+v", result)
	}
	group, err := target.GetGroup(ctx, groupID)
	if err != nil || group.Name != "public.model" || group.Note != "note with unicode 世界" || group.CreatedAt.Nanosecond() != 123456000 {
		t.Fatalf("group migration = %+v, %v", group, err)
	}
	first, err := target.GetUpstream(ctx, memberOne)
	if err != nil || first.APIKey != "one-secret" || first.BaseURL != "https://one.example/prefix/" || first.Headers["X-Z"] != "last" {
		t.Fatalf("upstream migration lost fields: %+v, %v", first, err)
	}
	if first.Defaults == nil || first.Overrides == nil || first.Strip == nil || len(first.Defaults) != 0 || len(first.Overrides) != 0 || len(first.Strip) != 0 {
		t.Fatalf("legacy SQLite migration did not default parameters: %+v", first)
	}
	second, _ := target.GetUpstream(ctx, memberTwo)
	if second.Enabled {
		t.Fatalf("upstream enabled changed: %+v", second)
	}
	bindings, err := target.ListGroupUpstreams(ctx, groupID)
	if err != nil || len(bindings) != 2 || bindings[0].Position != 7 || bindings[0].UpstreamID != memberOne ||
		bindings[1].Position != 19 || bindings[1].UpstreamID != memberTwo || !bindings[0].Enabled || !bindings[1].Enabled {
		t.Fatalf("group upstream bindings changed: %+v, %v", bindings, err)
	}
	downstream, err := target.GetDownstream(ctx, groupID)
	if err != nil || downstream.Name != group.Name || downstream.Note != group.Note || downstream.Enabled != group.Enabled ||
		!downstream.CreatedAt.Equal(group.CreatedAt) || !downstream.UpdatedAt.Equal(group.UpdatedAt) {
		t.Fatalf("downstream does not mirror legacy group: %+v, %v", downstream, err)
	}
	downstreamGroups, err := target.ListDownstreamGroups(ctx, groupID)
	if err != nil || len(downstreamGroups) != 1 || downstreamGroups[0].GroupID != groupID ||
		!downstreamGroups[0].Enabled || downstreamGroups[0].Position != 0 {
		t.Fatalf("downstream group binding changed: %+v, %v", downstreamGroups, err)
	}
	var input, output, cacheRead, requests int64
	if err := target.Pool().QueryRow(ctx, `SELECT SUM(input_tokens), SUM(output_tokens), SUM(cache_read_tokens), SUM(request_count) FROM upstream_runtime`).Scan(&input, &output, &cacheRead, &requests); err != nil {
		t.Fatal(err)
	}
	if input != 110 || output != 220 || cacheRead != 330 || requests != 440 {
		t.Fatalf("usage sums = %d %d %d %d", input, output, cacheRead, requests)
	}
	result, err = Migrate(ctx, path, testenv.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	if result.GroupsInserted != 0 || result.UpstreamsInserted != 0 || result.DownstreamsInserted != 0 ||
		result.GroupUpstreamsInserted != 0 || result.DownstreamGroupsInserted != 0 || result.RuntimeInserted != 0 ||
		result.GroupsSkipped != 1 || result.UpstreamsSkipped != 2 || result.DownstreamsSkipped != 1 ||
		result.GroupUpstreamsSkipped != 2 || result.DownstreamGroupsSkipped != 1 || result.RuntimeSkipped != 2 || result.Modified != 0 {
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
		if _, err := target.Pool().Exec(ctx, `INSERT INTO groups VALUES ($1, $2, $3, $4, $5, $6)`, groupID, "public.model", "note with unicode 世界", true, created, updated); err != nil {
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
		extra, err := target.CreateGroup(context.Background(), "new-production", "do not overwrite", true)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Migrate(context.Background(), path, testenv.DSN(t)); err == nil {
			t.Fatal("extra target row accepted")
		}
		got, err := target.GetGroup(context.Background(), extra.ID)
		if err != nil || got.Note != "do not overwrite" {
			t.Fatal("failed migration removed or changed extra target row")
		}
	})
}
