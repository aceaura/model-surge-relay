package adminapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aceaura/model-surge-relay/backend/affinitypin"
	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/capability"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/gateway"
	"github.com/aceaura/model-surge-relay/backend/protocol"
	"github.com/aceaura/model-surge-relay/backend/router"
	"github.com/aceaura/model-surge-relay/backend/runtime"
	"github.com/aceaura/model-surge-relay/backend/selection"
	"github.com/aceaura/model-surge-relay/backend/trace"
)

// Policy tools, revision history, import/export and shared dry-run execution.
// Every dry-run path here is strictly read-only: it never reserves cursors, never
// pins active upstreams, never records attempts or probes and never contacts an
// upstream URL.

type downstreamDryRunRequest struct {
	Protocol domain.Protocol   `json:"protocol"`
	TriedIDs []string          `json:"tried_ids,omitempty"`
	Headers  map[string]string `json:"headers,omitempty"`
	Body     json.RawMessage   `json:"body,omitempty"`
	Seed     int64             `json:"seed,omitempty"`
}

type policyDryRunRequest struct {
	Policy       *domain.PolicyInput `json:"policy"`
	Protocol     domain.Protocol     `json:"protocol"`
	PolicyID     string              `json:"policy_id,omitempty"`
	DownstreamID string              `json:"downstream_id,omitempty"`
	TriedIDs     []string            `json:"tried_ids,omitempty"`
	Headers      map[string]string   `json:"headers,omitempty"`
	Body         json.RawMessage     `json:"body,omitempty"`
	Seed         int64               `json:"seed,omitempty"`
}

func (s *Server) dryRun(w http.ResponseWriter, r *http.Request) {
	var input downstreamDryRunRequest
	if !decode(w, r, &input) {
		return
	}
	input.Protocol = domain.NormalizeProtocol(input.Protocol)
	if !input.Protocol.Valid() {
		writeError(w, apperr.Field(apperr.InvalidRequest, "protocol", "unknown protocol"))
		return
	}
	route, err := s.Store.RouteByID(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if !route.Downstream.Enabled {
		writeError(w, apperr.New(apperr.Disabled, "downstream is disabled"))
		return
	}
	result, err := s.executeDryRun(r.Context(), route, dryRunParams{
		Protocol: input.Protocol, TriedIDs: input.TriedIDs, Headers: input.Headers, Body: input.Body, Seed: input.Seed,
	}, dryRunCursorOptions{CursorPolicyID: route.Policy.Policy.ID})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result.Response)
}

