package protocol

import "testing"

func TestInspectErrorObjectClassifiesClientRequestErrorsAs400(t *testing.T) {
	cases := []string{
		`{"error":{"code":"context_length_exceeded","type":"invalid_request_error","message":"This model's maximum context length is 128000 tokens"}}`,
		`{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: 220000 tokens > 200000 maximum"}}`,
		`{"error":{"type":"invalid_request_error","message":"Unsupported parameter: foo"}}`,
	}
	for _, raw := range cases {
		isErr, st, bill := InspectErrorJSON([]byte(raw))
		if !isErr || st != 400 || bill {
			t.Fatalf("client request error must be semantic 400 non-billing, got isErr=%v st=%d bill=%v for %s", isErr, st, bill, raw)
		}
	}
	// Rate-limit / overload errors carrying request-ish wording must keep their semantic codes.
	_, rlSt, _ := InspectErrorJSON([]byte(`{"type":"error","error":{"type":"rate_limit_error","message":"rate limit exceeded"}}`))
	if rlSt != 429 {
		t.Fatalf("rate_limit_error semantic status must remain 429, got %d", rlSt)
	}
}
