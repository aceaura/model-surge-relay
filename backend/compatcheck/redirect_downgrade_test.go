package compatcheck

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestCheckRedirectRejectsHTTPSDowngradeOnSameHostAndPort(t *testing.T) {
	r := NewRunner(nil, nil)
	orig := &http.Request{URL: &url.URL{Scheme: "https", Host: "upstream.example:8443", Path: "/v1/chat/completions"}}
	downgrade := &http.Request{URL: &url.URL{Scheme: "http", Host: "upstream.example:8443", Path: "/cleartext"}}
	upgradeFromHTTP := &http.Request{URL: &url.URL{Scheme: "https", Host: "upstream.example:8080", Path: "/secure"}}
	httpOrig := &http.Request{URL: &url.URL{Scheme: "http", Host: "upstream.example:8080", Path: "/start"}}

	if err := r.client.CheckRedirect(downgrade, []*http.Request{orig}); err == nil {
		t.Fatal("https -> http downgrade on identical host:port must be rejected before request is sent")
	}
	if err := r.client.CheckRedirect(upgradeFromHTTP, []*http.Request{httpOrig}); err != nil {
		t.Fatalf("http -> https upgrade on same host must remain allowed: %v", err)
	}
}

func TestProbeClientStillFollowsSameHostHTTPRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/final", http.StatusTemporaryRedirect)
			return
		}
		w.WriteHeader(200)
	}))
	defer srv.Close()

	r := NewRunner(nil, nil)
	resp, err := r.client.Get(srv.URL + "/start")
	if err != nil {
		t.Fatalf("same-host http redirect should still be followed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("expected final 200 after same-host redirect, got status=%d", resp.StatusCode)
	}
}
