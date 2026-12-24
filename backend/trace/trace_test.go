package trace

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/router"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

func TestRecorderFieldMappingAndExactSchema(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 20, 0, 0, time.UTC)
	coolingUntil := now.Add(time.Minute)
	route := recorderTestRoute()
	recorder := Start("request-id", "gateway", domain.OpenAIChat, now)
	recorder.Route(route, RetrySummary{Transport: true, Statuses: []int{401, 429}, Status5xx: true}, 3)
	const sessionKey = "raw-session-secret"
	recorder.Facts(selection.RequestFacts{
		Protocol: string(domain.OpenAIChat), Stream: true, RawBytes: 400,
		OutputTokens: 128, SessionKey: sessionKey,
	})
	recorder.Context(17, 99, "u1", true)
	score := 1.5
	selected := router.Selection{
		Candidates: []router.Candidate{{
			Upstream:         domain.Upstream{ID: "u1", Name: "upstream one"},
			UpstreamPosition: 4, Weight: 3, Inflight: 2,
		}},
		Excluded: []router.Excluded{{
			UpstreamID: "u2", Name: "upstream two", Reason: router.Cooling, CoolingUntil: &coolingUntil,
		}},
		MatchedRule: "rule", RuleIndex: intPointer(2), SessionHit: true,
		Scores:   map[string]selection.Explanation{"u1": {Score: &score, Note: "observed"}},
		Fallback: &selection.FallbackInfo{Used: false},
	}
	n := recorder.AttemptStart(selected, selected.Candidates[0], now)
	recorder.AttemptEnd(n, AttemptOutcome{
		TTFB: 420 * time.Millisecond, Duration: 9100 * time.Millisecond,
		Status: 529, ErrorKind: "upstream_status", Cooled: true,
		RetryDecision: DecisionRetry, RetryReason: RetryReasonStatus5xx,
	})
	recorder.Terminate(TerminalCompleted, nil)
	result := recorder.Finish(200, "", domain.Usage{InputTokens: 10}, now.Add(10*time.Second))

	if result.Schema != SchemaVersion || result.Route.Downstream.Name != "downstream" ||
		result.Route.Policy.Mode != domain.OrderAdaptive || result.Route.MaxAttempts != 3 ||
		result.Context.Offset != 17 || !result.Context.OffsetUsed ||
		result.Context.ActiveUpstreamID == nil || *result.Context.ActiveUpstreamID != "u1" {
		t.Fatalf("route/context mapping = %+v", result)
	}
	digest := sha256.Sum256([]byte(sessionKey))
	if result.Facts.EstimatedInputTokens != 100 || result.Facts.DeclaredOutputTokens != 128 ||
		!result.Facts.SessionKeyFound || result.Facts.SessionKeyHash != hex.EncodeToString(digest[:])[:12] {
		t.Fatalf("facts mapping = %+v", result.Facts)
	}
	if len(result.Attempts) != 1 || result.Attempts[0].Chosen != "u1" ||
		result.Attempts[0].Selection.Candidates[0].Rank != 1 ||
		result.Attempts[0].Selection.Candidates[0].Position != 4 ||
		result.Attempts[0].Selection.Excluded[0].CoolingUntil == nil {
		t.Fatalf("attempt mapping = %+v", result.Attempts)
	}
	outcome := result.Attempts[0].Outcome
	if outcome == nil || !outcome.StartedAt.Equal(now) || outcome.TTFBMS == nil || *outcome.TTFBMS != 420 ||
		outcome.DurationMS != 9100 || outcome.Status != 529 || outcome.ErrorKind != "upstream_status" ||
		!outcome.Cooled || outcome.Retry.Decision != DecisionRetry || outcome.Retry.Reason != RetryReasonStatus5xx {
		t.Fatalf("outcome mapping = %+v", outcome)
	}

	encoded, err := result.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), sessionKey) || strings.Contains(string(encoded), "request-id") {
		t.Fatalf("trace leaked request-only values: %s", encoded)
	}
	var document map[string]any
	if err := json.Unmarshal(encoded, &document); err != nil {
		t.Fatal(err)
	}
	assertJSONKeys(t, document, "schema", "truncated", "route", "facts", "context", "attempts", "terminal")
	assertJSONKeys(t, objectAt(t, document, "route"), "downstream", "policy", "retry", "max_attempts")
	assertJSONKeys(t, objectAt(t, document, "facts"), "protocol", "stream", "raw_bytes", "estimated_input_tokens",
		"declared_output_tokens", "session_key_found", "session_key_hash", "has_images", "image_count")
	assertJSONKeys(t, objectAt(t, document, "context"), "offset", "offset_used", "seed", "active_upstream_id")
	assertJSONKeys(t, objectAt(t, document, "terminal"), "reason", "status", "error_code")
	attempts := arrayAt(t, document, "attempts")
	attempt := attempts[0].(map[string]any)
	assertJSONKeys(t, attempt, "seq", "selection", "chosen", "outcome")
	selectionObject := objectAt(t, attempt, "selection")
	assertJSONKeys(t, selectionObject, "matched_rule", "rule_index", "fallback", "session_hit", "candidates", "excluded")
	assertJSONKeys(t, objectAt(t, selectionObject, "fallback"), "used", "order", "reason")
	candidate := arrayAt(t, selectionObject, "candidates")[0].(map[string]any)
	assertJSONKeys(t, candidate, "rank", "upstream_id", "name", "position", "weight", "inflight", "explain")
	excluded := arrayAt(t, selectionObject, "excluded")[0].(map[string]any)
	assertJSONKeys(t, excluded, "upstream_id", "name", "reason", "cooling_until")
	outcomeObject := objectAt(t, attempt, "outcome")
	assertJSONKeys(t, outcomeObject, "started_at", "ttfb_ms", "duration_ms", "status", "error_kind", "committed", "cooled", "retry")
	assertJSONKeys(t, objectAt(t, outcomeObject, "retry"), "decision", "reason")
}

