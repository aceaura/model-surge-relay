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

type Group struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Note      string    `json:"note"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Member is the internal representation. APIKey must never be serialized by a
// read API; admin responses use MemberRead instead.
type Member struct {
	ID          string            `json:"id"`
	GroupID     string            `json:"group_id"`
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
	Position    int               `json:"position"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

// MemberInput is one item in an ordered whole-group replacement. A nil APIKey
// retains an existing member's key; a pointer to "" explicitly clears it.
type MemberInput struct {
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

type MemberRead struct {
	ID               string            `json:"id"`
	GroupID          string            `json:"group_id"`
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
	Position         int               `json:"position"`
	CreatedAt        time.Time         `json:"created_at"`
	UpdatedAt        time.Time         `json:"updated_at"`
}

func (m Member) Read() MemberRead {
	headers := make(map[string]string, len(m.Headers))
	for k, v := range m.Headers {
		headers[k] = v
	}
	return MemberRead{
		ID: m.ID, GroupID: m.GroupID, Name: m.Name, Protocol: m.Protocol,
		BaseURL: m.BaseURL, APIKeyConfigured: m.APIKey != "",
		NativeModel: m.NativeModel, Headers: headers, Defaults: cloneObject(m.Defaults),
		Overrides: cloneObject(m.Overrides), Strip: append([]string{}, m.Strip...), Enabled: m.Enabled,
		Position: m.Position, CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt,
	}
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
		for i, item := range value {
			cloned[i] = cloneJSONValue(item)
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
	MemberID            string
	CoolingUntil        *time.Time
	ConsecutiveFailures int
	Usage               Usage
	UpdatedAt           time.Time
}

type MemberLocation struct {
	Member    Member
	GroupName string
}

type RuntimeView struct {
	MemberID            string     `json:"member_id"`
	MemberName          string     `json:"member_name"`
	GroupID             string     `json:"group_id"`
	GroupName           string     `json:"group_name"`
	Enabled             bool       `json:"enabled"`
	HasRecord           bool       `json:"has_record"`
	Cooling             bool       `json:"cooling"`
	CoolingUntil        *time.Time `json:"cooling_until,omitempty"`
	ConsecutiveFailures int        `json:"consecutive_failures"`
	Usage               Usage      `json:"usage"`
	UpdatedAt           *time.Time `json:"updated_at,omitempty"`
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
