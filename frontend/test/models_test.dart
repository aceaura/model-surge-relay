import 'package:flutter_test/flutter_test.dart';
import 'package:msr_admin/models.dart';

import 'test_support.dart';

void main() {
  test('Policy 与 Downstream 解析策略摘要和单策略引用', () {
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
    expect(policy.custom, isNull);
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
      'efforts': [null, {'name': 'low', 'value': 'high'}],
      'effort_budgets': {'low': 1024.0, 'bad': '4096'},
    });
    expect(malformed.efforts, [
      const EffortEntry(name: 'low', value: 'high'),
    ]);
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
      protocol: 'openai_chat',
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
    expect(
      Logo.fromJson(const {'kind': 'unknown'}).toWriteJson(),
      {'kind': 'default'},
    );

    const builtin = Logo(kind: 'builtin', vendor: 'openai');
    expect(Logo.fromJson(builtin.toWriteJson()), builtin);
    expect(builtin.toWriteJson(), {'kind': 'builtin', 'vendor': 'openai'});
    expect(builtin.copyWith(vendor: 'gemini').vendor, 'gemini');

    const custom = Logo(
      kind: 'custom',
      data: 'aGVsbG8=',
      mime: 'image/png',
    );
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
      protocol: 'openai_chat',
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

  test('custom 支持缺省、null 与完整值，固定模式提交时缺省', () {
    expect(Policy.fromJson(policyJson()).custom, isNull);
    expect(Policy.fromJson({...policyJson(), 'custom': null}).custom, isNull);

    final custom = CustomStrategy.fromJson({
      'order': 'round_robin',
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
    expect(custom.order, 'round_robin');
    expect(custom.maxAttempts, 6);
    expect(custom.retryOn, retryConditions);
    expect(custom.toWriteJson(), {
      'order': 'round_robin',
      'max_attempts': 6,
      'retry_on': retryConditions,
    });

    final draft = PolicyDraft(
      id: 'p1',
      name: 'pool',
      mode: 'custom',
      custom: custom,
    );
    expect(draft.toWriteJson()['custom'], custom.toWriteJson());
    expect(
      draft.copyWith(mode: 'failover').toWriteJson().containsKey('custom'),
      isFalse,
    );
    expect(
      draft.copyWith(mode: 'round_robin').toWriteJson().containsKey('custom'),
      isFalse,
    );
  });

  test('Policy 聚合写契约保留成员顺序且只提交 ID 与成员启停', () {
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
      {'upstream_id': 'u2', 'enabled': false},
      {'upstream_id': 'u1', 'enabled': false},
    ]);
    expect((write['upstreams'] as List).first.containsKey('position'), isFalse);
    expect(write.containsKey('custom'), isFalse);
  });

  test('Selection 解析 dry-run 策略元数据、候选顺序与排除原因', () {
    final selection = Selection.fromJson({
      'policy_id': 'p1',
      'policy_name': 'pool',
      'mode': 'custom',
      'effective_order': 'round_robin',
      'max_attempts': 3,
      'offset': 8,
      'candidates': [
        {
          'id': 'u1',
          'name': 'a',
          'protocol': 'openai_chat',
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
    expect(selection.mode, 'custom');
    expect(selection.effectiveOrder, 'round_robin');
    expect(selection.maxAttempts, 3);
    expect(selection.offset, 8);
    expect(selection.candidates.single.policyName, 'pool');
    expect(selection.candidates.single.position, 2);
    expect(selection.excluded.single.policyName, 'pool');
    expect(exclusionReasonLabel(selection.excluded.single.reason), '策略已禁用');
  });

  test('所有 JSON 列表字段将 null 或缺省规范为空列表', () {
    expect(
      Upstream.fromJson({...upstreamJson(id: 'u1'), 'strip': null}).strip,
      isEmpty,
    );
    expect(CustomStrategy.fromJson(const {'retry_on': null}).retryOn, isEmpty);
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

  test('RuntimeState 保存多策略归属与完整用量', () {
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
  });
}