func (s *Server) dryRunPolicy(w http.ResponseWriter, r *http.Request) {
	var req policyDryRunRequest
	if !decode(w, r, &req) {
		return
	}
	if req.Policy == nil {
		writeError(w, apperr.Field(apperr.InvalidRequest, "policy", "policy is required"))
		return
	}
	req.Protocol = domain.NormalizeProtocol(req.Protocol)
	if !req.Protocol.Valid() {
		writeError(w, apperr.Field(apperr.InvalidRequest, "protocol", "unknown protocol"))
		return
	}
	draft := req.Policy.Normalized()
	if err := domain.ValidatePolicyInput(draft); err != nil {
		writeError(w, err)
		return
	}
	policyIDForCursor := strings.TrimSpace(req.PolicyID)
	route, err := s.buildDraftRoute(r.Context(), draft, req.DownstreamID, policyIDForCursor)
	if err != nil {
		writeError(w, err)
		return
	}
	offset := int64(0)
	if policyIDForCursor != "" {
		offset, err = s.Store.CurrentOffset(r.Context(), policyIDForCursor, req.Protocol)
		if err != nil {
			writeError(w, err)
			return
		}
	}
	active := ""
	result, err := s.executeDryRun(r.Context(), route, dryRunParams{
		Protocol: req.Protocol, TriedIDs: req.TriedIDs, Headers: req.Headers, Body: req.Body, Seed: req.Seed,
	}, dryRunCursorOptions{
		CursorPolicyID: policyIDForCursor, FixedOffset: &offset, FixedActiveID: &active, AllowNoCandidates: true,
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result.Response)
}

func (s *Server) dryRunPolicyCompare(w http.ResponseWriter, r *http.Request) {
	var req policyDryRunRequest
	if !decode(w, r, &req) {
		return
	}
	policyID := strings.TrimSpace(req.PolicyID)
	if policyID == "" {
		writeError(w, apperr.Field(apperr.InvalidRequest, "policy_id", "policy_id is required"))
		return
	}
	req.Protocol = domain.NormalizeProtocol(req.Protocol)
	if !req.Protocol.Valid() {
		writeError(w, apperr.Field(apperr.InvalidRequest, "protocol", "unknown protocol"))
		return
	}
	savedDetail, err := s.Store.GetPolicy(r.Context(), policyID)
	if err != nil {
		writeError(w, err)
		return
	}
	var draft domain.PolicyInput
	if req.Policy != nil {
		draft = req.Policy.Normalized()
	} else {
		draft = policyInputFromDetail(savedDetail).Normalized()
	}
	if err := domain.ValidatePolicyInput(draft); err != nil {
		writeError(w, err)
		return
	}
	offset, err := s.Store.CurrentOffset(r.Context(), policyID, req.Protocol)
	if err != nil {
		writeError(w, err)
		return
	}
	activeID, err := s.Store.ActiveUpstream(r.Context(), policyID, req.Protocol)
	if err != nil {
		writeError(w, err)
		return
	}
	ds := s.dryRunDownstream(r.Context(), req.DownstreamID, policyID)
	savedEdges := make([]domain.RouteUpstream, 0, len(savedDetail.Upstreams))
	for _, binding := range savedDetail.Upstreams {
		weight := binding.Weight
		if weight == 0 {
			weight = 1
		}
		savedEdges = append(savedEdges, domain.RouteUpstream{
			Upstream: binding.Upstream, Enabled: binding.Enabled, Weight: weight, Position: binding.Position,
		})
	}
	savedPolicy := savedDetail.Policy
	savedPolicy.Config = domain.CloneStrategyConfig(savedDetail.Config)
	savedRoute := domain.Route{Downstream: ds, Policy: domain.RoutePolicy{Policy: savedPolicy, Upstreams: savedEdges}}

	draftEdges := make([]domain.RouteUpstream, 0, len(draft.Upstreams))
	for index, binding := range draft.Upstreams {
		upstream, err := s.Store.GetUpstream(r.Context(), binding.UpstreamID)
		if err != nil {
			writeError(w, apperr.Field(apperr.InvalidRequest, "policy.upstreams", "upstream does not exist: "+binding.UpstreamID))
			return
		}
		weight := binding.Weight
		if weight == 0 {
			weight = 1
		}
		draftEdges = append(draftEdges, domain.RouteUpstream{
			Upstream: upstream, Enabled: binding.Enabled, Weight: weight, Position: index,
		})
	}
	draftRoute := domain.Route{Downstream: ds, Policy: domain.RoutePolicy{Policy: domain.Policy{
		ID: "", Name: draft.Name, Note: draft.Note, Enabled: true, Mode: draft.Mode, Config: domain.CloneStrategyConfig(draft.Config),
	}, Upstreams: draftEdges}}

	params := dryRunParams{
		Protocol: req.Protocol, TriedIDs: req.TriedIDs, Headers: req.Headers, Body: req.Body, Seed: req.Seed,
	}
	cursor := dryRunCursorOptions{
		CursorPolicyID: policyID, FixedOffset: &offset, FixedActiveID: &activeID, AllowNoCandidates: true,
	}
	savedResult, err := s.executeDryRun(r.Context(), savedRoute, params, cursor)
	if err != nil {
		writeError(w, err)
		return
	}
	draftResult, err := s.executeDryRun(r.Context(), draftRoute, params, cursor)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, buildDryRunCompareResponse(savedResult, draftResult))
}

