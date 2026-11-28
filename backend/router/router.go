// Package router performs deterministic, side-effect-free upstream selection.
package router

import (
	"sort"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

type ExcludeReason string

const (
	Disabled         ExcludeReason = "disabled"
	GroupDisabled    ExcludeReason = "group_disabled"
	BindingDisabled  ExcludeReason = "binding_disabled"
	ProtocolMismatch ExcludeReason = "protocol_mismatch"
	Cooling          ExcludeReason = "cooling"
	AlreadyTried     ExcludeReason = "already_tried"
)

type Candidate struct {
	Upstream         domain.Upstream
	GroupID          string
	GroupName        string
	GroupPosition    int
	UpstreamPosition int
}

type Excluded struct {
	UpstreamID string        `json:"upstream_id"`
	Name       string        `json:"name"`
	GroupID    string        `json:"group_id"`
	GroupName  string        `json:"group_name"`
	Reason     ExcludeReason `json:"reason"`
}

type Selection struct {
	Candidates []Candidate
	Excluded   []Excluded
}

func Select(route domain.Route, states map[string]domain.Runtime, protocol domain.Protocol, tried map[string]bool) Selection {
	return SelectAt(route, states, protocol, tried, time.Now())
}

// SelectAt flattens Downstream → Group → Upstream in binding order. A shared
// upstream is considered only at its first occurrence and tried at most once.
func SelectAt(route domain.Route, states map[string]domain.Runtime, protocol domain.Protocol, tried map[string]bool, now time.Time) Selection {
	groups := append([]domain.RouteGroup(nil), route.Groups...)
	sort.SliceStable(groups, func(i, j int) bool {
		if groups[i].Position != groups[j].Position {
			return groups[i].Position < groups[j].Position
		}
		if groups[i].Group.Name != groups[j].Group.Name {
			return groups[i].Group.Name < groups[j].Group.Name
		}
		return groups[i].Group.ID < groups[j].Group.ID
	})
	selection := Selection{Candidates: make([]Candidate, 0), Excluded: make([]Excluded, 0)}
	seen := make(map[string]bool)
	for _, group := range groups {
		upstreams := append([]domain.RouteUpstream(nil), group.Upstreams...)
		sort.SliceStable(upstreams, func(i, j int) bool {
			if upstreams[i].Position != upstreams[j].Position {
				return upstreams[i].Position < upstreams[j].Position
			}
			if upstreams[i].Upstream.Name != upstreams[j].Upstream.Name {
				return upstreams[i].Upstream.Name < upstreams[j].Upstream.Name
			}
			return upstreams[i].Upstream.ID < upstreams[j].Upstream.ID
		})
		for _, edge := range upstreams {
			upstream := edge.Upstream
			excluded := func(reason ExcludeReason) {
				selection.Excluded = append(selection.Excluded, Excluded{UpstreamID: upstream.ID,
					Name: upstream.Name, GroupID: group.Group.ID, GroupName: group.Group.Name, Reason: reason})
			}
			// A disabled local path must not suppress a later enabled binding of
			// the same shared upstream. Only effective paths participate in the
			// request-wide de-duplication set.
			switch {
			case !group.Enabled:
				excluded(BindingDisabled)
				continue
			case !group.Group.Enabled:
				excluded(GroupDisabled)
				continue
			case !edge.Enabled:
				excluded(BindingDisabled)
				continue
			}
			if seen[upstream.ID] {
				continue
			}
			seen[upstream.ID] = true
			state := states[upstream.ID]
			switch {
			case !upstream.Enabled:
				excluded(Disabled)
			case upstream.Protocol != protocol:
				excluded(ProtocolMismatch)
			case state.CoolingUntil != nil && now.Before(*state.CoolingUntil):
				excluded(Cooling)
			case tried[upstream.ID]:
				excluded(AlreadyTried)
			default:
				selection.Candidates = append(selection.Candidates, Candidate{Upstream: upstream,
					GroupID: group.Group.ID, GroupName: group.Group.Name, GroupPosition: group.Position,
					UpstreamPosition: edge.Position})
			}
		}
	}
	return selection
}

// SupportedProtocols derives model discovery from effective N:N bindings.
func SupportedProtocols(route domain.Route) []domain.Protocol {
	if !route.Downstream.Enabled {
		return []domain.Protocol{}
	}
	supported := make(map[domain.Protocol]bool)
	for _, group := range route.Groups {
		if !group.Enabled || !group.Group.Enabled {
			continue
		}
		for _, edge := range group.Upstreams {
			if edge.Enabled && edge.Upstream.Enabled {
				supported[edge.Upstream.Protocol] = true
			}
		}
	}
	protocols := make([]domain.Protocol, 0, len(supported))
	for _, protocol := range domain.Protocols() {
		if supported[protocol] {
			protocols = append(protocols, protocol)
		}
	}
	return protocols
}
