// Package compatcheck probes an upstream's native protocol and declared
// capabilities without touching relay usage, cooldown or request log state.
package compatcheck

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/protocol"
	"github.com/aceaura/model-surge-relay/backend/proxy"
	"github.com/aceaura/model-surge-relay/backend/store"
	"github.com/aceaura/model-surge-relay/backend/svclog"
)

const (
	DefaultTimeout     = 15 * time.Second
	minTimeout         = time.Second
	maxTimeout         = 60 * time.Second
	maxConcurrency     = 4
	maxResponseBody    = 256 << 10
	maxDetailRunes     = 512
	maxRedirects       = 3
	logSource          = "compatcheck"
	itemProtocolEndpt  = "protocol_endpoint"
	itemAuth           = "auth"
	itemModel          = "model"
	itemResponseSchema = "response_schema"
	itemVision         = "vision"
	itemReasoning      = "reasoning"
)

// UpstreamStore is the minimal persistence surface used by saved checks.
type UpstreamStore interface {
	GetUpstream(ctx context.Context, id string) (domain.Upstream, error)
	SaveUpstreamCompatibilityReport(ctx context.Context, id string, report domain.CompatibilityReport) error
}

type logSink interface {
	Push(level, source, msg string)
}

type inflightCall struct {
	done   chan struct{}
	report domain.CompatibilityReport
	err    error
}

// Runner executes native protocol probes with global concurrency limiting and
// per-upstream singleflight for saved checks.
type Runner struct {
	store    UpstreamStore
	logs     logSink
	client   *http.Client
	sem      chan struct{}
	mu       sync.Mutex
	inflight map[string]*inflightCall
}

func NewRunner(st UpstreamStore, logs *svclog.Ring) *Runner {
	var sink logSink
	if logs != nil {
		sink = logs
	}
	return &Runner{
		store: st,
		logs:  sink,
		client: &http.Client{
			Transport: cloneTransport(),
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) > maxRedirects {
					return &redirectRejectedError{reason: "redirect limit exceeded", host: req.URL.Hostname()}
				}
				if len(via) > 0 && !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
					return &redirectRejectedError{reason: "cross-host redirect rejected", host: req.URL.Host}
				}
				// Never downgrade from HTTPS to cleartext HTTP on redirect: Go copies
				// Authorization for same-domain redirects and would leak the API key.
				if len(via) > 0 && strings.EqualFold(via[0].URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
					return &redirectRejectedError{reason: "scheme downgrade redirect rejected", host: req.URL.Host}
				}
				return nil
			},
		},
		sem:      make(chan struct{}, maxConcurrency),
		inflight: make(map[string]*inflightCall),
	}
}

func cloneTransport() http.RoundTripper {
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		return base.Clone()
	}
	return &http.Transport{}
}

type redirectRejectedError struct {
	reason string
	host   string
}

func (e *redirectRejectedError) Error() string {
	return e.reason + ": " + e.host
}

func normalizeTimeout(timeout time.Duration) time.Duration {
	if timeout <= 0 {
		return DefaultTimeout
	}
	if timeout < minTimeout {
		return minTimeout
	}
	if timeout > maxTimeout {
		return maxTimeout
	}
	return timeout
}

// CheckDraft validates and probes an unsaved draft without persisting anything.
func (r *Runner) CheckDraft(ctx context.Context, input domain.UpstreamInput, timeout time.Duration, probeCapabilities bool) (domain.CompatibilityReport, error) {
	_, upstream, err := draftUpstream(input)
	if err != nil {
		return domain.CompatibilityReport{}, err
	}
	report := r.runProbe(ctx, upstream, timeout, probeCapabilities, "draft")
	return report, nil
}

