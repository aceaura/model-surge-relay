package protocol

import (
	"bytes"
	"math/rand"
	"strings"
	"testing"
)

const usageFrame = "data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"choices\":[],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":5}}\n\n"

func filterAll(chunks ...string) string {
	var filter UsageFrameFilter
	var out bytes.Buffer
	for _, chunk := range chunks {
		out.Write(filter.Write([]byte(chunk)))
	}
	out.Write(filter.Flush())
	return out.String()
}

func TestUsageFrameFilterDropsOnlyUsageFrame(t *testing.T) {
	content := "data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\n"
	done := "data: [DONE]\n\n"
	stream := content + usageFrame + done
	got := filterAll(stream)
	want := content + done
	if got != want {
		t.Fatalf("stream = %q want %q", got, want)
	}
}

func TestUsageFrameFilterPreservesBytesAcrossArbitraryChunkSplits(t *testing.T) {
	content := "data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\n"
	stream := ": keep-alive\n\n" + content + usageFrame + "data: [DONE]\n\n"
	want := ": keep-alive\n\n" + content + "data: [DONE]\n\n"
	random := rand.New(rand.NewSource(20270102))
	for iteration := 0; iteration < 200; iteration++ {
		var chunks []string
		for remaining := stream; len(remaining) > 0; {
			size := 1 + random.Intn(7)
			if size > len(remaining) {
				size = len(remaining)
			}
			chunks = append(chunks, remaining[:size])
			remaining = remaining[size:]
		}
		if got := filterAll(chunks...); got != want {
			t.Fatalf("iteration %d chunks=%q: got %q want %q", iteration, chunks, got, want)
		}
	}
}

func TestUsageFrameFilterByteAtATime(t *testing.T) {
	content := "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n"
	stream := content + usageFrame + "data: [DONE]\n\n"
	var chunks []string
	for index := 0; index < len(stream); index++ {
		chunks = append(chunks, stream[index:index+1])
	}
	if got, want := filterAll(chunks...), content+"data: [DONE]\n\n"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestUsageFrameFilterKeepsCRLFAndBareCRVerbatim(t *testing.T) {
	crlf := "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\r\n\r\n"
	usageCRLF := strings.ReplaceAll(usageFrame, "\n", "\r\n")
	got := filterAll(crlf + usageCRLF + "data: [DONE]\r\n\r\n")
	if want := crlf + "data: [DONE]\r\n\r\n"; got != want {
		t.Fatalf("CRLF: got %q want %q", got, want)
	}

	bare := "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\r\r"
	usageBare := strings.ReplaceAll(usageFrame, "\n", "\r")
	got = filterAll(bare + usageBare + "data: [DONE]\r\r")
	if want := bare + "data: [DONE]\r\r"; got != want {
		t.Fatalf("bare CR: got %q want %q", got, want)
	}
}

func TestUsageFrameFilterKeepsFramesThatCarryChoices(t *testing.T) {
	both := "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}],\"usage\":{\"prompt_tokens\":1}}\n\n"
	nullUsage := "data: {\"choices\":[],\"usage\":null}\n\n"
	noUsage := "data: {\"choices\":[]}\n\n"
	stream := both + nullUsage + noUsage + usageFrame
	if got := filterAll(stream); got != both+nullUsage+noUsage {
		t.Fatalf("got %q", got)
	}
}

func TestUsageFrameFilterKeepsMultiLineDataAndComments(t *testing.T) {
	multi := "event: message\ndata: {\"choices\":[{\"delta\":{\"content\":\"a\"}}],\ndata: \"usage\":{\"prompt_tokens\":1}}\n\n"
	comment := ": ping\n\n"
	if got := filterAll(comment + multi + usageFrame); got != comment+multi {
		t.Fatalf("got %q", got)
	}
}

func TestUsageFrameFilterFlushHoldsAndDropsTrailingFrame(t *testing.T) {
	partial := "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}"
	var filter UsageFrameFilter
	if got := filter.Write([]byte(partial)); len(got) != 0 {
		t.Fatalf("incomplete frame must be held, got %q", got)
	}
	if got := string(filter.Flush()); got != partial {
		t.Fatalf("flush = %q want %q", got, partial)
	}

	trailingUsage := strings.TrimSuffix(usageFrame, "\n\n")
	var second UsageFrameFilter
	second.Write([]byte(trailingUsage))
	if got := second.Flush(); len(got) != 0 {
		t.Fatalf("trailing usage-only frame must be dropped, got %q", got)
	}
}

func TestUsageFrameFilterSplitCRLFDoesNotFakeBlankLine(t *testing.T) {
	// A chunk ending in CR must not be treated as a complete line terminator:
	// the following LF belongs to the same CRLF, and the frame is not yet ended.
	frame := "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\r\n\r\n"
	var filter UsageFrameFilter
	first := filter.Write([]byte(frame[:len(frame)-1]))
	if len(first) != 0 {
		t.Fatalf("frame must stay pending until its final LF arrives, got %q", first)
	}
	second := filter.Write([]byte(frame[len(frame)-1:]))
	if string(second) != frame {
		t.Fatalf("got %q want %q", second, frame)
	}
}
