package protocol

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

const maxObservedEvent = 4 << 20

// sseObserver incrementally parses only data fields. The original bytes never
// pass through this type on their way to the client.
type sseObserver struct {
	mu        sync.Mutex
	buffer    []byte
	data      []string
	usage     domain.Usage
	onEvent   func([]byte, domain.Usage) domain.Usage
	finished  bool
	failed    bool
	errStatus int
	errBill   bool
	completed bool
	eventType string
}

func newSSEObserver(onEvent func([]byte, domain.Usage) domain.Usage) StreamObserver {
	return &sseObserver{buffer: make([]byte, 0, 4096), onEvent: onEvent}
}

func (o *sseObserver) Observe(chunk []byte) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.finished || len(o.buffer)+len(chunk) > maxObservedEvent {
		// Statistics are optional; never let observation grow without bound.
		o.buffer = o.buffer[:0]
		o.data = nil
		return
	}
	o.buffer = append(o.buffer, chunk...)
	for {
		line, ok := o.nextLine(false)
		if !ok {
			return
		}
		o.consumeLine(line)
	}
}

// nextLine extracts one SSE line terminated by LF, CRLF or bare CR (all three are
// valid per the SSE specification). On non-final reads a trailing CR is held back
// until the next byte arrives so a chunk-split CRLF never injects a fake blank line.
func (o *sseObserver) nextLine(final bool) (string, bool) {
	for i := 0; i < len(o.buffer); i++ {
		b := o.buffer[i]
		if b != '\n' && b != '\r' {
			continue
		}
		if b == '\r' && i+1 == len(o.buffer) && !final {
			return "", false
		}
		line := string(o.buffer[:i])
		advance := i + 1
		if b == '\r' && advance < len(o.buffer) && o.buffer[advance] == '\n' {
			advance++
		}
		o.buffer = append(o.buffer[:0], o.buffer[advance:]...)
		return line, true
	}
	if final && len(o.buffer) > 0 {
		line := string(o.buffer)
		o.buffer = nil
		return line, true
	}
	return "", false
}

func (o *sseObserver) consumeLine(line string) {
	if line == "" {
		o.dispatch()
		return
	}
	if strings.HasPrefix(line, "data:") {
		value := strings.TrimPrefix(line, "data:")
		value = strings.TrimPrefix(value, " ")
		o.data = append(o.data, value)
	} else if strings.HasPrefix(line, "event:") {
		value := strings.TrimPrefix(line, "event:")
		o.eventType = strings.TrimPrefix(value, " ")
	}
}

func (o *sseObserver) dispatch() {
	evType := o.eventType
	o.eventType = ""
	if len(o.data) == 0 {
		return
	}
	data := strings.Join(o.data, "\n")
	o.data = nil
	if strings.TrimSpace(data) == "[DONE]" {
		o.completed = true
		return
	}
	if isStreamCompleteType(evType) {
		o.completed = true
	}
	trimmed := bytes.TrimSpace([]byte(data))
	if len(trimmed) > 0 && trimmed[0] == '{' {
		// Parse once per JSON frame for both error inspection and terminal type;
		// previously InspectErrorJSON plus hdr unmarshal parsed the same frame twice.
		var obj map[string]any
		if json.Unmarshal(trimmed, &obj) == nil && obj != nil {
			if isErr, st, bill := InspectErrorObject(obj); isErr && !o.failed {
				o.failed = true
				o.errStatus = st
				o.errBill = bill
			}
			if t, ok := obj["type"].(string); ok && isStreamCompleteType(t) {
				o.completed = true
			}
		}
	}
	o.usage = o.onEvent([]byte(data), o.usage)
}

// isStreamCompleteType matches protocol terminal events that legitimately end a
// response stream, including Responses' response.incomplete (max_output_tokens).
func isStreamCompleteType(t string) bool {
	return t == "response.completed" || t == "response.incomplete" || t == "message_stop"
}

func (o *sseObserver) Completed() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.completed
}

func (o *sseObserver) StreamError() (bool, int, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.failed, o.errStatus, o.errBill
}

func (o *sseObserver) Finish() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.finished {
		return
	}
	o.finished = true
	for {
		line, ok := o.nextLine(true)
		if !ok {
			break
		}
		o.consumeLine(line)
	}
	o.dispatch()
}

func (o *sseObserver) Usage() domain.Usage {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.usage
}
