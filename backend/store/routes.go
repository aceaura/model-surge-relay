package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/cache"
	"github.com/aceaura/model-surge-relay/backend/domain"
)

// RoutesCacheKey is deliberately disjoint from every legacy route snapshot.
// Store never reads old versioned keys, so previous JSON cannot be decoded as
// the current route snapshot contract (including upstream capabilities).
const RoutesCacheKey = "msr:v8:routes"

// routeCacheLockKey coordinates every v6 cache SET and DEL across processes.
const routeCacheLockKey int64 = 0x4d53525f56365254

// Private cached route DTOs retain credentials inside the trusted PG/Redis
// boundary. Public admin DTOs always use domain.UpstreamRead.
type routeDownstream struct {
	Downstream domain.Downstream `json:"downstream"`
	Policy     routePolicy       `json:"policy"`
}

type routePolicy struct {
	Policy    domain.Policy   `json:"policy"`
	Upstreams []routeUpstream `json:"upstreams"`
}

type routeUpstream struct {
	Upstream routeUpstreamConfig `json:"upstream"`
	Enabled  bool                `json:"enabled"`
	Weight   int                 `json:"weight"`
	Position int                 `json:"position"`
}

type routeUpstreamConfig struct {
	ID            string                 `json:"id"`
	Name          string                 `json:"name"`
	Protocol      domain.Protocol        `json:"protocol"`
	BaseURL       string                 `json:"base_url"`
	APIKey        string                 `json:"api_key"`
	NativeModel   string                 `json:"native_model"`
	Logo          domain.Logo            `json:"logo"`
	Routing       domain.UpstreamRouting `json:"routing"`
	Headers       map[string]string      `json:"headers"`
	Defaults      map[string]any         `json:"defaults"`
	Overrides     map[string]any         `json:"overrides"`
	Efforts       []domain.EffortEntry   `json:"efforts"`
	EffortFormat  string                 `json:"effort_format"`
	EffortIn      string                 `json:"effort_in"`
	EffortOff     string                 `json:"effort_off"`
	EffortBudgets map[string]int         `json:"effort_budgets"`
	EffortEnabled bool                   `json:"effort_enabled"`
	Capabilities  domain.Capabilities    `json:"capabilities"`
	Strip         []string               `json:"strip"`
	Enabled       bool                   `json:"enabled"`
	CreatedAt     time.Time              `json:"created_at"`
	UpdatedAt     time.Time              `json:"updated_at"`
}

func newRouteUpstreamConfig(upstream domain.Upstream) routeUpstreamConfig {
	return routeUpstreamConfig{ID: upstream.ID, Name: upstream.Name, Protocol: upstream.Protocol,
		BaseURL: upstream.BaseURL, APIKey: upstream.APIKey, NativeModel: upstream.NativeModel, Logo: upstream.Logo.Normalized(),
		Routing: cloneRouteRouting(upstream.Routing), Headers: nonNilHeaders(upstream.Headers), Defaults: nonNilObject(upstream.Defaults),
		Overrides: nonNilObject(upstream.Overrides), Efforts: nonNilEfforts(upstream.Efforts),
		EffortFormat: upstream.EffortFormat, EffortIn: upstream.EffortIn, EffortOff: upstream.EffortOff,
		EffortBudgets: nonNilEffortBudgets(upstream.EffortBudgets), EffortEnabled: upstream.EffortEnabled,
		Capabilities: domain.CloneCapabilities(upstream.Capabilities),
		Strip:        nonNilStrip(upstream.Strip), Enabled: upstream.Enabled,
		CreatedAt: upstream.CreatedAt, UpdatedAt: upstream.UpdatedAt}
}

