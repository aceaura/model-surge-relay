package store_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/httpapi"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/store"
)

type proxiedPGPair struct {
	client net.Conn
	server net.Conn
	once   sync.Once
}

func (p *proxiedPGPair) close() {
	p.once.Do(func() {
		_ = p.client.Close()
		_ = p.server.Close()
	})
}

type pgOutageProxy struct {
	baseDSN string
	target  string
	addr    string

	mu     sync.Mutex
	ln     net.Listener
	pairs  map[*proxiedPGPair]struct{}
	closed bool
}

func newPGOutageProxy(t *testing.T) *pgOutageProxy {
	t.Helper()
	dsn := testenv.DSN(t)
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse scoped DSN: %v", err)
	}
	target := u.Host
	if _, _, err := net.SplitHostPort(target); err != nil {
		target = net.JoinHostPort(target, "5432")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen proxy: %v", err)
	}
	p := &pgOutageProxy{
		baseDSN: dsn,
		target:  target,
		addr:    ln.Addr().String(),
		pairs:   make(map[*proxiedPGPair]struct{}),
		ln:      ln,
	}
	go p.acceptLoop(ln)
	t.Cleanup(func() {
		p.mu.Lock()
		p.closed = true
		p.mu.Unlock()
		p.stop()
	})
	return p
}

func (p *pgOutageProxy) dsn() string {
	u, err := url.Parse(p.baseDSN)
	if err != nil {
		panic(err)
	}
	// Keep RawQuery intact so search_path for the isolated test schema survives.
	u.Host = p.addr
	return u.String()
}

func (p *pgOutageProxy) acceptLoop(ln net.Listener) {
	for {
		src, err := ln.Accept()
		if err != nil {
			return
		}
		dst, err := net.DialTimeout("tcp", p.target, 3*time.Second)
		if err != nil {
			_ = src.Close()
			continue
		}
		pair := &proxiedPGPair{client: src, server: dst}
		p.mu.Lock()
		if p.closed || p.ln != ln {
			p.mu.Unlock()
			pair.close()
			continue
		}
		p.pairs[pair] = struct{}{}
		p.mu.Unlock()
		go p.copySide(pair, src, dst)
		go p.copySide(pair, dst, src)
	}
}

func (p *pgOutageProxy) copySide(pair *proxiedPGPair, dst, src net.Conn) {
	_, _ = io.Copy(dst, src)
	pair.close()
	p.mu.Lock()
	delete(p.pairs, pair)
	p.mu.Unlock()
}

func (p *pgOutageProxy) start(t *testing.T) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		t.Fatal("proxy already closed")
	}
	if p.ln != nil {
		return
	}
	ln, err := net.Listen("tcp", p.addr)
	if err != nil {
		t.Fatalf("re-listen proxy on %s: %v", p.addr, err)
	}
	p.ln = ln
	go p.acceptLoop(ln)
}

func (p *pgOutageProxy) stop() {
	p.mu.Lock()
	ln := p.ln
	p.ln = nil
	pairs := make([]*proxiedPGPair, 0, len(p.pairs))
	for pair := range p.pairs {
		pairs = append(pairs, pair)
	}
	p.pairs = make(map[*proxiedPGPair]struct{})
	p.mu.Unlock()

	if ln != nil {
		_ = ln.Close()
	}
	for _, pair := range pairs {
		pair.close()
	}
}

