package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/runtime"
)

func TestOldCredentialInflightSuccessDoesNotClearNewCredentialCooldown(t *testing.T) {
	f := newFixture(t, 1)
	started := make(chan struct{})
	release := make(chan struct{})
	upstreamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer upstreamSrv.Close()

	d := draft("rot-key", upstreamSrv.URL, domain.OpenAIChat)
	d.APIKey = stringPointer("sk-old-key-value")
	_, members := f.route(t, d)
	upID := members[0].ID

	type callRes struct{ code int }
	done := make(chan callRes, 1)
	go func() { done <- callRes{f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`).Code} }()
	<-started

	// Simulate credential rotation: new key fp-new is recorded in PG/local state
	// and is in cooldown while the old key's slow request is still in flight.
	fpNew := domain.CredentialFingerprint("sk-new-key-value")
	f.runtime.NoteCredentialChanged(upID, fpNew)
	if _, err := f.runtime.RecordFailureWithContext(context.Background(), upID, domain.Usage{}, domain.AttemptMetrics{}, nil, true,
		runtime.FailureContext{Reason: runtime.CooldownReasonRateLimit, CredentialFP: fpNew}); err != nil {
		t.Fatal(err)
	}

	close(release)
	select {
	case res := <-done:
		if res.code != http.StatusOK {
			t.Fatalf("old request should get 200 passthrough, got %d", res.code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("old request did not complete")
	}

	states, err := f.runtime.States(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	st := states[upID]
	if st.CoolingUntil == nil || time.Until(*st.CoolingUntil) <= 0 {
		t.Fatalf("old credential success cleared NEW credential's cooldown: %+v", st)
	}
	if st.CredentialFingerprint != fpNew {
		t.Fatalf("credential fingerprint = %q, want preserved %q", st.CredentialFingerprint, fpNew)
	}
	if st.Usage.RequestCount != 2 {
		t.Fatalf("both attempts' usage/request counts must still be recorded, got %+v", st.Usage)
	}
}