func (s *Server) exportPolicies(w http.ResponseWriter, r *http.Request) {
	out, err := s.Store.ExportPolicies(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) importPolicies(w http.ResponseWriter, r *http.Request) {
	var body domain.PolicyExport
	if !decode(w, r, &body) {
		return
	}
	imported, details, err := s.Store.ImportPolicies(r.Context(), body)
	if err != nil {
		if writePolicyError(w, err) {
			return
		}
		writeError(w, err)
		return
	}
	reads := make([]domain.PolicyDetailRead, 0, len(details))
	for _, detail := range details {
		reads = append(reads, detail.Read())
	}
	writeJSON(w, http.StatusOK, map[string]any{"imported": imported, "policies": reads})
}

func (s *Server) listPolicyRevisions(w http.ResponseWriter, r *http.Request) {
	revisions, err := s.Store.ListPolicyRevisions(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if revisions == nil {
		revisions = []domain.PolicyRevision{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"revisions": revisions})
}

func (s *Server) getPolicyRevision(w http.ResponseWriter, r *http.Request) {
	revisionNumber, err := strconv.ParseInt(r.PathValue("revision"), 10, 64)
	if err != nil {
		writeError(w, apperr.Field(apperr.InvalidRequest, "revision", "revision must be an integer"))
		return
	}
	revision, err := s.Store.GetPolicyRevision(r.Context(), r.PathValue("id"), revisionNumber)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, revision)
}

func (s *Server) rollbackPolicy(w http.ResponseWriter, r *http.Request) {
	revisionNumber, err := strconv.ParseInt(r.PathValue("revision"), 10, 64)
	if err != nil {
		writeError(w, apperr.Field(apperr.InvalidRequest, "revision", "revision must be an integer"))
		return
	}
	detail, err := s.Store.RollbackPolicy(r.Context(), r.PathValue("id"), revisionNumber)
	if err != nil {
		if writePolicyError(w, err) {
			return
		}
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail.Read())
}

func (s *Server) dryRunDownstream(ctx context.Context, downstreamID, policyID string) domain.Downstream {
	if downstreamID != "" {
		if downstream, err := s.Store.GetDownstream(ctx, downstreamID); err == nil {
			downstream.Enabled = true
			return downstream
		}
	}
	return domain.Downstream{
		ID: downstreamID, Name: "draft-preview", Enabled: true, PolicyID: policyID,
	}
}

func (s *Server) buildDraftRoute(ctx context.Context, draft domain.PolicyInput, downstreamID, policyIDForCursor string) (domain.Route, error) {
	ds := s.dryRunDownstream(ctx, downstreamID, policyIDForCursor)
	edges := make([]domain.RouteUpstream, 0, len(draft.Upstreams))
	for index, binding := range draft.Upstreams {
		upstream, err := s.Store.GetUpstream(ctx, binding.UpstreamID)
		if err != nil {
			return domain.Route{}, apperr.Field(apperr.InvalidRequest, "policy.upstreams", "upstream does not exist: "+binding.UpstreamID)
		}
		weight := binding.Weight
		if weight == 0 {
			weight = 1
		}
		edges = append(edges, domain.RouteUpstream{
			Upstream: upstream, Enabled: binding.Enabled, Weight: weight, Position: index,
		})
	}
	return domain.Route{Downstream: ds, Policy: domain.RoutePolicy{Policy: domain.Policy{
		ID: policyIDForCursor, Name: draft.Name, Note: draft.Note, Enabled: true,
		Mode: draft.Mode, Config: domain.CloneStrategyConfig(draft.Config),
	}, Upstreams: edges}}, nil
}

func policyInputFromDetail(detail domain.PolicyDetail) domain.PolicyInput {
	bindings := make([]domain.PolicyUpstreamBindingInput, len(detail.Upstreams))
	for index, binding := range detail.Upstreams {
		bindings[index] = domain.PolicyUpstreamBindingInput{
			UpstreamID: binding.UpstreamID, Enabled: binding.Enabled, Weight: binding.Weight,
		}
	}
	return domain.PolicyInput{
		Name: detail.Name, Note: detail.Note, Enabled: detail.Enabled, Mode: detail.Mode,
		Config: domain.CloneStrategyConfig(detail.Config), Upstreams: bindings,
	}
}

type dryRunParams struct {
	Protocol domain.Protocol
	TriedIDs []string
	Headers  map[string]string
	Body     json.RawMessage
	Seed     int64
}

type dryRunCursorOptions struct {
	CursorPolicyID    string
	FixedOffset       *int64
	FixedActiveID     *string
	AllowNoCandidates bool
}

type dryRunResult struct {
	Response       map[string]any
	CandidateIDs   []string
	CandidateNames []string
}

type dryRunPlanPreview struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	PlanStatus string `json:"plan_status"`
	Mode       string `json:"mode,omitempty"`
	Effective  string `json:"effective,omitempty"`
	Adjusted   bool   `json:"adjusted"`
}

