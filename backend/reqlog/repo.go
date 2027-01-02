package reqlog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aceaura/model-surge-relay/backend/apperr"
)

const (
	DefaultPageSize = 50
	MaxPageSize     = 200
	MaxDeleteBatch  = 5000
)

type Repo struct {
	pool *pgxpool.Pool
}

func NewRepo(pool *pgxpool.Pool) *Repo { return &Repo{pool: pool} }

var requestColumns = []string{
	"id", "created_at", "source", "protocol", "downstream_id", "downstream_name",
	"policy_id", "policy_name", "mode", "upstream_id", "upstream_name", "attempts",
	"status", "status_class", "error_code", "error_message", "stream", "ttfb_ms",
	"duration_ms", "input_tokens", "output_tokens", "cache_read_tokens", "trace",
	"request_body", "response_body",
}

var attemptColumns = []string{
	"request_id", "seq", "upstream_id", "upstream_name", "started_at", "ttfb_ms",
	"duration_ms", "status", "error_kind", "committed", "cooled", "retried",
	"retry_reason", "input_tokens", "output_tokens", "cache_read_tokens",
}

func (r *Repo) writeBatch(ctx context.Context, logs []RequestLog) error {
	if len(logs) == 0 {
		return nil
	}
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	requestRows := make([][]any, 0, len(logs))
	attemptRows := make([][]any, 0, len(logs))
	for _, log := range logs {
		if log.StatusClass == "" {
			log.StatusClass = StatusClass(log.Status, log.ErrorCode)
		}
		trace := []byte(log.Trace)
		if !json.Valid(trace) {
			trace = []byte(`{"schema":1,"error":"trace_encode_failed"}`)
		}
		var requestBody any
		if len(log.RequestBody) > 0 && json.Valid(log.RequestBody) {
			requestBody = []byte(log.RequestBody)
		}
		var responseBody any
		if log.ResponseBody != "" {
			responseBody = log.ResponseBody
		}
		requestRows = append(requestRows, []any{
			log.RequestID, log.CreatedAt, log.Source, log.Protocol,
			nullString(log.DownstreamID), nullString(log.DownstreamName),
			nullString(log.PolicyID), nullString(log.PolicyName), nullString(log.Mode),
			nullString(log.UpstreamID), nullString(log.UpstreamName), len(log.Attempts),
			log.Status, log.StatusClass, nullString(log.ErrorCode), nullString(log.ErrorMessage),
			log.Stream, log.TTFBMS, log.DurationMS, log.InputTokens, log.OutputTokens,
			log.CacheReadTokens, trace, requestBody, responseBody,
		})
		for _, attempt := range log.Attempts {
			attempt.RequestID = log.RequestID
			attemptRows = append(attemptRows, []any{
				attempt.RequestID, attempt.Seq, attempt.UpstreamID, attempt.UpstreamName,
				attempt.StartedAt, attempt.TTFBMS, attempt.DurationMS, attempt.Status,
				nullString(attempt.ErrorKind), attempt.Committed, attempt.Cooled, attempt.Retried,
				nullString(attempt.RetryReason), attempt.InputTokens, attempt.OutputTokens,
				attempt.CacheReadTokens,
			})
		}
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"request_logs"}, requestColumns, pgx.CopyFromRows(requestRows)); err != nil {
		return fmt.Errorf("copy request logs: %w", err)
	}
	if len(attemptRows) > 0 {
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"request_attempts"}, attemptColumns, pgx.CopyFromRows(attemptRows)); err != nil {
			return fmt.Errorf("copy request attempts: %w", err)
		}
	}
	return tx.Commit(ctx)
}

func nullString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

type rowScanner interface {
	Scan(dest ...any) error
}

const summarySelect = `SELECT l.id, l.created_at, l.source, l.protocol,
	COALESCE(l.downstream_id, ''), COALESCE(l.downstream_name, ''),
	COALESCE(l.policy_id, ''), COALESCE(l.policy_name, ''), COALESCE(l.mode, ''),
	COALESCE(l.upstream_id, ''), COALESCE(l.upstream_name, ''), l.attempts,
	l.status, l.status_class, COALESCE(l.error_code, ''), COALESCE(l.error_message, ''),
	l.stream, l.ttfb_ms, l.duration_ms, l.input_tokens, l.output_tokens, l.cache_read_tokens
	FROM request_logs l`

