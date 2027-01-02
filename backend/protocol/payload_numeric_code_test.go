package protocol

import "testing"

func TestInspectErrorObjectUsesNumericHTTPStatusCodeFallback(t *testing.T) {
	isErr, st, bill := InspectErrorJSON([]byte(`{"error":{"code":429,"message":"请求频率超限"}}`))
	if !isErr || st != 429 || bill {
		t.Fatalf("numeric code 429 must map to HTTP 429, got isErr=%v st=%d bill=%v", isErr, st, bill)
	}
	isErr, st, bill = InspectErrorJSON([]byte(`{"error":{"code":"402","message":"付款异常"}}`))
	if !isErr || st != 402 || !bill {
		t.Fatalf("code '402' must map to payment 402 with billing flag, got isErr=%v st=%d bill=%v", isErr, st, bill)
	}
	// Non-HTTP vendor business codes (e.g. 10001) must not be treated as HTTP status.
	_, st, _ = InspectErrorJSON([]byte(`{"error":{"code":10001,"message":"custom failure"}}`))
	if st != 503 {
		t.Fatalf("non-HTTP vendor code 10001 must fall back to default 503, got %d", st)
	}
}
