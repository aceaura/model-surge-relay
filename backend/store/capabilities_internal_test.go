package store

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

type staticUpstreamRow []any

func (row staticUpstreamRow) Scan(dest ...any) error {
	if len(dest) != len(row) {
		return fmt.Errorf("scan destinations = %d, want %d", len(dest), len(row))
	}
	for i, target := range dest {
		switch ptr := target.(type) {
		case *string:
			value, ok := row[i].(string)
			if !ok {
				return fmt.Errorf("column %d value %T is not string", i, row[i])
			}
			*ptr = value
		case *[]byte:
			value, ok := row[i].([]byte)
			if !ok {
				return fmt.Errorf("column %d value %T is not []byte", i, row[i])
			}
			*ptr = append([]byte(nil), value...)
		case *bool:
			value, ok := row[i].(bool)
			if !ok {
				return fmt.Errorf("column %d value %T is not bool", i, row[i])
			}
			*ptr = value
		case *time.Time:
			value, ok := row[i].(time.Time)
			if !ok {
				return fmt.Errorf("column %d value %T is not time.Time", i, row[i])
			}
			*ptr = value
		default:
			return fmt.Errorf("unexpected scan destination %T at %d", target, i)
		}
	}
	return nil
}

func TestUpstreamColumnsAndScanAlignment(t *testing.T) {
	names := strings.Split(upstreamColumns, ",")
	for i := range names {
		names[i] = strings.TrimSpace(names[i])
	}
	wantColumns := []string{
		"id", "name", "protocol", "base_url", "api_key", "native_model", "logo", "routing",
		"headers_json", "defaults", "overrides", "efforts", "effort_format", "effort_in", "effort_off",
		"effort_budgets", "effort_enabled", "capabilities", "strip", "enabled", "created_at", "updated_at", "compat_report",
	}
	if !reflect.DeepEqual(names, wantColumns) {
		t.Fatalf("upstreamColumns = %v, want %v", names, wantColumns)
	}

	created := time.Date(2025, 3, 1, 2, 3, 4, 0, time.FixedZone("offset", 3600))
	updated := created.Add(time.Minute)
	values := map[string]any{
		"id": "up-1", "name": "vision-model", "protocol": "chat_completions", "base_url": "https://example.test",
		"api_key": "secret", "native_model": "native-vision", "logo": []byte(`{"kind":"default"}`),
		"routing": []byte(`{}`), "headers_json": []byte(`{"X-Test":"1"}`), "defaults": []byte(`{}`),
		"overrides": []byte(`{}`), "efforts": []byte(`[]`), "effort_format": "", "effort_in": "", "effort_off": "",
		"effort_budgets": []byte(`{}`), "effort_enabled": false,
		"capabilities": []byte(`{"vision":"supported","reasoning":{"support":"supported","levels_known":true,"levels":["low","high"],"supports_off":"unknown","supports_budget":""}}`),
		"strip":        []byte(`["private.path"]`), "enabled": true, "created_at": created, "updated_at": updated,
		"compat_report": []byte(`{}`),
	}
	row := make(staticUpstreamRow, len(names))
	for i, name := range names {
		row[i] = values[name]
	}
	upstream, err := scanUpstream(row)
	if err != nil {
		t.Fatalf("scanUpstream: %v", err)
	}
	wantCapabilities := domain.Capabilities{
		Vision: domain.TriSupported,
		Reasoning: domain.ReasoningCapabilities{
			Support: domain.TriSupported, LevelsKnown: true, Levels: []string{"low", "high"},
			SupportsOff: domain.TriUnknown, SupportsBudget: domain.TriUnknown,
		},
	}
	if upstream.ID != "up-1" || upstream.EffortEnabled || !upstream.Enabled ||
		!reflect.DeepEqual(upstream.Strip, []string{"private.path"}) ||
		!reflect.DeepEqual(upstream.Capabilities, wantCapabilities) ||
		!upstream.CreatedAt.Equal(created) || upstream.CreatedAt.Location() != time.UTC ||
		!upstream.UpdatedAt.Equal(updated) || upstream.UpdatedAt.Location() != time.UTC {
		t.Fatalf("scanned upstream misaligned: %+v", upstream)
	}
}

