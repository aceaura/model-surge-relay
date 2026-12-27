package store

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/domain"
)

type upstreamLockRow struct {
	id       string
	name     string
	protocol domain.Protocol
}

// lockUpstreamsForPolicyTx locks member upstream rows in ascending ID order and
// rejects mixed-protocol member sets. Callers must hold the target policies row
// lock first so policy writes and upstream protocol edits share a P-then-U order.
func lockUpstreamsForPolicyTx(ctx context.Context, tx pgx.Tx, inputs []domain.PolicyUpstreamBindingInput) error {
	if len(inputs) == 0 {
		return nil
	}
	idSet := make(map[string]bool, len(inputs))
	ids := make([]string, 0, len(inputs))
	for _, in := range inputs {
		id := strings.TrimSpace(in.UpstreamID)
		if id != "" && !idSet[id] {
			idSet[id] = true
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	rows, err := tx.Query(ctx, `SELECT id, name, protocol FROM upstreams WHERE id = ANY($1) ORDER BY id FOR UPDATE`, ids)
	if err != nil {
		return err
	}
	locked := make(map[string]upstreamLockRow, len(ids))
	for rows.Next() {
		var row upstreamLockRow
		if err := rows.Scan(&row.id, &row.name, &row.protocol); err != nil {
			rows.Close()
			return err
		}
		locked[row.id] = row
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	protocols := make([]domain.Protocol, 0, len(inputs))
	for index, in := range inputs {
		row, ok := locked[strings.TrimSpace(in.UpstreamID)]
		if !ok {
			return apperr.Field(apperr.InvalidRequest, fmt.Sprintf("upstreams[%d].upstream_id", index), "upstream does not exist")
		}
		protocols = append(protocols, row.protocol)
	}
	proto, mixed := domain.PolicyProtocol(protocols)
	if mixed || (len(protocols) > 0 && proto == "") {
		distinctProtocols := make([]string, 0)
		seenProto := make(map[domain.Protocol]bool)
		names := make([]string, 0, len(inputs))
		for _, in := range inputs {
			row := locked[strings.TrimSpace(in.UpstreamID)]
			names = append(names, row.name)
			if !seenProto[row.protocol] {
				seenProto[row.protocol] = true
				distinctProtocols = append(distinctProtocols, string(row.protocol))
			}
		}
		sort.Strings(distinctProtocols)
		sort.Strings(names)
		return apperr.Field(apperr.InvalidRequest, "upstreams",
			fmt.Sprintf("policy upstreams must share one protocol (got %s); involved upstreams: %s",
				strings.Join(distinctProtocols, ", "), strings.Join(names, ", ")))
	}
	return nil
}

// lockReferencingPoliciesTx locks referencing policy rows in ascending ID order.
func lockReferencingPoliciesTx(ctx context.Context, tx pgx.Tx, upstreamID string) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT p.id FROM policies p
		JOIN policy_upstreams pu ON pu.policy_id = p.id
		WHERE pu.upstream_id = $1 ORDER BY p.id FOR UPDATE OF p`, upstreamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// assertUpstreamProtocolKeepsPoliciesSingle ensures changing one upstream's
// protocol cannot turn any referencing policy into a mixed-protocol policy.
type MixedProtocolPolicy struct {
	ID        string
	Name      string
	Protocols []string
}

// ListMixedProtocolPolicies returns legacy policies whose member upstreams do
// not all share one protocol. Used by startup diagnostics only; never mutates.
func (s *Store) ListMixedProtocolPolicies(ctx context.Context) ([]MixedProtocolPolicy, error) {
	rows, err := s.pool.Query(ctx, `SELECT p.id, p.name,
		ARRAY(SELECT DISTINCT u.protocol FROM policy_upstreams pu
			JOIN upstreams u ON u.id = pu.upstream_id
			WHERE pu.policy_id = p.id ORDER BY 1) AS protocols
		FROM policies p
		WHERE (SELECT COUNT(DISTINCT u.protocol) FROM policy_upstreams pu
			JOIN upstreams u ON u.id = pu.upstream_id WHERE pu.policy_id = p.id) > 1
		ORDER BY p.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]MixedProtocolPolicy, 0)
	for rows.Next() {
		var item MixedProtocolPolicy
		if err := rows.Scan(&item.ID, &item.Name, &item.Protocols); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func assertUpstreamProtocolKeepsPoliciesSingle(ctx context.Context, tx pgx.Tx, upstreamID string, next domain.Protocol) error {
	rows, err := tx.Query(ctx, `SELECT p.id, p.name FROM policies p
		JOIN policy_upstreams pu ON pu.policy_id = p.id
		WHERE pu.upstream_id = $1 GROUP BY p.id, p.name ORDER BY p.id`, upstreamID)
	if err != nil {
		return err
	}
	type policyRef struct{ id, name string }
	policies := make([]policyRef, 0)
	for rows.Next() {
		var ref policyRef
		if err := rows.Scan(&ref.id, &ref.name); err != nil {
			rows.Close()
			return err
		}
		policies = append(policies, ref)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	conflicts := make([]string, 0)
	for _, ref := range policies {
		memberRows, err := tx.Query(ctx, `SELECT u.protocol FROM policy_upstreams pu
			JOIN upstreams u ON u.id = pu.upstream_id
			WHERE pu.policy_id = $1 AND pu.upstream_id <> $2`, ref.id, upstreamID)
		if err != nil {
			return err
		}
		otherProtos := make([]domain.Protocol, 0)
		for memberRows.Next() {
			var p domain.Protocol
			if err := memberRows.Scan(&p); err != nil {
				memberRows.Close()
				return err
			}
			otherProtos = append(otherProtos, p)
		}
		memberRows.Close()
		if err := memberRows.Err(); err != nil {
			return err
		}
		for _, p := range otherProtos {
			if p != next {
				conflicts = append(conflicts, ref.name)
				break
			}
		}
	}
	if len(conflicts) > 0 {
		sort.Strings(conflicts)
		return apperr.Field(apperr.InvalidRequest, "protocol",
			fmt.Sprintf("upstream protocol change would mix protocols in policies: %s", strings.Join(conflicts, ", ")))
	}
	return nil
}
