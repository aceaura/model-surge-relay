package compatcheck_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/compatcheck"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/svclog"
)

type fakeStore struct {
	mu        sync.Mutex
	upstreams map[string]domain.Upstream
	saved     map[string][]domain.CompatibilityReport
	getCalls  int
}

func newFakeStore() *fakeStore {
	return &fakeStore{upstreams: make(map[string]domain.Upstream), saved: make(map[string][]domain.CompatibilityReport)}
}

func (f *fakeStore) GetUpstream(ctx context.Context, id string) (domain.Upstream, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.getCalls++
	u, ok := f.upstreams[id]
	if !ok {
		return domain.Upstream{}, fmt.Errorf("upstream %s not found", id)
	}
	return u, nil
}

func (f *fakeStore) SaveUpstreamCompatibilityReport(ctx context.Context, id string, report domain.CompatibilityReport) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saved[id] = append(f.saved[id], report)
	return nil
}

func strPtr(s string) *string { return &s }

func draftFor(baseURL string, p domain.Protocol) domain.UpstreamInput {
	return domain.UpstreamInput{
		Name:         "probe-" + string(p),
		Protocol:     p,
		BaseURL:      baseURL,
		APIKey:       strPtr("sk-probe-secret-abcdef1234567890"),
		NativeModel:  "native-model-x",
		EffortFormat: "",
		EffortIn:     "",
		EffortOff:    "",
		Capabilities: domain.Capabilities{
			Vision:    domain.TriUnsupported,
			Reasoning: domain.ReasoningCapabilities{Support: domain.TriUnsupported},
		},
		Enabled: true,
	}
}

func itemByName(report domain.CompatibilityReport, name string) domain.CompatibilityItem {
	for _, item := range report.Items {
		if item.Name == name {
			return item
		}
	}
	return domain.CompatibilityItem{}
}

func nativeResponse(p domain.Protocol) string {
	switch p {
	case domain.OpenAIChat:
		return `{"id":"chatcmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}]}`
	case domain.OpenAIResponses:
		return `{"id":"resp_1","object":"response","output":[{"type":"message","content":[{"type":"output_text","text":"OK"}]}]}`
	case domain.Anthropic:
		return `{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn"}`
	}
	return `{}`
}

func TestNativeProbeBodiesAndAuth(t *testing.T) {
	for _, p := range []domain.Protocol{domain.OpenAIChat, domain.OpenAIResponses, domain.Anthropic} {
		t.Run(string(p), func(t *testing.T) {
			var gotPath string
			var gotBody map[string]any
			var gotAuth, gotAPIKey, gotVersion string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				gotPath = r.URL.Path
				_ = json.Unmarshal(raw, &gotBody)
				gotAuth = r.Header.Get("Authorization")
				gotAPIKey = r.Header.Get("x-api-key")
				gotVersion = r.Header.Get("anthropic-version")
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, nativeResponse(p))
			}))
			defer srv.Close()

			runner := compatcheck.NewRunner(nil, nil)
			report, err := runner.CheckDraft(context.Background(), draftFor(srv.URL+"/v1prefix", p), 5*time.Second, true)
			if err != nil {
				t.Fatalf("CheckDraft err: %v", err)
			}
			if report.OverallStatus != domain.CompatOverallCompatible {
				t.Fatalf("overall = %s, want compatible (items=%+v)", report.OverallStatus, report.Items)
			}
			wantPath := "/v1prefix/v1/" + map[domain.Protocol]string{
				domain.OpenAIChat: "chat/completions", domain.OpenAIResponses: "responses", domain.Anthropic: "messages",
			}[p]
			if gotPath != wantPath {
				t.Fatalf("path = %q, want %q", gotPath, wantPath)
			}
			if gotBody["model"] != "native-model-x" || gotBody["stream"] != false {
				t.Fatalf("body model/stream wrong: %v", gotBody)
			}
			switch p {
			case domain.OpenAIChat:
				if _, ok := gotBody["messages"].([]any); !ok {
					t.Fatalf("chat body missing messages: %v", gotBody)
				}
				if gotAuth != "Bearer sk-probe-secret-abcdef1234567890" {
					t.Fatalf("chat auth header = %q", gotAuth)
				}
				if strings.Contains(fmt.Sprint(gotBody), "max_tokens") {
					t.Fatalf("chat body must not force max_tokens: %v", gotBody)
				}
			case domain.OpenAIResponses:
				if gotBody["input"] != "Reply OK" {
					t.Fatalf("responses body input = %v", gotBody["input"])
				}
				if gotAuth != "Bearer sk-probe-secret-abcdef1234567890" {
					t.Fatalf("responses auth header = %q", gotAuth)
				}
			case domain.Anthropic:
				if gotBody["max_tokens"] != float64(64) {
					t.Fatalf("anthropic max_tokens = %v, want 64", gotBody["max_tokens"])
				}
				if gotAPIKey != "sk-probe-secret-abcdef1234567890" || gotVersion == "" {
					t.Fatalf("anthropic auth headers wrong: key=%q version=%q", gotAPIKey, gotVersion)
				}
			}
			if report.Source != "draft" || report.CheckedAt.IsZero() || report.Protocol != p {
				t.Fatalf("report metadata wrong: %+v", report)
			}
			if itemByName(report, "response_schema").Status != domain.CompatItemPass ||
				itemByName(report, "vision").Status != domain.CompatItemSkipped ||
				itemByName(report, "reasoning").Status != domain.CompatItemSkipped {
				t.Fatalf("item statuses unexpected: %+v", report.Items)
			}
		})
	}
}

