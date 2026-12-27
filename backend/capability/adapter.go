package capability

import (
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/protocol"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

// PlanForBody evaluates capability against the exact post-pipeline body shape
// (defaults, effort conversion, overrides, reasoning_* removal and strip) so
// preflight, router and proxy see the same effective request. Signature stays
// unchanged for existing callers.
func PlanForBody(u domain.Upstream, proto domain.Protocol, req selection.RequestRequirements, rawBody map[string]any) PlanResult {
	postBody, err := ApplyBodyPipeline(rawBody, u.Defaults, u.Overrides, u.Strip, &u)
	if err != nil {
		postBody = MergeDefaults(rawBody, u.Defaults)
	}
	effectiveReq := req.Clone()
	if !req.Extension {
		if parsed, err := protocol.ExtractRequirements(proto, postBody); err == nil {
			parsed.HasImages = req.HasImages
			parsed.ImageCount = req.ImageCount
			parsed.ImageMIMEs = req.ImageMIMEs
			effectiveReq = parsed
		}
	}
	return Plan(u, effectiveReq, postBody)
}
