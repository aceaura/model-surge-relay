package chat

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/domain"
)

func imageAttachment(mime string, raw []byte) Attachment {
	return Attachment{MIME: mime, Data: base64.StdEncoding.EncodeToString(raw)}
}

func validImageBytes(kind string) []byte {
	switch kind {
	case "image/png":
		return []byte("\x89PNG\r\n\x1a\n")
	case "image/jpeg":
		return []byte{0xff, 0xd8, 0xff, 0xe0}
	case "image/webp":
		return []byte("RIFF\x04\x00\x00\x00WEBP")
	case "gif87a":
		return []byte("GIF87a")
	default:
		return []byte("GIF89a")
	}
}

func TestAttachmentValidationAcceptsAllowedFormatsAndBoundaries(t *testing.T) {
	exactMax := make([]byte, maxChatAttachmentBytes)
	copy(exactMax, validImageBytes("image/png"))
	exactMaxAtt := imageAttachment("image/png", exactMax)

	validCases := []struct {
		name        string
		content     string
		attachments []Attachment
	}{
		{name: "png pure image", attachments: []Attachment{imageAttachment("image/png", validImageBytes("image/png"))}},
		{name: "jpeg pure image", attachments: []Attachment{imageAttachment("image/jpeg", validImageBytes("image/jpeg"))}},
		{name: "webp pure image", attachments: []Attachment{imageAttachment("image/webp", validImageBytes("image/webp"))}},
		{name: "gif87a pure image", attachments: []Attachment{imageAttachment("image/gif", validImageBytes("gif87a"))}},
		{name: "gif89a pure image", attachments: []Attachment{imageAttachment("image/gif", validImageBytes("gif"))}},
		{
			name:    "four images mixed with text including exact 4 MiB",
			content: "四张图",
			attachments: []Attachment{
				exactMaxAtt,
				imageAttachment("image/png", validImageBytes("image/png")),
				imageAttachment("image/png", validImageBytes("image/png")),
				imageAttachment("image/png", validImageBytes("image/png")),
			},
		},
	}

	for _, test := range validCases {
		t.Run(test.name, func(t *testing.T) {
			gateway := &fakeGateway{status: 200, response: []byte(`{"choices":[{"message":{"content":"ok"}}]}`)}
			service, _, routes := newUnitService(domain.OpenAIChat, gateway)
			routes.route = routeWithUpstreams(chatTestUpstream("u1", domain.OpenAIChat, domain.TriSupported))
			ctx := context.Background()
			session, err := service.CreateSession(ctx)
			if err != nil {
				t.Fatal(err)
			}
			turn, err := service.Send(ctx, session.ID, SendInput{
				DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Content: test.content, Attachments: test.attachments,
			})
			if err != nil || len(turn) != 2 || turn[1].Role != RoleAssistant {
				t.Fatalf("valid attachment rejected: turn=%+v err=%v", turn, err)
			}
			if len(turn[0].Attachments) != len(test.attachments) {
				t.Fatalf("persisted attachments = %d, want %d", len(turn[0].Attachments), len(test.attachments))
			}
			for i, att := range test.attachments {
				if turn[0].Attachments[i] != att {
					t.Fatalf("attachment %d mismatch", i)
				}
			}
			if turn[1].Attachments == nil || len(turn[1].Attachments) != 0 {
				t.Fatalf("assistant attachments = %#v, want non-nil empty", turn[1].Attachments)
			}
			stored, err := service.Messages(ctx, session.ID)
			if err != nil || len(stored) != 2 || len(stored[0].Attachments) != len(test.attachments) {
				t.Fatalf("reloaded messages = %+v, err=%v", stored, err)
			}
			if stored[0].Attachments == nil || stored[1].Attachments == nil {
				t.Fatal("reloaded messages have nil attachments slice")
			}
		})
	}
}

