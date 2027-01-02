package protocol

import (
	"bytes"
	"testing"
)

// streaming 判定包含 text/plain 与空 Content-Type，所以被当作流式转发的响应体
// 不一定真是 SSE。没有任何空行时过滤器不能把整个响应体囤到 EOF：那既破坏流式
// 透传，也让服务端内存随上游字节无限增长。超过上界必须放弃过滤、原样放行。
func TestUsageFrameFilterBoundsBufferingOnFramelessStream(t *testing.T) {
	f := &UsageFrameFilter{}
	chunk := bytes.Repeat([]byte("a"), 64<<10)
	const rounds = 200 // 12.5MiB，远超单帧上界
	var streamed, total []byte
	for i := 0; i < rounds; i++ {
		out := f.Write(chunk)
		streamed = append(streamed, out...)
		total = append(total, out...)
	}
	if len(streamed) == 0 {
		t.Fatal("filter must release a frameless body before EOF instead of buffering it all")
	}
	total = append(total, f.Flush()...)
	if want := bytes.Repeat(chunk, rounds); !bytes.Equal(total, want) {
		t.Fatalf("frameless stream must pass through verbatim: got %d bytes, want %d", len(total), len(want))
	}
}

// 上界只针对病态累积：正常的大帧（远小于上界）仍要正确隐藏 usage-only 帧。
func TestUsageFrameFilterStillHidesUsageAfterLargeContentFrame(t *testing.T) {
	f := &UsageFrameFilter{}
	big := "data: {\"choices\":[{\"delta\":{\"content\":\"" + string(bytes.Repeat([]byte("x"), 1<<20)) + "\"}}]}\n\n"
	usage := "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":5}}\n\n"
	done := "data: [DONE]\n\n"
	var got []byte
	got = append(got, f.Write([]byte(big))...)
	got = append(got, f.Write([]byte(usage))...)
	got = append(got, f.Write([]byte(done))...)
	got = append(got, f.Flush()...)
	if want := big + done; string(got) != want {
		t.Fatalf("large content frame broke usage hiding: got %d bytes, want %d", len(got), len(want))
	}
}
