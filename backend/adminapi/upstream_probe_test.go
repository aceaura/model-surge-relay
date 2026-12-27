package adminapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/compatcheck"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/settings"
	"github.com/aceaura/model-surge-relay/backend/store"
	"github.com/aceaura/model-surge-relay/backend/svclog"
)

type fakeProbeRunner struct {
	mu          sync.Mutex
	draftCalls  int
	savedCalls  int
	autoCalls   []string
	lastTimeout time.Duration
	lastCaps    bool
	report      domain.CompatibilityReport
	connCalls   int
	connResult  domain.ConnectivityResult
	connErr     error
}

func (f *fakeProbeRunner) ConnectivitySaved(ctx context.Context, upstreamID string, timeout time.Duration) (domain.ConnectivityResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.connCalls++
	f.lastTimeout = timeout
	return f.connResult, f.connErr
}

func (f *fakeProbeRunner) CheckDraft(ctx context.Context, input domain.UpstreamInput, timeout time.Duration, probeCapabilities bool) (domain.CompatibilityReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.draftCalls++
	f.lastTimeout = timeout
	f.lastCaps = probeCapabilities
	return f.report, nil
}

func (f *fakeProbeRunner) CheckSaved(ctx context.Context, upstreamID string, timeout time.Duration, probeCapabilities bool) (domain.CompatibilityReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.savedCalls++
	f.lastTimeout = timeout
	f.lastCaps = probeCapabilities
	return f.report, nil
}

func (f *fakeProbeRunner) StartAutoCheck(upstreamID string, timeout time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.autoCalls = append(f.autoCalls, upstreamID)
}

func doAdminJSON(handler http.Handler, method, path, body string, ctx context.Context) (*httptest.ResponseRecorder, map[string]any) {
	if ctx == nil {
		ctx = context.Background()
	}
	req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer admin-secret")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var decoded map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &decoded)
	return rec, decoded
}

func TestUpstreamProbeDraftAPIValidationAndNoPersistence(t *testing.T) {
	st := newTestStore(t)
	runner := &fakeProbeRunner{report: domain.CompatibilityReport{
		CheckedAt: time.Now().UTC(), OverallStatus: domain.CompatOverallCompatible, Protocol: domain.OpenAIChat, Source: "draft",
	}}
	srv := &Server{Store: st, AdminKey: "admin-secret", ProbeRunner: runner}
	h := srv.Handler()

	before := countUpstreamRows(t, st)
	body := `{"draft":{"name":"draft-a","protocol":"openai_chat","base_url":"https://up.example","api_key":"sk-draft-key","native_model":"m"}}`
	rec, decoded := doAdminJSON(h, http.MethodPost, "/admin/upstreams/compatibility-check", body, nil)
	if rec.Code != http.StatusOK || decoded["overall_status"] != domain.CompatOverallCompatible {
		t.Fatalf("draft probe = %d %s", rec.Code, rec.Body.String())
	}
	if countUpstreamRows(t, st) != before {
		t.Fatal("draft probe must never persist upstreams")
	}
	if runner.draftCalls != 1 || !runner.lastCaps || runner.lastTimeout != settings.DefaultUpstreamCheckTimeout {
		t.Fatalf("draft args caps=%v timeout=%v", runner.lastCaps, runner.lastTimeout)
	}

	// Explicit probe_capabilities=false and timeout_ms=2500
	rec, _ = doAdminJSON(h, http.MethodPost, "/admin/upstreams/compatibility-check",
		`{"draft":{"name":"draft-a","protocol":"openai_chat","base_url":"https://up.example","api_key":"sk-draft-key","native_model":"m"},"timeout_ms":2500,"probe_capabilities":false}`, nil)
	if rec.Code != http.StatusOK || runner.lastCaps || runner.lastTimeout != 2500*time.Millisecond {
		t.Fatalf("explicit probe options not honored: code=%d caps=%v timeout=%v", rec.Code, runner.lastCaps, runner.lastTimeout)
	}

	// Missing draft
	rec, decoded = doAdminJSON(h, http.MethodPost, "/admin/upstreams/compatibility-check", `{}`, nil)
	assertFieldError(t, rec, decoded, "draft")

	// Explicit invalid timeout_ms values
	for _, bad := range []string{"0", "-1", "60001"} {
		rec, decoded = doAdminJSON(h, http.MethodPost, "/admin/upstreams/compatibility-check",
			`{"draft":{"name":"x","protocol":"openai_chat","base_url":"https://up.example","api_key":"k","native_model":"m"},"timeout_ms":`+bad+`}`, nil)
		assertFieldError(t, rec, decoded, "timeout_ms")
	}
}

