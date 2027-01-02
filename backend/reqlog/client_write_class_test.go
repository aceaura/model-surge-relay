package reqlog

import "testing"

func TestStatusClassMapsClientWriteFailureToCanceledNotSuccess(t *testing.T) {
	if got := StatusClass(200, "client_write"); got != StatusCanceled {
		t.Fatalf("client_write after 200 headers must be StatusCanceled (client never got full body), got %q", got)
	}
}
