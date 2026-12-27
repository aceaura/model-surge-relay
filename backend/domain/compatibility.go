package domain

import "time"

const (
	CompatOverallCompatible   = "compatible"
	CompatOverallPartial      = "partial"
	CompatOverallIncompatible = "incompatible"
	CompatOverallFailed       = "failed"

	CompatItemPass    = "pass"
	CompatItemFail    = "fail"
	CompatItemWarn    = "warn"
	CompatItemSkipped = "skipped"
)

type CompatibilityItem struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	HTTPStatus int    `json:"http_status"`
	LatencyMS  int64  `json:"latency_ms"`
	Detail     string `json:"detail,omitempty"`
}

type CompatibilityReport struct {
	CheckedAt     time.Time           `json:"checked_at"`
	DurationMS    int64               `json:"duration_ms"`
	OverallStatus string              `json:"overall_status"`
	Protocol      Protocol            `json:"protocol"`
	Endpoint      string              `json:"endpoint"`
	HTTPStatus    int                 `json:"http_status"`
	Summary       string              `json:"summary"`
	Items         []CompatibilityItem `json:"items"`
	Source        string              `json:"source"`
}

func (r *CompatibilityReport) Clone() *CompatibilityReport {
	if r == nil {
		return nil
	}
	out := *r
	out.Items = append([]CompatibilityItem{}, r.Items...)
	return &out
}
