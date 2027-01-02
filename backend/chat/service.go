package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/capability"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/protocol"
	"github.com/aceaura/model-surge-relay/backend/router"
)

// Service owns chat persistence and in-process gateway turns.
type Service struct {
	repo    repository
	routes  RouteLookup
	gateway Gateway
	now     func() time.Time

	sendLocksMu sync.Mutex
	sendLocks   map[string]chan struct{}
}

// New constructs a PostgreSQL-backed chat service. store.Store satisfies
// RouteLookup, and main can adapt gateway.Server to Gateway without a package
// import cycle.
func New(pool *pgxpool.Pool, routes RouteLookup, gateway Gateway) *Service {
	return newService(&pgRepository{pool: pool}, routes, gateway)
}

func newService(repo repository, routes RouteLookup, gateway Gateway) *Service {
	return &Service{repo: repo, routes: routes, gateway: gateway, now: time.Now}
}

// Sessions lists conversations by most recent activity.
func (s *Service) Sessions(ctx context.Context) ([]Session, error) {
	return s.repo.listSessions(ctx)
}

// CreateSession persists an empty conversation before a route is selected.
func (s *Service) CreateSession(ctx context.Context) (Session, error) {
	id, err := domain.NewID()
	if err != nil {
		return Session{}, err
	}
	return s.repo.createSession(ctx, Session{ID: id, Title: DefaultTitle})
}

// RenameSession applies a non-empty manual title of at most 40 runes.
func (s *Service) RenameSession(ctx context.Context, id, title string) error {
	title = strings.TrimSpace(title)
	if title == "" {
		return apperr.Field(apperr.InvalidRequest, "title", "title is required")
	}
	if utf8.RuneCountInString(title) > ManualTitleLimit {
		return apperr.Field(apperr.InvalidRequest, "title", "title must not exceed 40 characters")
	}
	return s.repo.renameSession(ctx, id, title)
}

// DeleteSession deletes a conversation and cascades to its messages.
func (s *Service) DeleteSession(ctx context.Context, id string) error {
	return s.repo.deleteSession(ctx, id)
}

// Messages lists all persisted turns, including error turns, in send order.
func (s *Service) Messages(ctx context.Context, id string) ([]Message, error) {
	if _, err := s.repo.getSession(ctx, id); err != nil {
		return nil, err
	}
	return s.repo.listMessages(ctx, id)
}

// ClearMessages removes all turns but retains the conversation and its title.
func (s *Service) ClearMessages(ctx context.Context, id string) error {
	return s.repo.clearMessages(ctx, id)
}

