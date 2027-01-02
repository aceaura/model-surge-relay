package compatcheck_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/compatcheck"
	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestCheckSavedCapabilityModesDoNotShareFlight(t *testing.T) {
	var imageHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "image_url") {
			imageHits.Add(1)
		}
		time.Sleep(120 * time.Millisecond)
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer srv.Close()

	fs := newFakeStore()
	u := domain.Upstream{
		ID: "u-mix", Name: "mix", Protocol: domain.OpenAIChat, BaseURL: srv.URL,
		APIKey: "k", NativeModel: "m", Enabled: true,
		Capabilities: domain.Capabilities{Vision: domain.TriSupported, Reasoning: domain.ReasoningCapabilities{Support: domain.TriUnsupported}},
	}
	fs.upstreams[u.ID] = u
	runner := compatcheck.NewRunner(fs, nil)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = runner.CheckSaved(context.Background(), u.ID, 5*time.Second, false)
	}()
	time.Sleep(40 * time.Millisecond)
	full, err := runner.CheckSaved(context.Background(), u.ID, 5*time.Second, true)
	wg.Wait()
	if err != nil {
		t.Fatal(err)
	}
	vis := itemByName(full, "vision")
	if vis.Status == domain.CompatItemSkipped {
		t.Fatalf("caps=true flight merged into caps=false flight: vision item skipped (%s)", vis.Detail)
	}
	if imageHits.Load() == 0 {
		t.Fatal("vision probe request never sent because auto/manual flight merged across capability modes")
	}
}

func TestCheckSavedDoesNotPersistStaleReportAfterUpstreamEdit(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-started:
		default:
			close(started)
		}
		<-release
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer srv.Close()

	fs := newFakeStore()
	u := domain.Upstream{
		ID: "u-stale", Name: "stale", Protocol: domain.OpenAIChat, BaseURL: srv.URL,
		APIKey: "k", NativeModel: "m", Enabled: true,
		Capabilities: domain.Capabilities{Vision: domain.TriUnsupported, Reasoning: domain.ReasoningCapabilities{Support: domain.TriUnsupported}},
	}
	fs.upstreams[u.ID] = u
	runner := compatcheck.NewRunner(fs, nil)

	done := make(chan error, 1)
	go func() {
		_, err := runner.CheckSaved(context.Background(), u.ID, 5*time.Second, false)
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("probe did not start")
	}
	// User edits the upstream target while probe is in flight.
	fs.mu.Lock()
	edited := fs.upstreams[u.ID]
	edited.NativeModel = "model-after-edit"
	fs.upstreams[u.ID] = edited
	fs.mu.Unlock()
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	fs.mu.Lock()
	savedCount := len(fs.saved[u.ID])
	fs.mu.Unlock()
	if savedCount != 0 {
		t.Fatalf("stale report from pre-edit config was persisted (%d saves), must not overwrite compat_report of edited upstream", savedCount)
	}
}
