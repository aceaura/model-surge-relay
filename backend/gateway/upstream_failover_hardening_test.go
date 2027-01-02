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

func TestBilling402SwitchAndLongCooldown(t *testing.T) {
	f := newFixture(t, 3)
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusPaymentRequired)
		_, _ = io.WriteString(w, `{"error":{"message":"Insufficient balance"}}`)
	}))
	defer bad.Close()
	ok := statusServer(200, nil, nil, nil, 0)
	defer ok.Close()

	_, members := f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
		MaxAttempts: 2, RetryOn: []domain.RetryCondition{domain.RetryStatus402},
	}, draft("pay-bad", bad.URL, domain.OpenAIChat), draft("pay-ok", ok.URL, domain.OpenAIChat))

	rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected failover to healthy upstream on 402, got %d %s", rec.Code, rec.Body.String())
	}
	states, err := f.runtime.States(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	st, okState := states[members[0].ID]
	if !okState || st.CoolingUntil == nil {
		t.Fatalf("402 upstream must be cooled immediately, got %+v", st)
	}
	remain := time.Until(*st.CoolingUntil)
	if remain < 25*time.Minute || remain > 31*time.Minute {
		t.Fatalf("402 billing cooldown = %v, want ~30 minutes", remain)
	}
}

func TestRateLimit429MinCooldownOverride(t *testing.T) {
	f := newFixture(t, 3)
	secs := 1800
	bad := statusServer(429, nil, nil, nil, 0)
	defer bad.Close()
	ok := statusServer(200, nil, nil, nil, 0)
	defer ok.Close()

	_, members := f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
		MaxAttempts: 2, RetryOn: []domain.RetryCondition{domain.RetryStatus429},
		RetryPolicy: &domain.RetryPolicyConfig{RateLimitCooldownSecs: &secs},
	}, draft("rl-bad", bad.URL, domain.OpenAIChat), draft("rl-ok", ok.URL, domain.OpenAIChat))

	rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 failover on 429, got %d", rec.Code)
	}
	states, _ := f.runtime.States(context.Background())
	st := states[members[0].ID]
	if st.CoolingUntil == nil || time.Until(*st.CoolingUntil) < 25*time.Minute {
		t.Fatalf("429 min cooldown override not applied: %+v", st.CoolingUntil)
	}
}

func TestSecondPassRetriesTransientButNeverAuth(t *testing.T) {
	// Pool of 2 upstreams both return 500 on their first hit, then 200 on second hit.
	f := newFixture(t, 5) // keep 500 failures below threshold so upstreams stay un-cooled
	var hitsA, hitsB atomic.Int64
	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hitsA.Add(1) == 1 {
			w.WriteHeader(500)
			_, _ = io.WriteString(w, `{"error":"tmp"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer srvA.Close()
	srvB := statusServer(500, nil, &hitsB, nil, 0)
	// wrap B to succeed on 2nd hit
	srvB.Close()
	srvB = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hitsB.Add(1) == 1 {
			w.WriteHeader(500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer srvB.Close()

	f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
		MaxAttempts: 3, RetryOn: []domain.RetryCondition{domain.RetryStatus5xx},
	}, draft("sp-a", srvA.URL, domain.OpenAIChat), draft("sp-b", srvB.URL, domain.OpenAIChat))

	rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if rec.Code != http.StatusOK || hitsA.Load() != 2 {
		t.Fatalf("second pass should retry A after all candidates tried: code=%d hitsA=%d hitsB=%d", rec.Code, hitsA.Load(), hitsB.Load())
	}

	// Auth failures must NEVER be retried a second time.
	f2 := newFixture(t, 5)
	var authHitsA, authHitsB atomic.Int64
	a401 := statusServer(401, nil, &authHitsA, nil, 0)
	defer a401.Close()
	b401 := statusServer(401, nil, &authHitsB, nil, 0)
	defer b401.Close()
	f2.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
		MaxAttempts: 5, RetryOn: []domain.RetryCondition{domain.RetryStatus401},
	}, draft("auth-a", a401.URL, domain.OpenAIChat), draft("auth-b", b401.URL, domain.OpenAIChat))
	rec2 := f2.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if rec2.Code != http.StatusServiceUnavailable || authHitsA.Load() != 1 || authHitsB.Load() != 1 {
		t.Fatalf("401 must not be retried in second pass: code=%d a=%d b=%d", rec2.Code, authHitsA.Load(), authHitsB.Load())
	}
}

func TestNonStreamEmbeddedErrorBodySwitchesUpstream(t *testing.T) {
	f := newFixture(t, 3)
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"error":{"message":"account disabled"}}`)
	}))
	defer bad.Close()
	ok := statusServer(200, nil, nil, nil, 0)
	defer ok.Close()

	f.route(t, draft("body-bad", bad.URL, domain.OpenAIChat), draft("body-ok", ok.URL, domain.OpenAIChat))
	rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"id":"chat"`) {
		t.Fatalf("200 with embedded error body must switch to healthy upstream: code=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestStreamErrorEventMarkedFailedNotSuccessAndPinUntouched(t *testing.T) {
	f := newFixture(t, 3)
	errStream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"Overloaded\"}}\n\ndata: [DONE]\n\n")
	}))
	defer errStream.Close()

	downstream, members := f.routeWithPolicy(t, domain.OrderStickyFailover, nil, draft("se-bad", errStream.URL, domain.OpenAIChat))
	rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public","stream":true}`)
	// Committed stream headers and body are passed through natively...
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Overloaded") {
		t.Fatalf("committed stream error frame must be passed through natively: code=%d body=%s", rec.Code, rec.Body.String())
	}
	// ...but the upstream is recorded as failed (not success) and pin is NOT set to it.
	states, err := f.runtime.States(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	st := states[members[0].ID]
	if st.ConsecutiveFailures == 0 {
		t.Fatalf("in-band stream error must increment failure count, not be recorded as success: %+v", st)
	}
	gotPin, err := f.store.ActiveUpstream(context.Background(), downstream.PolicyID, domain.OpenAIChat)
	if err == nil && gotPin == members[0].ID {
		t.Fatalf("in-band stream error must NOT establish sticky pin to broken upstream")
	}
}

