package protocol

import (
	"bytes"
	"encoding/json"
)

// maxPendingFrame 是允许持有的单帧上界，与 sseObserver 的 maxObservedEvent 同量级。
// 正常帧（含很大的 content 帧）远小于它；只有病态累积才会触顶。
const maxPendingFrame = 4 << 20

// UsageFrameFilter 隐藏网关代为请求 stream usage 后上游多补的那个 usage-only 帧。
// 客户端没有要求 include_usage 时，它看到的字节流必须与不注入时完全一致：其余字节
// 原样透传（含注释行、event 行、CRLF 与跨 chunk 拆分的帧），只丢掉 choices 为空且
// 带 usage 的那一帧。上游自愿同时带 choices 与 usage 的帧不受影响。
type UsageFrameFilter struct {
	pending     []byte
	passthrough bool
}

// Write 吃进一段上游原始字节，返回可以立即写给客户端的部分；不完整的尾帧留到下次。
func (f *UsageFrameFilter) Write(chunk []byte) []byte {
	if f.passthrough {
		return chunk
	}
	f.pending = append(f.pending, chunk...)
	if len(f.pending) > maxPendingFrame {
		// streaming 判定也接受 text/plain 与空 Content-Type，所以被当作流式转发的
		// 响应体不一定真是 SSE。一直没有空行时不能把整个响应体囤到 EOF：那既丢掉
		// 流式透传，也让内存随上游字节无限增长。触顶即放弃过滤、原样放行；
		// 用量记账仍由 observer 负责，不受影响。
		out := f.pending
		f.pending = nil
		f.passthrough = true
		return out
	}
	var out []byte
	for {
		end, ok := sseFrameEnd(f.pending)
		if !ok {
			break
		}
		frame := f.pending[:end]
		f.pending = f.pending[end:]
		if !usageOnlyFrame(frame) {
			out = append(out, frame...)
		}
	}
	if len(f.pending) == 0 {
		f.pending = f.pending[:0]
	}
	return out
}

// Flush 在流结束时吐出仍持有的尾部字节；尾部若正好是 usage-only 帧同样丢弃。
func (f *UsageFrameFilter) Flush() []byte {
	rest := f.pending
	f.pending = nil
	if usageOnlyFrame(rest) {
		return nil
	}
	return rest
}

// sseFrameEnd 返回首个完整 SSE 事件（以空行结束）的结束下标。行终止符兼容 LF、
// CRLF 与裸 CR；缓冲区末尾的孤立 CR 可能是被拆开的 CRLF，必须留待下一段字节。
func sseFrameEnd(buffer []byte) (int, bool) {
	start := 0
	for start < len(buffer) {
		end := start
		for end < len(buffer) && buffer[end] != '\n' && buffer[end] != '\r' {
			end++
		}
		if end == len(buffer) {
			return 0, false
		}
		next := end + 1
		if buffer[end] == '\r' {
			if next == len(buffer) {
				return 0, false
			}
			if buffer[next] == '\n' {
				next++
			}
		}
		if end == start {
			return next, true
		}
		start = next
	}
	return 0, false
}

func usageOnlyFrame(frame []byte) bool {
	data, ok := sseFrameData(frame)
	if !ok {
		return false
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	var event struct {
		Usage   json.RawMessage `json:"usage"`
		Choices json.RawMessage `json:"choices"`
	}
	if json.Unmarshal(trimmed, &event) != nil {
		return false
	}
	if len(event.Usage) == 0 || bytes.Equal(bytes.TrimSpace(event.Usage), []byte("null")) {
		return false
	}
	choices := bytes.TrimSpace(event.Choices)
	return len(choices) == 0 || bytes.Equal(choices, []byte("[]")) || bytes.Equal(choices, []byte("null"))
}

// sseFrameData 取出事件里所有 data 行并按 SSE 规则用换行拼接。行终止符兼容
// CRLF、LF 与裸 CR，与 sseFrameEnd 的边界判定保持一致。
func sseFrameData(frame []byte) ([]byte, bool) {
	normalized := bytes.ReplaceAll(frame, []byte("\r\n"), []byte("\n"))
	normalized = bytes.ReplaceAll(normalized, []byte("\r"), []byte("\n"))
	var data []byte
	found := false
	for _, line := range bytes.Split(normalized, []byte("\n")) {
		var value []byte
		switch {
		case bytes.HasPrefix(line, []byte("data:")):
			value = bytes.TrimPrefix(bytes.TrimPrefix(line, []byte("data:")), []byte(" "))
		case bytes.Equal(line, []byte("data")):
			value = nil
		default:
			continue
		}
		if found {
			data = append(data, '\n')
		}
		data = append(data, value...)
		found = true
	}
	return data, found
}