func TestBaseStatusMatrix(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		body      string
		want      string
		wantItem  string
		wantState string
	}{
		{"chat-html", 200, `<html><body>proxy login</body></html>`, domain.CompatOverallIncompatible, "response_schema", domain.CompatItemFail},
		{"chat-wrong-proto", 200, nativeResponse(domain.Anthropic), domain.CompatOverallIncompatible, "response_schema", domain.CompatItemFail},
		{"auth-401", 401, `{"error":"bad key"}`, domain.CompatOverallIncompatible, "auth", domain.CompatItemFail},
		{"auth-403", 403, `forbidden`, domain.CompatOverallIncompatible, "auth", domain.CompatItemFail},
		{"path-404", 404, `not found`, domain.CompatOverallIncompatible, "protocol_endpoint", domain.CompatItemFail},
		{"path-405", 405, `method not allowed`, domain.CompatOverallIncompatible, "protocol_endpoint", domain.CompatItemFail},
		{"model-missing", 400, `{"error":{"message":"model native-model-x does not exist"}}`, domain.CompatOverallPartial, "model", domain.CompatItemFail},
		{"bad-params-422", 422, `{"detail":"some parameter issue"}`, domain.CompatOverallPartial, "model", domain.CompatItemWarn},
		{"rate-limit-429", 429, `rate limit exceeded`, domain.CompatOverallPartial, "protocol_endpoint", domain.CompatItemPass},
		{"server-500", 500, `internal error`, domain.CompatOverallPartial, "protocol_endpoint", domain.CompatItemPass},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			runner := compatcheck.NewRunner(nil, nil)
			report, err := runner.CheckDraft(context.Background(), draftFor(srv.URL, domain.OpenAIChat), 3*time.Second, true)
			if err != nil {
				t.Fatalf("err: %v", err)
			}
			if report.OverallStatus != tc.want {
				t.Fatalf("overall = %s, want %s (summary=%s)", report.OverallStatus, tc.want, report.Summary)
			}
			item := itemByName(report, tc.wantItem)
			if item.Status != tc.wantState {
				t.Fatalf("item %s status = %s, want %s", item.Name, item.Status, tc.wantState)
			}
			if tc.status == 401 || tc.status == 403 {
				if itemByName(report, "protocol_endpoint").Status != domain.CompatItemPass {
					t.Fatalf("protocol_endpoint must be pass on 401/403")
				}
			}
		})
	}

	t.Run("sse-response-rejected", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {}\n\ndata: [DONE]\n\n")
		}))
		defer srv.Close()
		report, _ := compatcheck.NewRunner(nil, nil).CheckDraft(context.Background(), draftFor(srv.URL, domain.OpenAIChat), 3*time.Second, false)
		if report.OverallStatus != domain.CompatOverallIncompatible {
			t.Fatalf("SSE response overall = %s", report.OverallStatus)
		}
	})

	t.Run("transport-failure-failed", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		srv.Close()
		report, err := compatcheck.NewRunner(nil, nil).CheckDraft(context.Background(), draftFor(srv.URL, domain.OpenAIChat), 2*time.Second, true)
		if err != nil {
			t.Fatalf("network failure must return report not Go error, got %v", err)
		}
		if report.OverallStatus != domain.CompatOverallFailed || report.HTTPStatus != 0 {
			t.Fatalf("network failure overall=%s http=%d, want failed/0", report.OverallStatus, report.HTTPStatus)
		}
	})

	t.Run("timeout-failed", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(1500 * time.Millisecond)
			_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
		}))
		defer srv.Close()
		start := time.Now()
		report, _ := compatcheck.NewRunner(nil, nil).CheckDraft(context.Background(), draftFor(srv.URL, domain.OpenAIChat), time.Second, false)
		if report.OverallStatus != domain.CompatOverallFailed {
			t.Fatalf("timeout overall = %s, want failed", report.OverallStatus)
		}
		if time.Since(start) > 1400*time.Millisecond {
			t.Fatalf("probe exceeded timeout budget: %v", time.Since(start))
		}
	})
}

