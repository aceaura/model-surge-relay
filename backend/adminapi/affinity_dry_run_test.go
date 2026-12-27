package adminapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/affinitypin"
	"github.com/aceaura/model-surge-relay/backend/cache"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/gateway"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

func createAffinityUpstream(t *testing.T, f *fixture, name string) domain.Upstream {
	t.Helper()
	rec := f.request(t, http.MethodPost, "/admin/upstreams", upstreamDraft(name, domain.OpenAIChat))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create upstream %s = %d %s", name, rec.Code, rec.Body.String())
	}
	read := decodeBody[domain.UpstreamRead](t, rec)
	return domain.Upstream{ID: read.ID, Name: read.Name}
}

func affinityDryRunFixture(t *testing.T) (*fixture, cache.Backend) {
	t.Helper()
	backend := testenv.RedisRequired(t)
	f := newFixture(t)
	f.handler = (&Server{
		Store: f.store, Runtime: f.runtime, AdminKey: "admin-secret",
		AffinityPins: affinitypin.New(backend),
	}).Handler()
	return f, backend
}

func runDownstreamDryRun(t *testing.T, f *fixture, downstreamID string, req map[string]any) (map[string]any, string) {
	t.Helper()
	if _, ok := req["protocol"]; !ok {
		req["protocol"] = domain.OpenAIChat
	}
	rec := f.request(t, http.MethodPost, "/admin/downstreams/"+downstreamID+"/dry-run", req)
	if rec.Code != http.StatusOK {
		t.Fatalf("downstream dry-run = %d %s", rec.Code, rec.Body.String())
	}
	return hardJSONMap(t, rec.Body.Bytes()), rec.Body.String()
}

func candidateIDsFromDryRun(t *testing.T, m map[string]any) []string {
	t.Helper()
	raw, ok := m["candidates"].([]any)
	if !ok {
		t.Fatalf("candidates field missing or wrong type: %T", m["candidates"])
	}
	ids := make([]string, 0, len(raw))
	for _, item := range raw {
		obj, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("candidate item type %T", item)
		}
		id, _ := obj["id"].(string)
		ids = append(ids, id)
	}
	return ids
}

func redisPinTTL(t *testing.T, backend cache.Backend, key string) int64 {
	t.Helper()
	res, err := cache.Eval(context.Background(), backend, `return redis.call('TTL', KEYS[1])`, []string{key})
	if err != nil {
		t.Fatalf("TTL eval: %v", err)
	}
	ttl, ok := res.(int64)
	if !ok {
		t.Fatalf("TTL result type %T", res)
	}
	return ttl
}

