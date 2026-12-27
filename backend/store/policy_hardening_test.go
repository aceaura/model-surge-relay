package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/cache"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/selection"
	"github.com/aceaura/model-surge-relay/backend/store"
)

func hardeningID(t *testing.T) string {
	t.Helper()
	id, err := domain.NewID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func hardeningHasHan(text string) bool {
	for _, r := range text {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func hardeningSummaryHasChinese(summary []string) bool {
	if len(summary) == 0 {
		return false
	}
	for _, line := range summary {
		if strings.TrimSpace(line) != "" && hardeningHasHan(line) {
			return true
		}
	}
	return false
}

func hardeningEnabledMembers(ids ...string) []domain.PolicyUpstreamBindingInput {
	members := make([]domain.PolicyUpstreamBindingInput, 0, len(ids))
	for _, id := range ids {
		members = append(members, domain.PolicyUpstreamBindingInput{UpstreamID: id, Enabled: true, Weight: 1})
	}
	return members
}

func hardeningRequireRevisionCount(t *testing.T, st *store.Store, policyID string, want int) {
	t.Helper()
	revisions, err := st.ListPolicyRevisions(context.Background(), policyID)
	if err != nil {
		t.Fatalf("list policy revisions: %v", err)
	}
	if len(revisions) != want {
		t.Fatalf("revision count = %d, want %d: %+v", len(revisions), want, revisions)
	}
}

func TestHardeningPolicyRevisionLifecycleAndSnapshot(t *testing.T) {
	st := testenv.Store(t, cache.New(testenv.RedisRequired(t), time.Minute))
	ctx := context.Background()
	suffix := hardeningID(t)

	u1 := createTestUpstream(t, st, testUpstreamInput("rev-u1-"+suffix, domain.OpenAIChat))
	u2 := createTestUpstream(t, st, testUpstreamInput("rev-u2-"+suffix, domain.OpenAIChat))
	u3 := createTestUpstream(t, st, testUpstreamInput("rev-u3-"+suffix, domain.OpenAIChat))

	createInput := domain.PolicyInput{
		Name: "rev-pol-" + suffix, Note: "初始备注", Enabled: true, Mode: domain.OrderAdaptive,
		Config: &domain.StrategyConfig{
			MaxAttempts: 3, RetryOn: domain.DefaultRetryConditions(),
			Adaptive: &selection.AdaptiveConfig{MinSamples: 5, ExploreEvery: 12, DefaultOutputTokens: 256, HalfLifeSeconds: 120},
		},
		Upstreams: []domain.PolicyUpstreamBindingInput{
			{UpstreamID: u1.ID, Enabled: true, Weight: 2},
			{UpstreamID: u2.ID, Enabled: true, Weight: 3},
		},
	}
	created, err := st.CreatePolicy(ctx, createInput)
	if err != nil {
		t.Fatal(err)
	}
	revisions, err := st.ListPolicyRevisions(ctx, created.ID)
	if err != nil || len(revisions) != 1 || revisions[0].Revision != 1 || revisions[0].PolicyID != created.ID {
		t.Fatalf("initial revisions = %+v, %v", revisions, err)
	}
	if !hardeningSummaryHasChinese(revisions[0].Summary) {
		t.Fatalf("create summary must be non-empty Chinese: %+v", revisions[0].Summary)
	}
	rev1, err := st.GetPolicyRevision(ctx, created.ID, 1)
	if err != nil || rev1.Snapshot.Config == nil || rev1.Snapshot.Config.Adaptive == nil ||
		rev1.Snapshot.Config.Adaptive.HalfLifeSeconds != 120 || rev1.Snapshot.Config.Adaptive.MinSamples != 5 ||
		len(rev1.Snapshot.Upstreams) != 2 || rev1.Snapshot.Upstreams[0].UpstreamID != u1.ID || rev1.Snapshot.Upstreams[0].Weight != 2 {
		t.Fatalf("revision 1 snapshot incomplete: %+v, %v", rev1.Snapshot, err)
	}

	update1 := domain.PolicyInput{
		Name: created.Name, Note: "第二次备注", Enabled: true, Mode: domain.OrderAdaptive,
		Config: &domain.StrategyConfig{
			MaxAttempts: 5, RetryOn: []domain.RetryCondition{domain.RetryTransport, domain.RetryStatus5xx},
			Adaptive: &selection.AdaptiveConfig{MinSamples: 8, ExploreEvery: 20, DefaultOutputTokens: 512, HalfLifeSeconds: 600},
		},
		Upstreams: []domain.PolicyUpstreamBindingInput{
			{UpstreamID: u3.ID, Enabled: true, Weight: 7},
			{UpstreamID: u1.ID, Enabled: true, Weight: 4},
		},
	}
	if _, err := st.UpdatePolicy(ctx, created.ID, update1); err != nil {
		t.Fatal(err)
	}
	hardeningRequireRevisionCount(t, st, created.ID, 2)

	update2 := update1
	update2.Note = "第三次备注"
	update2.Upstreams = []domain.PolicyUpstreamBindingInput{
		{UpstreamID: u2.ID, Enabled: true, Weight: 9},
		{UpstreamID: u3.ID, Enabled: false, Weight: 8},
	}
	if _, err := st.UpdatePolicy(ctx, created.ID, update2); err != nil {
		t.Fatal(err)
	}

	revisions, err = st.ListPolicyRevisions(ctx, created.ID)
	if err != nil || len(revisions) != 3 || revisions[0].Revision != 3 || revisions[1].Revision != 2 || revisions[2].Revision != 1 {
		t.Fatalf("descending revisions = %+v, %v", revisions, err)
	}
	for _, revision := range revisions {
		if !hardeningSummaryHasChinese(revision.Summary) || len(revision.ID) == 0 || revision.CreatedAt.IsZero() {
			t.Fatalf("revision metadata incomplete: %+v", revision)
		}
	}

	rolledBack, err := st.RollbackPolicy(ctx, created.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	if rolledBack.ID != created.ID || rolledBack.Note != "第二次备注" || rolledBack.Mode != domain.OrderAdaptive ||
		rolledBack.Config == nil || rolledBack.Config.Adaptive == nil || rolledBack.Config.Adaptive.HalfLifeSeconds != 600 ||
		rolledBack.Config.Adaptive.MinSamples != 8 || rolledBack.Config.MaxAttempts != 5 ||
		len(rolledBack.Upstreams) != 2 ||
		rolledBack.Upstreams[0].UpstreamID != u3.ID || rolledBack.Upstreams[0].Weight != 7 || rolledBack.Upstreams[0].Position != 0 || !rolledBack.Upstreams[0].Enabled ||
		rolledBack.Upstreams[1].UpstreamID != u1.ID || rolledBack.Upstreams[1].Weight != 4 || rolledBack.Upstreams[1].Position != 1 {
		t.Fatalf("rollback did not restore snapshot order/config: %+v", rolledBack)
	}
	revisions, err = st.ListPolicyRevisions(ctx, created.ID)
	if err != nil || len(revisions) != 4 || revisions[0].Revision != 4 {
		t.Fatalf("rollback must append revision 4 without deleting history: %+v, %v", revisions, err)
	}
	if len(revisions[0].Summary) == 0 || revisions[0].Summary[0] != "回滚到版本 2" || !hardeningSummaryHasChinese(revisions[0].Summary) {
		t.Fatalf("rollback summary = %+v, want prefix 回滚到版本 2 and Chinese details", revisions[0].Summary)
	}
	// Historical revisions remain immutable.
	againRev1, err := st.GetPolicyRevision(ctx, created.ID, 1)
	if err != nil || againRev1.Snapshot.Config.Adaptive.HalfLifeSeconds != 120 {
		t.Fatalf("historical revision mutated after rollback: %+v, %v", againRev1.Snapshot, err)
	}

	if _, err := st.GetPolicyRevision(ctx, created.ID, 999); err == nil || apperr.From(err).Code != apperr.NotFound || apperr.From(err).Message != "policy revision not found" {
		t.Fatalf("missing revision error = %v", err)
	}
	missingPolicyID := hardeningID(t)
	if _, err := st.ListPolicyRevisions(ctx, missingPolicyID); err == nil || apperr.From(err).Code != apperr.NotFound || apperr.From(err).Message != "policy not found" {
		t.Fatalf("list revisions for missing policy error = %v", err)
	}
	if _, err := st.GetPolicyRevision(ctx, missingPolicyID, 1); err == nil || apperr.From(err).Code != apperr.NotFound {
		t.Fatalf("get revision for missing policy error = %v", err)
	}
	if _, err := st.RollbackPolicy(ctx, created.ID, 999); err == nil || apperr.From(err).Code != apperr.NotFound {
		t.Fatalf("rollback missing revision error = %v", err)
	}
	hardeningRequireRevisionCount(t, st, created.ID, 4)
}

func TestHardeningPolicyFailedMutationsCreateNoRevision(t *testing.T) {
	st := testenv.Store(t)
	ctx := context.Background()
	suffix := hardeningID(t)

	u1 := createTestUpstream(t, st, testUpstreamInput("fail-u1-"+suffix, domain.OpenAIChat))
	u2 := createTestUpstream(t, st, testUpstreamInput("fail-u2-"+suffix, domain.OpenAIChat))
	policy := createTestPolicy(t, st, "fail-pol-"+suffix,
		domain.PolicyUpstreamBindingInput{UpstreamID: u1.ID, Enabled: true, Weight: 1},
		domain.PolicyUpstreamBindingInput{UpstreamID: u2.ID, Enabled: true, Weight: 1})

	dsEnabled, err := st.CreateDownstreamWithLimits(ctx, domain.DownstreamInput{
		Name: "ds-en-" + suffix, Enabled: true, PolicyID: policy.ID, RPM: 10, MaxConcurrency: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	dsDisabled, err := st.CreateDownstreamWithLimits(ctx, domain.DownstreamInput{
		Name: "ds-dis-" + suffix, Enabled: false, PolicyID: policy.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	baseInput := domain.PolicyInput{
		Name: policy.Name, Note: "should not persist", Enabled: false, Mode: domain.OrderFailover,
		Upstreams: hardeningEnabledMembers(u1.ID, u2.ID),
	}
	_, err = st.UpdatePolicy(ctx, policy.ID, baseInput)
	var refErr *store.PolicyReferenceError
	if !errors.As(err, &refErr) {
		t.Fatalf("disable referenced policy error = %v, want PolicyReferenceError", err)
	}
	if refErr.Kind != "disable" || apperr.From(err).Code != apperr.Conflict || len(refErr.Downstreams) != 1 || refErr.Downstreams[0].ID != dsEnabled.ID {
		t.Fatalf("disable reference error must list only enabled downstreams: %+v", refErr)
	}
	stillThere, err := st.GetPolicy(ctx, policy.ID)
	if err != nil || !stillThere.Enabled || stillThere.Note == "should not persist" {
		t.Fatalf("failed disable changed policy: %+v, %v", stillThere, err)
	}
	hardeningRequireRevisionCount(t, st, policy.ID, 1)

	badAttempts := baseInput
	badAttempts.Enabled = true
	badAttempts.Config = &domain.StrategyConfig{MaxAttempts: 33, RetryOn: domain.DefaultRetryConditions()}
	if _, err := st.UpdatePolicy(ctx, policy.ID, badAttempts); err == nil || apperr.From(err).Field != "config.max_attempts" || apperr.From(err).Code != apperr.InvalidRequest {
		t.Fatalf("max_attempts error = %v", err)
	}

	badUpstream := baseInput
	badUpstream.Enabled = true
	badUpstream.Upstreams = []domain.PolicyUpstreamBindingInput{{UpstreamID: "missing-upstream-" + suffix, Enabled: true, Weight: 1}}
	if _, err := st.UpdatePolicy(ctx, policy.ID, badUpstream); err == nil || apperr.From(err).Field != "upstreams[0].upstream_id" {
		t.Fatalf("nonexistent upstream error = %v", err)
	}
	hardeningRequireRevisionCount(t, st, policy.ID, 1)

	// Delete protection includes disabled referencing downstreams and Kind == "".
	err = st.DeletePolicy(ctx, policy.ID)
	refErr = nil
	if !errors.As(err, &refErr) || refErr.Kind != "" || apperr.From(err).Code != apperr.Conflict || len(refErr.Downstreams) != 2 {
		t.Fatalf("delete referenced policy error = %+v (%v)", refErr, err)
	}
	hardeningRequireRevisionCount(t, st, policy.ID, 1)

	// Disabling the enabled downstream releases the disable guard and writes revision 2.
	if _, err := st.UpdateDownstream(ctx, dsEnabled.ID, dsEnabled.Name, dsEnabled.Note, false, policy.ID); err != nil {
		t.Fatal(err)
	}
	disabledDetail, err := st.UpdatePolicy(ctx, policy.ID, baseInput)
	if err != nil || disabledDetail.Enabled {
		t.Fatalf("disable after releasing enabled reference = %+v, %v", disabledDetail, err)
	}
	hardeningRequireRevisionCount(t, st, policy.ID, 2)

	// Re-enable the policy (revision 3), then re-enable downstream and try to roll
	// back to revision 2 (a disabled-policy snapshot): rollback must fail atomically.
	reenable := baseInput
	reenable.Enabled = true
	if _, err := st.UpdatePolicy(ctx, policy.ID, reenable); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateDownstream(ctx, dsEnabled.ID, dsEnabled.Name, dsEnabled.Note, true, policy.ID); err != nil {
		t.Fatal(err)
	}
	_, err = st.RollbackPolicy(ctx, policy.ID, 2)
	refErr = nil
	if !errors.As(err, &refErr) || refErr.Kind != "disable" || apperr.From(err).Code != apperr.Conflict {
		t.Fatalf("rollback to disabled snapshot error = %v", err)
	}
	afterFailedRollback, err := st.GetPolicy(ctx, policy.ID)
	if err != nil || !afterFailedRollback.Enabled {
		t.Fatalf("failed rollback changed policy enabled state: %+v, %v", afterFailedRollback, err)
	}
	hardeningRequireRevisionCount(t, st, policy.ID, 3)

	// Clean up references and verify delete cascades policy state.
	if err := st.DeleteDownstream(ctx, dsEnabled.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteDownstream(ctx, dsDisabled.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeletePolicy(ctx, policy.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ListPolicyRevisions(ctx, policy.ID); err == nil || apperr.From(err).Code != apperr.NotFound {
		t.Fatalf("revisions must not be listed for deleted policy: %v", err)
	}
}

func TestHardeningConcurrentPolicyUpdatesSerializeRevisions(t *testing.T) {
	st := testenv.Store(t)
	ctx := context.Background()
	suffix := hardeningID(t)

	u1 := createTestUpstream(t, st, testUpstreamInput("conc-u1-"+suffix, domain.OpenAIChat))
	policy := createTestPolicy(t, st, "conc-pol-"+suffix,
		domain.PolicyUpstreamBindingInput{UpstreamID: u1.ID, Enabled: true, Weight: 1})

	const workers = 8
	notes := make([]string, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			note := fmt.Sprintf("并发备注-%d", index)
			detail, err := st.UpdatePolicy(context.Background(), policy.ID, domain.PolicyInput{
				Name: policy.Name, Note: note, Enabled: true, Mode: domain.OrderFailover,
				Upstreams: []domain.PolicyUpstreamBindingInput{{UpstreamID: u1.ID, Enabled: true, Weight: 1}},
			})
			if err == nil {
				notes[index] = detail.Note
			}
			errs[index] = err
		}(i)
	}
	wg.Wait()

	seenNotes := make(map[string]bool, workers)
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("concurrent update %d failed: %v", i, errs[i])
		}
		seenNotes[notes[i]] = true
	}
	if len(seenNotes) != workers {
		t.Fatalf("distinct committed notes = %d, want %d", len(seenNotes), workers)
	}

	revisions, err := st.ListPolicyRevisions(ctx, policy.ID)
	if err != nil || len(revisions) != workers+1 {
		t.Fatalf("serialized revisions count = %d, want %d (err=%v)", len(revisions), workers+1, err)
	}
	for index, revision := range revisions {
		wantRev := int64(workers + 1 - index)
		if revision.Revision != wantRev {
			t.Fatalf("revision[%d].Revision = %d, want %d (must be contiguous unique 1..%d)", index, revision.Revision, wantRev, workers+1)
		}
		if !hardeningSummaryHasChinese(revision.Summary) {
			t.Fatalf("revision %d summary not Chinese: %+v", revision.Revision, revision.Summary)
		}
	}
	finalPolicy, err := st.GetPolicy(ctx, policy.ID)
	if err != nil || !seenNotes[finalPolicy.Note] {
		t.Fatalf("final policy note %q is not one of committed notes %v: %v", finalPolicy.Note, seenNotes, err)
	}
}

func TestHardeningPolicyExportImportAndAtomicRollback(t *testing.T) {
	st := testenv.Store(t)
	ctx := context.Background()
	suffix := hardeningID(t)
	secret := "sk-live-export-secret-" + suffix

	upInput := testUpstreamInput("exp-orig-"+suffix, domain.OpenAIChat)
	upInput.APIKey = stringPointer(secret)
	orig, err := st.CreateUpstream(ctx, upInput)
	if err != nil {
		t.Fatal(err)
	}
	other := createTestUpstream(t, st, testUpstreamInput("exp-other-"+suffix, domain.OpenAIChat))
	thirdUp := createTestUpstream(t, st, testUpstreamInput("exp-third-"+suffix, domain.OpenAIChat))
	fourthUp := createTestUpstream(t, st, testUpstreamInput("exp-fourth-"+suffix, domain.OpenAIChat))

	cfg := &domain.StrategyConfig{MaxAttempts: 2, RetryOn: []domain.RetryCondition{domain.RetryTransport, domain.RetryStatus429}}
	policy, err := st.CreatePolicy(ctx, domain.PolicyInput{
		Name: "exp-pol-" + suffix, Note: "导出前备注", Enabled: true, Mode: domain.OrderFailover, Config: cfg,
		Upstreams: []domain.PolicyUpstreamBindingInput{{UpstreamID: orig.ID, Enabled: true, Weight: 4}},
	})
	if err != nil {
		t.Fatal(err)
	}

	exported, err := st.ExportPolicies(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if exported.Version != 1 || exported.ExportedAt.IsZero() || exported.Policies == nil {
		t.Fatalf("export envelope = %+v", exported)
	}
	if len(exported.Policies) != 1 || exported.Policies[0].Upstreams[0].UpstreamName != orig.Name ||
		exported.Policies[0].Upstreams[0].UpstreamID != orig.ID || exported.Policies[0].Upstreams[0].Weight != 4 ||
		exported.Policies[0].Upstreams[0].Enabled != true {
		t.Fatalf("export items = %+v", exported.Policies)
	}
	rawExport, err := json.Marshal(exported)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawExport), secret) || strings.Contains(string(rawExport), `"api_key"`) {
		t.Fatalf("export leaked api_key or secret: %s", rawExport)
	}
	if !strings.Contains(string(rawExport), `"upstream_name"`) {
		t.Fatalf("export missing upstream_name: %s", rawExport)
	}

	// 1. Name-first resolution overrides a stale foreign upstream_id; empty or
	// unknown upstream_name falls back to a valid local upstream_id.
	crossEnv := exported
	crossEnv.Policies = []domain.PolicyExportItem{{
		Name: "exp-cross-" + suffix, Note: "cross env", Enabled: true, Mode: domain.OrderFailover, Config: cfg,
		Upstreams: []domain.PolicyMemberExport{
			{UpstreamID: "stale-foreign-id-000", UpstreamName: orig.Name, Enabled: true, Weight: 4},
			{UpstreamID: other.ID, UpstreamName: thirdUp.Name, Enabled: true, Weight: 2},
			{UpstreamID: other.ID, UpstreamName: "", Enabled: true, Weight: 3},
			{UpstreamID: fourthUp.ID, UpstreamName: "unknown-up-name-xyz", Enabled: true, Weight: 6},
		},
	}}
	imported, details, err := st.ImportPolicies(ctx, crossEnv)
	if err != nil || imported != 1 || len(details) != 1 || details == nil {
		t.Fatalf("cross env import = %d, %+v, %v", imported, details, err)
	}
	members := details[0].Upstreams
	if len(members) != 4 || members[0].UpstreamID != orig.ID || members[1].UpstreamID != thirdUp.ID ||
		members[2].UpstreamID != other.ID || members[3].UpstreamID != fourthUp.ID ||
		members[0].Weight != 4 || members[1].Weight != 2 || members[2].Weight != 3 || members[3].Weight != 6 {
		t.Fatalf("upstream_name precedence / upstream_id fallback mismatch: %+v", members)
	}

	// Duplicate resolved upstream bindings follow the same ValidatePolicyInput rule
	// as CreatePolicy and roll back the whole import batch atomically.
	dupExport := domain.PolicyExport{Version: 1, ExportedAt: time.Now().UTC(), Policies: []domain.PolicyExportItem{
		{
			Name: "exp-dup-first-" + suffix, Enabled: true, Mode: domain.OrderFailover,
			Upstreams: []domain.PolicyMemberExport{{UpstreamName: orig.Name, Enabled: true, Weight: 1}},
		},
		{
			Name: "exp-dup-dup-" + suffix, Enabled: true, Mode: domain.OrderFailover,
			Upstreams: []domain.PolicyMemberExport{
				{UpstreamID: orig.ID, UpstreamName: orig.Name, Enabled: true, Weight: 1},
				{UpstreamID: "stale-id", UpstreamName: orig.Name, Enabled: true, Weight: 2},
			},
		},
	}}
	imported, details, err = st.ImportPolicies(ctx, dupExport)
	if err == nil || imported != 0 || details != nil || !strings.Contains(err.Error(), "upstream binding is duplicated") {
		t.Fatalf("duplicate upstream import must fail atomically: %d %+v %v", imported, details, err)
	}
	assertPolicyNamesAbsent(t, st, "exp-dup-first-"+suffix, "exp-dup-dup-"+suffix)

	// 2. Same-name import upserts in place and appends a revision.
	upsertExport := exported
	upsertExport.Policies = append([]domain.PolicyExportItem(nil), exported.Policies...)
	upsertExport.Policies[0].Note = "导入覆盖备注"
	upsertExport.Policies[0].Upstreams = []domain.PolicyMemberExport{{UpstreamName: orig.Name, Enabled: true, Weight: 9}}
	imported, details, err = st.ImportPolicies(ctx, upsertExport)
	if err != nil || imported != 1 || len(details) != 1 || details[0].ID != policy.ID || details[0].Note != "导入覆盖备注" ||
		details[0].Upstreams[0].Weight != 9 {
		t.Fatalf("same-name upsert = %d %+v %v", imported, details, err)
	}
	hardeningRequireRevisionCount(t, st, policy.ID, 2)

	// 3. Unknown upstream_name rejects before any write; neither item is persisted.
	beforeRevisions := countStoreRows(t, st, `SELECT count(*) FROM policy_revisions`)
	badNameExport := domain.PolicyExport{Version: 1, ExportedAt: time.Now().UTC(), Policies: []domain.PolicyExportItem{
		{
			Name: "imp-valid-a-" + suffix, Enabled: true, Mode: domain.OrderFailover,
			Upstreams: []domain.PolicyMemberExport{{UpstreamName: orig.Name, Enabled: true, Weight: 1}},
		},
		{
			Name: "imp-missing-b-" + suffix, Enabled: true, Mode: domain.OrderFailover,
			Upstreams: []domain.PolicyMemberExport{{UpstreamID: "ghost-id", UpstreamName: "missing-up-name-xyz", Enabled: true, Weight: 1}},
		},
	}}
	imported, details, err = st.ImportPolicies(ctx, badNameExport)
	if err == nil || imported != 0 || details != nil || apperr.From(err).Code != apperr.InvalidRequest ||
		apperr.From(err).Field != "policies" || !strings.Contains(apperr.From(err).Message, "missing-up-name-xyz") {
		t.Fatalf("unknown upstream import error = %d %v", imported, err)
	}
	assertPolicyNamesAbsent(t, st, "imp-valid-a-"+suffix, "imp-missing-b-"+suffix)
	if after := countStoreRows(t, st, `SELECT count(*) FROM policy_revisions`); after != beforeRevisions {
		t.Fatalf("failed import changed revision count: %d -> %d", beforeRevisions, after)
	}

	// 4. Mid-transaction validation failure rolls back the earlier item already
	// inserted inside the transaction.
	midTxExport := domain.PolicyExport{Version: 1, ExportedAt: time.Now().UTC(), Policies: []domain.PolicyExportItem{
		{
			Name: "imp-tx-first-" + suffix, Enabled: true, Mode: domain.OrderFailover,
			Upstreams: []domain.PolicyMemberExport{{UpstreamName: orig.Name, Enabled: true, Weight: 1}},
		},
		{
			Name: "imp-tx-second-" + suffix, Enabled: true, Mode: domain.SelectionOrder("bogus-mode"),
			Upstreams: []domain.PolicyMemberExport{{UpstreamName: orig.Name, Enabled: true, Weight: 1}},
		},
	}}
	imported, _, err = st.ImportPolicies(ctx, midTxExport)
	if err == nil || imported != 0 || apperr.From(err).Code != apperr.InvalidRequest || apperr.From(err).Field != "mode" {
		t.Fatalf("mid-tx invalid item error = %d %v", imported, err)
	}
	assertPolicyNamesAbsent(t, st, "imp-tx-first-"+suffix, "imp-tx-second-"+suffix)
	if after := countStoreRows(t, st, `SELECT count(*) FROM policy_revisions`); after != beforeRevisions {
		t.Fatalf("mid-tx rollback leaked revisions: %d -> %d", beforeRevisions, after)
	}

	// 5. Version and item-count boundaries.
	oneItem := []domain.PolicyExportItem{{
		Name: "imp-ver-" + suffix, Enabled: true, Mode: domain.OrderFailover,
		Upstreams: []domain.PolicyMemberExport{{UpstreamName: orig.Name, Enabled: true, Weight: 1}},
	}}
	for _, version := range []int{0, 2} {
		_, _, err := st.ImportPolicies(ctx, domain.PolicyExport{Version: version, Policies: oneItem})
		requireStoreError(t, err, apperr.InvalidRequest, "version")
	}
	_, _, err = st.ImportPolicies(ctx, domain.PolicyExport{Version: 1, Policies: []domain.PolicyExportItem{}})
	requireStoreError(t, err, apperr.InvalidRequest, "policies")
	tooMany := make([]domain.PolicyExportItem, 501)
	_, _, err = st.ImportPolicies(ctx, domain.PolicyExport{Version: 1, Policies: tooMany})
	requireStoreError(t, err, apperr.InvalidRequest, "policies")
	assertPolicyNamesAbsent(t, st, "imp-ver-"+suffix)
}

func assertPolicyNamesAbsent(t *testing.T, st *store.Store, names ...string) {
	t.Helper()
	summaries, err := st.ListPolicies(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	present := make(map[string]bool, len(summaries))
	for _, summary := range summaries {
		present[summary.Name] = true
	}
	for _, name := range names {
		if present[name] {
			t.Fatalf("policy %q unexpectedly persisted after failed atomic import", name)
		}
	}
}

func TestHardeningDownstreamLimitsAndPolicyBindingRules(t *testing.T) {
	st := testenv.Store(t)
	ctx := context.Background()
	suffix := hardeningID(t)

	u := createTestUpstream(t, st, testUpstreamInput("lim-u-"+suffix, domain.OpenAIChat))
	polOn := createTestPolicy(t, st, "lim-pol-on-"+suffix, domain.PolicyUpstreamBindingInput{UpstreamID: u.ID, Enabled: true, Weight: 1})
	polOff, err := st.CreatePolicy(ctx, domain.PolicyInput{
		Name: "lim-pol-off-" + suffix, Enabled: false, Mode: domain.OrderFailover,
		Upstreams: []domain.PolicyUpstreamBindingInput{{UpstreamID: u.ID, Enabled: true, Weight: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}

	d, err := st.CreateDownstreamWithLimits(ctx, domain.DownstreamInput{
		Name: "lim-ds-" + suffix, Note: "limits", Enabled: true, PolicyID: polOn.ID, RPM: 120, MaxConcurrency: 7,
	})
	if err != nil || d.RPM != 120 || d.MaxConcurrency != 7 {
		t.Fatalf("create with limits = %+v, %v", d, err)
	}
	got, err := st.GetDownstream(ctx, d.ID)
	if err != nil || got.RPM != 120 || got.MaxConcurrency != 7 {
		t.Fatalf("get persisted limits = %+v, %v", got, err)
	}

	// Legacy 5-arg UpdateDownstream must preserve RPM and MaxConcurrency.
	legacy, err := st.UpdateDownstream(ctx, d.ID, d.Name, "legacy note", true, polOn.ID)
	if err != nil || legacy.RPM != 120 || legacy.MaxConcurrency != 7 || legacy.Note != "legacy note" {
		t.Fatalf("legacy UpdateDownstream changed limits: %+v, %v", legacy, err)
	}

	updated, err := st.UpdateDownstreamWithLimits(ctx, d.ID, domain.DownstreamInput{
		Name: d.Name, Note: "limits 2", Enabled: true, PolicyID: polOn.ID, RPM: 300, MaxConcurrency: 15,
	})
	if err != nil || updated.RPM != 300 || updated.MaxConcurrency != 15 {
		t.Fatalf("update with limits = %+v, %v", updated, err)
	}

	// Boundary values are accepted.
	for _, pair := range [][2]int{{0, 0}, {1_000_000, 100_000}} {
		if _, err := st.UpdateDownstreamWithLimits(ctx, d.ID, domain.DownstreamInput{
			Name: d.Name, Enabled: true, PolicyID: polOn.ID, RPM: pair[0], MaxConcurrency: pair[1],
		}); err != nil {
			t.Fatalf("boundary limits %v rejected: %v", pair, err)
		}
	}

	for _, pair := range [][2]int{{-1, 0}, {1_000_001, 0}, {0, -1}, {0, 100_001}} {
		_, err := st.CreateDownstreamWithLimits(ctx, domain.DownstreamInput{
			Name: "lim-bad-" + hardeningID(t), Enabled: true, PolicyID: polOn.ID, RPM: pair[0], MaxConcurrency: pair[1],
		})
		wantField := "rpm"
		if pair[1] != 0 {
			wantField = "max_concurrency"
		}
		requireStoreError(t, err, apperr.InvalidRequest, wantField)

		_, err = st.UpdateDownstreamWithLimits(ctx, d.ID, domain.DownstreamInput{
			Name: d.Name, Enabled: true, PolicyID: polOn.ID, RPM: pair[0], MaxConcurrency: pair[1],
		})
		requireStoreError(t, err, apperr.InvalidRequest, wantField)
	}

	// Nonexistent policy -> 400 policy_id.
	_, err = st.CreateDownstreamWithLimits(ctx, domain.DownstreamInput{
		Name: "lim-nopol-" + suffix, Enabled: true, PolicyID: "missing-policy-" + suffix,
	})
	requireStoreError(t, err, apperr.InvalidRequest, "policy_id")

	// Disabled policy binding: Enabled:true -> 409 policy_id; Enabled:false -> allowed.
	_, err = st.CreateDownstreamWithLimits(ctx, domain.DownstreamInput{
		Name: "lim-off-en-" + suffix, Enabled: true, PolicyID: polOff.ID,
	})
	requireStoreError(t, err, apperr.Conflict, "policy_id")

	dOff, err := st.CreateDownstreamWithLimits(ctx, domain.DownstreamInput{
		Name: "lim-off-dis-" + suffix, Enabled: false, PolicyID: polOff.ID,
	})
	if err != nil {
		t.Fatalf("draft disabled downstream on disabled policy must be allowed: %v", err)
	}
	_, err = st.UpdateDownstreamWithLimits(ctx, dOff.ID, domain.DownstreamInput{
		Name: dOff.Name, Enabled: true, PolicyID: polOff.ID,
	})
	requireStoreError(t, err, apperr.Conflict, "policy_id")
	_, err = st.UpdateDownstream(ctx, dOff.ID, dOff.Name, dOff.Note, true, polOff.ID)
	requireStoreError(t, err, apperr.Conflict, "policy_id")

	// Enabled downstream cannot be rebound to a disabled policy unless disabled.
	_, err = st.UpdateDownstreamWithLimits(ctx, d.ID, domain.DownstreamInput{
		Name: d.Name, Enabled: true, PolicyID: polOff.ID, RPM: 10, MaxConcurrency: 1,
	})
	requireStoreError(t, err, apperr.Conflict, "policy_id")

	// Duplicate names -> 409 field name; invalid characters -> 400 field name.
	otherDS, err := st.CreateDownstream(ctx, "lim-other-"+suffix, "", true, polOn.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.CreateDownstreamWithLimits(ctx, domain.DownstreamInput{
		Name: d.Name, Enabled: true, PolicyID: polOn.ID,
	})
	requireStoreError(t, err, apperr.Conflict, "name")
	_, err = st.UpdateDownstreamWithLimits(ctx, otherDS.ID, domain.DownstreamInput{
		Name: d.Name, Enabled: true, PolicyID: polOn.ID,
	})
	requireStoreError(t, err, apperr.Conflict, "name")
	_, err = st.CreateDownstreamWithLimits(ctx, domain.DownstreamInput{
		Name: "bad downstream space", Enabled: false, PolicyID: polOn.ID,
	})
	requireStoreError(t, err, apperr.InvalidRequest, "name")

	// Missing downstream IDs -> 404 downstream not found.
	missingID := "missing-ds-" + suffix
	_, err = st.UpdateDownstreamWithLimits(ctx, missingID, domain.DownstreamInput{
		Name: "lim-new-" + suffix, Enabled: false, PolicyID: polOn.ID,
	})
	requireStoreError(t, err, apperr.NotFound, "")
	if apperr.From(err).Message != "downstream not found" {
		t.Fatalf("missing downstream message = %q", apperr.From(err).Message)
	}
	_, err = st.UpdateDownstream(ctx, missingID, "lim-new2-"+suffix, "", false, polOn.ID)
	requireStoreError(t, err, apperr.NotFound, "")
}
