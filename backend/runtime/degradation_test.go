package runtime

import (
	"context"
	"fmt"
	"io"
	"math"
	"net"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/store"
)

type tcpFaultProxy struct {
	target string

	mu    sync.Mutex
	ln    net.Listener
	addr  string
	conns map[net.Conn]struct{}
}

func (p *tcpFaultProxy) start() error {
	p.mu.Lock()
	if p.ln != nil {
		p.mu.Unlock()
		return fmt.Errorf("proxy already running on %s", p.addr)
	}
	ln, err := net.Listen("tcp", p.addr)
	if err != nil {
		p.mu.Unlock()
		return err
	}
	p.ln = ln
	p.addr = ln.Addr().String()
	if p.conns == nil {
		p.conns = make(map[net.Conn]struct{})
	}
	p.mu.Unlock()

	go p.acceptLoop(ln)
	return nil
}

func (p *tcpFaultProxy) acceptLoop(ln net.Listener) {
	for {
		src, err := ln.Accept()
		if err != nil {
			return
		}
		dst, err := net.DialTimeout("tcp", p.target, 2*time.Second)
		if err != nil {
			_ = src.Close()
			continue
		}
		p.mu.Lock()
		if p.ln != ln {
			p.mu.Unlock()
			_ = src.Close()
			_ = dst.Close()
			continue
		}
		p.conns[src] = struct{}{}
		p.conns[dst] = struct{}{}
		p.mu.Unlock()
		go p.pipe(src, dst, src)
		go p.pipe(dst, src, src)
	}
}

func (p *tcpFaultProxy) pipe(dst, src net.Conn, key net.Conn) {
	defer func() {
		_ = src.Close()
		_ = dst.Close()
		p.mu.Lock()
		delete(p.conns, key)
		p.mu.Unlock()
	}()
	_, _ = io.Copy(dst, src)
}

func (p *tcpFaultProxy) stop() {
	p.mu.Lock()
	ln := p.ln
	p.ln = nil
	conns := p.conns
	p.conns = make(map[net.Conn]struct{})
	p.mu.Unlock()

	if ln != nil {
		_ = ln.Close()
	}
	for c := range conns {
		_ = c.Close()
	}
}