func TestAffinityDryRunPrefixHashPinReadOnlyAndCursor(t *testing.T) {
	f, backend := affinityDryRunFixture(t)
	ctx := context.Background()
	uA := createAffinityUpstream(t, f, "aff-a")
	uB := createAffinityUpstream(t, f, "aff-b")
	uC := createAffinityUpstream(t, f, "aff-c")

	pinEnabled := true
	aff := &selection.AffinityConfig{
		Fallback: "failover", AutoPrefixHash: true,
		MinPrefixChars: 100, MaxPrefixChars: 8192, IdleTTLSeconds: 300,
		PinEnabled: &pinEnabled,
	}
	input := policyInput("aff-pin-policy", domain.OrderSessionAffinity, uA, uB, uC)
	input.Config = &domain.StrategyConfig{MaxAttempts: 2, RetryOn: []domain.RetryCondition{domain.RetryStatus5xx}, Affinity: aff}
	detail := createPolicy(t, f, input)
	if detail.Config == nil || detail.Config.Affinity == nil || !detail.Config.Affinity.PinEnabledEffective() {
		t.Fatalf("persisted policy must keep affinity pin_enabled=true: %+v", detail.Config)
	}
	ds := createDownstream(t, f, "aff-pin-ds", detail.ID)

	systemText := strings.Repeat("前缀亲和稳定系统提示段落。", 20)
	bodyMap := map[string]any{
		"model": "public",
		"messages": []any{
			map[string]any{"role": "system", "content": systemText},
			map[string]any{"role": "user", "content": "早期问题一"},
			map[string]any{"role": "assistant", "content": "早期回答一"},
			map[string]any{"role": "user", "content": "本次增量问题"},
		},
	}
	bodyBytes, err := json.Marshal(bodyMap)
	if err != nil {
		t.Fatal(err)
	}
	facts := gateway.BuildRequestFacts(bodyBytes, domain.OpenAIChat, false, http.Header{}, detail.Config.Affinity)
	if facts.SessionKeySource != selection.AffinityKeySourcePrefixHash || !strings.HasPrefix(facts.SessionKey, "pfx:") {
		t.Fatalf("expected derived prefix_hash session key, got %+v", facts)
	}

	// Advance PG cursor so NeedsOffset=false is observable (offset stays 0 in response and PG cursor untouched).
	if _, err := f.store.ReserveOffset(ctx, detail.ID, domain.OpenAIChat); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ReserveOffset(ctx, detail.ID, domain.OpenAIChat); err != nil {
		t.Fatal(err)
	}
	beforeOffset, err := f.store.CurrentOffset(ctx, detail.ID, domain.OpenAIChat)
	if err != nil || beforeOffset != 2 {
		t.Fatalf("expected seeded cursor offset 2, got %d err=%v", beforeOffset, err)
	}

	m1, raw1 := runDownstreamDryRun(t, f, ds.ID, map[string]any{
		"protocol": domain.OpenAIChat, "body": bodyMap, "seed": 7,
	})
	if m1["affinity_key_source"] != selection.AffinityKeySourcePrefixHash {
		t.Fatalf("affinity_key_source = %v, want prefix_hash", m1["affinity_key_source"])
	}
	if m1["session_key_found"] != true || m1["affinity_pin_enabled"] != true || m1["affinity_pin_hit"] != false {
		t.Fatalf("unexpected prefix dry-run flags: source=%v found=%v pinEnabled=%v pinHit=%v",
			m1["affinity_key_source"], m1["session_key_found"], m1["affinity_pin_enabled"], m1["affinity_pin_hit"])
	}
	keyHash, _ := m1["affinity_key_hash"].(string)
	if len(keyHash) != 12 {
		t.Fatalf("affinity_key_hash = %q, want 12 hex chars", keyHash)
	}
	if _, err := hex.DecodeString(keyHash); err != nil {
		t.Fatalf("affinity_key_hash not hex: %q", keyHash)
	}
	if strings.Contains(raw1, systemText[:20]) || strings.Contains(raw1, facts.SessionKey) {
		t.Fatal("dry-run response must not leak prompt prefix plaintext or full session key")
	}
	traceObj := m1["trace"].(map[string]any)
	traceFacts := traceObj["facts"].(map[string]any)
	if traceFacts["session_key_found"] != true {
		t.Fatalf("trace.facts.session_key_found must be true for prefix hash: %v", traceFacts)
	}
	if m1["offset"] != float64(0) {
		t.Fatalf("derived session key must make NeedsOffset=false (offset 0), got %v", m1["offset"])
	}
	if afterOffset, _ := f.store.CurrentOffset(ctx, detail.ID, domain.OpenAIChat); afterOffset != beforeOffset {
		t.Fatalf("dry-run must not advance PG cursor: before=%d after=%d", beforeOffset, afterOffset)
	}

	// Establish pin to an upstream that is NOT the current rendezvous first.
	baseIDs := candidateIDsFromDryRun(t, m1)
	if len(baseIDs) != 3 {
		t.Fatalf("expected 3 candidates, got %v", baseIDs)
	}
	targetID := baseIDs[1]
	pinKey := affinitypin.Key(detail.ID, ds.ID, true, facts.SessionKey)
	t.Cleanup(func() { _ = backend.Del(context.Background(), pinKey) })
	pins := affinitypin.New(backend)
	pins.EstablishOrTouch(ctx, pinKey, targetID, 300*time.Second)
	ttlBefore := redisPinTTL(t, backend, pinKey)

	// Different tail message with same stable prefix resolves to the same session key and hits the pin.
	bodyMap2 := map[string]any{
		"model": "public",
		"messages": []any{
			map[string]any{"role": "system", "content": systemText},
			map[string]any{"role": "user", "content": "早期问题一"},
			map[string]any{"role": "assistant", "content": "早期回答一"},
			map[string]any{"role": "user", "content": "完全不一样的下一次增量问题"},
		},
	}
	m2, raw2 := runDownstreamDryRun(t, f, ds.ID, map[string]any{
		"protocol": domain.OpenAIChat, "body": bodyMap2, "seed": 7,
	})
	if m2["affinity_key_hash"] != keyHash {
		t.Fatalf("same prefix with different tail must produce identical key hash: %v vs %v", m2["affinity_key_hash"], keyHash)
	}
	if m2["affinity_pin_hit"] != true || m2["affinity_pinned_upstream_id"] != targetID {
		t.Fatalf("expected pin hit on %s, got pinHit=%v pinned=%v", targetID, m2["affinity_pin_hit"], m2["affinity_pinned_upstream_id"])
	}
	pinnedIDs := candidateIDsFromDryRun(t, m2)
	if len(pinnedIDs) == 0 || pinnedIDs[0] != targetID {
		t.Fatalf("pinned upstream must be first candidate: %v", pinnedIDs)
	}
	// Relative rendezvous order of remaining candidates unchanged.
	wantRest := make([]string, 0, 2)
	for _, id := range baseIDs {
		if id != targetID {
			wantRest = append(wantRest, id)
		}
	}
	for i := 1; i < len(pinnedIDs); i++ {
		if pinnedIDs[i] != wantRest[i-1] {
			t.Fatalf("non-pinned candidates relative order changed: got %v want rest %v", pinnedIDs, wantRest)
		}
	}
	if strings.Contains(raw2, systemText[:20]) {
		t.Fatal("dry-run response leaked prefix plaintext")
	}
	ttlAfter := redisPinTTL(t, backend, pinKey)
	if ttlAfter > ttlBefore || ttlAfter <= 0 {
		t.Fatalf("dry-run must not refresh Redis pin TTL: before=%d after=%d", ttlBefore, ttlAfter)
	}
	afterOffset, _ := f.store.CurrentOffset(ctx, detail.ID, domain.OpenAIChat)
	if afterOffset != beforeOffset {
		t.Fatalf("pin-hit dry-run must not advance PG cursor: before=%d after=%d", beforeOffset, afterOffset)
	}

	// Pin pointing at a non-member upstream must NOT report pin_hit and must leave order untouched.
	nonMemberBase, _ := runDownstreamDryRun(t, f, ds.ID, map[string]any{
		"headers": map[string]string{"x-session-id": "non-member-session"},
		"body":    bodyMap2,
		"seed":    7,
	})
	nonMemberBaseIDs := candidateIDsFromDryRun(t, nonMemberBase)
	nonMemberPinKey := affinitypin.Key(detail.ID, ds.ID, true, "non-member-session")
	t.Cleanup(func() { _ = backend.Del(context.Background(), nonMemberPinKey) })
	if err := backend.Set(ctx, nonMemberPinKey, []byte("non-member-upstream-id"), 5*time.Minute); err != nil {
		t.Fatalf("seed non-member pin: %v", err)
	}
	mNonMember, _ := runDownstreamDryRun(t, f, ds.ID, map[string]any{
		"headers": map[string]string{"x-session-id": "non-member-session"},
		"body":    bodyMap2,
		"seed":    7,
	})
	if mNonMember["affinity_pin_enabled"] != true || mNonMember["affinity_pin_hit"] != false {
		t.Fatalf("non-member pin must have pin_enabled=true and pin_hit=false, got %v %v", mNonMember["affinity_pin_enabled"], mNonMember["affinity_pin_hit"])
	}
	if mNonMember["affinity_pinned_upstream_id"] != "non-member-upstream-id" {
		t.Fatalf("non-member pin target not surfaced: %v", mNonMember["affinity_pinned_upstream_id"])
	}
	nonMemberIDs := candidateIDsFromDryRun(t, mNonMember)
	if strings.Join(nonMemberIDs, ",") != strings.Join(nonMemberBaseIDs, ",") {
		t.Fatalf("non-member pin must not reorder candidates: got %v want %v", nonMemberIDs, nonMemberBaseIDs)
	}
}

