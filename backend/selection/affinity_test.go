package selection

import (
	"reflect"
	"testing"
)

func TestSelectSessionAffinityRendezvousMembershipChanges(t *testing.T) {
	original := []Candidate{{UpstreamID: "a"}, {UpstreamID: "b"}, {UpstreamID: "c"}}
	removed := []Candidate{{UpstreamID: "a"}, {UpstreamID: "c"}}
	added := []Candidate{{UpstreamID: "a"}, {UpstreamID: "b"}, {UpstreamID: "c"}, {UpstreamID: "d"}}
	config := &AffinityConfig{Fallback: OrderFailover}

	for i := 0; i < 128; i++ {
		request := RequestFacts{SessionKey: "session-" + string(rune(i+1))}
		before, err := selectSessionAffinity(original, request, config, Options{}, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		if !before.SessionKeyFound || len(before.Candidates) != len(original) {
			t.Fatalf("unexpected original result: %#v", before)
		}

		afterRemoval, err := selectSessionAffinity(removed, request, config, Options{}, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		wantAfterRemoval := before.Candidates[0].UpstreamID
		if wantAfterRemoval == "b" {
			wantAfterRemoval = before.Candidates[1].UpstreamID
		}
		if got := afterRemoval.Candidates[0].UpstreamID; got != wantAfterRemoval {
			t.Fatalf("session %d after removal = %q, want %q", i, got, wantAfterRemoval)
		}

		afterAddition, err := selectSessionAffinity(added, request, config, Options{}, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		wantAfterAddition := before.Candidates[0].UpstreamID
		if afterAddition.Candidates[0].UpstreamID == "d" {
			wantAfterAddition = "d"
		}
		if got := afterAddition.Candidates[0].UpstreamID; got != wantAfterAddition {
			t.Fatalf("session %d after addition = %q, want %q", i, got, wantAfterAddition)
		}
	}
}

func TestSelectSessionAffinityDerivesHeaderAndBodyKeys(t *testing.T) {
	candidates := []Candidate{{UpstreamID: "a"}, {UpstreamID: "b"}, {UpstreamID: "c"}}
	explicit, err := selectSessionAffinity(candidates, RequestFacts{SessionKey: "tenant-42"}, nil, Options{}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}

	fromHeader, err := selectSessionAffinity(candidates, RequestFacts{
		Headers: map[string]string{"x-session-id": "tenant-42"},
	}, &AffinityConfig{Headers: []string{"X-Session-ID"}}, Options{}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !fromHeader.SessionKeyFound || !reflect.DeepEqual(affinityCandidateIDs(fromHeader.Candidates), affinityCandidateIDs(explicit.Candidates)) {
		t.Fatalf("header-derived order = %v, explicit = %v", affinityCandidateIDs(fromHeader.Candidates), affinityCandidateIDs(explicit.Candidates))
	}

	fromBody, err := selectSessionAffinity(candidates, RequestFacts{
		Body: map[string]any{"session": map[string]any{"id": "tenant-42"}},
	}, &AffinityConfig{BodyPaths: []string{"/session/id"}}, Options{}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !fromBody.SessionKeyFound || !reflect.DeepEqual(affinityCandidateIDs(fromBody.Candidates), affinityCandidateIDs(explicit.Candidates)) {
		t.Fatalf("body-derived order = %v, explicit = %v", affinityCandidateIDs(fromBody.Candidates), affinityCandidateIDs(explicit.Candidates))
	}
}

func TestSelectSessionAffinityWithoutKeyUsesFallback(t *testing.T) {
	candidates := []Candidate{{UpstreamID: "a"}, {UpstreamID: "b"}, {UpstreamID: "c"}}
	config := &AffinityConfig{Fallback: OrderRoundRobin}
	first, err := selectSessionAffinity(candidates, RequestFacts{}, config, Options{}, 0, 99)
	if err != nil {
		t.Fatal(err)
	}
	second, err := selectSessionAffinity(candidates, RequestFacts{}, config, Options{}, 1, 99)
	if err != nil {
		t.Fatal(err)
	}
	if first.SessionKeyFound || second.SessionKeyFound {
		t.Fatal("fallback without a key must not report SessionKeyFound")
	}
	if first.Candidates[0].UpstreamID == second.Candidates[0].UpstreamID {
		t.Fatalf("round-robin fallback stayed on %q", first.Candidates[0].UpstreamID)
	}
}

func TestSelectSessionAffinityDoesNotModifyInput(t *testing.T) {
	candidates := []Candidate{
		{UpstreamID: "b", Routing: Routing{Tags: map[string]string{"tier": "gold"}}},
		{UpstreamID: "a", Routing: Routing{Capabilities: []string{"tools"}}},
	}
	before := make([]Candidate, len(candidates))
	copy(before, candidates)
	before[0].Routing.Tags = map[string]string{"tier": "gold"}
	before[1].Routing.Capabilities = []string{"tools"}
	request := RequestFacts{SessionKey: "fixed", Headers: map[string]string{"X-Test": "value"}}
	requestBefore := RequestFacts{SessionKey: "fixed", Headers: map[string]string{"X-Test": "value"}}

	result, err := selectSessionAffinity(candidates, request, nil, Options{}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if result.Candidates == nil || result.Excluded == nil {
		t.Fatalf("result contains nil slices: %#v", result)
	}
	if !reflect.DeepEqual(candidates, before) || !reflect.DeepEqual(request, requestBefore) {
		t.Fatal("session affinity modified its input")
	}
}

func TestSelectSessionAffinityRejectsRecursiveOrRuleFallback(t *testing.T) {
	for _, fallback := range []string{OrderSessionAffinity, OrderRuleBased, "not-an-order"} {
		result, err := selectSessionAffinity(nil, RequestFacts{}, &AffinityConfig{Fallback: fallback}, Options{}, 0, 0)
		if err == nil {
			t.Fatalf("fallback %q was accepted", fallback)
		}
		if result.Candidates == nil || result.Excluded == nil {
			t.Fatalf("fallback %q returned nil result slices", fallback)
		}
	}
}

func affinityCandidateIDs(candidates []Candidate) []string {
	ids := make([]string, len(candidates))
	for i, candidate := range candidates {
		ids[i] = candidate.UpstreamID
	}
	return ids
}