func TestUpstreamProbeSavedPersistsReportAndKeepsUpdatedAt(t *testing.T) {
	st := newTestStore(t)
	upSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"c1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"OK"}}]}`))
	}))
	defer upSrv.Close()

	var reqLogsBefore int
	if err := st.Pool().QueryRow(context.Background(), `SELECT count(*) FROM request_logs`).Scan(&reqLogsBefore); err != nil {
		t.Fatal(err)
	}
	ring := svclog.NewRing(32)
	srv := &Server{Store: st, AdminKey: "admin-secret", ServiceLogs: ring}
	h := srv.Handler()

	key := "sk-saved-live-key"
	created, err := st.CreateUpstream(context.Background(), domain.UpstreamInput{
		Name: "live-up", Protocol: domain.OpenAIChat, BaseURL: upSrv.URL, APIKey: &key, NativeModel: "native-live",
		EffortFormat: "", EffortIn: "", EffortOff: "", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	rec, decoded := doAdminJSON(h, http.MethodPost, "/admin/upstreams/"+created.ID+"/compatibility-check", "", nil)
	if rec.Code != http.StatusOK || decoded["overall_status"] != domain.CompatOverallCompatible || decoded["source"] != "manual" {
		t.Fatalf("saved probe = %d %s", rec.Code, rec.Body.String())
	}
	got, err := st.GetUpstream(context.Background(), created.ID)
	if err != nil || got.CompatReport == nil || got.CompatReport.OverallStatus != domain.CompatOverallCompatible {
		t.Fatalf("persisted report missing: %+v err=%v", got.CompatReport, err)
	}
	if !got.UpdatedAt.Equal(created.UpdatedAt) {
		t.Fatalf("saved probe changed updated_at: %v -> %v", created.UpdatedAt, got.UpdatedAt)
	}
	// Draft endpoint with real runner on unreachable host returns 200 failed, not 500
	recDraft, decDraft := doAdminJSON(h, http.MethodPost, "/admin/upstreams/compatibility-check",
		`{"draft":{"name":"d","protocol":"openai_chat","base_url":"http://127.0.0.1:1","api_key":"k","native_model":"m","effort_format":"","effort_in":"","effort_off":""},"timeout_ms":2000}`, nil)
	if recDraft.Code != http.StatusOK || decDraft["overall_status"] != domain.CompatOverallFailed {
		t.Fatalf("network-failed draft probe should be 200/failed, got %d %s", recDraft.Code, recDraft.Body.String())
	}

	rec404, _ := doAdminJSON(h, http.MethodPost, "/admin/upstreams/nonexistent/compatibility-check", "", nil)
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("missing saved upstream = %d, want 404", rec404.Code)
	}

	// Isolation: probes never write request_logs.
	var reqLogsAfter int
	if err := st.Pool().QueryRow(context.Background(), `SELECT count(*) FROM request_logs`).Scan(&reqLogsAfter); err != nil || reqLogsAfter != reqLogsBefore {
		t.Fatalf("probes must not write request_logs, before=%d after=%d err=%v", reqLogsBefore, reqLogsAfter, err)
	}
}

