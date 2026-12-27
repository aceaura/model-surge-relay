package store

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/svclog"
	"github.com/jackc/pgx/v5"
)

func TestCircuitBreakerTransitionLogsThrottledAndSanitized(t *testing.T) {
	prev := slog.Default()
	var stdout bytes.Buffer
	ring := svclog.NewRing(50)
	slog.SetDefault(slog.New(svclog.Tee(slog.NewJSONHandler(&stdout, nil), ring)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	s := &Store{}
	// Benign errors and nil never open circuit or log.
	s.NotePGFailure(nil)
	s.NotePGFailure(pgx.ErrNoRows)
	s.NotePGFailure(context.Canceled)
	if entries, _, _ := ring.Since(0, 50); len(entries) != 0 {
		t.Fatalf("benign errors produced logs: %d", len(entries))
	}

	s.NotePGFailure(errors.New("conn reset\nby peer"))
	s.NotePGFailure(errors.New("second failure inside window"))
	entries, _, _ := ring.Since(0, 50)
	if len(entries) != 1 {
		t.Fatalf("expected 1 throttled open log, got %d", len(entries))
	}
	e0 := entries[0]
	wantMsg := "pg circuit open; using local snapshots cooldown_ms=" + strings.TrimSpace(strings.Split(strings.Split(e0.Message, "cooldown_ms=")[1], " ")[0]) + " error=\"conn reset by peer\""
	if e0.Level != "warn" || e0.Source != "misc" || e0.Message != wantMsg {
		t.Fatalf("open log = (%s, %s, %q), want msg %q", e0.Level, e0.Source, e0.Message, wantMsg)
	}

	s.NotePGSuccess()
	s.NotePGSuccess()
	entries, _, _ = ring.Since(0, 50)
	if len(entries) != 2 {
		t.Fatalf("expected 1 recovery log, got %d total", len(entries))
	}
	e1 := entries[1]
	if e1.Level != "info" || e1.Source != "misc" || e1.Message != "pg circuit closed; primary store recovered" {
		t.Fatalf("close log = %+v", e1)
	}

	// Reopen after recovery works (CAS reset).
	s.NotePGFailure(errors.New("second outage"))
	if entries, _, _ = ring.Since(0, 50); len(entries) != 3 {
		t.Fatalf("reopen after recovery missing: %d", len(entries))
	}
	if strings.Contains(stdout.String(), "\n") && strings.Contains(strings.Split(stdout.String(), "\n")[0], "conn reset\\nby peer") {
		t.Fatalf("raw newline leaked into JSON line: %s", stdout.String())
	}
}

func TestPGLogErrorTrimsNewlinesAndLimitsRunes(t *testing.T) {
	if pgLogError(nil) != "" {
		t.Fatal("nil error must map to empty string")
	}
	long := strings.Repeat("错", 250)
	got := pgLogError(errors.New("line1\r\nline2\n" + long))
	if strings.ContainsAny(got, "\r\n") || len([]rune(got)) != 200 {
		t.Fatalf("pgLogError runes = %d, got %q", len([]rune(got)), got)
	}
}
