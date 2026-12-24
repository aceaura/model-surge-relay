package selection

const (
	EffortKindNone       = "none"
	EffortKindLevel      = "level"
	EffortKindOff        = "off"
	EffortKindBudget     = "budget"
	EffortKindEnableOnly = "enable_only"
	EffortKindLevelIndex = "level_index"
)

type RequestRequirements struct {
	HasImages    bool     `json:"has_images"`
	ImageCount   int      `json:"image_count"`
	ImageMIMEs   []string `json:"image_mimes,omitempty"`
	EffortKind   string   `json:"effort_kind"`
	EffortName   string   `json:"effort_name,omitempty"`
	BudgetTokens *int64   `json:"budget_tokens,omitempty"`
	LevelIndex   *int     `json:"level_index,omitempty"`
	Extension    bool     `json:"extension"`
}

func (r RequestRequirements) Clone() RequestRequirements {
	r.ImageMIMEs = append([]string(nil), r.ImageMIMEs...)
	if r.BudgetTokens != nil {
		value := *r.BudgetTokens
		r.BudgetTokens = &value
	}
	if r.LevelIndex != nil {
		value := *r.LevelIndex
		r.LevelIndex = &value
	}
	return r
}
