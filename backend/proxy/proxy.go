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
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/protocol"
)

const (
	copyBufferSize = 16 << 10
	maxUsageBody   = 4 << 20
)

type Result struct {
	Status     int
	Committed  bool
	Complete   bool
	Usage      domain.Usage
	RetryAfter *time.Time
	Err        error
}

type Attempt struct {
	Client  *http.Client
	Adapter protocol.Adapter
}

func NewClient(responseHeaderTimeout time.Duration) *http.Client {
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: responseHeaderTimeout,
		ExpectContinueTimeout: time.Second,
	}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func RetryableStatus(status int) bool {
	return status == http.StatusUnauthorized || status == http.StatusForbidden ||
		status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500
}

// Execute returns retryable statuses without committing them to the client.
// Every other response is streamed as-is; once WriteHeader is called there is
// deliberately no route back into the gateway retry loop.
func (a Attempt) Execute(ctx context.Context, w http.ResponseWriter, inbound *http.Request, upstream domain.Upstream, raw []byte, stream bool) Result {
	body, err := a.Adapter.RewriteModel(raw, upstream.NativeModel)
	if err != nil {
		return Result{Err: errors.New("rewrite native model")}
	}
	body, err = ApplyParams(body, upstream.Defaults, upstream.Overrides, upstream.Strip)
	if err != nil {
		return Result{Err: errors.New("apply upstream parameters")}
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

	response, err := a.Client.Do(request)
	if err != nil {
		return Result{Err: errors.New("upstream transport failure")}
	}
	defer response.Body.Close()
	if RetryableStatus(response.StatusCode) {
		return Result{
			Status:     response.StatusCode,
			RetryAfter: a.Adapter.RetryAfter(response.Header, time.Now().UTC()),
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
	buffer := make([]byte, copyBufferSize)
	complete := false
	for {
		n, readErr := response.Body.Read(buffer)
		if n > 0 {
			chunk := buffer[:n]
			if streaming {
				observer.Observe(chunk)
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
				if streaming {
					observer.Finish()
				}
				return Result{Status: response.StatusCode, Committed: true, Complete: false,
					Usage: observer.Usage(), Err: errors.New("client write failure")}
			}
			if streaming && flusher != nil {
				flusher.Flush()
			}
		}
		if readErr != nil {
			complete = errors.Is(readErr, io.EOF)
			if streaming {
				observer.Finish()
			}
			usage := domain.Usage{}
			if streaming {
				usage = observer.Usage()
			} else if complete && !usageTruncated {
				usage = a.Adapter.UsageFromJSON(nonStream.Bytes())
			}
			result := Result{Status: response.StatusCode, Committed: true, Complete: complete, Usage: usage}
			if !complete {
				result.Err = errors.New("upstream body interrupted")
			}
			return result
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
