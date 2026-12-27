package settings

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/svclog"
	"github.com/jackc/pgx/v5/pgxpool"
)

func withCapturedDefaultSlog(t *testing.T) (*svclog.Ring, *bytes.Buffer) {
	t.Helper()
	prev := slog.Default()
	var stdout bytes.Buffer
	ring := svclog.NewRing(100)
	logger := slog.New(svclog.Tee(slog.NewJSONHandler(&stdout, nil), ring))
	slog.SetDefault(logger)
	t.Cleanup(func() { slog.SetDefault(prev) })
	return ring, &stdout
}

func validServiceInput(gatewayKey string) Input {
	return Input{
		GatewayKey: gatewayKey, CooldownThreshold: 3, CooldownDurationSeconds: 60,
		ResponseHeaderTimeoutSeconds: 30, StreamIdleTimeoutSeconds: 60, LogRetentionDays: 7,
	}
}

func TestSettingsApplyValidateFailureLogsWithoutKeyLeak(t *testing.T) {
	ring, stdout := withCapturedDefaultSlog(t)
	s := &Service{managementKey: "admin-secret"}
	s.current.Store(&Settings{GatewayKey: "sk-old-key"})

	secretInInput := "sk-bad key with space and secret"
	_, err := s.Apply(context.Background(), Input{GatewayKey: secretInInput})
	if err == nil {
		t.Fatal("expected validate error")
	}
	entries, _, _ := ring.Since(0, 100)
	if len(entries) != 1 {
		t.Fatalf("ring len = %d, want 1", len(entries))
	}
	e := entries[0]
	if e.Level != "warn" || e.Source != "proxy" || !strings.HasPrefix(e.Message, "apply settings failed ") ||
		!strings.Contains(e.Message, "stage=validate") {
		t.Fatalf("entry = %+v", e)
	}
	// error must precede stage in sorted attrs and must not contain raw newlines.
	if strings.Index(e.Message, "error=") > strings.Index(e.Message, "stage=") {
		t.Fatalf("attrs not sorted alphabetically: %s", e.Message)
	}
	if s.Current().GatewayKey != "sk-old-key" {
		t.Fatalf("snapshot mutated on validate failure: %+v", s.Current())
	}
	if strings.Contains(stdout.String(), `"level":"WARN"`) == false {
		t.Fatalf("stdout should keep uppercase level: %s", stdout.String())
	}
	if strings.Contains(stdout.String(), "_svclog_raw") {
		t.Fatalf("stdout leaked _svclog_raw: %s", stdout.String())
	}
}