type dryRunCandidateView struct {
	ID          string                 `json:"id"`
	Name        string                 `json:"name"`
	Protocol    domain.Protocol        `json:"protocol"`
	NativeModel string                 `json:"native_model"`
	Position    int                    `json:"position"`
	Active      bool                   `json:"active"`
	Weight      int                    `json:"weight"`
	Inflight    int64                  `json:"inflight"`
	PolicyID    string                 `json:"policy_id"`
	PolicyName  string                 `json:"policy_name"`
	Rank        int                    `json:"rank"`
	Score       *float64               `json:"score"`
	Reason      string                 `json:"reason"`
	Detail      string                 `json:"detail"`
	Explanation *selection.Explanation `json:"explanation"`
}

func (s *Server) executeDryRun(ctx context.Context, route domain.Route, params dryRunParams, cursor dryRunCursorOptions) (*dryRunResult, error) {
	policy := route.Policy.Policy
	raw := params.Body
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	var bodyMap map[string]any
	if err := json.Unmarshal(raw, &bodyMap); err != nil || bodyMap == nil {
		return nil, apperr.Field(apperr.InvalidRequest, "body", "invalid native request body")
	}
	if model, ok := bodyMap["model"].(string); !ok || model == "" {
		bodyMap["model"] = route.Downstream.Name
	}
	raw, err := json.Marshal(bodyMap)
	if err != nil {
		return nil, apperr.New(apperr.Internal, "build dry-run request")
	}
	_, stream, err := protocol.For(params.Protocol).ParseRequest(raw)
	if err != nil {
		return nil, apperr.Field(apperr.InvalidRequest, "body", "invalid native request body")
	}
	headers := make(http.Header, len(params.Headers))
	for name, value := range params.Headers {
		headers.Set(name, value)
	}
	var affinity *selection.AffinityConfig
	if policy.Config != nil {
		affinity = policy.Config.Affinity
	}
	facts, err := gateway.BuildRequestFactsChecked(raw, params.Protocol, stream, headers, affinity)
	if err != nil {
		return nil, apperr.Field(apperr.InvalidRequest, "body", "invalid request capability fields")
	}
	states, err := s.Runtime.States(ctx)
	if err != nil {
		return nil, err
	}
	windows, err := s.Runtime.CurrentUsageWindows(ctx)
	if err != nil {
		return nil, err
	}
	effective := policy.EffectiveStrategy()
	options := router.SelectionOptions{
		Seed: params.Seed, Request: facts, Inflight: s.Runtime.InflightSnapshot(),
		Usage: dryRunUsageSnapshot(windows), Explain: true,
	}
	affinityPinKey := ""
	if affinity != nil && (policy.Mode == domain.OrderSessionAffinity || policy.Mode == domain.OrderRuleBased) {
		normalizedAffinity := affinity.Normalize()
		if normalizedAffinity.PinEnabledEffective() && facts.SessionKey != "" {
			affinityPinKey = affinitypin.Key(policy.ID, route.Downstream.ID, normalizedAffinity.ScopeByDownstreamEnabled(), facts.SessionKey)
			if pinnedID, ok := s.affinityPinStore().Lookup(ctx, affinityPinKey); ok {
				options.PinnedUpstreamID = pinnedID
			}
		}
	}
	if cursor.FixedActiveID != nil {
		options.ActiveUpstreamID = *cursor.FixedActiveID
	} else if policy.Mode == domain.OrderStickyFailover {
		lookupID := cursor.CursorPolicyID
		if lookupID == "" {
			lookupID = policy.ID
		}
		if lookupID != "" {
			options.ActiveUpstreamID, err = s.Store.ActiveUpstream(ctx, lookupID, params.Protocol)
			if err != nil {
				return nil, err
			}
		}
	}
	if cursor.FixedOffset != nil {
		options.Offset = *cursor.FixedOffset
	} else if router.NeedsOffset(policy, facts) {
		// CurrentOffset is deliberately read-only: dry-run never reserves or
		// advances scheduling state and never contacts an upstream.
		lookupID := cursor.CursorPolicyID
		if lookupID == "" {
			lookupID = policy.ID
		}
		if lookupID != "" {
			options.Offset, err = s.Store.CurrentOffset(ctx, lookupID, params.Protocol)
			if err != nil {
				return nil, err
			}
		}
	}
	tried := make(map[string]bool, len(params.TriedIDs))
	for _, id := range params.TriedIDs {
		tried[id] = true
	}
	_, plans, capableIDs := gateway.StaticCapabilityPlan(route, params.Protocol, facts.Requirements, facts.Body)
	capabilityRejected := gateway.ProtocolEligibleCount(route, params.Protocol) > 0 && len(capableIDs) == 0
	previews := make([]dryRunPlanPreview, 0, len(route.Policy.Upstreams))
	for _, edge := range route.Policy.Upstreams {
		plan, ok := plans[edge.Upstream.ID]
		status := capability.StatusUnsupported
		if ok {
			status = plan.Status
		}
		previews = append(previews, dryRunPlanPreview{
			ID: edge.Upstream.ID, Name: edge.Upstream.Name, PlanStatus: string(status),
			Mode: plan.Mode, Effective: plan.EffectiveInfo, Adjusted: plan.Adjusted,
		})
	}
	selected := router.Select(route, states, params.Protocol, tried, options)
	if selected.Err != nil && !cursor.AllowNoCandidates {
		return nil, apperr.New(apperr.NoAvailableUpstream, "no available upstream for this protocol")
	}
	effectiveOrder := string(policy.Mode)
	if effectiveOrder == "" {
		effectiveOrder = string(effective.Mode)
	}
	if selected.Fallback != nil && selected.Fallback.Used && selected.Fallback.Order != nil && *selected.Fallback.Order != "" {
		effectiveOrder = *selected.Fallback.Order
	}
	candidates := make([]dryRunCandidateView, 0, len(selected.Candidates))
	effectiveSequence := make([]string, 0, len(selected.Candidates))
	effectiveSequenceNames := make([]string, 0, len(selected.Candidates))
	candidateIDs := make([]string, 0, len(selected.Candidates))
	candidateNames := make([]string, 0, len(selected.Candidates))
	if selected.Err == nil {
		for index, item := range selected.Candidates {
			upstream := item.Upstream
			exp, hasExp := selected.Scores[upstream.ID]
			var score *float64
			var expPtr *selection.Explanation
			note := ""
			if hasExp {
				score = exp.Score
				copyExp := exp
				expPtr = &copyExp
				note = exp.Note
			}
			rank := index + 1
			candidates = append(candidates, dryRunCandidateView{
				ID: upstream.ID, Name: upstream.Name, Protocol: upstream.Protocol,
				NativeModel: upstream.NativeModel, Position: item.UpstreamPosition, Active: item.Active,
				Weight: item.Weight, Inflight: item.Inflight,
				PolicyID: item.PolicyID, PolicyName: item.PolicyName,
				Rank: rank, Score: score,
				Reason: candidateReasonText(string(policy.Mode), effectiveOrder, rank, upstream.Routing.Pricing.Currency, exp, hasExp, selected.Fallback),
				Detail: note, Explanation: expPtr,
			})
			effectiveSequence = append(effectiveSequence, upstream.ID)
			effectiveSequenceNames = append(effectiveSequenceNames, upstream.Name)
			candidateIDs = append(candidateIDs, upstream.ID)
			candidateNames = append(candidateNames, upstream.Name)
		}
	}
	maxAttempts := effective.Config.MaxAttempts
	if maxAttempts == 0 {
		maxAttempts = len(candidates)
	}
	excluded := make([]map[string]any, 0, len(selected.Excluded))
	for _, item := range selected.Excluded {
		rawExcluded, err := json.Marshal(item)
		if err != nil {
			return nil, err
		}
		var entry map[string]any
		if err := json.Unmarshal(rawExcluded, &entry); err != nil {
			return nil, err
		}
		entry["reason_label"] = exclusionReasonLabel(string(item.Reason))
		excluded = append(excluded, entry)
	}
	scores := selected.Scores
	if scores == nil {
		scores = map[string]selection.Explanation{}
	}
	fallback := selected.Fallback
	if fallback == nil {
		fallback = &selection.FallbackInfo{Used: false}
	}
	traceRecord := trace.RecordDryRun(route, params.Protocol, facts, trace.RetrySummaryFromStrategy(effective.Config),
		effective.Config.MaxAttempts, options.Offset, params.Seed, options.ActiveUpstreamID,
		router.NeedsOffset(policy, facts), selected, time.Now(), capabilityRejected)
	requirementsSummary := map[string]any{
		"has_images": facts.Requirements.HasImages, "image_count": facts.Requirements.ImageCount,
		"effort_kind": facts.Requirements.EffortKind, "effort_name": facts.Requirements.EffortName,
	}
	response := map[string]any{
		"requirements": requirementsSummary, "requirements_satisfied": !capabilityRejected, "plan_preview": previews,
		"policy_id": policy.ID, "policy_name": policy.Name, "mode": policy.Mode,
		"effective_order": effectiveOrder, "max_attempts": maxAttempts,
		"offset": options.Offset, "seed": params.Seed, "active_upstream_id": options.ActiveUpstreamID,
		"matched_rule": selected.MatchedRule, "session_key_found": selected.SessionKeyFound,
		"candidates": candidates, "excluded": excluded, "scores": scores,
		"fallback": fallback, "trace": traceRecord,
		"effective_sequence": effectiveSequence, "effective_sequence_names": effectiveSequenceNames,
	}
	if effective.Config.RetryPolicy != nil {
		normalized := effective.Config.RetryPolicy.Normalize()
		response["retry_policy"] = normalized
	}
	if policy.Mode == domain.OrderRuleBased {
		ruleTrace := selected.RuleTrace
		if ruleTrace == nil {
			ruleTrace = make([]selection.RuleTraceEntry, 0)
		}
		response["rule_trace"] = ruleTrace
	}
	if policy.Mode == domain.OrderSessionAffinity || policy.Mode == domain.OrderRuleBased {
		source := facts.SessionKeySource
		if source == "" {
			source = selection.AffinityKeySourceNone
		}
		pinHit := false
		if affinityPinKey != "" && options.PinnedUpstreamID != "" && selected.SessionKeyFound && len(selected.Candidates) > 0 {
			pinHit = selected.Candidates[0].Upstream.ID == options.PinnedUpstreamID
		}
		keyHash := ""
		if facts.SessionKey != "" {
			digest := sha256.Sum256([]byte(facts.SessionKey))
			keyHash = hex.EncodeToString(digest[:])[:12]
		}
		response["affinity_key_source"] = source
		response["affinity_pin_enabled"] = affinityPinKey != ""
		response["affinity_pin_hit"] = pinHit
		response["affinity_key_hash"] = keyHash
		if options.PinnedUpstreamID != "" {
			response["affinity_pinned_upstream_id"] = options.PinnedUpstreamID
		}
	}
	if cursor.AllowNoCandidates && (selected.Err != nil || (len(candidates) == 0 && !capabilityRejected)) {
		response["selection_error"] = "no_available_upstream"
	}
	return &dryRunResult{
		Response: response, CandidateIDs: candidateIDs, CandidateNames: candidateNames,
	}, nil
}

