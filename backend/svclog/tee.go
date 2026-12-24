package svclog

import (
	"context"
	"log/slog"
	"strings"
)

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
	var err error
	if h.next != nil {
		err = h.next.Handle(ctx, record)
	}
	if h.ring == nil {
		return err
	}
	entry := Entry{
		Time: record.Time, Level: record.Level.String(), Source: "server", Message: record.Message,
		Attrs: make(map[string]any),
	}
	metadata := &recordMetadata{source: "server"}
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
	h.ring.Append(entry)
	return err
}

func (h *teeHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	clone := &teeHandler{ring: h.ring, groups: append([]string(nil), h.groups...)}
	if h.next != nil {
		clone.next = h.next.WithAttrs(attrs)
	}
	clone.attrs = append([]heldAttr(nil), h.attrs...)
	for _, attr := range attrs {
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
		groups = append(groups, attr.Key)
		for _, child := range groupAttrs {
			applyAttr(destination, child, groups, metadata)
		}
		return
	}
	if attr.Key == "" {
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
	current := destination
	for _, group := range groups {
		nested, ok := current[group].(map[string]any)
		if !ok {
			nested = make(map[string]any)
			current[group] = nested
		}
		current = nested
	}
	current[attr.Key] = attr.Value.Any()
	if len(groups) > 0 && attr.Key == "duration_ms" {
		destination[attr.Key] = attr.Value.Any()
	}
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
	return path == "/healthz" || path == "/admin/logs/service"
}
