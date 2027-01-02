package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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

func TestClientCachesTransportByTimeout(t *testing.T) {
	timeout := time.Second
	client := NewClient(func() time.Duration { return timeout })
	transport := client.Transport.(*timeoutTransport)
	first := transport.current()
	if first.ResponseHeaderTimeout != time.Second {
		t.Fatalf("initial timeout = %v", first.ResponseHeaderTimeout)
	}
	if got := transport.current(); got != first {
		t.Fatal("unchanged timeout created a new Transport")
	}
	timeout = 2 * time.Second
	second := transport.current()
	if second == first || second.ResponseHeaderTimeout != 2*time.Second {
		t.Fatalf("updated Transport = %p with timeout %v, want new Transport with 2s", second, second.ResponseHeaderTimeout)
	}
	if got := transport.current(); got != second {
		t.Fatal("updated timeout was not cached")
	}
	client.CloseIdleConnections()
}

func TestClientTimeoutChangeDoesNotInterruptInflightRequest(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseSlow := func() { releaseOnce.Do(func() { close(release) }) }
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			close(started)
			<-release
		}
		_, _ = io.WriteString(w, "ok")
	}))
	defer upstream.Close()
	defer releaseSlow()

	var timeoutNanos atomic.Int64
	timeoutNanos.Store(int64(time.Second))
	client := NewClient(func() time.Duration { return time.Duration(timeoutNanos.Load()) })
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	firstDone := make(chan error, 1)
	go func() {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, upstream.URL+"/slow", nil)
		if err == nil {
			var response *http.Response
			response, err = client.Do(request)
			if response != nil {
				_ = response.Body.Close()
			}
		}
		firstDone <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("slow request did not start")
	}

	timeoutNanos.Store(int64(2 * time.Second))
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, upstream.URL+"/fast", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("request with updated timeout: %v", err)
	}
	_ = response.Body.Close()
	select {
	case err := <-firstDone:
		t.Fatalf("timeout change interrupted active request: %v", err)
	default:
	}

	releaseSlow()
	select {
	case err := <-firstDone:
		if err != nil {
			t.Fatalf("active request after release: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("active request did not finish")
	}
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
	if !result.Metrics.FirstByte || result.Metrics.TTFT < 0 {
		t.Fatalf("complete response metrics = %+v", result.Metrics)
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
	if result.Metrics.ThroughputTPS != 0 {
		t.Fatalf("missing output usage invented throughput: %+v", result.Metrics)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

type chunkBody struct {
	chunks []string
	err    error
}

func (b *chunkBody) Read(p []byte) (int, error) {
	if len(b.chunks) == 0 {
		if b.err != nil {
			return 0, b.err
		}
		return 0, io.EOF
	}
	chunk := b.chunks[0]
	b.chunks = b.chunks[1:]
	return copy(p, chunk), nil
}

func (*chunkBody) Close() error { return nil }

func TestExecuteMetricsUseFirstReadAndGenerationDuration(t *testing.T) {
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	times := []time.Time{start, start.Add(150 * time.Millisecond), start.Add(650 * time.Millisecond), start.Add(650 * time.Millisecond)}
	attempt := Attempt{
		Client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body: &chunkBody{chunks: []string{
					"data: first\n\n",
					"data: {\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n",
				}},
			}, nil
		})},
		Adapter: protocol.For(domain.OpenAIChat),
		now:     func() time.Time { value := times[0]; times = times[1:]; return value },
	}
	result := attempt.Execute(context.Background(), httptest.NewRecorder(), inbound(`{"model":"public","stream":true}`),
		testUpstream("http://upstream.test"), []byte(`{"model":"public","stream":true}`), true)
	if result.Err != nil || !result.Complete {
		t.Fatalf("stream result = %+v", result)
	}
	if !result.Metrics.FirstByte || result.Metrics.TTFT != 150*time.Millisecond || result.Metrics.ThroughputTPS != 4 {
		t.Fatalf("stream metrics = %+v, want TTFT=150ms throughput=4", result.Metrics)
	}
}

func TestExecuteZeroGenerationDurationDoesNotInventThroughput(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	attempt := Attempt{
		Client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: &chunkBody{
				chunks: []string{`{"usage":{"prompt_tokens":4,"completion_tokens":2}}`},
			}}, nil
		})},
		Adapter: protocol.For(domain.OpenAIChat),
		now:     func() time.Time { return now },
	}
	result := attempt.Execute(context.Background(), httptest.NewRecorder(), inbound(`{"model":"public"}`),
		testUpstream("http://upstream.test"), []byte(`{"model":"public"}`), false)
	if !result.Complete || result.Usage.OutputTokens != 2 || !result.Metrics.FirstByte || result.Metrics.ThroughputTPS != 0 {
		t.Fatalf("zero-duration response = %+v", result)
	}
}

