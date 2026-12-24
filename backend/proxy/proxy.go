// Package proxy executes one native upstream attempt.
package proxy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/protocol"
)

const (
	copyBufferSize = 16 << 10
	maxUsageBody   = 4 << 20
)

type Result struct {
	Status      int
	Committed   bool
	Complete    bool
	Transport   bool
	FailureKind string
	Usage       domain.Usage
	Metrics     domain.AttemptMetrics
	RetryAfter  *time.Time
	Err         error
}

const (
	FailureResponseInterrupted = "response_interrupted"
	FailureStreamIdleTimeout   = "stream_idle_timeout"
	FailureClientCanceled      = "client_canceled"
	FailureClientWrite         = "client_write"
)

var errStreamIdleTimeout = errors.New("upstream stream idle timeout")

// RetryPolicy is resolved once per client request and shared by all attempts.
// Status5xx is a range check so callers do not need to enumerate status codes.
type RetryPolicy struct {
	Transport bool
	Statuses  map[int]bool
	Status5xx bool
}

func (p RetryPolicy) RetryStatus(status int) bool {
	return p.Statuses[status] || (p.Status5xx && status >= 500 && status <= 599)
}

// DefaultRetryPolicy preserves the fixed failover and round-robin behavior.
func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{
		Transport: true,
		Statuses: map[int]bool{
			http.StatusUnauthorized:    true,
			http.StatusForbidden:       true,
			http.StatusRequestTimeout:  true,
			http.StatusTooManyRequests: true,
		},
		Status5xx: true,
	}
}

type Attempt struct {
	Client            *http.Client
	Adapter           protocol.Adapter
	RetryPolicy       RetryPolicy
	Capture           io.Writer
	StreamIdleTimeout func() time.Duration
	now               func() time.Time
}

func (a Attempt) currentTime() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

// TimeoutFunc returns the response-header timeout for the next request.
type TimeoutFunc func() time.Duration

// timeoutTransport caches one native Transport per timeout value. Replacing a
// Transport closes only its idle connections; active requests keep using it.
type timeoutTransport struct {
	timeout TimeoutFunc

	mu        sync.Mutex
	value     time.Duration
	transport *http.Transport
}

func newNativeTransport(responseHeaderTimeout time.Duration) *http.Transport {
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: responseHeaderTimeout,
		ExpectContinueTimeout: time.Second,
	}
}

func (t *timeoutTransport) current() *http.Transport {
	timeout := t.timeout()
	t.mu.Lock()
	if t.transport != nil && t.value == timeout {
		current := t.transport
		t.mu.Unlock()
		return current
	}
	previous := t.transport
	current := newNativeTransport(timeout)
	t.value = timeout
	t.transport = current
	t.mu.Unlock()
	if previous != nil {
		previous.CloseIdleConnections()
	}
	return current
}

func (t *timeoutTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return t.current().RoundTrip(request)
}

func (t *timeoutTransport) CloseIdleConnections() {
	t.mu.Lock()
	current := t.transport
	t.mu.Unlock()
	if current != nil {
		current.CloseIdleConnections()
	}
}

