package httpapi

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRequestLoggerSkipsHealthAndServiceLogs(t *testing.T) {
	var output bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&output, nil))
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	handler := RequestLogger(log, next)
	for _, path := range []string{"/healthz", "/admin/logs/service"} {
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, path, nil))
	}
	if output.Len() != 0 {
		t.Fatalf("skipped request was logged: %s", output.String())
	}
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/admin/upstreams?secret=value", nil))
	line := output.String()
	if !strings.Contains(line, `"path":"/admin/upstreams"`) || strings.Contains(line, "secret=value") {
		t.Fatalf("unexpected request log: %s", line)
	}
}
