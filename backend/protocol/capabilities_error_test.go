package protocol

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestCapabilityWriteErrorShapes(t *testing.T) {
	openAI := httptest.NewRecorder()
	For(domain.OpenAIChat).WriteError(openAI, http.StatusBadRequest, "capability_unsupported", "unsupported", "content")
	var openBody map[string]map[string]any
	if json.Unmarshal(openAI.Body.Bytes(), &openBody) != nil || openBody["error"]["code"] != "capability_unsupported" || openBody["error"]["param"] != "content" {
		t.Fatalf("OpenAI error = %s", openAI.Body.String())
	}
	anthropic := httptest.NewRecorder()
	For(domain.Anthropic).WriteError(anthropic, http.StatusBadRequest, "capability_unsupported", "unsupported", "effort")
	var anthBody struct {
		Type  string         `json:"type"`
		Error map[string]any `json:"error"`
	}
	if json.Unmarshal(anthropic.Body.Bytes(), &anthBody) != nil || anthBody.Type != "error" || anthBody.Error["type"] != "invalid_request_error" || anthBody.Error["code"] != "capability_unsupported" || anthBody.Error["param"] != "effort" {
		t.Fatalf("Anthropic error = %s", anthropic.Body.String())
	}
	plain := httptest.NewRecorder()
	For(domain.Anthropic).WriteError(plain, http.StatusTooManyRequests, "rate_limit_error", "slow down")
	var plainBody struct {
		Error map[string]any `json:"error"`
	}
	if json.Unmarshal(plain.Body.Bytes(), &plainBody) != nil || plainBody.Error["type"] != "rate_limit_error" {
		t.Fatalf("plain Anthropic error changed: %s", plain.Body.String())
	}
	if _, exists := plainBody.Error["param"]; exists {
		t.Fatal("ordinary Anthropic error gained param")
	}
}
