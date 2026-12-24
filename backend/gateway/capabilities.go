package gateway

import (
	"github.com/aceaura/model-surge-relay/backend/capability"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/router"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

func ProtocolEligibleCount(route domain.Route, protocol domain.Protocol) int {
	count := 0
	for _, edge := range route.Policy.Upstreams {
		if route.Policy.Policy.Enabled && edge.Enabled && edge.Upstream.Enabled && edge.Upstream.Protocol == protocol {
			count++
		}
	}
	return count
}

func planForUpstream(upstream domain.Upstream, proto domain.Protocol, req selection.RequestRequirements, rawBody map[string]any) capability.PlanResult {
	return capability.PlanForBody(upstream, proto, req, rawBody)
}

func StaticCapabilityPlan(route domain.Route, protocol domain.Protocol, req selection.RequestRequirements, rawBody map[string]any) (router.Selection, map[string]capability.PlanResult, map[string]bool) {
	selected := router.Selection{Candidates: make([]router.Candidate, 0), Excluded: make([]router.Excluded, 0)}
	plans := make(map[string]capability.PlanResult, len(route.Policy.Upstreams))
	capable := make(map[string]bool, len(route.Policy.Upstreams))
	policy := route.Policy.Policy
	for _, edge := range route.Policy.Upstreams {
		upstream := edge.Upstream
		reason := router.ExcludeReason("")
		switch {
		case !policy.Enabled:
			reason = router.PolicyDisabled
		case !edge.Enabled:
			reason = router.BindingDisabled
		case !upstream.Enabled:
			reason = router.Disabled
		case upstream.Protocol != protocol:
			reason = router.ProtocolMismatch
		}
		if reason != "" {
			selected.Excluded = append(selected.Excluded, router.Excluded{
				UpstreamID: upstream.ID, Name: upstream.Name,
				PolicyID: policy.ID, PolicyName: policy.Name, Reason: reason,
			})
			continue
		}
		plan := planForUpstream(upstream, protocol, req, rawBody)
		plans[upstream.ID] = plan
		if plan.Status != capability.StatusOK {
			exclusion := router.EffortUnsupported
			if plan.Status == capability.StatusUnknown {
				exclusion = router.CapabilityUnknown
			} else if plan.Dimension == "vision" {
				exclusion = router.VisionUnsupported
			} else {
				exclusion = router.EffortUnsupported
			}
			detail := plan.Dimension
			if req.EffortName != "" && detail == "effort" {
				detail = "effort:" + req.EffortName
			}
			selected.Excluded = append(selected.Excluded, router.Excluded{
				UpstreamID: upstream.ID, Name: upstream.Name,
				PolicyID: policy.ID, PolicyName: policy.Name, Reason: exclusion, Detail: detail,
			})
			continue
		}
		capable[upstream.ID] = true
		selected.Candidates = append(selected.Candidates, router.Candidate{
			Upstream: upstream, PolicyID: policy.ID, PolicyName: policy.Name,
			UpstreamPosition: edge.Position, Weight: edge.Weight,
		})
	}
	return selected, plans, capable
}

func capabilityParam(requirements selection.RequestRequirements, selected router.Selection) string {
	for _, item := range selected.Excluded {
		if item.Detail == "vision" && requirements.HasImages {
			return "content"
		}
	}
	if requirements.HasImages {
		return "content"
	}
	return "effort"
}
