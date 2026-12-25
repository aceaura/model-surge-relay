package gateway

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/affinitypin"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/proxy"
	"github.com/aceaura/model-surge-relay/backend/selection"
	"github.com/redis/go-redis/v9"
)

func affinityBoolPtr(v bool) *bool { return &v }

func pinTestAffinityConfig(pinEnabled *bool, autoPrefix bool) *domain.StrategyConfig {
	return &domain.StrategyConfig{
		MaxAttempts: 4,
		RetryOn:     []domain.RetryCondition{domain.RetryTransport, domain.RetryStatus5xx, domain.RetryStatus429},
		Affinity: &selection.AffinityConfig{
			Fallback:          "failover",
			AutoPrefixHash:    autoPrefix,
			MinPrefixChars:    100,
			MaxPrefixChars:    8192,
			IdleTTLSeconds:    300,
			ScopeByDownstream: affinityBoolPtr(true),
			PinEnabled:        pinEnabled,
		},
	}
}

func pinTestChatBody(systemText, tail string) string {
	return `{"model":"public","stream":false,"messages":[{"role":"system","content":"` +
		systemText + `"},{"role":"user","content":"早期固定问题"},{"role":"assistant","content":"早期固定回答"},{"role":"user","content":"` + tail + `"}]}`
}

func callGateway(handler http.Handler, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, domain.OpenAIChat.Path(), strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer gateway-secret")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func gatewayServerWithPins(f *fixture, pins *affinitypin.Store) *Server {
	return &Server{
		Store: f.store, Runtime: f.runtime, Settings: f.settingsService,
		Client: proxy.NewClient(2 * time.Second), AffinityPins: pins,
	}
}

func pinKeyForBody(body string, downstream domain.Downstream, cfg *domain.StrategyConfig, t *testing.T) string {
	t.Helper()
	affinity := cfg.Affinity
	facts := BuildRequestFacts([]byte(body), domain.OpenAIChat, false, nil, affinity)
	if affinity.AutoPrefixHash && facts.SessionKeySource != selection.AffinityKeySourcePrefixHash {
		t.Fatalf("expected prefix_hash session source, got %q", facts.SessionKeySource)
	}
	if facts.SessionKey == "" {
		t.Fatal("expected non-empty derived session key for pin test")
	}
	return affinitypin.Key(downstream.PolicyID, downstream.ID, affinity.Normalize().ScopeByDownstreamEnabled(), facts.SessionKey)
}