func TestPipelineAndCapabilities(t *testing.T) {
	t.Run("defaults-overrides-strip", func(t *testing.T) {
		var got map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &got)
			_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
		}))
		defer srv.Close()
		d := draftFor(srv.URL, domain.OpenAIChat)
		d.Defaults = map[string]any{"temperature": 0.1, "top_p": 0.5}
		d.Overrides = map[string]any{"temperature": 0.8}
		d.Strip = []string{"top_p"}
		report, err := compatcheck.NewRunner(nil, nil).CheckDraft(context.Background(), d, 3*time.Second, true)
		if err != nil || report.OverallStatus != domain.CompatOverallCompatible {
			t.Fatalf("report=%+v err=%v", report, err)
		}
		if got["temperature"] != 0.8 {
			t.Fatalf("override temperature = %v, want 0.8", got["temperature"])
		}
		if _, ok := got["top_p"]; ok {
			t.Fatalf("stripped field top_p leaked: %v", got)
		}
	})

	for _, p := range []domain.Protocol{domain.OpenAIChat, domain.OpenAIResponses, domain.Anthropic} {
		t.Run("vision-"+string(p), func(t *testing.T) {
			var bodies []map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				var m map[string]any
				_ = json.Unmarshal(raw, &m)
				bodies = append(bodies, m)
				w.Header().Set("Content-Type", "application/json")
				if len(bodies) == 2 {
					w.WriteHeader(400)
					_, _ = io.WriteString(w, `{"error":"vision not supported by model"}`)
					return
				}
				_, _ = io.WriteString(w, nativeResponse(p))
			}))
			defer srv.Close()
			d := draftFor(srv.URL, p)
			d.Capabilities.Vision = domain.TriSupported
			report, err := compatcheck.NewRunner(nil, nil).CheckDraft(context.Background(), d, 5*time.Second, true)
			if err != nil {
				t.Fatal(err)
			}
			if len(bodies) != 2 {
				t.Fatalf("expected 2 upstream requests, got %d", len(bodies))
			}
			rawSecond, _ := json.Marshal(bodies[1])
			second := string(rawSecond)
			switch p {
			case domain.OpenAIChat:
				if !strings.Contains(second, `"image_url"`) || !strings.Contains(second, "data:image/png;base64,") {
					t.Fatalf("chat vision body wrong: %s", second)
				}
			case domain.OpenAIResponses:
				if !strings.Contains(second, `"input_image"`) || !strings.Contains(second, "data:image/png;base64,") {
					t.Fatalf("responses vision body wrong: %s", second)
				}
			case domain.Anthropic:
				if !strings.Contains(second, `"image"`) || !strings.Contains(second, `"base64"`) {
					t.Fatalf("anthropic vision body wrong: %s", second)
				}
			}
			if report.OverallStatus != domain.CompatOverallPartial {
				t.Fatalf("overall = %s, want partial when declared capability fails", report.OverallStatus)
			}
			vis := itemByName(report, "vision")
			if vis.Status != domain.CompatItemFail || !strings.Contains(vis.Detail, "probe failed") {
				t.Fatalf("vision item = %+v", vis)
			}
		})
	}

	t.Run("reasoning-via-reasoning_name", func(t *testing.T) {
		var bodies []map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			var m map[string]any
			_ = json.Unmarshal(raw, &m)
			bodies = append(bodies, m)
			_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
		}))
		defer srv.Close()
		d := draftFor(srv.URL, domain.OpenAIChat)
		d.EffortEnabled = true
		d.EffortFormat = "openai_chat"
		d.EffortIn = "openai_chat"
		d.Efforts = []domain.EffortEntry{{Name: "low", Value: "medium"}, {Name: "high", Value: "max"}}
		d.Capabilities.Reasoning.Support = domain.TriSupported
		d.Capabilities.Reasoning.LevelsKnown = true
		d.Capabilities.Reasoning.Levels = []string{"low", "high"}

		report, err := compatcheck.NewRunner(nil, nil).CheckDraft(context.Background(), d, 5*time.Second, true)
		if err != nil || len(bodies) != 2 {
			t.Fatalf("bodies=%d err=%v report=%+v", len(bodies), err, report)
		}
		if bodies[1]["reasoning_effort"] != "medium" {
			t.Fatalf("reasoning probe body = %v, want reasoning_effort=medium", bodies[1])
		}
		if _, leaked := bodies[1]["reasoning_name"]; leaked {
			t.Fatalf("reasoning_name must be consumed by pipeline: %v", bodies[1])
		}
		if itemByName(report, "reasoning").Status != domain.CompatItemPass {
			t.Fatalf("reasoning item = %+v", itemByName(report, "reasoning"))
		}
	})

	t.Run("reasoning-effort-disabled-skips", func(t *testing.T) {
		var count atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			count.Add(1)
			_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
		}))
		defer srv.Close()
		d := draftFor(srv.URL, domain.OpenAIChat)
		d.EffortEnabled = false
		d.Capabilities.Reasoning.Support = domain.TriSupported
		report, _ := compatcheck.NewRunner(nil, nil).CheckDraft(context.Background(), d, 5*time.Second, true)
		if count.Load() != 1 || itemByName(report, "reasoning").Status != domain.CompatItemSkipped {
			t.Fatalf("expected reasoning skipped, count=%d item=%+v", count.Load(), itemByName(report, "reasoning"))
		}
	})
}