func TestAttachmentValidationRejectsInvalidInputsWithoutWrites(t *testing.T) {
	png := imageAttachment("image/png", validImageBytes("image/png"))
	overLimit := make([]byte, maxChatAttachmentBytes+1)
	copy(overLimit, validImageBytes("image/png"))

	cases := []struct {
		name        string
		content     string
		attachments []Attachment
		field       string
	}{
		{name: "both empty", content: "", field: "content"},
		{name: "whitespace text and no attachments", content: "  \n\t ", field: "content"},
		{
			name:    "five images",
			content: "ok",
			attachments: []Attachment{
				png, png, png, png, png,
			},
			field: "attachments",
		},
		{
			name:        "unsupported svg mime",
			attachments: []Attachment{{MIME: "image/svg+xml", Data: png.Data}},
			field:       "attachments",
		},
		{
			name:        "uppercase mime not in whitelist",
			attachments: []Attachment{{MIME: "IMAGE/PNG", Data: png.Data}},
			field:       "attachments",
		},
		{
			name:        "empty mime",
			attachments: []Attachment{{MIME: "", Data: png.Data}},
			field:       "attachments",
		},
		{
			name:        "data url prefix rejected",
			attachments: []Attachment{{MIME: "image/png", Data: "data:image/png;base64," + png.Data}},
			field:       "attachments",
		},
		{
			name:        "invalid base64 characters",
			attachments: []Attachment{{MIME: "image/png", Data: "!!!not-base64!!!"}},
			field:       "attachments",
		},
		{
			name:        "non canonical padding bits",
			attachments: []Attachment{{MIME: "image/png", Data: "Zh=="}},
			field:       "attachments",
		},
		{
			name:        "base64 with embedded newline",
			attachments: []Attachment{{MIME: "image/png", Data: png.Data[:4] + "\n" + png.Data[4:]}},
			field:       "attachments",
		},
		{
			name:        "empty data",
			attachments: []Attachment{{MIME: "image/png", Data: ""}},
			field:       "attachments",
		},
		{
			name:        "decoded size over 4 MiB",
			attachments: []Attachment{imageAttachment("image/png", overLimit)},
			field:       "attachments",
		},
		{
			name:        "png mime with jpeg magic",
			attachments: []Attachment{imageAttachment("image/png", validImageBytes("image/jpeg"))},
			field:       "attachments",
		},
		{
			name:        "jpeg mime with png magic",
			attachments: []Attachment{imageAttachment("image/jpeg", validImageBytes("image/png"))},
			field:       "attachments",
		},
		{
			name:        "gif mime with png magic",
			attachments: []Attachment{imageAttachment("image/gif", validImageBytes("image/png"))},
			field:       "attachments",
		},
		{
			name:        "webp with AVI fourcc",
			attachments: []Attachment{imageAttachment("image/webp", []byte("RIFF\x04\x00\x00\x00AVI "))},
			field:       "attachments",
		},
		{
			name:        "webp too short for magic",
			attachments: []Attachment{imageAttachment("image/webp", []byte("RIFF"))},
			field:       "attachments",
		},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			gateway := &fakeGateway{status: 200, response: []byte(`{"choices":[{"message":{"content":"ok"}}]}`)}
			service, repo, routes := newUnitService(domain.OpenAIChat, gateway)
			routes.route = routeWithUpstreams(chatTestUpstream("u1", domain.OpenAIChat, domain.TriSupported))
			ctx := context.Background()
			session, err := service.CreateSession(ctx)
			if err != nil {
				t.Fatal(err)
			}
			turn, err := service.Send(ctx, session.ID, SendInput{
				DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Content: test.content, Attachments: test.attachments,
			})
			if turn != nil || err == nil {
				t.Fatalf("invalid attachment accepted: turn=%+v err=%v", turn, err)
			}
			appErr := apperr.From(err)
			if appErr.Code != apperr.InvalidRequest || appErr.Field != test.field || apperr.Status(appErr.Code) != 400 {
				t.Fatalf("error = %+v, want invalid_request field=%s", appErr, test.field)
			}
			for _, att := range test.attachments {
				if len(att.Data) >= 16 && strings.Contains(appErr.Message, att.Data[:16]) {
					t.Fatalf("error message leaked attachment data: %q", appErr.Message)
				}
			}
			if gateway.calls != 0 || len(repo.messages[session.ID]) != 0 {
				t.Fatalf("invalid attachment reached gateway or wrote messages: calls=%d messages=%+v", gateway.calls, repo.messages[session.ID])
			}
		})
	}
}

