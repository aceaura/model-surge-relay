package protocol

import "testing"

func TestInspectErrorObjectReadsNestedResponseErrorInFailedEvent(t *testing.T) {
	isErr, st, bill := InspectErrorJSON([]byte(
		`{"type":"response.failed","response":{"id":"resp_1","status":"failed","error":{"code":"insufficient_quota","type":"insufficient_quota","message":"You exceeded your current quota"}}}`))
	if !isErr || st != 402 || !bill {
		t.Fatalf("nested response.error insufficient_quota must map to 402 billing, got isErr=%v st=%d bill=%v", isErr, st, bill)
	}
	_, rlSt, rlBill := InspectErrorJSON([]byte(
		`{"type":"response.failed","response":{"status":"failed","error":{"code":"rate_limit_exceeded","type":"requests","message":"Rate limit reached for requests"}}}`))
	if rlSt != 429 || rlBill {
		t.Fatalf("nested rate_limit_exceeded must map to 429 non-billing, got st=%d bill=%v", rlSt, rlBill)
	}
}
