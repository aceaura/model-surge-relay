package runtime

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/store"
)

func setupBenchStore(b *testing.B) (*store.Store, domain.Upstream) {
	b.Helper()
	rawDSN := os.Getenv("TEST_PG_DSN")
	if rawDSN == "" {
		b.Skip("TEST_PG_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	schema := fmt.Sprintf("msr_bench_%d", time.Now().UnixNano())
	admin, err := pgx.Connect(ctx, rawDSN)
	if err != nil {
		b.Fatalf("connect benchmark PG: %v", err)
	}
	if _, err := admin.Exec(ctx, `CREATE SCHEMA IF NOT EXISTS `+pgx.Identifier{schema}.Sanitize()); err != nil {
		admin.Close(ctx)
		b.Fatalf("create benchmark schema: %v", err)
	}
	admin.Close(ctx)

	b.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer ccancel()
		if conn, err := pgx.Connect(cctx, rawDSN); err == nil {
			_, _ = conn.Exec(cctx, `DROP SCHEMA IF EXISTS `+pgx.Identifier{schema}.Sanitize()+` CASCADE`)
			_ = conn.Close(cctx)
		}
	})

	u, err := url.Parse(rawDSN)
	if err != nil {
		b.Fatalf("parse TEST_PG_DSN: %v", err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()

	st, err := store.Open(ctx, u.String())
	if err != nil {
		b.Fatalf("open benchmark store: %v", err)
	}
	b.Cleanup(func() { _ = st.Close() })

	key := "bench-key"
	upstream, err := st.CreateUpstream(ctx, domain.UpstreamInput{
		Name: "bench-upstream", Protocol: domain.OpenAIChat, BaseURL: "https://example.test",
		NativeModel: "native", APIKey: &key, Headers: map[string]string{}, Enabled: true,
	})
	if err != nil {
		b.Fatalf("create benchmark upstream: %v", err)
	}
	return st, upstream
}

func BenchmarkRecordSuccessPG(b *testing.B) {
	st, upstream := setupBenchStore(b)
	m := New(st, 3, time.Minute)
	b.Cleanup(m.Close)
	ctx := context.Background()
	usage := domain.Usage{InputTokens: 100, OutputTokens: 40, CacheReadTokens: 10}
	metrics := domain.AttemptMetrics{TTFT: 50 * time.Millisecond, ThroughputTPS: 30, FirstByte: true, RawBytes: 512, ResponseBytes: 256}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := m.RecordSuccessWithMetrics(ctx, upstream.ID, usage, metrics); err != nil {
			b.Fatalf("RecordSuccessWithMetrics: %v", err)
		}
	}
}

func BenchmarkStatesPG(b *testing.B) {
	st, upstream := setupBenchStore(b)
	m := New(st, 3, time.Minute)
	b.Cleanup(m.Close)
	ctx := context.Background()
	if err := m.RecordSuccessWithMetrics(ctx, upstream.ID, domain.Usage{InputTokens: 10, OutputTokens: 5},
		domain.AttemptMetrics{TTFT: 40 * time.Millisecond, ThroughputTPS: 25, FirstByte: true}); err != nil {
		b.Fatalf("warm benchmark row: %v", err)
	}

	durations := make([]time.Duration, b.N)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		start := time.Now()
		_, err := m.States(ctx)
		durations[i] = time.Since(start)
		if err != nil {
			b.Fatalf("States: %v", err)
		}
	}
	b.StopTimer()

	if b.N > 0 {
		sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
		var total time.Duration
		for _, d := range durations {
			total += d
		}
		p50 := float64(durations[b.N/2].Microseconds()) / 1000.0
		p95 := float64(durations[int(float64(b.N)*0.95)].Microseconds()) / 1000.0
		avg := float64(total.Microseconds()) / 1000.0 / float64(b.N)
		b.ReportMetric(p50, "p50_ms")
		b.ReportMetric(p95, "p95_ms")
		b.ReportMetric(avg, "avg_ms")
	}
}