func draftUpstream(input domain.UpstreamInput) (domain.UpstreamInput, domain.Upstream, error) {
	normalized, err := domain.NormalizeUpstreamEffort(input)
	if err != nil {
		return input, domain.Upstream{}, err
	}
	normalized.Protocol = domain.NormalizeProtocol(normalized.Protocol)
	normalized.Routing, err = domain.NormalizeUpstreamRouting(normalized.Routing)
	if err != nil {
		return input, domain.Upstream{}, apperr.Field(apperr.InvalidRequest, "routing", err.Error())
	}
	normalized.Capabilities, err = domain.NormalizeCapabilities(normalized.Capabilities)
	if err != nil {
		return input, domain.Upstream{}, apperr.Field(apperr.InvalidRequest, "capabilities", err.Error())
	}
	if err := store.ValidateUpstreamInput(normalized); err != nil {
		return input, domain.Upstream{}, err
	}
	apiKey := ""
	if normalized.APIKey != nil {
		apiKey = *normalized.APIKey
	}
	upstream := domain.Upstream{
		ID:            normalized.ID,
		Name:          strings.TrimSpace(normalized.Name),
		Protocol:      normalized.Protocol,
		BaseURL:       strings.TrimRight(strings.TrimSpace(normalized.BaseURL), "/"),
		APIKey:        apiKey,
		NativeModel:   strings.TrimSpace(normalized.NativeModel),
		Headers:       normalized.Headers,
		Defaults:      normalized.Defaults,
		Overrides:     normalized.Overrides,
		Efforts:       normalized.Efforts,
		EffortFormat:  normalized.EffortFormat,
		EffortIn:      normalized.EffortIn,
		EffortOff:     normalized.EffortOff,
		EffortBudgets: normalized.EffortBudgets,
		EffortEnabled: normalized.EffortEnabled,
		Capabilities:  normalized.Capabilities,
		Strip:         normalized.Strip,
		Enabled:       normalized.Enabled,
	}
	return normalized, upstream, nil
}

// CheckSaved probes a saved upstream and persists its compatibility report.
func (r *Runner) CheckSaved(ctx context.Context, upstreamID string, timeout time.Duration, probeCapabilities bool) (domain.CompatibilityReport, error) {
	return r.checkSaved(ctx, upstreamID, timeout, probeCapabilities, "manual")
}

// ConnectivitySaved sends one minimal native-protocol request and reports
// whether the upstream model is usable (2xx). It never persists reports or
// touches request/runtime state, and returns probe failures as a result.
func (r *Runner) ConnectivitySaved(ctx context.Context, upstreamID string, timeout time.Duration) (domain.ConnectivityResult, error) {
	if r == nil || r.store == nil {
		return domain.ConnectivityResult{}, errors.New("upstream store is not configured")
	}
	upstream, err := r.store.GetUpstream(ctx, upstreamID)
	if err != nil {
		return domain.ConnectivityResult{}, err
	}
	timeout = normalizeTimeout(timeout)
	if timeout > 15*time.Second {
		timeout = 15 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	adapter := protocol.For(upstream.Protocol)
	if adapter == nil {
		return domain.ConnectivityResult{Error: "unsupported protocol"}, nil
	}
	if err := r.acquireSem(ctx); err != nil {
		return domain.ConnectivityResult{Error: "probe timed out waiting for execution slot"}, nil
	}
	defer r.releaseSem()

	raw, err := nativeProbeBody(upstream.Protocol, upstream.NativeModel, false, "")
	if err != nil {
		return domain.ConnectivityResult{Error: "failed to build native request body"}, nil
	}
	res := r.send(ctx, upstream, adapter, raw)
	out := domain.ConnectivityResult{StatusCode: res.status, LatencyMS: res.latencyMS}
	if res.err != nil {
		out.Error = res.err.Error()
		return out, nil
	}
	if res.status >= 200 && res.status < 300 {
		out.OK = true
		return out, nil
	}
	if len(res.body) > 0 {
		out.Error = fmt.Sprintf("HTTP %d: %s", res.status, bodySnippet(res.body, upstream.APIKey))
	} else {
		out.Error = fmt.Sprintf("HTTP %d", res.status)
	}
	return out, nil
}

// StartAutoCheck runs a saved check in the background detached from the HTTP
// request context. Concurrent triggers for the same upstream share one flight.
func (r *Runner) StartAutoCheck(upstreamID string, timeout time.Duration) {
	if r == nil {
		return
	}
	d := normalizeTimeout(timeout)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), d+5*time.Second)
		defer cancel()
		_, _ = r.checkSaved(ctx, upstreamID, d, true, "auto")
	}()
}

