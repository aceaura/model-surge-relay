package reqlog

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
)

func integrationPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, testenv.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	_, err = pool.Exec(ctx, `
CREATE TABLE IF NOT EXISTS request_logs (
  id TEXT PRIMARY KEY, created_at TIMESTAMPTZ NOT NULL,
  source TEXT NOT NULL CHECK (source IN ('gateway','chat')), protocol TEXT NOT NULL,
  downstream_id TEXT, downstream_name TEXT, policy_id TEXT, policy_name TEXT, mode TEXT,
  upstream_id TEXT, upstream_name TEXT, attempts INT NOT NULL DEFAULT 0,
  status INT NOT NULL, status_class TEXT NOT NULL CHECK (status_class IN ('success','client_error','upstream_error','rejected','canceled')),
  error_code TEXT, error_message TEXT, stream BOOLEAN NOT NULL DEFAULT false,
  ttfb_ms INT, duration_ms INT NOT NULL,
  input_tokens BIGINT NOT NULL DEFAULT 0, output_tokens BIGINT NOT NULL DEFAULT 0, cache_read_tokens BIGINT NOT NULL DEFAULT 0,
  trace JSONB NOT NULL, request_body JSONB, response_body TEXT
);
CREATE TABLE IF NOT EXISTS request_attempts (
  request_id TEXT NOT NULL REFERENCES request_logs(id) ON DELETE CASCADE,
  seq INT NOT NULL, upstream_id TEXT NOT NULL, upstream_name TEXT NOT NULL,
  started_at TIMESTAMPTZ NOT NULL, ttfb_ms INT, duration_ms INT NOT NULL,
  status INT NOT NULL, error_kind TEXT, committed BOOLEAN NOT NULL, cooled BOOLEAN NOT NULL,
  retried BOOLEAN NOT NULL, retry_reason TEXT,
  input_tokens BIGINT NOT NULL DEFAULT 0, output_tokens BIGINT NOT NULL DEFAULT 0, cache_read_tokens BIGINT NOT NULL DEFAULT 0,
  PRIMARY KEY (request_id, seq)
);
TRUNCATE request_logs CASCADE`)
	if err != nil {
		t.Fatalf("prepare request log tables: %v", err)
	}
	return pool
}

func int64Pointer(value int64) *int64 { return &value }

func integrationLog(id string, created time.Time, source, downstream, policy string, status int) RequestLog {
	class := StatusClass(status)
	return RequestLog{
		RequestID: id, CreatedAt: created, Source: source, Protocol: "openai_chat",
		DownstreamID: downstream, DownstreamName: downstream + "-name", PolicyID: policy,
		PolicyName: policy + "-name", Mode: "failover", UpstreamID: "u1", UpstreamName: "Upstream 1",
		Status: status, StatusClass: class, Stream: true, TTFBMS: int64Pointer(10),
		DurationMS: 100, InputTokens: 10, OutputTokens: 5, CacheReadTokens: 1,
		Trace:       []byte(`{"schema":1,"route":{"downstream":{"id":"` + downstream + `"}}}`),
		RequestBody: []byte(`{"messages":"[1 item]"}`), ResponseBody: "data: done\n",
	}
}

func addAttempt(log *RequestLog, seq int, upstream string, status int, output int64) {
	log.Attempts = append(log.Attempts, AttemptRow{
		Seq: seq, UpstreamID: upstream, UpstreamName: "Upstream " + upstream,
		StartedAt: log.CreatedAt, TTFBMS: int64Pointer(int64(seq * 5)), DurationMS: 50,
		Status: status, Committed: status >= 200 && status < 300, Retried: seq < 2,
		RetryReason: "status_5xx", InputTokens: 10, OutputTokens: output, CacheReadTokens: 1,
	})
}

func writeIntegrationLogs(t *testing.T, repo *Repo, logs []RequestLog) {
	t.Helper()
	if err := repo.writeBatch(context.Background(), logs); err != nil {
		t.Fatalf("writeBatch: %v", err)
	}
}

