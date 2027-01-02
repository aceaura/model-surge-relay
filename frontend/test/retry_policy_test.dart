import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/dry_run_panel.dart';
import 'package:msr_admin/pages/policy_form.dart';
import 'package:msr_admin/ui/policy_reason_labels.dart';

import 'test_support.dart';

Map<String, dynamic> _bindingJson(String upstreamId) => {
  'upstream_id': upstreamId,
  'position': 0,
  'enabled': true,
  'weight': 1,
  'routing': const {},
  'upstream_name': upstreamId,
};

Future<void> _ensureVisible(WidgetTester tester, Finder finder) async {
  await tester.ensureVisible(finder);
  await tester.pumpAndSettle();
}

Future<void> _tap(WidgetTester tester, Finder finder) async {
  await _ensureVisible(tester, finder);
  await tester.tap(finder);
  await tester.pumpAndSettle();
}

Future<void> _enterText(
  WidgetTester tester,
  Key key,
  String value,
) async {
  final finder = find.byKey(key);
  await _ensureVisible(tester, finder);
  await tester.enterText(finder, value);
  await tester.pumpAndSettle();
}

Future<void> _expandRetryPolicySection(WidgetTester tester) async {
  final title = find.text('细粒度重试与退避（高级）');
  await _tap(tester, title);
  expect(
    find.byKey(const Key('policy-retry-policy-enabled')),
    findsOneWidget,
  );
}

Future<void> _tapSave(WidgetTester tester, {bool edit = false}) async {
  await _tap(
    tester,
    find.widgetWithText(FilledButton, edit ? '保存' : '创建'),
  );
}