func buildDryRunCompareResponse(saved, draft *dryRunResult) map[string]any {
	added := make([]string, 0)
	addedNames := make([]string, 0)
	removed := make([]string, 0)
	removedNames := make([]string, 0)
	savedSet := make(map[string]bool, len(saved.CandidateIDs))
	draftSet := make(map[string]bool, len(draft.CandidateIDs))
	for _, id := range saved.CandidateIDs {
		savedSet[id] = true
	}
	for index, id := range draft.CandidateIDs {
		draftSet[id] = true
		if !savedSet[id] {
			added = append(added, id)
			addedNames = append(addedNames, draft.CandidateNames[index])
		}
	}
	for index, id := range saved.CandidateIDs {
		if !draftSet[id] {
			removed = append(removed, id)
			removedNames = append(removedNames, saved.CandidateNames[index])
		}
	}
	orderChanged := !slices.Equal(saved.CandidateIDs, draft.CandidateIDs)
	firstChanged := false
	switch {
	case len(saved.CandidateIDs) == 0 && len(draft.CandidateIDs) == 0:
		firstChanged = false
	case len(saved.CandidateIDs) == 0 || len(draft.CandidateIDs) == 0:
		firstChanged = true
	default:
		firstChanged = saved.CandidateIDs[0] != draft.CandidateIDs[0]
	}
	return map[string]any{
		"saved": saved.Response, "draft": draft.Response,
		"order_changed": orderChanged, "first_candidate_changed": firstChanged,
		"added": added, "removed": removed, "added_names": addedNames, "removed_names": removedNames,
	}
}

