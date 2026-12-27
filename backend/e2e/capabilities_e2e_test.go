package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/gateway"
	"github.com/aceaura/model-surge-relay/backend/httpapi"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/proxy"
	runtimepkg "github.com/aceaura/model-surge-relay/backend/runtime"
	"github.com/aceaura/model-surge-relay/backend/settings"
)

func TestMixedCapabilityPoolsThreeProtocolsAndHarnessFallback(t *testing.T) {
	ctx := context.Background()
	st := testenv.Store(t)
	states := runtimepkg.New(st, 3, time.Minute)
	settingsService, err := settings.Load(ctx, settings.NewRepo(st.Pool()), settings.Settings{
		GatewayKey: gatewayKey, CooldownThreshold: 3, CooldownDuration: time.Minute,
		ResponseHeaderTimeout: 2 * time.Second, LogRetentionDays: 7,
	}, adminKey)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer((&httpapi.Server{
		Gateway: (&gateway.Server{Store: st, Runtime: states, Client: proxy.NewClient(2 * time.Second), Settings: settingsService}).Handler(),
		Admin:   http.NewServeMux(), Store: st, ConfigurationReady: true,
	}).Handler())
	defer server.Close()

	for _, proto := range domain.Protocols() {
		proto := proto
		t.Run(string(proto), func(t *testing.T) {
			var mu sync.Mutex
			bodies := map[string][]string{"A": {}, "B": {}, "C": {}}
			makeUpstream := func(tag string, vision domain.TriState, levels []string, efforts []domain.EffortEntry) string {
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					raw, _ := io.ReadAll(r.Body)
					mu.Lock()
					bodies[tag] = append(bodies[tag], string(raw))
					mu.Unlock()
					if strings.Contains(string(raw), "reasoning_name") || strings.Contains(string(raw), "reasoning_level") {
						t.Errorf("%s leaked extension field: %s", tag, raw)
					}
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("X-Member", tag)
					switch proto {
					case domain.OpenAIChat:
						_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
					case domain.OpenAIResponses:
						_, _ = io.WriteString(w, `{"output_text":"ok"}`)
					default:
						_, _ = io.WriteString(w, `{"content":[{"type":"text","text":"ok"}]}`)
					}
				}))
				t.Cleanup(upstream.Close)
				key := "secret"
				member, err := st.CreateUpstream(ctx, domain.UpstreamInput{
					Name: "e2e-" + tag, Protocol: proto, BaseURL: upstream.URL, APIKey: &key, NativeModel: "native-" + tag,
					Enabled: true, Efforts: efforts, EffortFormat: formatFor(proto), EffortIn: formatFor(proto),
					Capabilities: domain.Capabilities{Vision: vision, Reasoning: domain.ReasoningCapabilities{
						Support: domain.TriSupported, LevelsKnown: true, Levels: levels,
						SupportsOff: domain.TriSupported, SupportsBudget: domain.TriSupported,
					}},
				})
				if err != nil {
					t.Fatal(err)
				}
				return member.ID
			}

			aID := makeUpstream("A", domain.TriSupported, []string{"low", "high"}, []domain.EffortEntry{{Name: "low", Value: "medium"}, {Name: "high", Value: "high"}})
			bID := makeUpstream("B", domain.TriUnsupported, []string{"low"}, []domain.EffortEntry{{Name: "low", Value: "low"}})
			cID := makeUpstream("C", domain.TriSupported, []string{"medium"}, []domain.EffortEntry{{Name: "medium", Value: "medium"}})
			policy, err := st.CreatePolicy(ctx, domain.PolicyInput{
				Name: "pool-" + string(proto), Enabled: true, Mode: domain.OrderFailover,
				Upstreams: []domain.PolicyUpstreamBindingInput{{UpstreamID: aID, Enabled: true}, {UpstreamID: bID, Enabled: true}, {UpstreamID: cID, Enabled: true}},
			})
			if err != nil {
				t.Fatal(err)
			}
			publicName := "cap-" + string(proto)
			if _, err := st.CreateDownstream(ctx, publicName, "", true, policy.ID); err != nil {
				t.Fatal(err)
			}

			cases := []struct {
				name        string
				image       bool
				effort      string
				wantStatus  int
				wantMembers string
			}{
				{name: "plain", wantStatus: 200, wantMembers: "A"},
				{name: "image", image: true, wantStatus: 200, wantMembers: "A"},
				{name: "low", effort: "low", wantStatus: 200, wantMembers: "A"},
				{name: "image low", image: true, effort: "low", wantStatus: 200, wantMembers: "A"},
				{name: "image medium", image: true, effort: "medium", wantStatus: 200, wantMembers: "C"},
				{name: "image xhigh", image: true, effort: "xhigh", wantStatus: 400},
			}
			for _, tc := range cases {
				mu.Lock()
				bodies = map[string][]string{"A": {}, "B": {}, "C": {}}
				mu.Unlock()
				body := nativeBodyForTest(proto, publicName, tc.image)
				if tc.effort != "" {
					body["reasoning_name"] = tc.effort
				}
				raw, _ := json.Marshal(body)
				req, _ := http.NewRequest(http.MethodPost, server.URL+proto.Path(), bytes.NewReader(raw))
				req.Header.Set("Authorization", "Bearer "+gatewayKey)
				resp, err := server.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				if resp.StatusCode != tc.wantStatus {
					t.Fatalf("%s status = %d, want %d", tc.name, resp.StatusCode, tc.wantStatus)
				}
				if tc.wantStatus == 400 {
					if len(bodies["A"])+len(bodies["B"])+len(bodies["C"]) != 0 {
						t.Fatalf("%s called an upstream on static rejection: %v", tc.name, bodies)
					}
					continue
				}
				got := ""
				if len(bodies["A"]) > 0 {
					got = "A"
				} else if len(bodies["B"]) > 0 {
					got = "B"
				} else if len(bodies["C"]) > 0 {
					got = "C"
				}
				if got != tc.wantMembers {
					t.Fatalf("%s selected %s, want %s", tc.name, got, tc.wantMembers)
				}
				if tc.effort == "low" && strings.Contains(strings.Join(bodies[got], "\n"), `"medium"`) == false {
					t.Fatalf("low->medium mapping missing in %s body: %v", tc.name, bodies[got])
				}
			}

			// Cross-Downstream fallback belongs to the harness: Relay returns 400 for the
			// impossible pool and the caller explicitly invokes a second Downstream.
			onlyText := makeUpstream("B", domain.TriUnsupported, []string{"low"}, []domain.EffortEntry{{Name: "low", Value: "low"}})
			visionOnly := makeUpstream("C", domain.TriSupported, []string{"medium"}, []domain.EffortEntry{{Name: "medium", Value: "medium"}})
			textPolicy, _ := st.CreatePolicy(ctx, domain.PolicyInput{Name: "only-text-" + string(proto), Enabled: true, Mode: domain.OrderFailover, Upstreams: []domain.PolicyUpstreamBindingInput{{UpstreamID: onlyText, Enabled: true}}})
			visionPolicy, _ := st.CreatePolicy(ctx, domain.PolicyInput{Name: "vision-" + string(proto), Enabled: true, Mode: domain.OrderFailover, Upstreams: []domain.PolicyUpstreamBindingInput{{UpstreamID: visionOnly, Enabled: true}}})
			st.CreateDownstream(ctx, "text-only-"+string(proto), "", true, textPolicy.ID)
			st.CreateDownstream(ctx, "vision-only-"+string(proto), "", true, visionPolicy.ID)

			imageBody := nativeBodyForTest(proto, "text-only-"+string(proto), true)
			if code := doGatewayRequest(server, proto, imageBody); code != http.StatusBadRequest {
				t.Fatalf("Relay did not reject text pool for image: %d", code)
			}
			imageBody["model"] = "vision-only-" + string(proto)
			if code := doGatewayRequest(server, proto, imageBody); code != http.StatusOK {
				t.Fatalf("harness explicit second Downstream failed: %d", code)
			}
		})
	}
}

