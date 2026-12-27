package adminapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/selection"
	"github.com/aceaura/model-surge-relay/backend/trace"
)

func rpTraceJSON(t *testing.T, tr trace.Trace) string {
	t.Helper()
	raw, err := json.Marshal(tr)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func rpCandidates(pairs ...string) []trace.Candidate {
	out := make([]trace.Candidate, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		rank, _ := json.Number(pairs[i+1]).Int64()
		out = append(out, trace.Candidate{UpstreamID: pairs[i], Name: "name-" + pairs[i], Rank: int(rank)})
	}
	return out
}

func insertReplayLog(t *testing.T, f *fixture, id string, createdAt time.Time, proto, dsID, polID, traceJSON string, body any) {
	t.Helper()
	ctx := context.Background()
	var bodyRaw []byte
	if body != nil {
		var err error
		bodyRaw, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := f.store.Pool().Exec(ctx, `INSERT INTO request_logs
		(id, created_at, source, protocol, downstream_id, downstream_name, policy_id, policy_name, mode,
		 upstream_id, upstream_name, attempts, status, status_class, stream, duration_ms,
		 input_tokens, output_tokens, cache_read_tokens, trace, request_body)
		VALUES ($1, $2, 'gateway', $3, $4, $4, $5, $5, 'failover', '', '', 1, 200, 'success', false, 10, 1, 1, 0, $6::jsonb, $7::jsonb)`,
		id, createdAt, proto, dsID, polID, traceJSON, bodyRaw)
	if err != nil {
		t.Fatalf("insert request_logs %s: %v", id, err)
	}
}

func decodeReplayResponse(t *testing.T, rec *httptest.ResponseRecorder) policyReplayResponse {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("replay status = %d body = %s, want 200", rec.Code, rec.Body.String())
	}
	var out policyReplayResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode replay response: %v body=%s", err, rec.Body.String())
	}
	return out
}

func sampleByID(t *testing.T, resp policyReplayResponse, id string) policyReplaySample {
	t.Helper()
	for _, s := range resp.Samples {
		if s.RequestID == id {
			return s
		}
	}
	t.Fatalf("sample %s not found in %+v", id, resp.Samples)
	return policyReplaySample{}
}

