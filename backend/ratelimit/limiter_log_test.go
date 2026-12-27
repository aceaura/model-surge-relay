package ratelimit

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/svclog"
)

func TestNoteRedisResultCASAndNilBackendGuard(t *testing.T) {
	prev := slog.Default()
	var stdout bytes.Buffer
	ring := svclog.NewRing(50)
	slog.SetDefault(slog.New(svclog.Tee(slog.NewJSONHandler(&stdout, nil), ring)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	l := New(nonRedisBackend{})
	for i := 0; i < 4; i++ {
		l.noteRedisResult(false)
	}
	entries, _, _ := ring.Since(0, 50)
	if len(entries) != 1 || entries[0].Level != "warn" || entries[0].Source != "misc" ||
		entries[0].Message != "redis rate limit unavailable; falling back to local rpm" {
		t.Fatalf("fallback entries = %#v", entries)
	}

	l.noteRedisResult(true)
	l.noteRedisResult(true)
	entries, _, _ = ring.Since(0, 50)
	if len(entries) != 2 || entries[1].Level != "info" || entries[1].Source != "misc" ||
		entries[1].Message != "redis rate limit recovered; using redis rpm" {
		t.Fatalf("recovery entries = %#v", entries)
	}

	// Local-only limiter (nil backend) never logs Redis outage even if noteRedisResult is called.
	lNil := New(nil)
	lNil.noteRedisResult(false)
	lNil.noteRedisResult(false)
	if entries, _, _ = ring.Since(0, 50); len(entries) != 2 {
		t.Fatalf("nil backend emitted logs: %d total", len(entries))
	}
	if strings.Contains(stdout.String(), "_svclog_raw") {
		t.Fatalf("stdout leaked raw marker: %s", stdout.String())
	}
}

func TestAcquireRedisOutageFallsBackLocallyAndLogsOnce(t *testing.T) {
	prev := slog.Default()
	ring := svclog.NewRing(50)
	slog.SetDefault(slog.New(svclog.Tee(slog.NewTextHandler(&bytes.Buffer{}, nil), ring)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	l := New(nonRedisBackend{})
	ctx := context.Background()
	release, allowed, _, remaining := l.Acquire(ctx, "ds-rpm-fallback", 2, 0)
	if release == nil || !allowed || remaining != 1 {
		t.Fatalf("first Acquire = allowed=%v remaining=%d", allowed, remaining)
	}
	release2, allowed2, _, _ := l.Acquire(ctx, "ds-rpm-fallback", 2, 0)
	if !allowed2 {
		t.Fatal("second local fallback Acquire should be allowed")
	}
	release()
	release2()
	entries, _, _ := ring.Since(0, 50)
	if len(entries) != 1 || entries[0].Source != "misc" || entries[0].Level != "warn" ||
		entries[0].Message != "redis rate limit unavailable; falling back to local rpm" {
		t.Fatalf("Acquire wiring logs = %#v", entries)
	}
}
