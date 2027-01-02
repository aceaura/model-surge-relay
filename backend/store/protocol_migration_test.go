package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/router"
	"github.com/aceaura/model-surge-relay/backend/settings"
	"github.com/aceaura/model-surge-relay/backend/store"
)

// Covers task 7.3: a database created before compat_report / upstream_auto_check /
// upstream_check_timeout_seconds already holding a legacy mixed policy.
func TestPreFeatureSchemaMigrationKeepsMixedPolicyAndSeedsSettingsDefaults(t *testing.T) {
	ctx := context.Background()
	admin, dsn, quoted := legacySchema(t, "sameproto_mig")

	st, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("initial open on clean legacy schema: %v", err)
	}
	c1, err := st.CreateUpstream(ctx, testUpstreamInput("mig-chat", domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}
	a1, err := st.CreateUpstream(ctx, testUpstreamInput("mig-anth", domain.Anthropic))
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.CreatePolicy(ctx, domain.PolicyInput{Name: "mig-mixed", Enabled: true, Mode: domain.OrderFailover,
		Upstreams: membersOf(c1.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Pool().Exec(ctx, `INSERT INTO policy_upstreams (policy_id, upstream_id, enabled, weight, position)
		VALUES ($1, $2, TRUE, 1, 2)`, p.ID, a1.ID); err != nil {
		t.Fatal(err)
	}
	down, err := st.CreateDownstream(ctx, "mig.public", "", true, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Emulate the legacy capture toggle column so the old row insert below works.
	if _, err := st.Pool().Exec(ctx, `ALTER TABLE system_settings ADD COLUMN IF NOT EXISTS capture_bodies BOOLEAN NOT NULL DEFAULT false`); err != nil {
		t.Fatalf("add legacy capture column: %v", err)
	}
	if _, err := st.Pool().Exec(ctx, `INSERT INTO system_settings
		(id, gateway_key, cooldown_threshold, cooldown_duration_seconds,
		 response_header_timeout_seconds, stream_idle_timeout_seconds, capture_bodies, updated_at)
		VALUES (1, 'legacy-gateway-key', 3, 60, 60, 120, false, now())
		ON CONFLICT (id) DO UPDATE SET gateway_key = EXCLUDED.gateway_key`); err != nil {
		t.Fatalf("insert legacy settings row: %v", err)
	}
	_ = st.Close()

	// Strip the new columns to emulate the pre-upgrade schema.
	if _, err := admin.Exec(ctx, `SET search_path TO `+quoted); err != nil {
		t.Fatal(err)
	}
	for _, ddl := range []string{
		`ALTER TABLE upstreams DROP COLUMN IF EXISTS compat_report`,
		`ALTER TABLE system_settings DROP COLUMN IF EXISTS upstream_auto_check`,
		`ALTER TABLE system_settings DROP COLUMN IF EXISTS upstream_check_timeout_seconds`,
		`ALTER TABLE system_settings ADD COLUMN IF NOT EXISTS log_retention_days INT NOT NULL DEFAULT 7`,
	} {
		if _, err := admin.Exec(ctx, ddl); err != nil {
			t.Fatalf("drop new column (%s): %v", ddl, err)
		}
	}

	migrated, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("migration on pre-feature schema failed: %v", err)
	}
	defer migrated.Close()

	gotUp, err := migrated.GetUpstream(ctx, c1.ID)
	if err != nil || gotUp.CompatReport != nil {
		t.Fatalf("migrated upstream compat_report must default to nil, got %+v err=%v", gotUp.CompatReport, err)
	}
	repo := settings.NewRepo(migrated.Pool())
	s, err := repo.Get(ctx)
	if err != nil {
		t.Fatalf("settings Get after migration: %v", err)
	}
	if !s.UpstreamAutoCheck || s.UpstreamCheckTimeout != 15*time.Second {
		t.Fatalf("migrated settings defaults = auto:%v timeout:%v, want true/15s", s.UpstreamAutoCheck, s.UpstreamCheckTimeout)
	}
	var retentionCols int
	if err := migrated.Pool().QueryRow(ctx, `SELECT COUNT(*) FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = 'system_settings' AND column_name = 'log_retention_days'`).Scan(&retentionCols); err != nil {
		t.Fatal(err)
	}
	if retentionCols != 0 {
		t.Fatal("migration must drop the legacy log_retention_days column")
	}
	var captureCols int
	if err := migrated.Pool().QueryRow(ctx, `SELECT COUNT(*) FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = 'system_settings' AND column_name = 'capture_bodies'`).Scan(&captureCols); err != nil {
		t.Fatal(err)
	}
	if captureCols != 0 {
		t.Fatal("migration must drop the legacy capture_bodies column")
	}

	gotPol, err := migrated.GetPolicy(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !gotPol.ProtocolMixed || len(gotPol.Upstreams) != 2 {
		t.Fatalf("legacy mixed policy was not preserved: len=%d mixed=%v", len(gotPol.Upstreams), gotPol.ProtocolMixed)
	}
	mixedList, err := migrated.ListMixedProtocolPolicies(ctx)
	if err != nil || len(mixedList) != 1 || mixedList[0].ID != p.ID {
		t.Fatalf("ListMixedProtocolPolicies = %+v err=%v", mixedList, err)
	}

	// Routing remains strictly protocol-matched on the migrated legacy policy.
	route, err := migrated.Route(ctx, down.Name)
	if err != nil {
		t.Fatal(err)
	}
	selChat := router.Select(route, map[string]domain.Runtime{}, domain.OpenAIChat, nil, router.SelectionOptions{})
	if len(selChat.Candidates) != 1 || selChat.Candidates[0].Upstream.ID != c1.ID {
		t.Fatalf("migrated legacy policy chat selection = %+v", selChat.Candidates)
	}
	selResp := router.Select(route, map[string]domain.Runtime{}, domain.OpenAIResponses, nil, router.SelectionOptions{})
	if len(selResp.Candidates) != 0 {
		t.Fatalf("migrated legacy policy responses selection should be empty, got %d", len(selResp.Candidates))
	}
}
