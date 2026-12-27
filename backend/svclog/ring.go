// Package svclog keeps a bounded in-memory view of process logs.
package svclog

import (
	"sync"
	"time"
)

const DefaultCapacity = 2000

type Entry struct {
	Seq     uint64         `json:"seq"`
	Time    time.Time      `json:"time"`
	Level   string         `json:"level"`
	Source  string         `json:"source"`
	Message string         `json:"message"`
	Attrs   map[string]any `json:"attrs,omitempty"`
}

type Ring struct {
	mu       sync.Mutex
	entries  []Entry
	capacity int
	head     int
	count    int
	sequence uint64
}

// NewRing creates a ring. Non-positive capacities select the required 2000-entry
// default; sequence numbers are monotonic for the lifetime of the ring.
func NewRing(capacity int) *Ring {
	if capacity <= 0 {
		capacity = DefaultCapacity
	}
	return &Ring{entries: make([]Entry, capacity), capacity: capacity}
}

// Append adds an entry and returns its stored copy with a sequence assigned.
func (r *Ring) Append(entry Entry) Entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sequence++
	entry.Seq = r.sequence
	if entry.Time.IsZero() {
		entry.Time = time.Now().UTC()
	}
	if entry.Source == "" {
		entry.Source = "server"
	}
	entry.Level = normalizeStringLevel(entry.Level)
	entry = cloneEntry(entry)
	index := (r.head + r.count) % r.capacity
	if r.count == r.capacity {
		index = r.head
		r.head = (r.head + 1) % r.capacity
	} else {
		r.count++
	}
	r.entries[index] = entry
	return cloneEntry(entry)
}

// Since returns entries newer than seq. reset indicates that the requested
// position is no longer available and the client should discard local history.
func (r *Ring) Since(seq uint64, limit int) (entries []Entry, next uint64, reset bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if limit <= 0 || limit > r.capacity {
		limit = r.capacity
	}
	latest := r.sequence
	next = seq
	if r.count == 0 {
		if seq != latest {
			return []Entry{}, latest, true
		}
		return []Entry{}, latest, false
	}
	oldest := r.entries[r.head].Seq
	if seq > latest || seq+1 < oldest {
		reset = true
	}
	start := 0
	if !reset && seq >= oldest {
		offset := seq - oldest + 1
		if offset >= uint64(r.count) {
			return []Entry{}, latest, false
		}
		start = int(offset)
	}
	available := r.count - start
	if available > limit {
		available = limit
	}
	entries = make([]Entry, 0, available)
	for index := 0; index < available; index++ {
		entry := r.entries[(r.head+start+index)%r.capacity]
		entries = append(entries, cloneEntry(entry))
	}
	if len(entries) > 0 {
		next = entries[len(entries)-1].Seq
	} else {
		next = latest
	}
	return entries, next, reset
}

// Clear removes visible entries without resetting the sequence stream.
func (r *Ring) Clear() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.head = 0
	r.count = 0
}

func cloneEntry(entry Entry) Entry {
	if entry.Attrs != nil {
		entry.Attrs = cloneAttrs(entry.Attrs)
	}
	return entry
}

func cloneAttrs(attrs map[string]any) map[string]any {
	cloned := make(map[string]any, len(attrs))
	for key, value := range attrs {
		switch typed := value.(type) {
		case map[string]any:
			cloned[key] = cloneAttrs(typed)
		case []any:
			cloned[key] = append([]any(nil), typed...)
		default:
			cloned[key] = value
		}
	}
	return cloned
}

// Push appends a preformatted debug line with string level and source.
// It satisfies the EventSink interface used by proxy and gateway.
func (r *Ring) Push(level, source, msg string) {
	r.Append(Entry{Level: level, Source: source, Message: msg})
}
