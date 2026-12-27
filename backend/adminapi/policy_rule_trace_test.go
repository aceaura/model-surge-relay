package adminapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/reqlog"
	"github.com/aceaura/model-surge-relay/backend/selection"
	"github.com/aceaura/model-surge-relay/backend/trace"
)

func TestPolicyDryRunRuleTraceAndNewSources(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	suffix := hardMustID(t)

	mustUpstream := func(name string, proto domain.Protocol) domain.Upstream {
		u, err := f.store.CreateUpstream(ctx, upstreamDraft(name+"-"+suffix, proto))
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	uChat := mustUpstream("rt-chat", domain.OpenAIChat)
	uResp := mustUpstream("rt-resp", domain.OpenAIResponses)
	uAnth := mustUpstream("rt-anth", domain.Anthropic)

	runDraft := func(draft domain.PolicyInput, proto domain.Protocol, reqBody map[string]any) map[string]any {
		t.Helper()
		rec := f.request(t, http.MethodPost, "/admin/policies/dry-run", map[string]any{
			"policy": draft, "protocol": proto, "body": reqBody, "seed": 11,
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("dry-run proto=%s status=%d body=%s", proto, rec.Code, rec.Body.String())
		}
		return hardJSONMap(t, rec.Body.Bytes())
	}
	traceList := func(body map[string]any) []any {
		t.Helper()
		list, ok := body["rule_trace"].([]any)
		if !ok || list == nil {
			t.Fatalf("rule_trace missing or null: %v", body["rule_trace"])
		}
		return list
	}
	entryAt := func(list []any, idx int) map[string]any {
		t.Helper()
		m, ok := list[idx].(map[string]any)
		if !ok {
			t.Fatalf("rule_trace[%d] not object: %v", idx, list[idx])
		}
		return m
	}
	condAt := func(entry map[string]any, idx int) map[string]any {
		t.Helper()
		conds, ok := entry["conditions"].([]any)
		if !ok || idx >= len(conds) {
			t.Fatalf("entry conditions missing index %d: %v", idx, entry)
		}
		return conds[idx].(map[string]any)
	}

	chatCfg := &domain.StrategyConfig{
		MaxAttempts: 2, RetryOn: domain.DefaultRetryConditions(),
		Rule: &selection.RuleConfig{
			Unmatched: "all", FallbackOrder: "failover", Timezone: "UTC",
			Rules: []selection.Rule{
				{Name: "big-out", When: []selection.Condition{{Source: "output_tokens", Op: "gte", Value: 4096}}},
				{Name: "few-msgs", When: []selection.Condition{{Source: "message_count", Op: "lt", Value: 10}}},
			},
		},
	}
	chatDraft := hardDraft(domain.OrderRuleBased, chatCfg, uChat.ID)

	msgs5 := []any{
		map[string]any{"role": "user", "content": "m1"},
		map[string]any{"role": "assistant", "content": "m2"},
		map[string]any{"role": "user", "content": "m3"},
		map[string]any{"role": "assistant", "content": "m4"},
		map[string]any{"role": "user", "content": "m5"},
	}
	body1 := runDraft(chatDraft, domain.OpenAIChat, map[string]any{
		"max_tokens": 1024, "max_completion_tokens": 8192, "messages": msgs5,
	})
	if body1["matched_rule"] != "big-out" {
		t.Fatalf("matched_rule = %v, want big-out", body1["matched_rule"])
	}
	rt1 := traceList(body1)
	if len(rt1) != 2 {
		t.Fatalf("rule_trace len = %d, want 2", len(rt1))
	}
	r0 := entryAt(rt1, 0)
	if r0["outcome"] != "matched" || r0["rule_name"] != "big-out" || r0["reached"] != true || r0["conditions_met"] != true {
		t.Fatalf("trace[0] mismatch: %v", r0)
	}
	c0 := condAt(r0, 0)
	if c0["actual"] != float64(8192) || c0["found"] != true || c0["matched"] != true || c0["reason"] != "matched" {
		t.Fatalf("trace[0].conditions[0] mismatch (max_completion_tokens should win): %v", c0)
	}
	r1 := entryAt(rt1, 1)
	if r1["outcome"] != "not_reached" || r1["reached"] != false || r1["conditions_met"] != true {
		t.Fatalf("trace[1] should be not_reached with independently evaluated conditions_met=true: %v", r1)
	}

	body2 := runDraft(chatDraft, domain.OpenAIChat, map[string]any{
		"max_tokens": 100, "messages": []any{map[string]any{"role": "user", "content": "hi"}},
	})
	if body2["matched_rule"] != "few-msgs" {
		t.Fatalf("matched_rule = %v, want few-msgs", body2["matched_rule"])
	}
	rt2 := traceList(body2)
	if entryAt(rt2, 0)["outcome"] != "condition_not_met" || entryAt(rt2, 1)["outcome"] != "matched" {
		t.Fatalf("rule_trace outcomes for body2 mismatch: %v", rt2)
	}

	body3 := runDraft(chatDraft, domain.OpenAIChat, map[string]any{})
	if body3["matched_rule"] != "" || body3["fallback"].(map[string]any)["used"] != true {
		t.Fatalf("empty body should fall back unmatched=all: matched_rule=%v fallback=%v", body3["matched_rule"], body3["fallback"])
	}
	rt3 := traceList(body3)
	for i := 0; i < 2; i++ {
		e := entryAt(rt3, i)
		if e["outcome"] != "condition_not_met" {
			t.Fatalf("empty body trace[%d] outcome = %v", i, e["outcome"])
		}
		c := condAt(e, 0)
		if c["found"] != false || c["actual"] != nil || c["matched"] != false || c["reason"] != "value_missing" {
			t.Fatalf("empty body trace[%d] cond0 must be missing/false/value_missing: %v", i, c)
		}
	}

	respDraft := hardDraft(domain.OrderRuleBased, &domain.StrategyConfig{
		MaxAttempts: 2, RetryOn: domain.DefaultRetryConditions(),
		Rule: &selection.RuleConfig{
			Unmatched: "reject", FallbackOrder: "failover", Timezone: "UTC",
			Rules: []selection.Rule{
				{Name: "resp-cap", When: []selection.Condition{{Source: "output_tokens", Op: "gte", Value: 2048}}},
				{Name: "single-input", When: []selection.Condition{{Source: "message_count", Op: "eq", Value: 1}}},
			},
		},
	}, uResp.ID)
	bodyResp1 := runDraft(respDraft, domain.OpenAIResponses, map[string]any{
		"input": "hello", "max_output_tokens": 2048, "max_tokens": 99999,
	})
	if bodyResp1["matched_rule"] != "resp-cap" || condAt(entryAt(traceList(bodyResp1), 0), 0)["actual"] != float64(2048) {
		t.Fatalf("openai_responses output_tokens must use max_output_tokens=2048: %v", bodyResp1["rule_trace"])
	}
	bodyResp2 := runDraft(respDraft, domain.OpenAIResponses, map[string]any{
		"input": "hello", "max_output_tokens": 50,
	})
	if bodyResp2["matched_rule"] != "single-input" || condAt(entryAt(traceList(bodyResp2), 1), 0)["actual"] != float64(1) {
		t.Fatalf("openai_responses string input message_count must be 1: %v", bodyResp2["rule_trace"])
	}

	anthDraft := hardDraft(domain.OrderRuleBased, &domain.StrategyConfig{
		MaxAttempts: 2, RetryOn: domain.DefaultRetryConditions(),
		Rule: &selection.RuleConfig{
			Unmatched: "reject", FallbackOrder: "failover", Timezone: "UTC",
			Rules: []selection.Rule{{
				Name: "anth-cap", When: []selection.Condition{{Source: "output_tokens", Op: "eq", Value: 6400}},
			}},
		},
	}, uAnth.ID)
	bodyAnth := runDraft(anthDraft, domain.Anthropic, map[string]any{
		"max_tokens": 6400, "messages": []any{map[string]any{"role": "user", "content": "hi"}},
	})
	if bodyAnth["matched_rule"] != "anth-cap" || condAt(entryAt(traceList(bodyAnth), 0), 0)["actual"] != float64(6400) {
		t.Fatalf("anthropic output_tokens must use max_tokens=6400: %v", bodyAnth["rule_trace"])
	}

	// Non-rule_based modes must not emit rule_trace at all.
	foBody := runDraft(hardDraft(domain.OrderFailover, &domain.StrategyConfig{MaxAttempts: 2, RetryOn: domain.DefaultRetryConditions()}, uChat.ID), domain.OpenAIChat, map[string]any{})
	if _, exists := foBody["rule_trace"]; exists {
		t.Fatalf("failover dry-run must not contain rule_trace key: %v", foBody["rule_trace"])
	}

	// Zero rules under rule_based must emit an empty non-null array.
	zeroBody := runDraft(hardDraft(domain.OrderRuleBased, &domain.StrategyConfig{
		MaxAttempts: 2, RetryOn: domain.DefaultRetryConditions(),
		Rule: &selection.RuleConfig{Unmatched: "all", FallbackOrder: "failover", Rules: []selection.Rule{}},
	}, uChat.ID), domain.OpenAIChat, map[string]any{})
	if zeroList := traceList(zeroBody); len(zeroList) != 0 {
		t.Fatalf("zero-rule trace = %v, want empty array", zeroList)
	}

	// Downstream-scoped dry-run shares executeDryRun and also returns rule_trace.
	pol, err := f.store.CreatePolicy(ctx, hardDraft(domain.OrderRuleBased, chatCfg, uChat.ID))
	if err != nil {
		t.Fatal(err)
	}
	ds, err := f.store.CreateDownstream(ctx, "ds-rt-"+suffix, "", true, pol.ID)
	if err != nil {
		t.Fatal(err)
	}
	recDS := f.request(t, http.MethodPost, "/admin/downstreams/"+ds.ID+"/dry-run", map[string]any{
		"protocol": domain.OpenAIChat, "body": map[string]any{"max_tokens": 9999},
	})
	if recDS.Code != http.StatusOK {
		t.Fatalf("downstream dry-run status=%d body=%s", recDS.Code, recDS.Body.String())
	}
	dsBody := hardJSONMap(t, recDS.Body.Bytes())
	if dsBody["matched_rule"] != "big-out" || len(traceList(dsBody)) != 2 {
		t.Fatalf("downstream dry-run rule_trace mismatch: matched_rule=%v trace=%v", dsBody["matched_rule"], dsBody["rule_trace"])
	}
}

func TestPolicyRuleNewSourceValidationHTTP(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u, err := f.store.CreateUpstream(ctx, upstreamDraft("rt-val-up", domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		cond selection.Condition
		want string
	}{
		{"negative", selection.Condition{Source: "output_tokens", Op: "gte", Value: -5}, "non-negative integer"},
		{"fraction", selection.Condition{Source: "message_count", Op: "eq", Value: 1.5}, "non-negative integer"},
		{"string-num", selection.Condition{Source: "output_tokens", Op: "eq", Value: "4096"}, "non-negative integer"},
		{"bad-op", selection.Condition{Source: "message_count", Op: "contains", Value: 2}, "unsupported condition op"},
		{"empty-in", selection.Condition{Source: "output_tokens", Op: "in", Values: []any{}}, "must not be empty"},
		{"in-negative", selection.Condition{Source: "message_count", Op: "in", Values: []any{1, -1}}, "non-negative integer"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &domain.StrategyConfig{
				MaxAttempts: 2, RetryOn: domain.DefaultRetryConditions(),
				Rule: &selection.RuleConfig{
					Unmatched: "all", FallbackOrder: "failover",
					Rules: []selection.Rule{{Name: "r1", When: []selection.Condition{tc.cond}}},
				},
			}
			draft := hardDraft(domain.OrderRuleBased, cfg, u.ID)
			recDry := f.request(t, http.MethodPost, "/admin/policies/dry-run", map[string]any{
				"policy": draft, "protocol": domain.OpenAIChat,
			})
			if recDry.Code != http.StatusBadRequest {
				t.Fatalf("dry-run expected 400, got %d body=%s", recDry.Code, recDry.Body.String())
			}
			_, field, msg := hardErrorInfo(t, recDry)
			if field != "config.rule" || !strings.Contains(msg, tc.want) {
				t.Fatalf("dry-run field=%q msg=%q, want field=config.rule containing %q", field, msg, tc.want)
			}

			recCreate := f.request(t, http.MethodPost, "/admin/policies", draft)
			if recCreate.Code != http.StatusBadRequest {
				t.Fatalf("create policy expected 400, got %d body=%s", recCreate.Code, recCreate.Body.String())
			}
			_, field2, msg2 := hardErrorInfo(t, recCreate)
			if field2 != "config.rule" || !strings.Contains(msg2, tc.want) {
				t.Fatalf("create field=%q msg=%q, want field=config.rule containing %q", field2, msg2, tc.want)
			}
		})
	}
}

func TestPolicyReplaySupportsNewRuleSources(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	suffix := hardMustID(t)
	polFilter := "pol-rt-replay-" + suffix

	u1, err := f.store.CreateUpstream(ctx, upstreamDraft("rt-rp-a-"+suffix, domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}
	u2, err := f.store.CreateUpstream(ctx, upstreamDraft("rt-rp-b-"+suffix, domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}
	upd := upstreamDraft(u2.Name, domain.OpenAIChat)
	upd.Routing.Tags = map[string]string{"tier": "blue"}
	if _, err := f.store.UpdateUpstream(ctx, u2.ID, upd); err != nil {
		t.Fatal(err)
	}

	mkTrace := func(declaredOut int64) string {
		return rpTraceJSON(t, trace.Trace{
			Schema: 1,
			Facts:  trace.Facts{Protocol: domain.OpenAIChat, DeclaredOutputTokens: declaredOut},
			Attempts: []trace.Attempt{{
				Seq: 1, Chosen: u1.ID, Selection: trace.Selection{Candidates: rpCandidates(u1.ID, "1", u2.ID, "2")},
			}},
		})
	}
	redactedBody := func(raw string) any {
		t.Helper()
		red := reqlog.RedactRequest([]byte(raw))
		var m map[string]any
		if err := json.Unmarshal(red, &m); err != nil {
			t.Fatalf("decode redacted body %s: %v", string(red), err)
		}
		return m
	}

	createdAt := time.Now().UTC().Add(-10 * time.Minute)
	// Row A: 8192 declared output tokens + 3 messages -> matches rule -> only u2 (tier=blue).
	insertReplayLog(t, f, "rt-rp-a-"+suffix, createdAt, "openai_chat", "", polFilter, mkTrace(8192),
		redactedBody(`{"model":"m","messages":[{"role":"user","content":"1"},{"role":"assistant","content":"2"},{"role":"user","content":"3"}]}`))
	// Row B: 8192 output tokens but 1 message ("[1 item]" singular placeholder) -> message_count != 3 -> unmatched.
	insertReplayLog(t, f, "rt-rp-b-"+suffix, createdAt.Add(-time.Minute), "openai_chat", "", polFilter, mkTrace(8192),
		redactedBody(`{"model":"m","messages":[{"role":"user","content":"only"}]}`))
	// Row C: 3 messages but only 100 output tokens -> output_tokens condition fails -> unmatched.
	insertReplayLog(t, f, "rt-rp-c-"+suffix, createdAt.Add(-2*time.Minute), "openai_chat", "", polFilter, mkTrace(100),
		redactedBody(`{"model":"m","messages":[{"role":"user","content":"1"},{"role":"assistant","content":"2"},{"role":"user","content":"3"}]}`))

	draft := hardDraft(domain.OrderRuleBased, &domain.StrategyConfig{
		MaxAttempts: 2, RetryOn: domain.DefaultRetryConditions(),
		Rule: &selection.RuleConfig{
			Unmatched: "all", FallbackOrder: "failover", Timezone: "UTC",
			Rules: []selection.Rule{{
				Name: "out-and-count",
				When: []selection.Condition{
					{Source: "output_tokens", Op: "gte", Value: 8000},
					{Source: "message_count", Op: "eq", Value: 3},
				},
				Where: selection.RuleWhere{Tags: map[string]string{"tier": "blue"}},
			}},
		},
	}, u1.ID, u2.ID)

	resp := decodeReplayResponse(t, f.request(t, http.MethodPost, "/admin/policies/dry-run-replay", map[string]any{
		"policy": draft, "policy_id": polFilter, "since_hours": 24,
	}))
	if resp.EvaluatedCount != 3 || resp.SkippedCount != 0 {
		t.Fatalf("replay counts = %d/%d, want 3/0", resp.EvaluatedCount, resp.SkippedCount)
	}
	sa := sampleByID(t, resp, "rt-rp-a-"+suffix)
	if sa.ReplayFirstUpstreamID != u2.ID || !sa.FirstChanged {
		t.Fatalf("row A must match output_tokens+message_count and pick u2: %+v", sa)
	}
	sb := sampleByID(t, resp, "rt-rp-b-"+suffix)
	if sb.ReplayFirstUpstreamID != u1.ID || sb.FirstChanged {
		t.Fatalf("row B ([1 item] singular -> 1 != 3) must not match: %+v", sb)
	}
	sc := sampleByID(t, resp, "rt-rp-c-"+suffix)
	if sc.ReplayFirstUpstreamID != u1.ID || sc.FirstChanged {
		t.Fatalf("row C (output 100 < 8000) must not match: %+v", sc)
	}
}
