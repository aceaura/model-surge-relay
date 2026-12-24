package capability

import (
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/protocol"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

// PlanForBody merges candidate defaults before interpreting native fields so
// preflight, router and proxy all evaluate the same effective request shape.
func PlanForBody(u domain.Upstream, proto domain.Protocol, req selection.RequestRequirements, rawBody map[string]any) PlanResult {
	body := MergeDefaults(rawBody, u.Defaults)
	effectiveReq := req.Clone()
	if !req.Extension {
		if parsed, err := protocol.ExtractRequirements(proto, body); err == nil {
			parsed.HasImages = req.HasImages
			parsed.ImageCount = req.ImageCount
			parsed.ImageMIMEs = req.ImageMIMEs
			effectiveReq = parsed
		}
	}
	return Plan(u, effectiveReq, body)
}
