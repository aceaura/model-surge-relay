package domain

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// StatusCodeRange is an inclusive HTTP status code interval [Start, End].
type StatusCodeRange struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// ParseStatusCodeRanges parses comma/whitespace separated single codes and A-B
// ranges (e.g. "402, 409, 500-503") and returns a sorted, merged list. Empty
// input yields a nil slice without error.
func ParseStatusCodeRanges(raw string) ([]StatusCodeRange, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n'
	})
	ranges := make([]StatusCodeRange, 0, len(fields))
	for _, field := range fields {
		parts := strings.Split(field, "-")
		if len(parts) > 2 {
			return nil, fmt.Errorf("invalid status code range %q", field)
		}
		start, err := strconv.Atoi(strings.TrimSpace(parts[0]))
		if err != nil || start < 100 || start > 599 {
			return nil, fmt.Errorf("status code must be between 100 and 599 in %q", field)
		}
		end := start
		if len(parts) == 2 {
			end, err = strconv.Atoi(strings.TrimSpace(parts[1]))
			if err != nil || end < 100 || end > 599 || end < start {
				return nil, fmt.Errorf("invalid status code interval %q", field)
			}
		}
		ranges = append(ranges, StatusCodeRange{Start: start, End: end})
	}
	if len(ranges) == 0 {
		return nil, nil
	}
	sort.Slice(ranges, func(i, j int) bool {
		if ranges[i].Start != ranges[j].Start {
			return ranges[i].Start < ranges[j].Start
		}
		return ranges[i].End < ranges[j].End
	})
	merged := ranges[:1]
	for _, next := range ranges[1:] {
		last := &merged[len(merged)-1]
		if next.Start <= last.End+1 {
			if next.End > last.End {
				last.End = next.End
			}
			continue
		}
		merged = append(merged, next)
	}
	return merged, nil
}

// FormatStatusCodeRanges formats merged ranges into canonical "402,500-503".
func FormatStatusCodeRanges(ranges []StatusCodeRange) string {
	parts := make([]string, 0, len(ranges))
	for _, r := range ranges {
		if r.Start == r.End {
			parts = append(parts, strconv.Itoa(r.Start))
		} else {
			parts = append(parts, fmt.Sprintf("%d-%d", r.Start, r.End))
		}
	}
	return strings.Join(parts, ",")
}

// NormalizeStatusCodeRanges validates and canonicalizes a range string.
func NormalizeStatusCodeRanges(raw string) (string, error) {
	ranges, err := ParseStatusCodeRanges(raw)
	if err != nil {
		return "", err
	}
	return FormatStatusCodeRanges(ranges), nil
}

// StatusCodeInRanges reports whether status belongs to any interval.
func StatusCodeInRanges(ranges []StatusCodeRange, status int) bool {
	for _, r := range ranges {
		if status >= r.Start && status <= r.End {
			return true
		}
	}
	return false
}
