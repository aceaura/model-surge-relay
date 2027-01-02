package compatcheck_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/compatcheck"
	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestCapabilityProbe2xxMustNotBlindlyPassInvalidOrErrorBodies(t *testing.T) {
	t.Run("html_200_vision_probe_warns_not_pass", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			if strings.Contains(string(raw), "image_url") {
				w.Header().Set("Content-Type", "text/html")
				_, _ = io.WriteString(w, `<html><body>upstream error page</body></html>`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
		}))
		defer srv.Close()
		d := draftFor(srv.URL, domain.OpenAIChat)
		d.Capabilities.Vision = domain.TriSupported
		report, err := compatcheck.NewRunner(nil, nil).CheckDraft(context.Background(), d, 3*time.Second, true)
		if err != nil {
			t.Fatal(err)
		}
		vis := itemByName(report, "vision")
		if vis.Status == domain.CompatItemPass {
			t.Fatalf("vision probe received 200 HTML but was marked pass: %+v", vis)
		}
	})

	t.Run("embedded_error_200_vision_probe_not_pass", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/json")
			if strings.Contains(string(raw), "image_url") {
				_, _ = io.WriteString(w, `{"error":{"message":"image input not supported","type":"invalid_request_error","code":"invalid_image"}}`)
				return
			}
			_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
		}))
		defer srv.Close()
		d := draftFor(srv.URL, domain.OpenAIChat)
		d.Capabilities.Vision = domain.TriSupported
		report, err := compatcheck.NewRunner(nil, nil).CheckDraft(context.Background(), d, 3*time.Second, true)
		if err != nil {
			t.Fatal(err)
		}
		vis := itemByName(report, "vision")
		if vis.Status != domain.CompatItemFail {
			t.Fatalf("embedded unsupported-image error in 200 must fail capability item, got %+v", vis)
		}
	})
}
