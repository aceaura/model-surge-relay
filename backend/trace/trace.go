// Package trace builds the versioned, in-memory routing decision record.
package trace

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/router"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

const (
	SchemaVersion       = 1
	MaxSerializedBytes  = 256 << 10
	TruncatedCandidates = 20
)

type TerminalReason string

const (
	TerminalCompleted      TerminalReason = "completed"
	TerminalNoCandidates   TerminalReason = "no_candidates"
	TerminalAllExcluded    TerminalReason = "all_excluded"
	TerminalMaxAttempts    TerminalReason = "max_attempts"
	TerminalClientCanceled TerminalReason = "client_canceled"
	TerminalRejected       TerminalReason = "rejected"
	TerminalInvalidRequest TerminalReason = "invalid_request"
	TerminalInternal       TerminalReason = "internal"
	TerminalUpstreamError  TerminalReason = "upstream_error"
)

type RetryDecision string

const (
	DecisionRetry RetryDecision = "retry"
	DecisionStop  RetryDecision = "stop"
)

const (
	RetryReasonTransport         = "transport"
	RetryReasonStatus5xx         = "status_5xx"
	RetryReasonCommitted         = "committed"
	RetryReasonClientCanceled    = "client_canceled"
	RetryReasonNotRetryable      = "not_retryable"
	RetryReasonMaxAttempts       = "max_attempts"
	RetryReasonSuccess           = "success"
	RetryReasonNoCandidates      = "no_candidates"
	RetryReasonStreamInterrupted = "response_interrupted"
	RetryReasonStreamIdle        = "stream_idle_timeout"
	RetryReasonConditionMaxRetry = "condition_max_retries"
)

type NamedEntity struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type PolicyEntity struct {
	ID   string                `json:"id"`
	Name string                `json:"name"`
	Mode domain.SelectionOrder `json:"mode"`
}

type RetrySummary struct {
	Transport    bool   `json:"transport"`
	Statuses     []int  `json:"statuses"`
	Status5xx    bool   `json:"status_5xx"`
	StatusRanges string `json:"status_ranges,omitempty"`
}

// RetrySummaryFromStrategy converts the effective retry policy without
// exposing any request or secret material.
func RetrySummaryFromStrategy(config domain.StrategyConfig) RetrySummary {
	summary := RetrySummary{Statuses: make([]int, 0)}
	for _, condition := range config.RetryOn {
		switch condition {
		case domain.RetryTransport:
			summary.Transport = true
		case domain.RetryStatus401:
			summary.Statuses = append(summary.Statuses, 401)
		case domain.RetryStatus403:
			summary.Statuses = append(summary.Statuses, 403)
		case domain.RetryStatus408:
			summary.Statuses = append(summary.Statuses, 408)
		case domain.RetryStatus429:
			summary.Statuses = append(summary.Statuses, 429)
		case domain.RetryStatus402:
			summary.Statuses = append(summary.Statuses, 402)
		case domain.RetryStatus409:
			summary.Statuses = append(summary.Statuses, 409)
		case domain.RetryStatus404:
			summary.Statuses = append(summary.Statuses, 404)
		case domain.RetryStatus5xx:
			summary.Status5xx = true
		}
	}
	if strings.TrimSpace(config.RetryStatusRanges) != "" {
		if normalized, err := domain.NormalizeStatusCodeRanges(config.RetryStatusRanges); err == nil {
			summary.StatusRanges = normalized
		}
	}
	return summary
}

type Route struct {
	Downstream  NamedEntity  `json:"downstream"`
	Policy      PolicyEntity `json:"policy"`
	Retry       RetrySummary `json:"retry"`
	MaxAttempts int          `json:"max_attempts"`
}

type Facts struct {
	Protocol             domain.Protocol `json:"protocol"`
	Stream               bool            `json:"stream"`
	RawBytes             int64           `json:"raw_bytes"`
	EstimatedInputTokens int64           `json:"estimated_input_tokens"`
	DeclaredOutputTokens int64           `json:"declared_output_tokens"`
	SessionKeyFound      bool            `json:"session_key_found"`
	SessionKeyHash       string          `json:"session_key_hash,omitempty"`
	HasImages            bool            `json:"has_images"`
	ImageCount           int             `json:"image_count"`
	EffortName           string          `json:"effort_name,omitempty"`
}

