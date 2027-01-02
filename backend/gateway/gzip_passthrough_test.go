package gateway

import (
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func gzipUpstreamServer(t *testing.T, contentType string, plainBody string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			w.Header().Set("Content-Encoding", "gzip")
		}
		w.Header().Set("Content-Type", contentType)
		gz := gzip.NewWriter(w)
		_, _ = gz.Write([]byte(plainBody))
		_ = gz.Close()
	}))
}

func callGatewayWithGzip(t *testing.T, f *fixture, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer gateway-secret")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func TestClientAcceptEncodingGzipDoesNotBreakBodyValidationOrSSE(t *testing.T) {
	t.Run("non_stream_gzip_200_json_is_not_badbody", func(t *testing.T) {
		f := newFixture(t, 3)
		srv := gzipUpstreamServer(t, "application/json", nativeResponse(domain.OpenAIChat))
		defer srv.Close()
		_, members := f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
			MaxAttempts: 1, RetryOn: []domain.RetryCondition{domain.RetryStatus5xx},
		}, draft("gz-json", srv.URL, domain.OpenAIChat))

		rec := callGatewayWithGzip(t, f, domain.OpenAIChat.Path(), `{"model":"public"}`)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"chat"`) {
			t.Fatalf("non-stream gzip upstream failed: code=%d ct=%q body=%q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
		}
		if strings.Contains(strings.ToLower(rec.Header().Get("Content-Encoding")), "gzip") && !strings.Contains(rec.Body.String(), `"chat"`) {
			t.Fatalf("client received undecoded gzip while gateway mislabeled headers")
		}
		states, err := f.runtime.States(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		st := states[members[0].ID]
		if st.ConsecutiveFailures != 0 {
			t.Fatalf("healthy gzip upstream marked with consecutive_failures=%d (gzip misclassified as BadBody)", st.ConsecutiveFailures)
		}
	})

	t.Run("sse_gzip_stream_completes_without_false_interruption", func(t *testing.T) {
		f := newFixture(t, 3)
		sse := "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\ndata: [DONE]\n\n"
		srv := gzipUpstreamServer(t, "text/event-stream", sse)
		defer srv.Close()
		_, members := f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
			MaxAttempts: 1, RetryOn: []domain.RetryCondition{domain.RetryStatus5xx},
		}, draft("gz-sse", srv.URL, domain.OpenAIChat))

		rec := callGatewayWithGzip(t, f, domain.OpenAIChat.Path(), `{"model":"public","stream":true}`)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "[DONE]") {
			t.Fatalf("gzip SSE body corrupted: code=%d body=%q", rec.Code, rec.Body.String())
		}
		states, err := f.runtime.States(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		st := states[members[0].ID]
		if st.ConsecutiveFailures != 0 {
			t.Fatalf("healthy gzip SSE stream recorded failure (consecutive_failures=%d) due to unparsed gzip frames", st.ConsecutiveFailures)
		}
	})
}
