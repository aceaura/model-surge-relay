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
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	runtimepkg "github.com/aceaura/model-surge-relay/backend/runtime"
	"github.com/aceaura/model-surge-relay/backend/store"
)

func e2eShortToken(t *testing.T) string {
	t.Helper()
	id, err := domain.NewID()
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(id, "-", "")[:12]
}

func e2eCreateUpstreamHTTP(t *testing.T, client *http.Client, baseURL, name, upstreamURL string) domain.UpstreamRead {
	t.Helper()
	secret := "e2e-hardening-upstream-key"
	status, body := adminJSON(t, client, baseURL, http.MethodPost, "/admin/upstreams", domain.UpstreamInput{
		Name: name, Protocol: domain.OpenAIChat, BaseURL: upstreamURL, APIKey: &secret,
		NativeModel: "native-" + name, Headers: map[string]string{}, Enabled: true,
	})
	if status != http.StatusCreated {
		t.Fatalf("create upstream %s = %d %s", name, status, body)
	}
	var read domain.UpstreamRead
	if err := json.Unmarshal(body, &read); err != nil {
		t.Fatal(err)
	}
	return read
}

func e2eRawHTTP(client *http.Client, method, url, bearer string, body []byte) (int, []byte, error) {
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	return res.StatusCode, raw, err
}

func e2eGatewayDo(client *http.Client, baseURL, model string) (int, []byte, error) {
	return e2eRawHTTP(client, http.MethodPost, baseURL+domain.OpenAIChat.Path(), gatewayKey,
		[]byte(`{"model":"`+model+`"}`))
}

func TestHardeningPutPolicyImmediatelyReroutesGatewayTraffic(t *testing.T) {
	var hitsA, hitsB atomic.Int32
	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hitsA.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"A"}`)
	}))
	defer srvA.Close()
	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hitsB.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"B"}`)
	}))
	defer srvB.Close()

	st := newTestStore(t)
	defer st.Close()
	server := httptest.NewServer(assemble(t, st, runtimepkg.New(st, 3, time.Minute), nil))
	defer server.Close()
	client := server.Client()

	token := e2eShortToken(t)
	uA := e2eCreateUpstreamHTTP(t, client, server.URL, "put-ua-"+token, srvA.URL)
	uB := e2eCreateUpstreamHTTP(t, client, server.URL, "put-ub-"+token, srvB.URL)

	cfg := &domain.StrategyConfig{MaxAttempts: 3, RetryOn: domain.DefaultRetryConditions()}
	policyBody := domain.PolicyInput{
		Name: "put-pol-" + token, Note: "initial", Enabled: true, Mode: domain.OrderFailover, Config: cfg,
		Upstreams: []domain.PolicyUpstreamBindingInput{
			{UpstreamID: uA.ID, Enabled: true, Weight: 1},
			{UpstreamID: uB.ID, Enabled: true, Weight: 1},
		},
	}
	status, raw := adminJSON(t, client, server.URL, http.MethodPost, "/admin/policies", policyBody)
	if status != http.StatusCreated {
		t.Fatalf("create policy = %d %s", status, raw)
	}
	var created domain.PolicyDetailRead
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}

	dsName := "ds-put-" + token
	status, raw = adminJSON(t, client, server.URL, http.MethodPost, "/admin/downstreams", map[string]any{
		"name": dsName, "note": "", "enabled": true, "policy_id": created.ID, "rpm": 0, "max_concurrency": 0,
	})
	if status != http.StatusCreated {
		t.Fatalf("create downstream = %d %s", status, raw)
	}

	gwStatus, gwBody := gatewayJSON(t, client, server.URL, dsName)
	if gwStatus != http.StatusOK || string(gwBody) != `{"id":"A"}` || hitsA.Load() != 1 || hitsB.Load() != 0 {
		t.Fatalf("before PUT gateway = %d %s hitsA=%d hitsB=%d", gwStatus, gwBody, hitsA.Load(), hitsB.Load())
	}

	swapped := policyBody
	swapped.Note = "reordered"
	swapped.Upstreams = []domain.PolicyUpstreamBindingInput{
		{UpstreamID: uB.ID, Enabled: true, Weight: 1},
		{UpstreamID: uA.ID, Enabled: true, Weight: 1},
	}
	status, raw = adminJSON(t, client, server.URL, http.MethodPut, "/admin/policies/"+created.ID, swapped)
	if status != http.StatusOK {
		t.Fatalf("PUT policy = %d %s", status, raw)
	}
	var updated domain.PolicyDetailRead
	if err := json.Unmarshal(raw, &updated); err != nil {
		t.Fatal(err)
	}
	if len(updated.Upstreams) != 2 || updated.Upstreams[0].UpstreamID != uB.ID || updated.Upstreams[1].UpstreamID != uA.ID {
		t.Fatalf("PUT response member order = %+v", updated.Upstreams)
	}

	// No restart and no sleep: next gateway request must follow the new order.
	gwStatus, gwBody = gatewayJSON(t, client, server.URL, dsName)
	if gwStatus != http.StatusOK || string(gwBody) != `{"id":"B"}` || hitsA.Load() != 1 || hitsB.Load() != 1 {
		t.Fatalf("immediately after PUT gateway = %d %s hitsA=%d hitsB=%d, want B", gwStatus, gwBody, hitsA.Load(), hitsB.Load())
	}
	gwStatus, gwBody = gatewayJSON(t, client, server.URL, dsName)
	if gwStatus != http.StatusOK || string(gwBody) != `{"id":"B"}` || hitsB.Load() != 2 {
		t.Fatalf("third request after PUT = %d %s hitsB=%d", gwStatus, gwBody, hitsB.Load())
	}
}