func (r *Runner) checkSaved(ctx context.Context, upstreamID string, timeout time.Duration, probeCapabilities bool, source string) (domain.CompatibilityReport, error) {
	// Include capability-probing mode in the flight key: a capability-disabled base check
	// must never absorb a capability-enabled flight and overwrite full results with skips.
	flightKey := fmt.Sprintf("%s\x00%t", upstreamID, probeCapabilities)
	r.mu.Lock()
	if r.inflight == nil {
		r.inflight = make(map[string]*inflightCall)
	}
	if call, ok := r.inflight[flightKey]; ok {
		r.mu.Unlock()
		select {
		case <-call.done:
			return call.report, call.err
		case <-ctx.Done():
			return domain.CompatibilityReport{}, ctx.Err()
		}
	}
	call := &inflightCall{done: make(chan struct{})}
	r.inflight[flightKey] = call
	r.mu.Unlock()

	defer func() {
		r.mu.Lock()
		delete(r.inflight, flightKey)
		r.mu.Unlock()
		close(call.done)
	}()

	call.report, call.err = r.executeSaved(ctx, upstreamID, timeout, probeCapabilities, source)
	return call.report, call.err
}

func (r *Runner) executeSaved(ctx context.Context, upstreamID string, timeout time.Duration, probeCapabilities bool, source string) (domain.CompatibilityReport, error) {
	if r.store == nil {
		return domain.CompatibilityReport{}, errors.New("upstream store is not configured")
	}
	upstream, err := r.store.GetUpstream(ctx, upstreamID)
	if err != nil {
		return domain.CompatibilityReport{}, err
	}
	report := r.runProbe(ctx, upstream, timeout, probeCapabilities, source)
	if report.OverallStatus == domain.CompatOverallBusy {
		// No probe reached the upstream; never overwrite a stored report with local queue congestion.
		return report, nil
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	latest, err := r.store.GetUpstream(saveCtx, upstreamID)
	if err != nil {
		return report, err
	}
	if !sameProbeTarget(upstream, latest) {
		// The upstream's probed target changed while probing; never overwrite the new
		// configuration's compatibility state with a report for the old target.
		return report, nil
	}
	if cond, ok := r.store.(interface {
		SaveUpstreamCompatibilityReportIfTargetMatches(context.Context, string, domain.Upstream, domain.CompatibilityReport) (bool, error)
	}); ok {
		// Atomic single-statement guard closes the gap between the GetUpstream check above
		// and a concurrent UpdateUpstream that cleared compat_report for a new target.
		if _, err := cond.SaveUpstreamCompatibilityReportIfTargetMatches(saveCtx, upstreamID, upstream, report); err != nil {
			return report, err
		}
		return report, nil
	}
	if err := r.store.SaveUpstreamCompatibilityReport(saveCtx, upstreamID, report); err != nil {
		return report, err
	}
	return report, nil
}

func sameProbeTarget(a, b domain.Upstream) bool {
	return a.Protocol == b.Protocol &&
		a.BaseURL == b.BaseURL &&
		a.NativeModel == b.NativeModel &&
		a.APIKey == b.APIKey &&
		a.EffortEnabled == b.EffortEnabled &&
		a.EffortFormat == b.EffortFormat
}

func (r *Runner) acquireSem(ctx context.Context) error {
	select {
	case r.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Runner) releaseSem() {
	<-r.sem
}

type probeHTTPResult struct {
	status      int
	body        []byte
	contentType string
	latencyMS   int64
	err         error
}

func (r *Runner) send(ctx context.Context, upstream domain.Upstream, adapter protocol.Adapter, rawBody []byte) probeHTTPResult {
	rewritten, err := adapter.RewriteModel(rawBody, upstream.NativeModel)
	if err != nil {
		return probeHTTPResult{err: errors.New("rewrite native model failed")}
	}
	body, err := proxy.ApplyUpstreamBody(rewritten, upstream)
	if err != nil {
		return probeHTTPResult{err: errors.New("apply upstream parameters failed")}
	}
	endpoint, err := adapter.Endpoint(upstream.BaseURL)
	if err != nil {
		return probeHTTPResult{err: errors.New("build native endpoint failed")}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return probeHTTPResult{err: errors.New("build upstream request failed")}
	}
	headers := http.Header{"Content-Type": []string{"application/json"}}
	if err := proxy.ApplyUpstreamRequestHeaders(request.Header, headers, upstream, adapter); err != nil {
		return probeHTTPResult{err: errors.New("apply upstream authentication failed")}
	}
	request.Host = ""
	started := time.Now()
	response, err := r.client.Do(request)
	elapsed := time.Since(started).Milliseconds()
	if err != nil {
		var rej *redirectRejectedError
		if errors.As(err, &rej) {
			return probeHTTPResult{latencyMS: elapsed, err: rej}
		}
		if ctx.Err() != nil {
			return probeHTTPResult{latencyMS: elapsed, err: errors.New("probe timed out or was canceled")}
		}
		return probeHTTPResult{latencyMS: elapsed, err: redactError(err.Error(), upstream.APIKey)}
	}
	defer response.Body.Close()
	data, readErr := io.ReadAll(io.LimitReader(response.Body, maxResponseBody))
	if readErr != nil {
		return probeHTTPResult{status: response.StatusCode, latencyMS: elapsed, err: errors.New("read upstream response body failed")}
	}
	return probeHTTPResult{
		status:      response.StatusCode,
		body:        data,
		contentType: response.Header.Get("Content-Type"),
		latencyMS:   elapsed,
	}
}

func (r *Runner) runProbe(baseCtx context.Context, upstream domain.Upstream, timeout time.Duration, probeCapabilities bool, source string) domain.CompatibilityReport {
	timeout = normalizeTimeout(timeout)
	ctx, cancel := context.WithTimeout(baseCtx, timeout)
	defer cancel()

	started := time.Now()
	checkedAt := time.Now().UTC()
	report := domain.CompatibilityReport{
		CheckedAt: checkedAt,
		Protocol:  upstream.Protocol,
		Items:     make([]domain.CompatibilityItem, 0, 6),
		Source:    source,
	}
	adapter := protocol.For(upstream.Protocol)
	if adapter == nil {
		report.OverallStatus = domain.CompatOverallIncompatible
		report.Summary = "unsupported protocol"
		report.Items = append(report.Items, skippedItem(itemProtocolEndpt, "unsupported protocol"))
		report.DurationMS = time.Since(started).Milliseconds()
		return report
	}
	if ep, err := adapter.Endpoint(upstream.BaseURL); err == nil {
		report.Endpoint = cleanEndpoint(ep)
	}

	if err := r.acquireSem(ctx); err != nil {
		report.OverallStatus = domain.CompatOverallBusy
		report.Summary = "probe timed out waiting for execution slot"
		report.Items = append(report.Items,
			skippedItem(itemProtocolEndpt, report.Summary),
			skippedItem(itemAuth, "local execution slot timeout before any HTTP request"),
			skippedItem(itemModel, "no HTTP response"),
			skippedItem(itemResponseSchema, "no HTTP response"),
			skippedItem(itemVision, "base check did not pass"),
			skippedItem(itemReasoning, "base check did not pass"),
		)
		report.DurationMS = time.Since(started).Milliseconds()
		r.logReport(upstream, report)
		return report
	}
	defer r.releaseSem()

	baseRaw, err := nativeProbeBody(upstream.Protocol, upstream.NativeModel, false, "")
	if err != nil {
		report.OverallStatus = domain.CompatOverallIncompatible
		report.Summary = "failed to build native request body"
		report.DurationMS = time.Since(started).Milliseconds()
		r.logReport(upstream, report)
		return report
	}
	baseResult := r.send(ctx, upstream, adapter, baseRaw)
	report.HTTPStatus = baseResult.status

	var schemaPass bool
	report.Items = append(report.Items, classifyBaseItems(&report, baseResult, upstream.APIKey, &schemaPass)...)

	visionItem, reasoningItem := r.probeCapabilities(ctx, upstream, adapter, probeCapabilities, schemaPass)
	report.Items = append(report.Items, visionItem, reasoningItem)
	if report.OverallStatus == domain.CompatOverallCompatible && (visionItem.Status == domain.CompatItemFail || reasoningItem.Status == domain.CompatItemFail) {
		report.OverallStatus = domain.CompatOverallPartial
		report.Summary = "native protocol is compatible, but a declared capability failed live verification"
	}

	report.DurationMS = time.Since(started).Milliseconds()
	r.logReport(upstream, report)
	return report
}

func classifyBaseItems(report *domain.CompatibilityReport, res probeHTTPResult, apiKey string, schemaPass *bool) []domain.CompatibilityItem {
	proto := report.Protocol
	httpStatus := res.status
	switch {
	case res.err != nil:
		var rej *redirectRejectedError
		if errors.As(res.err, &rej) {
			report.OverallStatus = domain.CompatOverallIncompatible
			report.Summary = rej.reason + " (target host: " + rej.host + ")"
			return []domain.CompatibilityItem{
				failItem(itemProtocolEndpt, 0, res.latencyMS, report.Summary, apiKey),
				skippedItem(itemAuth, "redirect rejected before request completed"),
				skippedItem(itemModel, "not evaluated"),
				skippedItem(itemResponseSchema, "redirect rejected"),
			}
		}
		if httpStatus > 0 {
			items := []domain.CompatibilityItem{
				passItem(itemProtocolEndpt, httpStatus, res.latencyMS, "native endpoint responded before response body read failed"),
			}
			if httpStatus == http.StatusUnauthorized || httpStatus == http.StatusForbidden {
				report.OverallStatus = domain.CompatOverallIncompatible
				report.Summary = fmt.Sprintf("authentication failed (HTTP %d) and response body could not be read completely", httpStatus)
				items = append(items, failItem(itemAuth, httpStatus, res.latencyMS, "credentials rejected by upstream", apiKey))
			} else {
				report.OverallStatus = domain.CompatOverallPartial
				report.Summary = fmt.Sprintf("upstream responded with HTTP %d but response body read failed before completion", httpStatus)
				items = append(items, passItem(itemAuth, httpStatus, res.latencyMS, "endpoint responded without an auth rejection"))
			}
			items = append(items,
				warnItem(itemModel, httpStatus, res.latencyMS, "response body read failed before model acceptance could be verified", apiKey),
				warnItem(itemResponseSchema, httpStatus, res.latencyMS, "response body read failed: "+res.err.Error(), apiKey),
			)
			return items
		}
		report.OverallStatus = domain.CompatOverallFailed
		report.Summary = "network or timeout failure without an HTTP response"
		return []domain.CompatibilityItem{
			failItem(itemProtocolEndpt, 0, res.latencyMS, res.err.Error(), apiKey),
			skippedItem(itemAuth, "no HTTP response"),
			skippedItem(itemModel, "no HTTP response"),
			skippedItem(itemResponseSchema, "no HTTP response"),
		}
	case httpStatus == http.StatusUnauthorized || httpStatus == http.StatusForbidden:
		report.OverallStatus = domain.CompatOverallIncompatible
		report.Summary = fmt.Sprintf("authentication failed (HTTP %d): endpoint exists but credentials were rejected", httpStatus)
		return []domain.CompatibilityItem{
			passItem(itemProtocolEndpt, httpStatus, res.latencyMS, "native endpoint responded"),
			failItem(itemAuth, httpStatus, res.latencyMS, "credentials rejected by upstream", apiKey),
			skippedItem(itemModel, "authentication failed before model check"),
			skippedItem(itemResponseSchema, "authentication failed"),
		}
	case httpStatus == http.StatusNotFound || httpStatus == http.StatusMethodNotAllowed:
		report.OverallStatus = domain.CompatOverallIncompatible
		report.Summary = fmt.Sprintf("upstream does not support the %s native endpoint (HTTP %d); check protocol and base_url path", proto, httpStatus)
		return []domain.CompatibilityItem{
			failItem(itemProtocolEndpt, httpStatus, res.latencyMS, "native endpoint path not found or method not allowed", apiKey),
			passItem(itemAuth, httpStatus, res.latencyMS, "endpoint responded without an auth rejection"),
			skippedItem(itemModel, "endpoint path mismatch"),
			skippedItem(itemResponseSchema, "non-2xx response"),
		}
	case httpStatus == http.StatusBadRequest || httpStatus == http.StatusUnprocessableEntity:
		report.OverallStatus = domain.CompatOverallPartial
		snippet := bodySnippet(res.body, apiKey)
		items := []domain.CompatibilityItem{
			passItem(itemProtocolEndpt, httpStatus, res.latencyMS, "native endpoint exists"),
			passItem(itemAuth, httpStatus, res.latencyMS, "not rejected by authentication"),
		}
		if looksLikeModelError(res.body) {
			report.Summary = fmt.Sprintf("model not found or invalid (HTTP %d)", httpStatus)
			items = append(items, failItem(itemModel, httpStatus, res.latencyMS, snippet, apiKey))
		} else {
			report.Summary = fmt.Sprintf("upstream returned HTTP %d for minimal request; endpoint and auth reachable", httpStatus)
			items = append(items, warnItem(itemModel, httpStatus, res.latencyMS, snippet, apiKey))
		}
		items = append(items, skippedItem(itemResponseSchema, "non-2xx response"))
		return items
	case httpStatus >= 200 && httpStatus < 300:
		if reason := nativeSchemaError(proto, res.body, res.contentType); reason != "" {
			report.OverallStatus = domain.CompatOverallIncompatible
			report.Summary = "HTTP 2xx response does not match the selected native protocol schema"
			return []domain.CompatibilityItem{
				passItem(itemProtocolEndpt, httpStatus, res.latencyMS, "native endpoint responded with 2xx"),
				passItem(itemAuth, httpStatus, res.latencyMS, "authenticated successfully"),
				skippedItem(itemModel, "response schema mismatch"),
				failItem(itemResponseSchema, httpStatus, res.latencyMS, reason, apiKey),
			}
		}
		*schemaPass = true
		report.OverallStatus = domain.CompatOverallCompatible
		report.Summary = "native protocol endpoint, authentication, model and response schema all passed"
		return []domain.CompatibilityItem{
			passItem(itemProtocolEndpt, httpStatus, res.latencyMS, "native endpoint responded with 2xx"),
			passItem(itemAuth, httpStatus, res.latencyMS, "authenticated successfully"),
			passItem(itemModel, httpStatus, res.latencyMS, "model accepted"),
			passItem(itemResponseSchema, httpStatus, res.latencyMS, "response matches native "+string(proto)+" schema"),
		}
	default:
		report.OverallStatus = domain.CompatOverallPartial
		if httpStatus == http.StatusTooManyRequests || httpStatus >= 500 {
			report.Summary = fmt.Sprintf("endpoint exists but service is rate-limited or temporarily unavailable (HTTP %d)", httpStatus)
		} else {
			report.Summary = fmt.Sprintf("upstream returned non-2xx HTTP %d", httpStatus)
		}
		return []domain.CompatibilityItem{
			passItem(itemProtocolEndpt, httpStatus, res.latencyMS, "native endpoint responded"),
			passItem(itemAuth, httpStatus, res.latencyMS, "not rejected by authentication"),
			skippedItem(itemModel, "request not accepted for completion"),
			skippedItem(itemResponseSchema, "non-2xx response"),
		}
	}
}

func (r *Runner) probeCapabilities(ctx context.Context, upstream domain.Upstream, adapter protocol.Adapter, enabled bool, schemaPass bool) (domain.CompatibilityItem, domain.CompatibilityItem) {
	if !enabled || !schemaPass {
		reason := "base response_schema check did not pass"
		if !enabled {
			reason = "capability probing disabled"
		}
		return skippedItem(itemVision, reason), skippedItem(itemReasoning, reason)
	}

	visionItem := skippedItem(itemVision, "vision capability declared unsupported")
	if upstream.Capabilities.Vision == domain.TriSupported || upstream.Capabilities.Vision == domain.TriUnknown {
		raw, err := nativeProbeBody(upstream.Protocol, upstream.NativeModel, true, "")
		if err != nil {
			visionItem = warnItem(itemVision, 0, 0, "failed to build vision probe body", upstream.APIKey)
		} else {
			res := r.send(ctx, upstream, adapter, raw)
			visionItem = classifyCapabilityItem(itemVision, "vision", res, upstream.APIKey, upstream.Protocol)
		}
	}

	reasoningItem := skippedItem(itemReasoning, "reasoning capability declared unsupported")
	if upstream.Capabilities.Reasoning.Support == domain.TriSupported || upstream.Capabilities.Reasoning.Support == domain.TriUnknown {
		if !upstream.EffortEnabled {
			reasoningItem = skippedItem(itemReasoning, "upstream effort conversion is not enabled, cannot probe reasoning via unified reasoning_name")
		} else {
			level := ""
			if len(upstream.Capabilities.Reasoning.Levels) > 0 {
				level = upstream.Capabilities.Reasoning.Levels[0]
			}
			raw, err := nativeProbeBody(upstream.Protocol, upstream.NativeModel, false, level)
			if err != nil {
				reasoningItem = warnItem(itemReasoning, 0, 0, "failed to build reasoning probe body", upstream.APIKey)
			} else {
				res := r.send(ctx, upstream, adapter, raw)
				reasoningItem = classifyCapabilityItem(itemReasoning, "reasoning", res, upstream.APIKey, upstream.Protocol)
			}
		}
	}
	return visionItem, reasoningItem
}

func classifyCapabilityItem(name, label string, res probeHTTPResult, apiKey string, proto domain.Protocol) domain.CompatibilityItem {
	switch {
	case res.err != nil:
		if res.status > 0 {
			return warnItem(name, res.status, res.latencyMS,
				fmt.Sprintf("capability probe received HTTP %d but response body read failed: %s", res.status, res.err.Error()), apiKey)
		}
		return warnItem(name, 0, res.latencyMS, "capability probe transport error: "+res.err.Error(), apiKey)
	case res.status >= 200 && res.status < 300:
		if isErr, errStatus, _ := protocol.InspectErrorJSON(res.body); isErr {
			if errStatus == http.StatusTooManyRequests || errStatus == http.StatusRequestTimeout || errStatus >= 500 || errStatus == 0 {
				return warnItem(name, res.status, res.latencyMS,
					fmt.Sprintf("inconclusive %s probe embedded HTTP %d error: %s", label, errStatus, bodySnippet(res.body, apiKey)), apiKey)
			}
			if !capabilityProbeRejected(res.body, label) {
				return warnItem(name, res.status, res.latencyMS,
					fmt.Sprintf("inconclusive %s probe embedded HTTP %d unrelated to %s: %s", label, errStatus, label, bodySnippet(res.body, apiKey)), apiKey)
			}
			return failItem(name, res.status, res.latencyMS,
				fmt.Sprintf("%s capability probe failed with embedded HTTP %d: %s", label, errStatus, bodySnippet(res.body, apiKey)), apiKey)
		}
		if reason := nativeSchemaError(proto, res.body, res.contentType); reason != "" {
			return warnItem(name, res.status, res.latencyMS,
				fmt.Sprintf("inconclusive %s probe (HTTP %d schema mismatch): %s", label, res.status, reason), apiKey)
		}
		return passItem(name, res.status, res.latencyMS, label+" capability probe succeeded")
	case res.status >= 400 && res.status < 500 && res.status != http.StatusRequestTimeout && res.status != http.StatusTooManyRequests:
		if capabilityProbeRejected(res.body, label) {
			return failItem(name, res.status, res.latencyMS,
				fmt.Sprintf("%s capability probe failed with HTTP %d: %s", label, res.status, bodySnippet(res.body, apiKey)), apiKey)
		}
		return warnItem(name, res.status, res.latencyMS,
			fmt.Sprintf("inconclusive %s probe (HTTP %d unrelated to %s): %s", label, res.status, label, bodySnippet(res.body, apiKey)), apiKey)
	default:
		return warnItem(name, res.status, res.latencyMS,
			fmt.Sprintf("inconclusive %s probe result (HTTP %d): %s", label, res.status, bodySnippet(res.body, apiKey)), apiKey)
	}
}

// capabilityProbeRejected reports whether a rejection body actually talks about
// the probed capability. A 4xx about something else (token ceilings, content
// policy, an unrelated malformed field) proves nothing about the capability and
// must stay inconclusive rather than being written back as "unsupported".
func capabilityProbeRejected(body []byte, label string) bool {
	s := strings.ToLower(string(body))
	var keywords []string
	switch label {
	case "vision":
		keywords = []string{"vision", "image", "multimodal", "multi-modal", "picture", "photo"}
	case "reasoning":
		keywords = []string{"reasoning", "thinking", "budget_tokens"}
	default:
		keywords = []string{strings.ToLower(label)}
	}
	for _, keyword := range keywords {
		if strings.Contains(s, keyword) {
			return true
		}
	}
	return false
}

func looksLikeModelError(body []byte) bool {
	s := strings.ToLower(string(body))
	if !strings.Contains(s, "model") {
		return false
	}
	for _, needle := range []string{"not found", "does not exist", "not exist", "no such", "invalid", "unknown", "unsupported"} {
		if strings.Contains(s, needle) {
			return true
		}
	}
	return false
}

func bodySnippet(body []byte, apiKey string) string {
	if len(body) == 0 {
		return "(empty error body)"
	}
	s := redactSecrets(string(body), apiKey)
	return truncateRunes(sanitizeSingleLine(s), 300)
}

var (
	bearerRe       = regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]+`)
	apiKeyHeaderRe = regexp.MustCompile(`(?i)\b(x-api-key|authorization)\s*[:=]\s*[^\s"',}]+`)
	skTokenRe      = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{6,}\b`)
)

func redactSecrets(s, apiKey string) string {
	if apiKey != "" {
		s = strings.ReplaceAll(s, apiKey, "***")
	}
	s = apiKeyHeaderRe.ReplaceAllString(s, "$1=***")
	s = bearerRe.ReplaceAllString(s, "Bearer ***")
	s = skTokenRe.ReplaceAllString(s, "***")
	return s
}

func redactError(s, apiKey string) error {
	return errors.New(truncateRunes(sanitizeSingleLine(redactSecrets(s, apiKey)), maxDetailRunes))
}

func sanitizeSingleLine(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}

func cleanEndpoint(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	u.User = nil
	return u.String()
}

func passItem(name string, status int, latency int64, detail string) domain.CompatibilityItem {
	return domain.CompatibilityItem{Name: name, Status: domain.CompatItemPass, HTTPStatus: status, LatencyMS: latency, Detail: truncateRunes(sanitizeSingleLine(detail), maxDetailRunes)}
}

func failItem(name string, status int, latency int64, detail, apiKey string) domain.CompatibilityItem {
	return domain.CompatibilityItem{Name: name, Status: domain.CompatItemFail, HTTPStatus: status, LatencyMS: latency, Detail: truncateRunes(sanitizeSingleLine(redactSecrets(detail, apiKey)), maxDetailRunes)}
}

func warnItem(name string, status int, latency int64, detail, apiKey string) domain.CompatibilityItem {
	return domain.CompatibilityItem{Name: name, Status: domain.CompatItemWarn, HTTPStatus: status, LatencyMS: latency, Detail: truncateRunes(sanitizeSingleLine(redactSecrets(detail, apiKey)), maxDetailRunes)}
}

func skippedItem(name, detail string) domain.CompatibilityItem {
	return domain.CompatibilityItem{Name: name, Status: domain.CompatItemSkipped, Detail: truncateRunes(sanitizeSingleLine(detail), maxDetailRunes)}
}

func (r *Runner) logReport(upstream domain.Upstream, report domain.CompatibilityReport) {
	if r.logs == nil {
		return
	}
	level := svclog.LevelInfo
	if report.OverallStatus != domain.CompatOverallCompatible {
		level = svclog.LevelWarn
	}
	summary := truncateRunes(sanitizeSingleLine(redactSecrets(report.Summary, upstream.APIKey)), 200)
	msg := fmt.Sprintf("upstream compatibility check upstream_id=%s name=%s protocol=%s overall=%s http=%d duration_ms=%d source=%s summary=%s",
		upstream.ID, sanitizeSingleLine(redactSecrets(upstream.Name, upstream.APIKey)), upstream.Protocol,
		report.OverallStatus, report.HTTPStatus, report.DurationMS, report.Source, summary)
	r.logs.Push(level, logSource, msg)
}
