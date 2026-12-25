package adminapi

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

func TestCandidateReasonTextNearOptimalTag(t *testing.T) {
	yes, no := true, false
	base := selection.Explanation{Score: nil, Note: "warm"}
	rBase := candidateReasonText("adaptive", "adaptive", 1, "", base, true, nil)
	if strings.Contains(rBase, "近优打散候选") {
		t.Fatalf("nil NearOptimal must not add near-optimal tag: %q", rBase)
	}

	withFalse := base
	withFalse.NearOptimal = &no
	rFalse := candidateReasonText("adaptive", "adaptive", 2, "", withFalse, true, nil)
	if strings.Contains(rFalse, "近优打散候选") {
		t.Fatalf("NearOptimal=false must not add near-optimal tag: %q", rFalse)
	}

	withTrue := base
	withTrue.NearOptimal = &yes
	rTrue := candidateReasonText("adaptive", "adaptive", 3, "", withTrue, true, nil)
	if !strings.Contains(rTrue, "近优打散候选") {
		t.Fatalf("NearOptimal=true missing Chinese tag: %q", rTrue)
	}
}

func TestDryRunPolicyAdaptivePerformanceMarginHTTP(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	suffix := hardMustID(t)

	u1, err := f.store.CreateUpstream(ctx, upstreamDraft("am-up1-"+suffix, domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}
	u2, err := f.store.CreateUpstream(ctx, upstreamDraft("am-up2-"+suffix, domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}
	u3, err := f.store.CreateUpstream(ctx, upstreamDraft("am-up3-"+suffix, domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}
	u4, err := f.store.CreateUpstream(ctx, upstreamDraft("am-up4-"+suffix, domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}

	// Seed warm runtime states via Runtime API (States serves local overlay unless unflushed ops force PG read).
	// default_output_tokens=256, throughput=1024 -> +0.25s; ttft 750/770/790/1750ms -> scores ~1.0/1.02/1.04/2.0.
	for _, row := range []struct {
		id   string
		ttft time.Duration
	}{{u1.ID, 750 * time.Millisecond}, {u2.ID, 770 * time.Millisecond}, {u3.ID, 790 * time.Millisecond}, {u4.ID, 1750 * time.Millisecond}} {
		for i := 0; i < 4; i++ {
			if err := f.runtime.RecordSuccessWithMetrics(ctx, row.id, domain.Usage{OutputTokens: 256},
				domain.AttemptMetrics{TTFT: row.ttft, ThroughputTPS: 1024, FirstByte: true}); err != nil {
				t.Fatal(err)
			}
		}
	}
	seeded, err := f.runtime.States(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{u1.ID, u2.ID, u3.ID, u4.ID} {
		if st := seeded[id]; st.TTFTEWMA == nil || st.LatencySamples < 3 || st.ThroughputSamples < 3 {
			t.Fatalf("upstream %s not warm after seeding: %+v", id, st)
		}
	}

	draftWithMargin := func(margin int) domain.PolicyInput {
		return hardDraft(domain.OrderAdaptive, &domain.StrategyConfig{
			MaxAttempts: 1,
			Adaptive: &selection.AdaptiveConfig{
				MinSamples: 3, ExploreEvery: 100, DefaultOutputTokens: 256, HalfLifeSeconds: 300,
				PerformanceMargin: margin,
			},
		}, u1.ID, u2.ID, u3.ID, u4.ID)
	}

	// Invalid margin rejected with 400 config.adaptive before any selection.
	for _, bad := range []int{-1, 51} {
		rec := f.request(t, http.MethodPost, "/admin/policies/dry-run", map[string]any{
			"policy": draftWithMargin(bad), "protocol": domain.OpenAIChat,
		})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("margin %d dry-run status = %d body=%s, want 400", bad, rec.Code, rec.Body.String())
		}
		_, field, _ := hardErrorInfo(t, rec)
		if field != "config.adaptive" {
			t.Fatalf("margin %d error field = %q, want config.adaptive", bad, field)
		}
	}

	// Valid margin: near-optimal warm block marked true with Chinese tag, far warm candidate marked false without tag.
	nonEmptyTags := 0
	for i := 0; i < 3; i++ {
		rec := f.request(t, http.MethodPost, "/admin/policies/dry-run", map[string]any{
			"policy": draftWithMargin(10), "protocol": domain.OpenAIChat,
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("valid dry-run status = %d body=%s", rec.Code, rec.Body.String())
		}
		m := hardJSONMap(t, rec.Body.Bytes())
		cands, ok := m["candidates"].([]any)
		if !ok || len(cands) != 4 {
			t.Fatalf("unexpected candidates in dry-run: %T %v", m["candidates"], m["candidates"])
		}
		for idx, rawCand := range cands {
			cand := rawCand.(map[string]any)
			explain, ok := cand["explanation"].(map[string]any)
			if !ok {
				t.Fatalf("candidate explanation missing: %v", cand)
			}
			reason, _ := cand["reason"].(string)
			if idx < 3 {
				if v, exists := explain["near_optimal"]; !exists || v != true {
					t.Fatalf("near candidate #%d near_optimal = %v (exists=%v), want true: %v", idx, v, exists, explain)
				}
				if !strings.Contains(reason, "近优打散候选") {
					t.Fatalf("near candidate #%d reason missing Chinese tag: %s", idx, reason)
				}
				if idx == 0 {
					nonEmptyTags++
				}
			} else {
				if v, exists := explain["near_optimal"]; !exists || v != false {
					t.Fatalf("far candidate near_optimal = %v (exists=%v), want false: %v", v, exists, explain)
				}
				if strings.Contains(reason, "近优打散候选") {
					t.Fatalf("far candidate must not carry near-optimal tag: %s", reason)
				}
			}
		}
	}
	if nonEmptyTags != 3 {
		t.Fatalf("expected 3 near-optimal top candidates, got %d", nonEmptyTags)
	}

	// Margin=0 keeps near_optimal absent and no Chinese near-optimal tag.
	rec0 := f.request(t, http.MethodPost, "/admin/policies/dry-run", map[string]any{
		"policy": draftWithMargin(0), "protocol": domain.OpenAIChat,
	})
	if rec0.Code != http.StatusOK {
		t.Fatalf("margin 0 dry-run = %d %s", rec0.Code, rec0.Body.String())
	}
	m0 := hardJSONMap(t, rec0.Body.Bytes())
	cands0 := m0["candidates"].([]any)
	c0zero := cands0[0].(map[string]any)
	if reason, _ := c0zero["reason"].(string); strings.Contains(reason, "近优打散候选") {
		t.Fatalf("margin 0 leaked near-optimal tag: %s", reason)
	}
	if explain, ok := c0zero["explanation"].(map[string]any); ok {
		if _, exists := explain["near_optimal"]; exists {
			t.Fatalf("margin 0 explanation should omit near_optimal: %v", explain)
		}
	}
}