func TestHardeningMultiInstanceStickyFailoverSharedPinAndConcurrency(t *testing.T) {
	newMemberUpstream := func(id string) (*httptest.Server, *atomic.Int32, *atomic.Int32) {
		status := &atomic.Int32{}
		hits := &atomic.Int32{}
		status.Store(http.StatusOK)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if code := int(status.Load()); code != http.StatusOK {
				w.WriteHeader(code)
				_, _ = io.WriteString(w, `{"error":"upstream failure"}`)
				return
			}
			_, _ = io.WriteString(w, `{"id":"`+id+`"}`)
		}))
		return srv, status, hits
	}

	s1, status1, hits1 := newMemberUpstream("s1")
	defer s1.Close()
	s2, _, hits2 := newMemberUpstream("s2")
	defer s2.Close()

	st1 := newTestStore(t)
	defer st1.Close()
	st2 := testenv.Open(t)
	defer st2.Close()

	// Two fully independent gateway instances (own Store pool, Runtime manager, Settings and HTTP server).
	server1 := httptest.NewServer(assemble(t, st1, runtimepkg.New(st1, 3, time.Minute), nil))
	defer server1.Close()
	server2 := httptest.NewServer(assemble(t, st2, runtimepkg.New(st2, 3, time.Minute), nil))
	defer server2.Close()

	token := e2eShortToken(t)
	uS1 := e2eCreateUpstreamHTTP(t, server1.Client(), server1.URL, "ms-s1-"+token, s1.URL)
	uS2 := e2eCreateUpstreamHTTP(t, server1.Client(), server1.URL, "ms-s2-"+token, s2.URL)

	policyBody := domain.PolicyInput{
		Name: "ms-sticky-" + token, Note: "multi instance sticky", Enabled: true, Mode: domain.OrderStickyFailover,
		Config: &domain.StrategyConfig{MaxAttempts: 3, RetryOn: []domain.RetryCondition{domain.RetryTransport, domain.RetryStatus5xx}},
		Upstreams: []domain.PolicyUpstreamBindingInput{
			{UpstreamID: uS1.ID, Enabled: true, Weight: 1},
			{UpstreamID: uS2.ID, Enabled: true, Weight: 1},
		},
	}
	status, raw := adminJSON(t, server1.Client(), server1.URL, http.MethodPost, "/admin/policies", policyBody)
	if status != http.StatusCreated {
		t.Fatalf("create sticky policy = %d %s", status, raw)
	}
	var policy domain.PolicyDetailRead
	if err := json.Unmarshal(raw, &policy); err != nil {
		t.Fatal(err)
	}

	dsName := "ds-ms-" + token
	status, raw = adminJSON(t, server1.Client(), server1.URL, http.MethodPost, "/admin/downstreams", map[string]any{
		"name": dsName, "note": "", "enabled": true, "policy_id": policy.ID,
	})
	if status != http.StatusCreated {
		t.Fatalf("create downstream = %d %s", status, raw)
	}

	ctx := context.Background()
	requireActiveBoth := func(want string) {
		t.Helper()
		for i, st := range []*store.Store{st1, st2} {
			got, err := st.ActiveUpstream(ctx, policy.ID, domain.OpenAIChat)
			if err != nil || got != want {
				t.Fatalf("store[%d] ActiveUpstream = (%q, %v), want %q", i, got, err, want)
			}
		}
	}

	// 1. Instance 1 completes a request on S1 and pins S1 in shared PostgreSQL.
	gwStatus, gwBody := gatewayJSON(t, server1.Client(), server1.URL, dsName)
	if gwStatus != http.StatusOK || string(gwBody) != `{"id":"s1"}` || hits1.Load() != 1 || hits2.Load() != 0 {
		t.Fatalf("step1 = %d %s hits1=%d hits2=%d", gwStatus, gwBody, hits1.Load(), hits2.Load())
	}
	requireActiveBoth(uS1.ID)

	// 2. Instance 2 (separate Runtime manager) observes the shared pin on S1.
	gwStatus, gwBody = gatewayJSON(t, server2.Client(), server2.URL, dsName)
	if gwStatus != http.StatusOK || string(gwBody) != `{"id":"s1"}` || hits1.Load() != 2 || hits2.Load() != 0 {
		t.Fatalf("step2 = %d %s hits1=%d hits2=%d", gwStatus, gwBody, hits1.Load(), hits2.Load())
	}

	// 3. 422 is not a retry condition: returned to client, S2 untouched, pin stays S1.
	status1.Store(http.StatusUnprocessableEntity)
	gwStatus, _ = gatewayJSON(t, server2.Client(), server2.URL, dsName)
	if gwStatus != http.StatusUnprocessableEntity || hits1.Load() != 3 || hits2.Load() != 0 {
		t.Fatalf("step3 (422) = %d hits1=%d hits2=%d", gwStatus, hits1.Load(), hits2.Load())
	}
	requireActiveBoth(uS1.ID)

	// 4. 500 is retryable: instance 2 switches to S2 and commits pin S2 to PostgreSQL.
	status1.Store(http.StatusInternalServerError)
	gwStatus, gwBody = gatewayJSON(t, server2.Client(), server2.URL, dsName)
	if gwStatus != http.StatusOK || string(gwBody) != `{"id":"s2"}` || hits1.Load() != 4 || hits2.Load() != 1 {
		t.Fatalf("step4 (500 failover) = %d %s hits1=%d hits2=%d", gwStatus, gwBody, hits1.Load(), hits2.Load())
	}
	requireActiveBoth(uS2.ID)

	// 5. S1 recovers but instance 1 still uses pinned S2 without automatic fallback.
	status1.Store(http.StatusOK)
	gwStatus, gwBody = gatewayJSON(t, server1.Client(), server1.URL, dsName)
	if gwStatus != http.StatusOK || string(gwBody) != `{"id":"s2"}` || hits1.Load() != 4 || hits2.Load() != 2 {
		t.Fatalf("step5 (no auto fallback) = %d %s hits1=%d hits2=%d", gwStatus, gwBody, hits1.Load(), hits2.Load())
	}

	// 6. 16 concurrent requests across both instances all succeed; final pin converges to a member.
	type gwResult struct {
		status int
		err    error
	}
	const totalConcurrent = 16
	results := make([]gwResult, totalConcurrent)
	var wg sync.WaitGroup
	for i := 0; i < totalConcurrent; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			base := server1.URL
			client := server1.Client()
			if idx%2 == 1 {
				base = server2.URL
				client = server2.Client()
			}
			code, _, err := e2eGatewayDo(client, base, dsName)
			results[idx] = gwResult{status: code, err: err}
		}(i)
	}
	wg.Wait()
	for i, r := range results {
		if r.err != nil || r.status != http.StatusOK {
			t.Fatalf("concurrent request %d failed: status=%d err=%v", i, r.status, r.err)
		}
	}
	pin1, err := st1.ActiveUpstream(ctx, policy.ID, domain.OpenAIChat)
	if err != nil {
		t.Fatal(err)
	}
	pin2, err := st2.ActiveUpstream(ctx, policy.ID, domain.OpenAIChat)
	if err != nil {
		t.Fatal(err)
	}
	if pin1 != pin2 || (pin1 != uS1.ID && pin1 != uS2.ID) {
		t.Fatalf("final shared pin mismatch: st1=%q st2=%q, want shared member pin", pin1, pin2)
	}
}