func TestSettingsApplyPersistFailureRollsBackAndLogs(t *testing.T) {
	ring, _ := withCapturedDefaultSlog(t)
	pool, err := pgxpool.New(context.Background(), "postgres://msr:msr@127.0.0.1:1/unused?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	pool.Close()
	s := &Service{repo: NewRepo(pool), managementKey: "admin-secret"}
	s.current.Store(&Settings{GatewayKey: "sk-original", CooldownThreshold: 3})

	_, err = s.Apply(context.Background(), validServiceInput("sk-persist-attempt-secret"))
	if err == nil {
		t.Fatal("expected persist error on closed pool")
	}
	if s.Current().GatewayKey != "sk-original" {
		t.Fatalf("rollback failed, current = %+v", s.Current())
	}
	entries, _, _ := ring.Since(0, 100)
	if len(entries) != 1 || entries[0].Source != "proxy" || entries[0].Level != "warn" ||
		!strings.HasSuffix(entries[0].Message, "stage=persist") {
		t.Fatalf("persist failure entry = %#v", entries)
	}
	if strings.Contains(entries[0].Message, "sk-persist-attempt-secret") {
		t.Fatalf("gateway_key leaked in persist failure log: %s", entries[0].Message)
	}
}

func TestSettingsSyncOnceDeferredRecoveredAndAppliedOrdering(t *testing.T) {
	st := testenv.Store(t)
	ctx := context.Background()
	realRepo := NewRepo(st.Pool())
	seed := Settings{
		GatewayKey: "sk-seed-key-123456", CooldownThreshold: 3, CooldownDuration: 60 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second, StreamIdleTimeout: 60 * time.Second, LogRetentionDays: 7,
	}
	s, err := Load(ctx, realRepo, seed, "admin-secret")
	if err != nil {
		t.Fatal(err)
	}

	ring, stdout := withCapturedDefaultSlog(t)
	closedPool, err := pgxpool.New(ctx, "postgres://msr:msr@127.0.0.1:1/unused?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	closedPool.Close()
	badRepo := NewRepo(closedPool)

	s.repo = badRepo
	for i := 0; i < 3; i++ {
		if err := s.SyncOnce(ctx); err == nil {
			t.Fatal("expected SyncOnce failure on closed pool")
		}
	}
	entries, _, _ := ring.Since(0, 100)
	if len(entries) != 1 || entries[0].Source != "server" || entries[0].Level != "warn" ||
		!strings.HasPrefix(entries[0].Message, "settings sync deferred error=") || strings.Contains(entries[0].Message, "\n") {
		t.Fatalf("deferred CAS dedup wrong: %#v", entries)
	}

	// External DB write advances UpdatedAt while local snapshot still has old timestamp.
	nextIn := validServiceInput("sk-next-secret-key-999")
	nextIn.CooldownThreshold = 5
	nextIn.LogRetentionDays = 14
	if _, err := realRepo.Update(ctx, settingsFromInput(nextIn, time.Now())); err != nil {
		t.Fatal(err)
	}
	s.repo = realRepo
	if err := s.SyncOnce(ctx); err != nil {
		t.Fatalf("SyncOnce recovery failed: %v", err)
	}
	entries, _, _ = ring.Since(0, 100)
	if len(entries) != 3 {
		t.Fatalf("after recovery ring len = %d, want 3: %#v", len(entries), entries)
	}
	rec, applied := entries[1], entries[2]
	if rec.Level != "info" || rec.Source != "server" || rec.Message != "settings sync recovered" {
		t.Fatalf("recovered entry = %+v", rec)
	}
	wantApplied := "applied settings capture_bodies=false cooldown_duration_seconds=60 cooldown_threshold=5 gateway_key=changed log_retention_days=14 origin=sync response_header_timeout_seconds=30 stream_idle_timeout_seconds=60"
	if applied.Level != "info" || applied.Source != "proxy" || applied.Message != wantApplied {
		t.Fatalf("applied sync message =\n%q\nwant\n%q", applied.Message, wantApplied)
	}

	// Local Apply success with unchanged gateway_key, then changed gateway_key: never log raw key.
	inSameKey := validServiceInput("sk-next-secret-key-999")
	inSameKey.CooldownThreshold = 6
	if _, err := s.Apply(ctx, inSameKey); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply(ctx, validServiceInput("sk-third-super-secret-777")); err != nil {
		t.Fatal(err)
	}
	entries, _, _ = ring.Since(0, 100)
	if len(entries) != 5 {
		t.Fatalf("final ring len = %d, want 5", len(entries))
	}
	if !strings.Contains(entries[3].Message, "gateway_key=unchanged") || !strings.Contains(entries[3].Message, "origin=local") {
		t.Fatalf("unchanged apply = %q", entries[3].Message)
	}
	if !strings.Contains(entries[4].Message, "gateway_key=changed") || !strings.Contains(entries[4].Message, "origin=local") {
		t.Fatalf("changed apply = %q", entries[4].Message)
	}
	// Structured attrs (ring Attrs and stdout JSON field) still apply sensitive-key masking on key name gateway_key -> "***".
	if entries[4].Attrs["gateway_key"] != "***" {
		t.Fatalf("expected Attrs gateway_key masked to ***, got %#v", entries[4].Attrs["gateway_key"])
	}
	if !strings.Contains(stdout.String(), `"gateway_key":"***"`) || strings.Contains(stdout.String(), `"gateway_key":"changed"`) {
		t.Fatalf("expected stdout structured gateway_key masked to ***: %s", stdout.String())
	}
	for _, out := range []string{stdout.String(), ringDump(entries)} {
		for _, secret := range []string{"sk-next-secret-key-999", "sk-third-super-secret-777", "sk-seed-key-123456"} {
			if strings.Contains(out, secret) {
				t.Fatalf("gateway_key secret leaked in output: %s", secret)
			}
		}
	}
	if strings.Contains(stdout.String(), "_svclog_raw") {
		t.Fatalf("stdout leaked _svclog_raw: %s", stdout.String())
	}
}

func ringDump(entries []svclog.Entry) string {
	var b strings.Builder
	for _, e := range entries {
		b.WriteString(e.Message)
		b.WriteString("\n")
	}
	return b.String()
}
