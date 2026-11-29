package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/protocol"
)

func testUpstream(serverURL string) domain.Upstream {
	return domain.Upstream{ID: "upstream", Name: "upstream", Protocol: domain.OpenAIChat, BaseURL: serverURL, APIKey: "upstream-secret", NativeModel: "native", Headers: map[string]string{"X-Upstream": "yes", "Authorization": "blocked"}, Enabled: true}
}

func inbound(raw string) *http.Request {
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(raw))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer client-secret")
	request.Header.Set("X-Api-Key", "client-secret")
	request.Header.Set("X-Client", "kept")
	request.Header.Set("Connection", "X-Hop")
	request.Header.Set("X-Hop", "remove")
	return request
}

func TestExecuteRewritesOnlyModelAndForwardsNativeResponse(t *testing.T) {
	const responseBody = "{ \"id\" : \"ok\", \"usage\" : {\"prompt_tokens\":4,\"completion_tokens\":2,\"prompt_tokens_details\":{\"cached_tokens\":1}} }\n"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer upstream-secret" || r.Header.Get("X-Api-Key") != "" || r.Header.Get("X-Upstream") != "yes" || r.Header.Get("X-Client") != "kept" || r.Header.Get("X-Hop") != "" {
			t.Errorf("upstream request headers/path = %s %v", r.URL.Path, r.Header)
		}
		var body map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if string(body["model"]) != `"native"` || string(body["unknown"]) != `{"kept":1}` {
			t.Errorf("upstream body = %v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Native", "kept")
		w.Header().Set("Connection", "X-Hop-Response")
		w.Header().Set("X-Hop-Response", "secret")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, responseBody)
	}))
	defer upstream.Close()
	recorder := httptest.NewRecorder()
	result := (Attempt{Client: NewClient(time.Second), Adapter: protocol.For(domain.OpenAIChat)}).Execute(context.Background(), recorder, inbound(`{"model":"public","unknown":{"kept":1}}`), testUpstream(upstream.URL), []byte(`{"model":"public","unknown":{"kept":1}}`), false)
	if result.Err != nil || !result.Committed || !result.Complete || result.Status != http.StatusCreated {
		t.Fatalf("result = %+v", result)
	}
	if recorder.Body.String() != responseBody || recorder.Header().Get("X-Native") != "kept" || recorder.Header().Get("X-Hop-Response") != "" || recorder.Header().Get("Connection") != "" {
		t.Fatalf("response = %q %v", recorder.Body.String(), recorder.Header())
	}
	if result.Usage.InputTokens != 4 || result.Usage.OutputTokens != 2 || result.Usage.CacheReadTokens != 1 {
		t.Fatalf("usage = %+v", result.Usage)
	}
}

func TestExecuteUsesCompleteEffortPipeline(t *testing.T) {
	upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body["model"] != "native" || body["reasoning_effort"] != "medium" {
			t.Errorf("complete upstream body = %v", body)
		}
		if _, exists := body["reasoning_level"]; exists {
			t.Errorf("reasoning_level leaked in real forwarding: %v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{}`)
	}))
	defer upstreamServer.Close()
	upstream := testUpstream(upstreamServer.URL)
	upstream.EffortEnabled = true
	upstream.EffortFormat = "openai_chat"
	upstream.Efforts = []domain.EffortEntry{{Name: "low", Value: "medium"}}
	result := (Attempt{Client: upstreamServer.Client(), Adapter: protocol.For(domain.OpenAIChat)}).Execute(
		context.Background(), httptest.NewRecorder(), inbound(`{"model":"public","reasoning_level":1}`), upstream,
		[]byte(`{"model":"public","reasoning_level":1}`), false)
	if result.Err != nil || !result.Complete {
		t.Fatalf("execute result = %+v", result)
	}
}

func TestPolicySelectedStatusDoesNotCommit(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, "private upstream error")
	}))
	defer upstream.Close()
	recorder := httptest.NewRecorder()
	result := (Attempt{Client: upstream.Client(), Adapter: protocol.For(domain.OpenAIChat), RetryPolicy: DefaultRetryPolicy()}).Execute(context.Background(), recorder, inbound(`{"model":"public"}`), testUpstream(upstream.URL), []byte(`{"model":"public"}`), false)
	if result.Committed || result.Status != 429 || result.RetryAfter == nil || recorder.Body.Len() != 0 || recorder.Code != http.StatusOK {
		t.Fatalf("retryable result = %+v, response = %d %q", result, recorder.Code, recorder.Body.String())
	}
}

func TestRetryPolicyMatchesOnlyConfiguredStatuses(t *testing.T) {
	policy := RetryPolicy{Statuses: map[int]bool{401: true, 408: true}, Status5xx: true}
	for _, status := range []int{401, 408, 500, 503, 599} {
		if !policy.RetryStatus(status) {
			t.Errorf("status %d should switch", status)
		}
	}
	for _, status := range []int{200, 400, 403, 429, 499, 600} {
		if policy.RetryStatus(status) {
			t.Errorf("status %d must pass through", status)
		}
	}
	if !DefaultRetryPolicy().Transport || !DefaultRetryPolicy().RetryStatus(403) || !DefaultRetryPolicy().RetryStatus(429) {
		t.Fatal("fixed policy defaults changed")
	}
}

