package svclog

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestRingWrapIncrementalLimitAndReset(t *testing.T) {
	t.Parallel()
	ring := NewRing(3)
	for index := 1; index <= 4; index++ {
		ring.Append(Entry{Message: fmt.Sprint(index), Time: time.Unix(int64(index), 0)})
	}
	entries, next, reset := ring.Since(1, 2)
	if reset || next != 3 || len(entries) != 2 || entries[0].Seq != 2 || entries[1].Seq != 3 {
		t.Fatalf("Since(1,2) = entries %#v next=%d reset=%v", entries, next, reset)
	}
	entries, next, reset = ring.Since(next, 10)
	if reset || next != 4 || len(entries) != 1 || entries[0].Message != "4" {
		t.Fatalf("Since(3,10) = entries %#v next=%d reset=%v", entries, next, reset)
	}
	entries, next, reset = ring.Since(0, 10)
	if !reset || next != 4 || len(entries) != 3 || entries[0].Seq != 2 {
		t.Fatalf("stale Since = entries %#v next=%d reset=%v", entries, next, reset)
	}
	entries, next, reset = ring.Since(4, 10)
	if reset || next != 4 || len(entries) != 0 {
		t.Fatalf("current Since = entries %#v next=%d reset=%v", entries, next, reset)
	}
	entries, next, reset = ring.Since(99, 10)
	if !reset || next != 4 || len(entries) != 3 {
		t.Fatalf("future Since = entries %#v next=%d reset=%v", entries, next, reset)
	}
}

func TestRingClearKeepsSequenceAndCopiesAttrs(t *testing.T) {
	t.Parallel()
	ring := NewRing(0)
	attrs := map[string]any{"nested": map[string]any{"key": "value"}}
	stored := ring.Append(Entry{Message: "one", Attrs: attrs})
	attrs["nested"].(map[string]any)["key"] = "changed"
	entries, _, _ := ring.Since(0, 1)
	if entries[0].Attrs["nested"].(map[string]any)["key"] != "value" {
		t.Fatal("Ring retained caller-owned attribute map")
	}
	entries[0].Attrs["nested"].(map[string]any)["key"] = "mutated"
	again, _, _ := ring.Since(0, 1)
	if again[0].Attrs["nested"].(map[string]any)["key"] != "value" {
		t.Fatal("Since exposed mutable ring storage")
	}
	if stored.Seq != 1 || stored.Source != "server" {
		t.Fatalf("stored entry = %#v", stored)
	}
	ring.Clear()
	entries, next, reset := ring.Since(1, 10)
	if reset || next != 1 || len(entries) != 0 {
		t.Fatalf("Since after Clear = %#v next=%d reset=%v", entries, next, reset)
	}
	_, _, reset = ring.Since(0, 10)
	if !reset {
		t.Fatal("stale cursor after Clear did not reset")
	}
	if got := ring.Append(Entry{Message: "two"}).Seq; got != 2 {
		t.Fatalf("sequence after Clear = %d", got)
	}
}

func TestRingConcurrentAppend(t *testing.T) {
	t.Parallel()
	ring := NewRing(2000)
	var wait sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for index := 0; index < 250; index++ {
				ring.Append(Entry{Message: "concurrent"})
			}
		}()
	}
	wait.Wait()
	entries, next, reset := ring.Since(0, 0)
	if reset || next != 2000 || len(entries) != 2000 {
		t.Fatalf("concurrent ring len=%d next=%d reset=%v", len(entries), next, reset)
	}
	for index, entry := range entries {
		if entry.Seq != uint64(index+1) {
			t.Fatalf("entry %d has seq %d", index, entry.Seq)
		}
	}
}