func TestDryRunPolicyReplayValidationAndReadOnly(t *testing.T) {
	var upstreamCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	f := newFixture(t)
	ctx := context.Background()
	suffix := hardMustID(t)
	polFilter := "pol-rp-" + suffix
	dsFilter := "ds-rp-" + suffix
	otherPol := "pol-other-" + suffix

	mkUp := func(name string, proto domain.Protocol) domain.Upstream {
		in := upstreamDraft(name+"-"+suffix, proto)
		in.BaseURL = srv.URL
		u, err := f.store.CreateUpstream(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	u1 := mkUp("rp-u1", domain.OpenAIChat)
	u2 := mkUp("rp-u2", domain.OpenAIChat)
	u3 := mkUp("rp-u3", domain.OpenAIChat)
	uAnth := mkUp("rp-anth", domain.Anthropic)

	draft := hardDraft(domain.OrderFailover, &domain.StrategyConfig{MaxAttempts: 1}, u1.ID, u2.ID, u3.ID)

	// Persist a real policy and advance its cursor to verify replay never touches cursors.
	savedPol, err := f.store.CreatePolicy(ctx, hardDraft(domain.OrderRoundRobin, &domain.StrategyConfig{MaxAttempts: 1}, u1.ID, u2.ID, u3.ID))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ReserveOffset(ctx, savedPol.ID, domain.OpenAIChat); err != nil {
		t.Fatal(err)
	}
	beforeOffset, err := f.store.CurrentOffset(ctx, savedPol.ID, domain.OpenAIChat)
	if err != nil {
		t.Fatal(err)
	}

	baseTime := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	tr := func(cands []trace.Candidate, chosen string) string {
		return rpTraceJSON(t, trace.Trace{
			Schema: 1,
			Facts:  trace.Facts{Protocol: domain.OpenAIChat},
			Attempts: []trace.Attempt{{
				Seq: 1, Chosen: chosen,
				Selection: trace.Selection{Candidates: cands},
			}},
		})
	}

	// 5 comparable samples inside default 24h window.
	insertReplayLog(t, f, "rp-s1-"+suffix, baseTime.Add(1*time.Minute), "openai_chat", dsFilter, polFilter,
		tr(rpCandidates(u2.ID, "1", u1.ID, "2", u3.ID, "3"), u2.ID), map[string]any{"model": "m", "messages": "[2 items]"})
	insertReplayLog(t, f, "rp-s2-"+suffix, baseTime.Add(2*time.Minute), "openai_chat", dsFilter, polFilter,
		tr(rpCandidates(u1.ID, "1", u2.ID, "2", u3.ID, "3"), u1.ID), nil)
	insertReplayLog(t, f, "rp-s3-"+suffix, baseTime.Add(3*time.Minute), "openai_chat", dsFilter, polFilter,
		tr(rpCandidates(u3.ID, "1", u2.ID, "2"), ""), map[string]any{"max_tokens": 256})
	insertReplayLog(t, f, "rp-s4-"+suffix, baseTime.Add(4*time.Minute), "openai_chat", dsFilter, polFilter,
		tr(rpCandidates(u2.ID, "1"), u2.ID), map[string]any{})
	insertReplayLog(t, f, "rp-s5-"+suffix, baseTime.Add(5*time.Minute), "openai_chat", dsFilter, polFilter,
		tr(rpCandidates(u1.ID, "1"), u1.ID), map[string]any{})
	// Outside default 24h window (48h ago), inside since_hours=72.
	insertReplayLog(t, f, "rp-old-"+suffix, time.Now().UTC().Add(-48*time.Hour), "openai_chat", dsFilter, polFilter,
		tr(rpCandidates(u2.ID, "1"), u2.ID), map[string]any{})
	// Different policy_id, same downstream_id -> excluded when filtering by polFilter.
	insertReplayLog(t, f, "rp-otherpol-"+suffix, baseTime.Add(6*time.Minute), "openai_chat", dsFilter, otherPol,
		tr(rpCandidates(u3.ID, "1"), u3.ID), map[string]any{})
	// Different downstream_id -> excluded when filtering by downstreamID=dsFilter.
	insertReplayLog(t, f, "rp-otherds-"+suffix, baseTime.Add(7*time.Minute), "openai_chat", "ds-other-"+suffix, polFilter,
		tr(rpCandidates(u3.ID, "1"), u3.ID), map[string]any{})

	// 4 skipped samples matching polFilter (invalid attempts type, empty attempts, unknown protocol, empty candidates+chosen).
	badAttempts := `{"schema":1,"attempts":"not-an-array"}`
	insertReplayLog(t, f, "rp-skip-json-"+suffix, baseTime.Add(8*time.Minute), "openai_chat", dsFilter, polFilter, badAttempts, nil)
	insertReplayLog(t, f, "rp-skip-empty-"+suffix, baseTime.Add(9*time.Minute), "openai_chat", dsFilter, polFilter,
		rpTraceJSON(t, trace.Trace{Schema: 1, Attempts: []trace.Attempt{}}), nil)
	insertReplayLog(t, f, "rp-skip-proto-"+suffix, baseTime.Add(10*time.Minute), "unknown_proto", dsFilter, polFilter,
		tr(rpCandidates(u1.ID, "1"), u1.ID), nil)
	insertReplayLog(t, f, "rp-skip-nocand-"+suffix, baseTime.Add(11*time.Minute), "openai_chat", dsFilter, polFilter,
		tr(nil, ""), nil)

	// Parameter validation cases.
	validationCases := []struct {
		body      map[string]any
		wantField string
	}{
		{map[string]any{}, "policy_id"},
		{map[string]any{"downstream_id": dsFilter}, "policy_id"},
		{map[string]any{"policy_id": polFilter, "policy": draft, "since_hours": -1}, "since_hours"},
		{map[string]any{"policy_id": polFilter, "policy": draft, "since_hours": 721}, "since_hours"},
		{map[string]any{"policy_id": polFilter, "policy": draft, "limit": -1}, "limit"},
		{map[string]any{"policy_id": polFilter, "policy": draft, "limit": 101}, "limit"},
		{map[string]any{"policy_id": polFilter, "policy": hardDraft(domain.OrderAdaptive, &domain.StrategyConfig{
			MaxAttempts: 1, Adaptive: &selection.AdaptiveConfig{PerformanceMargin: 51},
		}, u1.ID)}, "config.adaptive"},
	}
	for i, tc := range validationCases {
		rec := f.request(t, http.MethodPost, "/admin/policies/dry-run-replay", tc.body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("case %d status = %d body=%s, want 400", i, rec.Code, rec.Body.String())
		}
		_, field, _ := hardErrorInfo(t, rec)
		if field != tc.wantField {
			t.Fatalf("case %d field = %q, want %q (body=%s)", i, field, tc.wantField, rec.Body.String())
		}
	}

	recNotFound := f.request(t, http.MethodPost, "/admin/policies/dry-run-replay", map[string]any{"policy_id": "pol-missing-" + suffix})
	if recNotFound.Code != http.StatusNotFound {
		t.Fatalf("missing policy status = %d, want 404 body=%s", recNotFound.Code, recNotFound.Body.String())
	}

	// Filter by policy_id alone: ignores downstream_id -> includes rp-otherds (10 rows = 6 evaluated + 4 skipped).
	respPolOnly := decodeReplayResponse(t, f.request(t, http.MethodPost, "/admin/policies/dry-run-replay", map[string]any{
		"policy": draft, "policy_id": polFilter,
	}))
	if respPolOnly.SampleCount != 10 || respPolOnly.EvaluatedCount != 6 || respPolOnly.SkippedCount != 4 {
		t.Fatalf("policy_id-only counts = %d/%d/%d, want 10/6/4", respPolOnly.SampleCount, respPolOnly.EvaluatedCount, respPolOnly.SkippedCount)
	}
	sampleByID(t, respPolOnly, "rp-otherds-"+suffix)

	// Filter by BOTH policy_id and downstream_id (AND): excludes rp-otherpol, rp-otherds and 48h-old rp-old -> 9 rows (5 evaluated + 4 skipped).
	resp := decodeReplayResponse(t, f.request(t, http.MethodPost, "/admin/policies/dry-run-replay", map[string]any{
		"policy": draft, "policy_id": polFilter, "downstream_id": dsFilter,
	}))
	if resp.SampleCount != 9 || resp.EvaluatedCount != 5 || resp.SkippedCount != 4 || len(resp.Samples) != 5 {
		t.Fatalf("unexpected counts: sample=%d eval=%d skip=%d len=%d, want 9/5/4/5", resp.SampleCount, resp.EvaluatedCount, resp.SkippedCount, len(resp.Samples))
	}
	if resp.NoCandidateCount != 0 || resp.FirstChangedCount != 3 || resp.OrderChangedCount != 2 {
		t.Fatalf("unexpected aggregates: noCand=%d first=%d order=%d, want 0/3/2", resp.NoCandidateCount, resp.FirstChangedCount, resp.OrderChangedCount)
	}
	if resp.FirstChangeRate != 0.6 || resp.OrderChangeRate != 0.4 {
		t.Fatalf("rates = %v/%v, want 0.6/0.4", resp.FirstChangeRate, resp.OrderChangeRate)
	}
	if resp.SinceHours != 24 || resp.Limit != 50 {
		t.Fatalf("default window/limit = %d/%d, want 24/50", resp.SinceHours, resp.Limit)
	}
	for i := 1; i < len(resp.Samples); i++ {
		if resp.Samples[i-1].CreatedAt.Before(resp.Samples[i].CreatedAt) {
			t.Fatalf("samples not ordered newest first at %d", i)
		}
	}

	s1 := sampleByID(t, resp, "rp-s1-"+suffix)
	if !s1.FirstChanged || !s1.OrderChanged || s1.HistoryFirstUpstreamID != u2.ID || s1.ReplayFirstUpstreamID != u1.ID {
		t.Fatalf("s1 mismatch: %+v", s1)
	}
	if !reflect.DeepEqual(s1.HistoryCandidateIDs, []string{u2.ID, u1.ID, u3.ID}) ||
		!reflect.DeepEqual(s1.ReplayCandidateIDs, []string{u1.ID, u2.ID, u3.ID}) {
		t.Fatalf("s1 candidate orders = %v vs %v", s1.HistoryCandidateIDs, s1.ReplayCandidateIDs)
	}
	s3 := sampleByID(t, resp, "rp-s3-"+suffix)
	if s3.HistoryFirstUpstreamID != u3.ID || !s3.FirstChanged || !s3.OrderChanged {
		t.Fatalf("s3 chosen-empty fallback to rank1 mismatch: %+v", s3)
	}
	s4 := sampleByID(t, resp, "rp-s4-"+suffix)
	if !s4.FirstChanged || s4.OrderChanged {
		t.Fatalf("s4 single common candidate must not count order change: %+v", s4)
	}
	s5 := sampleByID(t, resp, "rp-s5-"+suffix)
	if s5.FirstChanged || s5.OrderChanged {
		t.Fatalf("s5 identical must not change: %+v", s5)
	}
	if len(resp.Limitations) < 5 {
		t.Fatalf("limitations too short: %v", resp.Limitations)
	}
	joined := strings.Join(resp.Limitations, "|")
	for _, want := range []string{"脱敏", "快照", "顺序变化"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("limitations missing %q: %s", want, joined)
		}
	}
	if strings.Contains(joined, "当前草稿包含") {
		t.Fatalf("failover draft must not append conditional rule limitations: %s", joined)
	}

	// Filter by downstream_id only (with draft): matches 5 normal + rp-otherpol + 4 skipped = 10 rows, 6 evaluated.
	recDS := f.request(t, http.MethodPost, "/admin/policies/dry-run-replay", map[string]any{
		"policy": draft, "downstream_id": dsFilter,
	})
	respDS := decodeReplayResponse(t, recDS)
	if respDS.SampleCount != 10 || respDS.EvaluatedCount != 6 || respDS.SkippedCount != 4 {
		t.Fatalf("downstream filter counts = %d/%d/%d, want 10/6/4", respDS.SampleCount, respDS.EvaluatedCount, respDS.SkippedCount)
	}
	sampleByID(t, respDS, "rp-otherpol-"+suffix)

	// Wider window since_hours=72 picks up the 48h-old sample, limit=1 picks only newest matching row.
	rec72 := f.request(t, http.MethodPost, "/admin/policies/dry-run-replay", map[string]any{
		"policy": draft, "policy_id": polFilter, "since_hours": 72, "limit": 100,
	})
	resp72 := decodeReplayResponse(t, rec72)
	if resp72.SampleCount != 11 || resp72.SinceHours != 72 || resp72.Limit != 100 {
		t.Fatalf("72h window counts = %d want 11 (params %d/%d)", resp72.SampleCount, resp72.SinceHours, resp72.Limit)
	}
	foundOld := false
	for _, s := range resp72.Samples {
		if s.RequestID == "rp-old-"+suffix {
			foundOld = true
		}
	}
	if !foundOld {
		t.Fatal("72h window missing 48h-old sample")
	}
	dsLim := "ds-rp-lim-" + suffix
	limTrace := tr(rpCandidates(u1.ID, "1"), u1.ID)
	insertReplayLog(t, f, "rp-lim-old-"+suffix, baseTime.Add(1*time.Minute), "openai_chat", dsLim, "pol-lim-"+suffix, limTrace, nil)
	insertReplayLog(t, f, "rp-lim-new-"+suffix, baseTime.Add(2*time.Minute), "openai_chat", dsLim, "pol-lim-"+suffix, limTrace, nil)
	recLim := f.request(t, http.MethodPost, "/admin/policies/dry-run-replay", map[string]any{
		"policy": draft, "downstream_id": dsLim, "limit": 1,
	})
	respLim := decodeReplayResponse(t, recLim)
	if respLim.SampleCount != 1 || respLim.EvaluatedCount != 1 || len(respLim.Samples) != 1 || respLim.Samples[0].RequestID != "rp-lim-new-"+suffix {
		t.Fatalf("limit=1 newest sample mismatch: count=%d eval=%d samples=%+v", respLim.SampleCount, respLim.EvaluatedCount, respLim.Samples)
	}

	// Zero matching samples -> 200 with empty non-null samples, zero rates and non-empty limitations.
	recZero := f.request(t, http.MethodPost, "/admin/policies/dry-run-replay", map[string]any{
		"policy": draft, "policy_id": "pol-nonexistent-" + suffix,
	})
	respZero := decodeReplayResponse(t, recZero)
	if respZero.SampleCount != 0 || respZero.EvaluatedCount != 0 || respZero.FirstChangeRate != 0 || respZero.OrderChangeRate != 0 {
		t.Fatalf("zero sample response mismatch: %+v", respZero)
	}
	if respZero.Samples == nil || len(respZero.Samples) != 0 || len(respZero.Limitations) == 0 {
		t.Fatalf("zero sample slices contract violated: %+v", respZero)
	}

	// No-candidate replay (draft only binds Anthropic upstream, history is openai_chat): counted in no_candidate_count and first_changed.
	anthDraft := hardDraft(domain.OrderFailover, &domain.StrategyConfig{MaxAttempts: 1}, uAnth.ID)
	recNC := f.request(t, http.MethodPost, "/admin/policies/dry-run-replay", map[string]any{
		"policy": anthDraft, "policy_id": polFilter, "limit": 100,
	})
	respNC := decodeReplayResponse(t, recNC)
	if respNC.NoCandidateCount != 6 || respNC.FirstChangeRate != 1 {
		// Among the 6 evaluated samples in polFilter none can use uAnth -> all 6 have no replay candidates.
		t.Fatalf("no-candidate replay = noCand=%d firstRate=%v, want 6 and 1.0", respNC.NoCandidateCount, respNC.FirstChangeRate)
	}
	nc1 := sampleByID(t, respNC, "rp-s1-"+suffix)
	if nc1.ReplayError != "no_available_candidates" || nc1.ReplayFirstUpstreamID != "" || len(nc1.ReplayCandidateIDs) != 0 || !nc1.FirstChanged || nc1.OrderChanged {
		t.Fatalf("no-candidate sample fields mismatch: %+v", nc1)
	}

	// Saved policy (policy omitted) + sticky active_upstream_id & round_robin offset from trace.
	savedDraft := hardDraft(domain.OrderFailover, &domain.StrategyConfig{MaxAttempts: 1}, u2.ID, u1.ID)
	savedDraft.Name = "rp-saved-" + suffix
	savedDetail, err := f.store.CreatePolicy(ctx, savedDraft)
	if err != nil {
		t.Fatal(err)
	}
	activeID := u1.ID
	createdAtSticky := time.Now().UTC().Add(-30 * time.Minute).Truncate(time.Second)
	trSticky := trace.Trace{
		Schema:  1,
		Facts:   trace.Facts{Protocol: domain.OpenAIChat},
		Context: trace.Context{ActiveUpstreamID: &activeID},
		Attempts: []trace.Attempt{{
			Seq: 1, Chosen: u1.ID, Selection: trace.Selection{Candidates: rpCandidates(u1.ID, "1", u2.ID, "2")},
		}},
	}
	insertReplayLog(t, f, "rp-sticky-"+suffix, createdAtSticky, "openai_chat", "ds-sticky-"+suffix, savedDetail.ID, rpTraceJSON(t, trSticky), nil)

	// Snapshot baseline counts after ALL fixture rows are inserted and before replay calls run.
	var beforeCursorRows, beforeLogRows int
	if err := f.store.Pool().QueryRow(ctx, `SELECT count(*) FROM policy_cursors`).Scan(&beforeCursorRows); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Pool().QueryRow(ctx, `SELECT count(*) FROM request_logs`).Scan(&beforeLogRows); err != nil {
		t.Fatal(err)
	}
	recSaved := f.request(t, http.MethodPost, "/admin/policies/dry-run-replay", map[string]any{
		"policy_id": savedDetail.ID,
	})
	respSaved := decodeReplayResponse(t, recSaved)
	if respSaved.EvaluatedCount != 1 || respSaved.PolicyMode != domain.OrderFailover {
		t.Fatalf("saved policy replay mismatch: %+v", respSaved)
	}
	// Saved policy order is [u2, u1], history first was u1 -> first_changed=true.
	if !respSaved.Samples[0].FirstChanged || respSaved.Samples[0].ReplayFirstUpstreamID != u2.ID {
		t.Fatalf("saved policy order not applied: %+v", respSaved.Samples[0])
	}

	// Read-only proof: cursor offsets, cursor row count, log row count unchanged; zero HTTP calls to upstreams.
	afterOffset, err := f.store.CurrentOffset(ctx, savedPol.ID, domain.OpenAIChat)
	if err != nil {
		t.Fatal(err)
	}
	if afterOffset != beforeOffset {
		t.Fatalf("cursor offset changed by replay: before=%d after=%d", beforeOffset, afterOffset)
	}
	var afterCursorRows, afterLogRows int
	if err := f.store.Pool().QueryRow(ctx, `SELECT count(*) FROM policy_cursors`).Scan(&afterCursorRows); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Pool().QueryRow(ctx, `SELECT count(*) FROM request_logs`).Scan(&afterLogRows); err != nil {
		t.Fatal(err)
	}
	if afterCursorRows != beforeCursorRows || afterLogRows != beforeLogRows {
		t.Fatalf("row counts changed by replay: cursors %d->%d logs %d->%d", beforeCursorRows, afterCursorRows, beforeLogRows, afterLogRows)
	}
	if got := upstreamCalls.Load(); got != 0 {
		t.Fatalf("replay contacted upstream HTTP %d times, want 0", got)
	}
}

func TestDryRunPolicyReplayRulesTimeAndLimitations(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	suffix := hardMustID(t)
	polFilter := "pol-rprule-" + suffix

	u1, err := f.store.CreateUpstream(ctx, upstreamDraft("rpr-a-"+suffix, domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}
	u2, err := f.store.CreateUpstream(ctx, upstreamDraft("rpr-b-"+suffix, domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}
	// Tag u2 with tier=blue via UpdateUpstream so rule Where.Tags can isolate it.
	upd := upstreamDraft(u2.Name, domain.OpenAIChat)
	upd.Routing.Tags = map[string]string{"tier": "blue"}
	if _, err := f.store.UpdateUpstream(ctx, u2.ID, upd); err != nil {
		t.Fatal(err)
	}

	// Rule matches hour==23 (UTC) AND /max_tokens >= 512. hour must come from row.created_at (2 days ago), not current clock.
	ruleCfg := &domain.StrategyConfig{
		MaxAttempts: 1,
		Rule: &selection.RuleConfig{
			Timezone: "UTC", Unmatched: "all",
			Rules: []selection.Rule{{
				Name: "night-512", Percent: 100,
				When: []selection.Condition{
					{Source: "hour", Op: "eq", Value: 23},
					{Source: "body", Op: "gte", Key: "/max_tokens", Value: 512},
				},
				Where: selection.RuleWhere{Tags: map[string]string{"tier": "blue"}},
			}},
		},
	}
	draft := hardDraft(domain.OrderRuleBased, ruleCfg, u1.ID, u2.ID)

	baseDay := time.Now().UTC().AddDate(0, 0, -2)
	t23 := time.Date(baseDay.Year(), baseDay.Month(), baseDay.Day(), 23, 30, 0, 0, time.UTC)
	t12 := time.Date(baseDay.Year(), baseDay.Month(), baseDay.Day(), 12, 30, 0, 0, time.UTC)
	mkRowTrace := func(stream bool) string {
		return rpTraceJSON(t, trace.Trace{Schema: 1, Facts: trace.Facts{Stream: stream}, Attempts: []trace.Attempt{{
			Seq: 1, Chosen: u1.ID, Selection: trace.Selection{Candidates: rpCandidates(u1.ID, "1", u2.ID, "2")},
		}}})
	}

	// hour=23, max_tokens=1024 -> matches rule -> only u2 survives Where.Tags.
	insertReplayLog(t, f, "rp-rh23-"+suffix, t23, "openai_chat", "", polFilter, mkRowTrace(true),
		map[string]any{"model": "m", "max_tokens": 1024, "messages": "[3 items]"})
	// hour=12, max_tokens=1024 -> hour fails (proves facts.Now = created_at) -> unmatched=all keeps [u1,u2].
	insertReplayLog(t, f, "rp-rh12-"+suffix, t12, "openai_chat", "", polFilter, mkRowTrace(true),
		map[string]any{"model": "m", "max_tokens": 1024})
	// hour=23, max_tokens=100 -> body condition fails -> unmatched=all keeps [u1,u2].
	insertReplayLog(t, f, "rp-rb100-"+suffix, t23, "openai_chat", "", polFilter, mkRowTrace(true),
		map[string]any{"model": "m", "max_tokens": 100})

	rec := f.request(t, http.MethodPost, "/admin/policies/dry-run-replay", map[string]any{
		"policy": draft, "policy_id": polFilter, "since_hours": 24 * 7,
	})
	resp := decodeReplayResponse(t, rec)
	if resp.EvaluatedCount != 3 || resp.SkippedCount != 0 {
		t.Fatalf("rule replay counts = %d/%d, want 3/0 body=%s", resp.EvaluatedCount, resp.SkippedCount, rec.Body.String())
	}
	s23 := sampleByID(t, resp, "rp-rh23-"+suffix)
	if s23.ReplayFirstUpstreamID != u2.ID || !reflect.DeepEqual(s23.ReplayCandidateIDs, []string{u2.ID}) || !s23.FirstChanged || s23.OrderChanged {
		t.Fatalf("hour=23 & max_tokens=1024 must match blue-tag rule -> [u2]: %+v", s23)
	}
	s12 := sampleByID(t, resp, "rp-rh12-"+suffix)
	if s12.ReplayFirstUpstreamID != u1.ID || !reflect.DeepEqual(s12.ReplayCandidateIDs, []string{u1.ID, u2.ID}) || s12.FirstChanged {
		t.Fatalf("hour=12 must NOT match hour==23 rule even if replay runs at 23: %+v", s12)
	}
	sb100 := sampleByID(t, resp, "rp-rb100-"+suffix)
	if sb100.ReplayFirstUpstreamID != u1.ID || len(sb100.ReplayCandidateIDs) != 2 {
		t.Fatalf("max_tokens=100 must NOT match gte 512 rule: %+v", sb100)
	}

	// header/text conditions cannot be satisfied from redacted storage -> rule misses and targeted limitations appear.
	approxDraft := hardDraft(domain.OrderRuleBased, &domain.StrategyConfig{
		MaxAttempts: 1,
		Rule: &selection.RuleConfig{
			Timezone: "UTC", Unmatched: "all",
			Rules: []selection.Rule{{
				Name: "hdr-txt", Percent: 100,
				When: []selection.Condition{
					{Source: "header", Key: "X-Tenant", Op: "eq", Value: "vip"},
					{Source: "text", Op: "contains", Value: "hello"},
					{Source: "stream", Op: "eq", Value: true},
				},
				Where: selection.RuleWhere{Tags: map[string]string{"tier": "blue"}},
			}},
		},
	}, u1.ID, u2.ID)
	recApprox := f.request(t, http.MethodPost, "/admin/policies/dry-run-replay", map[string]any{
		"policy": approxDraft, "policy_id": polFilter, "since_hours": 24 * 7,
	})
	respApprox := decodeReplayResponse(t, recApprox)
	ja := strings.Join(respApprox.Limitations, "|")
	if !strings.Contains(ja, "当前草稿包含 header 条件规则") || !strings.Contains(ja, "当前草稿包含 text 条件规则") {
		t.Fatalf("missing targeted header/text limitations: %s", ja)
	}
	sa := sampleByID(t, respApprox, "rp-rh23-"+suffix)
	if sa.ReplayFirstUpstreamID != u1.ID || len(sa.ReplayCandidateIDs) != 2 {
		t.Fatalf("header/text conditions must evaluate false on empty headers/text: %+v", sa)
	}
}

func TestReplayPureHelpers(t *testing.T) {
	// replayRelativeOrderChanged: relative order on common candidates only.
	cases := []struct {
		name   string
		hist   []string
		replay []string
		want   bool
	}{
		{"identical", []string{"a", "b", "c"}, []string{"a", "b", "c"}, false},
		{"reversed", []string{"a", "b", "c"}, []string{"c", "b", "a"}, true},
		{"subset_same_order_despite_insertions", []string{"a", "c"}, []string{"x", "a", "y", "c", "z"}, false},
		{"subset_changed_order", []string{"x", "c", "a"}, []string{"a", "b", "c"}, true},
		{"single_common_candidate", []string{"a", "z"}, []string{"b", "a"}, false},
		{"no_common_candidate", []string{"x"}, []string{"y", "z"}, false},
		{"empty_replay", []string{"a", "b"}, nil, false},
		{"non_adjacent_swap", []string{"a", "b", "c", "d"}, []string{"d", "b", "c", "a"}, true},
	}
	for _, tc := range cases {
		if got := replayRelativeOrderChanged(tc.hist, tc.replay); got != tc.want {
			t.Fatalf("%s: replayRelativeOrderChanged(%v, %v) = %v, want %v", tc.name, tc.hist, tc.replay, got, tc.want)
		}
	}

	// replayHistoryOrder: sorts by Rank, Chosen precedence, fallback to rank1, dedup, empty UpstreamID skip.
	cands := []trace.Candidate{
		{Rank: 3, UpstreamID: "u3", Name: "three"},
		{Rank: 1, UpstreamID: "u1", Name: "one"},
		{Rank: 2, UpstreamID: "u2", Name: "two"},
		{Rank: 4, UpstreamID: "", Name: "empty"},
		{Rank: 5, UpstreamID: "u1", Name: "dup"},
	}
	ids, names, first, firstName := replayHistoryOrder(trace.Attempt{
		Chosen: "u2", Selection: trace.Selection{Candidates: cands},
	})
	if !reflect.DeepEqual(ids, []string{"u1", "u2", "u3"}) || !reflect.DeepEqual(names, []string{"one", "two", "three"}) {
		t.Fatalf("sorted/deduped ids/names = %v/%v", ids, names)
	}
	if first != "u2" || firstName != "two" {
		t.Fatalf("chosen precedence = %s/%s, want u2/two", first, firstName)
	}
	_, _, first2, firstName2 := replayHistoryOrder(trace.Attempt{Selection: trace.Selection{Candidates: cands}})
	if first2 != "u1" || firstName2 != "one" {
		t.Fatalf("fallback first = %s/%s, want u1/one", first2, firstName2)
	}
	ids3, _, first3, _ := replayHistoryOrder(trace.Attempt{Chosen: "u9"})
	if len(ids3) != 0 || first3 != "u9" {
		t.Fatalf("chosen outside candidates = ids %v first %s", ids3, first3)
	}

	// replayLimitations deterministic conditional hints.
	baseLen := len(replayLimitations(hardDraft(domain.OrderFailover, nil)))
	l1 := replayLimitations(domain.PolicyInput{
		Mode: domain.OrderRuleBased,
		Config: &domain.StrategyConfig{
			Rule: &selection.RuleConfig{
				Rules: []selection.Rule{
					{
						When: []selection.Condition{
							{Source: " text ", Op: "contains", Value: "x"},
							{Source: "HEADER", Key: "X-A"},
						},
					},
				},
			},
		},
	})
	if len(l1) != baseLen+2 || !strings.Contains(l1[baseLen], "header 条件规则") || !strings.Contains(l1[baseLen+1], "text 条件规则") {
		t.Fatalf("conditional limitations = %v", l1[baseLen:])
	}
	l2 := replayLimitations(domain.PolicyInput{
		Mode: domain.OrderRuleBased,
		Config: &domain.StrategyConfig{
			Rule: &selection.RuleConfig{
				Rules: []selection.Rule{
					{When: []selection.Condition{{Source: "protocol"}}},
				},
			},
		},
	})
	if len(l2) != baseLen {
		t.Fatalf("protocol rule must not add conditional limitations: %v", l2)
	}
}