func TestAffinityDryRunKeySourcePriorityFallbackAndValidation(t *testing.T) {
	f, _ := affinityDryRunFixture(t)
	uA := createAffinityUpstream(t, f, "src-a")
	uB := createAffinityUpstream(t, f, "src-b")

	aff := &selection.AffinityConfig{
		Headers: []string{"x-explicit-session"}, BodyPaths: []string{"/metadata/conv"},
		Fallback: "failover", AutoPrefixHash: true, MinPrefixChars: 100, PinEnabled: boolPtrAdmin(true),
	}
	input := policyInput("aff-source-policy", domain.OrderSessionAffinity, uA, uB)
	input.Config = &domain.StrategyConfig{MaxAttempts: 2, RetryOn: []domain.RetryCondition{domain.RetryStatus5xx}, Affinity: aff}
	detail := createPolicy(t, f, input)
	ds := createDownstream(t, f, "aff-source-ds", detail.ID)

	longSystem := strings.Repeat("稳定系统提示内容块。", 30)
	baseMessages := func() []any {
		return []any{
			map[string]any{"role": "system", "content": longSystem},
			map[string]any{"role": "user", "content": "问题一"},
			map[string]any{"role": "assistant", "content": "回答一"},
			map[string]any{"role": "user", "content": "问题二"},
		}
	}

	// 1. Explicit header beats default x-user-id and prefix hash.
	mExpHeader, _ := runDownstreamDryRun(t, f, ds.ID, map[string]any{
		"headers": map[string]string{"x-explicit-session": " exp-session-1 ", "x-user-id": "default-user"},
		"body":    map[string]any{"model": "public", "messages": baseMessages()},
	})
	if mExpHeader["affinity_key_source"] != selection.AffinityKeySourceExplicit {
		t.Fatalf("expected explicit source for configured header, got %v", mExpHeader["affinity_key_source"])
	}
	digest := sha256.Sum256([]byte("exp-session-1"))
	if mExpHeader["affinity_key_hash"] != hex.EncodeToString(digest[:])[:12] {
		t.Fatalf("explicit header key hash mismatch: %v", mExpHeader["affinity_key_hash"])
	}

	// 2. Explicit body_paths beats default x-user-id header.
	mExpBody, _ := runDownstreamDryRun(t, f, ds.ID, map[string]any{
		"headers": map[string]string{"x-user-id": "default-user"},
		"body": map[string]any{
			"model": "public", "metadata": map[string]any{"conv": "conv-777"}, "messages": baseMessages(),
		},
	})
	if mExpBody["affinity_key_source"] != selection.AffinityKeySourceExplicit {
		t.Fatalf("explicit body path must beat default header, got %v", mExpBody["affinity_key_source"])
	}

	// 3. Default header beats prefix hash -> source=default.
	mDefault, _ := runDownstreamDryRun(t, f, ds.ID, map[string]any{
		"headers": map[string]string{"x-user-id": "default-user"},
		"body":    map[string]any{"model": "public", "messages": baseMessages()},
	})
	if mDefault["affinity_key_source"] != selection.AffinityKeySourceDefault || mDefault["session_key_found"] != true {
		t.Fatalf("expected default source from x-user-id, got %v", mDefault["affinity_key_source"])
	}

	// 4. Short prefix without any session field -> source=none, fallback used, NeedsOffset=true (reads current offset).
	if _, err := f.store.ReserveOffset(context.Background(), detail.ID, domain.OpenAIChat); err != nil {
		t.Fatal(err)
	}
	mNone, _ := runDownstreamDryRun(t, f, ds.ID, map[string]any{
		"body": map[string]any{
			"model": "public",
			"messages": []any{
				map[string]any{"role": "system", "content": "很短"},
				map[string]any{"role": "user", "content": "hi"},
			},
		},
	})
	if mNone["affinity_key_source"] != selection.AffinityKeySourceNone || mNone["session_key_found"] != false {
		t.Fatalf("expected none source for short prefix, got source=%v found=%v", mNone["affinity_key_source"], mNone["session_key_found"])
	}
	if mNone["affinity_key_hash"] != "" || mNone["affinity_pin_enabled"] != false || mNone["affinity_pin_hit"] != false {
		t.Fatalf("none source must have empty key hash and disabled pin: %v %v %v",
			mNone["affinity_key_hash"], mNone["affinity_pin_enabled"], mNone["affinity_pin_hit"])
	}
	fb, ok := mNone["fallback"].(map[string]any)
	if !ok || fb["used"] != true || fb["order"] != "failover" {
		t.Fatalf("short prefix must use affinity fallback failover: %+v", mNone["fallback"])
	}
	if mNone["offset"] != float64(0) {
		t.Fatalf("fallback=failover does not need cursor offset (NeedsOffset=false -> 0), got %v", mNone["offset"])
	}
	if off, _ := f.store.CurrentOffset(context.Background(), detail.ID, domain.OpenAIChat); off != 1 {
		t.Fatalf("dry-run must never advance PG cursor (want 1), got %d", off)
	}

	// 5. Out-of-range affinity parameters rejected at policy creation with field config.affinity.
	for _, badAff := range []*selection.AffinityConfig{
		{MinPrefixChars: 10},
		{MinPrefixChars: 5000, MaxPrefixChars: 4000},
		{IdleTTLSeconds: 10},
	} {
		badIn := policyInput("bad-affinity-policy", domain.OrderSessionAffinity, uA)
		badIn.Config = &domain.StrategyConfig{MaxAttempts: 1, Affinity: badAff}
		rec := f.request(t, http.MethodPost, "/admin/policies", badIn)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "config.affinity") {
			t.Fatalf("expected 400 config.affinity for %+v, got %d %s", badAff, rec.Code, rec.Body.String())
		}
	}

	// Non-affinity modes do not emit affinity fields.
	rrIn := policyInput("plain-rr", domain.OrderRoundRobin, uA)
	rr := createPolicy(t, f, rrIn)
	dsRR := createDownstream(t, f, "plain-rr-ds", rr.ID)
	mRR, _ := runDownstreamDryRun(t, f, dsRR.ID, map[string]any{"body": map[string]any{"messages": baseMessages()}})
	if _, exists := mRR["affinity_key_source"]; exists {
		t.Fatal("non-affinity mode must not emit affinity_key_source")
	}
}

func boolPtrAdmin(v bool) *bool { return &v }
