package proxy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/svclog"
)

type EventSink interface {
	Push(level, source, msg string)
}

const captureLimit = 64 << 10

type debugCappedBuffer struct {
	buf bytes.Buffer
}

func (w *debugCappedBuffer) Write(p []byte) (int, error) {
	if w.buf.Len() < captureLimit {
		n := captureLimit - w.buf.Len()
		if n > len(p) {
			n = len(p)
		}
		w.buf.Write(p[:n])
	}
	return len(p), nil // 始终报告完整消费，不让上层 pump 误判 short write
}

func (w *debugCappedBuffer) bufBytes() []byte { return w.buf.Bytes() }

func attemptNum(n int) int {
	if n <= 0 {
		return 1
	}
	return n
}

func upNameOrID(u domain.Upstream) string {
	if u.Name != "" {
		return u.Name
	}
	return u.ID
}

func mediaTypeOf(ct string) string {
	if strings.TrimSpace(ct) == "" {
		return "-"
	}
	if mt, _, err := mime.ParseMediaType(ct); err == nil && mt != "" {
		return mt
	}
	fields := strings.Fields(ct)
	if len(fields) == 0 {
		return "-"
	}
	return fields[0]
}

func safeEndpoint(raw string) string {
	s := strings.NewReplacer("\r", "", "\n", "").Replace(strings.TrimSpace(raw))
	if u, err := url.Parse(s); err == nil {
		u.RawQuery = ""
		u.Fragment = ""
		u.User = nil
		return u.String()
	}
	if idx := strings.IndexByte(s, '?'); idx >= 0 {
		s = s[:idx]
	}
	if idx := strings.IndexByte(s, '#'); idx >= 0 {
		s = s[:idx]
	}
	return s
}

func (a Attempt) pushRequestLine(upstream domain.Upstream, request *http.Request, endpoint string, body []byte) {
	if a.DebugSink == nil {
		return
	}
	msg := fmt.Sprintf(
		"→ %s %s model=%s upstream=%s native=%s protocol=%s policy=%s attempt=%d request_id=%s body=%s",
		request.Method, safeEndpoint(endpoint), svclog.QuoteToken(a.Model),
		svclog.QuoteToken(upNameOrID(upstream)), svclog.QuoteToken(upstream.NativeModel),
		string(a.Adapter.Protocol()), svclog.QuoteToken(a.Policy), attemptNum(a.AttemptNum),
		svclog.QuoteToken(a.RequestID), requestDebugBody(body, upstreamExtraSecrets(upstream)...),
	)
	a.DebugSink.Push(svclog.LevelInfo, "proxy", msg)
}

// upstreamExtraSecrets 合并上游 APIKey 与自定义敏感请求头的非空值，作为字面值兜底替换来源。
func upstreamExtraSecrets(upstream domain.Upstream) []string {
	secrets := make([]string, 0, len(upstream.Headers)+1)
	if upstream.APIKey != "" {
		secrets = append(secrets, upstream.APIKey)
	}
	for name, value := range upstream.Headers {
		if svclog.IsSensitiveKey(name) && strings.TrimSpace(value) != "" {
			secrets = append(secrets, value)
		}
	}
	return secrets
}

