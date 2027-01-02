package adminapi

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestUsageTrendAndBreakdownRejectInvalidEnumsWith400(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{
		"/admin/usage/trend?bucket=week",
		"/admin/usage/breakdown",
		"/admin/usage/breakdown?by=foo",
	} {
		rec := f.request(t, http.MethodGet, path, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("GET %s status = %d body=%s, want 400", path, rec.Code, rec.Body.String())
		}
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if body["error"].(map[string]any)["code"] != "invalid_request" {
			t.Fatalf("GET %s code = %v, want invalid_request", path, body["error"])
		}
	}
}
