package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

// OpenAI 协议的流式响应默认不带 usage：只有请求里显式要求
// stream_options.include_usage 时才会在末尾补一个 usage 帧。网关若不代为要求，
// 客户端没写这个字段时用量只能按字节估算（SSE 框架字节也算进去），用量页与
// 成本/配额策略全部失真。代为要求后多出的那一帧必须对客户端隐藏。
type streamUsageUpstream struct {
	mu             sync.Mutex
	includeUsage   bool
	rawBody        []byte
	sawStreamOpts  bool
	usageFrameSent bool
}

func (u *streamUsageUpstream) snapshot() (bool, []byte, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.includeUsage, append([]byte(nil), u.rawBody...), u.sawStreamOpts
}

func newStreamUsageUpstream(t *testing.T, protocol domain.Protocol) (*httptest.Server, *streamUsageUpstream) {
	t.Helper()
	state := &streamUsageUpstream{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body struct {
			StreamOptions *struct {
				IncludeUsage *bool `json:"include_usage"`
			} `json:"stream_options"`
		}
		_ = json.Unmarshal(raw, &body)
		include := body.StreamOptions != nil && body.StreamOptions.IncludeUsage != nil && *body.StreamOptions.IncludeUsage
		state.mu.Lock()
		state.includeUsage = include
		state.rawBody = raw
		state.sawStreamOpts = body.StreamOptions != nil
		state.usageFrameSent = include
		state.mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher := w.(http.Flusher)
		switch protocol {
		case domain.OpenAIResponses:
			_, _ = fmt.Fprint(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n")
			flusher.Flush()
			_, _ = fmt.Fprint(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":12,\"output_tokens\":6}}}\n\n")
		case domain.Anthropic:
			_, _ = fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":13}}}\n\n")
			flusher.Flush()
			_, _ = fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"text\":\"hi\"}}\n\n")
			flusher.Flush()
			_, _ = fmt.Fprint(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":7}}\n\n")
			flusher.Flush()
			_, _ = fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
		default:
			_, _ = fmt.Fprint(w, "data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\n")
			flusher.Flush()
			if include {
				_, _ = fmt.Fprint(w, "data: {\"id\":\"c1\",\"choices\":[],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":5}}\n\n")
				flusher.Flush()
			}
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		}
		flusher.Flush()
	}))
	t.Cleanup(server.Close)
	return server, state
}

func awaitUsage(t *testing.T, f *fixture, upstreamID string) domain.Usage {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		states, _ := f.runtime.States(context.Background())
		state := states[upstreamID]
		if state.Usage.RequestCount == 1 {
			return state.Usage
		}
		if time.Now().After(deadline) {
			t.Fatalf("streaming response was not recorded: %+v", state)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStreamingUsageAccountedWhenClientOmitsIncludeUsage(t *testing.T) {
	f := newFixture(t, 3)
	upstream, state := newStreamUsageUpstream(t, domain.OpenAIChat)
	_, members := f.route(t, draft("member", upstream.URL, domain.OpenAIChat))

	response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public","stream":true}`)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	usage := awaitUsage(t, f, members[0].ID)
	if usage.InputTokens != 11 || usage.OutputTokens != 5 {
		t.Fatalf("streaming usage must use the upstream's real counts, got %+v", usage)
	}
	include, _, _ := state.snapshot()
	if !include {
		t.Fatal("gateway must ask the upstream for stream usage on the client's behalf")
	}
	body := response.Body.String()
	if strings.Contains(body, `"usage"`) {
		t.Fatalf("client that never asked for include_usage must not see the extra usage frame: %s", body)
	}
	want := "data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\n" + "data: [DONE]\n\n"
	if body != want {
		t.Fatalf("client stream must stay byte-identical:\n got %q\nwant %q", body, want)
	}
}

func TestInjectedUsageFrameKeepsClientStreamByteIdentical(t *testing.T) {
	// 同一上游、同一回复：客户端显式关闭 include_usage（网关注入被抑制）与完全省略
	// 该字段（网关代为索取）两种情况下，客户端收到的字节必须完全一致。
	f := newFixture(t, 3)
	upstream, _ := newStreamUsageUpstream(t, domain.OpenAIChat)
	_, _ = f.route(t, draft("member", upstream.URL, domain.OpenAIChat))

	explicitOff := f.call(t, domain.OpenAIChat.Path(),
		`{"model":"public","stream":true,"stream_options":{"include_usage":false}}`)
	omitted := f.call(t, domain.OpenAIChat.Path(), `{"model":"public","stream":true}`)
	if explicitOff.Code != http.StatusOK || omitted.Code != http.StatusOK {
		t.Fatalf("status = %d/%d", explicitOff.Code, omitted.Code)
	}
	if explicitOff.Body.String() != omitted.Body.String() {
		t.Fatalf("injection changed the client-visible stream:\n off=%q\n omitted=%q",
			explicitOff.Body.String(), omitted.Body.String())
	}
	if strings.Contains(omitted.Body.String(), `"usage"`) {
		t.Fatalf("usage frame leaked to the client: %s", omitted.Body.String())
	}
}

func TestClientRequestedIncludeUsageIsForwardedVerbatim(t *testing.T) {
	f := newFixture(t, 3)
	upstream, _ := newStreamUsageUpstream(t, domain.OpenAIChat)
	_, members := f.route(t, draft("member", upstream.URL, domain.OpenAIChat))

	response := f.call(t, domain.OpenAIChat.Path(),
		`{"model":"public","stream":true,"stream_options":{"include_usage":true}}`)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	body := response.Body.String()
	if !strings.Contains(body, `"usage":{"prompt_tokens":11,"completion_tokens":5}`) {
		t.Fatalf("a client that asked for usage must still receive the usage frame: %s", body)
	}
	if usage := awaitUsage(t, f, members[0].ID); usage.InputTokens != 11 || usage.OutputTokens != 5 {
		t.Fatalf("usage = %+v", usage)
	}
}

func TestClientExplicitIncludeUsageFalseIsRespected(t *testing.T) {
	f := newFixture(t, 3)
	upstream, state := newStreamUsageUpstream(t, domain.OpenAIChat)
	_, _ = f.route(t, draft("member", upstream.URL, domain.OpenAIChat))

	response := f.call(t, domain.OpenAIChat.Path(),
		`{"model":"public","stream":true,"stream_options":{"include_usage":false}}`)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d", response.Code)
	}
	include, raw, _ := state.snapshot()
	if include {
		t.Fatalf("explicit include_usage=false must not be overridden: %s", raw)
	}
	if strings.Contains(response.Body.String(), `"usage"`) {
		t.Fatalf("unexpected usage frame: %s", response.Body.String())
	}
}

func TestStripStreamOptionsSuppressesUsageInjection(t *testing.T) {
	f := newFixture(t, 3)
	upstream, state := newStreamUsageUpstream(t, domain.OpenAIChat)
	input := draft("member", upstream.URL, domain.OpenAIChat)
	input.Strip = []string{"stream_options"}
	_, _ = f.route(t, input)

	response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public","stream":true}`)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	if _, raw, saw := state.snapshot(); saw {
		t.Fatalf("strip stream_options must win over usage injection: %s", raw)
	}
}

