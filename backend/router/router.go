// Package router performs deterministic, side-effect-free member selection.
package router

import (
	"sort"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

type ExcludeReason string

const (
	Disabled         ExcludeReason = "disabled"
	ProtocolMismatch ExcludeReason = "protocol_mismatch"
	Cooling          ExcludeReason = "cooling"
	AlreadyTried     ExcludeReason = "already_tried"
)

type Candidate struct {
	Member domain.Member
}

type Excluded struct {
	MemberID string        `json:"member_id"`
	Name     string        `json:"name"`
	Reason   ExcludeReason `json:"reason"`
}

type Selection struct {
	Candidates []Candidate
	Excluded   []Excluded
}

func Select(group domain.Group, members []domain.Member, states map[string]domain.Runtime, protocol domain.Protocol, tried map[string]bool) Selection {
	return SelectAt(group, members, states, protocol, tried, time.Now())
}

// SelectAt is Select with an explicit clock for deterministic tests and dry-runs.
func SelectAt(_ domain.Group, members []domain.Member, states map[string]domain.Runtime, protocol domain.Protocol, tried map[string]bool, now time.Time) Selection {
	ordered := append([]domain.Member(nil), members...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Position != ordered[j].Position {
			return ordered[i].Position < ordered[j].Position
		}
		if ordered[i].Name != ordered[j].Name {
			return ordered[i].Name < ordered[j].Name
		}
		return ordered[i].ID < ordered[j].ID
	})
	selection := Selection{Candidates: make([]Candidate, 0), Excluded: make([]Excluded, 0)}
	for _, member := range ordered {
		reason := ExcludeReason("")
		state := states[member.ID]
		switch {
		case !member.Enabled:
			reason = Disabled
		case member.Protocol != protocol:
			reason = ProtocolMismatch
		case state.CoolingUntil != nil && now.Before(*state.CoolingUntil):
			reason = Cooling
		case tried[member.ID]:
			reason = AlreadyTried
		}
		if reason != "" {
			selection.Excluded = append(selection.Excluded, Excluded{MemberID: member.ID, Name: member.Name, Reason: reason})
			continue
		}
		selection.Candidates = append(selection.Candidates, Candidate{Member: member})
	}
	return selection
}
