package reqlog

import (
	"strings"
	"testing"
)

func TestRedactRequestRemovesNestedImagesAndRemoteURLs(t *testing.T) {
	raw := []byte(`{"custom":{"blocks":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"SECRETBASE64"}},{"type":"image_url","image_url":{"url":"https://example.invalid/private.png"}}}],"raw":"data:image/png;base64,MORESECRET"}`)
	redacted := string(RedactRequest(raw))
	for _, secret := range []string{"SECRETBASE64", "https://example.invalid/private.png", "MORESECRET"} {
		if strings.Contains(redacted, secret) {
			t.Fatalf("redacted request leaked %q: %s", secret, redacted)
		}
	}
}
