package chat

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/domain"
)

type fakeGateway struct {
	mu        sync.Mutex
	status    int
	response  []byte
	requestID string
	err       error
	protocol  domain.Protocol
	body      []byte
	calls     int
}

func (g *fakeGateway) ServeChat(_ context.Context, protocol domain.Protocol, body []byte) (int, []byte, string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.protocol = protocol
	g.body = append([]byte(nil), body...)
	g.calls++
	return g.status, g.response, g.requestID, g.err
}

type fakeRoutes struct {
	route domain.Route
	err   error
	id    string
}

func (r *fakeRoutes) RouteByID(_ context.Context, id string) (domain.Route, error) {
	r.id = id
	if r.err != nil {
		return domain.Route{}, r.err
	}
	return r.route, nil
}

func enabledRoute(protocols ...domain.Protocol) domain.Route {
	route := domain.Route{
		Downstream: domain.Downstream{ID: "downstream-1", Name: "public-model", Enabled: true, PolicyID: "policy-1"},
		Policy:     domain.RoutePolicy{Policy: domain.Policy{ID: "policy-1", Enabled: true}},
	}
	for index, proto := range protocols {
		route.Policy.Upstreams = append(route.Policy.Upstreams, domain.RouteUpstream{
			Upstream: domain.Upstream{ID: "upstream-1", Name: "upstream-a", Protocol: proto, Enabled: true}, Enabled: true, Position: index,
		})
	}
	return route
}

type memoryRepo struct {
	sessions map[string]Session
	messages map[string][]Message
	nextID   int64
}

func newMemoryRepo() *memoryRepo {
	return &memoryRepo{sessions: make(map[string]Session), messages: make(map[string][]Message)}
}

func (r *memoryRepo) listSessions(context.Context) ([]Session, error) {
	out := make([]Session, 0, len(r.sessions))
	for _, session := range r.sessions {
		out = append(out, session)
	}
	return out, nil
}

func (r *memoryRepo) createSession(_ context.Context, session Session) (Session, error) {
	now := time.Now().UTC()
	session.CreatedAt, session.UpdatedAt = now, now
	r.sessions[session.ID] = session
	return session, nil
}

func (r *memoryRepo) renameSession(_ context.Context, id, title string) error {
	session, ok := r.sessions[id]
	if !ok {
		return apperr.New(apperr.NotFound, "chat session not found")
	}
	session.Title = title
	r.sessions[id] = session
	return nil
}

func (r *memoryRepo) deleteSession(_ context.Context, id string) error {
	if _, ok := r.sessions[id]; !ok {
		return apperr.New(apperr.NotFound, "chat session not found")
	}
	delete(r.sessions, id)
	delete(r.messages, id)
	return nil
}

func (r *memoryRepo) getSession(_ context.Context, id string) (Session, error) {
	session, ok := r.sessions[id]
	if !ok {
		return Session{}, apperr.New(apperr.NotFound, "chat session not found")
	}
	return session, nil
}

func (r *memoryRepo) setRoute(_ context.Context, id, downstreamID string, proto domain.Protocol) error {
	session, ok := r.sessions[id]
	if !ok {
		return apperr.New(apperr.NotFound, "chat session not found")
	}
	session.DownstreamID = downstreamID
	session.Protocol = proto
	r.sessions[id] = session
	return nil
}

func (r *memoryRepo) listMessages(_ context.Context, sessionID string) ([]Message, error) {
	stored := r.messages[sessionID]
	out := make([]Message, len(stored))
	copy(out, stored)
	for i := range out {
		out[i].Attachments = normalizeAttachments(out[i].Attachments)
	}
	return out, nil
}

func (r *memoryRepo) appendMessage(_ context.Context, message Message, autoTitle string) (Message, error) {
	session, ok := r.sessions[message.SessionID]
	if !ok {
		return Message{}, apperr.New(apperr.NotFound, "chat session not found")
	}
	r.nextID++
	message.ID = r.nextID
	if message.Role != RoleUser {
		message.Attachments = []Attachment{}
	} else {
		message.Attachments = normalizeAttachments(message.Attachments)
	}
	if message.CreatedAt.IsZero() {
		message.CreatedAt = time.Now().UTC()
	}
	r.messages[message.SessionID] = append(r.messages[message.SessionID], message)
	if autoTitle != "" && session.Title == DefaultTitle {
		session.Title = autoTitle
	}
	session.UpdatedAt = message.CreatedAt
	r.sessions[session.ID] = session
	return message, nil
}

