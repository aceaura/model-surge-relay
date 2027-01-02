// Package reqlog records gateway requests and provides usage queries over them.
package reqlog

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	StatusSuccess       = "success"
	StatusClientError   = "client_error"
	StatusUpstreamError = "upstream_error"
	StatusRejected      = "rejected"
	StatusCanceled      = "canceled"
)

// StatusClass maps the externally visible result to the stable log category.
// errorCode is optional (RequestLog.ErrorCode / gateway entry.Error); upstream
// stream interruption and idle timeout codes override an already-committed 2xx,
// and downstream rate_limit_exceeded is rejected rather than an upstream error.
func StatusClass(status int, errorCode ...string) string {
	code := ""
	if len(errorCode) > 0 {
		code = errorCode[0]
	}
	switch code {
	case "rate_limit_exceeded":
		return StatusRejected // 下游自身触发 RPM/并发限速，归 rejected 而非 upstream_error
	case "response_interrupted", "stream_idle_timeout":
		return StatusUpstreamError // 上游断流/流空闲超时即使 HTTP 200 已提交也归 upstream_error
	case "client_write": // 与 proxy.FailureClientWrite 常量值一致（gateway 端到端测试锁定）
		return StatusCanceled // 客户端连接中断导致写回失败：非成功也非上游故障
	}
	if status == 0 {
		return StatusCanceled
	}
	if status >= 200 && status < 300 {
		return StatusSuccess
	}
	if status == 401 || status == 403 {
		return StatusRejected
	}
	if status == 429 || status >= 500 {
		return StatusUpstreamError // 含 503 no_available_upstream 与上游非重试 429
	}
	return StatusClientError
}

// RequestLog is the complete request detail. Attempts contains the per-upstream
// rows; Summary is used when only the scalar attempt count is needed.
type RequestLog struct {
	RequestID       string          `json:"request_id"`
	CreatedAt       time.Time       `json:"created_at"`
	Source          string          `json:"source"`
	Protocol        string          `json:"protocol"`
	DownstreamID    string          `json:"downstream_id,omitempty"`
	DownstreamName  string          `json:"downstream_name,omitempty"`
	PolicyID        string          `json:"policy_id,omitempty"`
	PolicyName      string          `json:"policy_name,omitempty"`
	Mode            string          `json:"mode,omitempty"`
	UpstreamID      string          `json:"upstream_id,omitempty"`
	UpstreamName    string          `json:"upstream_name,omitempty"`
	Status          int             `json:"status"`
	StatusClass     string          `json:"status_class"`
	ErrorCode       string          `json:"error_code,omitempty"`
	ErrorMessage    string          `json:"error_message,omitempty"`
	Stream          bool            `json:"stream"`
	TTFBMS          *int64          `json:"ttfb_ms,omitempty"`
	DurationMS      int64           `json:"duration_ms"`
	InputTokens     int64           `json:"input_tokens"`
	OutputTokens    int64           `json:"output_tokens"`
	CacheReadTokens int64           `json:"cache_read_tokens"`
	Trace           json.RawMessage `json:"trace"`
	RequestBody     json.RawMessage `json:"request_body,omitempty"`
	ResponseBody    string          `json:"response_body,omitempty"`
	Attempts        []AttemptRow    `json:"attempts"`
}

// AttemptRow is one persisted upstream attempt.
type AttemptRow struct {
	RequestID       string    `json:"request_id"`
	Seq             int       `json:"seq"`
	UpstreamID      string    `json:"upstream_id"`
	UpstreamName    string    `json:"upstream_name"`
	StartedAt       time.Time `json:"started_at"`
	TTFBMS          *int64    `json:"ttfb_ms,omitempty"`
	DurationMS      int64     `json:"duration_ms"`
	Status          int       `json:"status"`
	ErrorKind       string    `json:"error_kind,omitempty"`
	Committed       bool      `json:"committed"`
	Cooled          bool      `json:"cooled"`
	Retried         bool      `json:"retried"`
	RetryReason     string    `json:"retry_reason,omitempty"`
	InputTokens     int64     `json:"input_tokens"`
	OutputTokens    int64     `json:"output_tokens"`
	CacheReadTokens int64     `json:"cache_read_tokens"`
}

// Summary is the request-log list representation.
type Summary struct {
	RequestID       string    `json:"request_id"`
	CreatedAt       time.Time `json:"created_at"`
	Source          string    `json:"source"`
	Protocol        string    `json:"protocol"`
	DownstreamID    string    `json:"downstream_id,omitempty"`
	DownstreamName  string    `json:"downstream_name,omitempty"`
	PolicyID        string    `json:"policy_id,omitempty"`
	PolicyName      string    `json:"policy_name,omitempty"`
	Mode            string    `json:"mode,omitempty"`
	UpstreamID      string    `json:"upstream_id,omitempty"`
	UpstreamName    string    `json:"upstream_name,omitempty"`
	Attempts        int       `json:"attempts"`
	Status          int       `json:"status"`
	StatusClass     string    `json:"status_class"`
	ErrorCode       string    `json:"error_code,omitempty"`
	ErrorMessage    string    `json:"error_message,omitempty"`
	Stream          bool      `json:"stream"`
	TTFBMS          *int64    `json:"ttfb_ms,omitempty"`
	DurationMS      int64     `json:"duration_ms"`
	InputTokens     int64     `json:"input_tokens"`
	OutputTokens    int64     `json:"output_tokens"`
	CacheReadTokens int64     `json:"cache_read_tokens"`
}

// Filter applies to both request logs and usage aggregation. To is exclusive.
type Filter struct {
	Range        string
	From         time.Time
	To           time.Time
	Source       string
	DownstreamID string
	PolicyID     string
	UpstreamID   string
	StatusClass  string
	Retried      *bool
	RequestID    string
	Timezone     string
}

