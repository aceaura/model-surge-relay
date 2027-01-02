package store_test

import (
	"context"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestUpstreamHeaderValuesRejectControlCharacters(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()

	for _, bad := range []string{"a\x00b", "x\x07y", "esc\x1b", "del\x7fz", "line\r\nbreak"} {
		in := testUpstreamInput("hdr-bad", domain.OpenAIChat)
		in.Headers = map[string]string{"X-Trace": bad}
		if _, err := st.CreateUpstream(ctx, in); err == nil || apperr.From(err).Code != apperr.InvalidRequest || apperr.From(err).Field != "headers" {
			t.Fatalf("header value %q must be rejected with invalid_request field=headers, got err=%v", bad, err)
		}
	}

	// Valid tab and visible ASCII accepted.
	in := testUpstreamInput("hdr-good", domain.OpenAIChat)
	in.Headers = map[string]string{"X-Trace": "trace-id-123\tpart"}
	u, err := st.CreateUpstream(ctx, in)
	if err != nil {
		t.Fatalf("valid header rejected: %v", err)
	}
	// Update with NUL rejected and existing value unchanged.
	in.Headers = map[string]string{"X-Trace": "bad\x00value"}
	if _, err := st.UpdateUpstream(ctx, u.ID, in); err == nil || apperr.From(err).Field != "headers" {
		t.Fatalf("update with NUL must return field=headers error, got %v", err)
	}
	got, err := st.GetUpstream(ctx, u.ID)
	if err != nil || got.Headers["X-Trace"] != "trace-id-123\tpart" {
		t.Fatalf("stored header modified by rejected update: %v err=%v", got.Headers, err)
	}
}