func exclusionReasonLabel(reason string) string {
	labels := map[string]string{
		"disabled":                   "上游已停用",
		"policy_disabled":            "分组已停用",
		"binding_disabled":           "成员绑定已停用",
		"protocol_mismatch":          "协议不匹配（仅同协议转发）",
		"cooling":                    "冷却隔离中（含探针占用）",
		"already_tried":              "本次请求已尝试",
		"quota_exhausted":            "配额已用尽",
		"rule_unmatched":             "未命中路由规则",
		"rule_empty_candidates":      "命中规则但无可用成员",
		"upstream_metadata_mismatch": "成员标签/地域等元数据不匹配",
		"vision_unsupported":         "不支持图像输入",
		"effort_unsupported":         "不支持当前推理档",
		"capability_unknown":         "模型能力未通过预检",
	}
	if label, ok := labels[reason]; ok {
		return label
	}
	if reason == "" {
		return "未知原因"
	}
	return reason
}

func modeReasonBase(mode string) string {
	switch mode {
	case "failover":
		return "按成员顺序依次优先"
	case "sticky_failover":
		return "优先当前粘性上游，失败后才切换"
	case "round_robin":
		return "按轮询顺序（当前游标位次）"
	case "weighted_round_robin":
		return "按平滑权重轮询"
	case "random":
		return "按请求种子确定性随机"
	case "weighted_random":
		return "按权重随机抽样"
	case "least_inflight":
		return "当前在途请求最少优先"
	case "adaptive":
		return "按预估耗时与成功率综合评分"
	case "quota_aware":
		return "优先配额余量充足的上游"
	case "cost_first":
		return "按预估请求成本从低到高"
	case "session_affinity":
		return "按会话键一致性哈希绑定"
	case "rule_based":
		return "按命中规则与成员标签筛选"
	default:
		return "按策略综合顺序排列"
	}
}

