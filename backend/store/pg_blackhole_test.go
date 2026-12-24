package store_test

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/store"
)

// pgBlackholeProxy keeps TCP connections open while dropping client->PG bytes
// (buffering them locally, like docker pause where the kernel still ACKs SYNs
// but postgres never reads or replies). On recovery it replays buffered bytes
// in order so PostgreSQL protocol framing stays intact.
type pgBlackholeProxy struct {
	baseDSN   string
	target    string
	addr      string
	blackhole atomic.Bool

	mu     sync.Mutex
	ln     net.Listener
	pairs  map[*proxiedPGPair]struct{}
	closed bool
}

func newPGBlackholeProxy(t *testing.T) *pgBlackholeProxy {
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
		t.Fatalf("listen blackhole proxy: %v", err)
	}
	p := &pgBlackholeProxy{
		baseDSN: dsn,
		target:  target,
		addr:    ln.Addr().String(),
		ln:      ln,
		pairs:   make(map[*proxiedPGPair]struct{}),
	}
	go p.acceptLoop(ln)
	t.Cleanup(func() {
		p.mu.Lock()
		p.closed = true
		pairs := make([]*proxiedPGPair, 0, len(p.pairs))
		for pair := range p.pairs {
			pairs = append(pairs, pair)
		}
		p.pairs = make(map[*proxiedPGPair]struct{})
		p.mu.Unlock()
		_ = ln.Close()
		for _, pair := range pairs {
			pair.close()
		}
	})
	return p
}

func (p *pgBlackholeProxy) dsn() string {
	u, err := url.Parse(p.baseDSN)
	if err != nil {
		panic(err)
	}
	u.Host = p.addr
	return u.String()
}

func (p *pgBlackholeProxy) setBlackhole(on bool) {
	p.blackhole.Store(on)
}

func (p *pgBlackholeProxy) acceptLoop(ln net.Listener) {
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
		go p.pumpToPG(pair)
		go p.pumpFromPG(pair)
	}
}

func (p *pgBlackholeProxy) removePair(pair *proxiedPGPair) {
	pair.close()
	p.mu.Lock()
	delete(p.pairs, pair)
	p.mu.Unlock()
}

func (p *pgBlackholeProxy) pumpFromPG(pair *proxiedPGPair) {
	_, _ = io.Copy(pair.client, pair.server)
	p.removePair(pair)
}

func (p *pgBlackholeProxy) writeToPG(pair *proxiedPGPair, chunks ...[]byte) bool {
	for _, chunk := range chunks {
		if len(chunk) == 0 {
			continue
		}
		if _, err := pair.server.Write(chunk); err != nil {
			return false
		}
	}
	return true
}

func (p *pgBlackholeProxy) pumpToPG(pair *proxiedPGPair) {
	defer p.removePair(pair)
	buf := make([]byte, 32*1024)
	var pending [][]byte
	for {
		_ = pair.client.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		n, err := pair.client.Read(buf)
		if n > 0 {
			chunk := append([]byte(nil), buf[:n]...)
			if p.blackhole.Load() {
				pending = append(pending, chunk)
			} else {
				if len(pending) > 0 {
					flush := make([][]byte, 0, len(pending)+1)
					flush = append(flush, pending...)
					flush = append(flush, chunk)
					pending = nil
					if !p.writeToPG(pair, flush...) {
						return
					}
				} else if !p.writeToPG(pair, chunk) {
					return
				}
			}
		}
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				if !p.blackhole.Load() && len(pending) > 0 {
					flush := pending
					pending = nil
					if !p.writeToPG(pair, flush...) {
						return
					}
				}
				continue
			}
			return
		}
	}
}

