package compatcheck_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/compatcheck"
	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestAnthropicBudgetReasoningProbeMaxTokensAboveBudget(t *testing.T) {
	var reasoningMaxTokens, reasoningBudget float64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		w.Header().Set("Content-Type", "application/json")
		if thinking, ok := m["thinking"].(map[string]any); ok && thinking["budget_tokens"] != nil {
			reasoningMaxTokens = m["max_tokens"].(float64)
			reasoningBudget = thinking["budget_tokens"].(float64)
			if reasoningBudget >= reasoningMaxTokens {
				w.WriteHeader(400)
				_, _ = io.WriteString(w, `{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens must be greater than thinking.budget_tokens"}}`)
				return
			}
		}
		_, _ = io.WriteString(w, nativeResponse(domain.Anthropic))
	}))
	defer srv.Close()

	d := draftFor(srv.URL, domain.Anthropic)
	d.EffortEnabled = true
	d.EffortIn = "openai_chat"
	d.EffortFormat = "anthropic_budget"
	d.Efforts = []domain.EffortEntry{{Name: "low", Value: "1024"}}
	d.Capabilities.Reasoning.Support = domain.TriSupported
	d.Capabilities.Reasoning.LevelsKnown = true
	d.Capabilities.Reasoning.Levels = []string{"low"}

	report, err := compatcheck.NewRunner(nil, nil).CheckDraft(context.Background(), d, 3*time.Second, true)
	if err != nil {
		t.Fatal(err)
	}
	item := itemByName(report, "reasoning")
	if item.Status != domain.CompatItemPass {
		t.Fatalf("reasoning probe failed due to self-inflicted max_tokens/budget conflict: item=%+v max_tokens=%v budget=%v", item, reasoningMaxTokens, reasoningBudget)
	}
	if reasoningBudget < 1024 || reasoningBudget >= reasoningMaxTokens {
		t.Fatalf("invalid budget bounds: budget=%v max_tokens=%v", reasoningBudget, reasoningMaxTokens)
	}
}