func TestRedirectsRejected(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer target.Close()

	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/v1/chat/completions", http.StatusFound)
	}))
	defer src.Close()

	ring := svclog.NewRing(16)
	report, err := compatcheck.NewRunner(nil, ring).CheckDraft(context.Background(), draftFor(src.URL, domain.OpenAIChat), 3*time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	if report.OverallStatus != domain.CompatOverallIncompatible || targetHits.Load() != 0 {
		t.Fatalf("cross-host redirect must be incompatible with 0 target hits, got status=%s hits=%d", report.OverallStatus, targetHits.Load())
	}
	if strings.Contains(report.Summary, "sk-probe") || strings.Contains(report.Summary, target.URL) {
		t.Fatalf("summary leaked secret or full URL: %s", report.Summary)
	}

	loop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/again", http.StatusFound)
	}))
	defer loop.Close()
	reportLoop, _ := compatcheck.NewRunner(nil, nil).CheckDraft(context.Background(), draftFor(loop.URL, domain.OpenAIChat), 3*time.Second, false)
	if reportLoop.OverallStatus != domain.CompatOverallIncompatible {
		t.Fatalf("redirect loop overall = %s", reportLoop.OverallStatus)
	}
}

func TestRedactionAndTruncationAndLog(t *testing.T) {
	const apiKey = "sk-probe-secret-abcdef1234567890"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(400)
		long := strings.Repeat("很长的错误详情", 80)
		_, _ = fmt.Fprintf(w, `{"error":"bad key %s Authorization: Bearer %s x-api-key: %s %s"}`, apiKey, apiKey, apiKey, long)
	}))
	defer srv.Close()

	ring := svclog.NewRing(16)
	runner := compatcheck.NewRunner(nil, ring)
	d := draftFor(srv.URL+"?ignored=1#frag", domain.OpenAIChat)
	// validateUpstream rejects query/fragment; strip them and verify endpoint clean
	d.BaseURL = srv.URL
	report, err := runner.CheckDraft(context.Background(), d, 3*time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	blob, _ := json.Marshal(report)
	if strings.Contains(string(blob), apiKey) || strings.Contains(string(blob), "Bearer "+apiKey) {
		t.Fatalf("report leaked api key: %s", blob)
	}
	for _, item := range report.Items {
		if len([]rune(item.Detail)) > 512 {
			t.Fatalf("item %s detail exceeds 512 runes: %d", item.Name, len([]rune(item.Detail)))
		}
	}
	if strings.Contains(report.Endpoint, "?") || strings.Contains(report.Endpoint, "#") || strings.Contains(report.Endpoint, "@") {
		t.Fatalf("endpoint not sanitized: %s", report.Endpoint)
	}
	entries, _, _ := ring.Since(0, 50)
	if len(entries) == 0 {
		t.Fatal("expected one svclog summary entry")
	}
	for _, e := range entries {
		if strings.Contains(e.Message, apiKey) {
			t.Fatalf("svclog leaked api key: %s", e.Message)
		}
	}

	badDraft := draftFor("https://user:pass@example.com", domain.OpenAIChat)
	_, err = runner.CheckDraft(context.Background(), badDraft, time.Second, false)
	if err == nil {
		t.Fatal("base_url with credentials must be rejected by validation")
	}
}

