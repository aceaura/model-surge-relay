package svclog

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
)

func TestTeeForwardsAndCapturesWithAttrsAndGroups(t *testing.T) {
	t.Parallel()
	var stdout bytes.Buffer
	ring := NewRing(10)
	logger := slog.New(Tee(slog.NewJSONHandler(&stdout, nil), ring))
	logger.With("component", "gateway", "request_id", "r1").WithGroup("http").With("path", "/v1/messages", "status", 200).
		Info("request completed", "duration_ms", 12)
	if output := stdout.String(); !strings.Contains(output, "request completed") || !strings.Contains(output, "request_id") ||
		!strings.Contains(output, `"http"`) || !strings.Contains(output, "duration_ms") {
		t.Fatalf("next handler output = %s", output)
	}
	entries, next, reset := ring.Since(0, 10)
	if reset || next != 1 || len(entries) != 1 {
		t.Fatalf("Since = %#v next=%d reset=%v", entries, next, reset)
	}
	entry := entries[0]
	if entry.Source != "gateway" || entry.Level != "INFO" || entry.Message != "request completed" {
		t.Fatalf("entry = %#v", entry)
	}
	if entry.Attrs["request_id"] != "r1" {
		t.Fatalf("entry attrs = %#v", entry.Attrs)
	}
	httpAttrs, ok := entry.Attrs["http"].(map[string]any)
	if !ok || httpAttrs["path"] != "/v1/messages" || httpAttrs["status"] != int64(200) || httpAttrs["duration_ms"] != int64(12) {
		t.Fatalf("group attrs = %#v", entry.Attrs)
	}
	if _, duplicate := entry.Attrs["component"]; duplicate {
		t.Fatal("component duplicated in attrs")
	}
}

func TestTeeSkippedPathsOnlyBypassRing(t *testing.T) {
	t.Parallel()
	var stdout bytes.Buffer
	ring := NewRing(10)
	logger := slog.New(Tee(slog.NewJSONHandler(&stdout, nil), ring))
	for _, path := range []string{"/healthz", "/admin/logs/service", "/admin/logs/service?since=10"} {
		logger.Info("http request", "path", path)
	}
	entries, _, _ := ring.Since(0, 10)
	if len(entries) != 0 {
		t.Fatalf("skipped paths entered ring: %#v", entries)
	}
	if count := strings.Count(stdout.String(), "http request"); count != 3 {
		t.Fatalf("next handler received %d records", count)
	}
	logger.Info("http request", "path", "/v1/models")
	entries, _, _ = ring.Since(0, 10)
	if len(entries) != 1 {
		t.Fatalf("normal path missing from ring: %#v", entries)
	}
}

func TestTeeConcurrentWrites(t *testing.T) {
	t.Parallel()
	var stdout bytes.Buffer
	ring := NewRing(100)
	logger := slog.New(Tee(slog.NewJSONHandler(&stdout, nil), ring))
	var wait sync.WaitGroup
	for worker := 0; worker < 10; worker++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for index := 0; index < 10; index++ {
				logger.Info("concurrent", "component", "test")
			}
		}()
	}
	wait.Wait()
	entries, next, reset := ring.Since(0, 100)
	if reset || next != 100 || len(entries) != 100 {
		t.Fatalf("entries=%d next=%d reset=%v", len(entries), next, reset)
	}
	if count := strings.Count(stdout.String(), "concurrent"); count != 100 {
		t.Fatalf("stdout records = %d", count)
	}
}

func TestTeeForwardsHandlerErrorAndStillCaptures(t *testing.T) {
	t.Parallel()
	ring := NewRing(1)
	handler := Tee(errorHandler{}, ring)
	if err := handler.Handle(context.Background(), slog.Record{Message: "failure"}); err == nil {
		t.Fatal("next handler error was not returned")
	}
	entries, _, _ := ring.Since(0, 1)
	if len(entries) != 1 || entries[0].Message != "failure" {
		t.Fatalf("entries = %#v", entries)
	}
}

type errorHandler struct{}

func (errorHandler) Enabled(context.Context, slog.Level) bool  { return true }
func (errorHandler) Handle(context.Context, slog.Record) error { return errTestHandler }
func (h errorHandler) WithAttrs([]slog.Attr) slog.Handler      { return h }
func (h errorHandler) WithGroup(string) slog.Handler           { return h }

var errTestHandler = &handlerError{}

type handlerError struct{}

func (*handlerError) Error() string { return "handler error" }