func standardIntegrationLogs(base time.Time) []RequestLog {
	logs := make([]RequestLog, 5)
	for index := range logs {
		logs[index] = integrationLog("r"+string(rune('1'+index)), base.Add(time.Duration(index)*time.Minute), "gateway", "d1", "p1", 200)
		logs[index].TTFBMS = int64Pointer(int64((index + 1) * 10))
		logs[index].InputTokens = int64((index + 1) * 10)
		logs[index].OutputTokens = int64((index + 1) * 5)
		logs[index].CacheReadTokens = int64(index + 1)
	}
	logs[0].Status = 200
	logs[0].StatusClass = StatusSuccess
	addAttempt(&logs[0], 1, "u1", 503, 0)
	addAttempt(&logs[0], 2, "u2", 200, 5)
	logs[1].Source, logs[1].PolicyID, logs[1].Status, logs[1].StatusClass = "chat", "p2", 400, StatusClientError
	addAttempt(&logs[1], 1, "u2", 400, 10)
	logs[2].DownstreamID, logs[2].Status, logs[2].StatusClass = "d2", 503, StatusUpstreamError
	addAttempt(&logs[2], 1, "u3", 503, 0)
	addAttempt(&logs[2], 2, "u1", 503, 15)
	logs[3].DownstreamID, logs[3].PolicyID, logs[3].Status, logs[3].StatusClass = "d2", "p2", 401, StatusRejected
	logs[3].TTFBMS = nil
	logs[4].Source, logs[4].Status, logs[4].StatusClass = "chat", 0, StatusCanceled
	addAttempt(&logs[4], 1, "u1", 0, 25)
	return logs
}

func TestRepoIntegrationCopyGetListAndFilters(t *testing.T) {
	repo := NewRepo(integrationPool(t))
	ctx := context.Background()
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	writeIntegrationLogs(t, repo, standardIntegrationLogs(base))

	got, err := repo.Get(ctx, "r1")
	if err != nil {
		t.Fatal(err)
	}
	if got.RequestID != "r1" || got.DownstreamName != "d1-name" || len(got.Attempts) != 2 ||
		got.Attempts[0].RequestID != "r1" || got.Attempts[1].UpstreamID != "u2" || got.ResponseBody != "data: done\n" ||
		len(got.RequestBody) == 0 {
		t.Fatalf("Get = %#v", got)
	}
	var trace struct {
		Schema int `json:"schema"`
		Route  struct {
			Downstream struct {
				ID string `json:"id"`
			} `json:"downstream"`
		} `json:"route"`
	}
	if err := json.Unmarshal(got.Trace, &trace); err != nil || trace.Schema != 1 || trace.Route.Downstream.ID != "d1" {
		t.Fatalf("Get trace = %s, err = %v", got.Trace, err)
	}
	var notFound *apperr.Error
	if _, err := repo.Get(ctx, "missing"); !errors.As(err, &notFound) || notFound.Code != apperr.NotFound {
		t.Fatalf("Get missing error = %#v", err)
	}

	var ids []string
	var cursor Cursor
	pages := 0
	for {
		items, next, err := repo.List(ctx, Filter{}, cursor, 2)
		if err != nil {
			t.Fatal(err)
		}
		pages++
		for _, item := range items {
			ids = append(ids, item.RequestID)
			if item.Attempts == 0 && item.RequestID == "r1" {
				t.Fatal("summary attempt count was not copied")
			}
		}
		if next == nil {
			break
		}
		cursor = *next
	}
	if pages != 3 || len(ids) != 5 {
		t.Fatalf("pages=%d ids=%v", pages, ids)
	}
	wantOrder := []string{"r5", "r4", "r3", "r2", "r1"}
	for index := range ids {
		if ids[index] != wantOrder[index] {
			t.Fatalf("keyset order = %v, want %v", ids, wantOrder)
		}
	}

	yes, no := true, false
	tests := []struct {
		name   string
		filter Filter
		want   []string
	}{
		{"source", Filter{Source: "chat"}, []string{"r5", "r2"}},
		{"downstream", Filter{DownstreamID: "d2"}, []string{"r4", "r3"}},
		{"policy", Filter{PolicyID: "p2"}, []string{"r4", "r2"}},
		{"upstream exists", Filter{UpstreamID: "u2"}, []string{"r2", "r1"}},
		{"status", Filter{StatusClass: StatusRejected}, []string{"r4"}},
		{"retried", Filter{Retried: &yes}, []string{"r3", "r1"}},
		{"not retried", Filter{Retried: &no}, []string{"r5", "r4", "r2"}},
		{"request id", Filter{RequestID: "r3"}, []string{"r3"}},
		{"time", Filter{From: base.Add(90 * time.Second), To: base.Add(250 * time.Second)}, []string{"r5", "r4", "r3"}},
		{"combined", Filter{Source: "gateway", DownstreamID: "d1", UpstreamID: "u1", Retried: &yes}, []string{"r1"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			items, next, err := repo.List(ctx, test.filter, Cursor{}, 50)
			if err != nil {
				t.Fatal(err)
			}
			if next != nil || len(items) != len(test.want) {
				t.Fatalf("items=%#v next=%v", items, next)
			}
			for index, item := range items {
				if item.RequestID != test.want[index] {
					t.Fatalf("ids = %v, want %v", summaryIDs(items), test.want)
				}
			}
		})
	}
}