func TestDraftValidationAndSavePersistence(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer srv.Close()

	fstore := newFakeStore()
	u := domain.Upstream{ID: "u1", Name: "saved-one", Protocol: domain.OpenAIChat, BaseURL: srv.URL,
		APIKey: "sk-saved-key-123456", NativeModel: "native-x", Enabled: true}
	fstore.upstreams["u1"] = u

	ring := svclog.NewRing(16)
	runner := compatcheck.NewRunner(fstore, ring)
	ctx := context.Background()

	report, err := runner.CheckSaved(ctx, "u1", 3*time.Second, false)
	if err != nil || report.OverallStatus != domain.CompatOverallCompatible || report.Source != "manual" {
		t.Fatalf("CheckSaved report=%+v err=%v", report, err)
	}
	fstore.mu.Lock()
	savedCount := len(fstore.saved["u1"])
	fstore.mu.Unlock()
	if savedCount != 1 || hits.Load() != 1 {
		t.Fatalf("saved=%d hits=%d, want 1/1", savedCount, hits.Load())
	}

	bad := draftFor(srv.URL, domain.OpenAIChat)
	empty := "  "
	bad.APIKey = &empty
	if _, err := runner.CheckDraft(ctx, bad, time.Second, false); err == nil {
		t.Fatal("empty api_key must fail draft validation")
	}
	bad2 := draftFor("ftp://example.com", domain.OpenAIChat)
	if _, err := runner.CheckDraft(ctx, bad2, time.Second, false); err == nil {
		t.Fatal("non-http base_url must fail draft validation")
	}
	if hits.Load() != 1 {
		t.Fatalf("invalid drafts must not send network requests, hits=%d", hits.Load())
	}
}

func TestSingleflightAndGlobalSemaphore(t *testing.T) {
	var hits atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		<-release
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer srv.Close()

	fstore := newFakeStore()
	fstore.upstreams["u-sf"] = domain.Upstream{ID: "u-sf", Name: "sf", Protocol: domain.OpenAIChat, BaseURL: srv.URL, APIKey: "k", NativeModel: "m", Enabled: true}
	runner := compatcheck.NewRunner(fstore, nil)

	const callers = 10
	results := make(chan domain.CompatibilityReport, callers)
	errs := make(chan error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rep, err := runner.CheckSaved(context.Background(), "u-sf", 5*time.Second, false)
			results <- rep
			errs <- err
		}()
	}
	time.Sleep(200 * time.Millisecond)
	close(release)
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent CheckSaved err: %v", err)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("singleflight failed: upstream received %d requests, want 1", hits.Load())
	}
	fstore.mu.Lock()
	savedCalls := len(fstore.saved["u-sf"])
	fstore.mu.Unlock()
	if savedCalls != 1 {
		t.Fatalf("expected 1 persisted report for merged flight, got %d", savedCalls)
	}

	// Global concurrency cap <= 4 across distinct upstream IDs
	var inflight, maxInflight atomic.Int32
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inflight.Add(1)
		for {
			old := maxInflight.Load()
			if cur <= old || maxInflight.CompareAndSwap(old, cur) {
				break
			}
		}
		time.Sleep(80 * time.Millisecond)
		inflight.Add(-1)
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer slow.Close()
	for i := 0; i < 12; i++ {
		id := fmt.Sprintf("conc-%d", i)
		fstore.upstreams[id] = domain.Upstream{ID: id, Name: id, Protocol: domain.OpenAIChat, BaseURL: slow.URL, APIKey: "k", NativeModel: "m", Enabled: true}
	}
	var cwg sync.WaitGroup
	for i := 0; i < 12; i++ {
		cwg.Add(1)
		go func(id string) {
			defer cwg.Done()
			_, _ = runner.CheckSaved(context.Background(), id, 5*time.Second, false)
		}(fmt.Sprintf("conc-%d", i))
	}
	cwg.Wait()
	if maxInflight.Load() == 0 || maxInflight.Load() > 4 {
		t.Fatalf("max concurrent upstream requests = %d, want 1..4", maxInflight.Load())
	}
}