func TestRecorderTerminalReasonsAndTerminalExclusions(t *testing.T) {
	reasons := []TerminalReason{
		TerminalCompleted, TerminalNoCandidates, TerminalAllExcluded, TerminalMaxAttempts,
		TerminalClientCanceled, TerminalRejected, TerminalInvalidRequest, TerminalInternal,
	}
	for _, reason := range reasons {
		t.Run(string(reason), func(t *testing.T) {
			recorder := Start("id", "gateway", domain.OpenAIChat, time.Now())
			recorder.Terminate(reason, nil)
			result := recorder.Finish(503, "no_available_upstream", domain.Usage{}, time.Now())
			if result.Terminal.Reason != reason || result.Terminal.Status != 503 ||
				result.Terminal.ErrorCode == nil || *result.Terminal.ErrorCode != "no_available_upstream" {
				t.Fatalf("terminal = %+v", result.Terminal)
			}
		})
	}

	recorder := Start("id", "gateway", domain.OpenAIChat, time.Now())
	selected := router.Selection{Excluded: []router.Excluded{{UpstreamID: "u1", Name: "one", Reason: router.Disabled}}}
	recorder.Terminate(TerminalAllExcluded, &selected)
	result := recorder.Finish(503, "no_available_upstream", domain.Usage{}, time.Now())
	if len(result.Attempts) != 1 || result.Attempts[0].Outcome != nil ||
		len(result.Attempts[0].Selection.Excluded) != 1 || result.Attempts[0].Selection.Excluded[0].Reason != router.Disabled {
		t.Fatalf("terminal exclusion list was not retained: %+v", result.Attempts)
	}
}

