package selection

import (
	"strings"
	"testing"
)

func longPrefixChatBody(systemText, firstUser, tailUser string) map[string]any {
	return map[string]any{
		"model":  "public-model",
		"system": systemText,
		"messages": []any{
			map[string]any{"role": "user", "content": firstUser},
			map[string]any{"role": "assistant", "content": "acknowledged"},
			map[string]any{"role": "user", "content": tailUser},
		},
	}
}

func TestPrefixSessionKeyStableAcrossTailAndVolatileFields(t *testing.T) {
	base := strings.Repeat("系统提示稳定前缀内容。", 20)
	cases := []struct {
		name  string
		proto string
		bodyA map[string]any
		bodyB map[string]any
	}{
		{
			name: "chat_completions", proto: "chat_completions",
			bodyA: longPrefixChatBody(base, "第一轮问题", "尾部增量问题A"),
			bodyB: func() map[string]any {
				b := longPrefixChatBody(base, "第一轮问题", "完全不同的尾部增量问题B")
				b["timestamp"] = "2026-12-25T12:00:00Z"
				b["messages"].([]any)[0].(map[string]any)["timestamp"] = "99999"
				return b
			}(),
		},
		{
			name: "anthropic", proto: "anthropic",
			bodyA: map[string]any{
				"model":  "claude",
				"system": []any{map[string]any{"type": "text", "text": base, "cache_control": map[string]any{"type": "ephemeral"}}},
				"tools": []any{
					map[string]any{"name": "search", "input_schema": map[string]any{"type": "object"}, "cache_control": map[string]any{"type": "ephemeral"}},
				},
				"messages": []any{
					map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": "早期问题"}, map[string]any{"type": "image", "source": map[string]any{"data": "volatile-image-a"}}}},
					map[string]any{"role": "assistant", "content": "早期回答"},
					map[string]any{"role": "user", "content": "尾部问题A"},
				},
			},
			bodyB: map[string]any{
				"model":  "claude",
				"system": []any{map[string]any{"type": "text", "text": base, "cache_control": nil}},
				"tools": []any{
					map[string]any{"name": "search", "input_schema": map[string]any{"type": "object"}},
				},
				"messages": []any{
					map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": "早期问题"}, map[string]any{"type": "image", "source": map[string]any{"data": "different-image-b"}}}},
					map[string]any{"role": "assistant", "content": "早期回答"},
					map[string]any{"role": "user", "content": "另一个完全不同的尾部"},
				},
			},
		},
		{
			name: "responses", proto: "responses",
			bodyA: map[string]any{
				"model":        "gpt",
				"instructions": base,
				"input": []any{
					map[string]any{"role": "user", "content": "稳定输入"},
					map[string]any{"role": "assistant", "content": "稳定回复"},
					map[string]any{"role": "user", "content": "新尾部A"},
				},
			},
			bodyB: map[string]any{
				"model":        "gpt",
				"instructions": base,
				"input": []any{
					map[string]any{"role": "user", "content": "稳定输入"},
					map[string]any{"role": "assistant", "content": "稳定回复"},
					map[string]any{"role": "user", "content": "新尾部B完全不同"},
				},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			keyA, countA, okA := PrefixSessionKey(tc.bodyA, tc.proto, 100, 32768)
			keyB, countB, okB := PrefixSessionKey(tc.bodyB, tc.proto, 100, 32768)
			if !okA || !okB || keyA != keyB {
				t.Fatalf("same prefix with different tail produced different keys: ok=%v/%v keyA=%q keyB=%q", okA, okB, keyA, keyB)
			}
			if countA <= 0 || countA != countB {
				t.Fatalf("unexpected rune counts %d vs %d", countA, countB)
			}
			if strings.Contains(keyA, base[:12]) || !strings.HasPrefix(keyA, "pfx:") {
				t.Fatalf("derived key leaks prefix plaintext or bad format: %q", keyA)
			}
		})
	}
}