void main() {
  test('RetryPolicyConfig 序列化往返、默认值与省略规则', () {
    const legacy = StrategyConfig(maxAttempts: 3);
    expect(legacy.retryPolicy, isNull);
    expect(legacy.toWriteJson('failover').containsKey('retry_policy'), isFalse);

    final parsed = StrategyConfig.fromJson(const {
      'max_attempts': 4,
      'retry_policy': {
        'per_condition_max_retries': {'rate_limit': 1, 'auth': 0},
        'backoff': {
          'initial_ms': 100,
          'max_ms': 2000,
          'multiplier': 1.5,
          'jitter_ratio': 0.25,
        },
        'respect_retry_after': false,
        'max_wait_ms': 9000,
      },
    });
    final rp = parsed.retryPolicy!;
    expect(rp.perConditionMaxRetries, {'rate_limit': 1, 'auth': 0});
    expect(rp.backoff!.initialMs, 100);
    expect(rp.backoff!.multiplier, 1.5);
    expect(rp.backoff!.jitterRatio, 0.25);
    expect(rp.respectRetryAfter, isFalse);
    expect(rp.maxWaitMs, 9000);

    final roundTrip = RetryPolicyConfig.fromJson(rp.toJson());
    expect(roundTrip.toJson(), rp.toJson());
    expect(parsed.toWriteJson('failover')['retry_policy'], rp.toJson());

    final minimal = RetryPolicyConfig.fromJson(const {});
    expect(minimal.maxWaitMs, 5000);
    expect(minimal.toJson(), {'max_wait_ms': 5000});
    final defaultsParsed = RetryPolicyConfig.fromJson(minimal.toJson());
    expect(defaultsParsed.respectRetryAfter, isNull);
    expect(defaultsParsed.backoff, isNull);
  });

  test('retryPolicySummaryLabel 与 condition_max_retries 中文文案', () {
    expect(
      retryReasonLabelZh('condition_max_retries'),
      '已达该类错误的重试次数上限',
    );
    const emptySummary = RetryPolicyConfig();
    expect(
      retryPolicySummaryLabel(emptySummary),
      contains('分类上限：不限'),
    );
    const full = RetryPolicyConfig(
      perConditionMaxRetries: {'rate_limit': 2, 'auth': 0},
      backoff: RetryBackoffConfig(initialMs: 100, maxMs: 800, multiplier: 3),
      respectRetryAfter: false,
      maxWaitMs: 1200,
    );
    final text = retryPolicySummaryLabel(full);
    expect(text, contains('限流 429 ≤ 2 次'));
    expect(text, contains('认证 401/403 ≤ 0 次'));
    expect(text, contains('指数退避 100ms'));
    expect(text, contains('不等待 Retry-After'));
    expect(text, contains('1200ms'));
  });

  test('retryPolicySummaryLabel 覆盖欠费冷却、429 最小冷却与二轮重试开关', () {
    final defaultsLabel = retryPolicySummaryLabel(RetryPolicyConfig());
    expect(defaultsLabel, contains('欠费冷却 1800s'));
    expect(defaultsLabel, contains('429 最小冷却 0s'));
    expect(defaultsLabel, contains('二轮重试开启'));

    final customLabel = retryPolicySummaryLabel(const RetryPolicyConfig(
      billingCooldownSeconds: 60,
      rateLimitCooldownSeconds: 45,
      allowSecondPass: false,
    ));
    expect(customLabel, contains('欠费冷却 60s'));
    expect(customLabel, contains('429 最小冷却 45s'));
    expect(customLabel, contains('二轮重试关闭'));
  });

  testWidgets('默认关闭且折叠；开启后填写完整参数保存到 config.retry_policy', (tester) async {
    final writes = <Map<String, dynamic>>[];
    final dirtyStates = <bool>[];
    final client = fakeClient((request) async {
      if (request.method == 'POST' || request.method == 'PUT') {
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        writes.add(body);
        return http.Response(
          jsonEncode(
            policyJson(
              id: 'p-new',
              name: body['name'] as String,
              mode: body['mode'] as String,
              config: body['config'] as Map<String, dynamic>,
              upstreams: [_bindingJson('u1')],
            ),
          ),
          200,
        );
      }
      return http.Response('{}', 200);
    });

    await pumpPage(
      tester,
      PolicyForm(
        client: client,
        upstreams: [Upstream.fromJson(upstreamJson(id: 'u1', name: '上游A'))],
        onDone: (_) {},
        onDirtyChanged: dirtyStates.add,
      ),
    );

    final switchFinder = find.byKey(
      const Key('policy-retry-policy-enabled'),
    );
    expect(tester.widget<SwitchListTile>(switchFinder).value, isFalse);

    await _tap(tester, find.byKey(const Key('policy-upstream-name-u1')));
    await _expandRetryPolicySection(tester);
    await _tap(tester, switchFinder);
    expect(tester.widget<SwitchListTile>(switchFinder).value, isTrue);

    await _enterText(tester, const Key('policy-retry-limit-rate_limit'), '1');
    await _enterText(tester, const Key('policy-retry-limit-auth'), '0');
    await _enterText(tester, const Key('policy-retry-max-wait-field'), '8000');
    await _tap(
      tester,
      find.byKey(const Key('policy-exponential-backoff')),
    );
    await _enterText(tester, const Key('policy-backoff-initial-field'), '100');
    await _enterText(tester, const Key('policy-backoff-max-field'), '4000');
    await _enterText(tester, const Key('policy-backoff-multiplier-field'), '1.5');
    await _enterText(tester, const Key('policy-backoff-jitter-field'), '0.2');
    await _tap(tester, find.byKey(const Key('policy-respect-retry-after')));

    expect(dirtyStates, contains(true));
    expect(writes, isEmpty);

    await _enterText(tester, const Key('policy-name-field'), '重试策略测试');
    await _tapSave(tester);

    expect(writes, hasLength(1));
    final config = writes.single['config'] as Map<String, dynamic>;
    expect(config['retry_policy'], {
      'per_condition_max_retries': {'rate_limit': 1, 'auth': 0},
      'backoff': {
        'initial_ms': 100,
        'max_ms': 4000,
        'multiplier': 1.5,
        'jitter_ratio': 0.2,
      },
      'respect_retry_after': false,
      'max_wait_ms': 8000,
    });
  });

  testWidgets('未开启 retry_policy 时不写入字段且非法上限被拦截并展示横幅', (tester) async {
    final writes = <Map<String, dynamic>>[];
    final editing = Policy.fromJson(
      policyJson(
        id: 'p1',
        name: '既有策略',
        mode: 'failover',
        config: const {
          'max_attempts': 4,
          'retry_on': ['transport', 'status_429'],
          'retry_backoff_ms': 100,
          'retry_policy': {
            'per_condition_max_retries': {'rate_limit': 2},
            'max_wait_ms': 3000,
          },
        },
        upstreams: [_bindingJson('u1')],
      ),
    );
    final client = fakeClient((request) async {
      if (request.method == 'PUT' || request.method == 'POST') {
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        writes.add(body);
        return http.Response(
          jsonEncode(
            policyJson(
              id: 'p1',
              name: body['name'] as String,
              mode: body['mode'] as String,
              config: body['config'] as Map<String, dynamic>,
              upstreams: [_bindingJson('u1')],
            ),
          ),
          200,
        );
      }
      return http.Response('{}', 200);
    });
    final dirtyStates = <bool>[];
    await pumpPage(
      tester,
      PolicyForm(
        client: client,
        upstreams: [Upstream.fromJson(upstreamJson(id: 'u1', name: '上游A'))],
        editing: editing,
        onDone: (_) {},
        onDirtyChanged: dirtyStates.add,
      ),
    );

    expect(dirtyStates, isEmpty);
    await _expandRetryPolicySection(tester);
    expect(
      tester
          .widget<SwitchListTile>(
            find.byKey(const Key('policy-retry-policy-enabled')),
          )
          .value,
      isTrue,
    );
    expect(
      tester
          .widget<TextFormField>(
            find.byKey(const Key('policy-retry-limit-rate_limit')),
          )
          .controller!
          .text,
      '2',
    );

    // 折叠后触发保存：非法上限仍须被拦截，并在折叠区外显示横幅。
    await _enterText(
      tester,
      const Key('policy-retry-limit-rate_limit'),
      '33',
    );
    await _enterText(tester, const Key('policy-retry-max-wait-field'), '0');
    await _tap(tester, find.text('细粒度重试与退避（高级）'));

    await _tapSave(tester, edit: true);
    expect(writes, isEmpty);
    expect(find.byKey(const Key('policy-retry-policy-error')), findsOneWidget);
    expect(find.text('留空表示不限；或填 0–32 的整数'), findsWidgets);

    // 修正非法值后保存成功；关闭 retry_policy 后省略该字段。
    await _expandRetryPolicySection(tester);
    await _enterText(
      tester,
      const Key('policy-retry-limit-rate_limit'),
      '3',
    );
    await _enterText(tester, const Key('policy-retry-max-wait-field'), '4500');
    await _tapSave(tester, edit: true);
    expect(writes, hasLength(1));
    expect(
      (writes[0]['config'] as Map<String, dynamic>)['retry_policy'],
      {
        'per_condition_max_retries': {'rate_limit': 3},
        'respect_retry_after': true,
        'max_wait_ms': 4500,
      },
    );

    writes.clear();
    await _tap(
      tester,
      find.byKey(const Key('policy-retry-policy-enabled')),
    );
    await _tapSave(tester, edit: true);
    expect(writes, hasLength(1));
    expect(
      (writes.single['config'] as Map<String, dynamic>)
          .containsKey('retry_policy'),
      isFalse,
    );
  });

  testWidgets('指数退避字段越界时被草稿预检拦截', (tester) async {
    final writes = <Map<String, dynamic>>[];
    final client = fakeClient((request) async {
      if (request.method == 'POST') {
        writes.add(jsonDecode(request.body) as Map<String, dynamic>);
      }
      return http.Response(jsonEncode(policyJson()), 200);
    });
    await pumpPage(
      tester,
      PolicyForm(
        client: client,
        upstreams: [Upstream.fromJson(upstreamJson(id: 'u1', name: '上游A'))],
        onDone: (_) {},
      ),
    );
    await _tap(tester, find.byKey(const Key('policy-upstream-name-u1')));
    await _enterText(tester, const Key('policy-name-field'), '退避越界测试');
    await _expandRetryPolicySection(tester);
    await _tap(
      tester,
      find.byKey(const Key('policy-retry-policy-enabled')),
    );
    await _tap(
      tester,
      find.byKey(const Key('policy-exponential-backoff')),
    );
    await _enterText(tester, const Key('policy-backoff-initial-field'), '200');
    await _enterText(tester, const Key('policy-backoff-multiplier-field'), '0.5');
    await _enterText(tester, const Key('policy-backoff-jitter-field'), '1.5');

    await _tapSave(tester);
    expect(writes, isEmpty);
    expect(find.byKey(const Key('policy-retry-policy-error')), findsOneWidget);
    expect(find.text('退避倍率须为 1–10 的数字'), findsWidgets);

    await _enterText(tester, const Key('policy-backoff-multiplier-field'), '2');
    await _enterText(tester, const Key('policy-backoff-jitter-field'), '0.2');
    await _tapSave(tester);
    expect(writes, hasLength(1));
    final rp = (writes.single['config'] as Map<String, dynamic>)['retry_policy']
        as Map<String, dynamic>;
    expect(rp['backoff'], {
      'initial_ms': 200,
      'max_ms': 5000,
      'multiplier': 2.0,
      'jitter_ratio': 0.2,
    });
  });

  testWidgets('dry-run 结果展示 retry_policy 中文摘要', (tester) async {
    final selection = Selection.fromJson(const {
      'policy_id': 'p1',
      'policy_name': '分组A',
      'mode': 'failover',
      'effective_order': 'failover',
      'max_attempts': 3,
      'active_upstream_id': 'u1',
      'requirements_satisfied': true,
      'retry_policy': {
        'per_condition_max_retries': {'rate_limit': 1},
        'max_wait_ms': 5000,
      },
    });
    await pumpPage(
      tester,
      SingleChildScrollView(child: SelectionResultView(selection: selection)),
    );
    expect(find.byKey(const Key('dry-run-retry-policy-summary')), findsOneWidget);
    expect(find.textContaining('限流 429 ≤ 1 次'), findsOneWidget);
    expect(find.textContaining('401/403 零退避'), findsOneWidget);
  });
}