func TestGatewayAffinityPinCrossInstanceSharedAndOverridesRendezvous(t *testing.T) {
	redisBackend := testenv.RedisRequired(t)
	f := newFixture(t, 5)
	var hitsA, hitsB atomic.Int64
	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitsA.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer srvA.Close()
	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitsB.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer srvB.Close()

	cfg := pinTestAffinityConfig(nil, true) // pin_enabled omitted -> defaults to auto_prefix_hash
	downstream, members := f.routeWithPolicy(t, domain.OrderSessionAffinity, cfg,
		draft("pa", srvA.URL, domain.OpenAIChat), draft("pb", srvB.URL, domain.OpenAIChat))
	uA, uB := members[0], members[1]
	ctx := context.Background()

	redisKey := pinKeyForBody(pinTestChatBody(strings.Repeat("跨实例稳定前缀。", 30), "本次问题"), downstream, cfg, t)
	t.Cleanup(func() { _ = redisBackend.Del(context.Background(), redisKey) })

	replica1 := gatewayServerWithPins(f, affinitypin.New(redisBackend))
	replica2 := gatewayServerWithPins(f, affinitypin.New(redisBackend)) // separate local LRU, shared Redis

	body := pinTestChatBody(strings.Repeat("跨实例稳定前缀。", 30), "本次问题")
	rec1 := callGateway(replica1.Handler(), body)
	if rec1.Code != http.StatusOK {
		t.Fatalf("first request status = %d body=%s", rec1.Code, rec1.Body.String())
	}
	rawPin, err := redisBackend.Get(ctx, redisKey)
	if err != nil {
		t.Fatalf("pin not persisted in Redis after complete 2xx: %v", err)
	}
	firstWinner := string(rawPin)
	if firstWinner != uA.ID && firstWinner != uB.ID {
		t.Fatalf("stored pin value is not an upstream ID: %q", rawPin)
	}
	if (firstWinner == uA.ID && hitsA.Load() != 1) || (firstWinner == uB.ID && hitsB.Load() != 1) {
		t.Fatalf("pin value must match the upstream that actually served 2xx: pin=%s hitsA=%d hitsB=%d", firstWinner, hitsA.Load(), hitsB.Load())
	}

	// Point Redis pin at the OTHER upstream: replica 2 with an independent local LRU must honor Redis pin.
	otherID := uB.ID
	if firstWinner == uB.ID {
		otherID = uA.ID
	}
	if err := redisBackend.Set(ctx, redisKey, []byte(otherID), 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	beforeA, beforeB := hitsA.Load(), hitsB.Load()
	rec2 := callGateway(replica2.Handler(), pinTestChatBody(strings.Repeat("跨实例稳定前缀。", 30), "不同尾消息"))
	if rec2.Code != http.StatusOK {
		t.Fatalf("second replica request failed: %d %s", rec2.Code, rec2.Body.String())
	}
	if otherID == uA.ID {
		if hitsA.Load() != beforeA+1 || hitsB.Load() != beforeB {
			t.Fatalf("replica 2 did not honor Redis pin to uA: deltaA=%d deltaB=%d", hitsA.Load()-beforeA, hitsB.Load()-beforeB)
		}
	} else {
		if hitsB.Load() != beforeB+1 || hitsA.Load() != beforeA {
			t.Fatalf("replica 2 did not honor Redis pin to uB: deltaA=%d deltaB=%d", hitsA.Load()-beforeA, hitsB.Load()-beforeB)
		}
	}
}

func TestGatewayAffinityPinCooldownSkipsWithoutOverwriteAndFailovers(t *testing.T) {
	redisBackend := testenv.RedisRequired(t)
	f := newFixture(t, 1) // threshold=1 so one failure cools uA
	var hitsA, hitsB atomic.Int64
	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitsA.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer srvA.Close()
	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitsB.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer srvB.Close()

	cfg := pinTestAffinityConfig(affinityBoolPtr(true), true)
	downstream, members := f.routeWithPolicy(t, domain.OrderSessionAffinity, cfg,
		draft("ca", srvA.URL, domain.OpenAIChat), draft("cb", srvB.URL, domain.OpenAIChat))
	uA := members[0]
	ctx := context.Background()

	cooled := false
	for i := 0; i < 3 && !cooled; i++ {
		_, _ = f.runtime.RecordFailureClass(ctx, uA.ID, domain.Usage{}, domain.AttemptMetrics{}, nil, true, false)
		states, err := f.runtime.States(ctx)
		if err != nil {
			t.Fatal(err)
		}
		cooled = states[uA.ID].CoolingUntil != nil && time.Now().Before(*states[uA.ID].CoolingUntil)
	}
	if !cooled {
		t.Fatal("expected uA to be cooling after failures")
	}

	body := pinTestChatBody(strings.Repeat("冷却顺延前缀。", 30), "用户增量")
	pinKey := pinKeyForBody(body, downstream, cfg, t)
	pins := affinitypin.New(redisBackend)
	t.Cleanup(func() { _ = redisBackend.Del(context.Background(), pinKey) })
	pins.EstablishOrTouch(ctx, pinKey, uA.ID, 5*time.Minute)

	srv := gatewayServerWithPins(f, affinitypin.New(redisBackend))
	rec := callGateway(srv.Handler(), body)
	if rec.Code != http.StatusOK {
		t.Fatalf("request should succeed via healthy fallback candidate: %d %s", rec.Code, rec.Body.String())
	}
	if hitsA.Load() != 0 || hitsB.Load() != 1 {
		t.Fatalf("cooling pinned upstream must be skipped in favor of healthy candidate: hitsA=%d hitsB=%d", hitsA.Load(), hitsB.Load())
	}
	rawPin, err := redisBackend.Get(ctx, pinKey)
	if err != nil || string(rawPin) != uA.ID {
		t.Fatalf("failover success must NOT overwrite existing pin (NX): pin=%q err=%v", rawPin, err)
	}
}

func TestGatewayAffinityPinNeverWrittenOnFailureNon2xxOrDefaultConfig(t *testing.T) {
	redisBackend := testenv.RedisRequired(t)
	ctx := context.Background()

	srvBad1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":"boom"}`)
	}))
	defer srvBad1.Close()
	srvBad2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":"boom"}`)
	}))
	defer srvBad2.Close()

	f := newFixture(t, 5)
	cfgPin := pinTestAffinityConfig(affinityBoolPtr(true), true)
	downstream, _ := f.routeWithPolicy(t, domain.OrderSessionAffinity, cfgPin,
		draft("bad1", srvBad1.URL, domain.OpenAIChat), draft("bad2", srvBad2.URL, domain.OpenAIChat))
	srv := gatewayServerWithPins(f, affinitypin.New(redisBackend))
	bodyFail := pinTestChatBody(strings.Repeat("全失败前缀。", 30), "尾")
	rec := callGateway(srv.Handler(), bodyFail)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when all candidates fail, got %d %s", rec.Code, rec.Body.String())
	}
	pinKeyFail := pinKeyForBody(bodyFail, downstream, cfgPin, t)
	if _, err := redisBackend.Get(ctx, pinKeyFail); !errors.Is(err, redis.Nil) {
		t.Fatalf("failed request must not write pin in Redis, got err=%v", err)
	}

	srvClient400 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":"bad prompt"}`)
	}))
	defer srvClient400.Close()
	f2 := newFixture(t, 5)
	downstream2, _ := f2.routeWithPolicy(t, domain.OrderSessionAffinity, cfgPin, draft("client400", srvClient400.URL, domain.OpenAIChat))
	srv2 := gatewayServerWithPins(f2, affinitypin.New(redisBackend))
	body400 := pinTestChatBody(strings.Repeat("客户端四百前缀。", 30), "尾")
	rec400 := callGateway(srv2.Handler(), body400)
	if rec400.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 passthrough, got %d", rec400.Code)
	}
	pinKey400 := pinKeyForBody(body400, downstream2, cfgPin, t)
	if _, err := redisBackend.Get(ctx, pinKey400); !errors.Is(err, redis.Nil) {
		t.Fatalf("non-2xx passthrough must not write pin, got err=%v", err)
	}

	// Default affinity (AutoPrefixHash=false, PinEnabled=nil): no prefix hash and no pin writes.
	srvOK := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer srvOK.Close()
	f3 := newFixture(t, 5)
	cfgDefault := &domain.StrategyConfig{MaxAttempts: 2, RetryOn: []domain.RetryCondition{domain.RetryTransport}, Affinity: &selection.AffinityConfig{Fallback: "failover"}}
	downstream3, _ := f3.routeWithPolicy(t, domain.OrderSessionAffinity, cfgDefault, draft("ok", srvOK.URL, domain.OpenAIChat))
	srv3 := gatewayServerWithPins(f3, affinitypin.New(redisBackend))
	bodyDefault := pinTestChatBody(strings.Repeat("默认不启用前缀。", 30), "尾")
	recDefault := callGateway(srv3.Handler(), bodyDefault)
	if recDefault.Code != http.StatusOK {
		t.Fatalf("default affinity request failed: %d %s", recDefault.Code, recDefault.Body.String())
	}
	factsDefault := BuildRequestFacts([]byte(bodyDefault), domain.OpenAIChat, false, nil, cfgDefault.Affinity)
	if factsDefault.SessionKeySource == selection.AffinityKeySourcePrefixHash || strings.HasPrefix(factsDefault.SessionKey, "pfx:") {
		t.Fatal("default affinity must not derive prefix hash")
	}
	for _, sk := range []string{factsDefault.SessionKey, "any-key"} {
		if _, err := redisBackend.Get(ctx, affinitypin.Key(downstream3.PolicyID, downstream3.ID, true, sk)); !errors.Is(err, redis.Nil) {
			t.Fatal("default affinity must not write pin keys to Redis")
		}
	}
}

