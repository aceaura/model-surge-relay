package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/domain"
)

const policyColumns = `id, name, note, enabled, mode, custom, created_at, updated_at`
const downstreamColumns = "id, name, note, enabled, policy_id, rpm, max_concurrency, created_at, updated_at"

// ActiveUpstream returns the persistent sticky-failover target for one policy
// and protocol. An empty ID means that no successful response has pinned one.
func (s *Store) ActiveUpstream(ctx context.Context, policyID string, protocol domain.Protocol) (string, error) {
	key := policyID + "|" + string(protocol)
	if !s.PGCircuitOpen() {
		qctx, cancel := context.WithTimeout(ctx, pgDataQueryTimeout)
		var upstreamID string
		err := s.pool.QueryRow(qctx, `SELECT upstream_id FROM policy_active_upstreams
			WHERE policy_id = $1 AND protocol = $2`, policyID, protocol).Scan(&upstreamID)
		cancel()
		if err == nil {
			s.NotePGSuccess()
			s.fallbackMu.Lock()
			if s.localPins == nil {
				s.localPins = make(map[string]string)
			}
			s.localPins[key] = upstreamID
			s.fallbackMu.Unlock()
			return upstreamID, nil
		}
		if errors.Is(err, pgx.ErrNoRows) {
			s.NotePGSuccess()
			s.fallbackMu.Lock()
			if s.localPins == nil {
				s.localPins = make(map[string]string)
			}
			s.localPins[key] = ""
			s.fallbackMu.Unlock()
			return "", nil
		}
		s.NotePGFailure(err)
	}

	s.fallbackMu.Lock()
	defer s.fallbackMu.Unlock()
	if s.localPins == nil {
		s.localPins = make(map[string]string)
	}
	return s.localPins[key], nil
}

// PinActiveUpstream unconditionally lets the latest completed successful writer
// win. INSERT ... SELECT confirms that both FK targets still exist; a missing or
// concurrently deleted target is never resurrected as an active-upstream row.
func (s *Store) PinActiveUpstream(ctx context.Context, policyID string, protocol domain.Protocol, upstreamID string) error {
	key := policyID + "|" + string(protocol)
	if !s.PGCircuitOpen() {
		qctx, cancel := context.WithTimeout(ctx, pgDataQueryTimeout)
		result, err := s.pool.Exec(qctx, `INSERT INTO policy_active_upstreams
			(policy_id, protocol, upstream_id, updated_at)
			SELECT p.id, $2, u.id, $4 FROM policies p, upstreams u
			WHERE p.id = $1 AND u.id = $3
			ON CONFLICT (policy_id, protocol) DO UPDATE SET
			upstream_id = EXCLUDED.upstream_id, updated_at = EXCLUDED.updated_at`,
			policyID, protocol, upstreamID, pgTime(time.Now()))
		cancel()
		if err == nil {
			s.NotePGSuccess()
			if result.RowsAffected() == 0 {
				return apperr.New(apperr.NotFound, "policy or upstream not found")
			}
			s.fallbackMu.Lock()
			if s.localPins == nil {
				s.localPins = make(map[string]string)
			}
			s.localPins[key] = upstreamID
			s.fallbackMu.Unlock()
			return nil
		}
		s.NotePGFailure(err)
	}

	s.fallbackMu.Lock()
	defer s.fallbackMu.Unlock()
	if s.localPins == nil {
		s.localPins = make(map[string]string)
	}
	s.localPins[key] = upstreamID
	return nil
}

type policyDB interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// PolicyReferenceError retains the complete conflict list for the admin API.
// Kind is "disable" when refusing to disable a policy referenced by enabled
// downstreams, and "" when refusing to delete a referenced policy.
// Unwrap preserves the shared 409 error contract through apperr.From.
type PolicyReferenceError struct {
	Downstreams []domain.Downstream
	Kind        string
}

