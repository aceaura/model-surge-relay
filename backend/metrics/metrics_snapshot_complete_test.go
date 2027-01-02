package metrics

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
)

// pgSnapshot 里任一聚合查询失败或中途中断时，残缺快照不能毫无信号：msr_postgres_up
// 只表示 ping 通，指标缺失会被监控误读成「这段时间没有流量」。用 ACCESS EXCLUSIVE
// 锁住 request_attempts，让聚合查询确定性超时，而 ping 与排在它前面的查询照常成功。
//
// 同时锁定「不放大负载」：聚合失败通常意味着 PG 已过载，此时缩短缓存 TTL 会把每 5s
// 一次的重聚合变成近乎连续重查，所以残缺快照仍按完整 TTL 缓存，只补可见性。
func TestPGSnapshotIncompleteIsSignalledWithoutAmplifyingLoad(t *testing.T) {
	st := testenv.Store(t)
	ctx := context.Background()
	pool := st.Pool()
	now := time.Now().UTC()

	if _, err := pool.Exec(ctx, `INSERT INTO upstreams
		(id, name, protocol, base_url, native_model, routing, enabled, created_at, updated_at)
		VALUES ('u-a', 'u-a', 'openai_chat', 'http://127.0.0.1:9', 'm', '{}'::jsonb, true, now(), now())`); err != nil {
		t.Fatalf("insert upstream: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO request_logs
		(id, created_at, source, protocol, policy_id, policy_name, mode, upstream_id, upstream_name,
		 attempts, status, status_class, error_code, ttfb_ms, duration_ms, trace)
		VALUES ('req-1', $1, 'gateway', 'openai_chat', 'p-1', '策略一', 'cost_first', 'u-a', 'u-a',
		 1, 200, 'success', NULL, 50, 50, '{}'::jsonb)`, now.Add(-time.Minute)); err != nil {
		t.Fatalf("insert log: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO request_attempts
		(request_id, seq, upstream_id, upstream_name, started_at, ttfb_ms, duration_ms, status,
		 error_kind, committed, cooled, retried, input_tokens, output_tokens, cache_read_tokens)
		VALUES ('req-1', 1, 'u-a', 'u-a', $1, 50, 50, 200, NULL, true, false, false, 100, 20, 0)`,
		now.Add(-time.Minute)); err != nil {
		t.Fatalf("insert attempt: %v", err)
	}

	scrape := func(c *collector) map[string]bool {
		t.Helper()
		rec := httptest.NewRecorder()
		c.serveHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		return lineSet(rec.Body.String())
	}
	hasMetric := func(lines map[string]bool, name string) bool {
		for line := range lines {
			if strings.HasPrefix(line, name+"{") || strings.HasPrefix(line, name+" ") {
				return true
			}
		}
		return false
	}

	healthy := &collector{pool: pool, started: time.Now()}
	base := scrape(healthy)
	if !base["msr_postgres_up 1"] || !hasMetric(base, "msr_upstream_attempts") {
		t.Fatal("fixture must yield a complete snapshot carrying attempt metrics")
	}
	if !base["msr_pg_snapshot_complete 1"] {
		t.Fatal("a fully successful snapshot must expose msr_pg_snapshot_complete 1")
	}
	if healthy.pgTTL != snapshotTTL {
		t.Fatalf("healthy snapshot ttl = %v, want %v", healthy.pgTTL, snapshotTTL)
	}

	lockConn, err := pgx.Connect(ctx, testenv.DSN(t))
	if err != nil {
		t.Fatalf("open lock connection: %v", err)
	}
	tx, err := lockConn.Begin(ctx)
	if err != nil {
		lockConn.Close(ctx)
		t.Fatalf("begin lock tx: %v", err)
	}
	if _, err := tx.Exec(ctx, `LOCK TABLE request_attempts IN ACCESS EXCLUSIVE MODE`); err != nil {
		_ = tx.Rollback(ctx)
		lockConn.Close(ctx)
		t.Fatalf("lock request_attempts: %v", err)
	}
	t.Cleanup(func() {
		_ = tx.Rollback(context.Background())
		lockConn.Close(context.Background())
	})

	blocked := &collector{pool: pool, started: time.Now()}
	got := scrape(blocked)
	if !got["msr_postgres_up 1"] {
		t.Fatal("ping still succeeds, so msr_postgres_up must stay 1")
	}
	if hasMetric(got, "msr_upstream_attempts") {
		t.Fatal("the locked aggregation must not silently produce attempt metrics")
	}
	if !got["msr_pg_snapshot_complete 0"] {
		t.Fatal("an incomplete snapshot must expose msr_pg_snapshot_complete 0")
	}
	if blocked.pgTTL != snapshotTTL {
		t.Fatalf("incomplete snapshot ttl = %v, want %v: shortening it would turn an overloaded PG into near-continuous re-aggregation", blocked.pgTTL, snapshotTTL)
	}
}
