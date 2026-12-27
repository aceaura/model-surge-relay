package capability

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/effort"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

// MemberProfile is one real capability tuple. Vision/SupportsOff/SupportsBudget
// hold supported, unsupported or unknown for profiles and may additionally be
// mixed on Aggregate.Common.
type MemberProfile struct {
	Vision           string   `json:"vision"`
	LevelsKnown      bool     `json:"levels_known"`
	Levels           []string `json:"levels"`
	SupportsOff      string   `json:"supports_off"`
	SupportsBudget   string   `json:"supports_budget"`
	EffortNamesKnown bool     `json:"effort_names_known"`
	EffortNames      []string `json:"effort_names"`
}

type Aggregate struct {
	Common   MemberProfile   `json:"common"`
	Profiles []MemberProfile `json:"profiles"`
}

// AggregateRoute aggregates static capability tuples of enabled members whose
// upstream protocol matches proto. It ignores cooling and never emits member
// IDs, names, URLs or any cross-product of independent dimensions.
func AggregateRoute(route domain.Route, proto domain.Protocol) Aggregate {
	profiles := make([]MemberProfile, 0)
	if route.Policy.Policy.Enabled {
		for _, edge := range route.Policy.Upstreams {
			u := edge.Upstream
			if !edge.Enabled || !u.Enabled || u.Protocol != proto {
				continue
			}
			profiles = append(profiles, profileOf(u))
		}
	}

	type keyedProfile struct {
		key     string
		profile MemberProfile
	}
	seen := make(map[string]struct{}, len(profiles))
	unique := make([]keyedProfile, 0, len(profiles))
	for _, p := range profiles {
		raw, _ := json.Marshal(p)
		key := string(raw)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		unique = append(unique, keyedProfile{key: key, profile: p})
	}
	sort.Slice(unique, func(i, j int) bool { return unique[i].key < unique[j].key })

	out := Aggregate{
		Common:   MemberProfile{Vision: string(domain.TriUnknown), SupportsOff: string(domain.TriUnknown), SupportsBudget: string(domain.TriUnknown)},
		Profiles: make([]MemberProfile, 0, len(unique)),
	}
	deduped := make([]MemberProfile, 0, len(unique))
	for _, item := range unique {
		out.Profiles = append(out.Profiles, item.profile)
		deduped = append(deduped, item.profile)
	}
	if len(deduped) > 0 {
		out.Common = commonOf(deduped)
	}
	return out
}

func profileOf(u domain.Upstream) MemberProfile {
	r := u.Capabilities.Reasoning
	p := MemberProfile{
		Vision:           normalizeTri(u.Capabilities.Vision),
		LevelsKnown:      r.LevelsKnown,
		SupportsOff:      normalizeTri(r.SupportsOff),
		SupportsBudget:   normalizeTri(r.SupportsBudget),
		EffortNamesKnown: r.LevelsKnown || len(u.Efforts) > 0,
	}
	if p.LevelsKnown {
		p.Levels = sortedUniqueStrings(r.Levels)
	}

	// Probe standard non-Gemini entry vocabularies plus explicit custom names
	// through Plan so effort_names reflects real plan support (including off).
	candidates := map[string]struct{}{}
	entryFormats := []string{
		effort.FormatOpenAIChat,
		effort.FormatOpenAIResponses,
		effort.FormatAnthropicEffort,
		effort.FormatAnthropicBudget,
		effort.FormatAnthropicAdaptive,
		effort.FormatAnthropicOff,
	}
	for _, format := range entryFormats {
		for _, name := range effort.LevelsFor(format) {
			if name != "" {
				candidates[name] = struct{}{}
			}
		}
	}
	for _, entry := range u.Efforts {
		if name := strings.TrimSpace(entry.Name); name != "" {
			candidates[name] = struct{}{}
		}
	}
	probeNames := make([]string, 0, len(candidates))
	for name := range candidates {
		probeNames = append(probeNames, name)
	}
	sort.Strings(probeNames)

	names := make([]string, 0, len(probeNames))
	for _, name := range probeNames {
		plan := Plan(u, selection.RequestRequirements{
			EffortKind: selection.EffortKindLevel,
			EffortName: name,
			Extension:  true,
		}, nil)
		if plan.Status == StatusOK {
			names = append(names, name)
		}
	}
	if p.EffortNamesKnown {
		p.EffortNames = names
	}
	return p
}

func commonOf(profiles []MemberProfile) MemberProfile {
	common := MemberProfile{
		Vision:         commonTri(profiles, func(p MemberProfile) string { return p.Vision }),
		SupportsOff:    commonTri(profiles, func(p MemberProfile) string { return p.SupportsOff }),
		SupportsBudget: commonTri(profiles, func(p MemberProfile) string { return p.SupportsBudget }),
	}

	allLevelsKnown := true
	for _, p := range profiles {
		if !p.LevelsKnown {
			allLevelsKnown = false
			break
		}
	}
	if allLevelsKnown {
		common.LevelsKnown = true
		common.Levels = intersectSorted(profiles, func(p MemberProfile) []string { return p.Levels })
	}

	allNamesKnown := true
	for _, p := range profiles {
		if !p.EffortNamesKnown {
			allNamesKnown = false
			break
		}
	}
	if allNamesKnown {
		common.EffortNamesKnown = true
		common.EffortNames = intersectSorted(profiles, func(p MemberProfile) []string { return p.EffortNames })
	}
	return common
}

func commonTri(profiles []MemberProfile, pick func(MemberProfile) string) string {
	seen := make(map[string]bool, 3)
	for _, p := range profiles {
		seen[pick(p)] = true
	}
	if seen[string(domain.TriUnknown)] {
		return string(domain.TriUnknown)
	}
	if seen[string(domain.TriSupported)] && seen[string(domain.TriUnsupported)] {
		return "mixed"
	}
	if seen[string(domain.TriSupported)] {
		return string(domain.TriSupported)
	}
	if seen[string(domain.TriUnsupported)] {
		return string(domain.TriUnsupported)
	}
	return string(domain.TriUnknown)
}

func intersectSorted(profiles []MemberProfile, pick func(MemberProfile) []string) []string {
	out := []string{}
	if len(profiles) == 0 {
		return out
	}
	current := sortedUniqueStrings(pick(profiles[0]))
	for _, p := range profiles[1:] {
		other := sortedUniqueStrings(pick(p))
		current = intersectTwoSorted(current, other)
		if len(current) == 0 {
			return []string{}
		}
	}
	return current
}

func intersectTwoSorted(a, b []string) []string {
	out := []string{}
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			out = append(out, a[i])
			i++
			j++
		case a[i] < b[j]:
			i++
		default:
			j++
		}
	}
	return out
}

func sortedUniqueStrings(values []string) []string {
	out := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, v := range values {
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func normalizeTri(t domain.TriState) string {
	switch t {
	case domain.TriSupported:
		return string(domain.TriSupported)
	case domain.TriUnsupported:
		return string(domain.TriUnsupported)
	default:
		return string(domain.TriUnknown)
	}
}