// NewClient accepts either a TimeoutFunc or a legacy fixed time.Duration.
func NewClient(timeoutOrGetter any) *http.Client {
	var timeout TimeoutFunc
	switch value := timeoutOrGetter.(type) {
	case TimeoutFunc:
		timeout = value
	case func() time.Duration:
		timeout = TimeoutFunc(value)
	case time.Duration:
		timeout = func() time.Duration { return value }
	default:
		panic("proxy.NewClient expects a timeout function or duration")
	}
	return &http.Client{
		Transport: &timeoutTransport{timeout: timeout},
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// Execute returns statuses selected by RetryPolicy without committing them to the client.
// Every other response is streamed as-is; once WriteHeader is called there is
// deliberately no route back into the gateway retry loop.
type LocalParameterError struct{ message string }

func (e *LocalParameterError) Error() string { return e.message }

func (a Attempt) Execute(ctx context.Context, w http.ResponseWriter, inbound *http.Request, upstream domain.Upstream, raw []byte, stream bool) Result {
	body, err := a.Adapter.RewriteModel(raw, upstream.NativeModel)
	if err != nil {
		return Result{Err: &LocalParameterError{message: "rewrite native model"}}
	}
	body, err = ApplyUpstreamBody(body, upstream)
	if err != nil {
		return Result{Err: &LocalParameterError{message: "apply upstream parameters"}}
	}
	endpoint, err := a.Adapter.Endpoint(upstream.BaseURL)
	if err != nil {
		return Result{Err: errors.New("build upstream endpoint")}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return Result{Err: errors.New("build upstream request")}
	}
	copyRequestHeaders(request.Header, inbound.Header)
	applyUpstreamHeaders(request.Header, upstream.Headers)
	if err := a.Adapter.ApplyAuth(request.Header, upstream); err != nil {
		return Result{Err: errors.New("apply upstream authentication")}
	}
	request.Host = ""

	metrics := domain.AttemptMetrics{RawBytes: int64(len(body))}
	startedAt := a.currentTime()
	response, err := a.Client.Do(request)
	if err != nil {
		result := Result{Transport: true, Metrics: metrics, Err: errors.New("upstream transport failure")}
		if ctx.Err() != nil {
			result.FailureKind = FailureClientCanceled
			result.Err = ctx.Err()
		}
		return result
	}
	defer response.Body.Close()
	retryAfter := a.Adapter.RetryAfter(response.Header, time.Now().UTC())
	if a.RetryPolicy.RetryStatus(response.StatusCode) {
		return Result{
			Status:     response.StatusCode,
			RetryAfter: retryAfter,
			Metrics:    metrics,
			Err:        errors.New("retryable upstream status"),
		}
	}

	copyResponseHeaders(w.Header(), response.Header)
	streaming := stream || strings.HasPrefix(strings.ToLower(response.Header.Get("Content-Type")), "text/event-stream")
	flusher, _ := w.(http.Flusher)
	w.WriteHeader(response.StatusCode)
	if streaming && flusher != nil {
		flusher.Flush()
	}

	observer := a.Adapter.NewStreamObserver()
	var nonStream bytes.Buffer
	usageTruncated := false
	complete := false
	var firstByteAt time.Time

	type streamChunk struct {
		data []byte
		err  error
	}
	chunks := make(chan streamChunk, 1)
	done := make(chan struct{})
	defer close(done)
	pumpDone := make(chan struct{})
	go func() {
		defer close(pumpDone)
		buffer := make([]byte, copyBufferSize)
		for {
			n, readErr := response.Body.Read(buffer)
			var data []byte
			if n > 0 {
				data = append([]byte(nil), buffer[:n]...)
			}
			select {
			case chunks <- streamChunk{data: data, err: readErr}:
			case <-done:
				return
			}
			if readErr != nil {
				return
			}
		}
	}()

	idleTimeout := time.Duration(0)
	if a.StreamIdleTimeout != nil {
		idleTimeout = a.StreamIdleTimeout()
	}
	var timer *time.Timer
	var timerC <-chan time.Time
	if idleTimeout > 0 {
		timer = time.NewTimer(idleTimeout)
		defer timer.Stop()
		timerC = timer.C
	}

	stopBodyAndWaitPump := func() {
		_ = response.Body.Close()
		select {
		case <-pumpDone:
		case <-time.After(500 * time.Millisecond):
		}
	}
	currentUsage := func() domain.Usage {
		if streaming {
			return observer.Usage()
		}
		return domain.Usage{}
	}
	sawTerminator := false
	var tail []byte

	for {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(idleTimeout)
		}
		select {
		case <-timerC:
			stopBodyAndWaitPump()
			if streaming {
				observer.Finish()
			}
			return Result{Status: response.StatusCode, Committed: true, Complete: false, RetryAfter: retryAfter,
				FailureKind: FailureStreamIdleTimeout, Usage: currentUsage(), Metrics: metrics, Err: errStreamIdleTimeout}
		case <-ctx.Done():
			stopBodyAndWaitPump()
			if streaming {
				observer.Finish()
			}
			err := ctx.Err()
			if err == nil {
				err = context.Canceled
			}
			return Result{Status: response.StatusCode, Committed: true, Complete: false, RetryAfter: retryAfter,
				FailureKind: FailureClientCanceled, Usage: currentUsage(), Metrics: metrics, Err: err}
		case c := <-chunks:
			if len(c.data) > 0 {
				if !metrics.FirstByte {
					firstByteAt = a.currentTime()
					metrics.FirstByte = true
					metrics.TTFT = firstByteAt.Sub(startedAt)
				}
				metrics.ResponseBytes += int64(len(c.data))
				chunk := c.data
				if a.Capture != nil {
					_, _ = a.Capture.Write(chunk)
				}
				if streaming {
					observer.Observe(chunk)
					if response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices {
						tail = append(tail, chunk...)
						if len(tail) > 4096 {
							tail = append([]byte(nil), tail[len(tail)-4096:]...)
						}
						if hasStreamTerminator(a.Adapter.Protocol(), tail) {
							sawTerminator = true
						}
					}
				} else if !usageTruncated {
					if nonStream.Len()+len(chunk) > maxUsageBody {
						usageTruncated = true
						nonStream.Reset()
					} else {
						_, _ = nonStream.Write(chunk)
					}
				}
				written, writeErr := w.Write(chunk)
				if writeErr != nil || written != len(chunk) {
					stopBodyAndWaitPump()
					if streaming {
						observer.Finish()
					}
					return Result{Status: response.StatusCode, Committed: true, Complete: false, RetryAfter: retryAfter,
						FailureKind: FailureClientWrite, Usage: observer.Usage(), Metrics: metrics, Err: errors.New("client write failure")}
				}
				if streaming && flusher != nil {
					flusher.Flush()
				}
			}
			if c.err != nil {
				if ctx.Err() != nil {
					stopBodyAndWaitPump()
					if streaming {
						observer.Finish()
					}
					return Result{Status: response.StatusCode, Committed: true, Complete: false, RetryAfter: retryAfter,
						FailureKind: FailureClientCanceled, Usage: observer.Usage(), Metrics: metrics, Err: ctx.Err()}
				}
				isEOF := errors.Is(c.err, io.EOF)
				if streaming && response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices {
					complete = isEOF && sawTerminator
				} else {
					complete = isEOF
				}
				if streaming {
					observer.Finish()
				}
				usage := domain.Usage{}
				if streaming {
					usage = observer.Usage()
				} else if complete && !usageTruncated {
					usage = a.Adapter.UsageFromJSON(nonStream.Bytes())
				}
				if complete && response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices &&
					usage.OutputTokens > 0 && metrics.FirstByte {
					generationSeconds := a.currentTime().Sub(firstByteAt).Seconds()
					if generationSeconds > 0 {
						metrics.ThroughputTPS = float64(usage.OutputTokens) / generationSeconds
					}
				}
				result := Result{Status: response.StatusCode, Committed: true, Complete: complete, Usage: usage, Metrics: metrics, RetryAfter: retryAfter}
				if !complete {
					result.FailureKind = FailureResponseInterrupted
					if !isEOF {
						result.Err = c.err
					} else {
						result.Err = errors.New("upstream stream ended before completion terminator")
					}
					if result.Err == nil {
						result.Err = errors.New("upstream body interrupted")
					}
				}
				return result
			}
		}
	}
}

func hasStreamTerminator(p domain.Protocol, tail []byte) bool {
	switch p {
	case domain.OpenAIResponses:
		return bytes.Contains(tail, []byte("event: response.completed")) ||
			bytes.Contains(tail, []byte(`"type":"response.completed"`)) ||
			bytes.Contains(tail, []byte(`"type": "response.completed"`))
	case domain.Anthropic:
		return bytes.Contains(tail, []byte("event: message_stop")) ||
			bytes.Contains(tail, []byte(`"type":"message_stop"`)) ||
			bytes.Contains(tail, []byte(`"type": "message_stop"`))
	default:
		return bytes.Contains(tail, []byte("[DONE]"))
	}
}

var fixedHopHeaders = map[string]bool{
	"connection": true, "proxy-connection": true, "keep-alive": true,
	"proxy-authenticate": true, "proxy-authorization": true, "te": true,
	"trailer": true, "transfer-encoding": true, "upgrade": true,
}

func connectionTokens(header http.Header) map[string]bool {
	tokens := make(map[string]bool)
	for _, value := range header.Values("Connection") {
		for _, token := range strings.Split(value, ",") {
			if token = strings.ToLower(strings.TrimSpace(token)); token != "" {
				tokens[token] = true
			}
		}
	}
	return tokens
}

func copyRequestHeaders(destination, source http.Header) {
	tokens := connectionTokens(source)
	for name, values := range source {
		lower := strings.ToLower(name)
		if fixedHopHeaders[lower] || tokens[lower] || lower == "authorization" || lower == "x-api-key" ||
			lower == "content-length" || lower == "host" {
			continue
		}
		for _, value := range values {
			destination.Add(name, value)
		}
	}
}

func applyUpstreamHeaders(destination http.Header, headers map[string]string) {
	for name, value := range headers {
		lower := strings.ToLower(name)
		if fixedHopHeaders[lower] || lower == "authorization" || lower == "x-api-key" ||
			lower == "content-length" || lower == "host" {
			continue
		}
		destination.Set(name, value)
	}
}

func copyResponseHeaders(destination, source http.Header) {
	tokens := connectionTokens(source)
	for name, values := range source {
		lower := strings.ToLower(name)
		if fixedHopHeaders[lower] || tokens[lower] {
			continue
		}
		for _, value := range values {
			destination.Add(name, value)
		}
	}
}
