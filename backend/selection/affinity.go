package selection

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
)

// selectSessionAffinity uses highest-hash rendezvous selection so adding or
// removing an upstream only remaps sessions that hash to the changed member.
func selectSessionAffinity(candidates []Candidate, request RequestFacts, config *AffinityConfig, options Options, randomSeed, sequence int64) (Result, error) {
	normalized := AffinityConfig{}
	if config != nil {
		normalized = *config
	}
	normalized = normalized.Normalize()
	if err := normalized.Validate(); err != nil {
		return affinityEmptyResult(), err
	}

	sessionKey := request.SessionKey
	if sessionKey == "" {
		var found bool
		var err error
		sessionKey, found, err = affinityKeyFromRequest(request, normalized)
		if err != nil {
			return affinityEmptyResult(), err
		}
		if !found {
			fallbackOrder := normalized.Fallback
			result, err := Select(normalized.Fallback, candidates, request, options, randomSeed, sequence)
			if result.Candidates == nil {
				result.Candidates = make([]Candidate, 0)
			}
			if result.Excluded == nil {
				result.Excluded = make([]Exclusion, 0)
			}
			result.SessionKeyFound = false
			if err == nil {
				result.Fallback = mergeFallback(&fallbackOrder, "session_key_not_found", result.Fallback)
			}
			return result, err
		}
	}

	type hashedCandidate struct {
		candidate Candidate
		digest    [sha256.Size]byte
	}
	hashed := make([]hashedCandidate, len(candidates))
	for i, candidate := range candidates {
		hashed[i] = hashedCandidate{
			candidate: candidate,
			digest:    sha256.Sum256([]byte(sessionKey + candidate.UpstreamID)),
		}
	}
	sort.SliceStable(hashed, func(i, j int) bool {
		return bytes.Compare(hashed[i].digest[:], hashed[j].digest[:]) > 0
	})
	ordered := make([]Candidate, len(hashed))
	for i := range hashed {
		ordered[i] = hashed[i].candidate
	}
	return Result{
		Candidates:      ordered,
		Excluded:        make([]Exclusion, 0),
		SessionKeyFound: true,
		Fallback:        &FallbackInfo{Used: false},
	}, nil
}

// affinityKeyFromRequest tries configured headers first and then body JSON
// Pointers. The first non-empty scalar value becomes the session key.
func affinityKeyFromRequest(request RequestFacts, config AffinityConfig) (string, bool, error) {
	for _, name := range config.Headers {
		value, ok := ruleHeaderValue(request.Headers, name)
		if ok && value != "" {
			return value, true, nil
		}
	}
	for _, pointer := range config.BodyPaths {
		value, ok, err := jsonPointerValue(request.Body, pointer)
		if err != nil {
			return "", false, fmt.Errorf("affinity body path %q: %w", pointer, err)
		}
		if !ok {
			continue
		}
		key, ok := affinityScalarKey(value)
		if ok && key != "" {
			return key, true, nil
		}
	}
	return "", false, nil
}

func affinityScalarKey(value any) (string, bool) {
	switch value := value.(type) {
	case string:
		return value, true
	case json.Number:
		return value.String(), true
	case bool:
		return strconv.FormatBool(value), true
	case int:
		return strconv.FormatInt(int64(value), 10), true
	case int8:
		return strconv.FormatInt(int64(value), 10), true
	case int16:
		return strconv.FormatInt(int64(value), 10), true
	case int32:
		return strconv.FormatInt(int64(value), 10), true
	case int64:
		return strconv.FormatInt(value, 10), true
	case uint:
		return strconv.FormatUint(uint64(value), 10), true
	case uint8:
		return strconv.FormatUint(uint64(value), 10), true
	case uint16:
		return strconv.FormatUint(uint64(value), 10), true
	case uint32:
		return strconv.FormatUint(uint64(value), 10), true
	case uint64:
		return strconv.FormatUint(value, 10), true
	case float32:
		return strconv.FormatFloat(float64(value), 'g', -1, 32), true
	case float64:
		return strconv.FormatFloat(value, 'g', -1, 64), true
	default:
		return "", false
	}
}

func affinityEmptyResult() Result {
	return Result{Candidates: make([]Candidate, 0), Excluded: make([]Exclusion, 0), Fallback: &FallbackInfo{Used: false}}
}