func (r *memoryRepo) clearMessages(_ context.Context, sessionID string) error {
	if _, ok := r.sessions[sessionID]; !ok {
		return apperr.New(apperr.NotFound, "chat session not found")
	}
	r.messages[sessionID] = nil
	return nil
}

func newUnitService(protocol domain.Protocol, gateway Gateway) (*Service, *memoryRepo, *fakeRoutes) {
	repo := newMemoryRepo()
	routes := &fakeRoutes{route: enabledRoute(domain.Protocols()...)}
	return newService(repo, routes, gateway), repo, routes
}

func chatTestUpstream(id string, proto domain.Protocol, vision domain.TriState, effortNames ...string) domain.Upstream {
	format := "openai_chat"
	switch proto {
	case domain.OpenAIResponses:
		format = "openai_responses"
	case domain.Anthropic:
		format = "anthropic_effort"
	}
	efforts := make([]domain.EffortEntry, 0, len(effortNames))
	for _, name := range effortNames {
		efforts = append(efforts, domain.EffortEntry{Name: name, Value: name})
	}
	return domain.Upstream{
		ID: id, Name: id, Protocol: proto, Enabled: true,
		EffortFormat: format, Efforts: efforts,
		Capabilities: domain.Capabilities{
			Vision: vision,
			Reasoning: domain.ReasoningCapabilities{
				Support: domain.TriSupported,
			},
		},
	}
}

func routeWithUpstreams(upstreams ...domain.Upstream) domain.Route {
	route := domain.Route{
		Downstream: domain.Downstream{ID: "downstream-1", Name: "public-model", Enabled: true, PolicyID: "policy-1"},
		Policy:     domain.RoutePolicy{Policy: domain.Policy{ID: "policy-1", Enabled: true}},
	}
	for index, upstream := range upstreams {
		route.Policy.Upstreams = append(route.Policy.Upstreams, domain.RouteUpstream{
			Upstream: upstream, Enabled: true, Position: index,
		})
	}
	return route
}

func testPNGAttachment(t *testing.T) Attachment {
	t.Helper()
	raw := append([]byte("\x89PNG\r\n\x1a\n"), []byte("tiny-png-payload")...)
	return Attachment{MIME: "image/png", Data: base64.StdEncoding.EncodeToString(raw)}
}

