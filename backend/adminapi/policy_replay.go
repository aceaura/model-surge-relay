package adminapi

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/protocol"
	"github.com/aceaura/model-surge-relay/backend/router"
	"github.com/aceaura/model-surge-relay/backend/selection"
	"github.com/aceaura/model-surge-relay/backend/trace"
)

const (
	defaultReplaySinceHours = 24
	maxReplaySinceHours     = 720
	defaultReplayLimit      = 50
	maxReplayLimit          = 100
)

type policyReplayRequest struct {
	Policy       *domain.PolicyInput `json:"policy"`
	PolicyID     string              `json:"policy_id,omitempty"`
	DownstreamID string              `json:"downstream_id,omitempty"`
	SinceHours   int                 `json:"since_hours,omitempty"`
	Limit        int                 `json:"limit,omitempty"`
}

type policyReplaySample struct {
	RequestID                string    `json:"request_id"`
	CreatedAt                time.Time `json:"created_at"`
	Protocol                 string    `json:"protocol"`
	DownstreamID             string    `json:"downstream_id"`
	HistoryPolicyID          string    `json:"history_policy_id"`
	HistoryFirstUpstreamID   string    `json:"history_first_upstream_id"`
	HistoryFirstUpstreamName string    `json:"history_first_upstream_name"`
	HistoryCandidateIDs      []string  `json:"history_candidate_ids"`
	HistoryCandidateNames    []string  `json:"history_candidate_names"`
	ReplayFirstUpstreamID    string    `json:"replay_first_upstream_id"`
	ReplayFirstUpstreamName  string    `json:"replay_first_upstream_name"`
	ReplayCandidateIDs       []string  `json:"replay_candidate_ids"`
	ReplayCandidateNames     []string  `json:"replay_candidate_names"`
	FirstChanged             bool      `json:"first_changed"`
	OrderChanged             bool      `json:"order_changed"`
	ReplayError              string    `json:"replay_error,omitempty"`
}

type policyReplayResponse struct {
	PolicyID          string                `json:"policy_id"`
	DownstreamID      string                `json:"downstream_id"`
	PolicyMode        domain.SelectionOrder `json:"policy_mode"`
	SinceHours        int                   `json:"since_hours"`
	Limit             int                   `json:"limit"`
	WindowStart       time.Time             `json:"window_start"`
	GeneratedAt       time.Time             `json:"generated_at"`
	SampleCount       int                   `json:"sample_count"`
	EvaluatedCount    int                   `json:"evaluated_count"`
	SkippedCount      int                   `json:"skipped_count"`
	NoCandidateCount  int                   `json:"no_candidate_count"`
	FirstChangedCount int                   `json:"first_changed_count"`
	OrderChangedCount int                   `json:"order_changed_count"`
	FirstChangeRate   float64               `json:"first_change_rate"`
	OrderChangeRate   float64               `json:"order_change_rate"`
	Samples           []policyReplaySample  `json:"samples"`
	Limitations       []string              `json:"limitations"`
}