func (a Attempt) pushAttemptExitLine(
	upstream domain.Upstream, result Result, duration time.Duration,
	responseContentType string, capBytes []byte,
	retryBodySkipped, sentToUpstream bool, stage string,
) {
	if a.DebugSink == nil {
		return
	}
	// duration 由调用方在 body Close 后、退出日志响应体格式化/序列化前记录（不含 drain），此处直接使用不重复计时。
	durMS := duration.Milliseconds()
	upTok := svclog.QuoteToken(upNameOrID(upstream))
	nativeTok := svclog.QuoteToken(upstream.NativeModel)
	modelTok := svclog.QuoteToken(a.Model)
	ridTok := svclog.QuoteToken(a.RequestID)
	attemptNo := attemptNum(a.AttemptNum)

	if result.Status == 0 {
		errCode := "transport_failure"
		level := svclog.LevelWarn
		if result.FailureKind == FailureClientCanceled {
			errCode = "client_canceled"
			level = svclog.LevelInfo
		} else if !sentToUpstream && stage != "" {
			errCode = stage // rewrite_model / apply_body / endpoint / new_request / apply_auth
		}
		a.DebugSink.Push(level, "proxy", fmt.Sprintf(
			"← error model=%s upstream=%s native=%s attempt=%d duration_ms=%d request_id=%s error=%s",
			modelTok, upTok, nativeTok, attemptNo, durMS, ridTok, errCode,
		))
		return
	}

	ttfb := "-"
	if result.Metrics.FirstByte {
		ttfb = strconv.FormatInt(result.Metrics.TTFT.Milliseconds(), 10)
	}
	level := svclog.LevelInfo
	if result.Status >= 400 || result.FailureKind == FailureResponseInterrupted || result.FailureKind == FailureStreamIdleTimeout {
		level = svclog.LevelWarn
	}
	ct := responseContentType
	if ct == "" {
		ct = "-"
	}
	if retryBodySkipped {
		// RetryStatus 未读取响应体：使用固定占位，不谎报字节数或 body=(empty)。
		msg := fmt.Sprintf(
			"← %d %s model=%s upstream=%s native=%s attempt=%d duration_ms=%d ttfb_ms=%s request_id=%s body=(not captured)",
			result.Status, ct, modelTok, upTok, nativeTok, attemptNo, durMS, ttfb, ridTok,
		)
		a.DebugSink.Push(level, "proxy", msg)
		return
	}
	msg := fmt.Sprintf(
		"← %d %s model=%s upstream=%s native=%s attempt=%d duration_ms=%d ttfb_ms=%s request_id=%s (%d bytes) body=%s",
		result.Status, ct, modelTok, upTok, nativeTok, attemptNo, durMS, ttfb, ridTok, result.Metrics.ResponseBytes,
		responseDebugBody(capBytes, result.Metrics.ResponseBytes, upstreamExtraSecrets(upstream)...),
	)
	a.DebugSink.Push(level, "proxy", msg)
}

const (
	stringClamp = 4000
	stringHead  = 2000
)

// debugLongTextKeys 与 Upstream longTextKeys 完全一致的 7 个顶层原始键（大小写敏感，不规范化）。
var debugLongTextKeys = map[string]bool{
	"messages":           true,
	"input":              true,
	"instructions":       true,
	"contents":           true,
	"system":             true,
	"system_instruction": true,
	"prompt":             true,
}

