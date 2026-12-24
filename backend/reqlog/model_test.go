package reqlog

import (
	"encoding/json"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestStatusClass(t *testing.T) {
	tests := []struct {
		name   string
		status int
		codes  []string
		want   string
	}{
		{"variadic zero args 200", 200, nil, StatusSuccess},
		{"variadic zero args 0", 0, nil, StatusCanceled},
		{"variadic zero args 429", 429, nil, StatusUpstreamError},
		{"variadic zero args 503", 503, nil, StatusUpstreamError},
		{"variadic zero args 401", 401, nil, StatusRejected},
		{"status 0 client canceled", 0, []string{"client_canceled"}, StatusCanceled},
		{"status 0 empty code", 0, []string{""}, StatusCanceled},
		{"200 empty code", 200, []string{""}, StatusSuccess},
		{"201 empty code", 201, []string{""}, StatusSuccess},
		{"204 empty code", 204, []string{""}, StatusSuccess},
		{"299 empty code", 299, []string{""}, StatusSuccess},
		{"300 is client error", 300, []string{""}, StatusClientError},
		{"302 empty code", 302, []string{""}, StatusClientError},
		{"200 response_interrupted", 200, []string{"response_interrupted"}, StatusUpstreamError},
		{"204 response_interrupted", 204, []string{"response_interrupted"}, StatusUpstreamError},
		{"200 stream_idle_timeout", 200, []string{"stream_idle_timeout"}, StatusUpstreamError},
		{"status 0 response_interrupted precedence", 0, []string{"response_interrupted"}, StatusUpstreamError},
		{"status 0 stream_idle_timeout precedence", 0, []string{"stream_idle_timeout"}, StatusUpstreamError},
		{"503 response_interrupted", 503, []string{"response_interrupted"}, StatusUpstreamError},
		{"429 rate_limit_exceeded", 429, []string{"rate_limit_exceeded"}, StatusRejected},
		{"200 rate_limit_exceeded", 200, []string{"rate_limit_exceeded"}, StatusRejected},
		{"503 rate_limit_exceeded", 503, []string{"rate_limit_exceeded"}, StatusRejected},
		{"status 0 rate_limit_exceeded precedence", 0, []string{"rate_limit_exceeded"}, StatusRejected},
		{"first code wins", 200, []string{"response_interrupted", "rate_limit_exceeded"}, StatusUpstreamError},
		{"first code rate_limit wins", 429, []string{"rate_limit_exceeded", "response_interrupted"}, StatusRejected},
		{"400 invalid_request", 400, []string{"invalid_request"}, StatusClientError},
		{"404 not_found", 404, []string{"not_found"}, StatusClientError},
		{"408 timeout", 408, []string{"timeout"}, StatusClientError},
		{"422 invalid_request", 422, []string{"invalid_request"}, StatusClientError},
		{"499 client", 499, []string{""}, StatusClientError},
		{"401 unauthorized", 401, []string{"unauthorized"}, StatusRejected},
		{"403 disabled", 403, []string{"disabled"}, StatusRejected},
		{"429 rate_limit upstream", 429, []string{"rate_limit"}, StatusUpstreamError},
		{"429 upstream 429 empty code", 429, []string{""}, StatusUpstreamError},
		{"500 upstream_status", 500, []string{"upstream_status"}, StatusUpstreamError},
		{"503 no_available_upstream", 503, []string{"no_available_upstream"}, StatusUpstreamError},
		{"529 upstream_status", 529, []string{"upstream_status"}, StatusUpstreamError},
	}
	for _, test := range tests {
		got := StatusClass(test.status, test.codes...)
		if got != test.want {
			t.Errorf("%s: StatusClass(%d, %q) = %q, want %q", test.name, test.status, test.codes, got, test.want)
		}
	}
}

func TestRequestModelsJSONTags(t *testing.T) {
	t.Parallel()
	ttfb := int64(12)
	log := RequestLog{RequestID: "r1", CreatedAt: time.Unix(1, 0).UTC(), Source: "gateway",
		Protocol: "openai_chat", Attempts: []AttemptRow{{RequestID: "r1", Seq: 1, UpstreamID: "u1"}},
		StatusClass: StatusSuccess, TTFBMS: &ttfb, Trace: json.RawMessage(`{"schema":1}`)}
	encoded, err := json.Marshal(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"request_id":"r1"`, `"created_at"`, `"status_class"`, `"ttfb_ms":12`, `"attempts":[`, `"seq":1`, `"upstream_id":"u1"`} {
		if !strings.Contains(string(encoded), key) {
			t.Errorf("JSON %s does not contain %s", encoded, key)
		}
	}
	var decoded RequestLog
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded, log) {
		t.Fatalf("round trip mismatch:\n got %#v\nwant %#v", decoded, log)
	}
}

func TestCursorRoundTripAndInvalid(t *testing.T) {
	t.Parallel()
	cursor := Cursor{CreatedAt: time.Date(2026, 2, 3, 4, 5, 6, 123456789, time.FixedZone("x", 3600)), RequestID: "req|with-separator"}
	decoded, err := DecodeCursor(cursor.Encode())
	if err != nil {
		t.Fatal(err)
	}
	if !decoded.CreatedAt.Equal(cursor.CreatedAt) || decoded.RequestID != cursor.RequestID {
		t.Fatalf("decoded = %#v, want %#v", decoded, cursor)
	}
	for _, invalid := range []string{"", "not-base64", "bm90LWEtcGlwZQ==", "MjAyMC0wMS0wMVQwMDowMDowMFp8"} {
		if _, err := DecodeCursor(invalid); err == nil {
			t.Errorf("DecodeCursor(%q) unexpectedly succeeded", invalid)
		}
	}
}

func TestParseFilter(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 3, 10, 15, 0, 0, 0, time.UTC)
	filter, err := ParseFilterAt(url.Values{
		"range": {"7d"}, "source": {"chat"}, "downstream_id": {"d1"}, "policy_id": {"p1"},
		"upstream_id": {"u1"}, "status_class": {"success"}, "retried": {"true"}, "request_id": {"r1"}, "tz": {"UTC"},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if !filter.From.Equal(now.Add(-7*24*time.Hour)) || !filter.To.Equal(now) || filter.Retried == nil || !*filter.Retried {
		t.Fatalf("unexpected filter: %#v", filter)
	}
	today, err := ParseFilterAt(url.Values{"range": {"today"}, "tz": {"Asia/Shanghai"}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if got := today.From.Format(time.RFC3339); got != "2026-03-10T00:00:00+08:00" {
		t.Fatalf("today from = %s", got)
	}
	for _, values := range []url.Values{
		{"range": {"year"}}, {"from": {"yesterday"}}, {"to": {"tomorrow"}},
		{"source": {"internal"}}, {"status_class": {"unknown"}}, {"retried": {"maybe"}}, {"tz": {"Not/AZone"}},
		{"from": {"2026-03-02T00:00:00Z"}, "to": {"2026-03-01T00:00:00Z"}},
	} {
		if _, err := ParseFilterAt(values, now); err == nil {
			t.Errorf("ParseFilterAt(%v) unexpectedly succeeded", values)
		}
	}
}
