package adminapi

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/reqlog"
	"github.com/aceaura/model-surge-relay/backend/settings"
)

type hardeningWriterStatsProvider struct {
	stats reqlog.WriterStats
}

func (p hardeningWriterStatsProvider) Stats() reqlog.WriterStats { return p.stats }

func TestUsagePolicyComparisonAdminAPI(t *testing.T) {
	st := testenv.Store(t)
	_ = testenv.RedisRequired(t)
	ctx := context.Background()
	logs := reqlog.NewRepo(st.Pool())
	handler := (&Server{Store: st, AdminKey: "admin-secret", Logs: logs}).Handler()

	if response := systemRequest(t, handler, http.MethodGet, "/admin/usage/policy-comparison", nil, false); response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated policy comparison = %d", response.Code)
	}

	response := systemRequest(t, handler, http.MethodGet, "/admin/usage/policy-comparison", nil, true)
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), `"rows":null`) || !strings.Contains(response.Body.String(), `"rows":[]`) {
		t.Fatalf("empty policy comparison = %d %s", response.Code, response.Body.String())
	}
	var emptyBody struct {
		Rows []reqlog.PolicyComparisonRow `json:"rows"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &emptyBody); err != nil || emptyBody.Rows == nil || len(emptyBody.Rows) != 0 {
		t.Fatalf("empty policy comparison rows = %+v err=%v", emptyBody.Rows, err)
	}

	createPricedUpstream := func(name, routing string) string {
		t.Helper()
		key := "secret-" + name
		up, err := st.CreateUpstream(ctx, domain.UpstreamInput{
			Name: name, Protocol: domain.OpenAIChat, BaseURL: "https://upstream.invalid",
			APIKey: &key, NativeModel: "native-" + name, Enabled: true,
		})
		if err != nil {
			t.Fatalf("CreateUpstream %s: %v", name, err)
		}
		if _, err := st.Pool().Exec(ctx, `UPDATE upstreams SET routing = $2::jsonb WHERE id = $1`, up.ID, routing); err != nil {
			t.Fatalf("update routing %s: %v", name, err)
		}
		return up.ID
	}
	u1 := createPricedUpstream("http-cmp-u1", `{"pricing":{"currency":"USD","input_micros_per_million":1000000,"output_micros_per_million":2000000,"cache_read_micros_per_million":500000,"request_micros":10}}`)
	u2 := createPricedUpstream("http-cmp-u2", `{"pricing":{"currency":"USD","input_micros_per_million":2000000,"output_micros_per_million":4000000,"request_micros":20}}`)

	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	const traceJSON = `{"schema":1}`
	insertLog := func(id string, created time.Time, policyID, policyName, mode string, attempts, status int, statusClass string, ttfb any, in, out, cache int64) {
		t.Helper()
		if _, err := st.Pool().Exec(ctx, `INSERT INTO request_logs
			(id, created_at, source, protocol, downstream_id, downstream_name, policy_id, policy_name, mode,
			 upstream_id, upstream_name, attempts, status, status_class, stream, ttfb_ms, duration_ms, input_tokens, output_tokens, cache_read_tokens, trace)
			VALUES ($1, $2, 'gateway', 'openai_chat', 'ds-http', 'public', $3, $4, $5,
			 '', '', $6, $7, $8, false, $9, 50, $10, $11, $12, $13::jsonb)`,
			id, created, policyID, policyName, mode, attempts, status, statusClass, ttfb, in, out, cache, traceJSON); err != nil {
			t.Fatalf("insert log %s: %v", id, err)
		}
	}
	insertAttempt := func(requestID string, seq int, upID string, started time.Time, ttfb any, status int, errKind any, retried bool, in, out, cache int64) {
		t.Helper()
		if _, err := st.Pool().Exec(ctx, `INSERT INTO request_attempts
			(request_id, seq, upstream_id, upstream_name, started_at, ttfb_ms, duration_ms, status, error_kind, committed, cooled, retried, input_tokens, output_tokens, cache_read_tokens)
			VALUES ($1, $2, $3, $4, $5, $6, 50, $7, $8, false, false, $9, $10, $11, $12)`,
			requestID, seq, upID, "name-"+upID, started, ttfb, status, errKind, retried, in, out, cache); err != nil {
			t.Fatalf("insert attempt %s/%d: %v", requestID, seq, err)
		}
	}

	// Policy HTTP-1 has 2 requests; request 1 costs (800*1 + 200*0.5 + 100*2 + 10) = 1110 micros,
	// request 2 costs (100*1 + 20*2 + 10) + (200*2 + 50*4 + 20) = 150 + 620 = 770 micros (total 1880).
	insertLog("http-cmp-1", base, "pol-http-1", "HTTP Alpha", "failover", 1, 200, "success", 100, 1000, 100, 200)
	insertAttempt("http-cmp-1", 1, u1, base, 100, 200, nil, false, 1000, 100, 200)
	insertLog("http-cmp-2", base.Add(10*time.Minute), "pol-http-1", "HTTP Alpha", "failover", 2, 502, "upstream_error", nil, 200, 50, 0)
	insertAttempt("http-cmp-2", 1, u1, base.Add(10*time.Minute), 50, 502, "response", true, 100, 20, 0)
	insertAttempt("http-cmp-2", 2, u2, base.Add(10*time.Minute), 80, 502, "response", false, 200, 50, 0)
	// Policy HTTP-2 has 1 rejected request with no attempts.
	insertLog("http-cmp-3", base.Add(20*time.Minute), "pol-http-2", "HTTP Beta", "round_robin", 0, 429, "rejected", nil, 0, 0, 0)

	fetch := func(path string) ([]reqlog.PolicyComparisonRow, map[string]any) {
		t.Helper()
		resp := systemRequest(t, handler, http.MethodGet, path, nil, true)
		if resp.Code != http.StatusOK {
			t.Fatalf("GET %s = %d %s", path, resp.Code, resp.Body.String())
		}
		var decoded struct {
			Rows []reqlog.PolicyComparisonRow `json:"rows"`
		}
		if err := json.Unmarshal(resp.Body.Bytes(), &decoded); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		if decoded.Rows == nil {
			t.Fatalf("GET %s returned nil rows: %s", path, resp.Body.String())
		}
		var raw struct {
			Rows []map[string]any `json:"rows"`
		}
		if err := json.Unmarshal(resp.Body.Bytes(), &raw); err != nil || len(raw.Rows) == 0 {
			return decoded.Rows, nil
		}
		return decoded.Rows, raw.Rows[0]
	}

	rows, firstRaw := fetch("/admin/usage/policy-comparison?range=all")
	if len(rows) != 2 || rows[0].PolicyID != "pol-http-1" || rows[1].PolicyID != "pol-http-2" {
		t.Fatalf("policy comparison order = %+v", rows)
	}
	expectedKeys := []string{"policy_id", "policy_name", "mode", "requests", "success_rate", "retry_rate", "switch_rate",
		"ttfb_p50_ms", "ttfb_p95_ms", "estimated_cost_micros", "currency", "costs", "cache_hit_rate", "input_tokens", "output_tokens", "cache_read_tokens"}
	for _, key := range expectedKeys {
		if _, ok := firstRaw[key]; !ok {
			t.Fatalf("row missing JSON key %q: %v", key, firstRaw)
		}
	}

	alpha := rows[0]
	alphaP50, alphaP95, alphaSuccess, alphaRetry, alphaSwitch, alphaCache := 100.0, 100.0, 0.5, 0.5, 0.5, float64(200)/float64(1400)
	if alpha.PolicyName != "HTTP Alpha" || alpha.Mode != "failover" || alpha.Requests != 2 ||
		alpha.SuccessRate == nil || math.Abs(*alpha.SuccessRate-alphaSuccess) > 1e-9 ||
		alpha.RetryRate == nil || math.Abs(*alpha.RetryRate-alphaRetry) > 1e-9 ||
		alpha.SwitchRate == nil || math.Abs(*alpha.SwitchRate-alphaSwitch) > 1e-9 ||
		alpha.TTFBP50MS == nil || math.Abs(*alpha.TTFBP50MS-alphaP50) > 1e-9 ||
		alpha.TTFBP95MS == nil || math.Abs(*alpha.TTFBP95MS-alphaP95) > 1e-9 ||
		alpha.EstimatedCostMicros != 1880 || alpha.Currency != "USD" ||
		alpha.CacheHitRate == nil || math.Abs(*alpha.CacheHitRate-alphaCache) > 1e-9 ||
		alpha.InputTokens != 1200 || alpha.OutputTokens != 150 || alpha.CacheReadTokens != 200 {
		t.Fatalf("alpha comparison row = %+v", alpha)
	}
	if len(alpha.Costs) != 1 || alpha.Costs[0].Currency != "USD" ||
		math.Abs(alpha.Costs[0].EstimatedCostMicros-1880) > 1e-6 ||
		math.Abs(alpha.Costs[0].EstimatedCacheSavingsMicros-100) > 1e-6 ||
		alpha.Costs[0].CacheReadTokens != 200 {
		t.Fatalf("alpha costs = %+v", alpha.Costs)
	}

	beta := rows[1]
	if beta.Requests != 1 || beta.SuccessRate == nil || *beta.SuccessRate != 0 ||
		beta.TTFBP50MS != nil || beta.TTFBP95MS != nil || beta.CacheHitRate != nil ||
		beta.EstimatedCostMicros != 0 || beta.Currency != "" || beta.Costs == nil || len(beta.Costs) != 0 {
		t.Fatalf("beta comparison row = %+v", beta)
	}

	if byPolicy, _ := fetch("/admin/usage/policy-comparison?range=all&policy_id=pol-http-2"); len(byPolicy) != 1 || byPolicy[0].PolicyID != "pol-http-2" || byPolicy[0].Requests != 1 {
		t.Fatalf("policy_id filter rows = %+v", byPolicy)
	}
	if byClass, _ := fetch("/admin/usage/policy-comparison?range=all&status_class=upstream_error"); len(byClass) != 1 || byClass[0].PolicyID != "pol-http-1" || byClass[0].Requests != 1 {
		t.Fatalf("status_class filter rows = %+v", byClass)
	}
	fromTo := "/admin/usage/policy-comparison?from=" + base.Add(5*time.Minute).Format(time.RFC3339) + "&to=" + base.Add(15*time.Minute).Format(time.RFC3339)
	if windowed, _ := fetch(fromTo); len(windowed) != 1 || windowed[0].PolicyID != "pol-http-1" || windowed[0].Requests != 1 || windowed[0].EstimatedCostMicros != 770 {
		t.Fatalf("from/to filter rows = %+v", windowed)
	}
	if ranged, _ := fetch("/admin/usage/policy-comparison?range=7d"); len(ranged) != 2 {
		t.Fatalf("range=7d rows = %+v", ranged)
	}

	for _, badQuery := range []string{"range=invalid", "from=not-rfc3339", "status_class=invalid", "source=bogus"} {
		resp := systemRequest(t, handler, http.MethodGet, "/admin/usage/policy-comparison?"+badQuery, nil, true)
		if resp.Code != http.StatusBadRequest {
			t.Fatalf("bad query %s = %d %s", badQuery, resp.Code, resp.Body.String())
		}
		var errBody struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(resp.Body.Bytes(), &errBody); err != nil || errBody.Error.Code != "invalid_request" {
			t.Fatalf("bad query %s error body = %s err=%v", badQuery, resp.Body.String(), err)
		}
	}
}

func TestSettingsLogWriterAndPGConnEnvAdminAPI(t *testing.T) {
	st := testenv.Store(t)
	_ = testenv.RedisRequired(t)
	service, err := settings.Load(context.Background(), settings.NewRepo(st.Pool()), settings.Settings{
		GatewayKey: "gateway-secret", CooldownThreshold: 3, CooldownDuration: time.Minute,
		ResponseHeaderTimeout: 2 * time.Second,
	}, "admin-secret")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MSR_PG_MAX_CONNS", "25")
	t.Setenv("MSR_PG_MIN_CONNS", "5")
	t.Setenv("MSR_PG_DSN", "postgres://super-secret-dsn")

	type envEntry struct {
		Name   string  `json:"name"`
		Value  *string `json:"value"`
		Secret bool    `json:"secret"`
		Set    bool    `json:"set"`
	}
	type settingsResponse struct {
		Settings  settings.Input      `json:"settings"`
		Env       []envEntry          `json:"env"`
		LogWriter *reqlog.WriterStats `json:"log_writer"`
	}

	readSettings := func(s *Server) (settingsResponse, string) {
		t.Helper()
		resp := systemRequest(t, s.Handler(), http.MethodGet, "/admin/settings", nil, true)
		if resp.Code != http.StatusOK {
			t.Fatalf("get settings = %d %s", resp.Code, resp.Body.String())
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(resp.Body.Bytes(), &raw); err != nil {
			t.Fatal(err)
		}
		if _, ok := raw["log_writer"]; !ok {
			t.Fatalf("settings response missing log_writer: %s", resp.Body.String())
		}
		var body settingsResponse
		if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body, resp.Body.String()
	}

	// Nil LogWriter falls back to zero WriterStats.
	nilServer := &Server{Store: st, AdminKey: "admin-secret", Settings: service}
	zeroBody, zeroRaw := readSettings(nilServer)
	if zeroBody.LogWriter == nil || *zeroBody.LogWriter != (reqlog.WriterStats{}) || !strings.Contains(zeroRaw, `"failed_batches":0`) {
		t.Fatalf("nil log writer stats = %+v body=%s", zeroBody.LogWriter, zeroRaw)
	}

	statsByName := func(body settingsResponse) map[string]envEntry {
		out := make(map[string]envEntry, len(body.Env))
		for _, entry := range body.Env {
			out[entry.Name] = entry
		}
		return out
	}
	zeroEnv := statsByName(zeroBody)
	for name, wantValue := range map[string]string{"MSR_PG_MAX_CONNS": "25", "MSR_PG_MIN_CONNS": "5"} {
		entry, ok := zeroEnv[name]
		if !ok || entry.Secret || !entry.Set || entry.Value == nil || *entry.Value != wantValue {
			t.Fatalf("env %s = %+v (present=%v)", name, entry, ok)
		}
	}
	for _, secretName := range []string{"MSR_PG_DSN", "MSR_ADMIN_KEY"} {
		if entry, ok := zeroEnv[secretName]; ok && (entry.Value != nil) {
			t.Fatalf("secret env %s exposed value: %+v", secretName, entry)
		}
	}
	if strings.Contains(zeroRaw, "super-secret-dsn") {
		t.Fatalf("settings leaked DSN secret: %s", zeroRaw)
	}

	// Non-nil LogWriter uses Stats(); *reqlog.Writer satisfies WriterStatsProvider.
	var _ WriterStatsProvider = (*reqlog.Writer)(nil)
	wantStats := reqlog.WriterStats{Queued: 9, Written: 4321, Dropped: 17, FailedBatches: 3}
	writerServer := &Server{Store: st, AdminKey: "admin-secret", Settings: service,
		LogWriter: hardeningWriterStatsProvider{stats: wantStats}}
	writerBody, _ := readSettings(writerServer)
	if writerBody.LogWriter == nil || *writerBody.LogWriter != wantStats {
		t.Fatalf("stub log writer stats = %+v, want %+v", writerBody.LogWriter, wantStats)
	}

	liveWriter := reqlog.NewWriter(reqlog.NewRepo(st.Pool()), nil, reqlog.WriterOptions{})
	for i := 0; i < 3; i++ {
		if !liveWriter.Enqueue(reqlog.RequestLog{RequestID: "queued-log"}) {
			t.Fatal("enqueue to unstarted writer failed")
		}
	}
	liveServer := &Server{Store: st, AdminKey: "admin-secret", Settings: service, LogWriter: liveWriter}
	liveBody, _ := readSettings(liveServer)
	if liveBody.LogWriter == nil || liveBody.LogWriter.Queued != 3 {
		t.Fatalf("live writer stats = %+v, want queued=3", liveBody.LogWriter)
	}
}

func TestSettingsStreamIdleTimeoutAdminAPI(t *testing.T) {
	st := testenv.Store(t)
	_ = testenv.RedisRequired(t)
	service, err := settings.Load(context.Background(), settings.NewRepo(st.Pool()), settings.Settings{
		GatewayKey: "gateway-secret", CooldownThreshold: 3, CooldownDuration: time.Minute,
		ResponseHeaderTimeout: 2 * time.Second,
	}, "admin-secret")
	if err != nil {
		t.Fatal(err)
	}
	handler := (&Server{Store: st, AdminKey: "admin-secret", Settings: service}).Handler()

	baseInput := service.Current().Input()
	if baseInput.StreamIdleTimeoutSeconds != 120 {
		t.Fatalf("default stream idle timeout = %d, want 120", baseInput.StreamIdleTimeoutSeconds)
	}

	for _, test := range []struct {
		input    int
		wantIdle int
	}{
		{input: 0, wantIdle: 120},
		{input: 120, wantIdle: 120},
		{input: 5, wantIdle: 5},
		{input: 3600, wantIdle: 3600},
	} {
		payload := baseInput
		payload.StreamIdleTimeoutSeconds = test.input
		resp := systemRequest(t, handler, http.MethodPut, "/admin/settings", payload, true)
		if resp.Code != http.StatusOK {
			t.Fatalf("PUT stream_idle_timeout_seconds=%d = %d %s", test.input, resp.Code, resp.Body.String())
		}
		var updated struct {
			StreamIdleTimeoutSeconds int    `json:"stream_idle_timeout_seconds"`
			UpdatedAt                string `json:"updated_at"`
		}
		if err := json.Unmarshal(resp.Body.Bytes(), &updated); err != nil {
			t.Fatal(err)
		}
		if updated.StreamIdleTimeoutSeconds != test.wantIdle || updated.UpdatedAt == "" {
			t.Fatalf("PUT %d response = %+v", test.input, updated)
		}
		current := service.Current()
		if current.Input().StreamIdleTimeoutSeconds != test.wantIdle || current.StreamIdleTimeout != time.Duration(test.wantIdle)*time.Second {
			t.Fatalf("service snapshot after PUT %d = %+v", test.input, current)
		}
		// Persisted row must round-trip the same effective value.
		reloaded, err := settings.Load(context.Background(), settings.NewRepo(st.Pool()), settings.Settings{}, "admin-secret")
		if err != nil || reloaded.Current().Input().StreamIdleTimeoutSeconds != test.wantIdle {
			t.Fatalf("reloaded settings for %d = %+v err=%v", test.input, reloaded, err)
		}
	}

	lastValid := service.Current().Input().StreamIdleTimeoutSeconds
	for _, bad := range []int{3, 4, -1, 3601} {
		payload := baseInput
		payload.StreamIdleTimeoutSeconds = bad
		resp := systemRequest(t, handler, http.MethodPut, "/admin/settings", payload, true)
		if resp.Code != http.StatusBadRequest {
			t.Fatalf("PUT stream_idle_timeout_seconds=%d = %d, want 400 %s", bad, resp.Code, resp.Body.String())
		}
		var errBody struct {
			Error struct {
				Code  string `json:"code"`
				Field string `json:"field"`
			} `json:"error"`
		}
		if err := json.Unmarshal(resp.Body.Bytes(), &errBody); err != nil {
			t.Fatal(err)
		}
		if errBody.Error.Code != "invalid_request" || errBody.Error.Field != "stream_idle_timeout_seconds" {
			t.Fatalf("PUT %d error = %+v, want invalid_request/stream_idle_timeout_seconds", bad, errBody.Error)
		}
		if got := service.Current().Input().StreamIdleTimeoutSeconds; got != lastValid {
			t.Fatalf("failed PUT %d mutated settings: got %d want %d", bad, got, lastValid)
		}
	}

	// Unknown fields such as updated_at / log_writer are rejected by decode.
	rawMap := map[string]any{}
	encodedBase, err := json.Marshal(baseInput)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(encodedBase, &rawMap); err != nil {
		t.Fatal(err)
	}
	if len(rawMap) != 7 {
		t.Fatalf("settings.Input marshaled to %d keys, want 7: %v", len(rawMap), rawMap)
	}
	rawMap["updated_at"] = time.Now().UTC().Format(time.RFC3339)
	if resp := systemRequest(t, handler, http.MethodPut, "/admin/settings", rawMap, true); resp.Code != http.StatusBadRequest {
		t.Fatalf("PUT with updated_at = %d, want 400", resp.Code)
	}
	delete(rawMap, "updated_at")
	rawMap["log_retention_days"] = 7
	if resp := systemRequest(t, handler, http.MethodPut, "/admin/settings", rawMap, true); resp.Code != http.StatusBadRequest {
		t.Fatalf("PUT with removed log_retention_days = %d, want 400", resp.Code)
	}
	delete(rawMap, "log_retention_days")
	rawMap["capture_bodies"] = true
	if resp := systemRequest(t, handler, http.MethodPut, "/admin/settings", rawMap, true); resp.Code != http.StatusBadRequest {
		t.Fatalf("PUT with removed capture_bodies = %d, want 400", resp.Code)
	}
}