func TestSendGatewayFailureWithAttachmentsKeepsUserAndWritesError(t *testing.T) {
	upload := chatTestUpstream("u-vision", domain.OpenAIChat, domain.TriSupported, "low")
	gateway := &fakeGateway{
		status: 502, requestID: "req-failed-image",
		response: []byte(`{"error":{"message":"vision upstream unavailable"}}`),
	}
	service, repo, routes := newUnitService(domain.OpenAIChat, gateway)
	routes.route = routeWithUpstreams(upload)
	ctx := context.Background()
	session, err := service.CreateSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	png := testPNGAttachment(t)
	turn, err := service.Send(ctx, session.ID, SendInput{
		DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Effort: "low",
		Content: "看图失败也要保留", Attachments: []Attachment{png},
	})
	if err != nil {
		t.Fatalf("gateway failure must return HTTP 200 style turn, got err=%v", err)
	}
	if len(turn) != 2 || turn[0].Role != RoleUser || turn[1].Role != RoleError {
		t.Fatalf("failure turn = %+v", turn)
	}
	if len(turn[0].Attachments) != 1 || turn[0].Attachments[0] != png {
		t.Fatalf("user attachments lost on failure: %+v", turn[0].Attachments)
	}
	if turn[1].Attachments == nil || len(turn[1].Attachments) != 0 {
		t.Fatalf("error attachments = %#v, want non-nil empty", turn[1].Attachments)
	}
	if turn[1].RequestID != "req-failed-image" || turn[1].Meta == nil || turn[1].Meta.Status != 502 {
		t.Fatalf("error metadata = %+v", turn[1])
	}
	if gateway.calls != 1 {
		t.Fatalf("gateway calls = %d, want 1", gateway.calls)
	}
	// Verify the upstream body actually carried the image block.
	var sent struct {
		Messages []map[string]json.RawMessage `json:"messages"`
	}
	if err := json.Unmarshal(gateway.body, &sent); err != nil || len(sent.Messages) != 1 {
		t.Fatalf("sent messages = %+v err=%v", sent.Messages, err)
	}
	var contentType byte
	var rawContent = sent.Messages[0]["content"]
	for i := 0; i < len(rawContent); i++ {
		if rawContent[i] != ' ' {
			contentType = rawContent[i]
			break
		}
	}
	if contentType != '[' {
		t.Fatalf("image message content is not an array: %s", rawContent)
	}

	stored, err := service.Messages(ctx, session.ID)
	if err != nil || len(stored) != 2 {
		t.Fatalf("stored messages = %+v err=%v", stored, err)
	}
	if stored[0].Attachments == nil || len(stored[0].Attachments) != 1 || stored[0].Attachments[0] != png {
		t.Fatalf("stored user attachments = %+v", stored[0].Attachments)
	}
	if stored[1].Attachments == nil || len(stored[1].Attachments) != 0 {
		t.Fatalf("stored error attachments = %#v", stored[1].Attachments)
	}
	if got := repo.sessions[session.ID].Title; got != "看图失败也要保留" {
		t.Fatalf("session title = %q", got)
	}
}

func TestSendRecordsEffectiveEffortAndAdjustedMetadata(t *testing.T) {
	gateway := &fakeGateway{
		status: 200, requestID: "req-effort-meta",
		response: []byte(`{"choices":[{"message":{"content":"done"}}],"upstream_name":"u-meta","effective_effort":"medium","effort_adjusted":true}`),
	}
	service, _, _ := newUnitService(domain.OpenAIChat, gateway)
	ctx := context.Background()
	session, err := service.CreateSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := service.Send(ctx, session.ID, SendInput{
		DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Content: "记录有效档",
	})
	if err != nil || len(turn) != 2 || turn[1].Meta == nil {
		t.Fatalf("turn = %+v err=%v", turn, err)
	}
	if turn[1].Meta.EffectiveEffort != "medium" || !turn[1].Meta.EffortAdjusted {
		t.Fatalf("metadata effective effort = %+v", turn[1].Meta)
	}
	stored, err := service.Messages(ctx, session.ID)
	if err != nil || len(stored) != 2 || stored[1].Meta == nil {
		t.Fatalf("stored = %+v err=%v", stored, err)
	}
	if stored[1].Meta.EffectiveEffort != "medium" || !stored[1].Meta.EffortAdjusted {
		t.Fatalf("persisted metadata effective effort = %+v", stored[1].Meta)
	}
	if stored[0].Attachments == nil || stored[1].Attachments == nil {
		t.Fatal("stored messages must have non-nil attachments")
	}

	// Non-2xx responses that carry effective_effort still record it on error meta.
	gateway.status = 400
	gateway.response = []byte(`{"error":{"message":"bad request"},"effective_effort":"low","effort_adjusted":false}`)
	turn, err = service.Send(ctx, session.ID, SendInput{Content: "失败也记录"})
	if err != nil || len(turn) != 2 || turn[1].Role != RoleError || turn[1].Meta == nil || turn[1].Meta.EffectiveEffort != "low" {
		t.Fatalf("error meta effective effort = %+v, err=%v", turn, err)
	}
}