func (e *PolicyReferenceError) Error() string {
	names := make([]string, 0, len(e.Downstreams))
	for _, downstream := range e.Downstreams {
		names = append(names, downstream.Name)
	}
	if e.Kind == "disable" {
		return "policy is referenced by enabled downstreams: " + strings.Join(names, ", ")
	}
	return "policy is referenced by downstreams: " + strings.Join(names, ", ")
}

func (e *PolicyReferenceError) Unwrap() error {
	return apperr.New(apperr.Conflict, e.Error())
}

// CreatePolicy atomically persists the policy body, strategy config, ordered
// member edges and an immutable initial revision in one transaction.
func (s *Store) CreatePolicy(ctx context.Context, input domain.PolicyInput) (domain.PolicyDetail, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return domain.PolicyDetail{}, err
	}
	defer tx.Rollback(ctx)
	detail, err := createPolicyTx(ctx, tx, input)
	if err != nil {
		return domain.PolicyDetail{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.PolicyDetail{}, err
	}
	s.invalidateRoutes(ctx)
	return detail, nil
}

func createPolicyTx(ctx context.Context, tx pgx.Tx, input domain.PolicyInput) (domain.PolicyDetail, error) {
	input = input.Normalized()
	if err := domain.ValidatePolicyInput(input); err != nil {
		return domain.PolicyDetail{}, err
	}
	id, err := domain.NewID()
	if err != nil {
		return domain.PolicyDetail{}, err
	}
	now := pgTime(time.Now())
	custom, err := marshalConfig(input.Config)
	if err != nil {
		return domain.PolicyDetail{}, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO policies
		(id, name, note, enabled, mode, custom, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7, $8)`,
		id, input.Name, input.Note, input.Enabled, input.Mode, custom, now, now); err != nil {
		if isUnique(err) {
			return domain.PolicyDetail{}, apperr.Field(apperr.Conflict, "name", "a policy with this name already exists")
		}
		return domain.PolicyDetail{}, err
	}
	if err := lockUpstreamsForPolicyTx(ctx, tx, input.Upstreams); err != nil {
		return domain.PolicyDetail{}, err
	}
	if err := replacePolicyUpstreams(ctx, tx, id, input.Upstreams); err != nil {
		return domain.PolicyDetail{}, err
	}
	summary := policyDiffSummary(nil, input, nil)
	if err := insertPolicyRevision(ctx, tx, id, input, summary); err != nil {
		return domain.PolicyDetail{}, err
	}
	return getPolicyDetail(ctx, tx, id)
}

func (s *Store) GetPolicy(ctx context.Context, id string) (domain.PolicyDetail, error) {
	return getPolicyDetail(ctx, s.pool, id)
}

func getPolicyDetail(ctx context.Context, db policyDB, id string) (domain.PolicyDetail, error) {
	policy, err := scanPolicy(db.QueryRow(ctx, `SELECT `+policyColumns+` FROM policies WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.PolicyDetail{}, apperr.New(apperr.NotFound, "policy not found")
	}
	if err != nil {
		return domain.PolicyDetail{}, err
	}
	bindings, err := listPolicyUpstreams(ctx, db, id)
	if err != nil {
		return domain.PolicyDetail{}, err
	}
	protocols := make([]domain.Protocol, 0, len(bindings))
	for _, b := range bindings {
		protocols = append(protocols, b.Upstream.Protocol)
	}
	policy.Protocol, policy.ProtocolMixed = domain.PolicyProtocol(protocols)
	return domain.PolicyDetail{Policy: policy, Upstreams: bindings}, nil
}