func TestCustomStatusRangeRetriesHTTP418(t *testing.T) {
	f := newFixture(t, 3)
	teapot := statusServer(418, nil, nil, nil, 0)
	defer teapot.Close()
	ok := statusServer(200, nil, nil, nil, 0)
	defer ok.Close()

	f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
		MaxAttempts: 2, RetryOn: []domain.RetryCondition{}, RetryStatusRanges: "418",
	}, draft("tea-a", teapot.URL, domain.OpenAIChat), draft("tea-b", ok.URL, domain.OpenAIChat))
	rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("retry_status_ranges=418 must switch away from 418, got %d", rec.Code)
	}
}

func TestZeroMaxAttemptsStaysSinglePassAndReturns503(t *testing.T) {
	// Regression guard: max_attempts=0 means "all candidates once", NOT an
	// unbounded multi-pass loop. With all upstreams failing, it must return 503
	// promptly with exactly one call per upstream.
	f := newFixture(t, 10)
	var callsA, callsB atomic.Int64
	s1 := statusServer(500, nil, &callsA, nil, 0)
	defer s1.Close()
	s2 := statusServer(500, nil, &callsB, nil, 0)
	defer s2.Close()

	f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
		MaxAttempts: 0, RetryOn: []domain.RetryCondition{domain.RetryStatus5xx},
	}, draft("zero-a", s1.URL, domain.OpenAIChat), draft("zero-b", s2.URL, domain.OpenAIChat))

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`) }()
	select {
	case rec := <-done:
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503, got %d", rec.Code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("request with max_attempts=0 and failing pool must not loop forever")
	}
	if callsA.Load() != 1 || callsB.Load() != 1 {
		t.Fatalf("max_attempts=0 must try each candidate once only, got A=%d B=%d", callsA.Load(), callsB.Load())
	}
}

func TestConsecutiveRateLimitsMinimumBackoff(t *testing.T) {
	f := newFixture(t, 5)
	times := make([]atomic.Int64, 3)
	s1 := statusServer(429, map[string]string{"Retry-After": "30"}, nil, times, 0)
	defer s1.Close()
	s2 := statusServer(429, map[string]string{"Retry-After": "30"}, nil, times, 1)
	defer s2.Close()
	s3 := statusServer(200, nil, nil, times, 2)
	defer s3.Close()

	f.routeWithPolicy(t, domain.OrderFailover, &domain.StrategyConfig{
		MaxAttempts: 3, RetryOn: []domain.RetryCondition{domain.RetryStatus429},
		RetryPolicy: &domain.RetryPolicyConfig{MaxWaitMS: 1000, RespectRetryAfter: boolPointer(true)},
	}, draft("storm-a", s1.URL, domain.OpenAIChat), draft("storm-b", s2.URL, domain.OpenAIChat), draft("storm-c", s3.URL, domain.OpenAIChat))

	start := time.Now()
	rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	elapsed := time.Since(start)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected healthy third upstream to serve, got %d", rec.Code)
	}
	if elapsed < 250*time.Millisecond {
		t.Fatalf("consecutive rate-limit storm must enforce bounded minimum wait, took %v", elapsed)
	}
}