func TestStartAutoCheckSurvivesCallerAndUsesBackground(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(100 * time.Millisecond)
		_, _ = io.WriteString(w, nativeResponse(domain.Anthropic))
	}))
	defer srv.Close()

	fstore := newFakeStore()
	fstore.upstreams["auto-1"] = domain.Upstream{ID: "auto-1", Name: "auto", Protocol: domain.Anthropic, BaseURL: srv.URL, APIKey: "k", NativeModel: "m", Enabled: true}
	runner := compatcheck.NewRunner(fstore, nil)
	runner.StartAutoCheck("auto-1", 5*time.Second)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		fstore.mu.Lock()
		n := len(fstore.saved["auto-1"])
		fstore.mu.Unlock()
		if n == 1 {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("StartAutoCheck did not persist report in background")
}

func TestUnknownCapabilitiesProbedWhenBasePasses(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer srv.Close()
	d := draftFor(srv.URL, domain.OpenAIChat)
	d.Capabilities.Vision = domain.TriUnknown
	d.Capabilities.Reasoning.Support = domain.TriUnknown
	d.EffortEnabled = true
	d.EffortFormat = "openai_chat"
	d.EffortIn = "openai_chat"
	report, err := compatcheck.NewRunner(nil, nil).CheckDraft(context.Background(), d, 5*time.Second, true)
	if err != nil || hits.Load() != 3 {
		t.Fatalf("expected base + unknown vision + unknown reasoning probes, hits=%d err=%v", hits.Load(), err)
	}
	if itemByName(report, "vision").Status != domain.CompatItemPass ||
		itemByName(report, "reasoning").Status != domain.CompatItemPass {
		t.Fatalf("unknown capability probe items = %+v", report.Items)
	}
}

func TestConnectivitySavedJudgesModel2xxAndNeverPersists(t *testing.T) {
	secret := "sk-connect-secret-abcdef123456"
	var mu sync.Mutex
	status := http.StatusOK
	respBody := `{"id":"c1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"OK"}}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		st, body := status, respBody
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(st)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	fstore := newFakeStore()
	fstore.upstreams["c1"] = domain.Upstream{ID: "c1", Name: "conn", Protocol: domain.OpenAIChat, BaseURL: srv.URL, APIKey: secret, NativeModel: "native-m", Enabled: true}
	runner := compatcheck.NewRunner(fstore, svclog.NewRing(16))

	okRes, err := runner.ConnectivitySaved(context.Background(), "c1", 5*time.Second)
	if err != nil || !okRes.OK || okRes.StatusCode != http.StatusOK || okRes.Error != "" {
		t.Fatalf("connectivity 2xx = %+v err=%v", okRes, err)
	}

	mu.Lock()
	status = http.StatusUnauthorized
	respBody = `{"error":"bad key sk-connect-secret-abcdef123456"}`
	mu.Unlock()
	failRes, err := runner.ConnectivitySaved(context.Background(), "c1", 5*time.Second)
	if err != nil || failRes.OK || failRes.StatusCode != http.StatusUnauthorized || failRes.Error == "" {
		t.Fatalf("connectivity 401 = %+v err=%v", failRes, err)
	}
	if strings.Contains(failRes.Error, secret) {
		t.Fatalf("api key leaked in connectivity error: %q", failRes.Error)
	}

	fstore.upstreams["c2"] = domain.Upstream{ID: "c2", Protocol: domain.OpenAIChat, BaseURL: "http://127.0.0.1:1", APIKey: secret, NativeModel: "native-m", Enabled: true}
	netRes, err := runner.ConnectivitySaved(context.Background(), "c2", 2*time.Second)
	if err != nil || netRes.OK || netRes.StatusCode != 0 || netRes.Error == "" {
		t.Fatalf("network fail connectivity = %+v err=%v", netRes, err)
	}

	fstore.mu.Lock()
	savedCount := len(fstore.saved["c1"]) + len(fstore.saved["c2"])
	fstore.mu.Unlock()
	if savedCount != 0 {
		t.Fatalf("connectivity check must not persist compatibility reports, saved=%d", savedCount)
	}
}
