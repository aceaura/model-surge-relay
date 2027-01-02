// Package router performs deterministic, side-effect-free upstream selection.
package router

import (
	"sort"
	"time"

	"github.com/aceaura/model-surge-relay/backend/capability"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

type ExcludeReason string

const (
	Disabled                 ExcludeReason = "disabled"
	PolicyDisabled           ExcludeReason = "policy_disabled"
	BindingDisabled          ExcludeReason = "binding_disabled"
	ProtocolMismatch         ExcludeReason = "protocol_mismatch"
	Cooling                  ExcludeReason = "cooling"
	AlreadyTried             ExcludeReason = "already_tried"
	QuotaExhausted           ExcludeReason = "quota_exhausted"
	RuleUnmatched            ExcludeReason = "rule_unmatched"
	RuleEmptyCandidates      ExcludeReason = "rule_empty_candidates"
	UpstreamMetadataMismatch ExcludeReason = "upstream_metadata_mismatch"
	VisionUnsupported        ExcludeReason = "vision_unsupported"
	EffortUnsupported        ExcludeReason = "effort_unsupported"
	CapabilityUnknown        ExcludeReason = "capability_unknown"
)

type Candidate struct {
	Upstream         domain.Upstream
	PolicyID         string
	PolicyName       string
	UpstreamPosition int
	Active           bool
	Weight           int
	Inflight         int64
}

type Excluded struct {
	UpstreamID   string        `json:"upstream_id"`
	Name         string        `json:"name"`
	PolicyID     string        `json:"policy_id"`
	PolicyName   string        `json:"policy_name"`
	Reason       ExcludeReason `json:"reason"`
	CoolingUntil *time.Time    `json:"cooling_until,omitempty"`
	Detail       string        `json:"detail,omitempty"`
}

type Selection struct {
	Candidates      []Candidate
	Excluded        []Excluded
	MatchedRule     string
	RuleIndex       *int
	SessionKeyFound bool
	SessionHit      bool
	Seed            int64
	Scores          map[string]selection.Explanation
	Fallback        *selection.FallbackInfo
	RuleTrace       []selection.RuleTraceEntry `json:"-"`

	// Err is internal only. HTTP callers deliberately translate it to the
	// generic no_available_upstream response instead of exposing request facts.
	Err error `json:"-"`
}

type SelectionOptions struct {
	// Offset, Seed and ActiveUpstreamID are fixed once per request and reused by
	// retries. Inflight may be refreshed between attempts.
	Offset           int64
	Seed             int64
	ActiveUpstreamID string
	Request          selection.RequestFacts
	Inflight         map[string]int64
	Usage            map[string]selection.UsageWindows
	Explain          bool
	// PinnedUpstreamID is a read-only session affinity pin lookup result.
	// It only reorders candidates already surviving health/cooldown/tried filters.
	PinnedUpstreamID string
}

// EffectiveOrder returns the policy's unified selection mode.
func EffectiveOrder(policy domain.Policy) domain.SelectionOrder {
	return policy.Mode
}

// NeedsOffset reports whether this particular request can consume a persistent
// cursor. Fallbacks are inspected directly rather than recursively selecting,
// so a malformed rule_based fallback can never cause recursion.
func NeedsOffset(policy domain.Policy, request selection.RequestFacts) bool {
	order := EffectiveOrder(policy)
	switch order {
	case domain.OrderRoundRobin, domain.OrderWeightedRoundRobin, domain.OrderAdaptive:
		return true
	case domain.OrderSessionAffinity:
		if request.SessionKey != "" || policy.Config == nil || policy.Config.Affinity == nil {
			return false
		}
		return fallbackNeedsOffset(policy.Config.Affinity.Normalize().Fallback)
	case domain.OrderRuleBased:
		if policy.Config == nil || policy.Config.Rule == nil {
			return false
		}
		rule := policy.Config.Rule.Normalize()
		// Even with Unmatched=reject, a rule whose When matches but Where filters all
		// candidates out falls back via sawEmpty into FallbackOrder (needs offset).
		// Only truly non-falling-back unmatched requests skip cursor reservation.
		if rule.Unmatched != "all" && len(rule.Rules) == 0 {
			return false
		}
		fallback := rule.FallbackOrder
		if fallback != selection.OrderSessionAffinity {
			return fallbackNeedsOffset(fallback)
		}
		if request.SessionKey != "" || policy.Config.Affinity == nil {
			return false
		}
		return fallbackNeedsOffset(policy.Config.Affinity.Normalize().Fallback)
	default:
		return false
	}
}

func fallbackNeedsOffset(order string) bool {
	switch domain.SelectionOrder(order) {
	case domain.OrderRoundRobin, domain.OrderWeightedRoundRobin, domain.OrderAdaptive:
		return true
	default:
		return false
	}
}

func Select(route domain.Route, states map[string]domain.Runtime, protocol domain.Protocol, tried map[string]bool, options SelectionOptions) Selection {
	return SelectAt(route, states, protocol, tried, options, time.Now())
}

// SelectAt preserves the persistent policy filters and position ordering before
// delegating all strategy-specific ordering to the pure selection package. It
// never reads or advances persistent cursors or inflight/runtime state.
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

	result := Selection{
		Candidates: make([]Candidate, 0), Excluded: make([]Excluded, 0), Seed: options.Seed,
		Fallback: &selection.FallbackInfo{Used: false},
	}
	candidates := make([]selection.Candidate, 0, len(upstreams))
	byID := make(map[string]Candidate, len(upstreams))
	activePosition := -1
	if policy.Mode == domain.OrderStickyFailover && options.ActiveUpstreamID != "" {
		for _, edge := range upstreams {
			if edge.Upstream.ID == options.ActiveUpstreamID {
				activePosition = edge.Position
				break
			}
		}
	}
	for _, edge := range upstreams {
		upstream := edge.Upstream
		active := policy.Mode == domain.OrderStickyFailover && upstream.ID == options.ActiveUpstreamID
		candidate := Candidate{
			Upstream: upstream, PolicyID: policy.ID, PolicyName: policy.Name,
			UpstreamPosition: edge.Position, Active: active, Weight: edge.Weight,
		}
		byID[upstream.ID] = candidate
		state := states[upstream.ID]
		excludedWithDetail := func(reason ExcludeReason, detail string) {
			item := Excluded{
				UpstreamID: upstream.ID, Name: upstream.Name,
				PolicyID: policy.ID, PolicyName: policy.Name, Reason: reason, Detail: detail,
			}
			if reason == Cooling && state.CoolingUntil != nil {
				coolingUntil := *state.CoolingUntil
				item.CoolingUntil = &coolingUntil
			}
			result.Excluded = append(result.Excluded, item)
		}
		excluded := func(reason ExcludeReason) {
			excludedWithDetail(reason, "")
		}
		switch {
		case !policy.Enabled:
			excluded(PolicyDisabled)
		case !edge.Enabled:
			excluded(BindingDisabled)
		case !upstream.Enabled:
			excluded(Disabled)
		case upstream.Protocol != protocol:
			excluded(ProtocolMismatch)
		default:
			plan := capability.PlanForBody(upstream, protocol, options.Request.Requirements, options.Request.Body)
			if plan.Status != capability.StatusOK {
				reason := EffortUnsupported
				if plan.Status == capability.StatusUnknown {
					reason = CapabilityUnknown
				} else if plan.Dimension == "vision" {
					reason = VisionUnsupported
				}
				detail := plan.Dimension
				if options.Request.Requirements.EffortName != "" && detail == "effort" {
					detail = "effort:" + options.Request.Requirements.EffortName
				}
				excludedWithDetail(reason, detail)
				continue
			}
			if state.CoolingUntil != nil && now.Before(*state.CoolingUntil) {
				excluded(Cooling)
				continue
			}
			if tried[upstream.ID] {
				excluded(AlreadyTried)
				continue
			}
			inflight := state.Inflight
			if options.Inflight != nil {
				inflight = options.Inflight[upstream.ID]
			}
			usage, hasUsage := options.Usage[upstream.ID]
			candidate.Inflight = inflight
			candidates = append(candidates, selection.Candidate{
				UpstreamID: upstream.ID, Name: upstream.Name, Position: edge.Position, Active: active,
				ActivePosition: activePosition, Weight: edge.Weight, Inflight: inflight, Routing: upstream.Routing,
				Performance: selectionPerformance(state), Usage: selectionUsage(state, usage, hasUsage),
			})
			byID[upstream.ID] = candidate
		}
	}

	strategyOptions := selection.Options{Explain: options.Explain, PinnedUpstreamID: options.PinnedUpstreamID}
	if policy.Config != nil {
		strategyOptions.Adaptive = policy.Config.Adaptive
		strategyOptions.Affinity = policy.Config.Affinity
		strategyOptions.Cost = policy.Config.Cost
		strategyOptions.Rule = policy.Config.Rule
	}
	request := options.Request
	if request.Now.IsZero() {
		request.Now = now
	}
	if request.Protocol == "" {
		request.Protocol = string(protocol)
	}
	order := EffectiveOrder(policy)
	selected, err := selection.Select(string(order), candidates, request, strategyOptions, options.Offset, options.Seed)
	if err != nil {
		result.Err = err
		return result
	}
	result.MatchedRule = selected.MatchedRule
	result.RuleIndex = selected.RuleIndex
	result.RuleTrace = selected.RuleTrace
	result.SessionKeyFound = selected.SessionKeyFound
	result.SessionHit = selected.SessionKeyFound
	result.Scores = selected.Scores
	if selected.Fallback != nil {
		result.Fallback = selected.Fallback
	}

	// Keep the two fixed policy modes byte-for-byte compatible with their
	// historical ordering, including case-sensitive name tie-breaking.
	ordered := selected.Candidates
	switch order {
	case domain.OrderFailover:
		ordered = candidates
	case domain.OrderRoundRobin:
		ordered = rotate(candidates, options.Offset)
	}
	for _, item := range ordered {
		candidate, ok := byID[item.UpstreamID]
		if !ok {
			continue
		}
		result.Candidates = append(result.Candidates, candidate)
	}
	for _, exclusion := range selected.Excluded {
		candidate, ok := byID[exclusion.UpstreamID]
		if !ok {
			continue
		}
		reason := ExcludeReason(exclusion.Reason)
		switch reason {
		case QuotaExhausted, RuleUnmatched, RuleEmptyCandidates, UpstreamMetadataMismatch:
			result.Excluded = append(result.Excluded, Excluded{
				UpstreamID: exclusion.UpstreamID, Name: candidate.Upstream.Name,
				PolicyID: policy.ID, PolicyName: policy.Name, Reason: reason,
			})
		}
	}
	return result
}

