package reqlog

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/svclog"
)

func TestReqlogWarnsCarryMiscComponentAndErrorNotBracketed(t *testing.T) {
	ring := svclog.NewRing(50)
	logger := slog.New(svclog.Tee(slog.NewJSONHandler(&bytes.Buffer{}, nil), ring))
	w := newWriter(nil, logger, WriterOptions{})
	w.flush(context.Background(), []RequestLog{{RequestID: "req-1"}, {RequestID: "req-2"}})

	entries, _, _ := ring.Since(0, 50)
	if len(entries) != 1 {
		t.Fatalf("ring len = %d, want 1", len(entries))
	}
	e := entries[0]
	if e.Source != "misc" || e.Level != "warn" || !strings.HasPrefix(e.Message, "request log batch failed ") {
		t.Fatalf("entry = %+v", e)
	}
	if strings.Contains(e.Message, "[map[") || !strings.Contains(e.Message, "error=") || !strings.Contains(e.Message, "requests=2") {
		t.Fatalf("message formatting wrong: %q", e.Message)
	}
}