func TestDecodeUpstreamCapabilitiesDefaultsNormalizeAndErrors(t *testing.T) {
	base := func(capabilities []byte) (*domain.Upstream, error) {
		upstream := &domain.Upstream{}
		err := decodeUpstreamJSON(upstream, []byte(`{"kind":"default"}`), []byte(`{}`), []byte(`{}`), []byte(`{}`),
			[]byte(`{}`), []byte(`[]`), []byte(`{}`), capabilities, []byte(`[]`))
		return upstream, err
	}

	upstream, err := base([]byte(`{}`))
	if err != nil {
		t.Fatalf("decode {} capabilities: %v", err)
	}
	wantUnknown := domain.Capabilities{
		Vision: domain.TriUnknown,
		Reasoning: domain.ReasoningCapabilities{
			Support: domain.TriUnknown, LevelsKnown: false, Levels: nil,
			SupportsOff: domain.TriUnknown, SupportsBudget: domain.TriUnknown,
		},
	}
	if !reflect.DeepEqual(upstream.Capabilities, wantUnknown) {
		t.Fatalf("empty capabilities normalized = %+v, want %+v", upstream.Capabilities, wantUnknown)
	}
	encoded, err := json.Marshal(upstream.Capabilities)
	if err != nil || string(encoded) != `{"vision":"unknown","reasoning":{"support":"unknown","levels_known":false,"levels":null,"supports_off":"unknown","supports_budget":"unknown"}}` {
		t.Fatalf("unknown capabilities JSON = %s, err=%v", encoded, err)
	}

	// LevelsKnown with no entries yields an empty non-nil slice while other fields default.
	upstream, err = base([]byte(`{"reasoning":{"levels_known":true}}`))
	if err != nil || upstream.Capabilities.Vision != domain.TriUnknown ||
		upstream.Capabilities.Reasoning.Levels == nil || len(upstream.Capabilities.Reasoning.Levels) != 0 {
		t.Fatalf("levels_known without levels = %+v, %v", upstream.Capabilities, err)
	}

	upstream, err = base([]byte(`{"vision":"unsupported","reasoning":{"levels_known":true,"levels":[" max ","low","max"]}}`))
	if err != nil || upstream.Capabilities.Vision != domain.TriUnsupported ||
		upstream.Capabilities.Reasoning.Support != domain.TriUnknown ||
		upstream.Capabilities.Reasoning.SupportsOff != domain.TriUnknown ||
		upstream.Capabilities.Reasoning.SupportsBudget != domain.TriUnknown ||
		!upstream.Capabilities.Reasoning.LevelsKnown ||
		!reflect.DeepEqual(upstream.Capabilities.Reasoning.Levels, []string{"max", "low"}) {
		t.Fatalf("normalized partial capabilities = %+v, %v", upstream, err)
	}

	for _, raw := range [][]byte{
		[]byte(`not-json`),
		[]byte(`[]`),
		[]byte(`{"vision":"yes"}`),
		[]byte(`{"reasoning":{"support":"always"}}`),
		[]byte(`{"reasoning":{"supports_off":"maybe"}}`),
		[]byte(`{"reasoning":{"supports_budget":"maybe"}}`),
		[]byte(`{"reasoning":{"levels_known":false,"levels":["low"]}}`),
		[]byte(`{"reasoning":{"levels_known":true,"levels":[" "]}}`),
	} {
		if _, err := base(raw); err == nil || !strings.Contains(err.Error(), "decode upstream capabilities") {
			t.Fatalf("decodeUpstreamJSON(%s) error = %v, want decode upstream capabilities", raw, err)
		}
	}
}

func TestRouteUpstreamConfigCapabilitiesDeepCopyAndV6Key(t *testing.T) {
	if RoutesCacheKey != "msr:v8:routes" {
		t.Fatalf("RoutesCacheKey = %q, want msr:v8:routes", RoutesCacheKey)
	}

	source := domain.Upstream{
		ID: "up-cap", Name: "cap", Protocol: domain.OpenAIChat,
		Capabilities: domain.Capabilities{
			Vision: domain.TriSupported,
			Reasoning: domain.ReasoningCapabilities{
				Support: domain.TriSupported, LevelsKnown: true, Levels: []string{"low", "high"},
				SupportsOff: domain.TriSupported, SupportsBudget: domain.TriUnsupported,
			},
		},
	}
	config := newRouteUpstreamConfig(source)
	source.Capabilities.Reasoning.Levels[0] = "mutated-source"
	if config.Capabilities.Reasoning.Levels[0] != "low" {
		t.Fatalf("newRouteUpstreamConfig aliased input levels: %+v", config.Capabilities)
	}

	first := config.upstream()
	second := config.upstream()
	first.Capabilities.Reasoning.Levels[0] = "mutated-first"
	if second.Capabilities.Reasoning.Levels[0] != "low" || config.Capabilities.Reasoning.Levels[0] != "low" {
		t.Fatalf("routeUpstreamConfig.upstream aliased levels: first=%+v second=%+v config=%+v", first.Capabilities, second.Capabilities, config.Capabilities)
	}

	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	var decoded routeUpstreamConfig
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded.Capabilities, config.Capabilities) {
		t.Fatalf("route config JSON round trip capabilities = %+v, want %+v", decoded.Capabilities, config.Capabilities)
	}

	emptyLevelsConfig := newRouteUpstreamConfig(domain.Upstream{Capabilities: domain.Capabilities{
		Reasoning: domain.ReasoningCapabilities{LevelsKnown: true, Levels: []string{}},
	}})
	emptyLevelsRaw, err := json.Marshal(emptyLevelsConfig)
	if err != nil || !strings.Contains(string(emptyLevelsRaw), `"levels":[]`) {
		t.Fatalf("empty known levels JSON = %s, err=%v", emptyLevelsRaw, err)
	}
	var emptyDecoded routeUpstreamConfig
	if err := json.Unmarshal(emptyLevelsRaw, &emptyDecoded); err != nil {
		t.Fatal(err)
	}
	if got := emptyDecoded.upstream().Capabilities.Reasoning.Levels; got == nil || len(got) != 0 {
		t.Fatalf("empty known levels lost after route round trip: %#v", got)
	}
}