func TestSendPlanPrecheckAllowsHeterogeneousMembersWithoutIntersection(t *testing.T) {
	// Member A has only low and vision=unsupported; member B has only high,
	// vision=supported, and EffortEnabled=false (conversion off still maps an
	// explicit extension level). Neither shares the other's effort name.
	a := chatTestUpstream("upstream-a", domain.OpenAIChat, domain.TriUnsupported, "low")
	b := chatTestUpstream("upstream-b", domain.OpenAIChat, domain.TriSupported, "high")
	b.EffortEnabled = false
	routes := &fakeRoutes{route: routeWithUpstreams(a, b)}
	gateway := &fakeGateway{status: 200, response: []byte(`{"choices":[{"message":{"content":"ok"}}]}`)}
	service, repo, _ := newUnitService(domain.OpenAIChat, gateway)
	service.routes = routes
	ctx := context.Background()
	session, err := service.CreateSession(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// Effort "high" is only supported by B: precheck must succeed without a
	// whole-group common effort intersection.
	turn, err := service.Send(ctx, session.ID, SendInput{
		DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Effort: "high", Content: "use high",
	})
	if err != nil || len(turn) != 2 || turn[1].Role != RoleAssistant {
		t.Fatalf("heterogeneous effort send failed: turn=%+v err=%v", turn, err)
	}
	if gateway.calls != 1 {
		t.Fatalf("gateway calls = %d, want 1", gateway.calls)
	}
	var sent map[string]any
	if err := json.Unmarshal(gateway.body, &sent); err != nil || sent["reasoning_name"] != "high" {
		t.Fatalf("sent body reasoning_name = %v, err=%v", sent["reasoning_name"], err)
	}

	// Image with no effort only fits B (vision=supported); conversion toggle is
	// irrelevant when no effort is selected.
	imageSession, err := service.CreateSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	turn, err = service.Send(ctx, imageSession.ID, SendInput{
		DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Attachments: []Attachment{testPNGAttachment(t)},
	})
	if err != nil || len(turn) != 2 || turn[1].Role != RoleAssistant {
		t.Fatalf("image-only send to vision subset failed: turn=%+v err=%v", turn, err)
	}
	if turn[0].Attachments == nil || len(turn[0].Attachments) != 1 || turn[1].Attachments == nil || len(turn[1].Attachments) != 0 {
		t.Fatalf("turn attachments = user:%+v assistant:%+v", turn[0].Attachments, turn[1].Attachments)
	}
	if got := repo.sessions[imageSession.ID].Title; got != "图片对话" {
		t.Fatalf("pure image title = %q, want 图片对话", got)
	}

	// Automatic effort (empty) must omit reasoning_name from the wire body.
	var autoBody map[string]any
	if err := json.Unmarshal(gateway.body, &autoBody); err != nil {
		t.Fatal(err)
	}
	if _, exists := autoBody["reasoning_name"]; exists {
		t.Fatalf("automatic effort sent reasoning_name: %v", autoBody["reasoning_name"])
	}
}

func TestSendPlanPrecheckEmptySendsNothingAndWritesNothing(t *testing.T) {
	a := chatTestUpstream("upstream-a", domain.OpenAIChat, domain.TriUnsupported, "low")
	b := chatTestUpstream("upstream-b", domain.OpenAIChat, domain.TriUnknown, "high")
	route := routeWithUpstreams(a, b)
	// Disabled binding, disabled upstream and protocol-mismatched upstreams do
	// not count toward S_cap even though their declared vision is supported.
	disabledBinding := chatTestUpstream("upstream-disabled-binding", domain.OpenAIChat, domain.TriSupported)
	disabledUpstream := chatTestUpstream("upstream-disabled", domain.OpenAIChat, domain.TriSupported)
	disabledUpstream.Enabled = false
	otherProto := chatTestUpstream("upstream-other-proto", domain.Anthropic, domain.TriSupported)
	route.Policy.Upstreams = append(route.Policy.Upstreams,
		domain.RouteUpstream{Upstream: disabledBinding, Enabled: false, Position: 2},
		domain.RouteUpstream{Upstream: disabledUpstream, Enabled: true, Position: 3},
		domain.RouteUpstream{Upstream: otherProto, Enabled: true, Position: 4},
	)

	gateway := &fakeGateway{status: 200, response: []byte(`{"choices":[{"message":{"content":"should not run"}}]}`)}
	service, repo, _ := newUnitService(domain.OpenAIChat, gateway)
	routes := &fakeRoutes{route: route}
	service.routes = routes
	ctx := context.Background()
	session, err := service.CreateSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	png := testPNGAttachment(t)

	for _, test := range []struct {
		name  string
		input SendInput
		field string
	}{
		{
			name:  "image with no vision supported member",
			input: SendInput{DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Content: "看图", Attachments: []Attachment{png}},
			field: "content",
		},
		{
			name:  "image plus unsupported effort prefers content field",
			input: SendInput{DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Effort: "medium", Content: "", Attachments: []Attachment{png}},
			field: "content",
		},
		{
			name:  "unsupported effort without images uses effort field",
			input: SendInput{DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Effort: "medium", Content: "纯文本"},
			field: "effort",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			beforeMessages := len(repo.messages[session.ID])
			turn, err := service.Send(ctx, session.ID, test.input)
			if turn != nil {
				t.Fatalf("precheck failure returned turn = %+v", turn)
			}
			appErr := apperr.From(err)
			if appErr.Code != apperr.CapabilityUnsupported || appErr.Field != test.field || appErr.Retryable || apperr.Status(appErr.Code) != 400 {
				t.Fatalf("precheck error = %+v, want 400 capability_unsupported field=%s retryable=false", appErr, test.field)
			}
			if gateway.calls != 0 {
				t.Fatalf("gateway called %d times during failed precheck", gateway.calls)
			}
			if len(repo.messages[session.ID]) != beforeMessages || len(repo.messages[session.ID]) != 0 {
				t.Fatalf("precheck failure persisted messages: %+v", repo.messages[session.ID])
			}
			stored := repo.sessions[session.ID]
			if stored.Title != DefaultTitle || stored.DownstreamID != "" || stored.Protocol != "" {
				t.Fatalf("precheck failure mutated session: %+v", stored)
			}
		})
	}
}

