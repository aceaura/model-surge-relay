package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/affinitypin"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

func TestRuleBasedPinOnlyEstablishedWhenSessionAffinityBranchOrders(t *testing.T) {
	f := newFixture(t, 3)
	srv := statusServer(200, nil, nil, nil, 0)
	defer srv.Close()
	redisBackend := testenv.RedisRequired(t)
	pins := affinitypin.New(redisBackend)

	affCfg := pinTestAffinityConfig(affinityBoolPtr(true), true)
	affCfg.Rule = &selection.RuleConfig{
		Unmatched: "all", FallbackOrder: "session_affinity",
		Rules: []selection.Rule{{
			Name: "only-forced", Percent: 100,
			When: []selection.Condition{{Source: "header", Key: "X-Force-Rule", Op: "eq", Value: "yes"}},
		}},
	}
	ds, members := f.routeWithPolicy(t, domain.OrderRuleBased, affCfg, draft("rb-pin-a", srv.URL, domain.OpenAIChat), draft("rb-pin-b", srv.URL, domain.OpenAIChat))
	srvHandler := gatewayServerWithPins(f, pins).Handler()

	body := pinTestChatBody(strings.Repeat("规则模式亲和pin测试稳定前缀。", 20), "尾消息")
	facts := BuildRequestFacts([]byte(body), domain.OpenAIChat, false, nil, affCfg.Affinity)
	pinKey := affinitypin.Key(ds.PolicyID, ds.ID, affCfg.Affinity.Normalize().ScopeByDownstreamEnabled(), facts.SessionKey)
	t.Cleanup(func() { _ = redisBackend.Del(context.Background(), pinKey) })

	// 1) Fallback into session_affinity -> pin must be established.
	rec1 := callGateway(srvHandler, body)
	if rec1.Code != http.StatusOK {
		t.Fatalf("fallback session_affinity call status = %d", rec1.Code)
	}
	if pinned, ok := pins.Lookup(context.Background(), pinKey); !ok || (pinned != members[0].ID && pinned != members[1].ID) {
		t.Fatalf("session_affinity fallback branch should establish pin to a member: pinned=%q ok=%v", pinned, ok)
	}

	// Clear pin, then send a rule-HIT request -> must NOT write session-affinity pin.
	if err := redisBackend.Del(context.Background(), pinKey); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, domain.OpenAIChat.Path(), strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer gateway-secret")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Force-Rule", "yes")
	rec2 := httptest.NewRecorder()
	srvHandler.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusOK {
		t.Fatalf("rule-hit call status = %d body=%s", rec2.Code, rec2.Body.String())
	}
	if pinned, ok := pins.Lookup(context.Background(), pinKey); ok {
		t.Fatalf("rule_based rule-hit success must NOT write session-affinity pin (pollutes affinity branch), got pin=%s", pinned)
	}
}
