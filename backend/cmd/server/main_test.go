package main

import (
	"context"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/svclog"
)

func TestScanMixedProtocolPoliciesWarnsWithoutMutatingData(t *testing.T) {
	st := testenv.Store(t)
	ctx := context.Background()
	key := "sk-startup-scan"
	chat, err := st.CreateUpstream(ctx, domain.UpstreamInput{
		Name: "scan-chat", Protocol: domain.OpenAIChat, BaseURL: "https://chat.example", APIKey: &key, NativeModel: "m", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	anth, err := st.CreateUpstream(ctx, domain.UpstreamInput{
		Name: "scan-anth", Protocol: domain.Anthropic, BaseURL: "https://anth.example", APIKey: &key, NativeModel: "m", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	policy, err := st.CreatePolicy(ctx, domain.PolicyInput{
		Name: "legacy startup mixed", Enabled: true, Mode: domain.OrderFailover,
		Upstreams: []domain.PolicyUpstreamBindingInput{{UpstreamID: chat.ID, Enabled: true, Weight: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Clean scan: single-protocol policy emits no warn entries.
	ring := svclog.NewRing(16)
	scanMixedProtocolPolicies(ctx, st, ring)
	if entries, _, _ := ring.Since(0, 100); len(entries) != 0 {
		t.Fatalf("unexpected warnings for clean DB: %+v", entries)
	}

	if _, err := st.Pool().Exec(ctx, `INSERT INTO policy_upstreams (policy_id, upstream_id, enabled, weight, position)
		VALUES ($1, $2, TRUE, 1, 5)`, policy.ID, anth.ID); err != nil {
		t.Fatal(err)
	}
	scanMixedProtocolPolicies(ctx, st, ring)
	entries, _, _ := ring.Since(0, 100)
	if len(entries) != 1 || entries[0].Level != svclog.LevelWarn || !strings.Contains(entries[0].Message, policy.ID) ||
		!strings.Contains(entries[0].Message, "chat_completions") || !strings.Contains(entries[0].Message, "anthropic") {
		t.Fatalf("expected one WARN entry with policy id and protocols, got %+v", entries)
	}
	got, err := st.GetPolicy(ctx, policy.ID)
	if err != nil || len(got.Upstreams) != 2 || !got.ProtocolMixed {
		t.Fatalf("startup scan mutated policy data: len=%d mixed=%v err=%v", len(got.Upstreams), got.ProtocolMixed, err)
	}
}