func scanSummary(row rowScanner) (Summary, error) {
	var item Summary
	err := row.Scan(&item.RequestID, &item.CreatedAt, &item.Source, &item.Protocol,
		&item.DownstreamID, &item.DownstreamName, &item.PolicyID, &item.PolicyName, &item.Mode,
		&item.UpstreamID, &item.UpstreamName, &item.Attempts, &item.Status, &item.StatusClass,
		&item.ErrorCode, &item.ErrorMessage, &item.Stream, &item.TTFBMS, &item.DurationMS,
		&item.InputTokens, &item.OutputTokens, &item.CacheReadTokens)
	item.CreatedAt = item.CreatedAt.UTC()
	return item, err
}

// List returns newest logs first using a (created_at, id) keyset cursor.
func (r *Repo) List(ctx context.Context, f Filter, cursor Cursor, limit int) ([]Summary, *Cursor, error) {
	if limit <= 0 {
		limit = DefaultPageSize
	}
	if limit > MaxPageSize {
		limit = MaxPageSize
	}
	where, args := filterWhere(f, true, 0)
	if !cursor.CreatedAt.IsZero() || cursor.RequestID != "" {
		if cursor.CreatedAt.IsZero() || cursor.RequestID == "" {
			return nil, nil, errors.New("invalid cursor")
		}
		createdArg := len(args) + 1
		idArg := createdArg + 1
		if where == "" {
			where = " WHERE "
		} else {
			where += " AND "
		}
		where += fmt.Sprintf("(l.created_at, l.id) < ($%d, $%d)", createdArg, idArg)
		args = append(args, cursor.CreatedAt, cursor.RequestID)
	}
	limitArg := len(args) + 1
	args = append(args, limit+1)
	rows, err := r.pool.Query(ctx, summarySelect+where+fmt.Sprintf(" ORDER BY l.created_at DESC, l.id DESC LIMIT $%d", limitArg), args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	items := make([]Summary, 0, limit)
	for rows.Next() {
		item, err := scanSummary(rows)
		if err != nil {
			return nil, nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	var next *Cursor
	if len(items) > limit {
		items = items[:limit]
		last := items[len(items)-1]
		next = &Cursor{CreatedAt: last.CreatedAt, RequestID: last.RequestID}
	}
	return items, next, nil
}

// Get loads a request, its trace/content fields and all attempts.
func (r *Repo) Get(ctx context.Context, requestID string) (RequestLog, error) {
	var log RequestLog
	var trace, requestBody []byte
	var responseBody *string
	var attemptCount int
	err := r.pool.QueryRow(ctx, `SELECT l.id, l.created_at, l.source, l.protocol,
		COALESCE(l.downstream_id, ''), COALESCE(l.downstream_name, ''),
		COALESCE(l.policy_id, ''), COALESCE(l.policy_name, ''), COALESCE(l.mode, ''),
		COALESCE(l.upstream_id, ''), COALESCE(l.upstream_name, ''), l.attempts,
		l.status, l.status_class, COALESCE(l.error_code, ''), COALESCE(l.error_message, ''),
		l.stream, l.ttfb_ms, l.duration_ms, l.input_tokens, l.output_tokens, l.cache_read_tokens,
		l.trace, l.request_body, l.response_body FROM request_logs l WHERE l.id = $1`, requestID).
		Scan(&log.RequestID, &log.CreatedAt, &log.Source, &log.Protocol,
			&log.DownstreamID, &log.DownstreamName, &log.PolicyID, &log.PolicyName, &log.Mode,
			&log.UpstreamID, &log.UpstreamName, &attemptCount, &log.Status, &log.StatusClass,
			&log.ErrorCode, &log.ErrorMessage, &log.Stream, &log.TTFBMS, &log.DurationMS,
			&log.InputTokens, &log.OutputTokens, &log.CacheReadTokens, &trace, &requestBody, &responseBody)
	if errors.Is(err, pgx.ErrNoRows) {
		return RequestLog{}, apperr.New(apperr.NotFound, "request log not found")
	}
	if err != nil {
		return RequestLog{}, err
	}
	log.CreatedAt = log.CreatedAt.UTC()
	log.Trace = append(json.RawMessage(nil), trace...)
	log.RequestBody = append(json.RawMessage(nil), requestBody...)
	if responseBody != nil {
		log.ResponseBody = *responseBody
	}
	log.Attempts = make([]AttemptRow, 0, attemptCount)
	rows, err := r.pool.Query(ctx, `SELECT request_id, seq, upstream_id, upstream_name, started_at,
		ttfb_ms, duration_ms, status, COALESCE(error_kind, ''), committed, cooled, retried,
		COALESCE(retry_reason, ''), input_tokens, output_tokens, cache_read_tokens
		FROM request_attempts WHERE request_id = $1 ORDER BY seq`, requestID)
	if err != nil {
		return RequestLog{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var attempt AttemptRow
		if err := rows.Scan(&attempt.RequestID, &attempt.Seq, &attempt.UpstreamID, &attempt.UpstreamName,
			&attempt.StartedAt, &attempt.TTFBMS, &attempt.DurationMS, &attempt.Status, &attempt.ErrorKind,
			&attempt.Committed, &attempt.Cooled, &attempt.Retried, &attempt.RetryReason,
			&attempt.InputTokens, &attempt.OutputTokens, &attempt.CacheReadTokens); err != nil {
			return RequestLog{}, err
		}
		attempt.StartedAt = attempt.StartedAt.UTC()
		log.Attempts = append(log.Attempts, attempt)
	}
	return log, rows.Err()
}

func (r *Repo) Summary(ctx context.Context, f Filter) (UsageSummary, error) {
	where, args := filterWhere(f, true, 0)
	var summary UsageSummary
	var successes, retried int64
	var averageTTFB *float64
	err := r.pool.QueryRow(ctx, `SELECT COUNT(*),
		COALESCE(SUM(l.input_tokens), 0), COALESCE(SUM(l.output_tokens), 0),
		COALESCE(SUM(l.cache_read_tokens), 0), AVG(l.ttfb_ms),
		COUNT(*) FILTER (WHERE l.status_class = 'success'),
		COUNT(*) FILTER (WHERE l.attempts > 1)
		FROM request_logs l`+where, args...).Scan(&summary.Requests, &summary.InputTokens,
		&summary.OutputTokens, &summary.CacheReadTokens, &averageTTFB, &successes, &retried)
	if err != nil {
		return UsageSummary{}, err
	}
	summary.TotalTokens = summary.InputTokens + summary.OutputTokens + summary.CacheReadTokens
	summary.AvgTTFBMS = averageTTFB
	if summary.Requests > 0 {
		summary.SuccessRate = ratio(successes, summary.Requests)
		summary.RetryRate = ratio(retried, summary.Requests)
	}
	if denominator := summary.InputTokens + summary.CacheReadTokens; denominator > 0 {
		summary.CacheHitRate = ratio(summary.CacheReadTokens, denominator)
	}
	return summary, nil
}

func ratio(numerator, denominator int64) *float64 {
	value := float64(numerator) / float64(denominator)
	return &value
}

func (r *Repo) Trend(ctx context.Context, f Filter, bucket Bucket) ([]TrendPoint, error) {
	if bucket == "" {
		bucket = BucketAuto
	}
	if bucket != BucketAuto && bucket != BucketHour && bucket != BucketDay {
		return nil, apperr.New(apperr.InvalidRequest, "invalid bucket")
	}
	location := time.UTC
	if f.Timezone != "" {
		if parsed, err := time.LoadLocation(f.Timezone); err == nil {
			location = parsed
		}
	}
	start, end, empty, err := r.trendBounds(ctx, f)
	if err != nil || empty {
		return []TrendPoint{}, err
	}
	if bucket == BucketAuto {
		bucket = BucketDay
		if end.Sub(start) <= 24*time.Hour {
			bucket = BucketHour
		}
	}
	step := "24 hours"
	if bucket == BucketHour {
		step = "1 hour"
	}
	start = truncateBucket(start.In(location), bucket)
	end = truncateBucket(end.In(location), bucket)
	if end.Before(start) {
		return []TrendPoint{}, nil
	}
	args := []any{string(bucket), location.String(), wallTime(start), wallTime(end), step}
	where, filterArgs := filterWhere(f, true, len(args))
	args = append(args, filterArgs...)
	rows, err := r.pool.Query(ctx, `WITH filtered AS (
		SELECT date_trunc($1::text, l.created_at AT TIME ZONE $2) AS bucket_at,
			l.input_tokens, l.output_tokens, l.cache_read_tokens, l.status_class
		FROM request_logs l`+where+`), series AS (
		SELECT generate_series($3::timestamp, $4::timestamp, $5::interval) AS bucket_at
	)
	SELECT s.bucket_at AT TIME ZONE $2, COUNT(f.status_class),
		COALESCE(SUM(f.input_tokens), 0), COALESCE(SUM(f.output_tokens), 0),
		COALESCE(SUM(f.cache_read_tokens), 0),
		COUNT(f.status_class) FILTER (WHERE f.status_class <> 'success')
	FROM series s LEFT JOIN filtered f ON f.bucket_at = s.bucket_at
	GROUP BY s.bucket_at ORDER BY s.bucket_at`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	points := make([]TrendPoint, 0)
	for rows.Next() {
		var point TrendPoint
		if err := rows.Scan(&point.T, &point.Requests, &point.InputTokens, &point.OutputTokens,
			&point.CacheReadTokens, &point.Errors); err != nil {
			return nil, err
		}
		points = append(points, point)
	}
	return points, rows.Err()
}

func (r *Repo) trendBounds(ctx context.Context, f Filter) (time.Time, time.Time, bool, error) {
	start, end := f.From, f.To
	if !start.IsZero() && !end.IsZero() {
		return start, end.Add(-time.Nanosecond), false, nil
	}
	where, args := filterWhere(f, true, 0)
	var minimum, maximum *time.Time
	if err := r.pool.QueryRow(ctx, `SELECT MIN(l.created_at), MAX(l.created_at) FROM request_logs l`+where, args...).
		Scan(&minimum, &maximum); err != nil {
		return time.Time{}, time.Time{}, false, err
	}
	if minimum == nil || maximum == nil {
		return time.Time{}, time.Time{}, true, nil
	}
	if start.IsZero() {
		start = *minimum
	}
	if end.IsZero() {
		end = maximum.Add(time.Nanosecond)
	}
	return start, end.Add(-time.Nanosecond), false, nil
}

func truncateBucket(value time.Time, bucket Bucket) time.Time {
	if bucket == BucketHour {
		return time.Date(value.Year(), value.Month(), value.Day(), value.Hour(), 0, 0, 0, value.Location())
	}
	return time.Date(value.Year(), value.Month(), value.Day(), 0, 0, 0, 0, value.Location())
}

func wallTime(value time.Time) string {
	return value.Format("2006-01-02 15:04:05.999999999")
}

func (r *Repo) Breakdown(ctx context.Context, f Filter, by Dimension) ([]BreakdownRow, error) {
	var query string
	var args []any
	switch by {
	case DimensionDownstream, DimensionPolicy:
		idColumn, nameColumn := "l.downstream_id", "l.downstream_name"
		if by == DimensionPolicy {
			idColumn, nameColumn = "l.policy_id", "l.policy_name"
		}
		where, filterArgs := filterWhere(f, true, 0)
		args = filterArgs
		query = `SELECT COALESCE(` + idColumn + `, ''), COALESCE(` + nameColumn + `, ''), COUNT(*),
			COUNT(*) FILTER (WHERE l.status_class = 'success'), COALESCE(SUM(l.input_tokens), 0),
			COALESCE(SUM(l.output_tokens), 0), COALESCE(SUM(l.cache_read_tokens), 0), AVG(l.duration_ms)
			FROM request_logs l` + where + ` GROUP BY ` + idColumn + `, ` + nameColumn +
			` ORDER BY SUM(l.output_tokens) DESC, ` + idColumn
	case DimensionUpstream:
		where, filterArgs := filterWhere(f, false, 0)
		args = filterArgs
		if f.UpstreamID != "" {
			argument := len(args) + 1
			if where == "" {
				where = " WHERE "
			} else {
				where += " AND "
			}
			where += fmt.Sprintf("a.upstream_id = $%d", argument)
			args = append(args, f.UpstreamID)
		}
		query = `SELECT a.upstream_id, a.upstream_name, COUNT(*),
			COUNT(*) FILTER (WHERE a.status BETWEEN 200 AND 299 AND COALESCE(a.error_kind, '') = ''), COALESCE(SUM(a.input_tokens), 0),
			COALESCE(SUM(a.output_tokens), 0), COALESCE(SUM(a.cache_read_tokens), 0), AVG(a.duration_ms)
			FROM request_attempts a JOIN request_logs l ON l.id = a.request_id` + where +
			` GROUP BY a.upstream_id, a.upstream_name ORDER BY SUM(a.output_tokens) DESC, a.upstream_id`
	default:
		return nil, apperr.New(apperr.InvalidRequest, "invalid breakdown dimension")
	}
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]BreakdownRow, 0)
	for rows.Next() {
		var row BreakdownRow
		var successes int64
		if err := rows.Scan(&row.ID, &row.Name, &row.Requests, &successes, &row.InputTokens,
			&row.OutputTokens, &row.CacheReadTokens, &row.AvgDurationMS); err != nil {
			return nil, err
		}
		if row.Requests > 0 {
			row.SuccessRate = ratio(successes, row.Requests)
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

// DeleteBefore removes at most one batch. Attempt rows cascade with requests.
func (r *Repo) DeleteBefore(ctx context.Context, cutoff time.Time, batch int) (int64, error) {
	if batch <= 0 {
		batch = MaxDeleteBatch
	}
	if batch > MaxDeleteBatch {
		batch = MaxDeleteBatch
	}
	result, err := r.pool.Exec(ctx, `DELETE FROM request_logs WHERE id IN (
		SELECT id FROM request_logs WHERE created_at < $1 ORDER BY created_at, id LIMIT $2
	)`, cutoff, batch)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected(), nil
}

func (r *Repo) Truncate(ctx context.Context) error {
	_, err := r.pool.Exec(ctx, `TRUNCATE request_logs CASCADE`)
	return err
}

// filterWhere includes request-level conditions. Upstream filtering can be
// omitted for the upstream breakdown, which constrains attempt rows directly.
func filterWhere(f Filter, includeUpstream bool, argumentOffset int) (string, []any) {
	conditions := make([]string, 0, 11)
	args := make([]any, 0, 11)
	add := func(condition string, value any) {
		argumentOffset++
		conditions = append(conditions, fmt.Sprintf(condition, argumentOffset))
		args = append(args, value)
	}
	if !f.From.IsZero() {
		add("l.created_at >= $%d", f.From)
	}
	if !f.To.IsZero() {
		add("l.created_at < $%d", f.To)
	}
	if f.Source != "" {
		add("l.source = $%d", f.Source)
	}
	if f.DownstreamID != "" {
		add("l.downstream_id = $%d", f.DownstreamID)
	}
	if f.PolicyID != "" {
		add("l.policy_id = $%d", f.PolicyID)
	}
	if includeUpstream && f.UpstreamID != "" {
		add("EXISTS (SELECT 1 FROM request_attempts a WHERE a.request_id = l.id AND a.upstream_id = $%d)", f.UpstreamID)
	}
	if f.StatusClass != "" {
		add("l.status_class = $%d", f.StatusClass)
	}
	if f.Retried != nil {
		if *f.Retried {
			conditions = append(conditions, "l.attempts > 1")
		} else {
			conditions = append(conditions, "l.attempts <= 1")
		}
	}
	if f.RequestID != "" {
		add("l.id = $%d", f.RequestID)
	}
	if len(conditions) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conditions, " AND "), args
}
