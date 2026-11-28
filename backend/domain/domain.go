// Package domain defines the standalone gateway's persistent and public models.
package domain

import (
	"crypto/rand"
	"fmt"
	"time"
)

// Protocol identifies a native client/upstream wire protocol.
type Protocol string

const (
	OpenAIChat      Protocol = "openai_chat"
	OpenAIResponses Protocol = "openai_responses"
	Anthropic       Protocol = "anthropic"
)

func (p Protocol) Valid() bool {
	switch p {
	case OpenAIChat, OpenAIResponses, Anthropic:
		return true
	default:
		return false
	}
}

func (p Protocol) Path() string {
	switch p {
	case OpenAIChat:
		return "/v1/chat/completions"
	case OpenAIResponses:
		return "/v1/responses"
	case Anthropic:
		return "/v1/messages"
	default:
		return ""
	}
}

// Protocols is the canonical protocol order used by model discovery.
func Protocols() []Protocol {
	return []Protocol{OpenAIChat, OpenAIResponses, Anthropic}
}

// Group is an internal, reusable routing layer. Its name is not a public model.
type Group struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Note      string    `json:"note"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Upstream is an independently managed native endpoint. APIKey must never be
// serialized by a read API; admin responses use UpstreamRead instead.
type Upstream struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Protocol    Protocol          `json:"protocol"`
	BaseURL     string            `json:"base_url"`
	APIKey      string            `json:"-"`
	NativeModel string            `json:"native_model"`
	Headers     map[string]string `json:"headers"`
	Defaults    map[string]any    `json:"defaults"`
	Overrides   map[string]any    `json:"overrides"`
	Strip       []string          `json:"strip"`
	Enabled     bool              `json:"enabled"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

// UpstreamInput is an upstream write. A nil APIKey retains an existing key; a
// pointer to "" explicitly clears it. Position and group ownership live only
// on GroupUpstreamBindingInput.
type UpstreamInput struct {
	ID          string            `json:"id,omitempty"`
	Name        string            `json:"name"`
	Protocol    Protocol          `json:"protocol"`
	BaseURL     string            `json:"base_url"`
	APIKey      *string           `json:"api_key,omitempty"`
	NativeModel string            `json:"native_model"`
	Headers     map[string]string `json:"headers"`
	Defaults    map[string]any    `json:"defaults"`
	Overrides   map[string]any    `json:"overrides"`
	Strip       []string          `json:"strip"`
	Enabled     bool              `json:"enabled"`
}

type UpstreamRead struct {
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	Protocol         Protocol          `json:"protocol"`
	BaseURL          string            `json:"base_url"`
	APIKeyConfigured bool              `json:"api_key_configured"`
	NativeModel      string            `json:"native_model"`
	Headers          map[string]string `json:"headers"`
	Defaults         map[string]any    `json:"defaults"`
	Overrides        map[string]any    `json:"overrides"`
	Strip            []string          `json:"strip"`
	Enabled          bool              `json:"enabled"`
	CreatedAt        time.Time         `json:"created_at"`
	UpdatedAt        time.Time         `json:"updated_at"`
}

func (u Upstream) Read() UpstreamRead {
	headers := make(map[string]string, len(u.Headers))
	for key, value := range u.Headers {
		headers[key] = value
	}
	return UpstreamRead{
		ID: u.ID, Name: u.Name, Protocol: u.Protocol, BaseURL: u.BaseURL,
		APIKeyConfigured: u.APIKey != "", NativeModel: u.NativeModel, Headers: headers,
		Defaults: cloneObject(u.Defaults), Overrides: cloneObject(u.Overrides),
		Strip: append([]string{}, u.Strip...), Enabled: u.Enabled,
		CreatedAt: u.CreatedAt, UpdatedAt: u.UpdatedAt,
	}
}

// GroupUpstreamBinding is one edge in the Group ↔ Upstream N:N relation.
type GroupUpstreamBinding struct {
	UpstreamID string   `json:"upstream_id"`
	Enabled    bool     `json:"enabled"`
	Position   int      `json:"position"`
	Upstream   Upstream `json:"-"`
}

