package proxy

import "testing"

func TestNoContent204IsValidBodylessResponseNotBadBody(t *testing.T) {
	for _, status := range []int{204, 205} {
		rp := DefaultRetryPolicy()
		res, _ := runPayloadCase(t, rp, status, "", "", nil, false)
		if res.BadBody || !res.Committed || !res.Complete || res.Status != status {
			t.Fatalf("HTTP %d is defined as bodyless success and must pass through, got %+v", status, res)
		}
	}
}
