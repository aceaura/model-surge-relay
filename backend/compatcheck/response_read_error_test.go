package compatcheck_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/compatcheck"
	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestProbeBodyReadFailureKeepsReceivedHTTPStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Error("expected http.Hijacker")
			return
		}
		conn, rw, err := hj.Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		// Advertise a larger Content-Length than delivered and close the TCP connection:
		// client receives HTTP 200 headers but io.ReadAll fails with unexpected EOF.
		_, _ = rw.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 500\r\n\r\n{\"id\":\"partial\"")
		_ = rw.Flush()
	}))
	defer srv.Close()

	report, err := compatcheck.NewRunner(nil, nil).CheckDraft(context.Background(), draftFor(srv.URL, domain.OpenAIChat), 3*time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	if report.HTTPStatus != http.StatusOK {
		t.Fatalf("report.HTTPStatus = %d, want 200 (headers were received)", report.HTTPStatus)
	}
	if report.OverallStatus == domain.CompatOverallFailed {
		t.Fatalf("body truncation after HTTP 200 must not be reported as overall failed (network unreachable), summary=%q", report.Summary)
	}
	if strings.Contains(report.Summary, "without an HTTP response") {
		t.Fatalf("summary contradicts received HTTP 200: %q", report.Summary)
	}
	byName := map[string]domain.CompatibilityItem{}
	for _, item := range report.Items {
		byName[item.Name] = item
	}
	ep, ok := byName["protocol_endpoint"]
	if !ok || ep.Status != domain.CompatItemPass || ep.HTTPStatus != http.StatusOK {
		t.Fatalf("protocol_endpoint item = %+v, want pass with HTTP 200", ep)
	}
	if auth, ok := byName["auth"]; !ok || auth.HTTPStatus != http.StatusOK || strings.Contains(auth.Detail, "no HTTP response") {
		t.Fatalf("auth item = %+v, must not claim no HTTP response when 200 was received", auth)
	}
}