func TestNonStreamRequestGetsNoStreamOptions(t *testing.T) {
	f := newFixture(t, 3)
	upstream, state := newStreamUsageUpstream(t, domain.OpenAIChat)
	_, _ = f.route(t, draft("member", upstream.URL, domain.OpenAIChat))

	response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d", response.Code)
	}
	if _, raw, saw := state.snapshot(); saw {
		t.Fatalf("non-stream request must not carry stream_options: %s", raw)
	}
}

func testUsageInjectionSkipsOtherProtocols(t *testing.T, protocol domain.Protocol, wantInput, wantOutput int64) {
	t.Helper()
	f := newFixture(t, 3)
	upstream, state := newStreamUsageUpstream(t, protocol)
	_, members := f.route(t, draft("member", upstream.URL, protocol))

	response := f.call(t, protocol.Path(), `{"model":"public","stream":true}`)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	if _, raw, saw := state.snapshot(); saw {
		t.Fatalf("%s already reports usage in its terminal event; no injection wanted: %s", protocol, raw)
	}
	usage := awaitUsage(t, f, members[0].ID)
	if usage.InputTokens != wantInput || usage.OutputTokens != wantOutput {
		t.Fatalf("%s usage = %+v want input=%d output=%d", protocol, usage, wantInput, wantOutput)
	}
	if !strings.Contains(response.Body.String(), "hi") {
		t.Fatalf("%s client stream lost content: %s", protocol, response.Body.String())
	}
}

func TestUsageInjectionSkipsOtherProtocols(t *testing.T) {
	t.Run("responses", func(t *testing.T) {
		testUsageInjectionSkipsOtherProtocols(t, domain.OpenAIResponses, 12, 6)
	})
	t.Run("anthropic", func(t *testing.T) {
		testUsageInjectionSkipsOtherProtocols(t, domain.Anthropic, 13, 7)
	})
}
func TestVoluntaryUsageFrameAlsoHiddenFromClientThatDidNotAsk(t *testing.T) {
	// 有些厂商无论是否请求都补 usage-only 帧。新契约统一为「客户端没要求
	// include_usage 就不给 usage-only 帧」，记账仍取真实值。
	f := newFixture(t, 3)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher := w.(http.Flusher)
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")
		flusher.Flush()
		_, _ = fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":5}}\n\n")
		flusher.Flush()
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer upstream.Close()
	_, members := f.route(t, draft("member", upstream.URL, domain.OpenAIChat))

	response := f.call(t, domain.OpenAIChat.Path(), `{"model":"public","stream":true}`)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d", response.Code)
	}
	want := "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\ndata: [DONE]\n\n"
	if response.Body.String() != want {
		t.Fatalf("client stream = %q want %q", response.Body.String(), want)
	}
	if usage := awaitUsage(t, f, members[0].ID); usage.InputTokens != 11 || usage.OutputTokens != 5 {
		t.Fatalf("usage must still come from the upstream frame: %+v", usage)
	}
}