func TestHardeningPostgresBlackholeBoundedDegradationAndRecovery(t *testing.T) {
	proxy := newPGBlackholeProxy(t)
	t.Setenv("MSR_PG_MIN_CONNS", "1")
	t.Setenv("MSR_PG_MAX_CONNS", "8")

	c := testenv.Cache(t)
	st, err := store.Open(context.Background(), proxy.dsn(), c)
	if err != nil {
		t.Fatalf("open store through blackhole proxy: %v", err)
	}
	t.Cleanup(func() {
		proxy.setBlackhole(false)
		_ = st.Close()
	})
	ctx := context.Background()
	if _, err := st.Pool().Exec(ctx, `TRUNCATE policy_revisions, upstream_runtime, policy_cursors, policy_upstreams, downstreams, policies, upstreams CASCADE`); err != nil {
		t.Fatalf("truncate tables: %v", err)
	}

	suffix := hardeningID(t)
	u1 := createTestUpstream(t, st, testUpstreamInput("bh-u1-"+suffix, domain.OpenAIChat))
	u2 := createTestUpstream(t, st, testUpstreamInput("bh-u2-"+suffix, domain.OpenAIChat))
	policy := createTestPolicy(t, st, "bh-pol-"+suffix,
		domain.PolicyUpstreamBindingInput{UpstreamID: u1.ID, Enabled: true, Weight: 1},
		domain.PolicyUpstreamBindingInput{UpstreamID: u2.ID, Enabled: true, Weight: 1},
	)
	downstreamName := "ds-bh-" + suffix
	downstream, err := st.CreateDownstream(ctx, downstreamName, "blackhole note", true, policy.ID)
	if err != nil {
		t.Fatalf("create downstream: %v", err)
	}

	// Healthy baseline warms localRoutes, localNextOffset (=1) and localPins (=u1).
	if offset, err := st.ReserveOffset(ctx, policy.ID, domain.OpenAIChat); err != nil || offset != 0 {
		t.Fatalf("healthy ReserveOffset = (%d, %v), want (0, nil)", offset, err)
	}
	if err := st.PinActiveUpstream(ctx, policy.ID, domain.OpenAIChat, u1.ID); err != nil {
		t.Fatalf("healthy PinActiveUpstream: %v", err)
	}
	if got, err := st.ActiveUpstream(ctx, policy.ID, domain.OpenAIChat); err != nil || got != u1.ID {
		t.Fatalf("healthy ActiveUpstream = (%q, %v), want %q", got, err, u1.ID)
	}
	if routes, err := st.Routes(ctx); err != nil || len(routes) != 1 {
		t.Fatalf("healthy Routes = (%d, %v), want 1 route", len(routes), err)
	}

	// Drop the Redis route snapshot so the first Route calls during the blackhole
	// must go through routeCacheLock against an unresponsive PostgreSQL.
	c.Invalidate(ctx, store.RoutesCacheKey)
	proxy.setBlackhole(true)

	// Intentionally pass context.Background() without deadlines: callers rely on
	// the store's own query timeouts, circuit breaker and bounded cleanup.
	workers := 24
	iterations := 8
	errCh := make(chan error, workers*iterations*4)
	offsetCh := make(chan int64, workers*iterations)
	done := make(chan struct{})
	started := time.Now()
	go func() {
		defer close(done)
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for i := 0; i < iterations; i++ {
					r, rerr := st.Route(ctx, downstreamName)
					if rerr != nil || r.Downstream.ID != downstream.ID {
						errCh <- fmt.Errorf("Route: downstream=%q err=%w", r.Downstream.Name, rerr)
					}
					off, oerr := st.ReserveOffset(ctx, policy.ID, domain.OpenAIChat)
					if oerr != nil {
						errCh <- fmt.Errorf("ReserveOffset: %w", oerr)
					} else {
						offsetCh <- off
					}
					pinTarget := u1.ID
					if (id+i)%2 == 0 {
						pinTarget = u2.ID
					}
					if perr := st.PinActiveUpstream(ctx, policy.ID, domain.OpenAIChat, pinTarget); perr != nil {
						errCh <- fmt.Errorf("PinActiveUpstream: %w", perr)
					}
					if gotPin, aerr := st.ActiveUpstream(ctx, policy.ID, domain.OpenAIChat); aerr != nil || gotPin == "" {
						errCh <- fmt.Errorf("ActiveUpstream: got %q err=%w", gotPin, aerr)
					}
				}
			}(w)
		}
		wg.Wait()
	}()

	select {
	case <-done:
	case <-time.After(25 * time.Second):
		t.Fatalf("blackhole operations did not finish within 25s (unbounded PG block or leaked advisory lock); pool=%+v", st.Pool().Stat())
	}
	close(errCh)
	close(offsetCh)
	outageElapsed := time.Since(started)
	for opErr := range errCh {
		t.Fatalf("during PG blackhole: %v", opErr)
	}
	seenOffsets := make(map[int64]struct{})
	for off := range offsetCh {
		if _, dup := seenOffsets[off]; dup {
			t.Fatalf("duplicate reserved offset %d during blackhole degradation", off)
		}
		seenOffsets[off] = struct{}{}
	}
	if len(seenOffsets) != workers*iterations {
		t.Fatalf("got %d distinct offsets, want %d", len(seenOffsets), workers*iterations)
	}
	t.Logf("blackhole phase completed in %s, local offsets issued=%d, pool total=%d",
		outageElapsed.Round(time.Millisecond), len(seenOffsets), st.Pool().Stat().TotalConns())

	// Recover PG (flush buffered packets) and wait for Ping to clear the circuit.
	proxy.setBlackhole(false)
	deadline := time.Now().Add(10 * time.Second)
	var lastPingErr error
	for time.Now().Before(deadline) {
		pingCtx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
		lastPingErr = st.Ping(pingCtx)
		cancel()
		if lastPingErr == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if lastPingErr != nil {
		t.Fatalf("Ping did not recover within 10s after blackhole lifted: %v", lastPingErr)
	}

	// Direct PG connection (outside proxy) to plant authoritative sentinel values.
	admin, err := pgx.Connect(ctx, testenv.DSN(t))
	if err != nil {
		t.Fatalf("direct admin pg connect: %v", err)
	}
	defer admin.Close(context.Background())

	const sentinelOffset int64 = 987654
	if _, err := admin.Exec(ctx, `UPDATE policy_cursors SET next_offset = $1 WHERE policy_id = $2 AND protocol = $3`,
		sentinelOffset, policy.ID, string(domain.OpenAIChat)); err != nil {
		t.Fatalf("plant sentinel cursor: %v", err)
	}
	if got, err := st.CurrentOffset(ctx, policy.ID, domain.OpenAIChat); err != nil || got != sentinelOffset {
		t.Fatalf("post-recovery CurrentOffset = (%d, %v), want PG sentinel %d", got, err, sentinelOffset)
	}
	if got, err := st.ReserveOffset(ctx, policy.ID, domain.OpenAIChat); err != nil || got != sentinelOffset {
		t.Fatalf("post-recovery first ReserveOffset = (%d, %v), want PG sentinel %d", got, err, sentinelOffset)
	}
	if got, err := st.ReserveOffset(ctx, policy.ID, domain.OpenAIChat); err != nil || got != sentinelOffset+1 {
		t.Fatalf("post-recovery second ReserveOffset = (%d, %v), want %d", got, err, sentinelOffset+1)
	}

	// Flip PG pin behind the store's back twice: ActiveUpstream must read PG, not localPins.
	for _, wantPin := range []string{u2.ID, u1.ID} {
		if _, err := admin.Exec(ctx, `UPDATE policy_active_upstreams SET upstream_id = $1 WHERE policy_id = $2 AND protocol = $3`,
			wantPin, policy.ID, string(domain.OpenAIChat)); err != nil {
			t.Fatalf("plant sentinel pin: %v", err)
		}
		if got, err := st.ActiveUpstream(ctx, policy.ID, domain.OpenAIChat); err != nil || got != wantPin {
			t.Fatalf("post-recovery ActiveUpstream = (%q, %v), want PG sentinel %q", got, err, wantPin)
		}
	}

	// Route cache lock (advisory lock + unlock) must work again without leaked locks/conns.
	c.Invalidate(ctx, store.RoutesCacheKey)
	for i := 0; i < 20; i++ {
		r, err := st.Route(ctx, downstreamName)
		if err != nil || r.Downstream.ID != downstream.ID {
			t.Fatalf("post-recovery Route #%d failed: route=%+v err=%v", i, r, err)
		}
	}
	if total := st.Pool().Stat().TotalConns(); total > 16 {
		t.Fatalf("pool connections leaked after recovery: TotalConns=%d, want <= 16", total)
	}
}
