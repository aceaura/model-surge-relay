package svclog

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

const rawMessageAttrKey = "_svclog_raw"

type heldAttr struct {
	attr   slog.Attr
	groups []string
}

type teeHandler struct {
	next   slog.Handler
	ring   *Ring
	attrs  []heldAttr
	groups []string
}

// Tee forwards every record to next and appends a structured copy to ring.
// Health checks and service-log polling remain visible on next but are not fed
// back into the in-memory service log.
func Tee(next slog.Handler, ring *Ring) slog.Handler {
	return &teeHandler{next: next, ring: ring}
}

func (h *teeHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next == nil || h.next.Enabled(ctx, level)
}

func (h *teeHandler) Handle(ctx context.Context, record slog.Record) error {
	hasRaw := false
	recordAttrs := make([]slog.Attr, 0, record.NumAttrs())
	record.Attrs(func(a slog.Attr) bool {
		// raw 标记只在顶层 _svclog_raw 布尔 true 识别一次，Handle 预扫描是唯一 raw 状态来源。
		if a.Key == rawMessageAttrKey {
			v := a.Value.Resolve()
			if v.Kind() == slog.KindBool && v.Bool() {
				hasRaw = true
			}
			return true
		}
		recordAttrs = append(recordAttrs, a)
		return true
	})
	// 发往 next（生产 stdout）的属性与 ring 同源脱敏并剥净 _svclog_raw；record.Message 文本保持原样。
	nextAttrs := sanitizeSlogAttrs(recordAttrs, h.groups)
	clean := slog.NewRecord(record.Time, record.Level, record.Message, record.PC)
	clean.AddAttrs(nextAttrs...)
	outRecord := clean
	var err error
	if h.next != nil {
		err = h.next.Handle(ctx, outRecord)
	}
	if h.ring == nil {
		return err
	}
	entry := Entry{
		Time: record.Time, Level: normalizeSlogLevel(record.Level), Source: "server", Message: record.Message,
		Attrs: make(map[string]any),
	}
	metadata := &recordMetadata{source: "server", raw: hasRaw}
	for _, held := range h.attrs {
		applyAttr(entry.Attrs, held.attr, held.groups, metadata)
	}
	record.Attrs(func(attr slog.Attr) bool {
		applyAttr(entry.Attrs, attr, h.groups, metadata)
		return true
	})
	entry.Source = metadata.source
	if metadata.skip {
		return err
	}
	if len(entry.Attrs) == 0 {
		entry.Attrs = nil
	}
	if metadata.raw || len(entry.Attrs) == 0 {
		entry.Message = record.Message
	} else {
		entry.Message = formatAttrsMessage(record.Message, entry.Attrs)
	}
	h.ring.Append(entry)
	return err
}

// cleanRawMarkerAttr 递归剥离属性树中的 _svclog_raw 标记，避免 stdout 残留；返回 (attr, 是否保留, 是否有改动)。
func cleanRawMarkerAttr(a slog.Attr) (slog.Attr, bool, bool) {
	if a.Key == rawMessageAttrKey {
		return slog.Attr{}, false, true
	}
	v := a.Value.Resolve()
	if v.Kind() != slog.KindGroup {
		return a, true, false
	}
	children := v.Group()
	out := make([]slog.Attr, 0, len(children))
	changed := false
	for _, child := range children {
		cc, keep, ch := cleanRawMarkerAttr(child)
		if ch {
			changed = true
		}
		if keep {
			out = append(out, cc)
		}
	}
	if !changed {
		return a, true, false
	}
	if len(out) == 0 {
		return slog.Attr{}, false, true
	}
	args := make([]any, len(out))
	for i, item := range out {
		args[i] = item
	}
	return slog.Group(a.Key, args...), true, true
}

func (h *teeHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	clone := &teeHandler{ring: h.ring, groups: append([]string(nil), h.groups...)}
	kept := make([]slog.Attr, 0, len(attrs))
	for _, attr := range attrs {
		ca, keep, _ := cleanRawMarkerAttr(attr)
		if keep {
			kept = append(kept, ca)
		}
	}
	nextAttrs := sanitizeSlogAttrs(attrs, h.groups)
	if h.next != nil {
		if len(nextAttrs) > 0 {
			clone.next = h.next.WithAttrs(nextAttrs)
		} else {
			clone.next = h.next
		}
	}
	clone.attrs = append([]heldAttr(nil), h.attrs...)
	for _, attr := range kept {
		clone.attrs = append(clone.attrs, heldAttr{attr: attr, groups: append([]string(nil), h.groups...)})
	}
	return clone
}