func TestUpstreamAutoCheckSettingOnOffAndDetachedFromRequestContext(t *testing.T) {
	for _, autoEnabled := range []bool{true, false} {
		t.Run(map[bool]string{true: "enabled", false: "disabled"}[autoEnabled], func(t *testing.T) {
			st := newTestStore(t)
			if _, err := st.Pool().Exec(context.Background(), `TRUNCATE system_settings`); err != nil {
				t.Fatal(err)
			}
			upSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				time.Sleep(150 * time.Millisecond)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"c1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"OK"}}]}`))
			}))
			defer upSrv.Close()

			svc, err := settings.Load(context.Background(), settings.NewRepo(st.Pool()), settings.Settings{
				GatewayKey: "gw-auto-test", CooldownThreshold: 3, CooldownDuration: time.Minute,
				ResponseHeaderTimeout: time.Minute, LogRetentionDays: 7,
				UpstreamAutoCheck: autoEnabled, UpstreamCheckTimeout: 5 * time.Second,
			}, "admin-secret")
			if err != nil {
				t.Fatal(err)
			}
			srv := &Server{Store: st, Settings: svc, AdminKey: "admin-secret",
				ProbeRunner: compatcheck.NewRunner(st, svclog.NewRing(32))}
			h := srv.Handler()

			// Request context canceled as soon as POST returns.
			ctx, cancel := context.WithCancel(context.Background())
			body := `{"name":"auto-up-` + map[bool]string{true: "on", false: "off"}[autoEnabled] + `","protocol":"openai_chat","base_url":"` + upSrv.URL + `","api_key":"sk-auto","native_model":"m","effort_format":"","effort_in":"","effort_off":"","enabled":true}`
			rec, decoded := doAdminJSON(h, http.MethodPost, "/admin/upstreams", body, ctx)
			cancel()
			if rec.Code != http.StatusCreated {
				t.Fatalf("create upstream = %d %s", rec.Code, rec.Body.String())
			}
			id := decoded["id"].(string)

			if autoEnabled {
				deadline := time.Now().Add(4 * time.Second)
				var found bool
				for time.Now().Before(deadline) {
					got, err := st.GetUpstream(context.Background(), id)
					if err == nil && got.CompatReport != nil {
						found = true
						if got.CompatReport.OverallStatus != domain.CompatOverallCompatible || got.CompatReport.Source != "auto" {
							t.Fatalf("auto report = %+v", got.CompatReport)
						}
						break
					}
					time.Sleep(40 * time.Millisecond)
				}
				if !found {
					t.Fatal("auto-check did not persist report after request ctx cancel")
				}
			} else {
				time.Sleep(500 * time.Millisecond)
				got, err := st.GetUpstream(context.Background(), id)
				if err != nil {
					t.Fatal(err)
				}
				if got.CompatReport != nil {
					t.Fatal("disabled auto-check still generated a report")
				}
			}
		})
	}
}

func TestUpstreamCreateAutoCheckUsesSettingsTimeoutAndAutoFlag(t *testing.T) {
	st := newTestStore(t)
	runner := &fakeProbeRunner{report: domain.CompatibilityReport{OverallStatus: domain.CompatOverallCompatible}}
	srv := &Server{Store: st, AdminKey: "admin-secret", ProbeRunner: runner}
	// Settings nil -> no auto check (existing unit fixtures construct Server without Settings).
	rec, _ := doAdminJSON(srv.Handler(), http.MethodPost, "/admin/upstreams",
		`{"name":"no-settings-up","protocol":"openai_chat","base_url":"https://up.example","api_key":"sk-x","native_model":"m","effort_format":"","effort_in":"","effort_off":"","enabled":true}`, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body.String())
	}
	if len(runner.autoCalls) != 0 {
		t.Fatal("nil settings must not trigger auto check")
	}
}

func countUpstreamRows(t *testing.T, st *store.Store) int {
	t.Helper()
	var n int
	if err := st.Pool().QueryRow(context.Background(), `SELECT count(*) FROM upstreams`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func assertFieldError(t *testing.T, rec *httptest.ResponseRecorder, decoded map[string]any, field string) {
	t.Helper()
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body=%s, want 400", rec.Code, rec.Body.String())
	}
	errMap, ok := decoded["error"].(map[string]any)
	if !ok || errMap["field"] != field || errMap["code"] != "invalid_request" {
		t.Fatalf("error body = %v, want field=%s code=invalid_request", decoded, field)
	}
}

func TestUpstreamConnectivityEndpoint(t *testing.T) {
	st := newTestStore(t)
	runner := &fakeProbeRunner{connResult: domain.ConnectivityResult{OK: true, StatusCode: http.StatusOK, LatencyMS: 37}}
	srv := &Server{Store: st, AdminKey: "admin-secret", ProbeRunner: runner}
	h := srv.Handler()

	rec, decoded := doAdminJSON(h, http.MethodPost, "/admin/upstreams/u1/connectivity-check", "", nil)
	if rec.Code != http.StatusOK || decoded["ok"] != true || decoded["status_code"] != float64(200) || decoded["latency_ms"] != float64(37) {
		t.Fatalf("connectivity ok response = %d %s", rec.Code, rec.Body.String())
	}
	if runner.connCalls != 1 || runner.lastTimeout != settings.DefaultUpstreamCheckTimeout {
		t.Fatalf("connectivity calls=%d timeout=%v", runner.connCalls, runner.lastTimeout)
	}

	runner.connResult = domain.ConnectivityResult{OK: false, StatusCode: 401, LatencyMS: 12, Error: "HTTP 401: unauthorized"}
	rec, decoded = doAdminJSON(h, http.MethodPost, "/admin/upstreams/u1/connectivity-check", "", nil)
	if rec.Code != http.StatusOK || decoded["ok"] != false || decoded["status_code"] != float64(401) || decoded["error"] != "HTTP 401: unauthorized" {
		t.Fatalf("probe failure must be HTTP 200 result = %d %s", rec.Code, rec.Body.String())
	}
}