func TestPrefixSessionKeyDistinguishesPrefixProtocolAndModel(t *testing.T) {
	stable := strings.Repeat("稳定段落", 50)
	body := longPrefixChatBody(stable, "固定问题", "尾部一")
	key1, _, ok1 := PrefixSessionKey(body, "chat_completions", 100, 32768)
	key2, _, ok2 := PrefixSessionKey(longPrefixChatBody(stable, "不同早期问题", "尾部一"), "chat_completions", 100, 32768)
	if !ok1 || !ok2 || key1 == key2 {
		t.Fatal("different stable prefix must produce different keys")
	}
	chatKey, _, _ := PrefixSessionKey(map[string]any{"model": "m", "system": stable, "messages": []any{"a", "b"}}, "chat_completions", 100, 32768)
	anthKey, _, _ := PrefixSessionKey(map[string]any{"model": "m", "system": stable, "messages": []any{"a", "b"}}, "anthropic", 100, 32768)
	if chatKey == anthKey {
		t.Fatal("different protocols must not share prefix hash")
	}
	m1 := map[string]any{"model": "m1", "system": stable, "messages": []any{"a", "b"}}
	m2 := map[string]any{"model": "m2", "system": stable, "messages": []any{"a", "b"}}
	k1, _, _ := PrefixSessionKey(m1, "chat_completions", 100, 32768)
	k2, _, _ := PrefixSessionKey(m2, "chat_completions", 100, 32768)
	if k1 == k2 {
		t.Fatal("different models must not share prefix hash")
	}
}

func TestPrefixSessionKeyMinThresholdAndMaxRuneTruncation(t *testing.T) {
	shortBody := longPrefixChatBody("短提示", "hi", "tail")
	if key, count, ok := PrefixSessionKey(shortBody, "chat_completions", 4000, 32768); ok || key != "" || count >= 4000 {
		t.Fatalf("short prefix must not produce key: %q count=%d ok=%v", key, count, ok)
	}
	shared := strings.Repeat("前", 300)
	bodyA := longPrefixChatBody(shared, strings.Repeat("甲", 50), "尾A")
	bodyB := longPrefixChatBody(shared, strings.Repeat("甲", 50)+"变化的部分"+strings.Repeat("乙", 50), "尾B")
	keyA, _, okA := PrefixSessionKey(bodyA, "chat_completions", 64, 350)
	keyB, _, okB := PrefixSessionKey(bodyB, "chat_completions", 64, 350)
	if !okA || !okB || keyA != keyB {
		t.Fatal("prefixes identical within max_chars truncation must hash identically")
	}
}

func TestResolveAffinitySessionKeyPriority(t *testing.T) {
	longBody := longPrefixChatBody(strings.Repeat("前缀", 200), "早期", "尾部")
	auto := &AffinityConfig{AutoPrefixHash: true, MinPrefixChars: 100, BodyPaths: []string{"/metadata/conversation"}}

	explicit := ResolveAffinitySessionKey(RequestFacts{
		Protocol: "chat_completions",
		Headers:  map[string]string{"x-user-id": "default-user", "x-explicit": " exp-session "},
		Body:     longBody,
	}, &AffinityConfig{Headers: []string{"x-explicit"}, AutoPrefixHash: true, MinPrefixChars: 100})
	if explicit.SessionKey != "exp-session" || explicit.SessionKeySource != AffinityKeySourceExplicit {
		t.Fatalf("explicit header priority failed: %+v", explicit)
	}

	bodyExplicitOverDefaultHeader := ResolveAffinitySessionKey(RequestFacts{
		Protocol: "chat_completions",
		Headers:  map[string]string{"x-user-id": "default-user"},
		Body:     map[string]any{"metadata": map[string]any{"conversation": "conv-99"}},
	}, &AffinityConfig{BodyPaths: []string{"/metadata/conversation"}})
	if bodyExplicitOverDefaultHeader.SessionKey != "conv-99" || bodyExplicitOverDefaultHeader.SessionKeySource != AffinityKeySourceExplicit {
		t.Fatalf("explicit body path must beat default x-user-id header: %+v", bodyExplicitOverDefaultHeader)
	}

	defaultHeaderBeatsPrefix := ResolveAffinitySessionKey(RequestFacts{
		Protocol: "chat_completions", Headers: map[string]string{"x-session-id": "client-sid"}, Body: longBody,
	}, auto)
	if defaultHeaderBeatsPrefix.SessionKey != "client-sid" || defaultHeaderBeatsPrefix.SessionKeySource != AffinityKeySourceDefault {
		t.Fatalf("default session header must beat prefix hash: %+v", defaultHeaderBeatsPrefix)
	}

	prefix := ResolveAffinitySessionKey(RequestFacts{Protocol: "chat_completions", Body: longBody}, auto)
	if prefix.SessionKeySource != AffinityKeySourcePrefixHash || !strings.HasPrefix(prefix.SessionKey, "pfx:") {
		t.Fatalf("expected prefix_hash source, got %+v", prefix)
	}

	short := ResolveAffinitySessionKey(RequestFacts{
		Protocol: "chat_completions", Body: longPrefixChatBody("短", "a", "b"),
	}, auto)
	if short.SessionKey != "" || short.SessionKeySource != AffinityKeySourceNone {
		t.Fatalf("short prefix without explicit key must be none: %+v", short)
	}

	off := ResolveAffinitySessionKey(RequestFacts{Protocol: "chat_completions", Body: longBody}, &AffinityConfig{})
	if off.SessionKey != "" || off.SessionKeySource != AffinityKeySourceNone {
		t.Fatalf("default config must not derive prefix hash: %+v", off)
	}
}