// plainSecretRe 处理非 JSON 纯文本/SSE 中覆盖 20 敏感键族（分隔符允许 -/_/.）的 key=value 或 key: value 形态赋值。
// 捕获组 1 为键名、组 2 为分隔符（含可选引号与空白），替换时保留组 1/2 只把值换为 ***。
var (
	bearerTokenRe = regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._~+/=-]+`)
	basicTokenRe  = regexp.MustCompile(`(?i)(basic\s+)[A-Za-z0-9+/=]+`)
	plainSecretRe = regexp.MustCompile(`(?i)(proxy[-_.]?authorization|authorization|x[-_.]?api[-_.]?key|api[-_.]?key|management[-_.]?key|gateway[-_.]?key|admin[-_.]?key|private[-_.]?key|x[-_.]?auth[-_.]?token|access[-_.]?token|refresh[-_.]?token|auth[-_.]?token|client[-_.]?secret|client[-_.]?credentials?|set[-_.]?cookie|cookie|token|secret|password|credentials?)("?\s*[:=]\s*"?)(bearer\s+[^\s"',}]+|basic\s+[^\s"',}]+|[^\s"',}]+)`)
)

func sanitizePlainSecretText(s string) string {
	// 先掩码裸 Bearer/Basic 凭据令牌本身（裸 token 保留 scheme 前缀为 Bearer ***）；
	// 再跑通用 key[:=]value：敏感键后的 Bearer/Basic 整体值一次匹配为单个 ***，输出 Authorization: *** 而无 *** *** 叠字。
	s = bearerTokenRe.ReplaceAllString(s, "${1}***")
	s = basicTokenRe.ReplaceAllString(s, "${1}***")
	return plainSecretRe.ReplaceAllString(s, "${1}${2}***")
}

func requestDebugBody(raw []byte, extraSecrets ...string) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "(empty)"
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return clampString(sanitizePlainSecretText(replaceKnownSecrets(string(trimmed), extraSecrets)))
	}
	var out any
	if m, ok := v.(map[string]any); ok {
		view := make(map[string]any, len(m))
		for k, val := range m {
			switch {
			case debugLongTextKeys[k]:
				view[k] = omittedNote(val)
			case k == "tools":
				view[k] = toolsNote(val)
			default:
				view[k] = debugRedactAndClamp(val, k)
			}
		}
		out = view
	} else {
		out = debugRedactAndClamp(v, "")
	}
	return replaceKnownSecrets(marshalDebug(out), extraSecrets)
}

func responseDebugBody(captured []byte, total int64, extraSecrets ...string) string {
	if len(captured) == 0 {
		return "(empty)"
	}
	var text string
	var v any
	if err := json.Unmarshal(captured, &v); err == nil {
		text = replaceKnownSecrets(marshalDebug(debugRedactAndClamp(v, "")), extraSecrets)
	} else {
		// 先按已知密钥字面值（含 JSON 转义形）替换，再跑通用赋值正则，最后截断；保留内部真实换行。
		text = clampString(sanitizePlainSecretText(replaceKnownSecrets(string(captured), extraSecrets)))
	}
	if int64(len(captured)) < total {
		text += fmt.Sprintf(" …(%d bytes total)", total)
	}
	return text
}

func debugRedactAndClamp(v any, key string) any {
	if svclog.IsSensitiveKey(key) {
		return "***"
	}
	switch t := v.(type) {
	case string:
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(t)), "data:image/") {
			return "[image data]"
		}
		return clampString(t)
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, child := range t {
			out[k] = debugRedactAndClamp(child, k)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, child := range t {
			out[i] = debugRedactAndClamp(child, "")
		}
		return out
	default:
		return v
	}
}

func omittedNote(v any) string {
	switch t := v.(type) {
	case []any:
		return fmt.Sprintf("(%d items omitted)", len(t))
	case string:
		return fmt.Sprintf("(%d chars omitted)", len([]rune(t)))
	default:
		return "(omitted)"
	}
}

func toolsNote(v any) any {
	items, ok := v.([]any)
	if !ok {
		return debugRedactAndClamp(v, "")
	}
	names := make([]string, 0, len(items))
	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		if name, ok := m["name"].(string); ok {
			names = append(names, name)
			continue
		}
		if fn, ok := m["function"].(map[string]any); ok {
			if name, ok := fn["name"].(string); ok {
				names = append(names, name)
			}
		}
	}
	return fmt.Sprintf("(%d tools: %s)", len(items), strings.Join(names, ", "))
}

func clampString(s string) string {
	r := []rune(s)
	if len(r) <= stringClamp {
		return s
	}
	return fmt.Sprintf("%s…(%d chars total)", string(r[:stringHead]), len(r))
}

func marshalDebug(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("(marshal failed: %v)", err)
	}
	return string(b)
}

func replaceKnownSecrets(s string, extra []string) string {
	secrets := make([]string, 0, len(extra))
	seen := make(map[string]bool, len(extra))
	for _, sec := range extra {
		sec = strings.TrimSpace(sec)
		// 过滤空值与 1~2 字符的极短值，避免把正文常见短片段误替换成 *** 刷屏。
		if len([]rune(sec)) < 3 || seen[sec] {
			continue
		}
		// 跳过常见布尔/空值字面量，避免误把 JSON true/false/null 等字面值全局替换损毁可读性。
		switch strings.ToLower(sec) {
		case "true", "false", "null", "none", "nil", "yes", "no":
			continue
		}
		seen[sec] = true
		secrets = append(secrets, sec)
	}
	// 长的密钥先替换，防止某个短密钥恰好是长密钥的子串而先切坏长密钥。
	sort.Slice(secrets, func(i, j int) bool {
		return len(secrets[i]) > len(secrets[j])
	})
	for _, sec := range secrets {
		s = strings.ReplaceAll(s, sec, "***")
		quoted := strconv.Quote(sec)
		if len(quoted) >= 2 {
			inner := quoted[1 : len(quoted)-1]
			if inner != sec {
				s = strings.ReplaceAll(s, inner, "***")
			}
		}
	}
	return s
}