func TestInterruptedBodyHasTTFTButNoThroughputSample(t *testing.T) {
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	times := []time.Time{start, start.Add(time.Second), start.Add(time.Second)}
	attempt := Attempt{
		Client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: &chunkBody{
				chunks: []string{`{"usage":{"prompt_tokens":4,"completion_tokens":2}}`}, err: errors.New("interrupted"),
			}}, nil
		})},
		Adapter: protocol.For(domain.OpenAIChat),
		now:     func() time.Time { value := times[0]; times = times[1:]; return value },
	}
	result := attempt.Execute(context.Background(), httptest.NewRecorder(), inbound(`{"model":"public"}`),
		testUpstream("http://upstream.test"), []byte(`{"model":"public"}`), false)
	if result.Err == nil || result.Complete || !result.Metrics.FirstByte || result.Metrics.TTFT != time.Second || result.Metrics.ThroughputTPS != 0 {
		t.Fatalf("interrupted metrics = %+v, result = %+v", result.Metrics, result)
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
	if result.Metrics.RawBytes <= 0 || result.Metrics.FirstByte || result.Metrics.TTFT != 0 || result.Metrics.ResponseBytes != 0 {
		t.Fatalf("retryable status metrics = %+v, want RawBytes only", result.Metrics)
	}
}

func TestNonRetryStatusPassesThroughWithRetryAfter(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusTooManyRequests} {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "2")
			w.Header().Set("X-Ratelimit-Reset-Tokens", "300")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"error":"upstream failure"}`)
		}))
		recorder := httptest.NewRecorder()
		attempt := Attempt{
			Client: upstream.Client(), Adapter: protocol.For(domain.OpenAIChat),
			RetryPolicy: RetryPolicy{},
		}
		before := time.Now().UTC()
		result := attempt.Execute(context.Background(), recorder, inbound(`{"model":"public"}`), testUpstream(upstream.URL), []byte(`{"model":"public"}`), false)
		after := time.Now().UTC()
		upstream.Close()
		if !result.Committed || result.Status != status || result.Err != nil || recorder.Body.String() != `{"error":"upstream failure"}` {
			t.Fatalf("status %d pass-through result = %+v body=%q", status, result, recorder.Body.String())
		}
		if result.RetryAfter == nil ||
			result.RetryAfter.Before(before.Add(2*time.Second)) || result.RetryAfter.After(after.Add(2*time.Second)) {
			t.Fatalf("status %d RetryAfter = %v, want within [%v, %v] (not amplified by 300s reset header)",
				status, result.RetryAfter, before.Add(2*time.Second), after.Add(2*time.Second))
		}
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
	if !result.Metrics.FirstByte || result.Metrics.ThroughputTPS != 0 {
		t.Fatalf("non-2xx response invented throughput: %+v", result.Metrics)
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
		_, _ = io.WriteString(w, "data: {\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1}}\n\ndata: [DONE]\n\n")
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
	if !result.Metrics.FirstByte || result.Metrics.TTFT < 0 {
		t.Fatalf("chunked stream metrics = %+v", result.Metrics)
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
	if result.Complete || result.Err == nil || result.FailureKind != FailureClientCanceled {
		t.Fatalf("canceled result = %+v", result)
	}
	if result.Metrics.RawBytes <= 0 || result.Metrics.FirstByte || result.Metrics.TTFT != 0 || result.Metrics.ResponseBytes != 0 {
		t.Fatalf("cancellation metrics = %+v, want RawBytes only", result.Metrics)
	}
}

type failingWriter struct{ header http.Header }

func (w failingWriter) Header() http.Header       { return w.header }
func (w failingWriter) WriteHeader(int)           {}
func (w failingWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestClientWriteFailureIsCommittedAndKeepsObservedUsage(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		// 必须有一个会真正写给客户端的内容帧：usage-only 帧在客户端未请求
		// include_usage 时会被隐藏，只有它的话写失败无从触发。
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"usage\":{\"prompt_tokens\":9,\"completion_tokens\":3}}\n\n")
	}))
	defer upstream.Close()
	result := (Attempt{Client: upstream.Client(), Adapter: protocol.For(domain.OpenAIChat)}).Execute(context.Background(), failingWriter{header: make(http.Header)}, inbound(`{"model":"public","stream":true}`), testUpstream(upstream.URL), []byte(`{"model":"public","stream":true}`), true)
	if !result.Committed || result.Complete || result.Usage.InputTokens != 9 || result.Usage.OutputTokens != 3 {
		t.Fatalf("write failure result = %+v", result)
	}
	if result.FailureKind != FailureClientWrite {
		t.Fatalf("write failure kind = %q, want %q", result.FailureKind, FailureClientWrite)
	}
	if !result.Metrics.FirstByte || result.Metrics.ThroughputTPS != 0 || result.Metrics.RawBytes <= 0 || result.Metrics.ResponseBytes <= 0 {
		t.Fatalf("write failure metrics = %+v", result.Metrics)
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
	if result.FailureKind != "" {
		t.Fatalf("transport failure kind = %q, want empty", result.FailureKind)
	}
	if result.Metrics.RawBytes <= 0 || result.Metrics.FirstByte || result.Metrics.TTFT != 0 || result.Metrics.ResponseBytes != 0 {
		t.Fatalf("transport failure metrics = %+v, want RawBytes only", result.Metrics)
	}
}
