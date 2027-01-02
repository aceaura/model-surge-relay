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
	// BadBody marks a 2xx non-stream body that failed validation (non-JSON,
	// empty, oversized or embedded error). Committed is false so gateway can retry.
	BadBody bool
	// BadBodyStatus is the semantic HTTP status inferred from an embedded error
	// envelope inside a 2xx non-stream body (400 for client input errors, 402 for
	// billing, 429/503/etc. otherwise; 0 for truncated/empty/malformed bodies).
	BadBodyStatus int
	// Billing marks account balance/quota exhaustion (HTTP 402 or error keywords).
	Billing bool
	// ForceRetry carries the upstream x-should-retry header override when set.
	ForceRetry *bool
	// StreamErrorStatus is the semantic status inferred from an in-band SSE error
	// event (0 when the failure was not an SSE error event).
	StreamErrorStatus int
	// Duration 为本次上游尝试耗时：不含 RetryStatus drain 与退出日志响应体格式化/序列化（含上行请求日志格式化与 defer Close 耗时）；
	// result.Duration（落 PG 的 DurationMS 来源）与 ← duration_ms= 共用同一 dur。
	Duration time.Duration
}

const (
	FailureResponseInterrupted = "response_interrupted"
	FailureStreamIdleTimeout   = "stream_idle_timeout"
	FailureClientCanceled      = "client_canceled"
	FailureClientWrite         = "client_write"
)

const maxPreCommitBuffer = 256 << 10
const maxBufferedBody = 32 << 20

var errStreamIdleTimeout = errors.New("upstream stream idle timeout")

// RetryPolicy is resolved once per client request and shared by all attempts.
// Status5xx is a range check so callers do not need to enumerate status codes.
type RetryPolicy struct {
	Transport    bool
	Statuses     map[int]bool
	Status5xx    bool
	StatusRanges []domain.StatusCodeRange
	// BadBody enables switching away from invalid/error 2xx non-stream bodies.
	BadBody bool
	// XShouldRetry honors upstream x-should-retry response headers for non-2xx.
	XShouldRetry bool
}

func (p RetryPolicy) RetryStatus(status int) bool {
	return p.Statuses[status] || (p.Status5xx && status >= 500 && status <= 599) ||
		domain.StatusCodeInRanges(p.StatusRanges, status)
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
		Status5xx:    true,
		BadBody:      true,
		XShouldRetry: true,
	}
}