func summaryIDs(items []Summary) []string {
	ids := make([]string, len(items))
	for index := range items {
		ids[index] = items[index].RequestID
	}
	return ids
}

func TestRepoIntegrationSummaryTrendAndBreakdown(t *testing.T) {
	repo := NewRepo(integrationPool(t))
	ctx := context.Background()
	base := time.Date(2026, 1, 2, 0, 10, 0, 0, time.UTC)
	logs := standardIntegrationLogs(base)
	logs[1].CreatedAt = base.Add(2*time.Hour + 10*time.Minute)
	logs[1].Attempts[0].StartedAt = logs[1].CreatedAt
	writeIntegrationLogs(t, repo, logs)

	summary, err := repo.Summary(ctx, Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if summary.Requests != 5 || summary.TotalTokens != 240 || summary.InputTokens != 150 ||
		summary.OutputTokens != 75 || summary.CacheReadTokens != 15 ||
		summary.SuccessRate == nil || *summary.SuccessRate != 0.2 || summary.RetryRate == nil || *summary.RetryRate != 0.4 ||
		summary.CacheHitRate == nil || *summary.CacheHitRate != 15.0/165.0 ||
		summary.AvgTTFBMS == nil || *summary.AvgTTFBMS != 27.5 {
		t.Fatalf("Summary = %#v", summary)
	}
	empty, err := repo.Summary(ctx, Filter{RequestID: "missing"})
	if err != nil || empty.SuccessRate != nil || empty.CacheHitRate != nil || empty.AvgTTFBMS != nil || empty.RetryRate != nil {
		t.Fatalf("empty Summary = %#v, %v", empty, err)
	}

	points, err := repo.Trend(ctx, Filter{From: base.Add(-10 * time.Minute), To: base.Add(4 * time.Hour)}, BucketHour)
	if err != nil {
		t.Fatal(err)
	}
	if len(points) != 5 || points[0].Requests != 4 || points[1].Requests != 0 || points[2].Requests != 1 || points[3].Requests != 0 || points[4].Requests != 0 {
		t.Fatalf("hour Trend = %#v", points)
	}
	if points[0].Errors != 3 || points[2].Errors != 1 {
		t.Fatalf("trend errors = %#v", points)
	}
	auto, err := repo.Trend(ctx, Filter{From: base.Add(-10 * time.Minute), To: base.Add(4 * time.Hour)}, BucketAuto)
	if err != nil || len(auto) != 5 {
		t.Fatalf("auto Trend len=%d err=%v", len(auto), err)
	}
	invalidBucket, err := repo.Trend(ctx, Filter{}, Bucket("week"))
	if err == nil || invalidBucket != nil {
		t.Fatal("invalid bucket was accepted")
	}

	for _, test := range []struct {
		by        Dimension
		wantFirst string
		wantRows  int
	}{{DimensionDownstream, "d1", 2}, {DimensionPolicy, "p1", 2}, {DimensionUpstream, "u1", 3}} {
		rows, err := repo.Breakdown(ctx, Filter{}, test.by)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != test.wantRows || rows[0].ID != test.wantFirst {
			t.Fatalf("Breakdown(%s) = %#v", test.by, rows)
		}
	}
	upstreams, err := repo.Breakdown(ctx, Filter{UpstreamID: "u2"}, DimensionUpstream)
	if err != nil || len(upstreams) != 1 || upstreams[0].ID != "u2" || upstreams[0].Requests != 2 {
		t.Fatalf("filtered upstream Breakdown = %#v, %v", upstreams, err)
	}
	if _, err := repo.Breakdown(ctx, Filter{}, Dimension("invalid")); err == nil {
		t.Fatal("invalid dimension was accepted")
	}
}

func TestRepoIntegrationTrendTimezoneAndNoRows(t *testing.T) {
	repo := NewRepo(integrationPool(t))
	ctx := context.Background()
	log := integrationLog("zone", time.Date(2026, 1, 1, 23, 30, 0, 0, time.UTC), "gateway", "d1", "p1", 200)
	writeIntegrationLogs(t, repo, []RequestLog{log})
	points, err := repo.Trend(ctx, Filter{
		From: time.Date(2025, 12, 31, 16, 0, 0, 0, time.UTC), To: time.Date(2026, 1, 3, 16, 0, 0, 0, time.UTC), Timezone: "Asia/Shanghai",
	}, BucketDay)
	if err != nil {
		t.Fatal(err)
	}
	if len(points) != 3 || points[0].Requests != 0 || points[1].Requests != 1 || points[2].Requests != 0 {
		t.Fatalf("timezone Trend = %#v", points)
	}
	empty, err := repo.Trend(ctx, Filter{RequestID: "missing"}, BucketAuto)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty Trend = %#v, %v", empty, err)
	}
}