func candidateReasonText(policyMode, effectiveOrder string, rank int, pricingCurrency string, exp selection.Explanation, hasExp bool, fallback *selection.FallbackInfo) string {
	baseMode := policyMode
	if fallback != nil && fallback.Used && effectiveOrder != "" {
		baseMode = effectiveOrder
	}
	isCostFirst := baseMode == string(domain.OrderCostFirst)
	currency := strings.TrimSpace(pricingCurrency)
	var builder strings.Builder
	if isCostFirst && hasExp && exp.EstimatedCost == nil {
		switch {
		case strings.HasPrefix(exp.Note, "estimated cost overflows"):
			builder.WriteString("预估成本超出可比较数值范围，排在常规计价成员之后")
		case strings.HasPrefix(exp.Note, "no comparable pricing currency"):
			builder.WriteString("候选均无可用定价币种，保留原编排顺序")
		case currency == "":
			builder.WriteString("未配置上游定价，不参与成本比价并排在可比价成员之后")
		default:
			builder.WriteString("定价币种 ")
			builder.WriteString(currency)
			builder.WriteString(" 与参考币种不一致，不混算成本并排在可比价成员之后")
		}
		builder.WriteString("（第 ")
		builder.WriteString(strconv.Itoa(rank))
		builder.WriteString(" 位）")
	} else {
		builder.WriteString(modeReasonBase(baseMode))
		builder.WriteString("，第 ")
		builder.WriteString(strconv.Itoa(rank))
		builder.WriteString(" 位")
	}
	if hasExp {
		if exp.Score != nil && !isCostFirst && exp.EstimatedCost == nil {
			if baseMode == string(domain.OrderAdaptive) {
				builder.WriteString("，预估耗时评分 ")
			} else {
				builder.WriteString("，评分 ")
			}
			builder.WriteString(formatDryRunNumber(*exp.Score))
		}
		if exp.EstimatedCost != nil {
			builder.WriteString("，预估成本 ")
			builder.WriteString(formatDryRunNumber(*exp.EstimatedCost))
			builder.WriteString(" micros")
			if currency != "" {
				builder.WriteString("（")
				builder.WriteString(currency)
				builder.WriteString("）")
			}
		}
		if exp.WeightShare != nil {
			builder.WriteString("，权重占比 ")
			builder.WriteString(strconv.FormatFloat(*exp.WeightShare*100, 'f', 1, 64))
			builder.WriteString("%")
		}
		if exp.QuotaUtilization != nil {
			builder.WriteString("，配额利用率 ")
			builder.WriteString(strconv.FormatFloat(*exp.QuotaUtilization*100, 'f', 1, 64))
			builder.WriteString("%")
		}
		if exp.SuccessRate != nil {
			builder.WriteString("，成功率 ")
			builder.WriteString(strconv.FormatFloat(*exp.SuccessRate*100, 'f', 1, 64))
			builder.WriteString("%")
		}
		if exp.Explore != nil && *exp.Explore {
			builder.WriteString("（探索流量）")
		}
		if exp.ColdStart != nil && *exp.ColdStart {
			builder.WriteString("（冷启动）")
		}
		if exp.NearOptimal != nil && *exp.NearOptimal {
			builder.WriteString("（近优打散候选）")
		}
		if exp.Bucket != nil {
			builder.WriteString("（灰度桶 ")
			builder.WriteString(strconv.Itoa(*exp.Bucket))
			builder.WriteString("/100）")
		}
	}
	if fallback != nil && fallback.Used {
		builder.WriteString("；经后备排序：")
		chain := translateFallbackChain(fallback.Reason)
		if chain != "" {
			builder.WriteString(chain)
		} else {
			builder.WriteString(modeReasonBase(effectiveOrder))
		}
	}
	return builder.String()
}

