package adminapi

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/runtime"
)

func TestAdminUpstreamKeyChangeClearsCooldownOverHTTP(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	now := time.Date(2026, 12, 25, 15, 0, 0, 0, time.UTC)
	f.runtime.Now = func() time.Time { return now }

	upstream, err := f.store.CreateUpstream(ctx, upstreamDraft("cooling-upstream", domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}
	oldFP := domain.CredentialFingerprint("test-upstream-secret")

	fail429 := func() {
		t.Helper()
		if _, err := f.runtime.RecordFailureWithContext(ctx, upstream.ID, domain.Usage{InputTokens: 25, OutputTokens: 5}, domain.AttemptMetrics{}, nil, true,
			runtime.FailureContext{Reason: runtime.CooldownReasonRateLimit, CredentialFP: oldFP}); err != nil {
			t.Fatal(err)
		}
	}
	// threshold=1: first failure cools at level 0; after expiry same reason escalates to level 1.
	fail429()
	now = now.Add(61 * time.Second)
	fail429()

	readRuntimeRow := func() (map[string]any, bool) {
		t.Helper()
		rec := f.request(t, http.MethodGet, "/admin/runtime", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /admin/runtime = %d %s", rec.Code, rec.Body.String())
		}
		body := decodeBody[map[string]any](t, rec)
		rows, ok := body["runtime"].([]any)
		if !ok {
			t.Fatalf("runtime field is not an array: %T", body["runtime"])
		}
		for _, item := range rows {
			m := item.(map[string]any)
			if m["upstream_id"] == upstream.ID {
				return m, true
			}
		}
		return nil, false
	}

	row, ok := readRuntimeRow()
	if !ok || row["cooling"] != true || row["cooldown_level"] != float64(1) || row["cooldown_reason"] != "rate_limit" ||
		row["credential_fingerprint"] != oldFP {
		t.Fatalf("precondition runtime JSON row = %+v (found=%v)", row, ok)
	}
	if _, exists := row["sk-live"]; exists {
		t.Fatalf("unexpected secret key in runtime JSON: %+v", row)
	}

	// PUT with unchanged API key (rename only) preserves cooldown and ladder.
	sameKeyDraft := upstreamDraft("cooling-upstream-renamed", domain.OpenAIChat)
	rec := f.request(t, http.MethodPut, "/admin/upstreams/"+upstream.ID, sameKeyDraft)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT same key = %d %s", rec.Code, rec.Body.String())
	}
	if row, _ = readRuntimeRow(); row["cooling"] != true || row["cooldown_level"] != float64(1) || row["cooldown_reason"] != "rate_limit" {
		t.Fatalf("same-key PUT cleared cooldown: %+v", row)
	}

	// PUT with a rotated API key clears cooldown/ladder/failures and records new SHA-256 fingerprint.
	newKey := "sk-rotated-via-admin-http-777"
	rotatedDraft := upstreamDraft("cooling-upstream-renamed", domain.OpenAIChat)
	rotatedDraft.APIKey = &newKey
	rec = f.request(t, http.MethodPut, "/admin/upstreams/"+upstream.ID, rotatedDraft)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT rotated key = %d %s", rec.Code, rec.Body.String())
	}
	newFP := domain.CredentialFingerprint(newKey)
	row, _ = readRuntimeRow()
	usageMap, _ := row["usage"].(map[string]any)
	if row["cooling"] != false || row["cooldown_level"] != float64(0) || row["consecutive_failures"] != float64(0) ||
		row["credential_fingerprint"] != newFP {
		t.Fatalf("rotated key runtime JSON not cleared: %+v", row)
	}
	if reasonVal, exists := row["cooldown_reason"]; exists && reasonVal != "" {
		t.Fatalf("cooldown_reason not cleared in JSON: %v", reasonVal)
	}
	if usageMap == nil || usageMap["input_tokens"] != float64(50) || row["has_record"] != true {
		t.Fatalf("cumulative usage or has_record lost after key rotation: %+v", row)
	}

	// Late failure from old key over runtime manager still cannot cool the new key (observed via HTTP).
	now = now.Add(time.Second)
	if _, err := f.runtime.RecordFailureWithContext(ctx, upstream.ID, domain.Usage{InputTokens: 5}, domain.AttemptMetrics{}, nil, true,
		runtime.FailureContext{Reason: runtime.CooldownReasonRateLimit, CredentialFP: oldFP}); err != nil {
		t.Fatal(err)
	}
	row, _ = readRuntimeRow()
	if row["cooling"] != false || row["consecutive_failures"] != float64(0) || row["credential_fingerprint"] != newFP {
		t.Fatalf("old credential failure cooled rotated key via admin view: %+v", row)
	}
}

func TestAdminKeyChangeSuppressesQueuedLegacyFailures(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	upstream, err := f.store.CreateUpstream(ctx, upstreamDraft("queued-key-change", domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}

	// Simulate a PG outage accumulating legacy failure ops without credentialFP in unflushed.
	f.runtime.Store = nil
	if err := f.runtime.RecordFailure(ctx, upstream.ID, nil, true); err != nil {
		t.Fatal(err)
	}
	f.runtime.Store = f.store

	// Rotate API key over admin HTTP before any flush happens.
	newKey := "sk-rotated-while-queued-888"
	rotatedDraft := upstreamDraft("queued-key-change", domain.OpenAIChat)
	rotatedDraft.APIKey = &newKey
	rec := f.request(t, http.MethodPut, "/admin/upstreams/"+upstream.ID, rotatedDraft)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT rotated key = %d %s", rec.Code, rec.Body.String())
	}

	// States() triggers flushUnflushed; queued pre-rotation failures must not re-cool the new key.
	states, err := f.runtime.States(ctx)
	if err != nil {
		t.Fatal(err)
	}
	st := states[upstream.ID]
	if st.CoolingUntil != nil || st.ConsecutiveFailures != 0 || st.CooldownLevel != 0 {
		t.Fatalf("queued legacy failure re-cooled new key after rotation: %+v", st)
	}
	if st.CredentialFingerprint != domain.CredentialFingerprint(newKey) {
		t.Fatalf("fingerprint after replay = %q", st.CredentialFingerprint)
	}
	if st.Usage.RequestCount != 1 {
		t.Fatalf("queued failure usage was not accounted: %+v", st.Usage)
	}

	// Late in-flight old-key failure arriving after rotation (no prior runtime row) must also be rejected.
	oldFP := domain.CredentialFingerprint("test-upstream-secret")
	if _, err := f.runtime.RecordFailureWithContext(ctx, upstream.ID, domain.Usage{InputTokens: 7}, domain.AttemptMetrics{}, nil, true,
		runtime.FailureContext{Reason: runtime.CooldownReasonRateLimit, CredentialFP: oldFP}); err != nil {
		t.Fatal(err)
	}
	states, err = f.runtime.States(ctx)
	if err != nil {
		t.Fatal(err)
	}
	st = states[upstream.ID]
	if st.CoolingUntil != nil || st.ConsecutiveFailures != 0 || st.CredentialFingerprint != domain.CredentialFingerprint(newKey) {
		t.Fatalf("late in-flight old-key failure cooled rotated key: %+v", st)
	}
	if st.Usage.RequestCount != 2 {
		t.Fatalf("late old-key failure usage was not accounted: %+v", st.Usage)
	}
}