func formatFor(proto domain.Protocol) string {
	switch proto {
	case domain.OpenAIResponses:
		return "openai_responses"
	case domain.Anthropic:
		return "anthropic_effort"
	default:
		return "openai_chat"
	}
}

func nativeBodyForTest(proto domain.Protocol, model string, image bool) map[string]any {
	body := map[string]any{"model": model, "stream": false}
	var content any = "hello"
	if image {
		content = []any{map[string]any{"type": imageTypeFor(proto)}}
		if proto == domain.OpenAIChat {
			content.([]any)[0].(map[string]any)["image_url"] = map[string]any{"url": "https://img.invalid/a.png"}
		} else if proto == domain.OpenAIResponses {
			content.([]any)[0].(map[string]any)["image_url"] = "https://img.invalid/a.png"
		} else {
			content.([]any)[0].(map[string]any)["source"] = map[string]any{"type": "base64", "media_type": "image/png", "data": "AAAA"}
		}
	}
	if proto == domain.OpenAIResponses {
		body["input"] = []any{map[string]any{"role": "user", "content": content}}
	} else {
		body["messages"] = []any{map[string]any{"role": "user", "content": content}}
	}
	if proto == domain.Anthropic {
		body["max_tokens"] = 64
	}
	return body
}

func imageTypeFor(proto domain.Protocol) string {
	switch proto {
	case domain.OpenAIChat:
		return "image_url"
	case domain.OpenAIResponses:
		return "input_image"
	default:
		return "image"
	}
}

func doGatewayRequest(server *httptest.Server, proto domain.Protocol, body map[string]any) int {
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, server.URL+proto.Path(), bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+gatewayKey)
	resp, err := server.Client().Do(req)
	if err != nil {
		return 0
	}
	resp.Body.Close()
	return resp.StatusCode
}
