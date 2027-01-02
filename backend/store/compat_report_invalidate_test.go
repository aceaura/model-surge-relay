package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestUpdateUpstreamInvalidatesCompatReportWhenProbeTargetChanges(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	u := createTestUpstream(t, st, testUpstreamInput("compat-inv", domain.OpenAIChat))
	rep := domain.CompatibilityReport{
		CheckedAt: time.Now().UTC(), OverallStatus: domain.CompatOverallCompatible, Protocol: domain.OpenAIChat,
		Endpoint: u.BaseURL, Summary: "ok", Source: "manual",
		Items: []domain.CompatibilityItem{{Name: "response_schema", Status: domain.CompatItemPass}},
	}
	if err := st.SaveUpstreamCompatibilityReport(ctx, u.ID, rep); err != nil {
		t.Fatal(err)
	}

	inputFrom := func(up domain.Upstream) domain.UpstreamInput {
		key := up.APIKey
		return domain.UpstreamInput{
			Name: up.Name, Protocol: up.Protocol, BaseURL: up.BaseURL, APIKey: &key,
			NativeModel: up.NativeModel, EffortFormat: up.EffortFormat, EffortIn: up.EffortIn, EffortOff: up.EffortOff,
			Headers: up.Headers, Defaults: up.Defaults, Overrides: up.Overrides, Efforts: up.Efforts,
			EffortBudgets: up.EffortBudgets, EffortEnabled: up.EffortEnabled,
			Capabilities: up.Capabilities, Strip: up.Strip, Routing: up.Routing, Logo: up.Logo, Enabled: up.Enabled,
		}
	}

	got, err := st.GetUpstream(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Cosmetic rename only -> report remains valid.
	renamed := inputFrom(got)
	renamed.Name = got.Name + "-renamed"
	got2, err := st.UpdateUpstream(ctx, u.ID, renamed)
	if err != nil {
		t.Fatal(err)
	}
	if got2.CompatReport == nil {
		t.Fatal("renaming upstream must not invalidate compat_report")
	}

	// Changing native_model changes what was probed -> must invalidate old report.
	changedModel := inputFrom(got2)
	changedModel.NativeModel = got2.NativeModel + "-v2"
	got3, err := st.UpdateUpstream(ctx, u.ID, changedModel)
	if err != nil {
		t.Fatal(err)
	}
	if got3.CompatReport != nil {
		t.Fatalf("native_model change must clear stale compat_report, got %+v", got3.CompatReport.OverallStatus)
	}
}
