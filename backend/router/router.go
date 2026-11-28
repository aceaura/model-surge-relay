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
	PolicyDisabled   ExcludeReason = "policy_disabled"
	BindingDisabled  ExcludeReason = "binding_disabled"
	ProtocolMismatch ExcludeReason = "protocol_mismatch"
	Cooling          ExcludeReason = "cooling"
	AlreadyTried     ExcludeReason = "already_tried"
)

type Candidate struct {
	Upstream         domain.Upstream
	PolicyID         string
	PolicyName       string
	UpstreamPosition int
}

type Excluded struct {
	UpstreamID string        `json:"upstream_id"`
	Name       string        `json:"name"`
	PolicyID   string        `json:"policy_id"`
	PolicyName string        `json:"policy_name"`
	Reason     ExcludeReason `json:"reason"`
}

type Selection struct {
	Candidates []Candidate
	Excluded   []Excluded
}

type SelectionOptions struct {
	// Offset is used only by round-robin selection. Failover always starts at
	// the first eligible policy member.
	Offset int64
}

// EffectiveOrder resolves the actual ordering behavior of a stored policy.
func EffectiveOrder(policy domain.Policy) domain.SelectionOrder {
	return policy.EffectiveStrategy().Order
}

func Select(route domain.Route, states map[string]domain.Runtime, protocol domain.Protocol, tried map[string]bool, options SelectionOptions) Selection {
	return SelectAt(route, states, protocol, tried, options, time.Now())
}

// SelectAt filters policy members in persistent position order and only then
// applies round-robin rotation. It never reads or advances a persistent cursor.
func SelectAt(route domain.Route, states map[string]domain.Runtime, protocol domain.Protocol, tried map[string]bool, options SelectionOptions, now time.Time) Selection {
	policy := route.Policy.Policy
	upstreams := append([]domain.RouteUpstream(nil), route.Policy.Upstreams...)
	sort.SliceStable(upstreams, func(i, j int) bool {
		if upstreams[i].Position != upstreams[j].Position {
			return upstreams[i].Position < upstreams[j].Position
		}
		if upstreams[i].Upstream.Name != upstreams[j].Upstream.Name {
			return upstreams[i].Upstream.Name < upstreams[j].Upstream.Name
		}
		return upstreams[i].Upstream.ID < upstreams[j].Upstream.ID
	})

	selection := Selection{Candidates: make([]Candidate, 0), Excluded: make([]Excluded, 0)}
	for _, edge := range upstreams {
		upstream := edge.Upstream
		excluded := func(reason ExcludeReason) {
			selection.Excluded = append(selection.Excluded, Excluded{
				UpstreamID: upstream.ID, Name: upstream.Name,
				PolicyID: policy.ID, PolicyName: policy.Name, Reason: reason,
			})
		}
		state := states[upstream.ID]
		switch {
		case !policy.Enabled:
			excluded(PolicyDisabled)
		case !edge.Enabled:
			excluded(BindingDisabled)
		case !upstream.Enabled:
			excluded(Disabled)
		case upstream.Protocol != protocol:
			excluded(ProtocolMismatch)
		case state.CoolingUntil != nil && now.Before(*state.CoolingUntil):
			excluded(Cooling)
		case tried[upstream.ID]:
			excluded(AlreadyTried)
		default:
			selection.Candidates = append(selection.Candidates, Candidate{
				Upstream: upstream, PolicyID: policy.ID, PolicyName: policy.Name,
				UpstreamPosition: edge.Position,
			})
		}
	}

	if EffectiveOrder(policy) == domain.OrderRoundRobin && len(selection.Candidates) > 0 {
		start := int(options.Offset % int64(len(selection.Candidates)))
		if start < 0 {
			start += len(selection.Candidates)
		}
		if start > 0 {
			rotated := make([]Candidate, 0, len(selection.Candidates))
			rotated = append(rotated, selection.Candidates[start:]...)
			rotated = append(rotated, selection.Candidates[:start]...)
			selection.Candidates = rotated
		}
	}
	return selection
}

// SupportedProtocols derives model discovery from the downstream's one policy.
func SupportedProtocols(route domain.Route) []domain.Protocol {
	if !route.Downstream.Enabled || !route.Policy.Policy.Enabled {
		return []domain.Protocol{}
	}
	supported := make(map[domain.Protocol]bool)
	for _, edge := range route.Policy.Upstreams {
		if edge.Enabled && edge.Upstream.Enabled {
			supported[edge.Upstream.Protocol] = true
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
