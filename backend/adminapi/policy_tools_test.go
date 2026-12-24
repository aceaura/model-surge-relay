package adminapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

func hardMustID(t *testing.T) string {
	t.Helper()
	id, err := domain.NewID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func hardHasHan(text string) bool {
	for _, r := range text {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func hardRawRequest(t *testing.T, f *fixture, method, path, rawBody string, bearer *string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(rawBody))
	req.Header.Set("Content-Type", "application/json")
	if bearer != nil {
		req.Header.Set("Authorization", "Bearer "+*bearer)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func hardErrorInfo(t *testing.T, rec *httptest.ResponseRecorder) (code, field, message string) {
	t.Helper()
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Field   string `json:"field"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error body %q: %v", rec.Body.String(), err)
	}
	return body.Error.Code, body.Error.Field, body.Error.Message
}

func hardJSONMap(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("decode JSON object %q: %v", string(data), err)
	}
	return m
}

func hardSortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func hardBindingList(ids ...string) []domain.PolicyUpstreamBindingInput {
	out := make([]domain.PolicyUpstreamBindingInput, 0, len(ids))
	for i, id := range ids {
		out = append(out, domain.PolicyUpstreamBindingInput{UpstreamID: id, Enabled: true, Weight: (i % 3) + 1})
	}
	return out
}

func hardDraft(mode domain.SelectionOrder, cfg *domain.StrategyConfig, upstreamIDs ...string) domain.PolicyInput {
	return domain.PolicyInput{
		Name: "hard-draft", Note: "draft note", Enabled: true, Mode: mode, Config: cfg,
		Upstreams: hardBindingList(upstreamIDs...),
	}
}

func TestHardeningDryRunScoreFallbackAndExclusionContract(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	suffix := hardMustID(t)

	var upstreamHits atomic.Int32
	upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"should-never-be-called"}`))
	}))
	defer upstreamServer.Close()

	newPricedUpstream := func(tag string) domain.Upstream {
		draft := upstreamDraft("score-up-"+tag+"-"+suffix, domain.OpenAIChat)
		draft.BaseURL = upstreamServer.URL
		draft.Routing = domain.UpstreamRouting{Pricing: selection.Pricing{
			Currency: "USD", InputMicrosPerMillion: 1000, OutputMicrosPerMillion: 2000,
		}}
		upstream, err := f.store.CreateUpstream(ctx, draft)
		if err != nil {
			t.Fatal(err)
		}
		return upstream
	}
	u1 := newPricedUpstream("a")
	u2 := newPricedUpstream("b")
	u3 := newPricedUpstream("c")

	runDraft := func(draft domain.PolicyInput, extra map[string]any) map[string]any {
		t.Helper()
		req := map[string]any{"policy": draft, "protocol": domain.OpenAIChat, "seed": 7}
		for k, v := range extra {
			req[k] = v
		}
		rec := f.request(t, http.MethodPost, "/admin/policies/dry-run", req)
		if rec.Code != http.StatusOK {
			t.Fatalf("dry-run mode=%s status=%d body=%s", draft.Mode, rec.Code, rec.Body.String())
		}
		return hardJSONMap(t, rec.Body.Bytes())
	}

	candidatesOf := func(body map[string]any) []any {
		t.Helper()
		list, ok := body["candidates"].([]any)
		if !ok || list == nil {
			t.Fatalf("candidates missing or null: %v", body["candidates"])
		}
		return list
	}

	// failover: score key exists with null value, rank and Chinese reason are populated.
	failoverBody := runDraft(hardDraft(domain.OrderFailover, &domain.StrategyConfig{
		MaxAttempts: 3, RetryOn: domain.DefaultRetryConditions(),
	}, u1.ID, u2.ID), nil)
	failoverCands := candidatesOf(failoverBody)
	if len(failoverCands) != 2 {
		t.Fatalf("failover candidates = %d, want 2", len(failoverCands))
	}
	for i, item := range failoverCands {
		c := item.(map[string]any)
		if scoreVal, ok := c["score"]; !ok || scoreVal != nil {
			t.Fatalf("failover candidate score = %v (present=%v), want explicit null", scoreVal, ok)
		}
		if c["rank"] != float64(i+1) {
			t.Fatalf("failover candidate rank = %v, want %d", c["rank"], i+1)
		}
		if reason, ok := c["reason"].(string); !ok || reason == "" || !hardHasHan(reason) {
			t.Fatalf("failover candidate reason = %v, want Chinese text", c["reason"])
		}
	}
	if scores, ok := failoverBody["scores"].(map[string]any); !ok || scores == nil || len(scores) != 2 {
		t.Fatalf("failover scores = %v", failoverBody["scores"])
	}
	fb, ok := failoverBody["fallback"].(map[string]any)
	if !ok || fb == nil {
		t.Fatalf("failover fallback must be a non-null object, got %v", failoverBody["fallback"])
	}
	if _, ok := fb["used"]; !ok {
		t.Fatalf("fallback object missing used key: %v", fb)
	}

	// cost_first and quota_aware produce non-null scores; adaptive cold candidates without throughput may have score=null (key present).
	scoredModes := []domain.PolicyInput{
		hardDraft(domain.OrderAdaptive, &domain.StrategyConfig{
			MaxAttempts: 3, RetryOn: domain.DefaultRetryConditions(),
			Adaptive: &selection.AdaptiveConfig{MinSamples: 2, HalfLifeSeconds: 60},
		}, u1.ID, u2.ID),
		hardDraft(domain.OrderCostFirst, &domain.StrategyConfig{
			MaxAttempts: 3, RetryOn: domain.DefaultRetryConditions(),
			Cost: &selection.CostConfig{Currency: "USD"},
		}, u1.ID, u2.ID),
		hardDraft(domain.OrderQuotaAware, &domain.StrategyConfig{
			MaxAttempts: 3, RetryOn: domain.DefaultRetryConditions(),
		}, u1.ID, u2.ID),
	}
	for _, draft := range scoredModes {
		body := runDraft(draft, nil)
		cands := candidatesOf(body)
		if len(cands) != 2 {
			t.Fatalf("mode %s candidates = %d, want 2", draft.Mode, len(cands))
		}
		for _, item := range cands {
			c := item.(map[string]any)
			if _, ok := c["score"]; !ok {
				t.Fatalf("mode %s candidate must include score key: %v", draft.Mode, c)
			}
			if c["score"] == nil && draft.Mode != domain.OrderAdaptive {
				t.Fatalf("mode %s candidate score must be non-null: %v", draft.Mode, c)
			}
			if reason, ok := c["reason"].(string); !ok || !hardHasHan(reason) {
				t.Fatalf("mode %s candidate reason not Chinese: %v", draft.Mode, c["reason"])
			}
		}
	}

	// cost_first non-reference currency and unpriced members explain tail placement in Chinese.
	eurDraft := upstreamDraft("score-up-eur-"+suffix, domain.OpenAIChat)
	eurDraft.BaseURL = upstreamServer.URL
	eurDraft.Routing = domain.UpstreamRouting{Pricing: selection.Pricing{
		Currency: "EUR", InputMicrosPerMillion: 1, OutputMicrosPerMillion: 1,
	}}
	uEur, err := f.store.CreateUpstream(ctx, eurDraft)
	if err != nil {
		t.Fatal(err)
	}
	freeDraft := upstreamDraft("score-up-free-"+suffix, domain.OpenAIChat)
	freeDraft.BaseURL = upstreamServer.URL
	uFree, err := f.store.CreateUpstream(ctx, freeDraft)
	if err != nil {
		t.Fatal(err)
	}
	mixedCostBody := runDraft(hardDraft(domain.OrderCostFirst, &domain.StrategyConfig{
		MaxAttempts: 3, RetryOn: domain.DefaultRetryConditions(),
		Cost: &selection.CostConfig{Currency: "USD"},
	}, u1.ID, uEur.ID, uFree.ID), nil)
	mixedByID := map[string]map[string]any{}
	for _, item := range candidatesOf(mixedCostBody) {
		c := item.(map[string]any)
		mixedByID[c["id"].(string)] = c
	}
	if r, _ := mixedByID[u1.ID]["reason"].(string); !strings.Contains(r, "micros（USD）") {
		t.Fatalf("USD candidate reason = %q, want currency unit", r)
	}
	if c := mixedByID[uEur.ID]; c["score"] != nil {
		t.Fatalf("EUR candidate score = %v, want null", c["score"])
	}
	if r, _ := mixedByID[uEur.ID]["reason"].(string); !strings.Contains(r, "EUR") || !strings.Contains(r, "不混算成本") || strings.Contains(r, "按预估请求成本从低到高") {
		t.Fatalf("EUR candidate reason = %q, want non-reference currency explanation", r)
	}
	if r, _ := mixedByID[uFree.ID]["reason"].(string); !strings.Contains(r, "未配置上游定价") || strings.Contains(r, "按预估请求成本从低到高") {
		t.Fatalf("unpriced candidate reason = %q, want missing pricing explanation", r)
	}

	// weighted_random explains weight share and carries a Chinese reason (score key exists).
	wrBody := runDraft(hardDraft(domain.OrderWeightedRandom, &domain.StrategyConfig{
		MaxAttempts: 3, RetryOn: domain.DefaultRetryConditions(),
	}, u1.ID, u2.ID), nil)
	for _, item := range candidatesOf(wrBody) {
		c := item.(map[string]any)
		if _, ok := c["score"]; !ok {
			t.Fatalf("weighted_random candidate missing score key: %v", c)
		}
		reason, _ := c["reason"].(string)
		if !hardHasHan(reason) || !strings.Contains(reason, "权重占比") {
			t.Fatalf("weighted_random reason = %q", reason)
		}
		exp, ok := c["explanation"].(map[string]any)
		if !ok || exp["weight_share"] == nil {
			t.Fatalf("weighted_random explanation missing weight_share: %v", c["explanation"])
		}
	}

	// rule_based unmatched=all -> failover with rule_unmatched reason and Chinese chain labels.
	ruleDraft := hardDraft(domain.OrderRuleBased, &domain.StrategyConfig{
		MaxAttempts: 3, RetryOn: domain.DefaultRetryConditions(),
		Rule: &selection.RuleConfig{
			Unmatched: "all", FallbackOrder: "failover", Timezone: "UTC",
			Rules: []selection.Rule{{
				Name:  "never-match",
				When:  []selection.Condition{{Source: "header", Key: "X-Hard-Never-Present", Op: "exists"}},
				Where: selection.RuleWhere{},
			}},
		},
	}, u1.ID, u2.ID)
	ruleBody := runDraft(ruleDraft, nil)
	ruleFb := ruleBody["fallback"].(map[string]any)
	if ruleFb["used"] != true || ruleFb["order"] != "failover" {
		t.Fatalf("rule fallback = %v", ruleFb)
	}
	if fbReason, ok := ruleFb["reason"].(string); !ok || !strings.Contains(fbReason, "rule_unmatched") {
		t.Fatalf("rule fallback reason = %v, want rule_unmatched", ruleFb["reason"])
	}
	if ruleBody["effective_order"] != "failover" {
		t.Fatalf("rule effective_order = %v, want failover", ruleBody["effective_order"])
	}
	ruleCands := candidatesOf(ruleBody)
	seq, ok := ruleBody["effective_sequence"].([]any)
	if !ok || len(seq) != len(ruleCands) {
		t.Fatalf("effective_sequence mismatch: %v vs %v", ruleBody["effective_sequence"], ruleCands)
	}
	for i, item := range ruleCands {
		c := item.(map[string]any)
		if seq[i] != c["id"] {
			t.Fatalf("effective_sequence[%d] = %v, candidate id = %v", i, seq[i], c["id"])
		}
		reason, _ := c["reason"].(string)
		if !strings.Contains(reason, "经后备排序") || !strings.Contains(reason, "规则未命中") {
			t.Fatalf("rule fallback reason text = %q", reason)
		}
	}

	// session_affinity without session key falls back with session_key_not_found and Chinese labels.
	affDraft := hardDraft(domain.OrderSessionAffinity, &domain.StrategyConfig{
		MaxAttempts: 3, RetryOn: domain.DefaultRetryConditions(),
		Affinity: &selection.AffinityConfig{Headers: []string{"X-Session-ID"}, Fallback: "failover"},
	}, u1.ID, u2.ID)
	affBody := runDraft(affDraft, nil)
	affFb := affBody["fallback"].(map[string]any)
	if affBody["fallback"] == nil || affFb["used"] != true {
		t.Fatalf("affinity fallback = %v", affBody["fallback"])
	}
	if fbReason, ok := affFb["reason"].(string); !ok || !strings.Contains(fbReason, "session_key_not_found") {
		t.Fatalf("affinity fallback reason = %v, want session_key_not_found", affFb["reason"])
	}
	for _, item := range candidatesOf(affBody) {
		reason, _ := item.(map[string]any)["reason"].(string)
		if !strings.Contains(reason, "未找到会话键") || !strings.Contains(reason, "经后备排序") {
			t.Fatalf("affinity fallback reason text = %q", reason)
		}
	}

	// excluded[].reason_label covers binding_disabled and already_tried.
	exDraft := domain.PolicyInput{
		Name: "hard-excluded-draft", Note: "n", Enabled: true, Mode: domain.OrderFailover,
		Upstreams: []domain.PolicyUpstreamBindingInput{
			{UpstreamID: u1.ID, Enabled: true, Weight: 1},
			{UpstreamID: u2.ID, Enabled: false, Weight: 1},
			{UpstreamID: u3.ID, Enabled: true, Weight: 1},
		},
	}
	exBody := runDraft(exDraft, map[string]any{"tried_ids": []string{u3.ID}})
	excluded, ok := exBody["excluded"].([]any)
	if !ok || excluded == nil || len(excluded) != 2 {
		t.Fatalf("excluded = %v, want 2 entries", exBody["excluded"])
	}
	labels := map[string]string{}
	for _, item := range excluded {
		entry := item.(map[string]any)
		reason, _ := entry["reason"].(string)
		label, ok := entry["reason_label"].(string)
		if !ok || label == "" || !hardHasHan(label) {
			t.Fatalf("excluded reason_label invalid: %v", entry)
		}
		labels[reason] = label
	}
	if labels["binding_disabled"] != "成员绑定已停用" || labels["already_tried"] != "本次请求已尝试" {
		t.Fatalf("reason labels mismatch: %v", labels)
	}

	if upstreamHits.Load() != 0 {
		t.Fatalf("dry-run contacted upstream %d times", upstreamHits.Load())
	}
}