func TestSendSavesUserFirstAndBuildsFullHistory(t *testing.T) {
	gateway := &fakeGateway{status: 200, requestID: "request-1", response: []byte(`{"choices":[{"message":{"content":"answer"}}],"usage":{"prompt_tokens":12,"completion_tokens":4,"prompt_tokens_details":{"cached_tokens":2}},"upstream_name":"upstream-a"}`)}
	service, repo, _ := newUnitService(domain.OpenAIChat, gateway)
	ctx := context.Background()
	session, err := service.CreateSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	firstInput := strings.Repeat("界", 25)
	turn, err := service.Send(ctx, session.ID, SendInput{DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Content: firstInput})
	if err != nil {
		t.Fatal(err)
	}
	if len(turn) != 2 || turn[0].Role != RoleUser || turn[1].Role != RoleAssistant {
		t.Fatalf("unexpected turn: %+v", turn)
	}
	if turn[1].RequestID != "request-1" || turn[1].Content != "answer" || turn[1].Meta == nil {
		t.Fatalf("assistant = %+v", turn[1])
	}
	meta := *turn[1].Meta
	if meta.UpstreamName != "upstream-a" || meta.Status != 200 || meta.InputTokens != 12 || meta.OutputTokens != 4 || meta.CacheReadTokens != 2 {
		t.Fatalf("metadata = %+v", meta)
	}
	if got := repo.sessions[session.ID].Title; got != strings.Repeat("界", 24) {
		t.Fatalf("auto title = %q (%d runes)", got, len([]rune(got)))
	}

	gateway.response = []byte(`{"choices":[{"message":{"content":"second answer"}}]}`)
	if _, err := service.Send(ctx, session.ID, SendInput{DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Content: "second question"}); err != nil {
		t.Fatal(err)
	}
	var body struct {
		Stream   bool          `json:"stream"`
		Messages []wireMessage `json:"messages"`
	}
	if err := json.Unmarshal(gateway.body, &body); err != nil {
		t.Fatal(err)
	}
	want := []wireMessage{{Role: "user", Content: firstInput}, {Role: "assistant", Content: "answer"}, {Role: "user", Content: "second question"}}
	if body.Stream || len(body.Messages) != len(want) {
		t.Fatalf("request body = %+v", body)
	}
	for index := range want {
		if body.Messages[index] != want[index] {
			t.Fatalf("message %d = %+v, want %+v", index, body.Messages[index], want[index])
		}
	}
}

func TestSendUpdatesAndReusesSelectedRoute(t *testing.T) {
	gateway := &fakeGateway{status: 200, response: []byte(`{"choices":[{"message":{"content":"chat answer"}}]}`)}
	service, repo, routes := newUnitService(domain.OpenAIChat, gateway)
	upstreams := []domain.Upstream{
		chatTestUpstream("u-chat", domain.OpenAIChat, domain.TriUnknown, "low"),
		chatTestUpstream("u-anthropic", domain.Anthropic, domain.TriUnknown, "low"),
	}
	routes.route = routeWithUpstreams(upstreams...)
	ctx := context.Background()
	session, err := service.CreateSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Send(ctx, session.ID, SendInput{DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Effort: "low", Content: "first"}); err != nil {
		t.Fatal(err)
	}
	gateway.response = []byte(`{"content":[{"type":"text","text":"anthropic answer"}]}`)
	if _, err := service.Send(ctx, session.ID, SendInput{DownstreamID: "downstream-1", Protocol: domain.Anthropic, Effort: "low", Content: "second"}); err != nil {
		t.Fatal(err)
	}
	if gateway.protocol != domain.Anthropic || routes.id != "downstream-1" {
		t.Fatalf("selected route = %s %s", routes.id, gateway.protocol)
	}
	stored := repo.sessions[session.ID]
	if stored.DownstreamID != "downstream-1" || stored.Protocol != domain.Anthropic {
		t.Fatalf("stored route = %+v", stored)
	}
	gateway.response = []byte(`{"content":[{"type":"text","text":"reused answer"}]}`)
	if _, err := service.Send(ctx, session.ID, SendInput{Effort: "low", Content: "third"}); err != nil {
		t.Fatal(err)
	}
	if gateway.protocol != domain.Anthropic {
		t.Fatalf("reused protocol = %s", gateway.protocol)
	}
	var body map[string]any
	if err := json.Unmarshal(gateway.body, &body); err != nil || body["reasoning_name"] != "low" {
		t.Fatalf("effort request body = %v, err=%v", body, err)
	}
}