func TestGatewayAffinityPinNeverWrittenOnInterruptedStream(t *testing.T) {
	redisBackend := testenv.RedisRequired(t)
	ctx := context.Background()

	srvPartial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
		w.(http.Flusher).Flush()
		// EOF before [DONE]: committed 200 but result.Complete == false.
	}))
	defer srvPartial.Close()

	f := newFixture(t, 5)
	cfgPin := pinTestAffinityConfig(affinityBoolPtr(true), true)
	downstream, _ := f.routeWithPolicy(t, domain.OrderSessionAffinity, cfgPin,
		draft("partial1", srvPartial.URL, domain.OpenAIChat), draft("partial2", srvPartial.URL, domain.OpenAIChat))
	srv := gatewayServerWithPins(f, affinitypin.New(redisBackend))
	body := strings.Replace(pinTestChatBody(strings.Repeat("断流前缀稳定段落。", 30), "尾"), `"stream":false`, `"stream":true`, 1)
	rec := callGateway(srv.Handler(), body)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "partial") {
		t.Fatalf("expected committed partial 200 response, got %d %q", rec.Code, rec.Body.String())
	}
	pinKey := pinKeyForBody(body, downstream, cfgPin, t)
	if raw, err := redisBackend.Get(ctx, pinKey); !errors.Is(err, redis.Nil) {
		t.Fatalf("interrupted stream must not establish affinity pin, got value=%q err=%v", raw, err)
	}
}
