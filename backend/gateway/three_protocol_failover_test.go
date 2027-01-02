package gateway

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestThreeProtocolsEmbeddedErrorSwitchAndStreamErrorAccounting(t *testing.T) {
	embeddedBodies := map[domain.Protocol]string{
		domain.OpenAIChat:      `{"error":{"code":"server_error","message":"wrapped upstream failure"}}`,
		domain.OpenAIResponses: `{"id":"r1","object":"response","status":"failed","error":{"code":"server_error","message":"wrapped upstream failure"}}`,
		domain.Anthropic:       `{"type":"error","error":{"type":"api_error","message":"wrapped upstream failure"}}`,
	}
	streamBodies := map[domain.Protocol]string{
		domain.OpenAIChat:      "data: {\"id\":\"1\",\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\ndata: {\"error\":{\"type\":\"server_error\",\"message\":\"mid fail\"}}\n\n",
		domain.OpenAIResponses: "data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\ndata: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"code\":\"server_error\",\"message\":\"mid fail\"}}}\n\n",
		domain.Anthropic:       "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"partial\"}}\n\nevent: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"api_error\",\"message\":\"mid fail\"}}\n\n",
	}

	for _, p := range domain.Protocols() {
		t.Run(string(p)+"/embedded_error_switches", func(t *testing.T) {
			f := newFixture(t, 3)
			bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, embeddedBodies[p])
			}))
			defer bad.Close()
			ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, nativeResponse(p))
			}))
			defer ok.Close()

			_, members := f.route(t, draft("tp-emb-a", bad.URL, p), draft("tp-emb-b", ok.URL, p))
			rec := f.call(t, p.Path(), `{"model":"public"}`)
			if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != strings.TrimSpace(nativeResponse(p)) {
				t.Fatalf("%s embedded error did not switch cleanly to native healthy response: code=%d body=%s", p, rec.Code, rec.Body.String())
			}
			states, err := f.runtime.States(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if states[members[0].ID].ConsecutiveFailures == 0 {
				t.Fatalf("%s bad upstream not recorded as failed after embedded error switch", p)
			}
			if states[members[1].ID].Usage.InputTokens == 0 || states[members[1].ID].Usage.RequestCount != 1 {
				t.Fatalf("%s healthy upstream success usage not recorded: %+v", p, states[members[1].ID].Usage)
			}
		})

		t.Run(string(p)+"/stream_error_marks_failed_not_pin", func(t *testing.T) {
			f := newFixture(t, 3)
			badStream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, streamBodies[p])
			}))
			defer badStream.Close()

			downstream, members := f.routeWithPolicy(t, domain.OrderStickyFailover, nil, draft("tp-s-a", badStream.URL, p))
			rec := f.call(t, p.Path(), `{"model":"public","stream":true}`)
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "partial") {
				t.Fatalf("%s committed stream body must pass through: code=%d body=%s", p, rec.Code, rec.Body.String())
			}
			states, err := f.runtime.States(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if states[members[0].ID].ConsecutiveFailures == 0 {
				t.Fatalf("%s in-band stream error must increment failure count, got %+v", p, states[members[0].ID])
			}
			pin, _ := f.store.ActiveUpstream(context.Background(), downstream.PolicyID, p)
			if pin == members[0].ID {
				t.Fatalf("%s in-band stream error must NOT pin broken upstream", p)
			}
		})
	}
}