func (s *Store) ListPolicies(ctx context.Context) ([]domain.PolicySummary, error) {
	rows, err := s.pool.Query(ctx, `SELECT p.id, p.name, p.note, p.enabled, p.mode, p.custom,
		p.created_at, p.updated_at,
		(SELECT count(*) FROM policy_upstreams pu WHERE pu.policy_id = p.id) AS upstream_count,
		(SELECT count(*) FROM downstreams d WHERE d.policy_id = p.id) AS downstream_count,
		COALESCE((SELECT CASE WHEN COUNT(DISTINCT u.protocol) = 1 THEN MIN(u.protocol) ELSE '' END
			FROM policy_upstreams pu JOIN upstreams u ON u.id = pu.upstream_id
			WHERE pu.policy_id = p.id), '') AS protocol,
		COALESCE((SELECT COUNT(DISTINCT u.protocol) > 1
			FROM policy_upstreams pu JOIN upstreams u ON u.id = pu.upstream_id
			WHERE pu.policy_id = p.id), FALSE) AS protocol_mixed
		FROM policies p ORDER BY lower(p.name), p.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	policies := make([]domain.PolicySummary, 0)
	for rows.Next() {
		var summary domain.PolicySummary
		var custom []byte
		var proto string
		if err := rows.Scan(&summary.ID, &summary.Name, &summary.Note, &summary.Enabled, &summary.Mode,
			&custom, &summary.CreatedAt, &summary.UpdatedAt, &summary.UpstreamCount, &summary.DownstreamCount,
			&proto, &summary.ProtocolMixed); err != nil {
			return nil, err
		}
		if err := decodePolicy(&summary.Policy, custom); err != nil {
			return nil, err
		}
		summary.Protocol = domain.Protocol(proto)
		policies = append(policies, summary)
	}
	return policies, rows.Err()
}

// UpdatePolicy replaces the complete aggregate in one transaction. Validation,
// disable protection or any missing member leaves both the old body, old member
// order and revision history untouched.
func (s *Store) UpdatePolicy(ctx context.Context, id string, input domain.PolicyInput) (domain.PolicyDetail, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return domain.PolicyDetail{}, err
	}
	defer tx.Rollback(ctx)
	detail, err := updatePolicyTx(ctx, tx, id, input, nil)
	if err != nil {
		return domain.PolicyDetail{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.PolicyDetail{}, err
	}
	s.invalidateRoutes(ctx)
	return detail, nil
}

func updatePolicyTx(ctx context.Context, tx pgx.Tx, id string, input domain.PolicyInput, summaryPrefix []string) (domain.PolicyDetail, error) {
	input = input.Normalized()
	if err := domain.ValidatePolicyInput(input); err != nil {
		return domain.PolicyDetail{}, err
	}
	var lockedID string
	err := tx.QueryRow(ctx, `SELECT id FROM policies WHERE id = $1 FOR UPDATE`, id).Scan(&lockedID)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.PolicyDetail{}, apperr.New(apperr.NotFound, "policy not found")
	}
	if err != nil {
		return domain.PolicyDetail{}, err
	}
	beforeDetail, err := getPolicyDetail(ctx, tx, id)
	if err != nil {
		return domain.PolicyDetail{}, err
	}
	if !input.Enabled {
		references, err := listEnabledPolicyDownstreams(ctx, tx, id)
		if err != nil {
			return domain.PolicyDetail{}, err
		}
		if len(references) > 0 {
			return domain.PolicyDetail{}, &PolicyReferenceError{Kind: "disable", Downstreams: references}
		}
	}
	custom, err := marshalConfig(input.Config)
	if err != nil {
		return domain.PolicyDetail{}, err
	}
	_, err = tx.Exec(ctx, `UPDATE policies SET name = $1, note = $2, enabled = $3,
		mode = $4, custom = $5::jsonb, updated_at = $6 WHERE id = $7`,
		input.Name, input.Note, input.Enabled, input.Mode, custom, pgTime(time.Now()), id)
	if isUnique(err) {
		return domain.PolicyDetail{}, apperr.Field(apperr.Conflict, "name", "a policy with this name already exists")
	}
	if err != nil {
		return domain.PolicyDetail{}, err
	}
	if err := lockUpstreamsForPolicyTx(ctx, tx, input.Upstreams); err != nil {
		return domain.PolicyDetail{}, err
	}
	if err := replacePolicyUpstreams(ctx, tx, id, input.Upstreams); err != nil {
		return domain.PolicyDetail{}, err
	}
	detail, err := getPolicyDetail(ctx, tx, id)
	if err != nil {
		return domain.PolicyDetail{}, err
	}
	beforeInput := policyDetailInput(beforeDetail).Normalized()
	upstreamNames, err := policyUpstreamNames(ctx, tx)
	if err != nil {
		return domain.PolicyDetail{}, err
	}
	diff := policyDiffSummary(&beforeInput, input, upstreamNames)
	if len(diff) == 0 {
		diff = []string{"保存分组（配置无差异）"}
	}
	summary := make([]string, 0, len(summaryPrefix)+len(diff))
	summary = append(summary, summaryPrefix...)
	summary = append(summary, diff...)
	if err := insertPolicyRevision(ctx, tx, id, input, summary); err != nil {
		return domain.PolicyDetail{}, err
	}
	return detail, nil
}

func listEnabledPolicyDownstreams(ctx context.Context, db policyDB, policyID string) ([]domain.Downstream, error) {
	rows, err := db.Query(ctx, `SELECT `+downstreamColumns+`
		FROM downstreams WHERE policy_id = $1 AND enabled = true ORDER BY lower(name), id`, policyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	references := make([]domain.Downstream, 0)
	for rows.Next() {
		downstream, err := scanDownstream(rows)
		if err != nil {
			return nil, err
		}
		references = append(references, downstream)
	}
	return references, rows.Err()
}

func policyUpstreamNames(ctx context.Context, tx pgx.Tx) (map[string]string, error) {
	rows, err := tx.Query(ctx, `SELECT id, name FROM upstreams`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := make(map[string]string)
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		names[id] = name
	}
	return names, rows.Err()
}

func (s *Store) DeletePolicy(ctx context.Context, id string) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM policies WHERE id = $1 FOR UPDATE)`, id).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return apperr.New(apperr.NotFound, "policy not found")
	}
	rows, err := tx.Query(ctx, `SELECT `+downstreamColumns+`
		FROM downstreams WHERE policy_id = $1 ORDER BY lower(name), id`, id)
	if err != nil {
		return err
	}
	references := make([]domain.Downstream, 0)
	for rows.Next() {
		downstream, err := scanDownstream(rows)
		if err != nil {
			rows.Close()
			return err
		}
		references = append(references, downstream)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if len(references) > 0 {
		return &PolicyReferenceError{Kind: "", Downstreams: references}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM policies WHERE id = $1`, id); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	s.invalidateRoutes(ctx)
	return nil
}

func replacePolicyUpstreams(ctx context.Context, tx pgx.Tx, policyID string, inputs []domain.PolicyUpstreamBindingInput) error {
	for index, input := range inputs {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM upstreams WHERE id = $1)`, input.UpstreamID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return apperr.Field(apperr.InvalidRequest, fmt.Sprintf("upstreams[%d].upstream_id", index), "upstream does not exist")
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM policy_upstreams WHERE policy_id = $1`, policyID); err != nil {
		return err
	}
	for position, input := range inputs {
		if _, err := tx.Exec(ctx, `INSERT INTO policy_upstreams (policy_id, upstream_id, enabled, weight, position)
			VALUES ($1, $2, $3, $4, $5)`, policyID, input.UpstreamID, input.Enabled, input.Weight, position); err != nil {
			if isForeignKey(err) {
				return apperr.Field(apperr.InvalidRequest, fmt.Sprintf("upstreams[%d].upstream_id", position), "upstream does not exist")
			}
			return err
		}
	}
	return nil
}

func listPolicyUpstreams(ctx context.Context, db policyDB, policyID string) ([]domain.PolicyUpstreamBinding, error) {
	rows, err := db.Query(ctx, `SELECT pu.enabled, pu.weight, pu.position, u.id, u.name, u.protocol,
		u.base_url, u.api_key, u.native_model, u.logo, u.routing, u.headers_json, u.defaults, u.overrides,
		u.efforts, u.effort_format, u.effort_in, u.effort_off, u.effort_budgets, u.effort_enabled,
		u.capabilities, u.strip, u.enabled, u.created_at, u.updated_at
		FROM policy_upstreams pu JOIN upstreams u ON u.id = pu.upstream_id
		WHERE pu.policy_id = $1 ORDER BY pu.position, lower(u.name), u.id`, policyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	bindings := make([]domain.PolicyUpstreamBinding, 0)
	for rows.Next() {
		var binding domain.PolicyUpstreamBinding
		var protocol string
		var headers, defaults, overrides, efforts, effortBudgets, capabilities, strip, logo, routing []byte
		upstream := &binding.Upstream
		if err := rows.Scan(&binding.Enabled, &binding.Weight, &binding.Position, &upstream.ID, &upstream.Name,
			&protocol, &upstream.BaseURL, &upstream.APIKey, &upstream.NativeModel, &logo, &routing, &headers,
			&defaults, &overrides, &efforts, &upstream.EffortFormat, &upstream.EffortIn, &upstream.EffortOff,
			&effortBudgets, &upstream.EffortEnabled, &capabilities, &strip, &upstream.Enabled, &upstream.CreatedAt, &upstream.UpdatedAt); err != nil {
			return nil, err
		}
		binding.UpstreamID = upstream.ID
		upstream.Protocol = domain.Protocol(protocol)
		if err := decodeUpstreamJSON(upstream, logo, routing, headers, defaults, overrides, efforts, effortBudgets, capabilities, strip); err != nil {
			return nil, err
		}
		upstream.CreatedAt = upstream.CreatedAt.UTC()
		upstream.UpdatedAt = upstream.UpdatedAt.UTC()
		bindings = append(bindings, binding)
	}
	return bindings, rows.Err()
}

func scanPolicy(row scanner) (domain.Policy, error) {
	var policy domain.Policy
	var custom []byte
	if err := row.Scan(&policy.ID, &policy.Name, &policy.Note, &policy.Enabled, &policy.Mode,
		&custom, &policy.CreatedAt, &policy.UpdatedAt); err != nil {
		return domain.Policy{}, err
	}
	if err := decodePolicy(&policy, custom); err != nil {
		return domain.Policy{}, err
	}
	return policy, nil
}

func decodePolicy(policy *domain.Policy, custom []byte) error {
	policy.Config = nil
	if len(custom) > 0 {
		var value domain.StrategyConfig
		if err := json.Unmarshal(custom, &value); err != nil {
			return errors.New("decode policy strategy config")
		}
		value.RetryOn = append([]domain.RetryCondition{}, value.RetryOn...)
		policy.Config = &value
	}
	policy.CreatedAt = policy.CreatedAt.UTC()
	policy.UpdatedAt = policy.UpdatedAt.UTC()
	return nil
}

func marshalConfig(config *domain.StrategyConfig) (any, error) {
	if config == nil {
		return nil, nil
	}
	raw, err := json.Marshal(config)
	if err != nil {
		return nil, err
	}
	return string(raw), nil
}

// Downstream CRUD. Every public model has exactly one Policy foreign key.
func (s *Store) CreateDownstream(ctx context.Context, name, note string, enabled bool, policyID string) (domain.Downstream, error) {
	return s.CreateDownstreamWithLimits(ctx, domain.DownstreamInput{
		Name: name, Note: note, Enabled: enabled, PolicyID: policyID,
	})
}

func (s *Store) CreateDownstreamWithLimits(ctx context.Context, input domain.DownstreamInput) (domain.Downstream, error) {
	name := strings.TrimSpace(input.Name)
	policyID := strings.TrimSpace(input.PolicyID)
	if err := validateDownstreamName(name); err != nil {
		return domain.Downstream{}, err
	}
	if policyID == "" {
		return domain.Downstream{}, apperr.Field(apperr.InvalidRequest, "policy_id", "policy_id is required")
	}
	if err := domain.ValidateDownstreamLimits(input.RPM, input.MaxConcurrency); err != nil {
		return domain.Downstream{}, err
	}
	id, err := domain.NewID()
	if err != nil {
		return domain.Downstream{}, err
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return domain.Downstream{}, err
	}
	defer tx.Rollback(ctx)
	if err := validateDownstreamPolicy(ctx, tx, policyID, input.Enabled); err != nil {
		return domain.Downstream{}, err
	}
	now := pgTime(time.Now())
	downstream, err := scanDownstream(tx.QueryRow(ctx, `INSERT INTO downstreams
		(id, name, note, enabled, policy_id, rpm, max_concurrency, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING `+downstreamColumns, id, name, input.Note, input.Enabled, policyID, input.RPM, input.MaxConcurrency, now, now))
	if isUnique(err) {
		return domain.Downstream{}, apperr.Field(apperr.Conflict, "name", "a downstream with this name already exists")
	}
	if isForeignKey(err) {
		return domain.Downstream{}, apperr.Field(apperr.InvalidRequest, "policy_id", "policy does not exist")
	}
	if err != nil {
		return domain.Downstream{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Downstream{}, err
	}
	s.invalidateRoutes(ctx)
	return downstream, nil
}

func validateDownstreamPolicy(ctx context.Context, tx pgx.Tx, policyID string, enabled bool) error {
	var policyEnabled bool
	err := tx.QueryRow(ctx, `SELECT enabled FROM policies WHERE id = $1 FOR SHARE`, policyID).Scan(&policyEnabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return apperr.Field(apperr.InvalidRequest, "policy_id", "policy does not exist")
	}
	if err != nil {
		return err
	}
	if enabled && !policyEnabled {
		return apperr.Field(apperr.Conflict, "policy_id", "cannot enable a downstream bound to a disabled policy")
	}
	return nil
}

func (s *Store) ListDownstreams(ctx context.Context) ([]domain.Downstream, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+downstreamColumns+`
		FROM downstreams ORDER BY lower(name), id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	downstreams := make([]domain.Downstream, 0)
	for rows.Next() {
		downstream, err := scanDownstream(rows)
		if err != nil {
			return nil, err
		}
		downstreams = append(downstreams, downstream)
	}
	return downstreams, rows.Err()
}

func (s *Store) GetDownstream(ctx context.Context, id string) (domain.Downstream, error) {
	downstream, err := scanDownstream(s.pool.QueryRow(ctx, `SELECT `+downstreamColumns+` FROM downstreams WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Downstream{}, apperr.New(apperr.NotFound, "downstream not found")
	}
	return downstream, err
}

func (s *Store) UpdateDownstream(ctx context.Context, id, name, note string, enabled bool, policyID string) (domain.Downstream, error) {
	name = strings.TrimSpace(name)
	policyID = strings.TrimSpace(policyID)
	if err := validateDownstreamName(name); err != nil {
		return domain.Downstream{}, err
	}
	if policyID == "" {
		return domain.Downstream{}, apperr.Field(apperr.InvalidRequest, "policy_id", "policy_id is required")
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return domain.Downstream{}, err
	}
	defer tx.Rollback(ctx)
	if err := validateDownstreamPolicy(ctx, tx, policyID, enabled); err != nil {
		return domain.Downstream{}, err
	}
	now := pgTime(time.Now())
	downstream, err := scanDownstream(tx.QueryRow(ctx, `UPDATE downstreams SET name = $1, note = $2,
		enabled = $3, policy_id = $4, updated_at = $5 WHERE id = $6
		RETURNING `+downstreamColumns, name, note, enabled, policyID, now, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Downstream{}, apperr.New(apperr.NotFound, "downstream not found")
	}
	if isUnique(err) {
		return domain.Downstream{}, apperr.Field(apperr.Conflict, "name", "a downstream with this name already exists")
	}
	if isForeignKey(err) {
		return domain.Downstream{}, apperr.Field(apperr.InvalidRequest, "policy_id", "policy does not exist")
	}
	if err != nil {
		return domain.Downstream{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Downstream{}, err
	}
	s.invalidateRoutes(ctx)
	return downstream, nil
}

func (s *Store) UpdateDownstreamWithLimits(ctx context.Context, id string, input domain.DownstreamInput) (domain.Downstream, error) {
	name := strings.TrimSpace(input.Name)
	policyID := strings.TrimSpace(input.PolicyID)
	if err := validateDownstreamName(name); err != nil {
		return domain.Downstream{}, err
	}
	if policyID == "" {
		return domain.Downstream{}, apperr.Field(apperr.InvalidRequest, "policy_id", "policy_id is required")
	}
	if err := domain.ValidateDownstreamLimits(input.RPM, input.MaxConcurrency); err != nil {
		return domain.Downstream{}, err
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return domain.Downstream{}, err
	}
	defer tx.Rollback(ctx)
	if err := validateDownstreamPolicy(ctx, tx, policyID, input.Enabled); err != nil {
		return domain.Downstream{}, err
	}
	now := pgTime(time.Now())
	downstream, err := scanDownstream(tx.QueryRow(ctx, `UPDATE downstreams SET name = $1, note = $2,
		enabled = $3, policy_id = $4, rpm = $5, max_concurrency = $6, updated_at = $7 WHERE id = $8
		RETURNING `+downstreamColumns, name, input.Note, input.Enabled, policyID, input.RPM, input.MaxConcurrency, now, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Downstream{}, apperr.New(apperr.NotFound, "downstream not found")
	}
	if isUnique(err) {
		return domain.Downstream{}, apperr.Field(apperr.Conflict, "name", "a downstream with this name already exists")
	}
	if isForeignKey(err) {
		return domain.Downstream{}, apperr.Field(apperr.InvalidRequest, "policy_id", "policy does not exist")
	}
	if err != nil {
		return domain.Downstream{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Downstream{}, err
	}
	s.invalidateRoutes(ctx)
	return downstream, nil
}

func (s *Store) DeleteDownstream(ctx context.Context, id string) error {
	result, err := s.pool.Exec(ctx, `DELETE FROM downstreams WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return apperr.New(apperr.NotFound, "downstream not found")
	}
	s.invalidateRoutes(ctx)
	return nil
}

func scanDownstream(row scanner) (domain.Downstream, error) {
	var downstream domain.Downstream
	if err := row.Scan(&downstream.ID, &downstream.Name, &downstream.Note, &downstream.Enabled,
		&downstream.PolicyID, &downstream.RPM, &downstream.MaxConcurrency, &downstream.CreatedAt, &downstream.UpdatedAt); err != nil {
		return domain.Downstream{}, err
	}
	downstream.CreatedAt = downstream.CreatedAt.UTC()
	downstream.UpdatedAt = downstream.UpdatedAt.UTC()
	return downstream, nil
}

// UpstreamPolicies returns all policy locations without duplicating runtime or
// usage. Disabled edges remain visible for administration and troubleshooting.
func (s *Store) UpstreamPolicies(ctx context.Context) (map[string][]domain.Policy, error) {
	upstreams, err := s.ListUpstreams(ctx)
	if err != nil {
		return nil, err
	}
	locations := make(map[string][]domain.Policy, len(upstreams))
	for _, upstream := range upstreams {
		locations[upstream.ID] = make([]domain.Policy, 0)
	}
	rows, err := s.pool.Query(ctx, `SELECT pu.upstream_id, p.id, p.name, p.note, p.enabled,
		p.mode, p.custom, p.created_at, p.updated_at
		FROM policy_upstreams pu JOIN policies p ON p.id = pu.policy_id
		ORDER BY lower(p.name), p.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var upstreamID string
		var policy domain.Policy
		var custom []byte
		if err := rows.Scan(&upstreamID, &policy.ID, &policy.Name, &policy.Note, &policy.Enabled,
			&policy.Mode, &custom, &policy.CreatedAt, &policy.UpdatedAt); err != nil {
			return nil, err
		}
		if err := decodePolicy(&policy, custom); err != nil {
			return nil, err
		}
		locations[upstreamID] = append(locations[upstreamID], policy)
	}
	return locations, rows.Err()
}
