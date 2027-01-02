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
		index := bytes.IndexByte(o.buffer, '\n')
		if index < 0 {
			return
		}
		line := string(bytes.TrimSuffix(o.buffer[:index], []byte{'\r'}))
		o.buffer = append(o.buffer[:0], o.buffer[index+1:]...)
		o.consumeLine(line)
	}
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
	if evType == "response.completed" || evType == "message_stop" {
		o.completed = true
	}
	trimmed := bytes.TrimSpace([]byte(data))
	if len(trimmed) > 0 && trimmed[0] == '{' {
		if isErr, st, bill := InspectErrorJSON(trimmed); isErr {
			if !o.failed {
				o.failed = true
				o.errStatus = st
				o.errBill = bill
			}
		}
		var hdr struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(trimmed, &hdr) == nil && (hdr.Type == "response.completed" || hdr.Type == "message_stop") {
			o.completed = true
		}
	}
	o.usage = o.onEvent([]byte(data), o.usage)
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
	if len(o.buffer) != 0 {
		line := string(bytes.TrimSuffix(o.buffer, []byte{'\r'}))
		o.buffer = nil
		o.consumeLine(line)
	}
	o.dispatch()
}

func (o *sseObserver) Usage() domain.Usage {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.usage
}
