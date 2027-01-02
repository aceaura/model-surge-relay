package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestHTMLInterstitial200SwitchesUpstreamAndDoesNotRecordSuccess(t *testing.T) {
	f := newFixture(t, 3)
	waf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(200)
		_, _ = io.WriteString(w, "<html><body>WAF challenge page</body></html>")
	}))
	defer waf.Close()
	ok := statusServer(200, nil, nil, nil, 0)
	defer ok.Close()

	_, members := f.route(t, draft("waf-a", waf.URL, domain.OpenAIChat), draft("ok-b", ok.URL, domain.OpenAIChat))
	rec := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "WAF challenge") {
		t.Fatalf("expected failover to healthy JSON upstream instead of HTML page: code=%d body=%s", rec.Code, rec.Body.String())
	}
	states, err := f.runtime.States(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st := states[members[0].ID]; st.ConsecutiveFailures == 0 {
		t.Fatalf("upstream serving HTML interstitial must be marked failed (not success): %+v", st)
	}
}