func TestPGOutageLocalOverlayProbeAndRecovery(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	rawDSN := testenv.DSN(t)
	u, err := url.Parse(rawDSN)
	if err != nil || u.Host == "" {
		t.Fatalf("parse test DSN: %v (u=%v)", err, u)
	}

	proxy := &tcpFaultProxy{addr: "127.0.0.1:0", target: u.Host}
	if err := proxy.start(); err != nil {
		t.Fatalf("start tcp fault proxy: %v", err)
	}
	t.Cleanup(proxy.stop)

	proxiedURL := *u
	proxy.mu.Lock()
	proxiedURL.Host = proxy.addr
	proxy.mu.Unlock()
	proxiedDSN := proxiedURL.String()

	st, err := store.Open(ctx, proxiedDSN)
	if err != nil {
		t.Fatalf("open store through proxy: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	verifyStore := testenv.Open(t)

	up1 := createUpstream(t, st, "outage-main", true)
	probeUp := createUpstream(t, st, "outage-probe", true)

	m := New(st, 1000, time.Minute)
	// High threshold (1000) keeps consecutive failures below auto-cooldown so we
	// can observe pure SuccessEWMA/local counters without cooling side effects.
	if err := m.RecordSuccess(ctx, up1.ID, domain.Usage{InputTokens: 10, OutputTokens: 5}); err != nil {
		t.Fatal(err)
	}
	baseStates, err := m.States(ctx)
	if err != nil {
		t.Fatal(err)
	}
	baseState, ok := baseStates[up1.ID]
	if !ok || baseState.Usage.RequestCount != 1 {
		t.Fatalf("unexpected baseline runtime state: %+v (ok=%v)", baseState, ok)
	}

	// Prepare a half-open candidate before outage.
	if err := m.RecordSuccess(ctx, probeUp.ID, domain.Usage{InputTokens: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Pool().Exec(ctx, `UPDATE upstream_runtime SET cooling_until = $2, consecutive_failures = 5 WHERE upstream_id = $1`,
		probeUp.ID, time.Now().Add(-10*time.Second)); err != nil {
		t.Fatal(err)
	}
	warmStates, err := m.States(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !warmStates[probeUp.ID].HalfOpen {
		t.Fatalf("expected probeUp half-open before outage: %+v", warmStates[probeUp.ID])
	}
	if _, err := m.List(ctx); err != nil {
		t.Fatal(err)
	}

	// Sanity: healthy PG probe claim mutual exclusion also holds.
	healthyProbe := createUpstream(t, st, "healthy-probe", true)
	if err := m.RecordSuccess(ctx, healthyProbe.ID, domain.Usage{InputTokens: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Pool().Exec(ctx, `UPDATE upstream_runtime SET cooling_until = $2 WHERE upstream_id = $1`,
		healthyProbe.ID, time.Now().Add(-5*time.Second)); err != nil {
		t.Fatal(err)
	}
	// Use a separate Manager so local mirror isn't polluted with active healthy lease on probeUp.
	otherHealthy := New(st, 1000, time.Minute)
	ok1, err1 := otherHealthy.ClaimHalfOpenProbe(ctx, healthyProbe.ID)
	ok2, err2 := otherHealthy.ClaimHalfOpenProbe(ctx, healthyProbe.ID)
	if err1 != nil || err2 != nil || !ok1 || ok2 {
		t.Fatalf("healthy probe lease exclusivity = %v/%v err=%v/%v", ok1, ok2, err1, err2)
	}

	// Cut PostgreSQL connectivity.
	proxy.stop()
	pingCtx, pingCancel := context.WithTimeout(context.Background(), 2*time.Second)
	pingErr := st.Pool().Ping(pingCtx)
	pingCancel()
	if pingErr == nil {
		t.Fatal("expected PG ping to fail after stopping TCP proxy")
	}

	start := make(chan struct{})
	errCh := make(chan error, 50*20)
	var probeWins atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start

			// Local probe lease mutual exclusion during PG outage.
			got, err := m.ClaimHalfOpenProbe(context.Background(), probeUp.ID)
			if err != nil {
				errCh <- fmt.Errorf("ClaimHalfOpenProbe err: %w", err)
			} else if got {
				probeWins.Add(1)
			}

			for iter := 0; iter < 3; iter++ {
				sctx, scancel := context.WithTimeout(context.Background(), 4*time.Second)
				states, sErr := m.States(sctx)
				scancel()
				if sErr != nil || states == nil {
					errCh <- fmt.Errorf("States during outage: %v", sErr)
				}

				release := m.BeginAttemptWithReservation(up1.ID, 64)
				if _, qErr := m.CurrentQuotaUsage(context.Background()); qErr != nil {
					errCh <- fmt.Errorf("CurrentQuotaUsage during outage: %v", qErr)
				}
				release()

				if _, fErr := m.RecordFailureWithCooldown(context.Background(), up1.ID, nil, true); fErr != nil {
					errCh <- fmt.Errorf("RecordFailureWithCooldown during outage: %v", fErr)
				}
				if _, cfErr := m.RecordCommittedFailure(context.Background(), up1.ID, domain.Usage{},
					domain.AttemptMetrics{RawBytes: 40, ResponseBytes: 20}, nil, false); cfErr != nil {
					errCh <- fmt.Errorf("RecordCommittedFailure during outage: %v", cfErr)
				}
			}
			views, lErr := m.List(context.Background())
			if lErr != nil || len(views) == 0 {
				errCh <- fmt.Errorf("List during outage: views=%d err=%v", len(views), lErr)
			}
			windows, wErr := m.CurrentUsageWindows(context.Background())
			if wErr != nil || windows == nil {
				errCh <- fmt.Errorf("CurrentUsageWindows during outage: %v", wErr)
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Error(err)
	}
	if probeWins.Load() != 1 {
		t.Fatalf("expected exactly 1 local half-open probe winner during outage, got %d", probeWins.Load())
	}

	localStates, err := m.States(ctx)
	if err != nil {
		t.Fatalf("States after outage rounds: %v", err)
	}
	localMain := localStates[up1.ID]
	// 50 workers * 3 iterations * (RecordFailure responded=true + RecordCommittedFailure) = 300 requests.
	if localMain.Usage.RequestCount != baseState.Usage.RequestCount+300 ||
		localMain.ConsecutiveFailures != baseState.ConsecutiveFailures+300 {
		t.Fatalf("local overlay did not account outage writes: got req=%d fail=%d, want req=%d fail=%d",
			localMain.Usage.RequestCount, localMain.ConsecutiveFailures,
			baseState.Usage.RequestCount+300, baseState.ConsecutiveFailures+300)
	}
	if localMain.SuccessEWMA == nil || *localMain.SuccessEWMA <= 0 || *localMain.SuccessEWMA >= *baseState.SuccessEWMA {
		t.Fatalf("local overlay SuccessEWMA = %+v (base %+v)", localMain.SuccessEWMA, baseState.SuccessEWMA)
	}
	if localMain.Usage.InputTokens < baseState.Usage.InputTokens+50*3*10 {
		t.Fatalf("local token fallback estimation missing: input=%d base=%d", localMain.Usage.InputTokens, baseState.Usage.InputTokens)
	}
	// Probe lease still active in States (excluded via CoolingUntil, HalfOpen false) — or closed only if none succeeded (none recorded result yet).
	probeView := localStates[probeUp.ID]
	if probeView.HalfOpen {
		t.Fatalf("probe lease lost in States after outage local claim: %+v", probeView)
	}

	// Restart proxy on the same port and verify PG recovery + replay consistency.
	proxy.mu.Lock()
	restartAddr := proxy.addr
	proxy.mu.Unlock()
	if restartAddr == "" {
		t.Fatal("proxy address lost")
	}
	if err := proxy.start(); err != nil {
		t.Fatalf("restart proxy on %s: %v", restartAddr, err)
	}

	// Allow brief moment for listener goroutine (listener is already listening before start returns).
	recStates, err := m.States(ctx)
	if err != nil {
		t.Fatalf("States after proxy restart: %v", err)
	}
	recMain := recStates[up1.ID]

	var pgFailures int
	var pgRequests int64
	var pgEWMA *float64
	if err := verifyStore.Pool().QueryRow(ctx, `SELECT consecutive_failures, request_count, success_ewma FROM upstream_runtime WHERE upstream_id = $1`, up1.ID).
		Scan(&pgFailures, &pgRequests, &pgEWMA); err != nil {
		t.Fatalf("query PG directly after flush: %v", err)
	}
	if pgFailures != localMain.ConsecutiveFailures || pgRequests != localMain.Usage.RequestCount || recMain.Usage.RequestCount != pgRequests {
		t.Fatalf("PG not eventually consistent after flush: pg=(fail=%d req=%d) local=(fail=%d req=%d) recReq=%d",
			pgFailures, pgRequests, localMain.ConsecutiveFailures, localMain.Usage.RequestCount, recMain.Usage.RequestCount)
	}
	if pgEWMA == nil || localMain.SuccessEWMA == nil || math.Abs(*pgEWMA-*localMain.SuccessEWMA) > 1e-9 {
		t.Fatalf("PG SuccessEWMA mismatch after replay: pg=%v local=%v", pgEWMA, localMain.SuccessEWMA)
	}

	// New post-recovery write goes straight through to PG.
	if err := m.RecordSuccess(ctx, up1.ID, domain.Usage{InputTokens: 7}); err != nil {
		t.Fatal(err)
	}
	var postReq int64
	var postFail int
	if err := verifyStore.Pool().QueryRow(ctx, `SELECT request_count, consecutive_failures FROM upstream_runtime WHERE upstream_id = $1`, up1.ID).
		Scan(&postReq, &postFail); err != nil {
		t.Fatal(err)
	}
	if postFail != 0 || postReq != localMain.Usage.RequestCount+1 {
		t.Fatalf("post-recovery write not persisted: req=%d fail=%d", postReq, postFail)
	}
}