func TestTraceTwoLevelTruncation(t *testing.T) {
	t.Run("compact candidates", func(t *testing.T) {
		selected := largeSelection(35, 16, 12_000)
		result := finishedSelectionTrace(selected)
		encoded, err := result.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		if len(encoded) > MaxSerializedBytes {
			t.Fatalf("compact trace is %d bytes", len(encoded))
		}
		if result.Truncated || result.Attempts[0].Selection.Candidates[0].Explain == nil {
			t.Fatal("Marshal mutated the original trace while truncating")
		}
		var decoded Trace
		if err := json.Unmarshal(encoded, &decoded); err != nil {
			t.Fatal(err)
		}
		if !decoded.Truncated || len(decoded.Attempts[0].Selection.Candidates) != 35 {
			t.Fatalf("first-level truncation = %+v", decoded)
		}
		candidate := decoded.Attempts[0].Selection.Candidates[0]
		if candidate.Position != 0 || candidate.Weight != 0 || candidate.Inflight != 0 || candidate.Explain != nil {
			t.Fatalf("candidate was not compacted: %+v", candidate)
		}
		assertTruncationSummaries(t, decoded)
	})

	t.Run("first twenty compact candidates", func(t *testing.T) {
		selected := largeSelection(1000, 400, 400)
		result := finishedSelectionTrace(selected)
		encoded, err := result.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		if len(encoded) > MaxSerializedBytes {
			t.Fatalf("second-level trace is %d bytes", len(encoded))
		}
		var decoded Trace
		if err := json.Unmarshal(encoded, &decoded); err != nil {
			t.Fatal(err)
		}
		if !decoded.Truncated || len(decoded.Attempts[0].Selection.Candidates) != TruncatedCandidates {
			t.Fatalf("second-level truncation retained %d candidates", len(decoded.Attempts[0].Selection.Candidates))
		}
		assertTruncationSummaries(t, decoded)
	})
}

func TestAttemptEndTTFBAndTerminalErrorCodeBoundaries(t *testing.T) {
	selected := router.Selection{Candidates: []router.Candidate{{
		Upstream: domain.Upstream{ID: "u1", Name: "one"},
	}}}
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name string
		ttfb time.Duration
		want *int64
	}{
		{name: "zero", ttfb: 0, want: nil},
		{name: "negative", ttfb: -time.Millisecond, want: nil},
		{name: "sub millisecond", ttfb: 200 * time.Microsecond, want: int64Pointer(1)},
		{name: "milliseconds", ttfb: 123 * time.Millisecond, want: int64Pointer(123)},
	} {
		t.Run(test.name, func(t *testing.T) {
			recorder := Start("id", "gateway", domain.OpenAIChat, now)
			seq := recorder.AttemptStart(selected, selected.Candidates[0], now)
			recorder.AttemptEnd(seq, AttemptOutcome{TTFB: test.ttfb, Status: 200})
			result := recorder.Finish(200, "", domain.Usage{}, now)
			got := result.Attempts[0].Outcome.TTFBMS
			if test.want == nil && got != nil {
				t.Fatalf("TTFBMS = %v, want nil", *got)
			}
			if test.want != nil && (got == nil || *got != *test.want) {
				t.Fatalf("TTFBMS = %v, want %d", got, *test.want)
			}
		})
	}

	recorder := Start("id", "gateway", domain.OpenAIChat, now)
	seq := recorder.AttemptStart(selected, selected.Candidates[0], now)
	recorder.AttemptEnd(seq, AttemptOutcome{TTFB: 10 * time.Millisecond, Status: 200, Committed: true})
	recorder.Terminate(TerminalUpstreamError, nil)
	recorder.Terminate(TerminalCompleted, nil)
	result := recorder.Finish(200, "response_interrupted", domain.Usage{}, now)
	if result.Terminal.Reason != TerminalUpstreamError || result.Terminal.Status != 200 ||
		result.Terminal.ErrorCode == nil || *result.Terminal.ErrorCode != "response_interrupted" {
		t.Fatalf("terminal = %+v", result.Terminal)
	}
	if TerminalUpstreamError != TerminalReason("upstream_error") ||
		RetryReasonNoCandidates != "no_candidates" ||
		RetryReasonStreamInterrupted != "response_interrupted" ||
		RetryReasonStreamIdle != "stream_idle_timeout" {
		t.Fatal("retry/terminal constants drifted from contract")
	}
}

func int64Pointer(value int64) *int64 { return &value }