func (config routeUpstreamConfig) upstream() domain.Upstream {
	return domain.Upstream{ID: config.ID, Name: config.Name, Protocol: config.Protocol,
		BaseURL: config.BaseURL, APIKey: config.APIKey, NativeModel: config.NativeModel, Logo: config.Logo.Normalized(),
		Routing: cloneRouteRouting(config.Routing), Headers: nonNilHeaders(config.Headers), Defaults: nonNilObject(config.Defaults),
		Overrides: nonNilObject(config.Overrides), Efforts: nonNilEfforts(config.Efforts),
		EffortFormat: config.EffortFormat, EffortIn: config.EffortIn, EffortOff: config.EffortOff,
		EffortBudgets: nonNilEffortBudgets(config.EffortBudgets), EffortEnabled: config.EffortEnabled,
		Capabilities: domain.CloneCapabilities(config.Capabilities),
		Strip:        nonNilStrip(config.Strip), Enabled: config.Enabled,
		CreatedAt: config.CreatedAt, UpdatedAt: config.UpdatedAt}
}

func cloneRouteRouting(routing domain.UpstreamRouting) domain.UpstreamRouting {
	cloned, err := domain.NormalizeUpstreamRouting(routing)
	if err != nil {
		return domain.UpstreamRouting{}
	}
	return cloned
}

// routeCacheLock holds a session-level advisory lock before taking the
// RepeatableRead snapshot. Taking the snapshot only after lock acquisition
// prevents a waiter from loading a pre-invalidation snapshot after a DEL.
func (s *Store) routeCacheLock(ctx context.Context, callback func(pgx.Tx) error) (err error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire route cache lock connection: %w", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, routeCacheLockKey); err != nil {
		return fmt.Errorf("acquire route cache lock: %w", err)
	}
	defer func() {
		// Never block indefinitely on cleanup in a PG packet-blackhole outage.
		uctx, ucancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer ucancel()
		var unlocked bool
		unlockErr := conn.QueryRow(uctx, `SELECT pg_advisory_unlock($1)`, routeCacheLockKey).Scan(&unlocked)
		if unlockErr == nil && !unlocked {
			unlockErr = errors.New("route cache advisory lock was not held")
		}
		if unlockErr != nil {
			err = errors.Join(err, fmt.Errorf("release route cache lock: %w", unlockErr))
		}
	}()

	tx, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return fmt.Errorf("begin route cache transaction: %w", err)
	}
	defer func() {
		rctx, rcancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer rcancel()
		_ = tx.Rollback(rctx)
	}()
	if err := callback(tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit route cache transaction: %w", err)
	}
	return nil
}

func (s *Store) cachedRoutes(ctx context.Context) ([]routeDownstream, error) {
	var routeTx pgx.Tx
	return cache.ReadThroughLocked(ctx, s.cache, RoutesCacheKey, func(locked func() error) error {
		return s.routeCacheLock(ctx, func(tx pgx.Tx) error {
			routeTx = tx
			defer func() { routeTx = nil }()
			return locked()
		})
	}, func() ([]routeDownstream, error) {
		if routeTx != nil {
			return s.loadRoutes(ctx, routeTx)
		}
		// Direct fallback path (Redis degraded, cache lock intentionally skipped):
		// load authoritative routes in its own bounded read-only transaction.
		tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
		if err != nil {
			return nil, err
		}
		defer func() { _ = tx.Rollback(context.Background()) }()
		loaded, err := s.loadRoutes(ctx, tx)
		if err != nil {
			return nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, err
		}
		return loaded, nil
	})
}

