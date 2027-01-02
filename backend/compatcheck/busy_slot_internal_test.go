package compatcheck

import (
	"context"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

type busyStubStore struct {
	u         domain.Upstream
	saved     int
	saveLocks bool
}

func (s *busyStubStore) GetUpstream(ctx context.Context, id string) (domain.Upstream, error) {
	return s.u, nil
}

func (s *busyStubStore) SaveUpstreamCompatibilityReport(ctx context.Context, id string, report domain.CompatibilityReport) error {
	s.saved++
	return nil
}

func TestProbeSemQueueTimeoutClassifiedBusyAndNotPersisted(t *testing.T) {
	st := &busyStubStore{u: domain.Upstream{
		ID: "u-busy", Name: "busy", Protocol: domain.OpenAIChat,
		BaseURL: "http://127.0.0.1:1", APIKey: "k", NativeModel: "m", Enabled: true,
	}}
	r := NewRunner(st, nil)
	for i := 0; i < maxConcurrency; i++ {
		r.sem <- struct{}{}
	}
	defer func() {
		for i := 0; i < maxConcurrency; i++ {
			<-r.sem
		}
	}()

	rep, err := r.CheckSaved(context.Background(), "u-busy", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	if rep.OverallStatus != domain.CompatOverallBusy {
		t.Fatalf("local sem queue timeout overall = %q, want %q (must not misreport as network unreachable)", rep.OverallStatus, domain.CompatOverallBusy)
	}
	if st.saved != 0 {
		t.Fatalf("busy queue-timeout report overwrote stored compatibility report (%d saves), want 0 saves", st.saved)
	}
	for _, item := range rep.Items {
		if item.Status == domain.CompatItemFail {
			t.Fatalf("item %s marked fail without any HTTP request sent", item.Name)
		}
	}
}
