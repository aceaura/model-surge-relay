package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/router"
)

func requireGuardField(t *testing.T, err error, field string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected invalid_request field=%s, got nil", field)
	}
	got := apperr.From(err)
	if got.Code != apperr.InvalidRequest || got.Field != field {
		t.Fatalf("err = %+v, want invalid_request field=%s", got, field)
	}
}

func membersOf(ids ...string) []domain.PolicyUpstreamBindingInput {
	out := make([]domain.PolicyUpstreamBindingInput, 0, len(ids))
	for _, id := range ids {
		out = append(out, domain.PolicyUpstreamBindingInput{UpstreamID: id, Enabled: true, Weight: 1})
	}
	return out
}

func TestPolicySingleProtocolCreateUpdateAndReadFields(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	c1 := createTestUpstream(t, st, testUpstreamInput("chat-one", domain.OpenAIChat))
	c2 := createTestUpstream(t, st, testUpstreamInput("chat-two", domain.OpenAIChat))
	a1 := createTestUpstream(t, st, testUpstreamInput("claude-one", domain.Anthropic))

	_, err := st.CreatePolicy(ctx, domain.PolicyInput{Name: "mixed-create", Enabled: true, Mode: domain.OrderFailover,
		Upstreams: membersOf(c1.ID, a1.ID)})
	requireGuardField(t, err, "upstreams")
	if got := apperr.From(err); !strings.Contains(got.Message, "chat_completions") || !strings.Contains(got.Message, "anthropic") ||
		!strings.Contains(got.Message, "chat-one") || !strings.Contains(got.Message, "claude-one") {
		t.Fatalf("mixed error message should list protocols and upstream names: %s", got.Message)
	}
	if n := countStoreRows(t, st, `SELECT count(*) FROM policies WHERE name = 'mixed-create'`); n != 0 {
		t.Fatalf("failed mixed create left %d policy rows", n)
	}

	single, err := st.CreatePolicy(ctx, domain.PolicyInput{Name: "chat-only", Enabled: true, Mode: domain.OrderFailover,
		Upstreams: membersOf(c1.ID, c2.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if single.Protocol != domain.OpenAIChat || single.ProtocolMixed {
		t.Fatalf("single policy protocol fields = %s mixed=%v", single.Protocol, single.ProtocolMixed)
	}
	if single.Read().Protocol != domain.OpenAIChat || single.Read().ProtocolMixed {
		t.Fatalf("Read() protocol fields = %s mixed=%v", single.Read().Protocol, single.Read().ProtocolMixed)
	}

	emptyDisabled, err := st.CreatePolicy(ctx, domain.PolicyInput{Name: "empty-disabled", Enabled: false, Mode: domain.OrderFailover})
	if err != nil {
		t.Fatal(err)
	}
	if emptyDisabled.Protocol != "" || emptyDisabled.ProtocolMixed {
		t.Fatalf("empty policy must have empty protocol and mixed=false: %+v", emptyDisabled.Policy)
	}

	_, err = st.UpdatePolicy(ctx, single.ID, domain.PolicyInput{Name: "chat-only", Enabled: true, Mode: domain.OrderFailover,
		Upstreams: membersOf(c2.ID, a1.ID)})
	requireGuardField(t, err, "upstreams")

	// Simulate a legacy mixed row from before the constraint by direct SQL.
	if _, err := st.Pool().Exec(ctx, `INSERT INTO policy_upstreams (policy_id, upstream_id, enabled, weight, position)
		VALUES ($1, $2, TRUE, 1, 99)`, single.ID, a1.ID); err != nil {
		t.Fatal(err)
	}
	legacy, err := st.GetPolicy(ctx, single.ID)
	if err != nil {
		t.Fatal(err)
	}
	if legacy.Protocol != "" || !legacy.ProtocolMixed {
		t.Fatalf("legacy mixed detail fields = %q mixed=%v, want \"\" mixed=true", legacy.Protocol, legacy.ProtocolMixed)
	}
	summaries, err := st.ListPolicies(ctx)
	if err != nil {
		t.Fatal(err)
	}
	foundLegacy := false
	for _, s := range summaries {
		switch s.ID {
		case single.ID:
			foundLegacy = true
			if s.Protocol != "" || !s.ProtocolMixed {
				t.Fatalf("legacy ListPolicies fields = %q mixed=%v", s.Protocol, s.ProtocolMixed)
			}
		case emptyDisabled.ID:
			if s.Protocol != "" || s.ProtocolMixed {
				t.Fatalf("empty ListPolicies fields = %q mixed=%v", s.Protocol, s.ProtocolMixed)
			}
		}
	}
	if !foundLegacy {
		t.Fatal("ListPolicies missing legacy policy")
	}

	// Next normal UpdatePolicy with unchanged mixed set must be blocked (3.4).
	_, err = st.UpdatePolicy(ctx, single.ID, domain.PolicyInput{Name: "chat-only", Enabled: true, Mode: domain.OrderFailover,
		Upstreams: membersOf(c1.ID, c2.ID, a1.ID)})
	requireGuardField(t, err, "upstreams")

	// Converging to one protocol is accepted and clears protocol_mixed.
	_, err = st.UpdatePolicy(ctx, single.ID, domain.PolicyInput{Name: "chat-only", Enabled: true, Mode: domain.OrderFailover,
		Upstreams: membersOf(c1.ID, a1.ID)})
	requireGuardField(t, err, "upstreams")

	// c1 chat + c2 chat converges.
	converged, err := st.UpdatePolicy(ctx, single.ID, domain.PolicyInput{Name: "chat-only", Enabled: true, Mode: domain.OrderFailover,
		Upstreams: membersOf(c1.ID, c2.ID)})
	if err != nil || converged.ProtocolMixed || converged.Protocol != domain.OpenAIChat {
		t.Fatalf("converge update failed: %+v err=%v", converged, err)
	}
}

func TestLegacyMixedPolicyRoutingOnlyMatchesInboundProtocol(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	chat := createTestUpstream(t, st, testUpstreamInput("route-chat", domain.OpenAIChat))
	anth := createTestUpstream(t, st, testUpstreamInput("route-anth", domain.Anthropic))
	policy, err := st.CreatePolicy(ctx, domain.PolicyInput{Name: "legacy-route-mix", Enabled: true, Mode: domain.OrderFailover,
		Upstreams: membersOf(chat.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Pool().Exec(ctx, `INSERT INTO policy_upstreams (policy_id, upstream_id, enabled, weight, position)
		VALUES ($1, $2, TRUE, 1, 1)`, policy.ID, anth.ID); err != nil {
		t.Fatal(err)
	}
	downstream, err := st.CreateDownstream(ctx, "legacy.route", "", true, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	route, err := st.Route(ctx, downstream.Name)
	if err != nil {
		t.Fatal(err)
	}
	selChat := router.Select(route, map[string]domain.Runtime{}, domain.OpenAIChat, nil, router.SelectionOptions{})
	if len(selChat.Candidates) != 1 || selChat.Candidates[0].Upstream.ID != chat.ID {
		t.Fatalf("chat selection on legacy mixed policy = %+v", selChat.Candidates)
	}
	selAnth := router.Select(route, map[string]domain.Runtime{}, domain.Anthropic, nil, router.SelectionOptions{})
	if len(selAnth.Candidates) != 1 || selAnth.Candidates[0].Upstream.ID != anth.ID {
		t.Fatalf("anthropic selection on legacy mixed policy = %+v", selAnth.Candidates)
	}
	selResp := router.Select(route, map[string]domain.Runtime{}, domain.OpenAIResponses, nil, router.SelectionOptions{})
	if len(selResp.Candidates) != 0 {
		t.Fatalf("responses selection must have zero matching candidates, got %d", len(selResp.Candidates))
	}
}

func TestUpstreamProtocolChangeGuardAndConvergence(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	chatA := createTestUpstream(t, st, testUpstreamInput("ca", domain.OpenAIChat))
	chatB := createTestUpstream(t, st, testUpstreamInput("cb", domain.OpenAIChat))
	anthA := createTestUpstream(t, st, testUpstreamInput("aa", domain.Anthropic))

	policy, err := st.CreatePolicy(ctx, domain.PolicyInput{Name: "protected-policy", Enabled: true, Mode: domain.OrderFailover,
		Upstreams: membersOf(chatA.ID, chatB.ID)})
	if err != nil {
		t.Fatal(err)
	}
	toAnth := testUpstreamInput("ca", domain.Anthropic)
	_, err = st.UpdateUpstream(ctx, chatA.ID, toAnth)
	requireGuardField(t, err, "protocol")
	if got := apperr.From(err); !strings.Contains(got.Message, "protected-policy") {
		t.Fatalf("protocol conflict message should name policy: %s", got.Message)
	}
	unchanged, _ := st.GetUpstream(ctx, chatA.ID)
	if unchanged.Protocol != domain.OpenAIChat {
		t.Fatalf("rejected protocol change persisted: %s", unchanged.Protocol)
	}

	// Change chatB to anthropic is rejected while chatA is chat.
	_, err = st.UpdateUpstream(ctx, chatB.ID, testUpstreamInput("cb", domain.Anthropic))
	requireGuardField(t, err, "protocol")

	// Multi-step converging edits through upstream protocol change when each
	// policy keeps one protocol: remove chatB from policy first then change both.
	if _, err := st.UpdatePolicy(ctx, policy.ID, domain.PolicyInput{Name: "protected-policy", Enabled: true, Mode: domain.OrderFailover,
		Upstreams: membersOf(chatA.ID)}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateUpstream(ctx, chatA.ID, testUpstreamInput("ca", domain.Anthropic)); err != nil {
		t.Fatalf("single-member policy protocol migration must be allowed: %v", err)
	}

	// Legacy mixed policy converged via upstream protocol fix (3.1): anthA + a
	// chat upstream in legacy mixed policy -> flip the chat one to anthropic.
	mixedHost, err := st.CreatePolicy(ctx, domain.PolicyInput{Name: "legacy-fix", Enabled: true, Mode: domain.OrderFailover,
		Upstreams: membersOf(anthA.ID)})
	if err != nil {
		t.Fatal(err)
	}
	chatC := createTestUpstream(t, st, testUpstreamInput("cc", domain.OpenAIChat))
	if _, err := st.Pool().Exec(ctx, `INSERT INTO policy_upstreams (policy_id, upstream_id, enabled, weight, position)
		VALUES ($1, $2, TRUE, 1, 2)`, mixedHost.ID, chatC.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateUpstream(ctx, chatC.ID, testUpstreamInput("cc", domain.Anthropic)); err != nil {
		t.Fatalf("flipping misconfigured member to match siblings must be allowed: %v", err)
	}
	fixed, _ := st.GetPolicy(ctx, mixedHost.ID)
	if fixed.ProtocolMixed || fixed.Protocol != domain.Anthropic {
		t.Fatalf("expected fixed policy single anthropic, got protocol=%s mixed=%v", fixed.Protocol, fixed.ProtocolMixed)
	}
}

func TestRollbackAndImportMixedRejectedAtomically(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	c1 := createTestUpstream(t, st, testUpstreamInput("imp-c1", domain.OpenAIChat))
	c2 := createTestUpstream(t, st, testUpstreamInput("imp-c2", domain.OpenAIChat))
	a1 := createTestUpstream(t, st, testUpstreamInput("imp-a1", domain.Anthropic))

	policy, err := st.CreatePolicy(ctx, domain.PolicyInput{Name: "rollback-target", Enabled: true, Mode: domain.OrderFailover,
		Upstreams: membersOf(c1.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdatePolicy(ctx, policy.ID, domain.PolicyInput{Name: "rollback-target", Enabled: true, Mode: domain.OrderFailover,
		Upstreams: membersOf(c1.ID, c2.ID)}); err != nil {
		t.Fatal(err)
	}
	revisions, err := st.ListPolicyRevisions(ctx, policy.ID)
	if err != nil || len(revisions) < 2 {
		t.Fatalf("revisions=%d err=%v", len(revisions), err)
	}
	// Inject mixed snapshot into an older revision via SQL to emulate pre-constraint history.
	mixedSnap, _ := json.Marshal(domain.PolicyInput{Name: "rollback-target", Enabled: true, Mode: domain.OrderFailover,
		Upstreams: membersOf(c1.ID, a1.ID)})
	if _, err := st.Pool().Exec(ctx, `UPDATE policy_revisions SET snapshot = $1::jsonb WHERE policy_id = $2 AND revision = 1`, string(mixedSnap), policy.ID); err != nil {
		t.Fatal(err)
	}
	revBefore := countStoreRows(t, st, `SELECT count(*) FROM policy_revisions WHERE policy_id = $1`, policy.ID)
	_, err = st.RollbackPolicy(ctx, policy.ID, 1)
	requireGuardField(t, err, "upstreams")
	if after := countStoreRows(t, st, `SELECT count(*) FROM policy_revisions WHERE policy_id = $1`, policy.ID); after != revBefore {
		t.Fatalf("failed rollback wrote a revision (%d -> %d)", revBefore, after)
	}

	// Import: item 1 valid (would create new policy), item 2 mixed -> entire import rolls back.
	export := domain.PolicyExport{Version: 1, Policies: []domain.PolicyExportItem{
		{Name: "import-good-first", Enabled: true, Mode: domain.OrderFailover, Upstreams: []domain.PolicyMemberExport{
			{UpstreamID: c1.ID, UpstreamName: c1.Name, Enabled: true, Weight: 1}}},
		{Name: "import-bad-mixed", Enabled: true, Mode: domain.OrderFailover, Upstreams: []domain.PolicyMemberExport{
			{UpstreamID: c1.ID, UpstreamName: c1.Name, Enabled: true, Weight: 1},
			{UpstreamID: a1.ID, UpstreamName: a1.Name, Enabled: true, Weight: 1}}},
	}}
	_, _, err = st.ImportPolicies(ctx, export)
	requireGuardField(t, err, "upstreams")
	if n := countStoreRows(t, st, `SELECT count(*) FROM policies WHERE name = 'import-good-first'`); n != 0 {
		t.Fatalf("import was not atomic: good item persisted (%d rows)", n)
	}
}

func TestConcurrentProtocolChangeAndMembershipNeverCommitMixedPolicy(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	u1 := createTestUpstream(t, st, testUpstreamInput("conc-1", domain.OpenAIChat))
	u2 := createTestUpstream(t, st, testUpstreamInput("conc-2", domain.OpenAIChat))
	u3 := createTestUpstream(t, st, testUpstreamInput("conc-3", domain.Anthropic))
	policy, err := st.CreatePolicy(ctx, domain.PolicyInput{Name: "conc-policy", Enabled: true, Mode: domain.OrderFailover,
		Upstreams: membersOf(u1.ID, u2.ID)})
	if err != nil {
		t.Fatal(err)
	}

	errCh := make(chan error, 400)
	var wg sync.WaitGroup
	for round := 0; round < 15; round++ {
		chatSet := [][]string{{u1.ID, u2.ID}, {u2.ID, u3.ID}, {u1.ID}, {u1.ID, u2.ID}}[round%4]
		flipProtocol := domain.OpenAIChat
		if round%2 == 1 {
			flipProtocol = domain.Anthropic
		}
		wg.Add(2)
		go func(proto domain.Protocol) {
			defer wg.Done()
			_, err := st.UpdateUpstream(context.Background(), u1.ID, testUpstreamInput("conc-1", proto))
			errCh <- err
		}(flipProtocol)
		go func(members []domain.PolicyUpstreamBindingInput) {
			defer wg.Done()
			_, err := st.UpdatePolicy(context.Background(), policy.ID, domain.PolicyInput{
				Name: "conc-policy", Enabled: true, Mode: domain.OrderFailover, Upstreams: members})
			errCh <- err
		}(membersOf(chatSet...))
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err == nil || apperr.From(err).Code == apperr.InvalidRequest {
			continue
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "40P01" {
			t.Fatalf("deadlock detected during concurrent P/U edits: %v", err)
		}
	}

	var mixedCount int
	if err := st.Pool().QueryRow(ctx, `SELECT count(*) FROM policies p WHERE
		(SELECT COUNT(DISTINCT u.protocol) FROM policy_upstreams pu JOIN upstreams u ON u.id = pu.upstream_id WHERE pu.policy_id = p.id) > 1`).Scan(&mixedCount); err != nil {
		t.Fatal(err)
	}
	if mixedCount != 0 {
		t.Fatalf("concurrent stress left %d mixed-protocol policies", mixedCount)
	}
}

func TestSaveUpstreamCompatibilityReportDoesNotTouchUpdatedAt(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	u := createTestUpstream(t, st, testUpstreamInput("compat-save", domain.OpenAIChat))
	if u.CompatReport != nil {
		t.Fatal("new upstream must have nil CompatReport from '{}' default")
	}
	rep := domain.CompatibilityReport{
		CheckedAt: time.Now().UTC(), OverallStatus: domain.CompatOverallCompatible, Protocol: domain.OpenAIChat,
		Endpoint: "https://example.test/v1/chat/completions", Summary: "ok", Source: "manual",
		Items: []domain.CompatibilityItem{{Name: "response_schema", Status: domain.CompatItemPass}},
	}
	if err := st.SaveUpstreamCompatibilityReport(ctx, u.ID, rep); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetUpstream(ctx, u.ID)
	if err != nil || got.CompatReport == nil || got.CompatReport.OverallStatus != domain.CompatOverallCompatible || len(got.CompatReport.Items) != 1 {
		t.Fatalf("reloaded compat report = %+v err=%v", got.CompatReport, err)
	}
	if !got.UpdatedAt.Equal(u.UpdatedAt) {
		t.Fatalf("compat_report save modified updated_at: %v -> %v", u.UpdatedAt, got.UpdatedAt)
	}
	gotRead := got.Read()
	gotRead.CompatReport.Items[0].Status = domain.CompatItemFail
	if got.CompatReport.Items[0].Status != domain.CompatItemPass {
		t.Fatal("Upstream.Read() must deep copy CompatReport Items")
	}
	if err := st.SaveUpstreamCompatibilityReport(ctx, "missing-id", rep); apperr.From(err).Code != apperr.NotFound {
		t.Fatalf("missing upstream report save err = %v, want not_found", err)
	}
}