func TestHardeningPolicyDryRunRoutesUnderHTTPAPIAndBearerAuth(t *testing.T) {
	var upstreamHits atomic.Int32
	upstreamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"real-upstream"}`)
	}))
	defer upstreamSrv.Close()

	st := newTestStore(t)
	defer st.Close()
	server := httptest.NewServer(assemble(t, st, runtimepkg.New(st, 3, time.Minute), nil))
	defer server.Close()
	client := server.Client()

	token := e2eShortToken(t)
	u1 := e2eCreateUpstreamHTTP(t, client, server.URL, "dr-u1-"+token, upstreamSrv.URL)
	u2 := e2eCreateUpstreamHTTP(t, client, server.URL, "dr-u2-"+token, upstreamSrv.URL)

	status, raw := adminJSON(t, client, server.URL, http.MethodPost, "/admin/policies", domain.PolicyInput{
		Name: "dr-pol-" + token, Enabled: true, Mode: domain.OrderFailover,
		Config: &domain.StrategyConfig{MaxAttempts: 3, RetryOn: domain.DefaultRetryConditions()},
		Upstreams: []domain.PolicyUpstreamBindingInput{
			{UpstreamID: u1.ID, Enabled: true, Weight: 1},
			{UpstreamID: u2.ID, Enabled: true, Weight: 1},
		},
	})
	if status != http.StatusCreated {
		t.Fatalf("create policy = %d %s", status, raw)
	}
	var policy domain.PolicyDetailRead
	if err := json.Unmarshal(raw, &policy); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	countCursors := func() int {
		t.Helper()
		var n int
		if err := st.Pool().QueryRow(ctx, `SELECT count(*) FROM policy_cursors`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	beforeCursors := countCursors()

	draft := domain.PolicyInput{
		Name: "dr-draft-" + token, Enabled: true, Mode: domain.OrderFailover,
		Upstreams: []domain.PolicyUpstreamBindingInput{
			{UpstreamID: u2.ID, Enabled: true, Weight: 1},
			{UpstreamID: u1.ID, Enabled: true, Weight: 1},
		},
	}

	endpoints := []struct {
		path string
		body map[string]any
	}{
		{
			path: "/admin/policies/dry-run",
			body: map[string]any{"policy": draft, "protocol": domain.OpenAIChat},
		},
		{
			path: "/admin/policies/dry-run-compare",
			body: map[string]any{"policy_id": policy.ID, "policy": draft, "protocol": domain.OpenAIChat},
		},
	}

	for _, ep := range endpoints {
		rawBody, err := json.Marshal(ep.body)
		if err != nil {
			t.Fatal(err)
		}
		// Missing Authorization header.
		code, respBody, err := e2eRawHTTP(client, http.MethodPost, server.URL+ep.path, "", rawBody)
		if err != nil || code != http.StatusUnauthorized || !strings.Contains(string(respBody), "unauthorized") {
			t.Fatalf("%s missing bearer = %d %s err=%v", ep.path, code, respBody, err)
		}
		// Wrong Bearer token.
		code, respBody, err = e2eRawHTTP(client, http.MethodPost, server.URL+ep.path, "wrong-bearer-secret", rawBody)
		if err != nil || code != http.StatusUnauthorized || !strings.Contains(string(respBody), "unauthorized") {
			t.Fatalf("%s wrong bearer = %d %s err=%v", ep.path, code, respBody, err)
		}
	}

	// Authenticated dry-run through httpapi.Server returns the full dry-run object.
	dryStatus, dryRaw := adminJSON(t, client, server.URL, http.MethodPost, "/admin/policies/dry-run", endpoints[0].body)
	if dryStatus != http.StatusOK {
		t.Fatalf("authorized dry-run = %d %s", dryStatus, dryRaw)
	}
	var dryObj map[string]any
	if err := json.Unmarshal(dryRaw, &dryObj); err != nil {
		t.Fatal(err)
	}
	dryCands, ok := dryObj["candidates"].([]any)
	if !ok || dryCands == nil || len(dryCands) != 2 || dryCands[0].(map[string]any)["id"] != u2.ID {
		t.Fatalf("dry-run candidates = %v, want draft order [%s, %s]", dryObj["candidates"], u2.ID, u1.ID)
	}
	if fb, ok := dryObj["fallback"].(map[string]any); !ok || fb == nil {
		t.Fatalf("dry-run fallback = %v, want non-null object", dryObj["fallback"])
	}
	if _, ok := dryObj["scores"].(map[string]any); !ok {
		t.Fatalf("dry-run scores missing or not object: %v", dryObj["scores"])
	}

	// Authenticated dry-run-compare through httpapi.Server.
	cmpStatus, cmpRaw := adminJSON(t, client, server.URL, http.MethodPost, "/admin/policies/dry-run-compare", endpoints[1].body)
	if cmpStatus != http.StatusOK {
		t.Fatalf("authorized compare = %d %s", cmpStatus, cmpRaw)
	}
	var cmpObj map[string]any
	if err := json.Unmarshal(cmpRaw, &cmpObj); err != nil {
		t.Fatal(err)
	}
	if cmpObj["order_changed"] != true || cmpObj["first_candidate_changed"] != true {
		t.Fatalf("compare flags = %v / %v", cmpObj["order_changed"], cmpObj["first_candidate_changed"])
	}
	savedMap, okSaved := cmpObj["saved"].(map[string]any)
	draftMap, okDraft := cmpObj["draft"].(map[string]any)
	if !okSaved || !okDraft || savedMap == nil || draftMap == nil {
		t.Fatalf("compare saved/draft objects missing: %v", cmpObj)
	}
	if cmpObj["saved"].(map[string]any)["candidates"].([]any)[0].(map[string]any)["id"] != u1.ID {
		t.Fatalf("compare saved first candidate not u1: %v", savedMap["candidates"])
	}
	for _, key := range []string{"added", "removed", "added_names", "removed_names"} {
		if arr, ok := cmpObj[key].([]any); !ok || arr == nil {
			t.Fatalf("compare %s must be non-null array: %v", key, cmpObj[key])
		}
	}

	if got := countCursors(); got != beforeCursors {
		t.Fatalf("dry-run endpoints created cursor rows: %d -> %d", beforeCursors, got)
	}
	if upstreamHits.Load() != 0 {
		t.Fatalf("dry-run endpoints contacted upstream %d times", upstreamHits.Load())
	}
}