// Send persists the user turn first, sends the complete user/assistant history
// through the gateway, and returns the newly persisted user and result turns.
// Gateway and response failures are data (role=error), not Go errors, so the UI
// can render the failure and restore the draft while retaining the user turn.
func (s *Service) Send(ctx context.Context, id string, in SendInput) ([]Message, error) {
	if err := validateAttachments(in.Content, in.Attachments); err != nil {
		return nil, err
	}
	// Serialize turns of the same conversation so history read, upstream call and
	// user/assistant persistence cannot interleave into u1,u2,a2,a1 orderings.
	// Different sessions still run concurrently; queue wait honors ctx cancel.
	s.sendLocksMu.Lock()
	if s.sendLocks == nil {
		s.sendLocks = make(map[string]chan struct{})
	}
	sem := s.sendLocks[id]
	if sem == nil {
		sem = make(chan struct{}, 1)
		s.sendLocks[id] = sem
	}
	s.sendLocksMu.Unlock()
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	session, err := s.repo.getSession(ctx, id)
	if err != nil {
		return nil, err
	}
	downstreamID := strings.TrimSpace(in.DownstreamID)
	if downstreamID == "" {
		downstreamID = session.DownstreamID
	}
	if downstreamID == "" {
		return nil, apperr.Field(apperr.InvalidRequest, "downstream_id", "downstream_id is required")
	}
	proto := domain.NormalizeProtocol(in.Protocol)
	if proto == "" {
		proto = domain.NormalizeProtocol(session.Protocol)
	}
	if !proto.Valid() {
		return nil, apperr.Field(apperr.InvalidRequest, "protocol", "protocol must be chat_completions, responses or anthropic")
	}
	route, err := s.validateRoute(ctx, downstreamID, proto)
	if err != nil {
		slog.Warn("chat route rejected", "component", "chat", "session_id", id, "protocol", string(proto), "error", chatLogText(err.Error()))
		return nil, err
	}
	effortName := strings.TrimSpace(in.Effort)

	history, err := s.repo.listMessages(ctx, id)
	if err != nil {
		return nil, err
	}
	attachments := normalizeAttachments(in.Attachments)
	draft := Message{
		SessionID: id, Role: RoleUser, Content: in.Content, Attachments: attachments, CreatedAt: s.now(),
	}
	candidateHistory := make([]Message, 0, len(history)+1)
	candidateHistory = append(candidateHistory, history...)
	candidateHistory = append(candidateHistory, draft)
	body, err := buildRequest(route.Downstream.Name, proto, candidateHistory, effortName)
	if err != nil {
		return nil, apperr.Field(apperr.InvalidRequest, "content", "unable to build chat request body")
	}
	if err := checkRequestCapabilities(route, proto, body); err != nil {
		slog.Warn("chat capability rejected", "component", "chat", "model", route.Downstream.Name, "session_id", id, "protocol", string(proto), "error", chatLogText(err.Error()))
		return nil, err
	}

	if session.DownstreamID != downstreamID || session.Protocol != proto {
		if err := s.repo.setRoute(ctx, id, downstreamID, proto); err != nil {
			return nil, err
		}
	}

	autoTitle := ""
	if session.Title == DefaultTitle {
		trimmed := strings.TrimSpace(in.Content)
		if trimmed == "" {
			autoTitle = "图片对话"
		} else {
			autoTitle = firstRunes(trimmed, AutoTitleLimit)
		}
	}
	user, err := s.repo.appendMessage(ctx, draft, autoTitle)
	if err != nil {
		return nil, err
	}
	if user.Attachments == nil {
		user.Attachments = []Attachment{}
	}
	// User message is committed; persist assistant/error rows even if the client
	// disconnects during the upstream call so sessions never keep orphan user turns.
	persistCtx, cancelPersist := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelPersist()

	if s.gateway == nil {
		s.logChatTurnFailed(route.Downstream.Name, "", id, string(proto), 0, 0, "", "gateway_not_configured")
		return s.persistError(persistCtx, user, "", Metadata{}, errors.New("chat gateway is not configured"))
	}
	started := time.Now()
	status, response, requestID, gatewayErr := s.gateway.ServeChat(ctx, proto, body)
	durationMS := time.Since(started).Milliseconds()
	upstreamName := upstreamNameFromResponse(response)
	effectiveEffort, effortAdjusted := effortObservationFromResponse(response)
	meta := Metadata{
		UpstreamName: upstreamName, DurationMS: durationMS, Status: status,
		EffectiveEffort: effectiveEffort, EffortAdjusted: effortAdjusted,
	}
	if gatewayErr != nil {
		s.logChatTurnFailed(route.Downstream.Name, upstreamName, id, string(proto), status, durationMS, requestID, "upstream_gateway_error")
		return s.persistError(persistCtx, user, requestID, meta, gatewayErr)
	}
	if status < 200 || status >= 300 {
		s.logChatTurnFailed(route.Downstream.Name, upstreamName, id, string(proto), status, durationMS, requestID, "upstream_status_"+strconv.Itoa(status))
		return s.persistError(persistCtx, user, requestID, meta, fmt.Errorf("%s", gatewayErrorMessage(status, response)))
	}

	text, usage, err := parseAssistantResponse(proto, response)
	if err != nil {
		s.logChatTurnFailed(route.Downstream.Name, upstreamName, id, string(proto), status, durationMS, requestID, "unparseable_response")
		return s.persistError(persistCtx, user, requestID, meta, errUnparseableResponse)
	}
	meta.InputTokens = usage.InputTokens
	meta.OutputTokens = usage.OutputTokens
	meta.CacheReadTokens = usage.CacheReadTokens
	assistant, err := s.repo.appendMessage(persistCtx, Message{
		SessionID: id, Role: RoleAssistant, Content: text, Attachments: []Attachment{}, RequestID: requestID,
		Meta: &meta, CreatedAt: s.now(),
	}, "")
	if err != nil {
		return nil, err
	}
	if assistant.Attachments == nil {
		assistant.Attachments = []Attachment{}
	}
	slog.Info("chat turn completed", "component", "chat", "model", route.Downstream.Name, "upstream", upstreamName, "session_id", id, "protocol", string(proto), "status", status, "duration_ms", durationMS, "input_tokens", meta.InputTokens, "output_tokens", meta.OutputTokens, "request_id", requestID)
	return []Message{user, assistant}, nil
}

