package adminapi

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

func TestHardeningPolicyConfigValidationTable(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	suffix := hardMustID(t)

	u1, err := f.store.CreateUpstream(ctx, upstreamDraft("val-cfg-u1-"+suffix, domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}
	u2, err := f.store.CreateUpstream(ctx, upstreamDraft("val-cfg-u2-"+suffix, domain.OpenAIChat))
	if err != nil {
		t.Fatal(err)
	}

	putTarget := createPolicy(t, f, domain.PolicyInput{
		Name: "val-put-target-" + suffix, Note: "keep me", Enabled: true, Mode: domain.OrderFailover,
		Config:    &domain.StrategyConfig{MaxAttempts: 3, RetryOn: domain.DefaultRetryConditions()},
		Upstreams: []domain.PolicyUpstreamBindingInput{{UpstreamID: u1.ID, Enabled: true, Weight: 1}},
	})

	valBase := func(mode domain.SelectionOrder) domain.PolicyInput {
		return domain.PolicyInput{
			Name: "val-draft-" + suffix, Note: "validation", Enabled: true, Mode: mode,
			Config:    &domain.StrategyConfig{MaxAttempts: 3, RetryOn: domain.DefaultRetryConditions()},
			Upstreams: []domain.PolicyUpstreamBindingInput{{UpstreamID: u1.ID, Enabled: true, Weight: 1}},
		}
	}
	withAdaptive := func(ad *selection.AdaptiveConfig) domain.PolicyInput {
		in := valBase(domain.OrderAdaptive)
		in.Config.Adaptive = ad
		return in
	}
	withAffinity := func(aff *selection.AffinityConfig) domain.PolicyInput {
		in := valBase(domain.OrderSessionAffinity)
		in.Config.Affinity = aff
		return in
	}
	withCost := func(c *selection.CostConfig) domain.PolicyInput {
		in := valBase(domain.OrderCostFirst)
		in.Config.Cost = c
		return in
	}
	valRule := func() domain.PolicyInput {
		in := valBase(domain.OrderRuleBased)
		in.Config.Rule = &selection.RuleConfig{
			Unmatched: "reject", FallbackOrder: "failover", Timezone: "UTC",
			Rules: []selection.Rule{{
				Name:  "r1",
				When:  []selection.Condition{{Source: "stream", Op: "eq", Value: true}},
				Where: selection.RuleWhere{},
			}},
		}
		return in
	}
	withRuleCond := func(cond selection.Condition) domain.PolicyInput {
		in := valRule()
		in.Config.Rule.Rules[0].When = []selection.Condition{cond}
		return in
	}

	type policyValidationCase struct {
		name      string
		wantField string
		build     func() domain.PolicyInput
		raw       func() string
	}

	cases := []policyValidationCase{
		// adaptive sub-config validation
		{"adaptive min_samples -1", "config.adaptive", func() domain.PolicyInput { return withAdaptive(&selection.AdaptiveConfig{MinSamples: -1}) }, nil},
		{"adaptive explore_every -1", "config.adaptive", func() domain.PolicyInput { return withAdaptive(&selection.AdaptiveConfig{ExploreEvery: -1}) }, nil},
		{"adaptive default_output_tokens -1", "config.adaptive", func() domain.PolicyInput { return withAdaptive(&selection.AdaptiveConfig{DefaultOutputTokens: -1}) }, nil},
		{"adaptive half_life -1", "config.adaptive", func() domain.PolicyInput { return withAdaptive(&selection.AdaptiveConfig{HalfLifeSeconds: -1}) }, nil},
		{"adaptive half_life >86400", "config.adaptive", func() domain.PolicyInput { return withAdaptive(&selection.AdaptiveConfig{HalfLifeSeconds: 86401}) }, nil},

		// affinity sub-config validation
		{"affinity sensitive authorization", "config.affinity", func() domain.PolicyInput {
			return withAffinity(&selection.AffinityConfig{Headers: []string{"Authorization"}})
		}, nil},
		{"affinity sensitive x-api-key", "config.affinity", func() domain.PolicyInput {
			return withAffinity(&selection.AffinityConfig{Headers: []string{"X-Api-Key"}})
		}, nil},
		{"affinity sensitive cookie", "config.affinity", func() domain.PolicyInput { return withAffinity(&selection.AffinityConfig{Headers: []string{"cookie"}}) }, nil},
		{"affinity empty header", "config.affinity", func() domain.PolicyInput { return withAffinity(&selection.AffinityConfig{Headers: []string{""}}) }, nil},
		{"affinity blank header", "config.affinity", func() domain.PolicyInput { return withAffinity(&selection.AffinityConfig{Headers: []string{"   "}}) }, nil},
		{"affinity non-pointer body path", "config.affinity", func() domain.PolicyInput { return withAffinity(&selection.AffinityConfig{BodyPaths: []string{"foo"}}) }, nil},
		{"affinity bad escape body path", "config.affinity", func() domain.PolicyInput {
			return withAffinity(&selection.AffinityConfig{BodyPaths: []string{"/a/~2"}})
		}, nil},
		{"affinity empty body path", "config.affinity", func() domain.PolicyInput { return withAffinity(&selection.AffinityConfig{BodyPaths: []string{""}}) }, nil},
		{"affinity fallback rule_based", "config.affinity", func() domain.PolicyInput {
			return withAffinity(&selection.AffinityConfig{Headers: []string{"X-Session"}, Fallback: "rule_based"})
		}, nil},
		{"affinity fallback session_affinity", "config.affinity", func() domain.PolicyInput {
			return withAffinity(&selection.AffinityConfig{Headers: []string{"X-Session"}, Fallback: "session_affinity"})
		}, nil},
		{"affinity fallback sticky_failover", "config.affinity", func() domain.PolicyInput {
			return withAffinity(&selection.AffinityConfig{Headers: []string{"X-Session"}, Fallback: "sticky_failover"})
		}, nil},

		// cost sub-config validation
		{"cost default_output_tokens -1", "config.cost", func() domain.PolicyInput { return withCost(&selection.CostConfig{DefaultOutputTokens: -1}) }, nil},
		{"cost default_cache_read_tokens -1", "config.cost", func() domain.PolicyInput { return withCost(&selection.CostConfig{DefaultCacheReadTokens: -1}) }, nil},

		// association mismatch on failover
		{"mismatch adaptive on failover", "config.adaptive", func() domain.PolicyInput {
			in := valBase(domain.OrderFailover)
			in.Config.Adaptive = &selection.AdaptiveConfig{MinSamples: 2}
			return in
		}, nil},
		{"mismatch affinity on failover", "config.affinity", func() domain.PolicyInput {
			in := valBase(domain.OrderFailover)
			in.Config.Affinity = &selection.AffinityConfig{Headers: []string{"X-Session"}}
			return in
		}, nil},
		{"mismatch cost on failover", "config.cost", func() domain.PolicyInput {
			in := valBase(domain.OrderFailover)
			in.Config.Cost = &selection.CostConfig{Currency: "USD"}
			return in
		}, nil},
		{"mismatch rule on failover", "config.rule", func() domain.PolicyInput {
			in := valBase(domain.OrderFailover)
			in.Config.Rule = &selection.RuleConfig{Unmatched: "reject", FallbackOrder: "failover", Rules: []selection.Rule{}}
			return in
		}, nil},

		// strategy scalars and retry_on
		{"max_attempts -1", "config.max_attempts", func() domain.PolicyInput {
			in := valBase(domain.OrderFailover)
			in.Config.MaxAttempts = -1
			return in
		}, nil},
		{"max_attempts 33", "config.max_attempts", func() domain.PolicyInput {
			in := valBase(domain.OrderFailover)
			in.Config.MaxAttempts = 33
			return in
		}, nil},
		{"retry_backoff_ms -1", "config.retry_backoff_ms", func() domain.PolicyInput {
			in := valBase(domain.OrderFailover)
			in.Config.RetryBackoffMS = -1
			return in
		}, nil},
		{"retry_backoff_ms 10001", "config.retry_backoff_ms", func() domain.PolicyInput {
			in := valBase(domain.OrderFailover)
			in.Config.RetryBackoffMS = 10001
			return in
		}, nil},
		{"retry_on empty with max_attempts 2", "config.retry_on", func() domain.PolicyInput {
			in := valBase(domain.OrderFailover)
			in.Config.MaxAttempts = 2
			in.Config.RetryOn = []domain.RetryCondition{}
			return in
		}, nil},
		{"retry_on empty with max_attempts 0", "config.retry_on", func() domain.PolicyInput {
			in := valBase(domain.OrderFailover)
			in.Config.MaxAttempts = 0
			in.Config.RetryOn = []domain.RetryCondition{}
			return in
		}, nil},
		{"retry_on duplicate", "config.retry_on", func() domain.PolicyInput {
			in := valBase(domain.OrderFailover)
			in.Config.RetryOn = []domain.RetryCondition{domain.RetryTransport, domain.RetryTransport}
			return in
		}, nil},
		{"retry_on unknown condition", "config.retry_on", func() domain.PolicyInput {
			in := valBase(domain.OrderFailover)
			in.Config.RetryOn = []domain.RetryCondition{"status_418"}
			return in
		}, nil},

		// member weights and bindings
		{"weight -1", "upstreams[0].weight", func() domain.PolicyInput {
			in := valBase(domain.OrderFailover)
			in.Upstreams[0].Weight = -1
			return in
		}, nil},
		{"weight 10001", "upstreams[0].weight", func() domain.PolicyInput {
			in := valBase(domain.OrderFailover)
			in.Upstreams[0].Weight = 10001
			return in
		}, nil},
		{"duplicate upstream binding", "upstreams[1].upstream_id", func() domain.PolicyInput {
			in := valBase(domain.OrderFailover)
			in.Upstreams = append(in.Upstreams, domain.PolicyUpstreamBindingInput{UpstreamID: u1.ID, Enabled: true, Weight: 1})
			return in
		}, nil},
		{"enabled policy empty upstreams", "upstreams", func() domain.PolicyInput {
			in := valBase(domain.OrderFailover)
			in.Enabled = true
			in.Upstreams = []domain.PolicyUpstreamBindingInput{}
			return in
		}, nil},
		{"blank policy name", "name", func() domain.PolicyInput {
			in := valBase(domain.OrderFailover)
			in.Name = "   "
			return in
		}, nil},
		{"invalid policy mode", "mode", func() domain.PolicyInput {
			in := valBase(domain.OrderFailover)
			in.Mode = "weird-mode"
			return in
		}, nil},
		{"nonexistent upstream_id", "upstreams[0].upstream_id", func() domain.PolicyInput {
			in := valBase(domain.OrderFailover)
			in.Upstreams[0].UpstreamID = "nonexistent-upstream-" + suffix
			return in
		}, nil},

		// rule config validation
		{"rule invalid timezone", "config.rule", func() domain.PolicyInput {
			in := valRule()
			in.Config.Rule.Timezone = "Not/AZone"
			return in
		}, nil},
		{"rule percent -1", "config.rule", func() domain.PolicyInput {
			in := valRule()
			in.Config.Rule.Rules[0].Percent = -1
			return in
		}, nil},
		{"rule percent 101", "config.rule", func() domain.PolicyInput {
			in := valRule()
			in.Config.Rule.Rules[0].Percent = 101
			return in
		}, nil},
		{"rule duplicate names", "config.rule", func() domain.PolicyInput {
			in := valRule()
			in.Config.Rule.Rules = append(in.Config.Rule.Rules, selection.Rule{
				Name: "r1", When: []selection.Condition{{Source: "stream", Op: "eq", Value: true}}, Where: selection.RuleWhere{},
			})
			return in
		}, nil},
		{"rule empty name", "config.rule", func() domain.PolicyInput {
			in := valRule()
			in.Config.Rule.Rules[0].Name = ""
			return in
		}, nil},
		{"rule blank name", "config.rule", func() domain.PolicyInput {
			in := valRule()
			in.Config.Rule.Rules[0].Name = "   "
			return in
		}, nil},
		{"rule 65 rules exceed max", "config.rule", func() domain.PolicyInput {
			in := valRule()
			rules := make([]selection.Rule, 0, 65)
			for i := 0; i < 65; i++ {
				rules = append(rules, selection.Rule{
					Name:  fmt.Sprintf("rule-%d", i),
					When:  []selection.Condition{{Source: "stream", Op: "eq", Value: true}},
					Where: selection.RuleWhere{},
				})
			}
			in.Config.Rule.Rules = rules
			return in
		}, nil},
		{"rule >32 conditions", "config.rule", func() domain.PolicyInput {
			in := valRule()
			conds := make([]selection.Condition, 0, 33)
			for i := 0; i < 33; i++ {
				conds = append(conds, selection.Condition{Source: "stream", Op: "eq", Value: true})
			}
			in.Config.Rule.Rules[0].When = conds
			return in
		}, nil},
		{"rule gt non-numeric string", "config.rule", func() domain.PolicyInput {
			return withRuleCond(selection.Condition{Source: "text", Op: "gt", Value: "abc"})
		}, nil},
		{"rule gt numeric string", "config.rule", func() domain.PolicyInput {
			return withRuleCond(selection.Condition{Source: "text", Op: "gt", Value: "5"})
		}, nil},
		{"rule tag empty key", "config.rule", func() domain.PolicyInput {
			in := valRule()
			in.Config.Rule.Rules[0].Where.Tags = map[string]string{"": "x"}
			return in
		}, nil},
		{"rule tag blank key", "config.rule", func() domain.PolicyInput {
			in := valRule()
			in.Config.Rule.Rules[0].Where.Tags = map[string]string{"  ": "x"}
			return in
		}, nil},
		{"rule body empty key", "config.rule", func() domain.PolicyInput {
			return withRuleCond(selection.Condition{Source: "body", Key: "", Op: "eq", Value: "x"})
		}, nil},
		{"rule body non-pointer key", "config.rule", func() domain.PolicyInput {
			return withRuleCond(selection.Condition{Source: "body", Key: "foo", Op: "eq", Value: "x"})
		}, nil},
		{"rule body bad escape key", "config.rule", func() domain.PolicyInput {
			return withRuleCond(selection.Condition{Source: "body", Key: "/a/~2", Op: "eq", Value: "x"})
		}, nil},
		{"rule in empty values", "config.rule", func() domain.PolicyInput {
			return withRuleCond(selection.Condition{Source: "text", Op: "in", Values: []any{}})
		}, nil},
		{"rule invalid source", "config.rule", func() domain.PolicyInput {
			return withRuleCond(selection.Condition{Source: "cookie", Op: "eq", Value: "x"})
		}, nil},
		{"rule invalid op", "config.rule", func() domain.PolicyInput {
			return withRuleCond(selection.Condition{Source: "text", Op: "matches", Value: "x"})
		}, nil},
		{"rule header sensitive authorization", "config.rule", func() domain.PolicyInput {
			return withRuleCond(selection.Condition{Source: "header", Key: "Authorization", Op: "eq", Value: "x"})
		}, nil},
		{"rule header sensitive x-api-key", "config.rule", func() domain.PolicyInput {
			return withRuleCond(selection.Condition{Source: "header", Key: "x-api-key", Op: "eq", Value: "x"})
		}, nil},
		{"rule header empty key", "config.rule", func() domain.PolicyInput {
			return withRuleCond(selection.Condition{Source: "header", Key: " ", Op: "eq", Value: "x"})
		}, nil},
		{"rule regex invalid pattern", "config.rule", func() domain.PolicyInput {
			return withRuleCond(selection.Condition{Source: "text", Op: "regex", Value: "["})
		}, nil},
		{"rule fallback_order rule_based", "config.rule", func() domain.PolicyInput {
			in := valRule()
			in.Config.Rule.FallbackOrder = "rule_based"
			return in
		}, nil},
		{"rule unmatched invalid", "config.rule", func() domain.PolicyInput {
			in := valRule()
			in.Config.Rule.Unmatched = "weird"
			return in
		}, nil},
		{"rule weekday gt unsupported", "config.rule", func() domain.PolicyInput {
			return withRuleCond(selection.Condition{Source: "weekday", Op: "gt", Value: "monday"})
		}, nil},
		{"rule weekday invalid name", "config.rule", func() domain.PolicyInput {
			return withRuleCond(selection.Condition{Source: "weekday", Op: "eq", Value: "notaday"})
		}, nil},
		{"rule time 25:00 invalid", "config.rule", func() domain.PolicyInput {
			return withRuleCond(selection.Condition{Source: "time", Op: "eq", Value: "25:00"})
		}, nil},
		{"rule hour string value rejected", "config.rule", func() domain.PolicyInput {
			return withRuleCond(selection.Condition{Source: "hour", Op: "eq", Value: "12"})
		}, nil},
		{"rule hour 24 out of range", "config.rule", func() domain.PolicyInput {
			return withRuleCond(selection.Condition{Source: "hour", Op: "eq", Value: 24})
		}, nil},

		// strict JSON decode failures -> field=body
		{"top-level unknown key", "body", nil, func() string {
			return fmt.Sprintf(`{"name":"__POLICY_NAME__","enabled":true,"mode":"failover","upstreams":[{"upstream_id":%q,"enabled":true}],"unknown_top":1}`, u1.ID)
		}},
		{"config unknown key", "body", nil, func() string {
			return fmt.Sprintf(`{"name":"__POLICY_NAME__","enabled":true,"mode":"failover","config":{"max_attempts":3,"retry_on":["transport"],"bogus_cfg":1},"upstreams":[{"upstream_id":%q,"enabled":true}]}`, u1.ID)
		}},
		{"upstreams[0] unknown key", "body", nil, func() string {
			return fmt.Sprintf(`{"name":"__POLICY_NAME__","enabled":true,"mode":"failover","upstreams":[{"upstream_id":%q,"enabled":true,"bogus_member":1}]}`, u1.ID)
		}},
		{"trailing second JSON value", "body", nil, func() string {
			return fmt.Sprintf(`{"name":"__POLICY_NAME__","enabled":true,"mode":"failover","upstreams":[{"upstream_id":%q,"enabled":true}]}`+"\n"+`{"extra":1}`, u1.ID)
		}},
	}

	for idx, tc := range cases {
		// POST to collection with a unique name per case.
		{
			method, path := http.MethodPost, "/admin/policies"
			if tc.raw != nil {
				raw := strings.ReplaceAll(tc.raw(), "__POLICY_NAME__", fmt.Sprintf("val-case-%d-%s", idx, suffix))
				res := hardRawRequest(t, f, method, path, raw, stringKey("admin-secret"))
				code, field, _ := hardErrorInfo(t, res)
				if res.Code != http.StatusBadRequest || code != "invalid_request" || field != tc.wantField || field == "" {
					t.Fatalf("%s POST raw: status=%d code=%q field=%q, want 400 invalid_request %q body=%s", tc.name, res.Code, code, field, tc.wantField, res.Body.String())
				}
			} else {
				in := tc.build()
				if tc.wantField != "name" {
					in.Name = fmt.Sprintf("val-case-%d-%s", idx, suffix)
				}
				res := f.request(t, method, path, in)
				code, field, _ := hardErrorInfo(t, res)
				if res.Code != http.StatusBadRequest || code != "invalid_request" || field != tc.wantField || field == "" {
					t.Fatalf("%s POST: status=%d code=%q field=%q, want 400 invalid_request %q body=%s", tc.name, res.Code, code, field, tc.wantField, res.Body.String())
				}
			}
		}
		// PUT to a pre-existing policy with the same invalid body.
		{
			method, path := http.MethodPut, "/admin/policies/"+putTarget.ID
			if tc.raw != nil {
				raw := strings.ReplaceAll(tc.raw(), "__POLICY_NAME__", putTarget.Name)
				res := hardRawRequest(t, f, method, path, raw, stringKey("admin-secret"))
				code, field, _ := hardErrorInfo(t, res)
				if res.Code != http.StatusBadRequest || code != "invalid_request" || field != tc.wantField || field == "" {
					t.Fatalf("%s PUT raw: status=%d code=%q field=%q, want 400 invalid_request %q body=%s", tc.name, res.Code, code, field, tc.wantField, res.Body.String())
				}
			} else {
				in := tc.build()
				if tc.wantField != "name" {
					in.Name = putTarget.Name
				}
				res := f.request(t, method, path, in)
				code, field, _ := hardErrorInfo(t, res)
				if res.Code != http.StatusBadRequest || code != "invalid_request" || field != tc.wantField || field == "" {
					t.Fatalf("%s PUT: status=%d code=%q field=%q, want 400 invalid_request %q body=%s", tc.name, res.Code, code, field, tc.wantField, res.Body.String())
				}
			}
		}
	}

	// All rejected PUTs must have left putTarget untouched (single revision, original note).
	storedTarget, err := f.store.GetPolicy(ctx, putTarget.ID)
	if err != nil {
		t.Fatal(err)
	}
	if storedTarget.Note != "keep me" {
		t.Fatalf("putTarget note changed by rejected PUTs: %q", storedTarget.Note)
	}
	revs, err := f.store.ListPolicyRevisions(ctx, putTarget.ID)
	if err != nil || len(revs) != 1 {
		t.Fatalf("putTarget revisions after rejected PUTs = (%d, %v), want 1", len(revs), err)
	}

	// Positive cases: defaults on omitted member enabled, ContinueOnEmpty, and valid boundaries.
	t.Run("raw member enabled defaults true", func(t *testing.T) {
		raw := fmt.Sprintf(`{"name":"__POLICY_NAME__","note":"n","enabled":true,"mode":"failover","upstreams":[{"upstream_id":%q,"weight":2}]}`, u1.ID)
		rawCreate := strings.ReplaceAll(raw, "__POLICY_NAME__", "pos-omit-enabled-"+suffix)
		createRes := hardRawRequest(t, f, http.MethodPost, "/admin/policies", rawCreate, stringKey("admin-secret"))
		if createRes.Code != http.StatusCreated {
			t.Fatalf("create omitted enabled = %d %s", createRes.Code, createRes.Body.String())
		}
		created := decodeBody[domain.PolicyDetailRead](t, createRes)
		if len(created.Upstreams) != 1 || !created.Upstreams[0].Enabled {
			t.Fatalf("omitted enabled must default true on create: %+v", created.Upstreams)
		}
		rawUpdate := strings.ReplaceAll(raw, "__POLICY_NAME__", created.Name)
		updateRes := hardRawRequest(t, f, http.MethodPut, "/admin/policies/"+created.ID, rawUpdate, stringKey("admin-secret"))
		if updateRes.Code != http.StatusOK {
			t.Fatalf("update omitted enabled = %d %s", updateRes.Code, updateRes.Body.String())
		}
		updated := decodeBody[domain.PolicyDetailRead](t, updateRes)
		if !updated.Upstreams[0].Enabled {
			t.Fatalf("omitted enabled must default true on update: %+v", updated.Upstreams)
		}
	})

	positiveInputs := []domain.PolicyInput{
		func() domain.PolicyInput {
			in := valBase(domain.OrderRuleBased)
			in.Config.Rule = &selection.RuleConfig{
				Unmatched: "all", FallbackOrder: "failover", Timezone: "UTC", ContinueOnEmpty: true,
				Rules: []selection.Rule{
					{Name: "p0", Percent: 0, When: []selection.Condition{{Source: "hour", Op: "gte", Value: 0}}, Where: selection.RuleWhere{}},
					{Name: "p100", Percent: 100, When: []selection.Condition{{Source: "weekday", Op: "in", Values: []any{"monday", 5}}}, Where: selection.RuleWhere{}},
				},
			}
			return in
		}(),
		func() domain.PolicyInput {
			in := valBase(domain.OrderFailover)
			in.Upstreams = []domain.PolicyUpstreamBindingInput{
				{UpstreamID: u1.ID, Enabled: true, Weight: 1},
				{UpstreamID: u2.ID, Enabled: true, Weight: 10000},
			}
			return in
		}(),
		func() domain.PolicyInput {
			return withAdaptive(&selection.AdaptiveConfig{MinSamples: 1, ExploreEvery: 1, DefaultOutputTokens: 1, HalfLifeSeconds: 1})
		}(),
		func() domain.PolicyInput {
			return withAdaptive(&selection.AdaptiveConfig{MinSamples: 1, ExploreEvery: 1, DefaultOutputTokens: 1, HalfLifeSeconds: 86400})
		}(),
		func() domain.PolicyInput {
			in := valBase(domain.OrderFailover)
			in.Config.MaxAttempts = 0
			in.Config.RetryBackoffMS = 10000
			return in
		}(),
		func() domain.PolicyInput {
			in := valBase(domain.OrderFailover)
			in.Config.MaxAttempts = 32
			in.Config.RetryBackoffMS = 0
			return in
		}(),
		func() domain.PolicyInput {
			in := valBase(domain.OrderFailover)
			in.Config.MaxAttempts = 1
			in.Config.RetryOn = []domain.RetryCondition{}
			return in
		}(),
		withAffinity(&selection.AffinityConfig{Headers: []string{"X-Session"}, BodyPaths: []string{"/user/id", "/a~0b/~1c"}, Fallback: "failover"}),
		withCost(&selection.CostConfig{Currency: "USD", DefaultOutputTokens: 1, DefaultCacheReadTokens: 0}),
	}

	for i, in := range positiveInputs {
		in := in
		in.Name = fmt.Sprintf("pos-case-%d-%s", i, suffix)
		createRes := f.request(t, http.MethodPost, "/admin/policies", in)
		if createRes.Code != http.StatusCreated {
			t.Fatalf("positive[%d] POST = %d %s", i, createRes.Code, createRes.Body.String())
		}
		created := decodeBody[domain.PolicyDetailRead](t, createRes)
		updateRes := f.request(t, http.MethodPut, "/admin/policies/"+created.ID, in)
		if updateRes.Code != http.StatusOK {
			t.Fatalf("positive[%d] PUT = %d %s", i, updateRes.Code, updateRes.Body.String())
		}
	}
}