func TestRepoAndJanitorIntegrationDeletion(t *testing.T) {
	repo := NewRepo(integrationPool(t))
	ctx := context.Background()
	now := time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)
	logs := make([]RequestLog, 6)
	for index := range logs {
		logs[index] = integrationLog("old"+string(rune('a'+index)), now.AddDate(0, 0, -10).Add(time.Duration(index)*time.Second), "gateway", "d", "p", 200)
		addAttempt(&logs[index], 1, "u1", 200, 1)
	}
	logs[5].RequestID = "new"
	logs[5].CreatedAt = now
	logs[5].Attempts[0].StartedAt = now
	writeIntegrationLogs(t, repo, logs)

	janitor := NewJanitor(repo, nil, func() int { return 7 }, JanitorOptions{BatchSize: 2, Now: func() time.Time { return now }})
	if err := janitor.Cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	var requests, attempts int
	if err := repo.pool.QueryRow(ctx, `SELECT COUNT(*) FROM request_logs`).Scan(&requests); err != nil {
		t.Fatal(err)
	}
	if err := repo.pool.QueryRow(ctx, `SELECT COUNT(*) FROM request_attempts`).Scan(&attempts); err != nil {
		t.Fatal(err)
	}
	if requests != 1 || attempts != 1 {
		t.Fatalf("after Janitor requests=%d attempts=%d", requests, attempts)
	}
	items, _, err := repo.List(ctx, Filter{}, Cursor{}, 10)
	if err != nil || len(items) != 1 || items[0].RequestID != "new" {
		t.Fatalf("remaining items = %v, %v", summaryIDs(items), err)
	}
	if err := repo.Truncate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := repo.pool.QueryRow(ctx, `SELECT COUNT(*) FROM request_attempts`).Scan(&attempts); err != nil {
		t.Fatal(err)
	}
	if attempts != 0 {
		t.Fatalf("attempts after Truncate = %d", attempts)
	}
}