// ParseFilter parses the shared admin log/usage query parameters.
func ParseFilter(values url.Values) (Filter, error) {
	return ParseFilterAt(values, time.Now())
}

// ParseFilterAt is ParseFilter with a deterministic reference time.
func ParseFilterAt(values url.Values, now time.Time) (Filter, error) {
	var f Filter
	f.Range = strings.ToLower(strings.TrimSpace(values.Get("range")))
	f.Timezone = strings.TrimSpace(values.Get("tz"))
	if f.Timezone != "" {
		if _, err := time.LoadLocation(f.Timezone); err != nil {
			return Filter{}, fmt.Errorf("invalid tz: %w", err)
		}
	}
	var err error
	if raw := values.Get("from"); raw != "" {
		f.From, err = time.Parse(time.RFC3339, raw)
		if err != nil {
			return Filter{}, errors.New("invalid from: expected RFC3339")
		}
	}
	if raw := values.Get("to"); raw != "" {
		f.To, err = time.Parse(time.RFC3339, raw)
		if err != nil {
			return Filter{}, errors.New("invalid to: expected RFC3339")
		}
	}
	if !f.From.IsZero() && !f.To.IsZero() && !f.From.Before(f.To) {
		return Filter{}, errors.New("invalid time range: from must be before to")
	}
	if f.Range != "" {
		switch f.Range {
		case "all":
		case "today", "day":
			local := now
			if f.Timezone != "" {
				loc, _ := time.LoadLocation(f.Timezone)
				local = now.In(loc)
			}
			f.From = time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, local.Location())
			f.To = f.From.AddDate(0, 0, 1)
		case "7d", "7_days":
			f.From, f.To = now.Add(-7*24*time.Hour), now
		case "30d", "30_days":
			f.From, f.To = now.Add(-30*24*time.Hour), now
		default:
			return Filter{}, errors.New("invalid range")
		}
	}
	f.Source = strings.TrimSpace(values.Get("source"))
	if f.Source != "" && f.Source != "gateway" && f.Source != "chat" {
		return Filter{}, errors.New("invalid source")
	}
	f.DownstreamID = strings.TrimSpace(values.Get("downstream_id"))
	f.PolicyID = strings.TrimSpace(values.Get("policy_id"))
	f.UpstreamID = strings.TrimSpace(values.Get("upstream_id"))
	f.StatusClass = strings.TrimSpace(values.Get("status_class"))
	if f.StatusClass != "" && !validStatusClass(f.StatusClass) {
		return Filter{}, errors.New("invalid status_class")
	}
	if raw := values.Get("retried"); raw != "" {
		value, parseErr := strconv.ParseBool(raw)
		if parseErr != nil {
			return Filter{}, errors.New("invalid retried")
		}
		f.Retried = &value
	}
	f.RequestID = strings.TrimSpace(values.Get("request_id"))
	return f, nil
}

func validStatusClass(value string) bool {
	switch value {
	case StatusSuccess, StatusClientError, StatusUpstreamError, StatusRejected, StatusCanceled:
		return true
	default:
		return false
	}
}

// Cursor identifies the next older keyset position.
type Cursor struct {
	CreatedAt time.Time `json:"created_at"`
	RequestID string    `json:"request_id"`
}

func (c Cursor) Encode() string {
	raw := c.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + c.RequestID
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func EncodeCursor(c Cursor) string { return c.Encode() }

func DecodeCursor(encoded string) (Cursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return Cursor{}, errors.New("invalid cursor")
	}
	parts := strings.SplitN(string(raw), "|", 2)
	if len(parts) != 2 || parts[1] == "" {
		return Cursor{}, errors.New("invalid cursor")
	}
	createdAt, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return Cursor{}, errors.New("invalid cursor")
	}
	return Cursor{CreatedAt: createdAt.UTC(), RequestID: parts[1]}, nil
}

// UsageSummary contains aggregate request and token metrics.
type UsageSummary struct {
	TotalTokens     int64    `json:"total_tokens"`
	Requests        int64    `json:"requests"`
	SuccessRate     *float64 `json:"success_rate"`
	InputTokens     int64    `json:"input_tokens"`
	OutputTokens    int64    `json:"output_tokens"`
	CacheReadTokens int64    `json:"cache_read_tokens"`
	CacheHitRate    *float64 `json:"cache_hit_rate"`
	AvgTTFBMS       *float64 `json:"avg_ttfb_ms"`
	RetryRate       *float64 `json:"retry_rate"`
}

type Bucket string

const (
	BucketAuto Bucket = "auto"
	BucketHour Bucket = "hour"
	BucketDay  Bucket = "day"
)

type TrendPoint struct {
	T               time.Time `json:"t"`
	Requests        int64     `json:"requests"`
	InputTokens     int64     `json:"input_tokens"`
	OutputTokens    int64     `json:"output_tokens"`
	CacheReadTokens int64     `json:"cache_read_tokens"`
	Errors          int64     `json:"errors"`
}

type Dimension string

const (
	DimensionDownstream Dimension = "downstream"
	DimensionUpstream   Dimension = "upstream"
	DimensionPolicy     Dimension = "policy"
)

type BreakdownRow struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Requests        int64    `json:"requests"`
	SuccessRate     *float64 `json:"success_rate"`
	InputTokens     int64    `json:"input_tokens"`
	OutputTokens    int64    `json:"output_tokens"`
	CacheReadTokens int64    `json:"cache_read_tokens"`
	AvgDurationMS   *float64 `json:"avg_duration_ms"`
}
