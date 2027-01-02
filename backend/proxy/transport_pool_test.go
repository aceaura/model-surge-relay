package proxy

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestUpstreamTransportKeepsBurstIdleConnectionsAlive(t *testing.T) {
	var newConns atomic.Int32
	var gateMu sync.Mutex
	releaseCh := make(chan struct{})
	arrived := 0

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gateMu.Lock()
		ch := releaseCh
		arrived++
		gateMu.Unlock()
		<-ch
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"ok"}`)
	}))
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			newConns.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()

	transport := newNativeTransport(5 * time.Second)
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}

	runWave := func(n int) {
		gateMu.Lock()
		releaseCh = make(chan struct{})
		ch := releaseCh
		arrived = 0
		gateMu.Unlock()

		done := make(chan error, n)
		for i := 0; i < n; i++ {
			go func() {
				resp, err := client.Get(srv.URL)
				if err != nil {
					done <- err
					return
				}
				_, err = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				done <- err
			}()
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			gateMu.Lock()
			a := arrived
			gateMu.Unlock()
			if a >= n {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("wave did not reach full concurrency")
			}
			time.Sleep(2 * time.Millisecond)
		}
		close(ch)
		for i := 0; i < n; i++ {
			if err := <-done; err != nil {
				t.Fatalf("request failed: %v", err)
			}
		}
	}

	runWave(8)
	before := newConns.Load()
	runWave(8)
	after := newConns.Load()
	if after != before {
		t.Fatalf("8 idle keep-alive connections must be pooled and reused for next burst, got %d new TCP connections (idle pool too small)", after-before)
	}
}