type Context struct {
	Offset           int64   `json:"offset"`
	OffsetUsed       bool    `json:"offset_used"`
	Seed             int64   `json:"seed"`
	ActiveUpstreamID *string `json:"active_upstream_id"`
}

type Candidate struct {
	Rank       int                    `json:"rank"`
	UpstreamID string                 `json:"upstream_id"`
	Name       string                 `json:"name"`
	Position   int                    `json:"position"`
	Weight     int                    `json:"weight"`
	Inflight   int64                  `json:"inflight"`
	Explain    *selection.Explanation `json:"explain,omitempty"`

	compact bool
}

// MarshalJSON implements the compact candidate representation used by the
// first truncation level without sacrificing zero-valued positions in full
// records.
func (candidate Candidate) MarshalJSON() ([]byte, error) {
	if candidate.compact {
		return json.Marshal(struct {
			Rank       int    `json:"rank"`
			UpstreamID string `json:"upstream_id"`
			Name       string `json:"name"`
		}{candidate.Rank, candidate.UpstreamID, candidate.Name})
	}
	type candidateJSON Candidate
	return json.Marshal(candidateJSON(candidate))
}

type Excluded struct {
	UpstreamID   string               `json:"upstream_id"`
	Name         string               `json:"name"`
	Reason       router.ExcludeReason `json:"reason"`
	CoolingUntil *time.Time           `json:"cooling_until,omitempty"`
	Detail       string               `json:"detail,omitempty"`
}

type Selection struct {
	MatchedRule *string                 `json:"matched_rule"`
	RuleIndex   *int                    `json:"rule_index"`
	Fallback    *selection.FallbackInfo `json:"fallback"`
	SessionHit  bool                    `json:"session_hit"`
	Candidates  []Candidate             `json:"candidates"`
	Excluded    []Excluded              `json:"excluded"`
}

type Retry struct {
	Decision RetryDecision `json:"decision"`
	Reason   string        `json:"reason"`
}

type Outcome struct {
	StartedAt  time.Time `json:"started_at"`
	TTFBMS     *int64    `json:"ttfb_ms"`
	DurationMS int64     `json:"duration_ms"`
	Status     int       `json:"status"`
	ErrorKind  string    `json:"error_kind"`
	Committed  bool      `json:"committed"`
	Cooled     bool      `json:"cooled"`
	Retry      Retry     `json:"retry"`
}

type AttemptOutcome struct {
	TTFB          time.Duration
	Duration      time.Duration
	Status        int
	ErrorKind     string
	Committed     bool
	Cooled        bool
	RetryDecision RetryDecision
	RetryReason   string
}

type Attempt struct {
	Seq       int       `json:"seq"`
	Selection Selection `json:"selection"`
	Chosen    string    `json:"chosen"`
	Outcome   *Outcome  `json:"outcome,omitempty"`

	startedAt time.Time
}

type Terminal struct {
	Reason    TerminalReason `json:"reason"`
	Status    int            `json:"status"`
	ErrorCode *string        `json:"error_code"`
}

type Trace struct {
	Schema    int       `json:"schema"`
	Truncated bool      `json:"truncated"`
	Route     Route     `json:"route"`
	Facts     Facts     `json:"facts"`
	Context   Context   `json:"context"`
	Attempts  []Attempt `json:"attempts"`
	Terminal  Terminal  `json:"terminal"`
}

// Recorder is intentionally not concurrency-safe: one request goroutine owns
// one recorder and it never participates in routing decisions.
type Recorder struct {
	trace     Trace
	protocol  domain.Protocol
	requestID string
	source    string
}

func Start(requestID, source string, protocol domain.Protocol, now time.Time) *Recorder {
	_ = now
	return &Recorder{
		trace:    Trace{Schema: SchemaVersion, Attempts: make([]Attempt, 0)},
		protocol: protocol, requestID: requestID, source: source,
	}
}

func (r *Recorder) Route(route domain.Route, retry RetrySummary, maxAttempts int) {
	if retry.Statuses == nil {
		retry.Statuses = make([]int, 0)
	}
	r.trace.Route = Route{
		Downstream: NamedEntity{ID: route.Downstream.ID, Name: route.Downstream.Name},
		Policy: PolicyEntity{
			ID: route.Policy.Policy.ID, Name: route.Policy.Policy.Name, Mode: route.Policy.Policy.Mode,
		},
		Retry: retry, MaxAttempts: maxAttempts,
	}
}

