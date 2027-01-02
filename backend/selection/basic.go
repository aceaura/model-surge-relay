package selection

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"math"
	"sort"
)

func emptyResult(candidates []Candidate) Result {
	if candidates == nil {
		candidates = make([]Candidate, 0)
	}
	return Result{Candidates: candidates, Excluded: make([]Exclusion, 0), Fallback: &FallbackInfo{Used: false}}
}

func selectFailover(candidates []Candidate) Result {
	return emptyResult(candidates)
}

func selectStickyFailover(candidates []Candidate) Result {
	activePosition := -1
	maxPosition := -1
	for _, candidate := range candidates {
		if candidate.ActivePosition >= 0 {
			activePosition = candidate.ActivePosition
		}
		if candidate.Position > maxPosition {
			maxPosition = candidate.Position
		}
	}
	if activePosition < 0 {
		return selectFailover(candidates)
	}
	ordered := append([]Candidate{}, candidates...)
	// Rotate around the active member rather than merely moving it to the front.
	// If it has already been tried, the next member after its old position wins;
	// only after the remaining tail is exhausted do we wrap to earlier members.
	sort.SliceStable(ordered, func(i, j int) bool {
		return stickyRank(ordered[i], activePosition, maxPosition) <
			stickyRank(ordered[j], activePosition, maxPosition)
	})
	return emptyResult(ordered)
}

func stickyRank(candidate Candidate, activePosition, maxPosition int) int {
	if candidate.Position >= activePosition {
		return candidate.Position - activePosition
	}
	return maxPosition - activePosition + candidate.Position + 1
}

func selectRoundRobin(candidates []Candidate, offset int64) Result {
	return emptyResult(rotateCandidates(candidates, offset))
}

func rotateCandidates(candidates []Candidate, offset int64) []Candidate {
	if len(candidates) == 0 {
		return make([]Candidate, 0)
	}
	start := int(normalizeOffset(offset, int64(len(candidates))))
	rotated := make([]Candidate, 0, len(candidates))
	rotated = append(rotated, candidates[start:]...)
	rotated = append(rotated, candidates[:start]...)
	return rotated
}

func normalizeOffset(offset, size int64) int64 {
	if size == 0 {
		return 0
	}
	offset %= size
	if offset < 0 {
		offset += size
	}
	return offset
}

// candidateDigest unambiguously encodes the three hash inputs. The separators
// between variable-length strings make their boundaries deterministic.
func candidateDigest(seed int64, protocol, upstreamID string) [sha256.Size]byte {
	var encodedSeed [8]byte
	binary.BigEndian.PutUint64(encodedSeed[:], uint64(seed))
	hash := sha256.New()
	_, _ = hash.Write(encodedSeed[:])
	_, _ = hash.Write([]byte{0})
	_, _ = hash.Write([]byte(protocol))
	_, _ = hash.Write([]byte{0})
	_, _ = hash.Write([]byte(upstreamID))
	var digest [sha256.Size]byte
	copy(digest[:], hash.Sum(nil))
	return digest
}

func selectRandom(candidates []Candidate, protocol string, seed int64) Result {
	type hashedCandidate struct {
		candidate Candidate
		digest    [sha256.Size]byte
	}
	hashed := make([]hashedCandidate, len(candidates))
	for index, candidate := range candidates {
		hashed[index] = hashedCandidate{
			candidate: candidate,
			digest:    candidateDigest(seed, protocol, candidate.UpstreamID),
		}
	}
	sort.SliceStable(hashed, func(i, j int) bool {
		return bytes.Compare(hashed[i].digest[:], hashed[j].digest[:]) < 0
	})
	ordered := make([]Candidate, len(hashed))
	for index := range hashed {
		ordered[index] = hashed[index].candidate
	}
	return emptyResult(ordered)
}

func selectWeightedRandom(candidates []Candidate, protocol string, seed int64) Result {
	type weightedCandidate struct {
		candidate Candidate
		score     float64
	}
	weighted := make([]weightedCandidate, len(candidates))
	for index, candidate := range candidates {
		digest := candidateDigest(seed, protocol, candidate.UpstreamID)
		// Fifty-three bits map exactly to float64. The half-unit offset keeps
		// u strictly inside (0,1), including for all-zero and all-one digests.
		bits := binary.BigEndian.Uint64(digest[:8]) >> 11
		unit := (float64(bits) + 0.5) / 9007199254740992.0
		// The complement is still uniform and makes equal weights degrade to the
		// same digest order as selectRandom instead of unexpectedly reversing it.
		u := 1 - unit
		weight := effectiveWeight(candidate.Weight)
		weighted[index] = weightedCandidate{
			candidate: candidate,
			score:     math.Pow(u, 1.0/float64(weight)),
		}
	}
	sort.SliceStable(weighted, func(i, j int) bool {
		return weighted[i].score > weighted[j].score
	})
	ordered := make([]Candidate, len(weighted))
	for index := range weighted {
		ordered[index] = weighted[index].candidate
	}
	return emptyResult(ordered)
}

func effectiveWeight(weight int) int {
	if weight <= 0 {
		return 1
	}
	return weight
}

func selectWeightedRoundRobin(candidates []Candidate, offset int64) Result {
	if len(candidates) == 0 {
		return emptyResult(nil)
	}

	weights := make([]int, len(candidates))
	maxWeight := 0
	total := int64(0)
	for index, candidate := range candidates {
		weight := effectiveWeight(candidate.Weight)
		weights[index] = weight
		total += int64(weight)
		if weight > maxWeight {
			maxWeight = weight
		}
	}

	// The expanded sequence holds Σweight slots, which reaches hundreds of
	// thousands for legal weights. Locate the slot the offset lands on
	// analytically instead: rounds before r hold Σ min(weight, r) slots, and
	// that prefix count is non-decreasing in r, so binary search finds the
	// round in O(log maxWeight) without allocating the sequence.
	slotsBefore := func(round int) int64 {
		sum := int64(0)
		for _, weight := range weights {
			if weight < round {
				sum += int64(weight)
			} else {
				sum += int64(round)
			}
		}
		return sum
	}
	start := normalizeOffset(offset, total)
	low, high := 0, maxWeight-1
	for low < high {
		mid := (low + high + 1) / 2
		if slotsBefore(mid) <= start {
			low = mid
		} else {
			high = mid - 1
		}
	}
	round := low
	rank := start - slotsBefore(round)
	anchor := 0
	for index, weight := range weights {
		if weight <= round {
			continue
		}
		if rank == 0 {
			anchor = index
			break
		}
		rank--
	}

	// First occurrences from the anchor onwards are: the rest of the landed
	// round, then the members before the anchor that still have weight in the
	// next round, then everything left in input order after the wrap. Later
	// rounds only repeat members already emitted, so they add nothing.
	ordered := make([]Candidate, 0, len(candidates))
	seen := make([]bool, len(candidates))
	for index := anchor; index < len(candidates); index++ {
		if weights[index] > round {
			seen[index] = true
			ordered = append(ordered, candidates[index])
		}
	}
	for index := 0; index < anchor; index++ {
		if weights[index] > round+1 {
			seen[index] = true
			ordered = append(ordered, candidates[index])
		}
	}
	for index := range candidates {
		if !seen[index] {
			ordered = append(ordered, candidates[index])
		}
	}
	return emptyResult(ordered)
}

func selectLeastInflight(candidates []Candidate) Result {
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].Inflight < candidates[j].Inflight
	})
	return emptyResult(candidates)
}
