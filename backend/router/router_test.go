package router

import (
	"reflect"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestSelectFiltersAndSorts(t *testing.T) {
	now := time.Now().UTC()
	until := now.Add(time.Minute)
	members := []domain.Member{
		{ID: "b", Name: "b", Protocol: domain.OpenAIChat, Enabled: true, Position: 2},
		{ID: "a", Name: "a", Protocol: domain.OpenAIChat, Enabled: true, Position: 1},
		{ID: "disabled", Name: "d", Protocol: domain.OpenAIChat, Enabled: false, Position: 0},
		{ID: "other", Name: "o", Protocol: domain.Anthropic, Enabled: true, Position: 0},
		{ID: "cool", Name: "c", Protocol: domain.OpenAIChat, Enabled: true, Position: 3},
		{ID: "tried", Name: "t", Protocol: domain.OpenAIChat, Enabled: true, Position: 4},
		{ID: "expired", Name: "e", Protocol: domain.OpenAIChat, Enabled: true, Position: 5},
	}
	past := now.Add(-time.Second)
	states := map[string]domain.Runtime{"cool": {CoolingUntil: &until}, "expired": {CoolingUntil: &past}}
	selection := SelectAt(domain.Group{}, members, states, domain.OpenAIChat, map[string]bool{"tried": true}, now)
	var candidates []string
	for _, candidate := range selection.Candidates {
		candidates = append(candidates, candidate.Member.ID)
	}
	if !reflect.DeepEqual(candidates, []string{"a", "b", "expired"}) {
		t.Fatalf("candidates = %v", candidates)
	}
	reasons := map[string]ExcludeReason{}
	for _, excluded := range selection.Excluded {
		reasons[excluded.MemberID] = excluded.Reason
	}
	for id, want := range map[string]ExcludeReason{"disabled": Disabled, "other": ProtocolMismatch, "cool": Cooling, "tried": AlreadyTried} {
		if reasons[id] != want {
			t.Errorf("%s reason = %s, want %s", id, reasons[id], want)
		}
	}
}

func TestSelectExhaustedAndStableTieBreak(t *testing.T) {
	members := []domain.Member{{ID: "2", Name: "same", Protocol: domain.OpenAIChat, Enabled: true}, {ID: "1", Name: "same", Protocol: domain.OpenAIChat, Enabled: true}}
	got := SelectAt(domain.Group{}, members, nil, domain.OpenAIChat, nil, time.Now())
	if got.Candidates[0].Member.ID != "1" || got.Candidates[1].Member.ID != "2" {
		t.Fatalf("unstable order: %+v", got.Candidates)
	}
	got = SelectAt(domain.Group{}, members, nil, domain.Anthropic, nil, time.Now())
	if len(got.Candidates) != 0 || len(got.Excluded) != 2 || got.Candidates == nil || got.Excluded == nil {
		t.Fatalf("exhausted selection must have non-nil arrays: %+v", got)
	}
}