func TestRecordDryRunUsesRecorder(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 20, 0, 0, time.UTC)
	selected := router.Selection{Candidates: []router.Candidate{{
		Upstream: domain.Upstream{ID: "u1", Name: "one"}, UpstreamPosition: 2,
	}}}
	result := RecordDryRun(recorderTestRoute(), domain.OpenAIChat, selection.RequestFacts{RawBytes: 40},
		RetrySummary{Statuses: []int{}}, 1, 7, 8, "", true, selected, now)
	if result.Schema != SchemaVersion || result.Facts.EstimatedInputTokens != 10 ||
		result.Context.Offset != 7 || !result.Context.OffsetUsed || len(result.Attempts) != 1 ||
		result.Attempts[0].Chosen != "u1" || result.Attempts[0].Outcome != nil ||
		result.Terminal.Reason != TerminalCompleted || result.Terminal.Status != 200 {
		t.Fatalf("dry-run trace = %+v", result)
	}

	empty := RecordDryRun(recorderTestRoute(), domain.OpenAIChat, selection.RequestFacts{},
		RetrySummary{Statuses: []int{}}, 1, 0, 0, "", false,
		router.Selection{Excluded: []router.Excluded{{UpstreamID: "u1", Reason: router.Disabled}}}, now)
	if empty.Terminal.Reason != TerminalAllExcluded || len(empty.Attempts) != 1 ||
		len(empty.Attempts[0].Selection.Excluded) != 1 {
		t.Fatalf("empty dry-run trace = %+v", empty)
	}
}

func TestRetrySummaryFromStrategy(t *testing.T) {
	summary := RetrySummaryFromStrategy(domain.StrategyConfig{RetryOn: []domain.RetryCondition{
		domain.RetryTransport, domain.RetryStatus401, domain.RetryStatus403,
		domain.RetryStatus408, domain.RetryStatus429, domain.RetryStatus5xx,
	}})
	if !summary.Transport || !summary.Status5xx || !reflect.DeepEqual(summary.Statuses, []int{401, 403, 408, 429}) {
		t.Fatalf("retry summary = %+v", summary)
	}
}

func recorderTestRoute() domain.Route {
	return domain.Route{
		Downstream: domain.Downstream{ID: "d1", Name: "downstream"},
		Policy:     domain.RoutePolicy{Policy: domain.Policy{ID: "p1", Name: "policy", Mode: domain.OrderAdaptive}},
	}
}

func largeSelection(count, nameSize, noteSize int) router.Selection {
	selected := router.Selection{
		Candidates: make([]router.Candidate, count),
		Scores:     make(map[string]selection.Explanation, count),
		Fallback:   &selection.FallbackInfo{Used: false},
	}
	for index := 0; index < count; index++ {
		id := fmt.Sprintf("u%d", index)
		selected.Candidates[index] = router.Candidate{
			Upstream:         domain.Upstream{ID: id, Name: strings.Repeat("n", nameSize)},
			UpstreamPosition: index + 1, Weight: 3, Inflight: 2,
		}
		selected.Scores[id] = selection.Explanation{Note: strings.Repeat("x", noteSize)}
	}
	return selected
}

func finishedSelectionTrace(selected router.Selection) Trace {
	now := time.Date(2026, 12, 19, 10, 20, 0, 0, time.UTC)
	recorder := Start("id", "gateway", domain.OpenAIChat, now)
	recorder.Route(recorderTestRoute(), RetrySummary{Statuses: []int{}}, 1)
	recorder.Facts(selection.RequestFacts{Protocol: string(domain.OpenAIChat), RawBytes: 100, SessionKey: "session"})
	recorder.AttemptStart(selected, selected.Candidates[0], now)
	return recorder.Finish(200, "", domain.Usage{}, now)
}

func assertTruncationSummaries(t *testing.T, result Trace) {
	t.Helper()
	if result.Route.Downstream.ID != "d1" || result.Facts.RawBytes != 100 ||
		result.Terminal.Reason != TerminalCompleted || result.Terminal.Status != 200 || result.Schema != SchemaVersion {
		t.Fatalf("summary fields were not retained: %+v", result)
	}
}

func intPointer(value int) *int { return &value }

func objectAt(t *testing.T, object map[string]any, key string) map[string]any {
	t.Helper()
	value, ok := object[key].(map[string]any)
	if !ok {
		t.Fatalf("%q is not an object: %+v", key, object[key])
	}
	return value
}

func arrayAt(t *testing.T, object map[string]any, key string) []any {
	t.Helper()
	value, ok := object[key].([]any)
	if !ok {
		t.Fatalf("%q is not an array: %+v", key, object[key])
	}
	return value
}

func assertJSONKeys(t *testing.T, object map[string]any, expected ...string) {
	t.Helper()
	actual := make([]string, 0, len(object))
	for key := range object {
		actual = append(actual, key)
	}
	sort.Strings(actual)
	sort.Strings(expected)
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("JSON keys = %v, want %v", actual, expected)
	}
}