func (h *teeHandler) WithGroup(name string) slog.Handler {
	clone := &teeHandler{next: h.next, ring: h.ring,
		attrs: append([]heldAttr(nil), h.attrs...), groups: append([]string(nil), h.groups...)}
	if h.next != nil {
		clone.next = h.next.WithGroup(name)
	}
	if name != "" {
		clone.groups = append(clone.groups, name)
	}
	return clone
}

type recordMetadata struct {
	source string
	skip   bool
	raw    bool
}

func applyAttr(destination map[string]any, attr slog.Attr, groups []string, metadata *recordMetadata) {
	attr.Value = attr.Value.Resolve()
	if attr.Value.Kind() == slog.KindGroup {
		groupAttrs := attr.Value.Group()
		if len(groupAttrs) == 0 {
			return
		}
		if attr.Key == "" {
			for _, child := range groupAttrs {
				applyAttr(destination, child, groups, metadata)
			}
			return
		}
		if IsSensitiveKey(attr.Key) {
			// 敏感父 group 整棵子树直接掩码为 ***。
			nested := groupTarget(destination, groups)
			nested[attr.Key] = "***"
			return
		}
		groups = append(groups, attr.Key)
		for _, child := range groupAttrs {
			applyAttr(destination, child, groups, metadata)
		}
		return
	}
	if attr.Key == "" || attr.Key == rawMessageAttrKey {
		// 标记属性本身永不进入 Attrs，也绝不在这里改动 metadata.raw。
		return
	}
	switch normalizedAttrKey(attr.Key) {
	case "component":
		if value, ok := attr.Value.Any().(string); ok && value != "" {
			metadata.source = value
		}
		return
	case "path", "requestpath", "urlpath", "http_path":
		if value, ok := attr.Value.Any().(string); ok && skippedPath(value) {
			metadata.skip = true
		}
	}
	current := groupTarget(destination, groups)
	val := attr.Value.Any()
	for _, group := range groups {
		if IsSensitiveKey(group) {
			val = "***"
			break
		}
	}
	current[attr.Key] = sanitizeAttrValue(attr.Key, val)
	if len(groups) > 0 && attr.Key == "duration_ms" {
		destination[attr.Key] = current[attr.Key]
	}
}

func groupTarget(destination map[string]any, groups []string) map[string]any {
	current := destination
	for _, group := range groups {
		nested, ok := current[group].(map[string]any)
		if !ok {
			nested = make(map[string]any)
			current[group] = nested
		}
		current = nested
	}
	return current
}

