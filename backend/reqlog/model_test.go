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
	t.Parallel()
	tests := []struct {
		status int
		code   string
		want   string
	}{
		{0, "client_canceled", StatusCanceled},
		{200, "", StatusSuccess}, {201, "", StatusSuccess}, {204, "", StatusSuccess}, {299, "", StatusSuccess},
		{400, "invalid_request", StatusClientError}, {404, "not_found", StatusClientError},
		{408, "timeout", StatusClientError}, {422, "invalid_request", StatusClientError},
		{401, "unauthorized", StatusRejected}, {403, "disabled", StatusRejected},
		{429, "rate_limit", StatusUpstreamError}, {500, "upstream_status", StatusUpstreamError},
		{503, "no_available_upstream", StatusUpstreamError}, {529, "upstream_status", StatusUpstreamError},
		{302, "", StatusClientError},
	}
	for _, test := range tests {
		if got := StatusClass(test.status, test.code); got != test.want {
			t.Errorf("StatusClass(%d, %q) = %q, want %q", test.status, test.code, got, test.want)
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
