package adminapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPutSettingsWithoutServiceReturnsErrorInsteadOfPanic(t *testing.T) {
	s := &Server{}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/admin/settings", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("putSettings panicked when Settings service is nil: %v", r)
		}
	}()
	s.putSettings(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 when settings service unavailable, got %d", rec.Code)
	}
}