func TestHardeningAllDryRunEndpointsAreStrictlyReadOnly(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	suffix := hardMustID(t)

	var upstreamHits atomic.Int32
	upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"upstream"}`))
	}))
	defer upstreamServer.Close()

	mkUpstream := func(tag string) domain.Upstream {
		draft := upstreamDraft("ro-"+tag+"-"+suffix, domain.OpenAIChat)
		draft.BaseURL = upstreamServer.URL
		u, err := f.store.CreateUpstream(ctx, draft)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	u1, u2, u3 := mkUpstream("1"), mkUpstream("2"), mkUpstream("3")

	pRR := createPolicy(t, f, policyInput("rr-ro-"+suffix, domain.OrderRoundRobin, u1, u2, u3))
	pSticky := createPolicy(t, f, policyInput("sticky-ro-"+suffix, domain.OrderStickyFailover, u1, u2))
	dsRR := createDownstream(t, f, "ds-rr-ro-"+suffix, pRR.ID)
	dsSticky := createDownstream(t, f, "ds-sticky-ro-"+suffix, pSticky.ID)

	for i := 0; i < 2; i++ {
		if _, err := f.store.ReserveOffset(ctx, pRR.ID, domain.OpenAIChat); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.store.PinActiveUpstream(ctx, pSticky.ID, domain.OpenAIChat, u2.ID); err != nil {
		t.Fatal(err)
	}

	offsetRR, err := f.store.CurrentOffset(ctx, pRR.ID, domain.OpenAIChat)
	if err != nil {
		t.Fatal(err)
	}
	offsetSticky, err := f.store.CurrentOffset(ctx, pSticky.ID, domain.OpenAIChat)
	if err != nil {
		t.Fatal(err)
	}
	var polUpdatedRR, polUpdatedSticky, pinUpdated time.Time
	if err := f.store.Pool().QueryRow(ctx, `SELECT updated_at FROM policies WHERE id = $1`, pRR.ID).Scan(&polUpdatedRR); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Pool().QueryRow(ctx, `SELECT updated_at FROM policies WHERE id = $1`, pSticky.ID).Scan(&polUpdatedSticky); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Pool().QueryRow(ctx, `SELECT updated_at FROM policy_active_upstreams WHERE policy_id = $1 AND protocol = $2`,
		pSticky.ID, domain.OpenAIChat).Scan(&pinUpdated); err != nil {
		t.Fatal(err)
	}
	countQuery := func(q string) int {
		t.Helper()
		var n int
		if err := f.store.Pool().QueryRow(ctx, q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	cursorRows := countQuery(`SELECT count(*) FROM policy_cursors`)
	revRows := countQuery(`SELECT count(*) FROM policy_revisions`)
	attemptRows := countQuery(`SELECT count(*) FROM request_attempts`)

	rrDraft := policyInput("rr-draft", domain.OrderRoundRobin, u1, u2, u3)
	stickyDraft := policyInput("sticky-draft", domain.OrderStickyFailover, u1, u2)
	// Draft order [u3,u2,u1] at offset 2 gives [u1,u3,u2], while saved [u1,u2,u3] gives [u3,u1,u2].
	compareDraft := domain.PolicyInput{
		Name: "rr-compare-draft", Note: "n", Enabled: true, Mode: domain.OrderRoundRobin,
		Upstreams: []domain.PolicyUpstreamBindingInput{
			{UpstreamID: u3.ID, Enabled: true, Weight: 1},
			{UpstreamID: u2.ID, Enabled: true, Weight: 1},
			{UpstreamID: u1.ID, Enabled: true, Weight: 1},
		},
	}

	for round := 0; round < 2; round++ {
		rec1 := f.request(t, http.MethodPost, "/admin/downstreams/"+dsRR.ID+"/dry-run", map[string]any{"protocol": domain.OpenAIChat})
		if rec1.Code != http.StatusOK {
			t.Fatalf("downstream dry-run 1 = %d %s", rec1.Code, rec1.Body.String())
		}
		b1 := hardJSONMap(t, rec1.Body.Bytes())
		if b1["offset"] != float64(offsetRR) {
			t.Fatalf("downstream round_robin dry-run offset = %v, want %d", b1["offset"], offsetRR)
		}

		rec2 := f.request(t, http.MethodPost, "/admin/downstreams/"+dsSticky.ID+"/dry-run", map[string]any{"protocol": domain.OpenAIChat})
		if rec2.Code != http.StatusOK {
			t.Fatalf("downstream dry-run sticky = %d %s", rec2.Code, rec2.Body.String())
		}
		b2 := hardJSONMap(t, rec2.Body.Bytes())
		if b2["active_upstream_id"] != u2.ID {
			t.Fatalf("downstream sticky dry-run active = %v, want pinned %s", b2["active_upstream_id"], u2.ID)
		}

		rec3 := f.request(t, http.MethodPost, "/admin/policies/dry-run", map[string]any{
			"policy": rrDraft, "protocol": domain.OpenAIChat, "policy_id": pRR.ID,
		})
		if rec3.Code != http.StatusOK {
			t.Fatalf("policy dry-run rr = %d %s", rec3.Code, rec3.Body.String())
		}
		rec4 := f.request(t, http.MethodPost, "/admin/policies/dry-run", map[string]any{
			"policy": stickyDraft, "protocol": domain.OpenAIChat, "policy_id": pSticky.ID,
		})
		if rec4.Code != http.StatusOK {
			t.Fatalf("policy dry-run sticky = %d %s", rec4.Code, rec4.Body.String())
		}

		cmpRec := f.request(t, http.MethodPost, "/admin/policies/dry-run-compare", map[string]any{
			"policy_id": pRR.ID, "protocol": domain.OpenAIChat, "policy": compareDraft,
		})
		if cmpRec.Code != http.StatusOK {
			t.Fatalf("compare rr = %d %s", cmpRec.Code, cmpRec.Body.String())
		}
		cmp := hardJSONMap(t, cmpRec.Body.Bytes())
		if cmp["order_changed"] != true || cmp["first_candidate_changed"] != true {
			t.Fatalf("compare flags = order:%v first:%v", cmp["order_changed"], cmp["first_candidate_changed"])
		}
		for _, key := range []string{"added", "removed", "added_names", "removed_names"} {
			arr, ok := cmp[key].([]any)
			if !ok || arr == nil {
				t.Fatalf("compare %s must be non-null array, got %v", key, cmp[key])
			}
		}
		savedMap := cmp["saved"].(map[string]any)
		draftMap := cmp["draft"].(map[string]any)
		if savedMap["offset"] != draftMap["offset"] || savedMap["active_upstream_id"] != draftMap["active_upstream_id"] {
			t.Fatalf("compare saved/draft cursor context mismatch: saved=%v draft=%v", savedMap["offset"], draftMap["offset"])
		}

		stickyCmpRec := f.request(t, http.MethodPost, "/admin/policies/dry-run-compare", map[string]any{
			"policy_id": pSticky.ID, "protocol": domain.OpenAIChat, "policy": stickyDraft,
		})
		if stickyCmpRec.Code != http.StatusOK {
			t.Fatalf("compare sticky = %d %s", stickyCmpRec.Code, stickyCmpRec.Body.String())
		}
		stickyCmp := hardJSONMap(t, stickyCmpRec.Body.Bytes())
		savedSticky := stickyCmp["saved"].(map[string]any)
		draftSticky := stickyCmp["draft"].(map[string]any)
		if savedSticky["active_upstream_id"] != u2.ID || draftSticky["active_upstream_id"] != u2.ID {
			t.Fatalf("sticky compare must share pinned active id: saved=%v draft=%v", savedSticky["active_upstream_id"], draftSticky["active_upstream_id"])
		}
	}

	if got, err := f.store.CurrentOffset(ctx, pRR.ID, domain.OpenAIChat); err != nil || got != offsetRR {
		t.Fatalf("pRR CurrentOffset after dry-runs = (%d, %v), want %d", got, err, offsetRR)
	}
	if got, err := f.store.CurrentOffset(ctx, pSticky.ID, domain.OpenAIChat); err != nil || got != offsetSticky {
		t.Fatalf("pSticky CurrentOffset after dry-runs = (%d, %v), want %d", got, err, offsetSticky)
	}
	var afterPolRR, afterPolSticky, afterPin time.Time
	if err := f.store.Pool().QueryRow(ctx, `SELECT updated_at FROM policies WHERE id = $1`, pRR.ID).Scan(&afterPolRR); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Pool().QueryRow(ctx, `SELECT updated_at FROM policies WHERE id = $1`, pSticky.ID).Scan(&afterPolSticky); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Pool().QueryRow(ctx, `SELECT updated_at FROM policy_active_upstreams WHERE policy_id = $1 AND protocol = $2`,
		pSticky.ID, domain.OpenAIChat).Scan(&afterPin); err != nil {
		t.Fatal(err)
	}
	if !afterPolRR.Equal(polUpdatedRR) || !afterPolSticky.Equal(polUpdatedSticky) || !afterPin.Equal(pinUpdated) {
		t.Fatalf("dry-run mutated policy or pin updated_at timestamps")
	}
	if got, err := f.store.ActiveUpstream(ctx, pSticky.ID, domain.OpenAIChat); err != nil || got != u2.ID {
		t.Fatalf("ActiveUpstream after dry-runs = (%q, %v), want %q", got, err, u2.ID)
	}
	if got := countQuery(`SELECT count(*) FROM policy_cursors`); got != cursorRows {
		t.Fatalf("policy_cursors row count changed: %d -> %d", cursorRows, got)
	}
	if got := countQuery(`SELECT count(*) FROM policy_revisions`); got != revRows {
		t.Fatalf("policy_revisions row count changed: %d -> %d", revRows, got)
	}
	if got := countQuery(`SELECT count(*) FROM request_attempts`); got != attemptRows {
		t.Fatalf("request_attempts row count changed: %d -> %d", attemptRows, got)
	}
	if upstreamHits.Load() != 0 {
		t.Fatalf("dry-run contacted upstream %d times", upstreamHits.Load())
	}
}

func TestHardeningDryRunValidationAndCompareErrors(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	suffix := hardMustID(t)

	u1, err := f.store.CreateUpstream(ctx, upstreamDraft("val-up1-"+suffix, domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}
	u2, err := f.store.CreateUpstream(ctx, upstreamDraft("val-up2-"+suffix, domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}
	validDraft := hardDraft(domain.OrderFailover, nil, u1.ID, u2.ID)

	cases := []struct {
		name      string
		body      any
		wantField string
	}{
		{
			name: "policy contains persisted id",
			body: map[string]any{
				"protocol": domain.OpenAIChat,
				"policy": map[string]any{
					"id": "forged-id", "name": "draft", "enabled": true, "mode": "failover",
					"upstreams": []any{map[string]any{"upstream_id": u1.ID, "enabled": true}},
				},
			},
			wantField: "body",
		},
		{
			name:      "missing policy",
			body:      map[string]any{"protocol": domain.OpenAIChat},
			wantField: "policy",
		},
		{
			name:      "null policy",
			body:      map[string]any{"policy": nil, "protocol": domain.OpenAIChat},
			wantField: "policy",
		},
		{
			name:      "unknown protocol",
			body:      map[string]any{"policy": validDraft, "protocol": "bogus_protocol"},
			wantField: "protocol",
		},
		{
			name:      "nonexistent upstream",
			body:      map[string]any{"policy": hardDraft(domain.OrderFailover, nil, "no-such-upstream-"+suffix), "protocol": domain.OpenAIChat},
			wantField: "policy.upstreams",
		},
		{
			name:      "enabled empty upstreams",
			body:      map[string]any{"policy": hardDraft(domain.OrderFailover, nil), "protocol": domain.OpenAIChat},
			wantField: "upstreams",
		},
		{
			name:      "non-object body array",
			body:      map[string]any{"policy": validDraft, "protocol": domain.OpenAIChat, "body": []any{1, 2}},
			wantField: "body",
		},
		{
			name:      "non-object body string",
			body:      map[string]any{"policy": validDraft, "protocol": domain.OpenAIChat, "body": "not-a-json-object"},
			wantField: "body",
		},
		{
			name:      "unknown top-level key",
			body:      map[string]any{"policy": validDraft, "protocol": domain.OpenAIChat, "extra_unknown": true},
			wantField: "body",
		},
	}
	for _, tc := range cases {
		rec := f.request(t, http.MethodPost, "/admin/policies/dry-run", tc.body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400 body=%s", tc.name, rec.Code, rec.Body.String())
		}
		code, field, _ := hardErrorInfo(t, rec)
		if code != "invalid_request" || field != tc.wantField {
			t.Fatalf("%s: error = (%s, %s), want (invalid_request, %s)", tc.name, code, field, tc.wantField)
		}
	}

	// Disabled draft with zero members succeeds and returns an empty non-null candidates array.
	disabledEmpty := hardDraft(domain.OrderFailover, nil)
	disabledEmpty.Enabled = false
	recEmpty := f.request(t, http.MethodPost, "/admin/policies/dry-run", map[string]any{
		"policy": disabledEmpty, "protocol": domain.OpenAIChat,
	})
	if recEmpty.Code != http.StatusOK {
		t.Fatalf("disabled empty dry-run = %d %s", recEmpty.Code, recEmpty.Body.String())
	}
	emptyBody := hardJSONMap(t, recEmpty.Body.Bytes())
	if cands, ok := emptyBody["candidates"].([]any); !ok || cands == nil || len(cands) != 0 {
		t.Fatalf("disabled empty candidates = %v, want []", emptyBody["candidates"])
	}

	// All members already tried -> 200 with 0 candidates and selection_error=no_available_upstream.
	recTried := f.request(t, http.MethodPost, "/admin/policies/dry-run", map[string]any{
		"policy": validDraft, "protocol": domain.OpenAIChat, "tried_ids": []string{u1.ID, u2.ID},
	})
	if recTried.Code != http.StatusOK {
		t.Fatalf("all tried dry-run = %d %s", recTried.Code, recTried.Body.String())
	}
	triedBody := hardJSONMap(t, recTried.Body.Bytes())
	if cands, ok := triedBody["candidates"].([]any); !ok || cands == nil || len(cands) != 0 {
		t.Fatalf("all tried candidates = %v, want []", triedBody["candidates"])
	}
	if triedBody["selection_error"] != "no_available_upstream" {
		t.Fatalf("selection_error = %v, want no_available_upstream", triedBody["selection_error"])
	}

	// Compare validation errors and no-draft comparison.
	cmpMissingID := f.request(t, http.MethodPost, "/admin/policies/dry-run-compare", map[string]any{"protocol": domain.OpenAIChat})
	if cmpMissingID.Code != http.StatusBadRequest {
		t.Fatalf("compare missing policy_id = %d %s", cmpMissingID.Code, cmpMissingID.Body.String())
	}
	if _, field, _ := hardErrorInfo(t, cmpMissingID); field != "policy_id" {
		t.Fatalf("compare missing policy_id field = %q, want policy_id", field)
	}
	cmpNotFound := f.request(t, http.MethodPost, "/admin/policies/dry-run-compare", map[string]any{
		"policy_id": "missing-policy-" + suffix, "protocol": domain.OpenAIChat,
	})
	if cmpNotFound.Code != http.StatusNotFound {
		t.Fatalf("compare missing policy status = %d, want 404", cmpNotFound.Code)
	}
	if code, _, _ := hardErrorInfo(t, cmpNotFound); code != "not_found" {
		t.Fatalf("compare missing policy code = %q, want not_found", code)
	}

	p := createPolicy(t, f, policyInput("cmp-saved-"+suffix, domain.OrderFailover, u1, u2))
	sameCmp := f.request(t, http.MethodPost, "/admin/policies/dry-run-compare", map[string]any{
		"policy_id": p.ID, "protocol": domain.OpenAIChat,
	})
	if sameCmp.Code != http.StatusOK {
		t.Fatalf("compare omitted draft = %d %s", sameCmp.Code, sameCmp.Body.String())
	}
	sameBody := hardJSONMap(t, sameCmp.Body.Bytes())
	if sameBody["order_changed"] != false || sameBody["first_candidate_changed"] != false {
		t.Fatalf("compare omitted draft flags = %v / %v", sameBody["order_changed"], sameBody["first_candidate_changed"])
	}
	for _, key := range []string{"added", "removed", "added_names", "removed_names"} {
		if arr, ok := sameBody[key].([]any); !ok || arr == nil || len(arr) != 0 {
			t.Fatalf("compare %s = %v, want []", key, sameBody[key])
		}
	}
	badDraftCmp := f.request(t, http.MethodPost, "/admin/policies/dry-run-compare", map[string]any{
		"policy_id": p.ID, "protocol": domain.OpenAIChat,
		"policy": hardDraft(domain.OrderFailover, nil, "missing-up-"+suffix),
	})
	if badDraftCmp.Code != http.StatusBadRequest {
		t.Fatalf("compare bad draft = %d %s", badDraftCmp.Code, badDraftCmp.Body.String())
	}
	if _, field, _ := hardErrorInfo(t, badDraftCmp); field != "policy.upstreams" {
		t.Fatalf("compare bad draft field = %q, want policy.upstreams", field)
	}
}

func hardPolicyNameSet(t *testing.T, f *fixture) map[string]bool {
	t.Helper()
	rec := f.request(t, http.MethodGet, "/admin/policies", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list policies = %d %s", rec.Code, rec.Body.String())
	}
	body := hardJSONMap(t, rec.Body.Bytes())
	set := map[string]bool{}
	for _, item := range body["policies"].([]any) {
		set[item.(map[string]any)["name"].(string)] = true
	}
	return set
}

func TestHardeningRevisionExportImportHTTPWorkflow(t *testing.T) {
	f := newFixture(t)
	suffix := hardMustID(t)
	secret := "sk-live-hardening-secret-" + suffix

	u1Draft := upstreamDraft("rev-http-u1-"+suffix, domain.OpenAIChat)
	u1Draft.APIKey = stringKey(secret)
	u1, err := f.store.CreateUpstream(context.Background(), u1Draft)
	if err != nil {
		t.Fatal(err)
	}
	u2, err := f.store.CreateUpstream(context.Background(), upstreamDraft("rev-http-u2-"+suffix, domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}

	input := domain.PolicyInput{
		Name: "rev-http-" + suffix, Note: "rev note", Enabled: true, Mode: domain.OrderFailover,
		Config: &domain.StrategyConfig{MaxAttempts: 3, RetryOn: domain.DefaultRetryConditions()},
		Upstreams: []domain.PolicyUpstreamBindingInput{
			{UpstreamID: u1.ID, Enabled: true, Weight: 2},
			{UpstreamID: u2.ID, Enabled: true, Weight: 1},
		},
	}
	createRec := f.request(t, http.MethodPost, "/admin/policies", input)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create policy = %d %s", createRec.Code, createRec.Body.String())
	}
	createMap := hardJSONMap(t, createRec.Body.Bytes())
	createKeys := hardSortedKeys(createMap)
	if createMap["config"] == nil {
		t.Fatalf("expected non-null config in create response: %s", createRec.Body.String())
	}
	p := decodeBody[domain.PolicyDetailRead](t, createRec)

	updateInput := input
	updateInput.Upstreams = []domain.PolicyUpstreamBindingInput{
		{UpstreamID: u2.ID, Enabled: true, Weight: 5},
		{UpstreamID: u1.ID, Enabled: true, Weight: 4},
	}
	if rec := f.request(t, http.MethodPut, "/admin/policies/"+p.ID, updateInput); rec.Code != http.StatusOK {
		t.Fatalf("update policy = %d %s", rec.Code, rec.Body.String())
	}

	listRec := f.request(t, http.MethodGet, "/admin/policies/"+p.ID+"/revisions", nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list revisions = %d %s", listRec.Code, listRec.Body.String())
	}
	listMap := hardJSONMap(t, listRec.Body.Bytes())
	if rawRevs, ok := listMap["revisions"].([]any); !ok || rawRevs == nil || len(rawRevs) != 2 {
		t.Fatalf("revisions list payload = %v", listMap["revisions"])
	}
	listTyped := decodeBody[struct {
		Revisions []domain.PolicyRevision `json:"revisions"`
	}](t, listRec)
	if listTyped.Revisions[0].Revision != 2 || listTyped.Revisions[1].Revision != 1 {
		t.Fatalf("revisions order = %d, %d; want 2, 1", listTyped.Revisions[0].Revision, listTyped.Revisions[1].Revision)
	}

	getRevRec := f.request(t, http.MethodGet, "/admin/policies/"+p.ID+"/revisions/1", nil)
	if getRevRec.Code != http.StatusOK {
		t.Fatalf("get revision = %d %s", getRevRec.Code, getRevRec.Body.String())
	}
	rev1 := decodeBody[domain.PolicyRevision](t, getRevRec)
	if rev1.Revision != 1 || rev1.PolicyID != p.ID || rev1.ID == "" || rev1.Summary == nil || rev1.Snapshot.Name != input.Name {
		t.Fatalf("unexpected revision 1: %+v", rev1)
	}

	notFoundChecks := []*httptest.ResponseRecorder{
		f.request(t, http.MethodGet, "/admin/policies/"+p.ID+"/revisions/99", nil),
		f.request(t, http.MethodGet, "/admin/policies/missing-"+suffix+"/revisions", nil),
		f.request(t, http.MethodPost, "/admin/policies/"+p.ID+"/revisions/99/rollback", nil),
	}
	for i, rec := range notFoundChecks {
		if rec.Code != http.StatusNotFound {
			t.Fatalf("notFoundChecks[%d] = %d %s, want 404", i, rec.Code, rec.Body.String())
		}
		if code, _, _ := hardErrorInfo(t, rec); code != "not_found" {
			t.Fatalf("notFoundChecks[%d] code = %q", i, code)
		}
	}

	badRevChecks := []*httptest.ResponseRecorder{
		f.request(t, http.MethodGet, "/admin/policies/"+p.ID+"/revisions/abc", nil),
		f.request(t, http.MethodPost, "/admin/policies/"+p.ID+"/revisions/abc/rollback", nil),
	}
	for i, rec := range badRevChecks {
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("badRevChecks[%d] = %d, want 400", i, rec.Code)
		}
		if _, field, _ := hardErrorInfo(t, rec); field != "revision" {
			t.Fatalf("badRevChecks[%d] field = %q, want revision", i, field)
		}
	}

	// Rollback response shape must match createPolicy response shape exactly.
	rbRec := f.request(t, http.MethodPost, "/admin/policies/"+p.ID+"/revisions/1/rollback", nil)
	if rbRec.Code != http.StatusOK {
		t.Fatalf("rollback = %d %s", rbRec.Code, rbRec.Body.String())
	}
	if strings.Contains(rbRec.Body.String(), secret) || strings.Contains(rbRec.Body.String(), `"api_key"`) {
		t.Fatalf("rollback response leaked api key: %s", rbRec.Body.String())
	}
	rbMap := hardJSONMap(t, rbRec.Body.Bytes())
	if !reflect.DeepEqual(hardSortedKeys(rbMap), createKeys) {
		t.Fatalf("rollback top-level keys = %v, want %v", hardSortedKeys(rbMap), createKeys)
	}
	rbDetail := decodeBody[domain.PolicyDetailRead](t, rbRec)
	if rbDetail.ID != p.ID || len(rbDetail.Upstreams) != 2 ||
		rbDetail.Upstreams[0].UpstreamID != u1.ID || rbDetail.Upstreams[0].Weight != 2 ||
		rbDetail.Upstreams[1].UpstreamID != u2.ID || rbDetail.Upstreams[1].Weight != 1 ||
		!rbDetail.Upstreams[0].Upstream.APIKeyConfigured {
		t.Fatalf("rollback detail = %+v", rbDetail)
	}
	rbFirstUp := rbMap["upstreams"].([]any)[0].(map[string]any)["upstream"].(map[string]any)
	if rbFirstUp["api_key_configured"] != true {
		t.Fatalf("nested upstream api_key_configured missing: %v", rbFirstUp)
	}
	if _, exists := rbFirstUp["api_key"]; exists {
		t.Fatalf("nested upstream contains api_key key: %v", rbFirstUp)
	}

	listAfterRb := decodeBody[struct {
		Revisions []domain.PolicyRevision `json:"revisions"`
	}](t, f.request(t, http.MethodGet, "/admin/policies/"+p.ID+"/revisions", nil))
	if len(listAfterRb.Revisions) != 3 || listAfterRb.Revisions[0].Revision != 3 ||
		len(listAfterRb.Revisions[0].Summary) == 0 || listAfterRb.Revisions[0].Summary[0] != "回滚到版本 1" {
		t.Fatalf("revisions after rollback = %+v", listAfterRb.Revisions)
	}

	// Export omits api keys and uses upstream_name.
	expRec := f.request(t, http.MethodGet, "/admin/policies/export", nil)
	if expRec.Code != http.StatusOK {
		t.Fatalf("export = %d %s", expRec.Code, expRec.Body.String())
	}
	if !strings.Contains(expRec.Body.String(), `"upstream_name"`) || strings.Contains(expRec.Body.String(), secret) || strings.Contains(expRec.Body.String(), `"api_key"`) {
		t.Fatalf("export body secret leak or missing upstream_name: %s", expRec.Body.String())
	}
	exported := decodeBody[domain.PolicyExport](t, expRec)
	if exported.Version != 1 {
		t.Fatalf("export version = %d, want 1", exported.Version)
	}

	// Import: 2 items (upsert p + insert new policy), items share createPolicy shape.
	impNewName := "imp-new-" + suffix
	importBody := domain.PolicyExport{
		Version: 1,
		Policies: []domain.PolicyExportItem{
			{
				Name: p.Name, Note: "导入更新备注", Enabled: true, Mode: domain.OrderFailover,
				Config: &domain.StrategyConfig{MaxAttempts: 2, RetryOn: domain.DefaultRetryConditions()},
				Upstreams: []domain.PolicyMemberExport{
					{UpstreamName: u1.Name, UpstreamID: "stale-foreign-upstream-id", Enabled: true, Weight: 9},
					{UpstreamName: u2.Name, Enabled: true, Weight: 8},
				},
			},
			{
				Name: impNewName, Note: "brand new", Enabled: true, Mode: domain.OrderFailover,
				Config: &domain.StrategyConfig{MaxAttempts: 2, RetryOn: domain.DefaultRetryConditions()},
				Upstreams: []domain.PolicyMemberExport{
					{UpstreamName: u2.Name, UpstreamID: "another-stale-id", Enabled: true, Weight: 5},
				},
			},
		},
	}
	impRec := f.request(t, http.MethodPost, "/admin/policies/import", importBody)
	if impRec.Code != http.StatusOK {
		t.Fatalf("import = %d %s", impRec.Code, impRec.Body.String())
	}
	if strings.Contains(impRec.Body.String(), secret) || strings.Contains(impRec.Body.String(), `"api_key"`) {
		t.Fatalf("import response leaked api key")
	}
	impMap := hardJSONMap(t, impRec.Body.Bytes())
	if !reflect.DeepEqual(hardSortedKeys(impMap), []string{"imported", "policies"}) {
		t.Fatalf("import top-level keys = %v", hardSortedKeys(impMap))
	}
	if impMap["imported"] != float64(2) {
		t.Fatalf("import imported = %v, want 2", impMap["imported"])
	}
	impPolicies, ok := impMap["policies"].([]any)
	if !ok || impPolicies == nil || len(impPolicies) != 2 {
		t.Fatalf("import policies = %v", impMap["policies"])
	}
	seenExisting, seenNew := false, false
	for _, item := range impPolicies {
		m := item.(map[string]any)
		if !reflect.DeepEqual(hardSortedKeys(m), createKeys) {
			t.Fatalf("import item top-level keys = %v, want %v", hardSortedKeys(m), createKeys)
		}
		firstUp := m["upstreams"].([]any)[0].(map[string]any)
		if _, hasUpID := firstUp["upstream_id"]; !hasUpID {
			t.Fatalf("import item member missing upstream_id: %v", firstUp)
		}
		upObj := firstUp["upstream"].(map[string]any)
		if upObj["api_key_configured"] != true {
			t.Fatalf("import item nested upstream must have api_key_configured=true: %v", upObj)
		}
		switch m["name"] {
		case p.Name:
			seenExisting = true
			if m["id"] != p.ID || m["note"] != "导入更新备注" || firstUp["upstream_id"] != u1.ID || firstUp["weight"] != float64(9) {
				t.Fatalf("upsert item did not update existing policy: %v", m)
			}
		case impNewName:
			seenNew = true
			if firstUp["upstream_id"] != u2.ID {
				t.Fatalf("name-based resolution did not bind u2: %v", firstUp)
			}
		}
	}
	if !seenExisting || !seenNew {
		t.Fatalf("import items missing expected policies: existing=%v new=%v", seenExisting, seenNew)
	}

	// Import validation and atomic rollback.
	versionErr := f.request(t, http.MethodPost, "/admin/policies/import", domain.PolicyExport{Version: 2, Policies: importBody.Policies})
	if versionErr.Code != http.StatusBadRequest {
		t.Fatalf("version 2 import = %d", versionErr.Code)
	}
	if _, field, _ := hardErrorInfo(t, versionErr); field != "version" {
		t.Fatalf("version 2 field = %q, want version", field)
	}
	emptyPoliciesErr := f.request(t, http.MethodPost, "/admin/policies/import", domain.PolicyExport{Version: 1, Policies: []domain.PolicyExportItem{}})
	if emptyPoliciesErr.Code != http.StatusBadRequest {
		t.Fatalf("empty policies import = %d", emptyPoliciesErr.Code)
	}
	if _, field, _ := hardErrorInfo(t, emptyPoliciesErr); field != "policies" {
		t.Fatalf("empty policies field = %q, want policies", field)
	}

	beforeNames := hardPolicyNameSet(t, f)
	partialNameA := "imp-partial-a-" + suffix
	unresolvedRec := f.request(t, http.MethodPost, "/admin/policies/import", domain.PolicyExport{
		Version: 1,
		Policies: []domain.PolicyExportItem{
			{
				Name: partialNameA, Enabled: true, Mode: domain.OrderFailover,
				Upstreams: []domain.PolicyMemberExport{{UpstreamName: u1.Name, Enabled: true, Weight: 1}},
			},
			{
				Name: "imp-partial-bad-" + suffix, Enabled: true, Mode: domain.OrderFailover,
				Upstreams: []domain.PolicyMemberExport{{UpstreamName: "no-such-upstream-999", Enabled: true, Weight: 1}},
			},
		},
	})
	if unresolvedRec.Code != http.StatusBadRequest {
		t.Fatalf("unresolved import = %d %s", unresolvedRec.Code, unresolvedRec.Body.String())
	}
	if _, field, msg := hardErrorInfo(t, unresolvedRec); field != "policies" || !strings.Contains(msg, "no-such-upstream-999") {
		t.Fatalf("unresolved import error = field %q msg %q", field, msg)
	}
	afterNames := hardPolicyNameSet(t, f)
	if len(afterNames) != len(beforeNames) || afterNames[partialNameA] {
		t.Fatalf("unresolved import wrote partial policies: %v", afterNames)
	}

	// Mid-transaction failure (invalid mode on 2nd item) also rolls back the 1st item.
	partialNameC := "imp-partial-c-" + suffix
	midTxBody := map[string]any{
		"version": 1,
		"policies": []any{
			map[string]any{
				"name": partialNameC, "note": "", "enabled": true, "mode": "failover",
				"upstreams": []any{map[string]any{"upstream_name": u1.Name, "enabled": true, "weight": 1}},
			},
			map[string]any{
				"name": "imp-partial-badmode-" + suffix, "note": "", "enabled": true, "mode": "not-a-valid-mode",
				"upstreams": []any{map[string]any{"upstream_name": u1.Name, "enabled": true, "weight": 1}},
			},
		},
	}
	midTxRec := f.request(t, http.MethodPost, "/admin/policies/import", midTxBody)
	if midTxRec.Code != http.StatusBadRequest {
		t.Fatalf("mid-tx import = %d %s", midTxRec.Code, midTxRec.Body.String())
	}
	if _, field, _ := hardErrorInfo(t, midTxRec); field != "mode" {
		t.Fatalf("mid-tx import field = %q, want mode", field)
	}
	afterMidNames := hardPolicyNameSet(t, f)
	if len(afterMidNames) != len(beforeNames) || afterMidNames[partialNameC] {
		t.Fatalf("mid-tx failure wrote partial policies")
	}

	// All 7 new routes require Bearer authentication.
	authRoutes := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/admin/policies/export", ""},
		{http.MethodPost, "/admin/policies/import", `{}`},
		{http.MethodPost, "/admin/policies/dry-run", `{}`},
		{http.MethodPost, "/admin/policies/dry-run-compare", `{}`},
		{http.MethodGet, "/admin/policies/" + p.ID + "/revisions", ""},
		{http.MethodGet, "/admin/policies/" + p.ID + "/revisions/1", ""},
		{http.MethodPost, "/admin/policies/" + p.ID + "/revisions/1/rollback", `{}`},
	}
	wrongToken := "wrong-admin-token"
	for _, route := range authRoutes {
		for _, bearer := range []*string{nil, &wrongToken} {
			rec := hardRawRequest(t, f, route.method, route.path, route.body, bearer)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s %s bearer=%v status = %d, want 401", route.method, route.path, bearer != nil, rec.Code)
			}
			if code, _, _ := hardErrorInfo(t, rec); code != "unauthorized" {
				t.Fatalf("%s %s unauthorized code = %q", route.method, route.path, code)
			}
		}
	}
}

func TestHardeningDownstreamBindingLimitsAndPolicyReferenceHTTP(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	suffix := hardMustID(t)

	u1, err := f.store.CreateUpstream(ctx, upstreamDraft("ds-http-u1-"+suffix, domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}

	polOffInput := policyInput("ds-http-poloff-"+suffix, domain.OrderFailover, u1)
	polOffInput.Enabled = false
	polOff := createPolicy(t, f, polOffInput)
	polOn := createPolicy(t, f, policyInput("ds-http-polon-"+suffix, domain.OrderFailover, u1))

	boundOff := map[string]any{
		"name": "ds-bound-off-" + suffix, "note": "", "enabled": true,
		"policy_id": polOff.ID, "rpm": 50, "max_concurrency": 4,
	}
	createBoundEnabled := f.request(t, http.MethodPost, "/admin/downstreams", boundOff)
	if createBoundEnabled.Code != http.StatusConflict {
		t.Fatalf("bind enabled downstream to disabled policy = %d %s", createBoundEnabled.Code, createBoundEnabled.Body.String())
	}
	if code, field, _ := hardErrorInfo(t, createBoundEnabled); code != "conflict" || field != "policy_id" {
		t.Fatalf("bind error = (%s, %s), want (conflict, policy_id)", code, field)
	}

	boundOff["enabled"] = false
	createDisabled := f.request(t, http.MethodPost, "/admin/downstreams", boundOff)
	if createDisabled.Code != http.StatusCreated {
		t.Fatalf("bind disabled downstream = %d %s", createDisabled.Code, createDisabled.Body.String())
	}
	ds := decodeBody[domain.Downstream](t, createDisabled)
	if ds.RPM != 50 || ds.MaxConcurrency != 4 || ds.PolicyID != polOff.ID || ds.Enabled {
		t.Fatalf("created downstream = %+v", ds)
	}

	getDS := f.request(t, http.MethodGet, "/admin/downstreams/"+ds.ID, nil)
	if getDS.Code != http.StatusOK {
		t.Fatalf("get downstream = %d", getDS.Code)
	}
	getDSMap := hardJSONMap(t, getDS.Body.Bytes())
	if getDSMap["rpm"] != float64(50) || getDSMap["max_concurrency"] != float64(4) {
		t.Fatalf("GET downstream missing rpm/max_concurrency: %v", getDSMap)
	}

	updateBody := map[string]any{
		"name": ds.Name, "note": "updated note", "enabled": false,
		"policy_id": polOff.ID, "rpm": 75, "max_concurrency": 9,
	}
	updateOK := f.request(t, http.MethodPut, "/admin/downstreams/"+ds.ID, updateBody)
	if updateOK.Code != http.StatusOK {
		t.Fatalf("update downstream = %d %s", updateOK.Code, updateOK.Body.String())
	}
	if got := decodeBody[domain.Downstream](t, updateOK); got.RPM != 75 || got.MaxConcurrency != 9 {
		t.Fatalf("updated limits = %+v", got)
	}

	updateBody["enabled"] = true
	enableOnOffPolicy := f.request(t, http.MethodPut, "/admin/downstreams/"+ds.ID, updateBody)
	if enableOnOffPolicy.Code != http.StatusConflict {
		t.Fatalf("enable downstream on disabled policy = %d %s", enableOnOffPolicy.Code, enableOnOffPolicy.Body.String())
	}
	if code, field, _ := hardErrorInfo(t, enableOnOffPolicy); code != "conflict" || field != "policy_id" {
		t.Fatalf("enable error = (%s, %s), want (conflict, policy_id)", code, field)
	}

	limitCases := []struct {
		name      string
		rpm       int
		maxConc   int
		wantField string
	}{
		{"negative rpm", -1, 0, "rpm"},
		{"rpm too high", 1_000_001, 0, "rpm"},
		{"negative max_concurrency", 0, -1, "max_concurrency"},
		{"max_concurrency too high", 0, 100_001, "max_concurrency"},
	}
	for _, tc := range limitCases {
		rec := f.request(t, http.MethodPost, "/admin/downstreams", map[string]any{
			"name": "ds-limit-" + hardMustID(t), "note": "", "enabled": true,
			"policy_id": polOn.ID, "rpm": tc.rpm, "max_concurrency": tc.maxConc,
		})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s create = %d, want 400", tc.name, rec.Code)
		}
		if _, field, _ := hardErrorInfo(t, rec); field != tc.wantField {
			t.Fatalf("%s create field = %q, want %s", tc.name, field, tc.wantField)
		}
		upd := f.request(t, http.MethodPut, "/admin/downstreams/"+ds.ID, map[string]any{
			"name": ds.Name, "note": "", "enabled": false,
			"policy_id": polOff.ID, "rpm": tc.rpm, "max_concurrency": tc.maxConc,
		})
		if upd.Code != http.StatusBadRequest {
			t.Fatalf("%s update = %d, want 400", tc.name, upd.Code)
		}
		if _, field, _ := hardErrorInfo(t, upd); field != tc.wantField {
			t.Fatalf("%s update field = %q, want %s", tc.name, field, tc.wantField)
		}
	}

	// Boundaries rpm=0/max_concurrency=0 and 1_000_000/100_000 are accepted.
	for _, pair := range [][2]int{{0, 0}, {1_000_000, 100_000}} {
		rec := f.request(t, http.MethodPost, "/admin/downstreams", map[string]any{
			"name": "ds-bound-ok-" + hardMustID(t), "note": "", "enabled": true,
			"policy_id": polOn.ID, "rpm": pair[0], "max_concurrency": pair[1],
		})
		if rec.Code != http.StatusCreated {
			t.Fatalf("boundary (%d,%d) create = %d %s", pair[0], pair[1], rec.Code, rec.Body.String())
		}
	}

	missingPolicy := f.request(t, http.MethodPost, "/admin/downstreams", map[string]any{
		"name": "ds-no-policy-" + suffix, "note": "", "enabled": true, "policy_id": "missing-policy-" + suffix,
	})
	if missingPolicy.Code != http.StatusBadRequest {
		t.Fatalf("missing policy create = %d, want 400", missingPolicy.Code)
	}
	if _, field, _ := hardErrorInfo(t, missingPolicy); field != "policy_id" {
		t.Fatalf("missing policy field = %q, want policy_id", field)
	}

	dupName := f.request(t, http.MethodPost, "/admin/downstreams", map[string]any{
		"name": ds.Name, "note": "", "enabled": true, "policy_id": polOn.ID,
	})
	if dupName.Code != http.StatusConflict {
		t.Fatalf("duplicate downstream name = %d, want 409", dupName.Code)
	}
	if _, field, _ := hardErrorInfo(t, dupName); field != "name" {
		t.Fatalf("duplicate name field = %q, want name", field)
	}
	badName := f.request(t, http.MethodPost, "/admin/downstreams", map[string]any{
		"name": "bad name with spaces", "note": "", "enabled": true, "policy_id": polOn.ID,
	})
	if badName.Code != http.StatusBadRequest {
		t.Fatalf("invalid name chars = %d, want 400", badName.Code)
	}
	if _, field, _ := hardErrorInfo(t, badName); field != "name" {
		t.Fatalf("bad name field = %q, want name", field)
	}

	// Policy disable vs delete reference details.
	polRef := createPolicy(t, f, policyInput("ds-ref-pol-"+suffix, domain.OrderFailover, u1))
	dEn := createDownstream(t, f, "ds-ref-en-"+suffix, polRef.ID)
	dDisRec := f.request(t, http.MethodPost, "/admin/downstreams", map[string]any{
		"name": "ds-ref-dis-" + suffix, "note": "", "enabled": false, "policy_id": polRef.ID, "rpm": 10, "max_concurrency": 2,
	})
	if dDisRec.Code != http.StatusCreated {
		t.Fatalf("create disabled downstream = %d %s", dDisRec.Code, dDisRec.Body.String())
	}
	dDis := decodeBody[domain.Downstream](t, dDisRec)

	disableInput := domain.PolicyInput{
		Name: polRef.Name, Note: polRef.Note, Enabled: false, Mode: domain.OrderFailover,
		Upstreams: []domain.PolicyUpstreamBindingInput{{UpstreamID: u1.ID, Enabled: true, Weight: 1}},
	}
	disableBlocked := f.request(t, http.MethodPut, "/admin/policies/"+polRef.ID, disableInput)
	if disableBlocked.Code != http.StatusConflict {
		t.Fatalf("disable referenced policy = %d %s", disableBlocked.Code, disableBlocked.Body.String())
	}
	code, field, _ := hardErrorInfo(t, disableBlocked)
	if code != "conflict" || field != "" {
		t.Fatalf("disable error = code %q field %q", code, field)
	}
	disableMap := hardJSONMap(t, disableBlocked.Body.Bytes())
	errObj := disableMap["error"].(map[string]any)
	details, ok := errObj["details"].(map[string]any)
	if !ok || details == nil {
		t.Fatalf("disable 409 missing error.details: %v", errObj)
	}
	refs, ok := details["downstreams"].([]any)
	if !ok || len(refs) != 1 || refs[0].(map[string]any)["id"] != dEn.ID || refs[0].(map[string]any)["name"] != dEn.Name {
		t.Fatalf("disable details.downstreams = %v, want only enabled %s", details["downstreams"], dEn.ID)
	}

	getPol := f.request(t, http.MethodGet, "/admin/policies/"+polRef.ID, nil)
	if getPol.Code != http.StatusOK || hardJSONMap(t, getPol.Body.Bytes())["enabled"] != true {
		t.Fatalf("policy state changed after rejected disable: %d %s", getPol.Code, getPol.Body.String())
	}

	deleteBlocked := f.request(t, http.MethodDelete, "/admin/policies/"+polRef.ID, nil)
	if deleteBlocked.Code != http.StatusConflict {
		t.Fatalf("delete referenced policy = %d %s", deleteBlocked.Code, deleteBlocked.Body.String())
	}
	delMap := hardJSONMap(t, deleteBlocked.Body.Bytes())
	delRefs := delMap["error"].(map[string]any)["details"].(map[string]any)["downstreams"].([]any)
	if len(delRefs) != 2 {
		t.Fatalf("delete details.downstreams = %v, want both enabled and disabled refs", delRefs)
	}
	delIDs := map[string]bool{}
	for _, r := range delRefs {
		delIDs[r.(map[string]any)["id"].(string)] = true
	}
	if !delIDs[dEn.ID] || !delIDs[dDis.ID] {
		t.Fatalf("delete refs missing expected downstream IDs: %v", delIDs)
	}

	// Disable enabled referencing downstream -> disable policy now succeeds -> delete all -> delete policy.
	disableDS := f.request(t, http.MethodPut, "/admin/downstreams/"+dEn.ID, map[string]any{
		"name": dEn.Name, "note": dEn.Note, "enabled": false, "policy_id": polRef.ID,
	})
	if disableDS.Code != http.StatusOK {
		t.Fatalf("disable referencing downstream = %d %s", disableDS.Code, disableDS.Body.String())
	}
	disablePolicyOK := f.request(t, http.MethodPut, "/admin/policies/"+polRef.ID, disableInput)
	if disablePolicyOK.Code != http.StatusOK {
		t.Fatalf("disable policy after disabling downstreams = %d %s", disablePolicyOK.Code, disablePolicyOK.Body.String())
	}
	if f.request(t, http.MethodDelete, "/admin/downstreams/"+dEn.ID, nil).Code != http.StatusNoContent ||
		f.request(t, http.MethodDelete, "/admin/downstreams/"+dDis.ID, nil).Code != http.StatusNoContent {
		t.Fatal("delete downstreams failed")
	}
	if rec := f.request(t, http.MethodDelete, "/admin/policies/"+polRef.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete unreferenced policy = %d %s", rec.Code, rec.Body.String())
	}
}

func TestCandidateReasonTextCostCurrencyExplanation(t *testing.T) {
	cost := 74.0
	score := 74.0
	cases := []struct {
		name     string
		currency string
		exp      selection.Explanation
		hasExp   bool
		wantAll  []string
		wantNot  string
	}{
		{
			name:     "known cost includes currency",
			currency: "USD",
			exp:      selection.Explanation{Score: &cost, EstimatedCost: &cost, Note: "estimated cost 74 micros (USD)"},
			hasExp:   true,
			wantAll:  []string{"按预估请求成本从低到高，第 3 位", "预估成本 74 micros（USD）"},
		},
		{
			name:     "currency mismatch",
			currency: "EUR",
			exp:      selection.Explanation{Note: "pricing missing or currency does not match reference currency USD"},
			hasExp:   true,
			wantAll:  []string{"定价币种 EUR 与参考币种不一致，不混算成本", "（第 3 位）"},
			wantNot:  "按预估请求成本从低到高",
		},
		{
			name:     "missing pricing",
			currency: "  ",
			exp:      selection.Explanation{Note: "pricing missing or currency does not match reference currency USD"},
			hasExp:   true,
			wantAll:  []string{"未配置上游定价", "（第 3 位）"},
			wantNot:  "按预估请求成本从低到高",
		},
		{
			name:     "overflow",
			currency: "USD",
			exp:      selection.Explanation{Note: "estimated cost overflows uint64 (USD); placed after normal priced candidates"},
			hasExp:   true,
			wantAll:  []string{"超出可比较数值范围", "（第 3 位）"},
			wantNot:  "按预估请求成本从低到高",
		},
		{
			name:     "no reference currency",
			currency: "",
			exp:      selection.Explanation{Note: "no comparable pricing currency available; kept in original tail order"},
			hasExp:   true,
			wantAll:  []string{"候选均无可用定价币种", "（第 3 位）"},
			wantNot:  "按预估请求成本从低到高",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := candidateReasonText("cost_first", "cost_first", 3, tc.currency, tc.exp, tc.hasExp, nil)
			for _, want := range tc.wantAll {
				if !strings.Contains(got, want) {
					t.Fatalf("reason = %q, missing %q", got, want)
				}
			}
			if tc.wantNot != "" && strings.Contains(got, tc.wantNot) {
				t.Fatalf("reason = %q, must not contain %q", got, tc.wantNot)
			}
			if tc.name == "currency mismatch" {
				fbOrder := "cost_first"
				fbReason := "rule_unmatched"
				withFb := candidateReasonText("rule_based", fbOrder, 3, tc.currency, tc.exp, tc.hasExp, &selection.FallbackInfo{
					Used: true, Order: &fbOrder, Reason: &fbReason,
				})
				if !strings.Contains(withFb, "不混算成本") || !strings.Contains(withFb, "经后备排序：规则未命中") {
					t.Fatalf("fallback reason lost detail or chain: %q", withFb)
				}
			}
		})
	}
	nonCost := candidateReasonText("adaptive", "adaptive", 2, "USD", selection.Explanation{Score: &score}, true, nil)
	if !strings.Contains(nonCost, "预估耗时评分 74") || strings.Contains(nonCost, "micros") {
		t.Fatalf("non-cost reason regressed: %q", nonCost)
	}
}
