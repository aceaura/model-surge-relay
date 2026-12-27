package proxy_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/protocol"
	"github.com/aceaura/model-surge-relay/backend/proxy"
)

type countingTransport struct {
	calls atomic.Int32
}

func (c *countingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	c.calls.Add(1)
	rec := httptest.NewRecorder()
	rec.Header().Set("Content-Type", "application/json")
	rec.WriteHeader(200)
	_, _ = rec.WriteString(`{"id":"x","choices":[]}`)
	return rec.Result(), nil
}

func TestAttemptExecuteProtocolMismatchSendsZeroRequests(t *testing.T) {
	tr := &countingTransport{}
	attempt := proxy.Attempt{
		Client:  &http.Client{Transport: tr},
		Adapter: protocol.For(domain.OpenAIChat),
	}
	upstream := domain.Upstream{ID: "u-anth", Protocol: domain.Anthropic, BaseURL: "https://up.example", APIKey: "k", NativeModel: "m"}
	req := httptest.NewRequest(http.MethodPost, domain.OpenAIChat.Path(), nil)
	rec := httptest.NewRecorder()

	res := attempt.Execute(context.Background(), rec, req, upstream, []byte(`{"model":"m","messages":[]}`), false)
	if res.Err == nil {
		t.Fatal("protocol mismatch must return an error result")
	}
	if tr.calls.Load() != 0 {
		t.Fatalf("transport received %d requests for mismatched protocols, want 0", tr.calls.Load())
	}
	if res.Committed {
		t.Fatal("mismatch must not commit downstream response")
	}

	// Same-protocol baseline does hit transport so the test cannot trivially pass.
	upstream.Protocol = domain.OpenAIChat
	res2 := attempt.Execute(context.Background(), httptest.NewRecorder(), req, upstream, []byte(`{"model":"m","messages":[]}`), false)
	_ = res2
	if tr.calls.Load() != 1 {
		t.Fatalf("same-protocol baseline transport calls = %d, want 1", tr.calls.Load())
	}
}

func TestApplyUpstreamRequestHeadersMatchesRelayFiltering(t *testing.T) {
	upstream := domain.Upstream{
		Protocol: domain.OpenAIChat,
		APIKey:   "real-upstream-key",
		Headers:  map[string]string{"X-Custom": "yes", "Authorization": "Bearer attacker"},
	}
	inbound := http.Header{
		"Authorization": []string{"Bearer downstream-user"},
		"Connection":    []string{"x-hop"},
		"X-Hop":         []string{"must-drop"},
		"X-Trace":       []string{"trace-1"},
	}
	h := http.Header{}
	if err := proxy.ApplyUpstreamRequestHeaders(h, inbound, upstream, protocol.For(domain.OpenAIChat)); err != nil {
		t.Fatal(err)
	}
	if h.Get("Authorization") != "Bearer real-upstream-key" {
		t.Fatalf("Authorization = %q, want upstream auth", h.Get("Authorization"))
	}
	if h.Get("X-Hop") != "" || h.Get("Connection") != "" || h.Get("X-Custom") != "yes" || h.Get("X-Trace") != "trace-1" {
		t.Fatalf("header filtering mismatch: %v", h)
	}
}