func (s *Service) persistError(ctx context.Context, user Message, requestID string, meta Metadata, cause error) ([]Message, error) {
	content := "上游响应无法解析"
	if !errors.Is(cause, errUnparseableResponse) && cause.Error() != errUnparseableResponse.Error() {
		content = cause.Error()
		if !strings.HasPrefix(content, "对话请求失败") {
			content = "对话请求失败: " + content
		}
	}
	if user.Attachments == nil {
		user.Attachments = []Attachment{}
	}
	message, err := s.repo.appendMessage(ctx, Message{
		SessionID: user.SessionID, Role: RoleError, Content: content, Attachments: []Attachment{}, RequestID: requestID,
		Meta: &meta, CreatedAt: s.now(),
	}, "")
	if err != nil {
		return nil, err
	}
	if message.Attachments == nil {
		message.Attachments = []Attachment{}
	}
	return []Message{user, message}, nil
}

// checkRequestCapabilities mirrors the gateway static capability precheck on
// the exact request body that chat is about to send. It runs before any user,
// error, or route write so an empty static candidate set leaves no trace.
func checkRequestCapabilities(route domain.Route, proto domain.Protocol, body []byte) error {
	var bodyMap map[string]any
	if err := json.Unmarshal(body, &bodyMap); err != nil || bodyMap == nil {
		return apperr.Field(apperr.InvalidRequest, "content", "chat request body must be a JSON object")
	}
	req, err := protocol.ExtractRequirements(proto, bodyMap)
	if err != nil {
		return apperr.Field(apperr.InvalidRequest, "effort", err.Error())
	}
	supported := 0
	if route.Policy.Policy.Enabled {
		for _, edge := range route.Policy.Upstreams {
			if !edge.Enabled || !edge.Upstream.Enabled || edge.Upstream.Protocol != proto {
				continue
			}
			plan := capability.PlanForBody(edge.Upstream, proto, req, bodyMap)
			if plan.Status == capability.StatusOK {
				supported++
			}
		}
	}
	if supported == 0 {
		param := "effort"
		if req.HasImages {
			param = "content"
		}
		return apperr.Field(apperr.CapabilityUnsupported, param, "no enabled upstream supports requested capabilities")
	}
	return nil
}

func (s *Service) validateRoute(ctx context.Context, downstreamID string, proto domain.Protocol) (domain.Route, error) {
	if s.routes == nil {
		return domain.Route{}, errors.New("chat route lookup is not configured")
	}
	route, err := s.routes.RouteByID(ctx, downstreamID)
	if err != nil {
		if apperr.From(err).Code == apperr.NotFound {
			return domain.Route{}, apperr.Field(apperr.InvalidRequest, "downstream_id", "downstream not found")
		}
		return domain.Route{}, err
	}
	if !route.Downstream.Enabled {
		return domain.Route{}, apperr.Field(apperr.InvalidRequest, "downstream_id", "downstream is disabled")
	}
	for _, supported := range router.SupportedProtocols(route) {
		if supported == proto {
			return route, nil
		}
	}
	return domain.Route{}, apperr.Field(apperr.InvalidRequest, "protocol", "protocol is not supported by the downstream policy members")
}

func firstRunes(value string, limit int) string {
	runes := []rune(value)
	if len(runes) > limit {
		runes = runes[:limit]
	}
	return string(runes)
}

func chatLogText(s string) string {
	s = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(s)
	r := []rune(s)
	if len(r) > 200 {
		r = r[:200]
	}
	return string(r)
}

func (s *Service) logChatTurnFailed(model, upstream, sessionID, proto string, status int, durationMS int64, requestID, cause string) {
	slog.Warn("chat turn failed",
		"component", "chat",
		"model", model,
		"upstream", upstream,
		"session_id", sessionID,
		"protocol", proto,
		"status", status,
		"duration_ms", durationMS,
		"request_id", requestID,
		"error", cause,
	)
}