// sanitizeSlogAttrs 生成发往 next（stdout）的脱敏属性列表：与 ring 同源敏感键/组规则，
// 同时剥除任意层级的 _svclog_raw；保留非敏感标量原始类型与非敏感 group 层级。
func sanitizeSlogAttrs(attrs []slog.Attr, groups []string) []slog.Attr {
	out := make([]slog.Attr, 0, len(attrs))
	for _, a := range attrs {
		out = append(out, sanitizeSlogAttr(a, groups)...)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func sanitizeSlogAttr(a slog.Attr, groups []string) []slog.Attr {
	if a.Key == rawMessageAttrKey {
		return nil
	}
	v := a.Value.Resolve()
	// 键名本身或所属 WithGroup/group 路径命中敏感族：整体值掩码为 "***" 字符串，保留键名与位置。
	if a.Key != "" && (IsSensitiveKey(a.Key) || anySensitiveGroup(groups)) {
		return []slog.Attr{slog.String(a.Key, "***")}
	}
	if v.Kind() == slog.KindGroup {
		childGroups := groups
		if a.Key != "" {
			childGroups = append(append([]string(nil), groups...), a.Key)
		}
		children := sanitizeSlogAttrs(v.Group(), childGroups)
		if len(children) == 0 {
			return nil
		}
		if a.Key == "" {
			// 内联 group 扁平展开子属性。
			return children
		}
		return []slog.Attr{slog.Group(a.Key, slogAttrsToAny(children)...)}
	}
	if a.Key == "" {
		return []slog.Attr{{Key: a.Key, Value: a.Value}}
	}
	if v.Kind() == slog.KindAny {
		return []slog.Attr{slog.Any(a.Key, sanitizeAttrValue(a.Key, v.Any()))}
	}
	return []slog.Attr{{Key: a.Key, Value: a.Value}}
}

func anySensitiveGroup(groups []string) bool {
	for _, g := range groups {
		if IsSensitiveKey(g) {
			return true
		}
	}
	return false
}

func slogAttrsToAny(attrs []slog.Attr) []any {
	out := make([]any, len(attrs))
	for i, a := range attrs {
		out[i] = a
	}
	return out
}

func sanitizeAttrValue(key string, value any) any {
	if IsSensitiveKey(key) {
		return "***"
	}
	switch typed := value.(type) {
	case error:
		if typed == nil {
			return nil
		}
		return typed.Error()
	case map[string]any:
		out := make(map[string]any, len(typed))
		for k, child := range typed {
			out[k] = sanitizeAttrValue(k, child)
		}
		return out
	case map[string]string:
		out := make(map[string]string, len(typed))
		for k, child := range typed {
			if IsSensitiveKey(k) {
				out[k] = "***"
			} else {
				out[k] = child
			}
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, child := range typed {
			out[i] = sanitizeAttrValue("", child)
		}
		return out
	default:
		return value
	}
}

var (
	sensitiveKeyReplacer = strings.NewReplacer("-", "", "_", "", ".", "")
	sensitiveKeySet      = map[string]bool{
		"authorization": true, "proxyauthorization": true, "xapikey": true, "apikey": true,
		"gatewaykey": true, "adminkey": true, "managementkey": true, "accesstoken": true,
		"refreshtoken": true, "xauthtoken": true, "authtoken": true, "token": true,
		"secret": true, "clientsecret": true, "password": true, "credential": true,
		"credentials": true, "privatekey": true, "cookie": true, "setcookie": true,
	}
)

// IsSensitiveKey 判定键是否属于 20 个敏感键族：全小写并去 -/_/ 后匹配全串规范化值，
// 同时按 . 分段逐段规范化匹配（auth.token/http.api_key 命中；prompt_cache_key 与裸 key 不误伤）。
func IsSensitiveKey(key string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(key))
	if trimmed == "" {
		return false
	}
	if sensitiveKeySet[sensitiveKeyReplacer.Replace(trimmed)] {
		return true
	}
	if strings.ContainsRune(trimmed, '.') {
		for _, seg := range strings.Split(trimmed, ".") {
			if sensitiveKeySet[sensitiveKeyReplacer.Replace(seg)] {
				return true
			}
		}
	}
	return false
}

func normalizedAttrKey(key string) string {
	key = strings.ToLower(key)
	key = strings.ReplaceAll(key, "-", "_")
	if index := strings.LastIndex(key, "."); index >= 0 {
		key = key[index+1:]
	}
	return key
}

func skippedPath(path string) bool {
	if index := strings.IndexByte(path, '?'); index >= 0 {
		path = path[:index]
	}
	switch path {
	case "/healthz", "/livez", "/metrics", "/admin/logs/service":
		return true
	default:
		return false
	}
}

func formatAttrsMessage(base string, attrs map[string]any) string {
	topKeys := make(map[string]bool, len(attrs))
	for key := range attrs {
		topKeys[key] = true
	}
	flat := make(map[string]string)
	var walk func(prefix string, values map[string]any)
	walk = func(prefix string, values map[string]any) {
		for key, value := range values {
			full := key
			if prefix != "" {
				full = prefix + "." + key
			}
			if nested, ok := value.(map[string]any); ok {
				walk(full, nested)
				continue
			}
			if prefix != "" && key == "duration_ms" && topKeys["duration_ms"] {
				continue
			}
			flat[full] = formatAttrValue(value)
		}
	}
	walk("", attrs)
	keys := make([]string, 0, len(flat))
	for key := range flat {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	pairs := make([]string, 0, len(keys))
	for _, key := range keys {
		pairs = append(pairs, key+"="+flat[key])
	}
	if len(pairs) == 0 {
		return base
	}
	joined := strings.Join(pairs, " ")
	if base == "" {
		return joined
	}
	return base + " " + joined
}

func formatAttrValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return "-"
	case string:
		return quoteLogString(typed)
	case bool:
		return strconv.FormatBool(typed)
	default:
		return quoteLogString(fmt.Sprint(value))
	}
}

func quoteLogString(s string) string {
	s = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(s)
	if s == "" {
		return "-"
	}
	if strings.IndexFunc(s, unicode.IsSpace) >= 0 || strings.Contains(s, `"`) {
		return strconv.Quote(s)
	}
	return s
}