func (s *Store) loadRoutes(ctx context.Context, tx pgx.Tx) ([]routeDownstream, error) {
	downstreamRows, err := tx.Query(ctx, `SELECT `+downstreamColumns+`
		FROM downstreams ORDER BY lower(name), id`)
	if err != nil {
		return nil, err
	}
	downstreams := make([]domain.Downstream, 0)
	for downstreamRows.Next() {
		downstream, err := scanDownstream(downstreamRows)
		if err != nil {
			downstreamRows.Close()
			return nil, err
		}
		downstreams = append(downstreams, downstream)
	}
	if err := downstreamRows.Err(); err != nil {
		downstreamRows.Close()
		return nil, err
	}
	downstreamRows.Close()

	policyRows, err := tx.Query(ctx, `SELECT `+policyColumns+` FROM policies ORDER BY lower(name), id`)
	if err != nil {
		return nil, err
	}
	policies := make(map[string]domain.Policy)
	for policyRows.Next() {
		policy, err := scanPolicy(policyRows)
		if err != nil {
			policyRows.Close()
			return nil, err
		}
		policies[policy.ID] = clonePolicy(policy)
	}
	if err := policyRows.Err(); err != nil {
		policyRows.Close()
		return nil, err
	}
	policyRows.Close()

	policyUpstreams := make(map[string][]routeUpstream)
	rows, err := tx.Query(ctx, `SELECT pu.policy_id, pu.enabled, pu.weight, pu.position, u.id, u.name,
		u.protocol, u.base_url, u.api_key, u.native_model, u.logo, u.routing, u.headers_json, u.defaults,
		u.overrides, u.efforts, u.effort_format, u.effort_in, u.effort_off, u.effort_budgets, u.effort_enabled,
		u.capabilities, u.strip, u.enabled, u.created_at, u.updated_at
		FROM policy_upstreams pu JOIN upstreams u ON u.id = pu.upstream_id
		ORDER BY pu.policy_id, pu.position, lower(u.name), u.id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var policyID string
		var edge routeUpstream
		var upstream domain.Upstream
		var protocol string
		var headers, defaults, overrides, efforts, effortBudgets, capabilities, strip, logo, routing []byte
		if err := rows.Scan(&policyID, &edge.Enabled, &edge.Weight, &edge.Position, &upstream.ID, &upstream.Name,
			&protocol, &upstream.BaseURL, &upstream.APIKey, &upstream.NativeModel, &logo, &routing, &headers,
			&defaults, &overrides, &efforts, &upstream.EffortFormat, &upstream.EffortIn, &upstream.EffortOff,
			&effortBudgets, &upstream.EffortEnabled, &capabilities, &strip, &upstream.Enabled, &upstream.CreatedAt, &upstream.UpdatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		upstream.Protocol = domain.Protocol(protocol)
		if err := decodeUpstreamJSON(&upstream, logo, routing, headers, defaults, overrides, efforts, effortBudgets, capabilities, strip); err != nil {
			rows.Close()
			return nil, err
		}
		upstream.CreatedAt = upstream.CreatedAt.UTC()
		upstream.UpdatedAt = upstream.UpdatedAt.UTC()
		edge.Upstream = newRouteUpstreamConfig(upstream)
		policyUpstreams[policyID] = append(policyUpstreams[policyID], edge)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	routes := make([]routeDownstream, 0, len(downstreams))
	for _, downstream := range downstreams {
		route := routeDownstream{Downstream: downstream, Policy: routePolicy{
			Policy: clonePolicy(policies[downstream.PolicyID]), Upstreams: append([]routeUpstream{}, policyUpstreams[downstream.PolicyID]...),
		}}
		routes = append(routes, route)
	}
	return routes, nil
}

// readRoutes serves authoritative cached/PostgreSQL routes while PostgreSQL is
// healthy and falls back to the last successful in-memory snapshot only when the
// authoritative read fails. localRoutes survives invalidateRoutes.
func (s *Store) readRoutes(ctx context.Context) ([]domain.Route, error) {
	if s.PGCircuitOpen() {
		s.fallbackMu.Lock()
		if s.localRoutes != nil {
			out := cloneDomainRoutes(s.localRoutes)
			s.fallbackMu.Unlock()
			return out, nil
		}
		s.fallbackMu.Unlock()
	}
	qctx, cancel := context.WithTimeout(ctx, pgDataQueryTimeout)
	routes, err := s.cachedRoutes(qctx)
	cancel()
	if err != nil {
		s.NotePGFailure(err)
		s.fallbackMu.Lock()
		defer s.fallbackMu.Unlock()
		if s.localRoutes != nil {
			return cloneDomainRoutes(s.localRoutes), nil
		}
		return nil, err
	}
	out := make([]domain.Route, 0, len(routes))
	for _, route := range routes {
		out = append(out, publicRoute(route))
	}
	s.fallbackMu.Lock()
	s.localRoutes = cloneDomainRoutes(out)
	s.fallbackMu.Unlock()
	return out, nil
}

// Route resolves one public downstream model only through its unique Policy.
func (s *Store) Route(ctx context.Context, downstreamName string) (domain.Route, error) {
	routes, err := s.readRoutes(ctx)
	if err != nil {
		return domain.Route{}, err
	}
	for _, route := range routes {
		if route.Downstream.Name == downstreamName {
			return route, nil
		}
	}
	return domain.Route{}, apperr.New(apperr.NotFound, "downstream model not found")
}

// Routes returns all snapshots for model discovery and administration dry-runs.
func (s *Store) Routes(ctx context.Context) ([]domain.Route, error) {
	return s.readRoutes(ctx)
}

// RouteByID resolves an administrative dry-run without trusting a public name.
func (s *Store) RouteByID(ctx context.Context, downstreamID string) (domain.Route, error) {
	routes, err := s.readRoutes(ctx)
	if err != nil {
		return domain.Route{}, err
	}
	for _, route := range routes {
		if route.Downstream.ID == downstreamID {
			return route, nil
		}
	}
	return domain.Route{}, apperr.New(apperr.NotFound, "downstream not found")
}

func publicRoute(route routeDownstream) domain.Route {
	upstreams := make([]domain.RouteUpstream, 0, len(route.Policy.Upstreams))
	for _, upstream := range route.Policy.Upstreams {
		upstreams = append(upstreams, domain.RouteUpstream{
			Upstream: upstream.Upstream.upstream(), Enabled: upstream.Enabled, Weight: upstream.Weight, Position: upstream.Position,
		})
	}
	return domain.Route{Downstream: route.Downstream, Policy: domain.RoutePolicy{
		Policy: clonePolicy(route.Policy.Policy), Upstreams: upstreams,
	}}
}

func clonePolicy(policy domain.Policy) domain.Policy {
	policy.Config = domain.CloneStrategyConfig(policy.Config)
	return policy
}

// cloneDomainRoutes deep-copies routes without JSON round-tripping so json.Number
// values and nil/empty slice distinctions are preserved exactly.
func cloneDomainRoutes(routes []domain.Route) []domain.Route {
	if routes == nil {
		return nil
	}
	out := make([]domain.Route, len(routes))
	for index, route := range routes {
		out[index] = cloneDomainRoute(route)
	}
	return out
}

func cloneDomainRoute(route domain.Route) domain.Route {
	cloned := route
	cloned.Policy.Policy = clonePolicy(route.Policy.Policy)
	edges := make([]domain.RouteUpstream, len(route.Policy.Upstreams))
	for index, edge := range route.Policy.Upstreams {
		clonedEdge := edge
		upstream := edge.Upstream
		upstream.Routing.Compliance = slices.Clone(upstream.Routing.Compliance)
		upstream.Routing.Capabilities = slices.Clone(upstream.Routing.Capabilities)
		upstream.Routing.Tags = cloneStringMapExact(upstream.Routing.Tags)
		upstream.Headers = cloneStringMapExact(upstream.Headers)
		upstream.Defaults = cloneAnyMapExact(upstream.Defaults)
		upstream.Overrides = cloneAnyMapExact(upstream.Overrides)
		upstream.Efforts = slices.Clone(upstream.Efforts)
		upstream.EffortBudgets = cloneIntMapExact(upstream.EffortBudgets)
		upstream.Capabilities = domain.CloneCapabilities(upstream.Capabilities)
		upstream.Strip = slices.Clone(upstream.Strip)
		clonedEdge.Upstream = upstream
		edges[index] = clonedEdge
	}
	cloned.Policy.Upstreams = edges
	return cloned
}

func cloneStringMapExact(values map[string]string) map[string]string {
	if values == nil {
		return nil
	}
	out := make(map[string]string, len(values))
	for key, value := range values {
		out[key] = value
	}
	return out
}

func cloneIntMapExact(values map[string]int) map[string]int {
	if values == nil {
		return nil
	}
	out := make(map[string]int, len(values))
	for key, value := range values {
		out[key] = value
	}
	return out
}

func cloneAnyMapExact(values map[string]any) map[string]any {
	if values == nil {
		return nil
	}
	out := make(map[string]any, len(values))
	for key, value := range values {
		out[key] = cloneAnyExact(value)
	}
	return out
}

func cloneAnyExact(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return cloneAnyMapExact(typed)
	case []any:
		out := make([]any, len(typed))
		for index, item := range typed {
			out[index] = cloneAnyExact(item)
		}
		return out
	default:
		return value
	}
}