func TestAutoTitleForImageOnlyAndImageWithText(t *testing.T) {
	gateway := &fakeGateway{status: 200, response: []byte(`{"choices":[{"message":{"content":"ok"}}]}`)}
	service, _, _ := newUnitService(domain.OpenAIChat, gateway)
	service.routes = &fakeRoutes{route: routeWithUpstreams(chatTestUpstream("u1", domain.OpenAIChat, domain.TriSupported))}
	ctx := context.Background()

	pureImage, err := service.CreateSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	png := testPNGAttachment(t)
	turn, err := service.Send(ctx, pureImage.ID, SendInput{
		DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Attachments: []Attachment{png},
	})
	if err != nil || len(turn) != 2 || turn[0].Content != "" || turn[0].Role != RoleUser {
		t.Fatalf("pure image turn = %+v err=%v", turn, err)
	}
	if got := repoTitle(t, service, pureImage.ID); got != "图片对话" {
		t.Fatalf("pure image title = %q, want 图片对话", got)
	}

	longText := strings.Repeat("图", 25) + "abc"
	withText, err := service.CreateSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Send(ctx, withText.ID, SendInput{
		DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Content: longText, Attachments: []Attachment{png},
	}); err != nil {
		t.Fatal(err)
	}
	if got := repoTitle(t, service, withText.ID); got != strings.Repeat("图", 24) {
		t.Fatalf("image+text title = %q, want 24 runes of text", got)
	}
}

func repoTitle(t *testing.T, service *Service, id string) string {
	t.Helper()
	session, err := service.repo.getSession(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return session.Title
}

type stubScanner struct {
	scan func(dest ...any) error
}

func (s stubScanner) Scan(dest ...any) error { return s.scan(dest...) }

func TestScanMessageAttachmentsNormalization(t *testing.T) {
	baseTime := time.Now()
	for _, test := range []struct {
		name    string
		raw     []byte
		wantLen int
	}{
		{name: "empty bytes", raw: nil, wantLen: 0},
		{name: "json null", raw: []byte("null"), wantLen: 0},
		{name: "empty array", raw: []byte("[]"), wantLen: 0},
		{name: "one item", raw: []byte(`[{"mime":"image/png","data":"aGVsbG8="}]`), wantLen: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			row := stubScanner{scan: func(dest ...any) error {
				*(dest[0].(*int64)) = 7
				*(dest[1].(*string)) = "session-1"
				*(dest[2].(*string)) = "user"
				*(dest[3].(*string)) = "content"
				*(dest[4].(**string)) = nil
				*(dest[5].(*[]byte)) = nil
				*(dest[6].(*[]byte)) = test.raw
				*(dest[7].(*time.Time)) = baseTime
				return nil
			}}
			message, err := scanMessage(row)
			if err != nil {
				t.Fatal(err)
			}
			if message.Attachments == nil || len(message.Attachments) != test.wantLen {
				t.Fatalf("attachments = %#v, want non-nil len %d", message.Attachments, test.wantLen)
			}
			encoded, err := json.Marshal(message)
			if err != nil || !strings.Contains(string(encoded), `"attachments":`) || strings.Contains(string(encoded), `"attachments":null`) {
				t.Fatalf("message JSON attachments must never be null: %s err=%v", encoded, err)
			}
		})
	}

	badRow := stubScanner{scan: func(dest ...any) error {
		*(dest[0].(*int64)) = 8
		*(dest[1].(*string)) = "session-1"
		*(dest[2].(*string)) = "user"
		*(dest[3].(*string)) = "content"
		*(dest[4].(**string)) = nil
		*(dest[5].(*[]byte)) = nil
		*(dest[6].(*[]byte)) = []byte("{not-json")
		*(dest[7].(*time.Time)) = baseTime
		return nil
	}}
	if _, err := scanMessage(badRow); err == nil {
		t.Fatal("corrupt attachments JSONB must fail scan")
	}
}
