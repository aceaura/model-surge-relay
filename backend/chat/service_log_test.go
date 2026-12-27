package chat

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/svclog"
)

func withChatCapturedSlog(t *testing.T) *svclog.Ring {
	t.Helper()
	prev := slog.Default()
	ring := svclog.NewRing(100)
	slog.SetDefault(slog.New(svclog.Tee(slog.NewJSONHandler(&bytes.Buffer{}, nil), ring)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return ring
}

func TestChatTurnCompletedLogSortedAndQuoted(t *testing.T) {
	ring := withChatCapturedSlog(t)
	gw := &fakeGateway{status: 200, requestID: "request-1", response: []byte(`{"choices":[{"message":{"content":"answer"}}],"usage":{"prompt_tokens":12,"completion_tokens":4},"upstream_name":"upstream-a"}`)}
	service, _, _ := newUnitService(domain.OpenAIChat, gw)
	ctx := context.Background()
	session, err := service.CreateSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Send(ctx, session.ID, SendInput{DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Content: "hello"}); err != nil {
		t.Fatal(err)
	}
	entries, _, _ := ring.Since(0, 100)
	if len(entries) != 1 {
		t.Fatalf("ring len = %d, want 1", len(entries))
	}
	e := entries[0]
	if e.Source != "chat" || e.Level != "info" || !strings.HasPrefix(e.Message, "chat turn completed duration_ms=") {
		t.Fatalf("completed entry = %+v", e)
	}
	wantTail := " input_tokens=12 model=public-model output_tokens=4 protocol=chat_completions request_id=request-1 session_id=" + session.ID + " status=200 upstream=upstream-a"
	if !strings.HasSuffix(e.Message, wantTail) {
		t.Fatalf("completed message = %q\nwant suffix %q", e.Message, wantTail)
	}

	// Model name with whitespace must be quoted exactly once (no double quotes around already-quoted value).
	ring2 := withChatCapturedSlog(t)
	routes := &fakeRoutes{route: enabledRoute(domain.OpenAIChat)}
	routes.route.Downstream.Name = "公开 模型A"
	svc2 := newService(newMemoryRepo(), routes, &fakeGateway{status: 200, requestID: "req-2", response: []byte(`{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)})
	s2, err := svc2.CreateSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc2.Send(ctx, s2.ID, SendInput{DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Content: "hi"}); err != nil {
		t.Fatal(err)
	}
	es2, _, _ := ring2.Since(0, 100)
	if len(es2) != 1 || !strings.Contains(es2[0].Message, ` model="公开 模型A" `) || strings.Contains(es2[0].Message, `\"公开 模型A\"`) {
		t.Fatalf("quoted model format wrong: %#v", es2)
	}
}

func TestChatRouteAndCapabilityRejectLogs(t *testing.T) {
	t.Run("route rejected", func(t *testing.T) {
		ring := withChatCapturedSlog(t)
		service, _, routes := newUnitService(domain.OpenAIChat, &fakeGateway{})
		routes.err = apperr.New(apperr.NotFound, "missing\nline2")
		ctx := context.Background()
		session, err := service.CreateSession(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := service.Send(ctx, session.ID, SendInput{DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Content: "x"}); err == nil {
			t.Fatal("expected route error")
		}
		entries, _, _ := ring.Since(0, 100)
		if len(entries) != 1 || entries[0].Source != "chat" || entries[0].Level != "warn" {
			t.Fatalf("route reject entry = %#v", entries)
		}
		msg := entries[0].Message
		if !strings.HasPrefix(msg, "chat route rejected ") || strings.Contains(msg, "\n") ||
			strings.Contains(msg, " model=") || !strings.Contains(msg, " protocol=chat_completions session_id="+session.ID) || !strings.Contains(msg, "error=") {
			t.Fatalf("route reject message = %q", msg)
		}
	})

	t.Run("capability rejected", func(t *testing.T) {
		ring := withChatCapturedSlog(t)
		service, _, routes := newUnitService(domain.OpenAIChat, &fakeGateway{})
		// Non-vision route with an image attachment passes validateRoute (protocol matches) but fails capability check.
		noVision := chatTestUpstream("up-text", domain.OpenAIChat, domain.TriUnsupported)
		routes.route = routeWithUpstreams(noVision)
		ctx := context.Background()
		session, err := service.CreateSession(ctx)
		if err != nil {
			t.Fatal(err)
		}
		_, err = service.Send(ctx, session.ID, SendInput{
			DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Content: "看图", Attachments: []Attachment{testPNGAttachment(t)},
		})
		if err == nil {
			t.Fatal("expected capability error")
		}
		entries, _, _ := ring.Since(0, 100)
		if len(entries) != 1 || entries[0].Source != "chat" || entries[0].Level != "warn" ||
			!strings.HasPrefix(entries[0].Message, "chat capability rejected ") ||
			!strings.Contains(entries[0].Message, "model=public-model") || strings.Contains(entries[0].Message, "\n") {
			t.Fatalf("capability reject entry = %#v", entries)
		}
	})
}

func TestChatTurnFailedFourCausesNeverLeakUpstreamErrorText(t *testing.T) {
	cases := []struct {
		name   string
		gw     Gateway
		cause  string
		status int
		secret string
	}{
		{
			name: "gateway not configured", gw: nil, cause: "gateway_not_configured", status: 0,
		},
		{
			name: "gateway transport error", gw: &fakeGateway{err: errors.New("dial failed secret=top-secret-token\nstack")},
			cause: "upstream_gateway_error", status: 0, secret: "top-secret-token",
		},
		{
			name: "upstream non-2xx status", gw: &fakeGateway{status: 401, response: []byte(`{"error":"invalid key sk-upstream-raw-secret"}`)},
			cause: "upstream_status_401", status: 401, secret: "sk-upstream-raw-secret",
		},
		{
			name: "unparseable response", gw: &fakeGateway{status: 200, response: []byte(`not a chat json body secret-payload`)},
			cause: "unparseable_response", status: 200, secret: "secret-payload",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ring := withChatCapturedSlog(t)
			service, _, _ := newUnitService(domain.OpenAIChat, tc.gw)
			ctx := context.Background()
			session, err := service.CreateSession(ctx)
			if err != nil {
				t.Fatal(err)
			}
			msgs, err := service.Send(ctx, session.ID, SendInput{DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Content: "ping"})
			if err != nil {
				t.Fatalf("Send returned Go error instead of persisted error turn: %v", err)
			}
			if len(msgs) != 2 {
				t.Fatalf("expected user+error messages, got %d", len(msgs))
			}
			entries, _, _ := ring.Since(0, 100)
			if len(entries) != 1 {
				t.Fatalf("ring len = %d, want 1", len(entries))
			}
			e := entries[0]
			if e.Source != "chat" || e.Level != "warn" || !strings.HasPrefix(e.Message, "chat turn failed ") {
				t.Fatalf("failed entry = %+v", e)
			}
			if !strings.Contains(e.Message, " error="+tc.cause+" ") || !strings.Contains(e.Message, " status="+strconv.Itoa(tc.status)+" ") ||
				!strings.Contains(e.Message, "request_id=-") || !strings.HasSuffix(e.Message, "upstream=-") {
				t.Fatalf("failed message fields wrong: %q (want cause %s)", e.Message, tc.cause)
			}
			if strings.Contains(e.Message, "\n") || (tc.secret != "" && strings.Contains(e.Message, tc.secret)) {
				t.Fatalf("failed message leaked upstream detail/newline: %q", e.Message)
			}
		})
	}
}
