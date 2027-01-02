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

// A 4xx that is not about the probed capability (token ceilings, content policy,
// an unrelated malformed field) proves nothing about the capability, so it must
// stay inconclusive instead of being written back as "unsupported".
func TestCapabilityProbeUnrelated4xxStaysInconclusive(t *testing.T) {
	bodies := []struct {
		name string
		body string
	}{
		{"token_ceiling", `{"error":{"message":"max_tokens is too large: 4096 > 2048","type":"invalid_request_error"}}`},
		{"content_policy", `{"error":{"message":"content policy violation","type":"invalid_request_error"}}`},
		{"unrelated_field", `{"error":{"message":"unexpected field temperature in request","type":"invalid_request_error"}}`},
	}
	for _, test := range bodies {
		t.Run(test.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				w.Header().Set("Content-Type", "application/json")
				if strings.Contains(string(raw), "image_url") {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, test.body)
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
			if vis.Status != domain.CompatItemWarn {
				t.Fatalf("unrelated 400 must be inconclusive, got %+v", vis)
			}
			if !strings.Contains(vis.Detail, "inconclusive") {
				t.Fatalf("detail should say inconclusive: %+v", vis)
			}
			if vis.HTTPStatus != http.StatusBadRequest {
				t.Fatalf("status must still be reported truthfully: %+v", vis)
			}
		})
	}
}

func TestCapabilityProbeEmbeddedUnrelatedErrorStaysInconclusive(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(string(raw), "image_url") {
			_, _ = io.WriteString(w, `{"error":{"message":"max_tokens is too large: 4096 > 2048","type":"invalid_request_error"}}`)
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
	if vis.Status != domain.CompatItemWarn {
		t.Fatalf("embedded unrelated error must be inconclusive, got %+v", vis)
	}
}

func TestCapabilityProbeCapabilitySpecific4xxStillFails(t *testing.T) {
	cases := []struct {
		name       string
		probeField string
		body       string
		item       string
		configure  func(*domain.UpstreamInput)
	}{
		{
			name:       "vision_400",
			probeField: "image_url",
			body:       `{"error":{"message":"This model does not support image input","type":"invalid_request_error"}}`,
			item:       "vision",
			configure:  func(d *domain.UpstreamInput) { d.Capabilities.Vision = domain.TriSupported },
		},
		{
			name:       "reasoning_400",
			probeField: "reasoning",
			body:       `{"error":{"message":"reasoning_effort is not supported by this model","type":"invalid_request_error"}}`,
			item:       "reasoning",
			configure: func(d *domain.UpstreamInput) {
				d.Capabilities.Reasoning.Support = domain.TriSupported
				d.Capabilities.Reasoning.LevelsKnown = true
				d.Capabilities.Reasoning.Levels = []string{"low"}
				d.EffortEnabled = true
			},
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				w.Header().Set("Content-Type", "application/json")
				if strings.Contains(string(raw), test.probeField) {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, test.body)
					return
				}
				_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
			}))
			defer srv.Close()
			d := draftFor(srv.URL, domain.OpenAIChat)
			test.configure(&d)
			report, err := compatcheck.NewRunner(nil, nil).CheckDraft(context.Background(), d, 3*time.Second, true)
			if err != nil {
				t.Fatal(err)
			}
			item := itemByName(report, test.item)
			if item.Status != domain.CompatItemFail {
				t.Fatalf("capability-specific rejection must fail, got %+v", item)
			}
		})
	}
}