func (s *Server) dryRunPolicyReplay(w http.ResponseWriter, r *http.Request) {
	var req policyReplayRequest
	if !decode(w, r, &req) {
		return
	}
	policyID := strings.TrimSpace(req.PolicyID)
	downstreamID := strings.TrimSpace(req.DownstreamID)
	if policyID == "" && downstreamID == "" {
		writeError(w, apperr.Field(apperr.InvalidRequest, "policy_id", "policy_id or downstream_id is required"))
		return
	}
	sinceHours := req.SinceHours
	if sinceHours == 0 {
		sinceHours = defaultReplaySinceHours
	}
	if sinceHours < 1 || sinceHours > maxReplaySinceHours {
		writeError(w, apperr.Field(apperr.InvalidRequest, "since_hours", "since_hours must be between 1 and 720"))
		return
	}
	limit := req.Limit
	if limit == 0 {
		limit = defaultReplayLimit
	}
	if limit < 1 || limit > maxReplayLimit {
		writeError(w, apperr.Field(apperr.InvalidRequest, "limit", "limit must be between 1 and 100"))
		return
	}

	var draft domain.PolicyInput
	if req.Policy != nil {
		draft = req.Policy.Normalized()
	} else {
		if policyID == "" {
			writeError(w, apperr.Field(apperr.InvalidRequest, "policy_id", "policy_id is required when policy draft is omitted"))
			return
		}
		detail, err := s.Store.GetPolicy(r.Context(), policyID)
		if err != nil {
			writeError(w, err)
			return
		}
		draft = policyInputFromDetail(detail).Normalized()
	}
	if err := domain.ValidatePolicyInput(draft); err != nil {
		writeError(w, err)
		return
	}

	route, err := s.buildDraftRoute(r.Context(), draft, downstreamID, policyID)
	if err != nil {
		writeError(w, err)
		return
	}
	states, err := s.Runtime.States(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	windows, err := s.Runtime.CurrentUsageWindows(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	usage := dryRunUsageSnapshot(windows)
	inflight := s.Runtime.InflightSnapshot()

	now := time.Now()
	windowStart := now.Add(-time.Duration(sinceHours) * time.Hour)
	rows, err := s.Store.Pool().Query(r.Context(), `SELECT id, created_at, protocol,
		COALESCE(downstream_id, ''), COALESCE(policy_id, ''), trace, request_body
		FROM request_logs
		WHERE ($1 = '' OR policy_id = $1) AND ($2 = '' OR downstream_id = $2) AND created_at >= $3
		ORDER BY created_at DESC, id DESC
		LIMIT $4`, policyID, downstreamID, windowStart, limit)
	if err != nil {
		writeError(w, err)
		return
	}
	defer rows.Close()

	resp := policyReplayResponse{
		PolicyID: policyID, DownstreamID: downstreamID, PolicyMode: draft.Mode,
		SinceHours: sinceHours, Limit: limit, WindowStart: windowStart, GeneratedAt: now,
		Samples:     make([]policyReplaySample, 0),
		Limitations: replayLimitations(draft),
	}
	for rows.Next() {
		var (
			id, protocolName, rowDownstreamID, rowPolicyID string
			createdAt                                      time.Time
			traceRaw, bodyRaw                              []byte
		)
		if err := rows.Scan(&id, &createdAt, &protocolName, &rowDownstreamID, &rowPolicyID, &traceRaw, &bodyRaw); err != nil {
			writeError(w, err)
			return
		}
		resp.SampleCount++
		proto := domain.NormalizeProtocol(domain.Protocol(protocolName))
		var tr trace.Trace
		if !proto.Valid() || json.Unmarshal(traceRaw, &tr) != nil || len(tr.Attempts) == 0 {
			resp.SkippedCount++
			continue
		}
		histIDs, histNames, histFirst, histFirstName := replayHistoryOrder(tr.Attempts[0])
		if len(histIDs) == 0 && histFirst == "" {
			resp.SkippedCount++
			continue
		}

		bodyMap := map[string]any{}
		if len(bodyRaw) > 0 {
			var decoded map[string]any
			if json.Unmarshal(bodyRaw, &decoded) == nil && decoded != nil {
				bodyMap = decoded
			}
		}
		reqBody := bodyMap
		reqFacts, err := protocol.ExtractRequirements(proto, reqBody)
		if err != nil {
			reqFacts = selection.RequestRequirements{EffortKind: selection.EffortKindNone}
			if tr.Facts.EffortName != "" {
				reqFacts.EffortKind = selection.EffortKindLevel
				reqFacts.EffortName = tr.Facts.EffortName
			}
		}
		reqFacts.HasImages = tr.Facts.HasImages
		reqFacts.ImageCount = tr.Facts.ImageCount

		facts := selection.RequestFacts{
			Protocol: protocolName, Stream: tr.Facts.Stream,
			Headers: map[string]string{}, Body: bodyMap, Text: "",
			RawBytes: tr.Facts.RawBytes, OutputTokens: tr.Facts.DeclaredOutputTokens,
			Requirements: reqFacts, Now: createdAt,
		}
		if tr.Facts.SessionKeyFound && tr.Facts.SessionKeyHash != "" {
			facts.SessionKey = "replay-h:" + tr.Facts.SessionKeyHash
			facts.SessionKeySource = "session_hash"
		}
		activeID := ""
		if tr.Context.ActiveUpstreamID != nil {
			activeID = *tr.Context.ActiveUpstreamID
		}
		res := router.SelectAt(route, states, proto, map[string]bool{}, router.SelectionOptions{
			Offset: tr.Context.Offset, Seed: tr.Context.Seed, ActiveUpstreamID: activeID,
			Request: facts, Inflight: inflight, Usage: usage, Explain: false, PinnedUpstreamID: "",
		}, now)

		replayIDs := make([]string, 0, len(res.Candidates))
		replayNames := make([]string, 0, len(res.Candidates))
		nameByID := make(map[string]string, len(res.Candidates))
		for _, candidate := range res.Candidates {
			replayIDs = append(replayIDs, candidate.Upstream.ID)
			replayNames = append(replayNames, candidate.Upstream.Name)
			nameByID[candidate.Upstream.ID] = candidate.Upstream.Name
		}
		replayFirst, replayFirstName, replayErr := "", "", ""
		if len(replayIDs) > 0 {
			replayFirst = replayIDs[0]
			replayFirstName = replayNames[0]
		}
		if res.Err != nil {
			replayErr = res.Err.Error()
		} else if len(replayIDs) == 0 {
			replayErr = "no_available_candidates"
		}
		if len(replayIDs) == 0 {
			resp.NoCandidateCount++
		}
		firstChanged := histFirst != replayFirst
		orderChanged := replayRelativeOrderChanged(histIDs, replayIDs)
		if firstChanged {
			resp.FirstChangedCount++
		}
		if orderChanged {
			resp.OrderChangedCount++
		}
		if histFirstName == "" && histFirst != "" {
			histFirstName = nameByID[histFirst]
		}
		resp.EvaluatedCount++
		resp.Samples = append(resp.Samples, policyReplaySample{
			RequestID: id, CreatedAt: createdAt, Protocol: protocolName,
			DownstreamID: rowDownstreamID, HistoryPolicyID: rowPolicyID,
			HistoryFirstUpstreamID: histFirst, HistoryFirstUpstreamName: histFirstName,
			HistoryCandidateIDs: histIDs, HistoryCandidateNames: histNames,
			ReplayFirstUpstreamID: replayFirst, ReplayFirstUpstreamName: replayFirstName,
			ReplayCandidateIDs: replayIDs, ReplayCandidateNames: replayNames,
			FirstChanged: firstChanged, OrderChanged: orderChanged, ReplayError: replayErr,
		})
	}
	if err := rows.Err(); err != nil {
		writeError(w, err)
		return
	}
	if resp.EvaluatedCount > 0 {
		resp.FirstChangeRate = float64(resp.FirstChangedCount) / float64(resp.EvaluatedCount)
		resp.OrderChangeRate = float64(resp.OrderChangedCount) / float64(resp.EvaluatedCount)
	}
	writeJSON(w, http.StatusOK, resp)
}

func replayHistoryOrder(attempt trace.Attempt) (ids, names []string, first, firstName string) {
	ordered := append([]trace.Candidate(nil), attempt.Selection.Candidates...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Rank != ordered[j].Rank {
			return ordered[i].Rank < ordered[j].Rank
		}
		return ordered[i].UpstreamID < ordered[j].UpstreamID
	})
	ids = make([]string, 0, len(ordered))
	names = make([]string, 0, len(ordered))
	nameByID := make(map[string]string, len(ordered))
	seen := make(map[string]bool, len(ordered))
	for _, candidate := range ordered {
		if candidate.UpstreamID == "" || seen[candidate.UpstreamID] {
			continue
		}
		seen[candidate.UpstreamID] = true
		ids = append(ids, candidate.UpstreamID)
		names = append(names, candidate.Name)
		nameByID[candidate.UpstreamID] = candidate.Name
	}
	first = attempt.Chosen
	if first == "" && len(ids) > 0 {
		first = ids[0]
	}
	firstName = nameByID[first]
	if firstName == "" {
		for _, candidate := range ordered {
			if candidate.UpstreamID == first && candidate.Name != "" {
				firstName = candidate.Name
				break
			}
		}
	}
	return ids, names, first, firstName
}

func replayRelativeOrderChanged(hist, replay []string) bool {
	replayPos := make(map[string]int, len(replay))
	for index, id := range replay {
		if _, exists := replayPos[id]; !exists {
			replayPos[id] = index
		}
	}
	common := make([]string, 0, len(hist))
	seen := make(map[string]bool, len(hist))
	for _, id := range hist {
		if _, ok := replayPos[id]; !ok || seen[id] {
			continue
		}
		seen[id] = true
		common = append(common, id)
	}
	for i := 1; i < len(common); i++ {
		if replayPos[common[i-1]] > replayPos[common[i]] {
			return true
		}
	}
	return false
}

func replayLimitations(draft domain.PolicyInput) []string {
	items := []string{
		"候选排序使用回放时的上游健康、冷却、在途、配额窗口与性能观测快照，非历史请求发生时的状态快照",
		"hour/weekday/time 规则按历史样本 created_at 求值，protocol/stream 与未脱敏顶层 body 字段按历史记录重放",
		"request_body 仅保留脱敏预览（messages/input/system/contents 为占位串、图片与密钥已抹除），且未保存请求头与原始正文，text/header 条件及部分 body 条件为近似回放",
		"会话亲和使用 trace 会话哈希派生的伪会话键分组（不还原原始会话键），不读取当前会话 pin；Percent 百分比抽样桶位可能与历史不同",
		"粘性固定上游取历史 trace.context.active_upstream_id，不读取当前存储的 active_upstream；上游启停、协议与模型能力配置按回放时当前配置生效",
		"比较口径：首选变化指历史首次尝试上游与回放首选不同；顺序变化指历史与回放共同候选（≥2 个）的相对顺序变化；回放无可用候选计入首选变化并单列 no_candidate_count",
	}
	var rule *selection.RuleConfig
	if draft.Config != nil {
		rule = draft.Config.Rule
	}
	if rule != nil {
		hasHeader, hasText := false, false
		for _, entry := range rule.Rules {
			for _, cond := range entry.When {
				switch strings.ToLower(strings.TrimSpace(cond.Source)) {
				case "header":
					hasHeader = true
				case "text":
					hasText = true
				}
			}
		}
		if hasHeader {
			items = append(items, "当前草稿包含 header 条件规则：历史请求头未持久化，回放时请求头为空，相关规则命中结果必然近似")
		}
		if hasText {
			items = append(items, "当前草稿包含 text 条件规则：原始正文文本未持久化，回放时正文检索文本为空，相关规则命中结果必然近似")
		}
	}
	return items
}