func TestNonSwitchingHTTPResponsePassesThroughNatively(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Native-Error", "preserved")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, `{"error":"native"}`)
	}))
	defer upstream.Close()
	recorder := httptest.NewRecorder()
	attempt := Attempt{
		Client: upstream.Client(), Adapter: protocol.For(domain.OpenAIChat),
		RetryPolicy: RetryPolicy{Transport: true, Statuses: map[int]bool{429: true}},
	}
	result := attempt.Execute(context.Background(), recorder, inbound(`{"model":"public"}`), testUpstream(upstream.URL), []byte(`{"model":"public"}`), false)
	if result.Err != nil || !result.Committed || !result.Complete || result.Status != http.StatusBadGateway {
		t.Fatalf("result = %+v", result)
	}
	if recorder.Code != http.StatusBadGateway || recorder.Body.String() != `{"error":"native"}` || recorder.Header().Get("X-Native-Error") != "preserved" {
		t.Fatalf("response = %d %q %v", recorder.Code, recorder.Body.String(), recorder.Header())
	}
}

type streamWriter struct {
	header http.Header
	chunk  chan string
	status int
}

func (w *streamWriter) Header() http.Header    { return w.header }
func (w *streamWriter) WriteHeader(status int) { w.status = status }
func (w *streamWriter) Write(p []byte) (int, error) {
	w.chunk <- string(append([]byte(nil), p...))
	return len(p), nil
}
func (w *streamWriter) Flush() {}

func TestStreamingFlushesBeforeUpstreamFinishes(t *testing.T) {
	firstSent := make(chan struct{})
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		close(firstSent)
		<-release
		_, _ = io.WriteString(w, "data: {\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1}}\n\n")
	}))
	defer upstream.Close()
	writer := &streamWriter{header: make(http.Header), chunk: make(chan string, 4)}
	done := make(chan Result, 1)
	go func() {
		done <- (Attempt{Client: upstream.Client(), Adapter: protocol.For(domain.OpenAIChat)}).Execute(context.Background(), writer, inbound(`{"model":"public","stream":true}`), testUpstream(upstream.URL), []byte(`{"model":"public","stream":true}`), true)
	}()
	<-firstSent
	select {
	case chunk := <-writer.chunk:
		if chunk != "data: first\n\n" {
			t.Fatalf("first chunk = %q", chunk)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first chunk was buffered until upstream EOF")
	}
	close(release)
	result := <-done
	if !result.Complete || result.Usage.InputTokens != 1 {
		t.Fatalf("stream result = %+v", result)
	}
}

func TestCancellationReachesUpstream(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
		close(canceled)
	}))
	defer upstream.Close()
	defer upstream.CloseClientConnections()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan Result, 1)
	go func() {
		done <- (Attempt{Client: upstream.Client(), Adapter: protocol.For(domain.OpenAIChat)}).Execute(ctx, httptest.NewRecorder(), inbound(`{"model":"public"}`), testUpstream(upstream.URL), []byte(`{"model":"public"}`), false)
	}()
	<-started
	cancel()
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream request was not canceled")
	}
	result := <-done
	if result.Complete || result.Err == nil {
		t.Fatalf("canceled result = %+v", result)
	}
}

type failingWriter struct{ header http.Header }

func (w failingWriter) Header() http.Header       { return w.header }
func (w failingWriter) WriteHeader(int)           {}
func (w failingWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestClientWriteFailureIsCommittedAndKeepsObservedUsage(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"usage\":{\"prompt_tokens\":9,\"completion_tokens\":3}}\n\n")
	}))
	defer upstream.Close()
	result := (Attempt{Client: upstream.Client(), Adapter: protocol.For(domain.OpenAIChat)}).Execute(context.Background(), failingWriter{header: make(http.Header)}, inbound(`{"model":"public","stream":true}`), testUpstream(upstream.URL), []byte(`{"model":"public","stream":true}`), true)
	if !result.Committed || result.Complete || result.Usage.InputTokens != 9 || result.Usage.OutputTokens != 3 {
		t.Fatalf("write failure result = %+v", result)
	}
}

func TestTransportFailureDoesNotCommit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := server.URL
	server.Close()
	var calls atomic.Int32
	recorder := httptest.NewRecorder()
	result := (Attempt{Client: NewClient(100 * time.Millisecond), Adapter: protocol.For(domain.OpenAIChat)}).Execute(context.Background(), recorder, inbound(`{"model":"public"}`), testUpstream(url), []byte(`{"model":"public"}`), false)
	calls.Add(1)
	if result.Err == nil || !result.Transport || result.Committed || recorder.Body.Len() != 0 || calls.Load() != 1 {
		t.Fatalf("transport result = %+v", result)
	}
}
