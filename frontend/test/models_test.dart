import 'package:flutter_test/flutter_test.dart';
import 'package:msr_admin/models.dart';

import 'test_support.dart';

void main() {
  test('十二种调度模式均有不同的悬停原理说明', () {
    final descriptions = selectionOrders.map(policyModeDescription).toList();
    expect(descriptions, everyElement(isNotEmpty));
    expect(descriptions.toSet(), hasLength(selectionOrders.length));
    expect(policyModeDescription('unknown'), isEmpty);
  });

  test('Policy 与 Downstream 解析分组摘要和单分组引用', () {
    final policy = Policy.fromJson(
      policyJson(upstreamCount: 2, downstreamCount: 3),
    );
    final downstream = Downstream.fromJson(
      downstreamJson(
        policyId: 'p1',
        policyName: 'pool',
        policyMode: 'round_robin',
        upstreamCount: 2,
      ),
    );

    expect(policy.id, 'p1');
    expect(policy.mode, 'failover');
    expect(policy.config, isNull);
    expect(policy.upstreamCount, 2);
    expect(policy.downstreamCount, 3);
    expect(downstream.policyId, 'p1');
    expect(downstream.policyName, 'pool');
    expect(downstream.policyMode, 'round_robin');
    expect(downstream.upstreamCount, 2);
    expect(downstream.toWriteJson(), {
      'name': 'public-model',
      'note': 'public endpoint',
      'enabled': true,
      'policy_id': 'p1',
      'rpm': 0,
      'max_concurrency': 0,
    });
    expect(
      DownstreamDraft.fromDownstream(
        downstream,
      ).copyWith(policyId: 'p2').toWriteJson()['policy_id'],
      'p2',
    );
  });

  test('Upstream 读 DTO 不回显 api_key，编辑草稿从空密钥开始', () {
    final upstream = Upstream.fromJson({
      ...upstreamJson(id: 'u1'),
      'api_key': 'must-not-be-retained',
      'policy_id': 'legacy',
      'position': 9,
    });
    expect(upstream.apiKeyConfigured, isTrue);
    expect(upstream.defaults, isEmpty);
    expect(upstream.toString(), isNot(contains('must-not-be-retained')));
    final draft = UpstreamDraft.fromUpstream(upstream);
    expect(draft.apiKey, isEmpty);
    expect(draft.toWriteJson, throwsArgumentError);
    final write = draft.copyWith(apiKey: 'replacement-secret').toWriteJson();
    expect(write['api_key'], 'replacement-secret');
    expect(write.containsKey('policy_id'), isFalse);
    expect(write.containsKey('position'), isFalse);
  });

  test('Upstream 推理档兼容旧 JSON 缺省、null 与非数值预算', () {
    final upstream = Upstream.fromJson({
      ...upstreamJson(id: 'u1'),
      'efforts': null,
      'effort_format': null,
      'effort_in': null,
      'effort_off': null,
      'effort_budgets': null,
      'effort_enabled': null,
    });

    expect(upstream.efforts, isEmpty);
    expect(upstream.effortFormat, isEmpty);
    expect(upstream.effortIn, isEmpty);
    expect(upstream.effortOff, isEmpty);
    expect(upstream.effortBudgets, isEmpty);
    expect(upstream.effortEnabled, isFalse);

    final malformed = Upstream.fromJson({
      ...upstreamJson(id: 'u1'),
      'efforts': [
        null,
        {'name': 'low', 'value': 'high'},
      ],
      'effort_budgets': {'low': 1024.0, 'bad': '4096'},
    });
    expect(malformed.efforts, [const EffortEntry(name: 'low', value: 'high')]);
    expect(malformed.effortBudgets, {'low': 1024});
  });

  test('UpstreamDraft 推理档完整写入，新建默认与编辑拷贝保留字段', () {
    final source = Upstream.fromJson({
      ...upstreamJson(id: 'u1'),
      'efforts': [
        {'name': 'low', 'value': 'medium'},
        {'name': 'none', 'value': 'none'},
      ],
      'effort_format': 'anthropic_effort',
      'effort_in': 'openai_responses',
      'effort_off': 'between_tools',
      'effort_budgets': {'medium': 4000},
      'effort_enabled': false,
    });
    final copied = UpstreamDraft.fromUpstream(source);
    expect(copied.efforts, source.efforts);
    expect(copied.effortFormat, 'anthropic_effort');
    expect(copied.effortIn, 'openai_responses');
    expect(copied.effortOff, 'between_tools');
    expect(copied.effortBudgets, {'medium': 4000});
    expect(copied.effortEnabled, isFalse);

    final write = copied.copyWith(apiKey: 'secret').toWriteJson();
    expect(write['efforts'], [
      {'name': 'low', 'value': 'medium'},
      {'name': 'none', 'value': 'none'},
    ]);
    expect(write['effort_format'], 'anthropic_effort');
    expect(write['effort_in'], 'openai_responses');
    expect(write['effort_off'], 'between_tools');
    expect(write['effort_budgets'], {'medium': 4000});
    expect(write['effort_enabled'], isFalse);

    final replaced = copied.copyWith(
      apiKey: 'secret',
      efforts: const [EffortEntry(name: '2048', value: '4096')],
      effortFormat: 'anthropic_budget',
      effortIn: 'anthropic_budget',
      effortOff: 'omit',
      effortBudgets: const {'source': 2048},
      effortEnabled: true,
    );
    expect(replaced.toWriteJson()['efforts'], [
      {'name': '2048', 'value': '4096'},
    ]);
    expect(replaced.effortFormat, 'anthropic_budget');
    expect(replaced.effortIn, 'anthropic_budget');
    expect(replaced.effortOff, 'omit');
    expect(replaced.effortBudgets, {'source': 2048});
    expect(replaced.effortEnabled, isTrue);

    final created = UpstreamDraft(
      name: 'new',
      protocol: 'chat_completions',
      baseUrl: 'https://example.com',
      nativeModel: 'gpt',
      apiKey: 'secret',
    ).toWriteJson();
    expect(created['efforts'], isEmpty);
    expect(created['effort_format'], 'openai_chat');
    expect(created['effort_in'], 'openai_chat');
    expect(created['effort_off'], isEmpty);
    expect(created['effort_budgets'], isEmpty);
    expect(created['effort_enabled'], isTrue);
  });

  test('Logo 支持缺省、默认、内置与自定义 JSON，草稿拷贝保留标识', () {
    expect(Upstream.fromJson(upstreamJson(id: 'u1')).logo.kind, 'default');
    expect(Logo.fromJson(const {}).toWriteJson(), {'kind': 'default'});
    expect(Logo.fromJson(const {'kind': 'unknown'}).toWriteJson(), {
      'kind': 'default',
    });

    const builtin = Logo(kind: 'builtin', vendor: 'openai');
    expect(Logo.fromJson(builtin.toWriteJson()), builtin);
    expect(builtin.toWriteJson(), {'kind': 'builtin', 'vendor': 'openai'});
    expect(builtin.copyWith(vendor: 'gemini').vendor, 'gemini');

    const custom = Logo(kind: 'custom', data: 'aGVsbG8=', mime: 'image/png');
    final upstream = Upstream.fromJson({
      ...upstreamJson(id: 'u1'),
      'logo': custom.toWriteJson(),
    });
    expect(upstream.logo, custom);
    expect(custom.toWriteJson(), {
      'kind': 'custom',
      'data': 'aGVsbG8=',
      'mime': 'image/png',
    });

    final write = UpstreamDraft.fromUpstream(
      upstream,
    ).copyWith(apiKey: 'secret').toWriteJson();
    expect(write['logo'], custom.toWriteJson());
    expect(write['api_key'], 'secret');
    expect(
      UpstreamDraft.fromUpstream(
        upstream,
      ).copyWith(logo: const Logo()).logo.kind,
      'default',
    );
  });

  test('UpstreamDraft 始终提交非空 api_key 与完整参数', () {
    final existing = UpstreamDraft.fromUpstream(
      Upstream.fromJson(upstreamJson(id: 'u1')),
    );
    expect(existing.copyWith(apiKey: '   ').toWriteJson, throwsArgumentError);
    final write = UpstreamDraft(
      id: 'u1',
      name: 'primary',
      protocol: 'chat_completions',
      baseUrl: 'https://example.com',
      nativeModel: 'gpt',
      apiKey: '  write-secret  ',
      defaults: const {'temperature': 0.2},
      overrides: const {'max_tokens': 4096},
      strip: const ['metadata.user_id'],
    ).toWriteJson();
    expect(write['api_key'], 'write-secret');
    expect(write['defaults'], {'temperature': 0.2});
    expect(write['overrides'], {'max_tokens': 4096});
    expect(write['strip'], ['metadata.user_id']);
  });

  test('config 缺省使用全部有效候选与全部重试条件，写契约不含旧 custom/order', () {
    expect(Policy.fromJson(policyJson()).config, isNull);
    expect(Policy.fromJson({...policyJson(), 'config': null}).config, isNull);
    expect(
      Policy.fromJson({
        ...policyJson(),
        'custom': {'order': 'adaptive', 'max_attempts': 9},
      }).config,
      isNull,
    );
    expect(const StrategyConfig().maxAttempts, 0);
    expect(const StrategyConfig().retryOn, retryConditions);

    final config = StrategyConfig.fromJson({
      'max_attempts': 6,
      'retry_on': [
        'transport',
        'status_401',
        'status_403',
        'status_408',
        'status_429',
        'status_5xx',
      ],
    });
    expect(config.maxAttempts, 6);
    expect(config.retryOn, retryConditions);
    expect(config.toWriteJson('round_robin'), {
      'max_attempts': 6,
      'retry_on': retryConditions,
      'retry_backoff_ms': 0,
    });

    final draft = PolicyDraft(
      id: 'p1',
      name: 'pool',
      mode: 'round_robin',
      config: config,
    );
    expect(draft.toWriteJson()['config'], config.toWriteJson('round_robin'));
    expect(draft.toWriteJson().containsKey('custom'), isFalse);
    expect(
      const PolicyDraft(
        name: 'default',
        mode: 'failover',
      ).toWriteJson()['config'],
      {'max_attempts': 0, 'retry_on': retryConditions, 'retry_backoff_ms': 0},
    );
    expect(
      const PolicyDraft(
        name: 'sticky',
        mode: 'sticky_failover',
      ).toWriteJson()['config'],
      {'max_attempts': 0, 'retry_on': retryConditions, 'retry_backoff_ms': 0},
    );
  });

  test('Policy 聚合写契约保留成员顺序并提交 ID、启停与权重', () {
    final policy = Policy.fromJson(
      policyJson(
        upstreamCount: 2,
        upstreams: [
          policyUpstreamBindingJson(upstreamId: 'u1'),
          policyUpstreamBindingJson(
            upstreamId: 'u2',
            enabled: false,
            position: 1,
          ),
        ],
      ),
    );
    final reordered = [
      policy.upstreams[1],
      policy.upstreams[0].copyWith(enabled: false),
    ];
    final write = PolicyDraft.fromPolicy(
      policy,
    ).copyWith(upstreams: reordered).toWriteJson();

    expect(write['upstreams'], [
      {'upstream_id': 'u2', 'enabled': false, 'weight': 1},
      {'upstream_id': 'u1', 'enabled': false, 'weight': 1},
    ]);
    expect((write['upstreams'] as List).first.containsKey('position'), isFalse);
    expect(write.containsKey('custom'), isFalse);
    expect(write['config'], {
      'max_attempts': 0,
      'retry_on': retryConditions,
      'retry_backoff_ms': 0,
    });
  });

  test('Selection 解析 dry-run 分组元数据、候选顺序与排除原因', () {
    final selection = Selection.fromJson({
      'policy_id': 'p1',
      'policy_name': 'pool',
      'mode': 'round_robin',
      'effective_order': 'round_robin',
      'max_attempts': 3,
      'offset': 8,
      'candidates': [
        {
          'id': 'u1',
          'name': 'a',
          'protocol': 'chat_completions',
          'native_model': 'gpt',
          'position': 2,
          'policy_id': 'p1',
          'policy_name': 'pool',
        },
      ],
      'excluded': [
        {
          'upstream_id': 'u2',
          'name': 'b',
          'policy_id': 'p1',
          'policy_name': 'pool',
          'reason': 'policy_disabled',
        },
      ],
    });

    expect(selection.policyId, 'p1');
    expect(selection.policyName, 'pool');
    expect(selection.mode, 'round_robin');
    expect(selection.effectiveOrder, 'round_robin');
    expect(selection.maxAttempts, 3);
    expect(selection.offset, 8);
    expect(selection.candidates.single.policyName, 'pool');
    expect(selection.candidates.single.position, 2);
    expect(selection.excluded.single.policyName, 'pool');
    expect(exclusionReasonLabel(selection.excluded.single.reason), '分组已停用');
  });

  test('sticky_failover dry-run 解析活动上游并兼容旧 JSON 缺省', () {
    final selection = Selection.fromJson({
      'policy_id': 'p1',
      'policy_name': 'sticky pool',
      'mode': 'sticky_failover',
      'effective_order': 'sticky_failover',
      'active_upstream_id': 'u2',
      'candidates': [
        {
          'id': 'u2',
          'name': 'current',
          'protocol': 'chat_completions',
          'native_model': 'gpt',
          'position': 0,
          'active': true,
        },
        {
          'id': 'u1',
          'name': 'recovered',
          'protocol': 'chat_completions',
          'native_model': 'gpt',
          'position': 1,
        },
      ],
    });

    expect(policyModeLabel(selection.mode), '粘性故障转移');
    expect(policyModeLabel(selection.effectiveOrder), '粘性故障转移');
    expect(selection.activeUpstreamId, 'u2');
    expect(selection.candidates.first.active, isTrue);
    expect(selection.candidates.last.active, isFalse);

    final legacy = Selection.fromJson(const {
      'candidates': [
        {'id': 'u1'},
      ],
    });
    expect(legacy.activeUpstreamId, isEmpty);
    expect(legacy.candidates.single.active, isFalse);
    expect(
      Selection.fromJson(const {'active_upstream_id': null}).activeUpstreamId,
      isEmpty,
    );
    expect(Candidate.fromJson(const {'active': null}).active, isFalse);
  });

  test('Policy.mode 直接覆盖十二种调度并共用统一中文标签', () {
    expect(selectionOrders, [
      'failover',
      'round_robin',
      'random',
      'weighted_random',
      'weighted_round_robin',
      'least_inflight',
      'adaptive',
      'quota_aware',
      'cost_first',
      'session_affinity',
      'rule_based',
      'sticky_failover',
    ]);
    expect(policyModeLabel('weighted_round_robin'), '加权轮询');
    expect(policyModeLabel('session_affinity'), '会话亲和');
    expect(policyModeLabel('sticky_failover'), '粘性故障转移');
    expect(policyModeLabel(''), '未知模式');
  });

  test('高级调度配置应用缺省值且只提交当前 mode 与后备链对应对象', () {
    expect(const AdaptiveConfig().toJson(), {
      'min_samples': 3,
      'explore_every': 16,
      'default_output_tokens': 1024,
      'half_life_seconds': 300,
    });
    expect(const AffinityConfig().fallback, 'failover');
    final config = StrategyConfig.fromJson({
      'max_attempts': 3,
      'retry_on': ['transport'],
      'adaptive': {'min_samples': 5},
      'affinity': {
        'headers': ['x-session'],
        'body_paths': ['metadata.session'],
      },
      'cost': {
        'currency': 'USD',
        'default_output_tokens': 512,
        'default_cache_read_tokens': 64,
      },
      'rule': {
        'rules': [
          {
            'name': 'cn-tools',
            'when': [
              {
                'source': 'header',
                'key': 'x-region',
                'op': 'eq',
                'value': 'cn',
              },
            ],
            'where': {
              'regions': ['cn'],
              'capabilities': ['tools'],
              'tags': {'tier': 'gold'},
            },
          },
        ],
        'unmatched': 'all',
        'fallback_order': 'least_inflight',
      },
    });
    expect(config.adaptive!.minSamples, 5);
    expect(config.adaptive!.exploreEvery, 16);
    expect(config.adaptive!.defaultOutputTokens, 1024);
    expect(config.affinity!.fallback, 'failover');
    expect(config.rule!.rules.single.where.tags, {'tier': 'gold'});
    final adaptiveWrite = config.toWriteJson('adaptive');
    expect(adaptiveWrite['adaptive'], {
      'min_samples': 5,
      'explore_every': 16,
      'default_output_tokens': 1024,
      'half_life_seconds': 300,
    });
    expect(adaptiveWrite.containsKey('affinity'), isFalse);
    expect(adaptiveWrite.containsKey('cost'), isFalse);
    expect(adaptiveWrite.containsKey('rule'), isFalse);
    final affinityWrite = config.toWriteJson('session_affinity');
    expect(affinityWrite['affinity'], {
      'headers': ['x-session'],
      'body_paths': ['metadata.session'],
      'fallback': 'failover',
    });
    expect(affinityWrite.containsKey('adaptive'), isFalse);
    expect(config.toWriteJson('cost_first')['cost'], {
      'currency': 'USD',
      'default_output_tokens': 512,
      'default_cache_read_tokens': 64,
    });
    final ruleWrite = config.toWriteJson('rule_based');
    expect(ruleWrite['rule'], config.rule!.toJson());
    expect(ruleWrite.containsKey('adaptive'), isFalse);

    final sessionAdaptiveWrite = StrategyConfig(
      maxAttempts: 3,
      retryOn: const ['transport'],
      adaptive: const AdaptiveConfig(minSamples: 7),
      affinity: const AffinityConfig(fallback: 'adaptive'),
      cost: const CostConfig(currency: 'USD'),
    ).toWriteJson('session_affinity');
    expect(sessionAdaptiveWrite['adaptive']['min_samples'], 7);
    expect(sessionAdaptiveWrite.containsKey('cost'), isFalse);

    final nestedCostWrite = StrategyConfig(
      maxAttempts: 3,
      retryOn: const ['transport'],
      affinity: const AffinityConfig(
        headers: ['x-session'],
        fallback: 'cost_first',
      ),
      cost: const CostConfig(
        currency: 'USD',
        defaultOutputTokens: 512,
        defaultCacheReadTokens: 64,
      ),
      rule: const RuleConfig(
        unmatched: 'all',
        fallbackOrder: 'session_affinity',
      ),
    ).toWriteJson('rule_based');
    expect(nestedCostWrite['affinity']['fallback'], 'cost_first');
    expect(nestedCostWrite['cost']['default_cache_read_tokens'], 64);
    expect(nestedCostWrite['rule']['fallback_order'], 'session_affinity');
    expect(nestedCostWrite.containsKey('adaptive'), isFalse);

    final rejectedFallbackWrite = StrategyConfig(
      maxAttempts: 3,
      retryOn: const ['transport'],
      affinity: const AffinityConfig(fallback: 'cost_first'),
      cost: const CostConfig(currency: 'USD'),
      rule: const RuleConfig(
        unmatched: 'reject',
        fallbackOrder: 'session_affinity',
      ),
    ).toWriteJson('rule_based');
    expect(rejectedFallbackWrite.containsKey('affinity'), isFalse);
    expect(rejectedFallbackWrite.containsKey('cost'), isFalse);
    expect(rejectedFallbackWrite['rule']['fallback_order'], 'session_affinity');

    expect(config.toWriteJson('sticky_failover'), {
      'max_attempts': 3,
      'retry_on': ['transport'],
      'retry_backoff_ms': 0,
    });
  });

  test('routing 兼容旧 JSON 缺省并随编辑草稿完整往返', () {
    final legacy = Upstream.fromJson(upstreamJson(id: 'legacy'));
    expect(legacy.routing.isEmpty, isTrue);
    expect(legacy.routing.pricing.currency, isEmpty);
    expect(legacy.routing.quota.requestsPerMinute, 0);
    final routing = UpstreamRouting.fromJson({
      'pricing': {
        'currency': 'USD',
        'input_micros_per_million': 100,
        'output_micros_per_million': 200,
        'cache_read_micros_per_million': 20,
        'request_micros': 3,
      },
      'quota': {
        'requests_per_minute': 60,
        'tokens_per_minute': 100000,
        'requests_per_day': 1000,
        'tokens_per_day': 2000000,
      },
      'region': 'cn-east-1',
      'compliance': ['gdpr'],
      'capabilities': ['tools', 'vision'],
      'tags': {'tier': 'gold'},
    });
    final upstream = Upstream.fromJson({
      ...upstreamJson(id: 'u1'),
      'routing': routing.toJson(),
    });
    final copied = UpstreamDraft.fromUpstream(upstream);
    expect(copied.routing.region, 'cn-east-1');
    expect(copied.routing.compliance, ['gdpr']);
    expect(copied.routing.capabilities, ['tools', 'vision']);
    expect(
      copied.copyWith(apiKey: 'secret').toWriteJson()['routing'],
      routing.toJson(),
    );
    expect(
      UpstreamDraft(
        name: 'new',
        protocol: 'chat_completions',
        baseUrl: 'https://example.com',
        nativeModel: 'gpt',
        apiKey: 'secret',
      ).toWriteJson()['routing'],
      const UpstreamRouting().toJson(),
    );
  });

  test('成员权重缺省为一、完整写入且 Selection 候选解析调度诊断', () {
    final binding = PolicyUpstreamBinding.fromJson({
      ...policyUpstreamBindingJson(upstreamId: 'u1'),
      'weight': 25,
    });
    expect(binding.weight, 25);
    expect(binding.toWriteJson()['weight'], 25);
    expect(
      PolicyUpstreamBinding.fromJson(
        policyUpstreamBindingJson(upstreamId: 'u1')..remove('weight'),
      ).weight,
      1,
    );
    final selection = Selection.fromJson({
      'seed': 42,
      'matched_rule': 'cn-tools',
      'session_key_found': false,
      'candidates': [
        {
          'id': 'u1',
          'name': 'a',
          'protocol': 'chat_completions',
          'native_model': 'gpt',
          'position': 0,
          'weight': 25,
          'inflight': 2,
          'score': 0.75,
          'reason': 'lowest cost',
        },
      ],
    });
    expect(selection.seed, 42);
    expect(selection.matchedRule, 'cn-tools');
    expect(selection.sessionKeyFound, isFalse);
    expect(selection.candidates.single.weight, 25);
    expect(selection.candidates.single.inflight, 2);
    expect(selection.candidates.single.score, 0.75);
    expect(selection.candidates.single.reason, 'lowest cost');
    expect(Selection.fromJson(const {}).candidates, isEmpty);
    expect(Selection.fromJson(const {}).seed, isNull);
    expect(Candidate.fromJson(const {}).weight, 1);
    expect(Candidate.fromJson(const {}).inflight, isNull);
  });

  test('所有 JSON 列表字段将 null 或缺省规范为空列表', () {
    expect(
      Upstream.fromJson({...upstreamJson(id: 'u1'), 'strip': null}).strip,
      isEmpty,
    );
    expect(StrategyConfig.fromJson(const {'retry_on': null}).retryOn, isEmpty);
    expect(
      Policy.fromJson({...policyJson(), 'upstreams': null}).upstreams,
      isEmpty,
    );
    final selection = Selection.fromJson(const {
      'candidates': null,
      'excluded': null,
    });
    expect(selection.candidates, isEmpty);
    expect(selection.excluded, isEmpty);
    final state = RuntimeState.fromJson(const {
      'policy_ids': null,
      'policy_names': null,
    });
    expect(state.policyIds, isEmpty);
    expect(state.policyNames, isEmpty);
  });

  test('RuntimeState 保存多分组归属与完整用量', () {
    final state = RuntimeState.fromJson({
      'upstream_id': 'u1',
      'upstream_name': 'primary',
      'policy_ids': ['p1', 'p2'],
      'policy_names': ['pool-a', 'pool-b'],
      'enabled': false,
      'has_record': false,
      'cooling': true,
      'cooling_until': '2026-11-28T10:00:00Z',
      'consecutive_failures': 3,
      'inflight': 4,
      'ttft_ms': 125.5,
      'throughput_tps': 88.25,
      'window_usage': {'requests': 12, 'tokens': 3456},
      'usage': {
        'input_tokens': 11,
        'output_tokens': 12,
        'cache_read_tokens': 13,
        'request_count': 14,
      },
    });
    expect(state.policyIds, ['p1', 'p2']);
    expect(state.policyNames, ['pool-a', 'pool-b']);
    expect(state.usage.cacheReadTokens, 13);
    expect(state.usage.requestCount, 14);
    expect(state.inflight, 4);
    expect(state.ttftMs, 125.5);
    expect(state.throughputTps, 88.25);
    expect(state.windowUsage, {'requests': 12, 'tokens': 3456});
    final legacy = RuntimeState.fromJson(const {});
    expect(legacy.inflight, isNull);
    expect(legacy.ttftMs, isNull);
    expect(legacy.throughputTps, isNull);
    expect(legacy.windowUsage, isNull);
  });

  group('策略硬化模型契约（5.6 第 1 条）', () {
    test('AdaptiveConfig half_life_seconds 默认 300 与显式 600 往返', () {
      final defaultAdaptive = AdaptiveConfig.fromJson(const {});
      expect(defaultAdaptive.halfLifeSeconds, 300);
      expect(defaultAdaptive.toJson()['half_life_seconds'], 300);
      final custom = AdaptiveConfig.fromJson(const {'half_life_seconds': 600});
      expect(custom.halfLifeSeconds, 600);
      expect(custom.toJson()['half_life_seconds'], 600);
      expect(
        StrategyConfig.fromJson(const {
          'adaptive': {'half_life_seconds': 600},
        }).toWriteJson('adaptive')['adaptive'],
        containsPair('half_life_seconds', 600),
      );
    });

    test('StrategyConfig retry_backoff_ms 往返一致', () {
      final config = StrategyConfig.fromJson(const {'retry_backoff_ms': 450});
      expect(config.retryBackoffMs, 450);
      expect(config.toWriteJson('failover')['retry_backoff_ms'], 450);
      expect(config.copyWith(retryBackoffMs: 1200).retryBackoffMs, 1200);
      expect(StrategyConfig.fromJson(const {}).retryBackoffMs, 0);
    });

    test('RuleConfig timezone、continue_on_empty 与 percent 及条件数值序列化', () {
      final defaultRule = RuleConfig.fromJson(const {});
      expect(defaultRule.timezone, 'Local');
      expect(defaultRule.continueOnEmpty, isFalse);
      expect(RuleConfig.fromJson(const {'timezone': ''}).timezone, 'Local');
      final customRule = RuleConfig.fromJson(const {
        'timezone': 'Asia/Shanghai',
        'continue_on_empty': true,
        'rules': [
          {
            'name': '灰度早高峰',
            'percent': 30,
            'when': [
              {'source': 'hour', 'op': 'gt', 'value': 8},
              {
                'source': 'weekday',
                'op': 'in',
                'values': ['Monday', 'TUESDAY'],
              },
            ],
          },
        ],
      });
      expect(customRule.timezone, 'Asia/Shanghai');
      expect(customRule.continueOnEmpty, isTrue);
      final roundTrip = RuleConfig.fromJson(customRule.toJson());
      expect(roundTrip.timezone, 'Asia/Shanghai');
      expect(roundTrip.continueOnEmpty, isTrue);
      expect(roundTrip.rules.single.percent, 30);
      expect(roundTrip.rules.single.toJson()['percent'], 30);
      expect(customRule.rules.single.percent, 30);
      expect(
        RuleDefinition.fromJson(const {
          'name': 'r',
          'percent': 75,
        }).toJson()['percent'],
        75,
      );

      final hourCondition = RuleCondition(source: 'hour', op: 'gt', value: '9');
      final hourJson = hourCondition.toJson();
      expect(hourJson['value'], 9);
      expect(hourJson['value'], isA<num>());
      expect(hourJson['value'] is String, isFalse);

      final hourIn = RuleCondition(
        source: 'hour',
        op: 'in',
        values: const ['8', '12', 18],
      ).toJson();
      expect(hourIn['values'], [8, 12, 18]);
      for (final item in hourIn['values'] as List) {
        expect(item, isA<num>());
      }

      final tokensGt = RuleCondition(
        source: 'body',
        key: '/tokens',
        op: 'gt',
        value: '12.5',
      ).toJson();
      expect(tokensGt['value'], 12.5);
      expect(tokensGt['value'], isA<num>());

      final timeGt = RuleCondition(
        source: 'time',
        op: 'gte',
        value: '09:30',
      ).toJson();
      expect(timeGt['value'], '09:30');

      final weekdayEq = RuleCondition(
        source: 'weekday',
        op: 'eq',
        value: 'Monday',
      ).toJson();
      expect(weekdayEq['value'], 'monday');
      final weekdayIn = RuleCondition(
        source: 'weekday',
        op: 'in',
        values: const ['Monday', 'WEDNESDAY'],
      ).toJson();
      expect(weekdayIn['values'], ['monday', 'wednesday']);
    });

    test('PolicyUpstreamBinding 省略 enabled 默认 true', () {
      expect(
        PolicyUpstreamBinding.fromJson(const {'upstream_id': 'u1'}).enabled,
        isTrue,
      );
      expect(
        PolicyUpstreamBinding.fromJson(const {
          'upstream_id': 'u1',
          'enabled': false,
        }).enabled,
        isFalse,
      );
    });

    test('Downstream rpm 与 max_concurrency 缺省 0 且往返一致', () {
      final defaults = Downstream.fromJson(const {
        'id': 'd1',
        'name': 'pub',
        'policy_id': 'p1',
      });
      expect(defaults.rpm, 0);
      expect(defaults.maxConcurrency, 0);
      expect(defaults.toWriteJson()['rpm'], 0);
      expect(defaults.toWriteJson()['max_concurrency'], 0);

      final limited = Downstream.fromJson(const {
        'id': 'd1',
        'name': 'pub',
        'policy_id': 'p1',
        'rpm': 120,
        'max_concurrency': 8,
      });
      expect(limited.rpm, 120);
      expect(limited.maxConcurrency, 8);
      final write = limited.toWriteJson();
      expect(write['rpm'], 120);
      expect(write['max_concurrency'], 8);
      final draft = DownstreamDraft.fromDownstream(limited);
      expect(draft.toWriteJson()['rpm'], 120);
      expect(draft.toWriteJson()['max_concurrency'], 8);
    });

    test('AppSettings toWriteJson 恰含 9 键且 SettingsResponse 解析 log_writer', () {
      final settings = AppSettings.fromJson(const {
        'gateway_key': 'sk-g',
        'cooldown_threshold': 5,
        'cooldown_duration_seconds': 30,
        'response_header_timeout_seconds': 45,
        'stream_idle_timeout_seconds': 180,
        'log_retention_days': 10,
        'capture_bodies': true,
        'upstream_auto_check': false,
        'upstream_check_timeout_seconds': 20,
        'updated_at': '2026-12-24T08:00:00Z',
      });
      expect(settings.streamIdleTimeoutSeconds, 180);
      expect(settings.upstreamAutoCheck, isFalse);
      expect(settings.upstreamCheckTimeoutSeconds, 20);
      final write = settings.toWriteJson();
      expect(write.keys.toSet(), {
        'gateway_key',
        'cooldown_threshold',
        'cooldown_duration_seconds',
        'response_header_timeout_seconds',
        'stream_idle_timeout_seconds',
        'log_retention_days',
        'capture_bodies',
        'upstream_auto_check',
        'upstream_check_timeout_seconds',
      });
      expect(write['upstream_auto_check'], isFalse);
      expect(write['upstream_check_timeout_seconds'], 20);
      expect(write.containsKey('updated_at'), isFalse);
      expect(write.containsKey('log_writer'), isFalse);
      expect(AppSettings.fromJson(const {}).streamIdleTimeoutSeconds, 120);
      expect(AppSettings.fromJson(const {}).upstreamAutoCheck, isTrue);
      expect(AppSettings.fromJson(const {}).upstreamCheckTimeoutSeconds, 15);

      final response = SettingsResponse.fromJson(const {
        'settings': {'gateway_key': 'sk-g'},
        'log_writer': {
          'queued': 3,
          'written': 99,
          'dropped': 7,
          'failed_batches': 2,
        },
      });
      expect(response.logWriter.queued, 3);
      expect(response.logWriter.written, 99);
      expect(response.logWriter.dropped, 7);
      expect(response.logWriter.failedBatches, 2);
      expect(SettingsResponse.fromJson(const {}).logWriter.dropped, 0);
    });

    test('Selection 解析 5.1 A 完整真实结构（含 trace、fallback、reason_label、rank）', () {
      final selection = Selection.fromJson({
        'requirements': {
          'has_images': false,
          'image_count': 0,
          'effort_kind': '',
          'effort_name': '',
        },
        'requirements_satisfied': true,
        'plan_preview': [
          {
            'id': 'u1',
            'name': '上游A',
            'plan_status': 'native',
            'mode': '',
            'effective': '',
            'adjusted': false,
          },
        ],
        'policy_id': '',
        'policy_name': '草稿',
        'mode': 'failover',
        'effective_order': 'failover',
        'max_attempts': 3,
        'offset': 0,
        'seed': 1,
        'active_upstream_id': '',
        'matched_rule': '',
        'session_key_found': false,
        'candidates': [
          {
            'id': 'u1',
            'name': '上游A',
            'protocol': 'chat_completions',
            'native_model': 'm1',
            'position': 0,
            'active': true,
            'weight': 1,
            'inflight': 0,
            'policy_id': '',
            'policy_name': '草稿',
            'rank': 1,
            'score': null,
            'reason': '按成员顺序依次优先，第 1 位',
            'detail': '',
            'explanation': null,
          },
          {
            'id': 'u2',
            'name': '上游B',
            'protocol': 'chat_completions',
            'native_model': 'm1',
            'position': 1,
            'active': false,
            'weight': 1,
            'inflight': 0,
            'policy_id': '',
            'policy_name': '草稿',
            'rank': 2,
            'score': 12.5,
            'reason': '综合评分 12.5，第 2 位',
            'detail': '',
            'explanation': {'score': 12.5, 'note': '加权得分'},
          },
        ],
        'effective_sequence': ['u1', 'u2'],
        'effective_sequence_names': ['上游A', '上游B'],
        'excluded': [
          {
            'upstream_id': 'u3',
            'name': '上游C',
            'policy_id': '',
            'policy_name': '草稿',
            'reason': 'cooling',
            'reason_label': '冷却隔离中（含探针占用）',
            'cooling_until': '2026-12-24T10:00:00Z',
            'detail': '连续失败冷却',
          },
        ],
        'scores': const <String, dynamic>{},
        'fallback': {'used': false, 'order': null, 'reason': null},
        'trace': {
          'schema': 1,
          'truncated': false,
          'route': {
            'downstream': {'id': 'd1', 'name': 'test'},
            'policy': {'id': '', 'name': '草稿', 'mode': 'failover'},
            'retry': {'transport': true, 'statuses': [], 'status_5xx': true},
            'max_attempts': 3,
          },
          'facts': {'protocol': 'chat_completions', 'stream': false},
          'context': {
            'offset': 0,
            'offset_used': false,
            'seed': 1,
            'active_upstream_id': null,
          },
          'attempts': const [],
          'terminal': {
            'reason': 'completed',
            'status': 200,
            'error_code': null,
          },
        },
      });
      expect(selection.effectiveSequence, ['u1', 'u2']);
      expect(selection.effectiveSequenceNames, ['上游A', '上游B']);
      expect(selection.fallback.used, isFalse);
      expect(selection.candidates.first.rank, 1);
      expect(selection.candidates.first.score, isNull);
      expect(selection.candidates.first.reason, '按成员顺序依次优先，第 1 位');
      expect(selection.candidates[1].score, 12.5);
      expect(selection.candidates[1].explanation, isNotNull);
      expect(selection.excluded.first.reasonLabel, '冷却隔离中（含探针占用）');
      expect(
        exclusionReasonLabel(
          selection.excluded.first.reason,
          reasonLabel: selection.excluded.first.reasonLabel,
        ),
        '冷却隔离中（含探针占用）',
      );
      expect(selection.trace, isNotNull);
      expect(selection.trace!.schema, 1);
      expect(selection.selectionError, isNull);

      final fallbackSelection = Selection.fromJson({
        'fallback': {
          'used': true,
          'order': 'failover',
          'reason': 'session_key_not_found',
        },
        'selection_error': 'no_available_upstream',
      });
      expect(fallbackSelection.fallback.used, isTrue);
      expect(fallbackSelection.fallback.order, 'failover');
      expect(fallbackSelection.fallback.reason, 'session_key_not_found');
      expect(fallbackSelection.selectionError, 'no_available_upstream');
    });

    test('PolicyComparisonRow 与 PolicyRevision、PolicyDryRunCompare 解析', () {
      final row = PolicyComparisonRow.fromJson(const {
        'policy_id': 'p1',
        'policy_name': '主分组',
        'mode': 'adaptive',
        'requests': 120,
        'success_rate': 0.983,
        'retry_rate': null,
        'switch_rate': null,
        'ttfb_p50_ms': 120.5,
        'ttfb_p95_ms': null,
        'estimated_cost_micros': 123456.0,
        'currency': 'USD',
        'cache_hit_rate': null,
        'input_tokens': 10000,
        'output_tokens': 2000,
        'cache_read_tokens': 4200,
      });
      expect(row.requests, 120);
      expect(row.successRate, 0.983);
      expect(row.retryRate, isNull);
      expect(row.ttfbP50Ms, 120.5);
      expect(row.ttfbP95Ms, isNull);
      expect(row.estimatedCostMicros, 123456.0);
      expect(row.cacheHitRate, isNull);

      final revision = PolicyRevision.fromJson(const {
        'id': 'rev1',
        'policy_id': 'p1',
        'revision': 3,
        'summary': ['模式由 failover 改为 adaptive'],
        'snapshot': {
          'name': '主分组',
          'mode': 'adaptive',
          'upstreams': [
            {'upstream_id': 'u1', 'enabled': true, 'weight': 1},
          ],
        },
        'created_at': '2026-12-24T08:00:00Z',
      });
      expect(revision.revision, 3);
      expect(revision.summary, ['模式由 failover 改为 adaptive']);
      expect(revision.upstreamCount, 1);

      final compare = PolicyDryRunCompare.fromJson(const {
        'saved': {'policy_name': '主分组', 'mode': 'failover'},
        'draft': {'policy_name': '草稿', 'mode': 'failover'},
        'order_changed': true,
        'first_candidate_changed': true,
        'added': ['u2'],
        'removed': ['u3'],
        'added_names': ['上游B'],
        'removed_names': ['上游C'],
      });
      expect(compare.orderChanged, isTrue);
      expect(compare.firstCandidateChanged, isTrue);
      expect(compare.addedNames, ['上游B']);
      expect(compare.removedIds, ['u3']);
    });
  });

  group('同协议与兼容性检查模型', () {
    test('Policy 解析 protocol 与 protocol_mixed 并支持缺省与 copyWith', () {
      final plain = Policy.fromJson(const {'id': 'p1', 'name': 'pool'});
      expect(plain.protocol, '');
      expect(plain.protocolMixed, isFalse);
      final mixed = Policy.fromJson(const {
        'id': 'p2',
        'name': 'mixed',
        'protocol': '',
        'protocol_mixed': true,
      });
      expect(mixed.protocolMixed, isTrue);
      final copied = mixed.copyWith(
        protocol: 'chat_completions',
        protocolMixed: false,
      );
      expect(copied.protocol, 'chat_completions');
      expect(copied.protocolMixed, isFalse);
    });

    test(
      'UpstreamCompatibilityReport 往返、itemNamed 与 Upstream compat_report 解析',
      () {
        final raw = <String, dynamic>{
          'overall_status': 'partial',
          'checked_at': '2026-12-27T08:00:00Z',
          'duration_ms': 345,
          'protocol': 'chat_completions',
          'endpoint': 'https://u.example.com/v1/chat/completions',
          'http_status': 200,
          'summary': 'native ok, vision failed',
          'source': 'manual',
          'items': [
            {
              'name': 'protocol_endpoint',
              'status': 'pass',
              'http_status': 200,
              'latency_ms': 40,
            },
            {
              'name': 'response_schema',
              'status': 'pass',
              'http_status': 200,
              'latency_ms': 50,
              'detail': 'ok',
            },
            {
              'name': 'vision',
              'status': 'fail',
              'http_status': 400,
              'latency_ms': 12,
              'detail': 'probe failed',
            },
          ],
        };
        final report = UpstreamCompatibilityReport.fromJson(raw);
        expect(report.overallStatus, 'partial');
        expect(report.checkedAt, isNotNull);
        expect(report.durationMs, 345);
        expect(report.source, 'manual');
        expect(report.items, hasLength(3));
        expect(report.itemNamed('vision')!.httpStatus, 400);
        expect(report.itemNamed('missing'), isNull);
        final round = UpstreamCompatibilityReport.fromJson(report.toJson());
        expect(round.toJson(), report.toJson());
        expect(round.checkedAt, report.checkedAt);

        final jsonWithReport = upstreamJson(id: 'u1');
        jsonWithReport['compat_report'] = report.toJson();
        final withReport = Upstream.fromJson(jsonWithReport);
        expect(withReport.compatibilityReport?.overallStatus, 'partial');
        expect(
          withReport.copyWith(compatibilityReport: null).compatibilityReport,
          same(withReport.compatibilityReport),
        );
        expect(
          Upstream.fromJson(upstreamJson(id: 'u2')).compatibilityReport,
          isNull,
        );
      },
    );

    test('AppSettings 新字段 copyWith 往返与缺省值', () {
      final base = AppSettings.fromJson(const {});
      expect(base.upstreamAutoCheck, isTrue);
      expect(base.upstreamCheckTimeoutSeconds, 15);
      final updated = base.copyWith(
        upstreamAutoCheck: false,
        upstreamCheckTimeoutSeconds: 45,
      );
      expect(updated.upstreamAutoCheck, isFalse);
      expect(updated.upstreamCheckTimeoutSeconds, 45);
      expect(updated.toWriteJson()['upstream_auto_check'], isFalse);
      expect(updated.toWriteJson()['upstream_check_timeout_seconds'], 45);
    });
  });
}