func rotate(candidates []selection.Candidate, offset int64) []selection.Candidate {
	if len(candidates) == 0 {
		return make([]selection.Candidate, 0)
	}
	start := int(offset % int64(len(candidates)))
	if start < 0 {
		start += len(candidates)
	}
	rotated := make([]selection.Candidate, 0, len(candidates))
	rotated = append(rotated, candidates[start:]...)
	rotated = append(rotated, candidates[:start]...)
	return rotated
}

func selectionPerformance(state domain.Runtime) selection.Performance {
	performance := selection.Performance{
		ThroughputSamples: state.ThroughputSamples, LatencySamples: state.LatencySamples,
	}
	if state.TTFTEWMA != nil {
		performance.TTFTEWMA = state.TTFTEWMA.Seconds()
	}
	if state.ThroughputEWMA != nil {
		performance.ThroughputEWMA = *state.ThroughputEWMA
	}
	if state.SuccessEWMA != nil {
		performance.SuccessEWMA = *state.SuccessEWMA
	}
	if state.PerformanceUpdatedAt != nil {
		performance.UpdatedAt = *state.PerformanceUpdatedAt
	}
	return performance
}

func selectionUsage(state domain.Runtime, override selection.UsageWindows, hasOverride bool) selection.UsageWindows {
	if hasOverride {
		return override
	}
	usage := selection.UsageWindows{}
	if state.WindowUsage != nil {
		usage.MinuteRequests = state.WindowUsage.RequestCount
		usage.MinuteTokens = usageTokens(*state.WindowUsage)
	}
	return usage
}

func usageTokens(usage domain.Usage) int64 {
	return usage.InputTokens + usage.OutputTokens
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