type Attempt struct {
	Client            *http.Client
	Adapter           protocol.Adapter
	RetryPolicy       RetryPolicy
	Capture           io.Writer
	StreamIdleTimeout func() time.Duration
	DebugSink         EventSink // 新增：调试事件接收器，nil 时零开销静默
	Model             string    // 新增：公开模型名
	Policy            string    // 新增：命中的策略分组名称
	RequestID         string    // 新增：网关请求 ID
	AttemptNum        int       // 新增：当前尝试序号（从 1 开始）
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
		// Bare http.Transport defaults MaxIdleConnsPerHost to 2, recycling most
		// connections after a burst and forcing repeated TCP/TLS handshakes on
		// the next wave. Keep enough idle connections warm for concurrent LLM traffic.
		MaxIdleConns:        256,
		MaxIdleConnsPerHost: 64,
		IdleConnTimeout:     90 * time.Second,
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

func (a Attempt) Execute(ctx context.Context, w http.ResponseWriter, inbound *http.Request, upstream domain.Upstream, raw []byte, stream bool) (result Result) {
	startedAt := a.currentTime()
	if a.Adapter == nil || a.Adapter.Protocol() != upstream.Protocol {
		return Result{Err: errors.New("inbound and upstream protocols do not match")}
	}
	var debugCap debugCappedBuffer
	var (
		sentToUpstream      bool
		retryBodySkipped    bool
		responseContentType = "-"
		stage               = "rewrite_model"
	)
	// 计时 defer 在 defer body Close 之后、pushAttemptExitLine 退出响应体格式化/序列化之前计算一次 dur：
	// dur 不含 RetryStatus drain 与退出响应体格式化（含上行请求日志格式化与 Close 耗时），result.Duration 与 ← duration_ms= 共用同一 dur。
	defer func() {
		dur := a.currentTime().Sub(startedAt)
		result.Duration = dur
		if a.DebugSink != nil {
			a.pushAttemptExitLine(upstream, result, dur, responseContentType, debugCap.bufBytes(), retryBodySkipped, sentToUpstream, stage)
		}
	}()
	body, err := a.Adapter.RewriteModel(raw, upstream.NativeModel)
	if err != nil {
		return Result{Err: &LocalParameterError{message: "rewrite native model"}}
	}
	stage = "apply_body"
	body, err = ApplyUpstreamBody(body, upstream)
	if err != nil {
		return Result{Err: &LocalParameterError{message: "apply upstream parameters"}}
	}
	// 只有 OpenAI chat 需要代为索取流式用量：Responses 与 Anthropic 的终止帧自带 usage。
	var usageFilter *protocol.UsageFrameFilter
	if a.Adapter.Protocol() == domain.OpenAIChat {
		var injected bool
		body, injected = ensureStreamUsage(body, upstream)
		if injected {
			usageFilter = &protocol.UsageFrameFilter{}
		}
	}
	stage = "endpoint"
	endpoint, err := a.Adapter.Endpoint(upstream.BaseURL)
	if err != nil {
		return Result{Err: errors.New("build upstream endpoint")}
	}
	stage = "new_request"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return Result{Err: errors.New("build upstream request")}
	}
	stage = "apply_auth"
	if err := ApplyUpstreamRequestHeaders(request.Header, inbound.Header, upstream, a.Adapter); err != nil {
		return Result{Err: errors.New("apply upstream authentication")}
	}
	// Let net/http negotiate and transparently decode gzip: passing through a client's
	// manual Accept-Encoding prevents Go's Transport from auto-decompressing, which
	// otherwise feeds compressed bytes into JSON validation and SSE frame parsing.
	request.Header.Del("Accept-Encoding")
	request.Host = ""

	metrics := domain.AttemptMetrics{RawBytes: int64(len(body))}
	stage = "transport"
	sentToUpstream = true
	a.pushRequestLine(upstream, request, endpoint, body)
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
	responseContentType = mediaTypeOf(response.Header.Get("Content-Type"))
	stage = ""
	retryAfter := a.Adapter.RetryAfter(response.Header, time.Now().UTC())
	var forceRetry *bool
	if a.RetryPolicy.XShouldRetry && response.StatusCode >= http.StatusMultipleChoices {
		forceRetry = parseXShouldRetryHeader(response.Header)
	}
	shouldRetryStatus := a.RetryPolicy.RetryStatus(response.StatusCode)
	if forceRetry != nil {
		shouldRetryStatus = *forceRetry
	}
	if shouldRetryStatus {
		// 绝不读取/drain，由上方 defer response.Body.Close() 在 return 时单次立即关闭：
		// 重试故障转移延迟不被慢上游 body 拖住，也不影响下次 TTFT。
		retryBodySkipped = true
		return Result{
			Status:     response.StatusCode,
			RetryAfter: retryAfter,
			Metrics:    metrics,
			Err:        errors.New("retryable upstream status"),
			Billing:    response.StatusCode == http.StatusPaymentRequired,
			ForceRetry: forceRetry,
		}
	}

	// 以实际上游 Content-Type 判定 SSE 流：显式 application/json 等非 SSE 响应即使客户端
	// 请求了 stream=true 也按非流式处理（不要求 [DONE] 终止符、按 JSON 解析用量）；
	// 仅在缺省 Content-Type 或 text/plain 时保留请求级 stream 兜底以兼容极简 SSE 服务。
	lowerCT := strings.ToLower(strings.TrimSpace(response.Header.Get("Content-Type")))
	streaming := strings.HasPrefix(lowerCT, "text/event-stream") || (stream && (lowerCT == "" || strings.HasPrefix(lowerCT, "text/plain")))
	bufferNonStream := response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices &&
		response.StatusCode != http.StatusNoContent && response.StatusCode != http.StatusResetContent &&
		!streaming && a.RetryPolicy.BadBody
	commitNow := !bufferNonStream
	if commitNow {
		copyResponseHeaders(w.Header(), response.Header)
		w.WriteHeader(response.StatusCode)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
	}
	return a.streamBody(ctx, w, response, retryAfter, metrics, &debugCap, streaming, bufferNonStream, commitNow, startedAt, usageFilter)
}