func translateFallbackChain(reason *string) string {
	if reason == nil {
		return ""
	}
	raw := strings.TrimSpace(*reason)
	if raw == "" {
		return ""
	}
	parts := strings.Split(raw, " -> ")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		switch trimmed {
		case "rule_unmatched":
			out = append(out, "规则未命中")
		case "rule_empty_candidates":
			out = append(out, "规则命中但滤空")
		case "session_key_not_found":
			out = append(out, "未找到会话键")
		case "":
			continue
		default:
			out = append(out, trimmed)
		}
	}
	return strings.Join(out, " → ")
}

func formatDryRunNumber(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

func dryRunUsageSnapshot(windows map[string]runtime.UsageWindows) map[string]selection.UsageWindows {
	snapshot := make(map[string]selection.UsageWindows, len(windows))
	for upstreamID, window := range windows {
		usage := selection.UsageWindows{}
		if window.Minute != nil {
			usage.MinuteRequests = window.Minute.RequestCount
			usage.MinuteTokens = dryRunWindowTokens(*window.Minute)
		}
		if window.Day != nil {
			usage.DayRequests = window.Day.RequestCount
			usage.DayTokens = dryRunWindowTokens(*window.Day)
		}
		snapshot[upstreamID] = usage
	}
	return snapshot
}

func dryRunWindowTokens(usage domain.Usage) int64 {
	return usage.InputTokens + usage.OutputTokens
}