func TestSendPersistsGatewayAndParseFailures(t *testing.T) {
	gateway := &fakeGateway{status: 502, requestID: "request-failed", response: []byte(`{"error":{"message":"bad upstream"}}`)}
	service, _, _ := newUnitService(domain.OpenAIChat, gateway)
	ctx := context.Background()
	session, err := service.CreateSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := service.Send(ctx, session.ID, SendInput{DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Content: "keep this"})
	if err != nil {
		t.Fatal(err)
	}
	if len(turn) != 2 || turn[0].Content != "keep this" || turn[1].Role != RoleError || turn[1].RequestID != "request-failed" {
		t.Fatalf("failure turn = %+v", turn)
	}
	if turn[1].Content != "对话请求失败: bad upstream" || turn[1].Meta == nil || turn[1].Meta.Status != 502 {
		t.Fatalf("error message = %+v", turn[1])
	}

	gateway.status = 200
	gateway.response = []byte("not json")
	gateway.requestID = "request-invalid"
	turn, err = service.Send(ctx, session.ID, SendInput{DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Content: "parse this"})
	if err != nil {
		t.Fatal(err)
	}
	if turn[1].Role != RoleError || turn[1].Content != "上游响应无法解析" || turn[1].RequestID != "request-invalid" {
		t.Fatalf("parse failure = %+v", turn[1])
	}

	gateway.err = errors.New("transport failed")
	turn, err = service.Send(ctx, session.ID, SendInput{DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Content: "transport"})
	if err != nil {
		t.Fatal(err)
	}
	if turn[1].Role != RoleError || !strings.Contains(turn[1].Content, "transport failed") {
		t.Fatalf("transport failure = %+v", turn[1])
	}
}

func TestSessionValidationAndManualTitleRunes(t *testing.T) {
	service, _, routes := newUnitService(domain.OpenAIChat, &fakeGateway{})
	ctx := context.Background()
	session, err := service.CreateSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if session.DownstreamID != "" || session.Protocol != "" {
		t.Fatalf("new session route = %+v", session)
	}
	if _, err := service.Send(ctx, session.ID, SendInput{Content: "missing route"}); apperr.From(err).Field != "downstream_id" {
		t.Fatalf("missing route error = %v", err)
	}
	if _, err := service.Send(ctx, session.ID, SendInput{DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Effort: "high", Content: "unsupported effort"}); apperr.From(err).Code != apperr.CapabilityUnsupported || apperr.From(err).Field != "effort" {
		t.Fatalf("unsupported effort error = %v", err)
	}
	if _, err := service.Send(ctx, session.ID, SendInput{DownstreamID: "downstream-1", Protocol: domain.Protocol("invalid"), Content: "invalid"}); apperr.From(err).Field != "protocol" {
		t.Fatalf("invalid protocol error = %v", err)
	}
	routes.route = enabledRoute(domain.Anthropic)
	if _, err := service.Send(ctx, session.ID, SendInput{DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Content: "unsupported"}); apperr.From(err).Field != "protocol" {
		t.Fatalf("unsupported protocol error = %v", err)
	}
	routes.route = enabledRoute(domain.OpenAIChat)
	routes.route.Downstream.Enabled = false
	if _, err := service.Send(ctx, session.ID, SendInput{DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Content: "disabled"}); apperr.From(err).Field != "downstream_id" {
		t.Fatalf("disabled downstream error = %v", err)
	}
	routes.err = apperr.New(apperr.NotFound, "missing")
	if _, err := service.Send(ctx, session.ID, SendInput{DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Content: "missing"}); apperr.From(err).Code != apperr.InvalidRequest || apperr.From(err).Field != "downstream_id" {
		t.Fatalf("missing downstream error = %v", err)
	}
	if err := service.RenameSession(ctx, session.ID, strings.Repeat("题", 40)); err != nil {
		t.Fatalf("40-rune title rejected: %v", err)
	}
	if err := service.RenameSession(ctx, session.ID, strings.Repeat("题", 41)); apperr.From(err).Field != "title" {
		t.Fatalf("41-rune title error = %v", err)
	}
}

func TestMessageRepositoryOperations(t *testing.T) {
	service, _, _ := newUnitService(domain.OpenAIChat, &fakeGateway{})
	ctx := context.Background()
	session, err := service.CreateSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	messages, err := service.Messages(ctx, session.ID)
	if err != nil || len(messages) != 0 {
		t.Fatalf("messages = %+v, err=%v", messages, err)
	}
	if err := service.ClearMessages(ctx, session.ID); err != nil {
		t.Fatal(err)
	}
	if err := service.DeleteSession(ctx, session.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Messages(ctx, session.ID); apperr.From(err).Code != apperr.NotFound {
		t.Fatalf("deleted session messages error = %v", err)
	}
}