type GroupUpstreamBindingInput struct {
	UpstreamID string `json:"upstream_id"`
	Enabled    bool   `json:"enabled"`
}

type GroupUpstreamBindingRead struct {
	UpstreamID string       `json:"upstream_id"`
	Enabled    bool         `json:"enabled"`
	Position   int          `json:"position"`
	Upstream   UpstreamRead `json:"upstream"`
}

func (b GroupUpstreamBinding) Read() GroupUpstreamBindingRead {
	return GroupUpstreamBindingRead{UpstreamID: b.UpstreamID, Enabled: b.Enabled, Position: b.Position, Upstream: b.Upstream.Read()}
}

// Downstream owns the public model name used by clients.
type Downstream struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Note      string    `json:"note"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// DownstreamGroupBinding is one edge in the Downstream ↔ Group N:N relation.
type DownstreamGroupBinding struct {
	GroupID  string `json:"group_id"`
	Enabled  bool   `json:"enabled"`
	Position int    `json:"position"`
	Group    Group  `json:"group"`
}

type DownstreamGroupBindingInput struct {
	GroupID string `json:"group_id"`
	Enabled bool   `json:"enabled"`
}

// Route is a fully resolved downstream snapshot in deterministic failover order.
type Route struct {
	Downstream Downstream   `json:"downstream"`
	Groups     []RouteGroup `json:"groups"`
}

type RouteGroup struct {
	Group     Group           `json:"group"`
	Enabled   bool            `json:"enabled"`
	Position  int             `json:"position"`
	Upstreams []RouteUpstream `json:"upstreams"`
}

type RouteUpstream struct {
	Upstream Upstream `json:"upstream"`
	Enabled  bool     `json:"enabled"`
	Position int      `json:"position"`
}

func cloneObject(object map[string]any) map[string]any {
	cloned := make(map[string]any, len(object))
	for key, value := range object {
		cloned[key] = cloneJSONValue(value)
	}
	return cloned
}

func cloneJSONValue(value any) any {
	switch value := value.(type) {
	case map[string]any:
		return cloneObject(value)
	case []any:
		cloned := make([]any, len(value))
		for index, item := range value {
			cloned[index] = cloneJSONValue(item)
		}
		return cloned
	default:
		return value
	}
}

type Usage struct {
	InputTokens     int64 `json:"input_tokens"`
	OutputTokens    int64 `json:"output_tokens"`
	CacheReadTokens int64 `json:"cache_read_tokens"`
	RequestCount    int64 `json:"request_count"`
}

type Runtime struct {
	UpstreamID          string
	CoolingUntil        *time.Time
	ConsecutiveFailures int
	Usage               Usage
	UpdatedAt           time.Time
}

// RuntimeView is upstream-centric because health and usage are shared by every
// group binding. Group arrays contain all currently bound groups.
type RuntimeView struct {
	UpstreamID          string     `json:"upstream_id"`
	UpstreamName        string     `json:"upstream_name"`
	GroupIDs            []string   `json:"group_ids"`
	GroupNames          []string   `json:"group_names"`
	Enabled             bool       `json:"enabled"`
	HasRecord           bool       `json:"has_record"`
	Cooling             bool       `json:"cooling"`
	CoolingUntil        *time.Time `json:"cooling_until,omitempty"`
	ConsecutiveFailures int        `json:"consecutive_failures"`
	Usage               Usage      `json:"usage"`
	UpdatedAt           *time.Time `json:"updated_at,omitempty"`
}

// LegacyMember is used only by the offline SQLite migrator. Runtime and the
// gateway never consume this 1:N shape.
type LegacyMember struct {
	ID       string
	GroupID  string
	Upstream Upstream
	Position int
}

// NewID returns a random RFC 4122 version 4 UUID without another dependency.
func NewID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate id: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
