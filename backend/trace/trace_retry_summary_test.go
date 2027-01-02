package trace

import (
	"reflect"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestRetrySummaryCoversNewConditionsAndStatusRanges(t *testing.T) {
	s := RetrySummaryFromStrategy(domain.StrategyConfig{
		RetryOn:           []domain.RetryCondition{domain.RetryStatus402, domain.RetryStatus409, domain.RetryStatus404},
		RetryStatusRanges: "503,529,500-503",
	})
	if !reflect.DeepEqual(s.Statuses, []int{402, 409, 404}) {
		t.Fatalf("statuses must include 402, 409, 404: %+v", s)
	}
	if s.StatusRanges != "500-503,529" {
		t.Fatalf("status_ranges must carry canonical normalized ranges, got %q", s.StatusRanges)
	}
	// Legacy config without ranges keeps JSON shape unchanged (empty omitempty field).
	legacy := RetrySummaryFromStrategy(domain.StrategyConfig{RetryOn: domain.DefaultRetryConditions()})
	if legacy.StatusRanges != "" {
		t.Fatalf("legacy default summary must keep empty status_ranges, got %q", legacy.StatusRanges)
	}
}