// Streaming responses commit headers immediately above; streamBody still tracks
// in-band SSE error events so committed streams with errors are never recorded as
// successes (no pin advancement, failure cooldown instead).

// parseXShouldRetryHeader parses the OpenAI-compatible x-should-retry header.
func parseXShouldRetryHeader(h http.Header) *bool {
	switch strings.ToLower(strings.TrimSpace(h.Get("x-should-retry"))) {
	case "true":
		v := true
		return &v
	case "false":
		v := false
		return &v
	default:
		return nil
	}
}

// streamBody pumps an upstream response to the client with deferred commit.
// Streaming commits on the first non-error data event (or buffer cap); non-stream
// 2xx with BadBody enabled validates the whole JSON body before committing.
func (a Attempt) streamBody(
	ctx context.Context, w http.ResponseWriter, response *http.Response,
	retryAfter *time.Time, metrics domain.AttemptMetrics, debugCap *debugCappedBuffer,
	streaming, bufferNonStream, headersCommitted bool, startedAt time.Time,
	usageFilter *protocol.UsageFrameFilter,
) Result {
	observer := a.Adapter.NewStreamObserver()
	var nonStream bytes.Buffer
	var pending bytes.Buffer
	usageTruncated := false
	complete := false
	var firstByteAt time.Time
	flusher, _ := w.(http.Flusher)

	commitHeader := func() {
		if headersCommitted {
			return
		}
		copyResponseHeaders(w.Header(), response.Header)
		w.WriteHeader(response.StatusCode)
		headersCommitted = true
		if streaming && flusher != nil {
			flusher.Flush()
		}
	}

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
	clientWriteResult := func() Result {
		if streaming {
			observer.Finish()
		}
		return Result{Status: response.StatusCode, Committed: true, Complete: false, RetryAfter: retryAfter,
			FailureKind: FailureClientWrite, Usage: currentUsage(), Metrics: metrics, Err: errors.New("client write failure")}
	}
	writeClient := func(data []byte) bool {
		commitHeader()
		if len(data) == 0 {
			return true
		}
		written, writeErr := w.Write(data)
		if writeErr != nil || written != len(data) {
			return false
		}
		if streaming && flusher != nil {
			flusher.Flush()
		}
		return true
	}
	streamHadError := false
	streamErrStatus := 0
	streamErrBill := false

	// finishCommitted builds the terminal result once upstream EOF is reached.
	finishCommitted := func(isEOF bool, cErr error) Result {
		if streaming && response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices {
			complete = isEOF && observer.Completed() && !streamHadError
		} else {
			complete = isEOF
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
			result.StreamErrorStatus = streamErrStatus
			result.Billing = streamErrBill
			switch {
			case streamHadError:
				result.Err = errors.New("upstream stream reported error event")
			case !isEOF && cErr != nil:
				result.Err = cErr
			default:
				result.Err = errors.New("upstream stream ended before completion terminator")
			}
		}
		return result
	}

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
			if !headersCommitted {
				// 尚未向客户端写出任何字节：按传输超时失败返回，允许走 transport 切流。
				return Result{Status: 0, Transport: true, Committed: false, Complete: false, RetryAfter: retryAfter,
					Usage: currentUsage(), Metrics: metrics, Err: errStreamIdleTimeout}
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
				if a.DebugSink != nil {
					_, _ = debugCap.Write(c.data)
				}
				if streaming {
					observer.Observe(chunk)
					// 用量与错误判定看上游原始字节；写给客户端的字节要隐藏代为索取
					// usage 后多出的那一帧，保持客户端未请求 include_usage 时的原貌。
					clientChunk := chunk
					if usageFilter != nil {
						clientChunk = usageFilter.Write(chunk)
					}
					if !headersCommitted {
						_, _ = pending.Write(clientChunk)
						if failed, st, bill := observer.StreamError(); failed {
							stopBodyAndWaitPump()
							return Result{Status: st, Committed: false, Complete: false, RetryAfter: retryAfter,
								StreamErrorStatus: st, Billing: bill, Usage: observer.Usage(), Metrics: metrics,
								Err: errors.New("upstream stream error event before commit")}
						}
						if true { // commit first non-error chunk immediately to preserve live streaming latency
							if !writeClient(pending.Bytes()) {
								stopBodyAndWaitPump()
								return clientWriteResult()
							}
							pending.Reset()
						}
					} else {
						if failed, st, bill := observer.StreamError(); failed {
							streamHadError, streamErrStatus, streamErrBill = true, st, bill
						}
						if !writeClient(clientChunk) {
							stopBodyAndWaitPump()
							return clientWriteResult()
						}
					}
				} else if bufferNonStream && !headersCommitted {
					if nonStream.Len()+len(chunk) > maxBufferedBody {
						usageTruncated = true
						nonStream.Reset()
					} else if !usageTruncated {
						_, _ = nonStream.Write(chunk)
					}
				} else {
					if !bufferNonStream && !usageTruncated {
						if nonStream.Len()+len(chunk) > maxUsageBody {
							usageTruncated = true
							nonStream.Reset()
						} else {
							_, _ = nonStream.Write(chunk)
						}
					}
					if !writeClient(chunk) {
						stopBodyAndWaitPump()
						return clientWriteResult()
					}
				}
			}
			if c.err != nil {
				if ctx.Err() != nil {
					stopBodyAndWaitPump()
					if streaming {
						observer.Finish()
					}
					return Result{Status: response.StatusCode, Committed: true, Complete: false, RetryAfter: retryAfter,
						FailureKind: FailureClientCanceled, Usage: currentUsage(), Metrics: metrics, Err: ctx.Err()}
				}
				isEOF := errors.Is(c.err, io.EOF)
				if streaming {
					observer.Finish()
					// 过滤器可能还持有最后一个不完整帧，流结束前必须吐出，否则客户端少收字节。
					if usageFilter != nil {
						if tail := usageFilter.Flush(); len(tail) > 0 {
							if !headersCommitted {
								_, _ = pending.Write(tail)
							} else if !writeClient(tail) {
								stopBodyAndWaitPump()
								return clientWriteResult()
							}
						}
					}
					if !headersCommitted {
						if failed, st, bill := observer.StreamError(); failed {
							return Result{Status: st, Committed: false, Complete: false, RetryAfter: retryAfter,
								StreamErrorStatus: st, Billing: bill, Usage: observer.Usage(), Metrics: metrics,
								Err: errors.New("upstream stream error before completion")}
						}
						if !writeClient(pending.Bytes()) {
							stopBodyAndWaitPump()
							return clientWriteResult()
						}
						pending.Reset()
					}
					return finishCommitted(isEOF, c.err)
				}
				if bufferNonStream && !headersCommitted {
					if !isEOF || usageTruncated {
						return Result{Status: response.StatusCode, Committed: false, Complete: false, BadBody: true,
							RetryAfter: retryAfter, Usage: domain.Usage{}, Metrics: metrics,
							Err: errors.New("non-stream upstream body interrupted before validation")}
					}
					valid, bill, errStatus := protocol.ValidateNonStreamBody(nonStream.Bytes(), response.Header.Get("Content-Type"))
					if !valid {
						return Result{Status: response.StatusCode, Committed: false, Complete: false, BadBody: true, Billing: bill, BadBodyStatus: errStatus,
							RetryAfter: retryAfter, Usage: domain.Usage{}, Metrics: metrics,
							Err: errors.New("invalid or error upstream JSON body")}
					}
					if !writeClient(nonStream.Bytes()) {
						stopBodyAndWaitPump()
						return clientWriteResult()
					}
				}
				return finishCommitted(isEOF, c.err)
			}
		}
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

// ApplyUpstreamRequestHeaders applies filtered inbound headers, custom upstream
// headers and native auth in the exact order used by relay attempts. A nil
// inboundHeaders is treated as empty for synthetic compatibility probes.
func ApplyUpstreamRequestHeaders(destination http.Header, inboundHeaders http.Header, upstream domain.Upstream, adapter protocol.Adapter) error {
	if inboundHeaders != nil {
		copyRequestHeaders(destination, inboundHeaders)
	}
	applyUpstreamHeaders(destination, upstream.Headers)
	return adapter.ApplyAuth(destination, upstream)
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