func (r *Recorder) Facts(facts selection.RequestFacts) {
	protocol := domain.Protocol(facts.Protocol)
	if protocol == "" {
		protocol = r.protocol
	}
	rawBytes := facts.RawBytes
	if rawBytes < 0 {
		rawBytes = 0
	}
	summary := Facts{
		Protocol: protocol, Stream: facts.Stream, RawBytes: rawBytes,
		EstimatedInputTokens: rawBytes / 4, DeclaredOutputTokens: facts.OutputTokens,
		SessionKeyFound: facts.SessionKey != "",
		HasImages:       facts.Requirements.HasImages, ImageCount: facts.Requirements.ImageCount,
		EffortName: facts.Requirements.EffortName,
	}
	if facts.SessionKey != "" {
		digest := sha256.Sum256([]byte(facts.SessionKey))
		summary.SessionKeyHash = hex.EncodeToString(digest[:])[:12]
	}
	r.trace.Facts = summary
}

func (r *Recorder) Context(offset, seed int64, active string, offsetUsed bool) {
	var activeID *string
	if active != "" {
		activeCopy := active
		activeID = &activeCopy
	}
	r.trace.Context = Context{
		Offset: offset, OffsetUsed: offsetUsed, Seed: seed, ActiveUpstreamID: activeID,
	}
}

func selectionTrace(selected router.Selection) Selection {
	var matchedRule *string
	if selected.MatchedRule != "" {
		matched := selected.MatchedRule
		matchedRule = &matched
	}
	fallback := selected.Fallback
	if fallback == nil {
		fallback = &selection.FallbackInfo{Used: false}
	}
	converted := Selection{
		MatchedRule: matchedRule, RuleIndex: selected.RuleIndex, Fallback: fallback,
		SessionHit: selected.SessionHit,
		Candidates: make([]Candidate, 0, len(selected.Candidates)),
		Excluded:   make([]Excluded, 0, len(selected.Excluded)),
	}
	for index, candidate := range selected.Candidates {
		item := Candidate{
			Rank: index + 1, UpstreamID: candidate.Upstream.ID, Name: candidate.Upstream.Name,
			Position: candidate.UpstreamPosition, Weight: candidate.Weight, Inflight: candidate.Inflight,
		}
		if explanation, exists := selected.Scores[candidate.Upstream.ID]; exists {
			explanationCopy := explanation
			item.Explain = &explanationCopy
		}
		converted.Candidates = append(converted.Candidates, item)
	}
	for _, excluded := range selected.Excluded {
		item := Excluded{
			UpstreamID: excluded.UpstreamID, Name: excluded.Name, Reason: excluded.Reason,
			Detail: excluded.Detail,
		}
		if excluded.CoolingUntil != nil {
			coolingUntil := *excluded.CoolingUntil
			item.CoolingUntil = &coolingUntil
		}
		converted.Excluded = append(converted.Excluded, item)
	}
	return converted
}

func (r *Recorder) AttemptStart(selected router.Selection, chosen router.Candidate, now time.Time) int {
	seq := len(r.trace.Attempts) + 1
	r.trace.Attempts = append(r.trace.Attempts, Attempt{
		Seq: seq, Selection: selectionTrace(selected), Chosen: chosen.Upstream.ID, startedAt: now,
	})
	return seq
}

func (r *Recorder) AttemptEnd(n int, outcome AttemptOutcome) {
	if n < 1 || n > len(r.trace.Attempts) {
		return
	}
	var ttfbMS *int64
	if outcome.TTFB > 0 {
		ms := outcome.TTFB.Milliseconds()
		if ms < 1 {
			ms = 1
		}
		ttfbMS = &ms
	}
	r.trace.Attempts[n-1].Outcome = &Outcome{
		StartedAt: r.trace.Attempts[n-1].startedAt, TTFBMS: ttfbMS,
		DurationMS: outcome.Duration.Milliseconds(), Status: outcome.Status,
		ErrorKind: outcome.ErrorKind, Committed: outcome.Committed, Cooled: outcome.Cooled,
		Retry: Retry{Decision: outcome.RetryDecision, Reason: outcome.RetryReason},
	}
}

