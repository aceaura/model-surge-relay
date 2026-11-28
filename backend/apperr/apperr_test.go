package apperr

import (
	"errors"
	"strings"
	"testing"
)

func TestFromHidesInternalDetails(t *testing.T) {
	e := From(errors.New("secret-key and /private/database.db"))
	if e.Message != "internal server error" || strings.Contains(e.Message, "secret") {
		t.Fatalf("unsafe error: %+v", e)
	}
}
