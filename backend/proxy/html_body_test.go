package proxy

import "testing"

func TestHTMLBodyOn200IsNotValidCompletionBody(t *testing.T) {
	rp := DefaultRetryPolicy()
	html := "<!DOCTYPE html><html><body><h1>Attention Required! Cloudflare</h1></body></html>"
	res, w := runPayloadCase(t, rp, 200, "text/html; charset=utf-8", html, nil, false)
	if !res.BadBody || res.Committed {
		t.Fatalf("200 text/html page is a WAF/error interstitial, must be BadBody uncommitted so gateway switches: %+v", res)
	}
	if w.Body.Len() != 0 {
		t.Fatalf("HTML interstitial body must not leak to client before validation, got %q", w.Body.String())
	}
}