func (r *Recorder) Terminate(reason TerminalReason, selected *router.Selection) {
	if r.trace.Terminal.Reason != "" {
		return
	}
	r.trace.Terminal.Reason = reason
	if selected == nil {
		return
	}
	// A selection with no chosen upstream has no AttemptStart call in the
	// gateway. Preserve its complete exclusion list as a selection-only attempt.
	if len(r.trace.Attempts) == 0 || r.trace.Attempts[len(r.trace.Attempts)-1].Chosen != "" ||
		r.trace.Attempts[len(r.trace.Attempts)-1].Outcome != nil {
		seq := len(r.trace.Attempts) + 1
		r.trace.Attempts = append(r.trace.Attempts, Attempt{Seq: seq, Selection: selectionTrace(*selected)})
	}
}

func (r *Recorder) Finish(status int, code string, usage domain.Usage, now time.Time) Trace {
	_ = usage
	_ = now
	if r.trace.Terminal.Reason == "" {
		if status == 0 {
			r.trace.Terminal.Reason = TerminalClientCanceled
		} else {
			r.trace.Terminal.Reason = TerminalCompleted
		}
	}
	r.trace.Terminal.Status = status
	r.trace.Terminal.ErrorCode = nil
	if code != "" {
		codeCopy := code
		r.trace.Terminal.ErrorCode = &codeCopy
	}
	if r.trace.Attempts == nil {
		r.trace.Attempts = make([]Attempt, 0)
	}
	return r.trace
}

// RecordDryRun uses the same Recorder path as a live request but performs no
// upstream outcome recording. Exactly one selection-only attempt is emitted.
func RecordDryRun(route domain.Route, protocol domain.Protocol, facts selection.RequestFacts,
	retry RetrySummary, maxAttempts int, offset, seed int64, active string, offsetUsed bool,
	selected router.Selection, now time.Time, capabilityRejected ...bool) Trace {
	recorder := Start("dry-run", "gateway", protocol, now)
	recorder.Route(route, retry, maxAttempts)
	recorder.Facts(facts)
	recorder.Context(offset, seed, active, offsetUsed)
	if len(selected.Candidates) == 0 {
		reason := TerminalNoCandidates
		if len(selected.Excluded) > 0 {
			reason = TerminalAllExcluded
		}
		recorder.Terminate(reason, &selected)
		if len(capabilityRejected) > 0 && capabilityRejected[0] {
			return recorder.Finish(400, "capability_unsupported", domain.Usage{}, now)
		}
		return recorder.Finish(503, "no_available_upstream", domain.Usage{}, now)
	}
	recorder.AttemptStart(selected, selected.Candidates[0], now)
	return recorder.Finish(200, "", domain.Usage{}, now)
}

// Marshal serializes with the schema's two-level 256 KiB truncation policy.
func (trace Trace) Marshal() ([]byte, error) {
	return json.Marshal(trace)
}

func (trace Trace) MarshalJSON() ([]byte, error) {
	type traceJSON Trace
	original, err := json.Marshal((*traceJSON)(&trace))
	if err != nil || len(original) <= MaxSerializedBytes {
		return original, err
	}

	working := trace.clone()
	working.Truncated = true
	encoded := original
	// Level one: compact candidates from the newest attempt backwards, keeping
	// as much older detail as the size budget permits.
	for index := len(working.Attempts) - 1; index >= 0; index-- {
		for candidate := range working.Attempts[index].Selection.Candidates {
			working.Attempts[index].Selection.Candidates[candidate].compact = true
		}
		encoded, err = json.Marshal((*traceJSON)(&working))
		if err != nil || len(encoded) <= MaxSerializedBytes {
			return encoded, err
		}
	}
	// Level two: retain at most the first twenty compact candidates per attempt.
	for index := len(working.Attempts) - 1; index >= 0; index-- {
		candidates := working.Attempts[index].Selection.Candidates
		if len(candidates) > TruncatedCandidates {
			working.Attempts[index].Selection.Candidates = candidates[:TruncatedCandidates]
		}
		encoded, err = json.Marshal((*traceJSON)(&working))
		if err != nil || len(encoded) <= MaxSerializedBytes {
			return encoded, err
		}
	}
	return encoded, err
}

func (trace Trace) clone() Trace {
	cloned := trace
	cloned.Attempts = make([]Attempt, len(trace.Attempts))
	copy(cloned.Attempts, trace.Attempts)
	for index := range cloned.Attempts {
		cloned.Attempts[index].Selection.Candidates = append([]Candidate(nil), trace.Attempts[index].Selection.Candidates...)
		cloned.Attempts[index].Selection.Excluded = append([]Excluded(nil), trace.Attempts[index].Selection.Excluded...)
	}
	return cloned
}