func TestHardeningPostgresOutageDegradationAndRecovery(t *testing.T) {
	proxy := newPGOutageProxy(t)
	t.Setenv("MSR_PG_MIN_CONNS", "0")
	t.Setenv("MSR_PG_MAX_CONNS", "8")

	st, err := store.Open(context.Background(), proxy.dsn())
	if err != nil {
		t.Fatalf("open store through proxy: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	if _, err := st.Pool().Exec(ctx, `TRUNCATE policy_revisions, upstream_runtime, policy_cursors, policy_upstreams, downstreams, policies, upstreams CASCADE`); err != nil {
		t.Fatalf("truncate tables: %v", err)
	}

	suffix := hardeningID(t)
	u1 := createTestUpstream(t, st, testUpstreamInput("failover-u1-"+suffix, domain.OpenAIChat))
	u2 := createTestUpstream(t, st, testUpstreamInput("failover-u2-"+suffix, domain.OpenAIChat))
	policy := createTestPolicy(t, st, "failover-pol-"+suffix,
		domain.PolicyUpstreamBindingInput{UpstreamID: u1.ID, Enabled: true, Weight: 1},
		domain.PolicyUpstreamBindingInput{UpstreamID: u2.ID, Enabled: true, Weight: 1},
	)
	downstreamName := "ds-failover-" + suffix
	downstream, err := st.CreateDownstream(ctx, downstreamName, "failover note", true, policy.ID)
	if err != nil {
		t.Fatalf("create downstream: %v", err)
	}

	// Healthy baseline: offsets, pin, routes snapshot and healthz all hit PG.
	if offset, err := st.ReserveOffset(ctx, policy.ID, domain.OpenAIChat); err != nil || offset != 0 {
		t.Fatalf("healthy ReserveOffset = (%d, %v), want (0, nil)", offset, err)
	}
	if err := st.PinActiveUpstream(ctx, policy.ID, domain.OpenAIChat, u1.ID); err != nil {
		t.Fatalf("healthy PinActiveUpstream: %v", err)
	}
	if got, err := st.ActiveUpstream(ctx, policy.ID, domain.OpenAIChat); err != nil || got != u1.ID {
		t.Fatalf("healthy ActiveUpstream = (%q, %v), want %q", got, err, u1.ID)
	}
	routes, err := st.Routes(ctx)
	if err != nil || len(routes) != 1 {
		t.Fatalf("healthy Routes = (%d, %v), want 1 route", len(routes), err)
	}

	healthHandler := (&httpapi.Server{
		Gateway:            http.NotFoundHandler(),
		Admin:              http.NotFoundHandler(),
		Store:              st,
		ConfigurationReady: true,
	}).Handler()
	checkHealth := func(wantStatus int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		rec := httptest.NewRecorder()
		healthHandler.ServeHTTP(rec, req)
		if rec.Code != wantStatus {
			t.Fatalf("GET /healthz status = %d, want %d, body=%s", rec.Code, wantStatus, rec.Body.String())
		}
		if wantStatus == http.StatusOK {
			var body struct {
				Ready bool `json:"ready"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || !body.Ready {
				t.Fatalf("healthy /healthz body = %s (err=%v), want ready=true", rec.Body.String(), err)
			}
		}
	}
	checkHealth(http.StatusOK)

	// Simulate PG outage: close listener (no new conns) and cut every pooled TCP connection.
	proxy.stop()

	pingCtx, pingCancel := context.WithTimeout(context.Background(), 2*time.Second)
	if err := st.Ping(pingCtx); err == nil {
		pingCancel()
		t.Fatal("Ping must fail during PostgreSQL outage")
	}
	pingCancel()
	checkHealth(http.StatusServiceUnavailable)

	// Routes fall back to in-memory snapshot and must return deep copies.
	routes, err = st.Routes(ctx)
	if err != nil || len(routes) != 1 {
		t.Fatalf("outage Routes = (%d, %v), want cached snapshot", len(routes), err)
	}
	if routes[0].Downstream.Name != downstreamName || routes[0].Downstream.ID != downstream.ID || len(routes[0].Policy.Upstreams) != 2 {
		t.Fatalf("unexpected outage route snapshot: %+v", routes[0])
	}
	routes[0].Downstream.Name = "mutated-name"
	routes[0].Policy.Upstreams[0].Upstream.Name = "mutated-upstream-name"
	routes[0].Policy.Upstreams = routes[0].Policy.Upstreams[:1]

	again, err := st.Routes(ctx)
	if err != nil || len(again) != 1 {
		t.Fatalf("second outage Routes = (%d, %v)", len(again), err)
	}
	if again[0].Downstream.Name != downstreamName || again[0].Policy.Upstreams[0].Upstream.Name != u1.Name || len(again[0].Policy.Upstreams) != 2 {
		t.Fatalf("local route snapshot was poisoned by caller mutation: %+v", again[0])
	}
	if r, err := st.Route(ctx, downstreamName); err != nil || r.Downstream.ID != downstream.ID {
		t.Fatalf("outage Route(name) = (%+v, %v)", r.Downstream.ID, err)
	}
	if r, err := st.RouteByID(ctx, downstream.ID); err != nil || r.Downstream.Name != downstreamName {
		t.Fatalf("outage RouteByID = (%+v, %v)", r, err)
	}
	_, missingRouteErr := st.Route(ctx, "missing-"+suffix)
	requireStoreError(t, missingRouteErr, apperr.NotFound, "")
	_, missingIDErr := st.RouteByID(ctx, "missing-"+suffix)
	requireStoreError(t, missingIDErr, apperr.NotFound, "")

	// Local cursor advances for 50 concurrent reservations without duplicates.
	const concurrentReservations = 50
	offsets := make([]int64, concurrentReservations)
	errs := make([]error, concurrentReservations)
	var wg sync.WaitGroup
	for i := 0; i < concurrentReservations; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			offsets[idx], errs[idx] = st.ReserveOffset(cctx, policy.ID, domain.OpenAIChat)
		}(i)
	}
	wg.Wait()
	seen := make(map[int64]bool, concurrentReservations)
	for i, err := range errs {
		if err != nil {
			t.Fatalf("outage ReserveOffset[%d] error: %v", i, err)
		}
		if offsets[i] < 1 || offsets[i] > concurrentReservations || seen[offsets[i]] {
			t.Fatalf("outage ReserveOffset[%d] = %d (out of range or duplicate)", i, offsets[i])
		}
		seen[offsets[i]] = true
	}
	if next, err := st.CurrentOffset(ctx, policy.ID, domain.OpenAIChat); err != nil || next != concurrentReservations+1 {
		t.Fatalf("outage CurrentOffset = (%d, %v), want (%d, nil)", next, err, concurrentReservations+1)
	}

	// Local pin updates during outage and is served while PG is down.
	if err := st.PinActiveUpstream(ctx, policy.ID, domain.OpenAIChat, u2.ID); err != nil {
		t.Fatalf("outage PinActiveUpstream: %v", err)
	}
	if got, err := st.ActiveUpstream(ctx, policy.ID, domain.OpenAIChat); err != nil || got != u2.ID {
		t.Fatalf("outage ActiveUpstream = (%q, %v), want %q", got, err, u2.ID)
	}

	// Recover listener on the same port; PG remains authoritative after reconnect.
	proxy.start(t)
	recovered := false
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		pingCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		err := st.Ping(pingCtx)
		cancel()
		if err == nil {
			recovered = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !recovered {
		t.Fatal("PostgreSQL did not recover through proxy within 10s")
	}
	checkHealth(http.StatusOK)

	// PG cursor still holds next_offset=1 from before the outage.
	if offset, err := st.ReserveOffset(ctx, policy.ID, domain.OpenAIChat); err != nil || offset != 1 {
		t.Fatalf("post-recovery ReserveOffset = (%d, %v), want (1, nil) from PG", offset, err)
	}
	if next, err := st.CurrentOffset(ctx, policy.ID, domain.OpenAIChat); err != nil || next != 2 {
		t.Fatalf("post-recovery CurrentOffset = (%d, %v), want (2, nil)", next, err)
	}
	// PG active pin u1 is authoritative again over the outage-local pin u2.
	if got, err := st.ActiveUpstream(ctx, policy.ID, domain.OpenAIChat); err != nil || got != u1.ID {
		t.Fatalf("post-recovery ActiveUpstream = (%q, %v), want PG value %q", got, err, u1.ID)
	}
}
