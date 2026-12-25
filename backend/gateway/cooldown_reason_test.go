package gateway

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestGatewayFailureReasonAttributionOverHTTP(t *testing.T) {
	ctx := context.Background()

	t.Run("429 failover records rate_limit and fingerprint without raw error", func(t *testing.T) {
		f := newFixture(t, 1)
		bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"quota exhausted for sk-live-leak-canary"}}`)
		}))
		defer bad.Close()
		good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
		}))
		defer good.Close()

		badDraft := draft("bad-429", bad.URL, domain.OpenAIChat)
		badKey := "sk-bad-429-key"
		badDraft.APIKey = &badKey
		_, members := f.route(t, badDraft, draft("good-429", good.URL, domain.OpenAIChat))

		rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("429 failover response = %d %s", rec.Code, rec.Body.String())
		}
		states, err := f.runtime.States(ctx)
		if err != nil {
			t.Fatal(err)
		}
		st := states[members[0].ID]
		if st.CooldownReason != "rate_limit" || st.CooldownLevel != 0 || st.CooldownBaseSeconds != 60 {
			t.Fatalf("429 reason metadata = %+v", st)
		}
		if st.CredentialFingerprint != domain.CredentialFingerprint(badKey) {
			t.Fatalf("fingerprint = %q, want sha256 of bad key", st.CredentialFingerprint)
		}
		if st.CoolingUntil == nil {
			t.Fatal("429 did not cool upstream with threshold=1")
		}
	})

	t.Run("429 with Retry-After keeps exact window and rate_limit reason", func(t *testing.T) {
		f := newFixture(t, 1)
		bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "90")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":"slow down"}`)
		}))
		defer bad.Close()
		good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
		}))
		defer good.Close()

		_, members := f.route(t, draft("bad-429-ra", bad.URL, domain.OpenAIChat), draft("good", good.URL, domain.OpenAIChat))
		rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("429 retry-after failover = %d %s", rec.Code, rec.Body.String())
		}
		states, _ := f.runtime.States(ctx)
		st := states[members[0].ID]
		if st.CooldownReason != "rate_limit" || st.CoolingUntil == nil {
			t.Fatalf("429 retry-after reason = %+v", st)
		}
	})

	t.Run("503 failover records upstream_5xx", func(t *testing.T) {
		f := newFixture(t, 1)
		bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, "internal upstream crash with secret token")
		}))
		defer bad.Close()
		good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
		}))
		defer good.Close()

		badDraft := draft("bad-503", bad.URL, domain.OpenAIChat)
		badKey := "sk-bad-503-key"
		badDraft.APIKey = &badKey
		_, members := f.route(t, badDraft, draft("good", good.URL, domain.OpenAIChat))

		rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("503 failover = %d %s", rec.Code, rec.Body.String())
		}
		states, _ := f.runtime.States(ctx)
		st := states[members[0].ID]
		if st.CooldownReason != "upstream_5xx" || st.CooldownLevel != 0 || st.CredentialFingerprint != domain.CredentialFingerprint(badKey) {
			t.Fatalf("503 reason state = %+v", st)
		}
	})

	t.Run("401 requires permission threshold and stays level zero", func(t *testing.T) {
		f := newFixture(t, 3)
		var badCalls atomic.Int32
		bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			badCalls.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"message":"invalid api key sk-auth-leak"}}`)
		}))
		defer bad.Close()
		good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
		}))
		defer good.Close()

		badDraft := draft("bad-401", bad.URL, domain.OpenAIChat)
		badKey := "sk-bad-401-key"
		badDraft.APIKey = &badKey
		_, members := f.route(t, badDraft, draft("good", good.URL, domain.OpenAIChat))

		// First two permission failures below threshold=3 (and never reaching HalfOpen) do not cool or tag reason.
		for i := 1; i <= 2; i++ {
			if rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`); rec.Code != http.StatusOK {
				t.Fatalf("401 #%d failover = %d %s", i, rec.Code, rec.Body.String())
			}
			states, _ := f.runtime.States(ctx)
			st := states[members[0].ID]
			if st.ConsecutiveFailures != i || st.CoolingUntil != nil || st.CooldownReason != "" || st.HalfOpen {
				t.Fatalf("401 #%d below threshold state = %+v", i, st)
			}
		}

		// Third permission failure reaches threshold -> permission reason, level 0, 30s clamped base.
		if rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`); rec.Code != http.StatusOK {
			t.Fatalf("third 401 failover = %d %s", rec.Code, rec.Body.String())
		}
		if badCalls.Load() != 3 {
			t.Fatalf("expected bad upstream to receive 3 attempts, got %d", badCalls.Load())
		}
		states, _ := f.runtime.States(ctx)
		st := states[members[0].ID]
		if st.CooldownReason != "permission" || st.CooldownLevel != 0 || st.CooldownBaseSeconds != 30 || st.CoolingUntil == nil {
			t.Fatalf("permission cooldown state = %+v", st)
		}
		if got := st.CoolingUntil.Sub(st.UpdatedAt); got != 30*time.Second {
			t.Fatalf("permission cooling window = %v, want 30s", got)
		}
		if st.CredentialFingerprint != domain.CredentialFingerprint(badKey) {
			t.Fatalf("401 fingerprint mismatch: %q", st.CredentialFingerprint)
		}
	})

	t.Run("half-open probe 401 follows probe hold precedence over permission window", func(t *testing.T) {
		f := newFixture(t, 1)
		bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"message":"invalid key"}}`)
		}))
		defer bad.Close()
		good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
		}))
		defer good.Close()

		_, members := f.route(t, draft("bad-probe-401", bad.URL, domain.OpenAIChat), draft("good", good.URL, domain.OpenAIChat))
		// First 401 with threshold=1 leaves ConsecutiveFailures >= threshold without CoolingUntil -> HalfOpen eligible.
		if rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`); rec.Code != http.StatusOK {
			t.Fatalf("probe precondition first 401 = %d %s", rec.Code, rec.Body.String())
		}
		// Second 401 is executed as the half-open probe and takes the probe hold branch (base=60s, level held 0).
		if rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`); rec.Code != http.StatusOK {
			t.Fatalf("probe second 401 failover = %d %s", rec.Code, rec.Body.String())
		}
		states, _ := f.runtime.States(ctx)
		st := states[members[0].ID]
		if st.CooldownReason != "permission" || st.CooldownLevel != 0 || st.CooldownBaseSeconds != 60 || st.CoolingUntil == nil {
			t.Fatalf("probe 401 state = %+v", st)
		}
		if got := st.CoolingUntil.Sub(st.UpdatedAt); got != time.Minute {
			t.Fatalf("probe 401 cooling window = %v, want full 1m base at level 0", got)
		}
	})

	t.Run("403 with Retry-After records permission immediately", func(t *testing.T) {
		f := newFixture(t, 1)
		bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "25")
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"error":"forbidden"}`)
		}))
		defer bad.Close()
		good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
		}))
		defer good.Close()

		_, members := f.route(t, draft("bad-403", bad.URL, domain.OpenAIChat), draft("good", good.URL, domain.OpenAIChat))
		if rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`); rec.Code != http.StatusOK {
			t.Fatalf("403 failover = %d %s", rec.Code, rec.Body.String())
		}
		states, _ := f.runtime.States(ctx)
		st := states[members[0].ID]
		if st.CooldownReason != "permission" || st.CooldownLevel != 0 || st.CoolingUntil == nil {
			t.Fatalf("403 retry-after permission state = %+v", st)
		}
	})

	t.Run("transport failure records transport and zero window requests", func(t *testing.T) {
		f := newFixture(t, 1)
		closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		closedURL := closed.URL
		closed.Close()
		good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
		}))
		defer good.Close()

		badDraft := draft("bad-transport", closedURL, domain.OpenAIChat)
		badKey := "sk-bad-transport-key"
		badDraft.APIKey = &badKey
		_, members := f.route(t, badDraft, draft("good", good.URL, domain.OpenAIChat))

		if rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`); rec.Code != http.StatusOK {
			t.Fatalf("transport failover = %d %s", rec.Code, rec.Body.String())
		}
		states, _ := f.runtime.States(ctx)
		st := states[members[0].ID]
		if st.CooldownReason != "transport" || st.CredentialFingerprint != domain.CredentialFingerprint(badKey) {
			t.Fatalf("transport reason state = %+v", st)
		}
		if st.Usage.RequestCount != 0 {
			t.Fatalf("transport failure invented request count: %+v", st.Usage)
		}
	})

	t.Run("committed interrupted stream records transport reason without failover", func(t *testing.T) {
		f := newFixture(t, 1)
		first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hijacker, ok := w.(http.Hijacker)
			if !ok {
				t.Error("response writer does not support hijack")
				return
			}
			connection, _, err := hijacker.Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = fmt.Fprintf(connection, "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nTransfer-Encoding: chunked\r\n\r\nD\r\ndata: first\n\n\r\n")
			_ = connection.Close()
		}))
		defer first.Close()
		var secondCalls atomic.Int32
		second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { secondCalls.Add(1) }))
		defer second.Close()

		badDraft := draft("bad-stream", first.URL, domain.OpenAIChat)
		badKey := "sk-bad-stream-key"
		badDraft.APIKey = &badKey
		_, members := f.route(t, badDraft, draft("second", second.URL, domain.OpenAIChat))

		rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public","stream":true}`)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "data: first") || secondCalls.Load() != 0 {
			t.Fatalf("interrupted stream response = %d %q second=%d", rec.Code, rec.Body.String(), secondCalls.Load())
		}
		states, _ := f.runtime.States(ctx)
		st := states[members[0].ID]
		if st.CooldownReason != "transport" || st.CredentialFingerprint != domain.CredentialFingerprint(badKey) {
			t.Fatalf("interrupted stream reason state = %+v", st)
		}
	})

	t.Run("ordinary 422 passthrough keeps health neutral and empty reason", func(t *testing.T) {
		f := newFixture(t, 1)
		first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(422)
			_, _ = io.WriteString(w, `{"error":{"message":"unprocessable"}}`)
		}))
		defer first.Close()
		second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("ordinary 422 must not failover")
		}))
		defer second.Close()
		_, members := f.route(t, draft("first", first.URL, domain.OpenAIChat), draft("second", second.URL, domain.OpenAIChat))
		if rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`); rec.Code != 422 {
			t.Fatalf("422 passthrough = %d", rec.Code)
		}
		states, _ := f.runtime.States(ctx)
		st := states[members[0].ID]
		if st.CooldownReason != "" || st.CooldownLevel != 0 || st.ConsecutiveFailures != 0 || st.CoolingUntil != nil {
			t.Fatalf("422 passthrough altered health: %+v", st)
		}
	})
}