func TestSelectSessionAffinityResolvesKeyWithoutPrefilledFacts(t *testing.T) {
	candidates := make([]Candidate, 0, 8)
	for _, id := range []string{"u1", "u2", "u3", "u4", "u5", "u6", "u7", "u8"} {
		candidates = append(candidates, Candidate{UpstreamID: id})
	}
	longBody := longPrefixChatBody(strings.Repeat("前缀", 200), "早期", "尾部")
	cfg := &AffinityConfig{
		BodyPaths: []string{"/metadata/conversation"}, Fallback: OrderFailover,
		AutoPrefixHash: true, MinPrefixChars: 100,
	}
	orderIDs := func(res Result) string {
		ids := make([]string, 0, len(res.Candidates))
		for _, c := range res.Candidates {
			ids = append(ids, c.UpstreamID)
		}
		return strings.Join(ids, ",")
	}

	// Explicit body_path beats default x-user-id even when SessionKey was not prefilled.
	withMeta := map[string]any{"metadata": map[string]any{"conversation": "conv-direct-99"}}
	for k, v := range longBody {
		if _, exists := withMeta[k]; !exists {
			withMeta[k] = v
		}
	}
	directBody, err := Select(OrderSessionAffinity, candidates, RequestFacts{
		Protocol: "chat_completions", Headers: map[string]string{"x-user-id": "default-user"}, Body: withMeta,
	}, Options{Affinity: cfg}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	refBody, err := Select(OrderSessionAffinity, candidates, RequestFacts{SessionKey: "conv-direct-99"}, Options{Affinity: cfg}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !directBody.SessionKeyFound || directBody.Fallback.Used || orderIDs(directBody) != orderIDs(refBody) {
		t.Fatalf("direct Select must resolve explicit body path before default header: got %s want %s", orderIDs(directBody), orderIDs(refBody))
	}

	// Default header beats prefix hash when SessionKey was not prefilled.
	directDefault, err := Select(OrderSessionAffinity, candidates, RequestFacts{
		Protocol: "chat_completions", Headers: map[string]string{"x-session-id": "client-direct-sid"}, Body: longBody,
	}, Options{Affinity: cfg}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	refDefault, err := Select(OrderSessionAffinity, candidates, RequestFacts{SessionKey: "client-direct-sid"}, Options{Affinity: cfg}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	refPrefix, err := Select(OrderSessionAffinity, candidates, RequestFacts{Body: longBody}, Options{Affinity: cfg}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if orderIDs(directDefault) != orderIDs(refDefault) || orderIDs(directDefault) == orderIDs(refPrefix) {
		t.Fatalf("direct Select must resolve default header before prefix hash: got %s ref %s prefix %s",
			orderIDs(directDefault), orderIDs(refDefault), orderIDs(refPrefix))
	}
}

func TestAffinityConfigValidationAndClone(t *testing.T) {
	for _, bad := range []AffinityConfig{
		{MinPrefixChars: -1}, {MinPrefixChars: 10}, {MinPrefixChars: 300000},
		{MaxPrefixChars: -1}, {MaxPrefixChars: 10}, {MaxPrefixChars: 2000000},
		{MinPrefixChars: 5000, MaxPrefixChars: 4000},
		{IdleTTLSeconds: -1}, {IdleTTLSeconds: 10}, {IdleTTLSeconds: 100000},
	} {
		if err := bad.Validate(); err == nil {
			t.Fatalf("expected validation error for %+v", bad)
		}
	}
	scopeFalse, pinFalse := false, false
	good := AffinityConfig{
		MinPrefixChars: 100, MaxPrefixChars: 500, IdleTTLSeconds: 120,
		ScopeByDownstream: &scopeFalse, PinEnabled: &pinFalse, AutoPrefixHash: true,
	}
	if err := good.Normalize().Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	if good.ScopeByDownstreamEnabled() || good.PinEnabledEffective() {
		t.Fatal("explicit false flags must be honored")
	}
	cloned := good.Clone()
	*cloned.ScopeByDownstream = true
	*cloned.PinEnabled = true
	if *good.ScopeByDownstream || *good.PinEnabled {
		t.Fatal("Clone must deep copy bool pointers")
	}
	if !(&AffinityConfig{AutoPrefixHash: true}).PinEnabledEffective() || (&AffinityConfig{}).PinEnabledEffective() {
		t.Fatal("PinEnabledEffective default must follow AutoPrefixHash")
	}
}

func TestSelectSessionAffinityPinPromotionAndExplain(t *testing.T) {
	candidates := []Candidate{{UpstreamID: "a"}, {UpstreamID: "b"}, {UpstreamID: "c"}, {UpstreamID: "d"}}
	request := RequestFacts{SessionKey: "pin-session"}
	plain, err := Select(OrderSessionAffinity, candidates, request, Options{Explain: true}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	pinnedID := plain.Candidates[1].UpstreamID
	pinned, err := Select(OrderSessionAffinity, candidates, request, Options{
		Explain: true, PinnedUpstreamID: pinnedID, Affinity: &AffinityConfig{Fallback: OrderFailover},
	}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !pinned.SessionKeyFound || pinned.Candidates[0].UpstreamID != pinnedID {
		t.Fatalf("pinned candidate must be first: %+v", pinned)
	}
	wantRest := []string{}
	for _, c := range plain.Candidates {
		if c.UpstreamID != pinnedID {
			wantRest = append(wantRest, c.UpstreamID)
		}
	}
	for i := 1; i < len(pinned.Candidates); i++ {
		if pinned.Candidates[i].UpstreamID != wantRest[i-1] {
			t.Fatalf("relative rendezvous order not preserved after pin promotion: %+v", pinned.Candidates)
		}
	}
	exp := pinned.Scores[pinnedID]
	if exp.AffinityHit == nil || !*exp.AffinityHit || !strings.Contains(exp.Note, "session pin hit") {
		t.Fatalf("pinned explanation mismatch: %+v", exp)
	}

	// Pinned upstream absent from healthy candidates (cooling/tried/capability): skip cleanly.
	withoutPinned := []Candidate{{UpstreamID: pinnedID + "-other"}}
	for _, c := range candidates {
		if c.UpstreamID != pinnedID {
			withoutPinned = append(withoutPinned, c)
		}
	}
	skipped, err := Select(OrderSessionAffinity, withoutPinned, request, Options{PinnedUpstreamID: pinnedID}, 0, 0)
	if err != nil || len(skipped.Candidates) != len(withoutPinned) || skipped.Candidates[0].UpstreamID == pinnedID {
		t.Fatalf("missing pinned upstream must fall through to healthy candidates: %+v err=%v", skipped, err)
	}

	// Direct selection.Select with AutoPrefixHash and no explicit SessionKey derives prefix key.
	autoRes, err := Select(OrderSessionAffinity, candidates, RequestFacts{
		Protocol: "chat_completions", Body: longPrefixChatBody(strings.Repeat("长系统提示", 80), "问题", "尾"),
	}, Options{Affinity: &AffinityConfig{AutoPrefixHash: true, MinPrefixChars: 100}}, 0, 0)
	if err != nil || !autoRes.SessionKeyFound {
		t.Fatalf("selectSessionAffinity should derive prefix hash when AutoPrefixHash=true: %+v err=%v", autoRes, err)
	}
}
