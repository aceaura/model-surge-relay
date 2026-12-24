// Package chat provides persistent administrative chat sessions backed by the
// same gateway routing path as external requests.
package chat

import (
	"context"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

const (
	DefaultTitle     = "新对话"
	AutoTitleLimit   = 24
	ManualTitleLimit = 40
)

// Gateway is the in-process data-plane entry point used by Send. The gateway
// adapter owns source=chat attribution and request-log creation.
type Gateway interface {
	ServeChat(ctx context.Context, protocol domain.Protocol, body []byte) (status int, response []byte, requestID string, err error)
}

// RouteLookup resolves and validates a downstream without coupling chat to the
// gateway. *store.Store implements this interface directly.
type RouteLookup interface {
	RouteByID(ctx context.Context, downstreamID string) (domain.Route, error)
}

// Session records the downstream and wire protocol used by the latest turn.
// Empty values are valid until the first message selects a route.
type Session struct {
	ID           string          `json:"id"`
	Title        string          `json:"title"`
	DownstreamID string          `json:"downstream_id"`
	Protocol     domain.Protocol `json:"protocol"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
}

// Role is the persisted chat message role.
type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleError     Role = "error"
)

// Attachment is one inline image stored as its MIME type and strict base64
// payload without a data URL prefix.
type Attachment struct {
	MIME string `json:"mime"`
	Data string `json:"data"`
}

// Metadata contains gateway observations attached to assistant and error
// messages. It is persisted in chat_messages.meta.
type Metadata struct {
	UpstreamName    string `json:"upstream_name,omitempty"`
	DurationMS      int64  `json:"duration_ms"`
	Status          int    `json:"status,omitempty"`
	InputTokens     int64  `json:"input_tokens"`
	OutputTokens    int64  `json:"output_tokens"`
	CacheReadTokens int64  `json:"cache_read_tokens"`
	EffectiveEffort string `json:"effective_effort,omitempty"`
	EffortAdjusted  bool   `json:"effort_adjusted,omitempty"`
}

// Message is a persisted user, assistant, or error turn. Attachments is always
// a non-nil slice (empty for turns without images, including assistant/error).
type Message struct {
	ID          int64        `json:"id"`
	SessionID   string       `json:"session_id"`
	Role        Role         `json:"role"`
	Content     string       `json:"content"`
	Attachments []Attachment `json:"attachments"`
	RequestID   string       `json:"request_id,omitempty"`
	Meta        *Metadata    `json:"meta,omitempty"`
	CreatedAt   time.Time    `json:"created_at"`
}

// SendInput selects the route for one new user turn. Empty route fields reuse
// the last route recorded on the session.
type SendInput struct {
	Content      string          `json:"content"`
	Attachments  []Attachment    `json:"attachments"`
	DownstreamID string          `json:"downstream_id"`
	Protocol     domain.Protocol `json:"protocol"`
	Effort       string          `json:"effort"`
}
