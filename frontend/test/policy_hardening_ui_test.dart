import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/downstream_form.dart';
import 'package:msr_admin/pages/policies_page.dart';
import 'package:msr_admin/pages/policy_form.dart';
import 'package:msr_admin/pages/request_log_detail.dart';
import 'package:msr_admin/pages/request_logs_browser.dart';
import 'package:msr_admin/pages/settings_page.dart';
import 'package:msr_admin/pages/usage_page.dart';
import 'package:msr_admin/settings_store.dart';
import 'package:msr_admin/theme.dart';

import 'test_support.dart';

http.Response _json(Object body, [int status = 200]) => http.Response(
  jsonEncode(body),
  status,
  headers: const {'content-type': 'application/json; charset=utf-8'},
);

EditableText _editableIn(WidgetTester tester, Key key) =>
    tester.widget<EditableText>(
      find.descendant(of: find.byKey(key), matching: find.byType(EditableText)),
    );

Future<void> _enterIn(WidgetTester tester, Key key, String text) async {
  await tester.enterText(
    find.descendant(of: find.byKey(key), matching: find.byType(EditableText)),
    text,
  );
  await tester.pump();
}

Future<void> _tapVisible(WidgetTester tester, Finder finder) async {
  await tester.ensureVisible(finder);
  await tester.pumpAndSettle();
  await tester.tap(finder);
  await tester.pumpAndSettle();
}

Future<void> _drainToast(WidgetTester tester) async {
  await tester.pump(const Duration(milliseconds: 2600));
  await tester.pump(const Duration(milliseconds: 300));
  await tester.pumpAndSettle();
}

Map<String, dynamic> _traceJson({
  required String mode,
  String policyName = '主分组',
}) => {
  'schema': 1,
  'truncated': false,
  'route': {
    'downstream': {'id': 'd1', 'name': '入口模型'},
    'policy': {'id': 'p1', 'name': policyName, 'mode': mode},
    'retry': {
      'transport': true,
      'statuses': [429],
      'status_5xx': true,
    },
    'max_attempts': 2,
  },
  'facts': const {
    'protocol': 'chat_completions',
    'stream': false,
    'raw_bytes': 120,
    'estimated_input_tokens': 30,
    'declared_output_tokens': 64,
    'session_key_found': false,
  },
  'context': const {
    'offset': 0,
    'offset_used': false,
    'seed': 1,
    'active_upstream_id': null,
  },
  'attempts': const [],
  'terminal': const {'reason': 'completed', 'status': 200, 'error_code': null},
};

Map<String, dynamic> _candidateJson({
  required String id,
  required String name,
  required int rank,
  required String reason,
  required String policyName,
}) => {
  'id': id,
  'name': name,
  'protocol': 'chat_completions',
  'native_model': 'native-$id',
  'position': rank - 1,
  'active': rank == 1,
  'weight': 1,
  'inflight': 0,
  'policy_id': 'p1',
  'policy_name': policyName,
  'rank': rank,
  'score': null,
  'reason': reason,
  'detail': '',
  'explanation': null,
};

Map<String, dynamic> _selectionJson({
  String policyName = '主分组',
  String reasonSuffix = '',
  List<String>? order,
}) {
  final ids = order ?? const ['u1', 'u2'];
  final names = {'u1': '上游A', 'u2': '上游B'};
  final candidates = [
    for (var i = 0; i < ids.length; i++)
      _candidateJson(
        id: ids[i],
        name: names[ids[i]] ?? ids[i],
        rank: i + 1,
        policyName: policyName,
        reason: '按成员顺序依次优先，第 ${i + 1} 位$reasonSuffix',
      ),
  ];
  return {
    'requirements': const {
      'has_images': false,
      'image_count': 0,
      'effort_kind': '',
      'effort_name': '',
    },
    'requirements_satisfied': true,
    'plan_preview': const [],
    'policy_id': 'p1',
    'policy_name': policyName,
    'mode': 'failover',
    'effective_order': 'failover',
    'max_attempts': 2,
    'offset': 0,
    'seed': 1,
    'active_upstream_id': '',
    'matched_rule': '',
    'session_key_found': false,
    'candidates': candidates,
    'effective_sequence': ids,
    'effective_sequence_names': [for (final id in ids) names[id] ?? id],
    'excluded': const [],
    'scores': const {},
    'fallback': const {'used': false, 'order': null, 'reason': null},
    'trace': _traceJson(mode: 'failover', policyName: policyName),
  };
}

Map<String, dynamic> _revisionJson(int revision, String summary) => {
  'id': 'rev-$revision',
  'policy_id': 'p1',
  'revision': revision,
  'summary': [summary],
  'snapshot': {
    'name': '主分组',
    'mode': 'failover',
    'upstreams': const [
      {'upstream_id': 'u1', 'enabled': true, 'weight': 1},
    ],
  },
  'created_at': '2026-12-24T08:00:00Z',
};

List<PolicyUpstreamBinding> _bindings() => [
  for (var i = 0; i < 2; i++)
    PolicyUpstreamBinding.fromJson(
      policyUpstreamBindingJson(
        upstreamId: i == 0 ? 'u1' : 'u2',
        position: i,
        upstream: upstreamJson(
          id: i == 0 ? 'u1' : 'u2',
          name: i == 0 ? '上游A' : '上游B',
        ),
      ),
    ),
];

void main() {
  testWidgets('策略表单草稿试算与改前对比请求不含 id 且展示中文 reason 与对比徽标', (tester) async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      if (request.url.path == '/admin/policies/dry-run') {
        return _json(_selectionJson(policyName: '草稿', reasonSuffix: '（草稿试算）'));
      }
      if (request.url.path == '/admin/policies/dry-run-compare') {
        return _json({
          'saved': _selectionJson(policyName: '主分组'),
          'draft': _selectionJson(policyName: '草稿', order: ['u2', 'u1']),
          'order_changed': true,
          'first_candidate_changed': true,
          'added': ['u2'],
          'removed': ['u3'],
          'added_names': ['上游B'],
          'removed_names': ['上游C'],
        });
      }
      return _json({}, 404);
    });

    final editing = Policy.fromJson(
      policyJson(
        id: 'p1',
        name: '主分组',
        mode: 'failover',
        config: const {
          'max_attempts': 2,
          'retry_on': ['transport'],
        },
        upstreams: [
          for (final binding in _bindings())
            {
              'upstream_id': binding.upstreamId,
              'enabled': binding.enabled,
              'position': binding.position,
              'weight': binding.weight,
              'upstream': upstreamJson(
                id: binding.upstreamId,
                name: binding.upstream.name,
              ),
            },
        ],
      ),
    );
    final upstreams = [
      Upstream.fromJson(upstreamJson(id: 'u1', name: '上游A')),
      Upstream.fromJson(upstreamJson(id: 'u2', name: '上游B')),
    ];

    await pumpPage(
      tester,
      PolicyForm(
        client: client,
        upstreams: upstreams,
        editing: editing,
        onDone: (_) {},
      ),
    );

    await _tapVisible(tester, find.text('草稿试算与改前对比'));
    await _tapVisible(tester, find.byKey(const Key('policy-dry-run-run')));

    final dryRunRequest = requests.singleWhere(
      (r) => r.url.path == '/admin/policies/dry-run',
    );
    expect(dryRunRequest.method, 'POST');
    final dryRunBody = jsonDecode(dryRunRequest.body) as Map<String, dynamic>;
    expect(dryRunBody.keys, containsAll(<String>['policy', 'protocol']));
    expect(dryRunBody['protocol'], isA<String>());
    final policyMap = (dryRunBody['policy'] as Map).cast<String, dynamic>();
    expect(
      policyMap.keys,
      unorderedEquals(<String>[
        'name',
        'note',
        'enabled',
        'mode',
        'config',
        'upstreams',
      ]),
    );
    expect(policyMap.containsKey('id'), isFalse);
    final upstreamItems = policyMap['upstreams'] as List;
    expect(upstreamItems, hasLength(2));
    for (final item in upstreamItems) {
      expect(
        (item as Map).keys,
        unorderedEquals(<String>['upstream_id', 'enabled', 'weight']),
      );
    }
    expect(find.text('按成员顺序依次优先，第 1 位（草稿试算）'), findsWidgets);

    await _tapVisible(tester, find.byKey(const Key('policy-dry-run-compare')));
    final compareRequest = requests.singleWhere(
      (r) => r.url.path == '/admin/policies/dry-run-compare',
    );
    final compareBody = jsonDecode(compareRequest.body) as Map<String, dynamic>;
    expect(compareBody['policy_id'], 'p1');
    expect(
      (compareBody['policy'] as Map).keys,
      unorderedEquals(<String>[
        'name',
        'note',
        'enabled',
        'mode',
        'config',
        'upstreams',
      ]),
    );
    expect(find.text('改前（已保存）'), findsOneWidget);
    expect(find.text('改后（草稿）'), findsOneWidget);
    expect(find.text('顺序已变化'), findsOneWidget);
    expect(find.text('首选已切换'), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('版本历史弹窗展示摘要并在确认回滚后调用接口、刷新表单与提示', (tester) async {
    var rollbackCalls = 0;
    String? rollbackBody;
    var getPolicyCalls = 0;
    final rolledBack = <(String, int)>[];

    final rolledPolicy = policyJson(
      id: 'p1',
      name: '回滚后的分组',
      mode: 'failover',
      config: const {
        'max_attempts': 2,
        'retry_on': ['transport'],
      },
      upstreams: [
        {'upstream_id': 'u1', 'enabled': true, 'position': 0, 'weight': 1},
      ],
    );

    final client = fakeClient((request) async {
      if (request.method == 'GET' &&
          request.url.path == '/admin/policies/p1/revisions') {
        return _json({
          'revisions': [
            _revisionJson(2, '将调度模式调整为故障转移'),
            _revisionJson(1, '初始创建分组'),
          ],
        });
      }
      if (request.method == 'POST' &&
          request.url.path == '/admin/policies/p1/revisions/1/rollback') {
        rollbackCalls++;
        rollbackBody = request.body;
        return _json(rolledPolicy);
      }
      if (request.method == 'GET' && request.url.path == '/admin/policies/p1') {
        getPolicyCalls++;
        return _json(rolledPolicy);
      }
      return _json({}, 404);
    });

    final editing = Policy.fromJson(
      policyJson(
        id: 'p1',
        name: '主分组',
        mode: 'failover',
        upstreams: const [
          {'upstream_id': 'u1', 'enabled': true, 'position': 0, 'weight': 1},
        ],
      ),
    );

    await pumpPage(
      tester,
      PolicyForm(
        client: client,
        upstreams: [Upstream.fromJson(upstreamJson(id: 'u1', name: '上游A'))],
        editing: editing,
        onDone: (_) {},
        onRolledBack: (fresh, revision) =>
            rolledBack.add((fresh.name, revision)),
      ),
    );

    await _tapVisible(tester, find.byKey(const Key('policy-revisions-button')));
    expect(find.text('v2'), findsOneWidget);
    expect(find.text('将调度模式调整为故障转移'), findsOneWidget);
    expect(find.text('v1'), findsOneWidget);
    expect(find.text('初始创建分组'), findsOneWidget);

    await _tapVisible(tester, find.byKey(const Key('policy-rollback-1')));
    expect(find.text('回滚到历史版本'), findsOneWidget);
    expect(find.text('确定将分组回滚到 v1？回滚本身会生成一个新版本记录。'), findsOneWidget);

    await tester.tap(find.text('确认回滚'));
    await tester.pumpAndSettle();

    expect(rollbackCalls, 1);
    expect(jsonDecode(rollbackBody ?? 'null'), const <String, dynamic>{});
    expect(getPolicyCalls, greaterThanOrEqualTo(1));
    expect(rolledBack, [('回滚后的分组', 1)]);
    expect(find.byKey(const Key('policy-revision-item-1')), findsNothing);
    expect(find.text('已回滚到版本 v1'), findsOneWidget);
    expect(tester.takeException(), isNull);

    await _drainToast(tester);
  });

  testWidgets('策略导出保存 JSON、导入版本校验与确认导入白名单刷新', (tester) async {
    var listPolicyCalls = 0;
    Map<String, dynamic>? importPayload;
    final savedFiles = <(String, String)>[];

    final client = fakeClient((request) async {
      if (request.method == 'GET' && request.url.path == '/admin/policies') {
        listPolicyCalls++;
        return _json({
          'policies': [
            policyJson(id: 'p1', name: listPolicyCalls > 1 ? '导入后分组' : '主分组'),
          ],
        });
      }
      if (request.method == 'GET' && request.url.path == '/admin/upstreams') {
        return _json({
          'upstreams': [upstreamJson(id: 'u1')],
        });
      }
      if (request.method == 'GET' &&
          request.url.path == '/admin/policies/export') {
        return _json({
          'version': 1,
          'exported_at': '2026-12-24T08:00:00Z',
          'policies': const [
            {
              'name': '主分组',
              'mode': 'failover',
              'note': '',
              'enabled': true,
              'config': <String, dynamic>{},
              'upstreams': <dynamic>[],
            },
          ],
        });
      }
      if (request.method == 'POST' &&
          request.url.path == '/admin/policies/import') {
        importPayload = jsonDecode(request.body) as Map<String, dynamic>;
        return _json({
          'imported': 1,
          'policies': [policyJson(id: 'p2', name: '导入的新分组')],
        });
      }
      return _json({}, 404);
    });

    await pumpPage(
      tester,
      PoliciesPage(
        client: client,
        onOpenSettings: () {},
        exportSaver: (suggestedName, content) async {
          savedFiles.add((suggestedName, content));
          return 'W:/fake/export.json';
        },
      ),
    );

    await _tapVisible(tester, find.byKey(const Key('policies-export')));
    expect(find.text('导出分组配置'), findsOneWidget);
    await _tapVisible(tester, find.byKey(const Key('policies-export-save')));

    expect(savedFiles, hasLength(1));
    expect(savedFiles.single.$1, 'relay-policies-export.json');
    final exported = jsonDecode(savedFiles.single.$2) as Map<String, dynamic>;
    expect(exported['version'], 1);
    expect(savedFiles.single.$2.contains('api_key'), isFalse);
    expect(find.text('已导出到文件'), findsOneWidget);
    await _drainToast(tester);

    await tester.tap(
      find.descendant(of: find.byType(AlertDialog), matching: find.text('关闭')),
    );
    await tester.pumpAndSettle();

    await _tapVisible(tester, find.byKey(const Key('policies-import')));
    expect(find.text('导入分组配置'), findsOneWidget);

    await _enterIn(
      tester,
      const Key('policies-import-json-field'),
      jsonEncode({'version': 2, 'policies': const []}),
    );
    expect(find.text('JSON 格式不正确或 version 不是 1'), findsOneWidget);
    FilledButton confirmButton() => tester.widget<FilledButton>(
      find.byKey(const Key('policies-import-confirm')),
    );
    expect(confirmButton().onPressed, isNull);

    await _enterIn(
      tester,
      const Key('policies-import-json-field'),
      jsonEncode({
        'version': 1,
        'exported_at': '2026-12-24T08:00:00Z',
        'policies': [
          {'name': '导入的新分组', 'mode': 'failover', 'upstreams': const []},
        ],
        'extra': 'drop-me',
      }),
    );
    expect(confirmButton().onPressed, isNotNull);
    expect(find.text('共 1 个分组'), findsOneWidget);

    final callsBeforeImport = listPolicyCalls;
    await _tapVisible(tester, find.byKey(const Key('policies-import-confirm')));

    expect(importPayload, isNotNull);
    expect(
      importPayload!.keys,
      unorderedEquals(<String>['version', 'exported_at', 'policies']),
    );
    expect(importPayload!['version'], 1);
    expect(find.byKey(const Key('policies-import-json-field')), findsNothing);
    expect(find.text('成功导入 1 个分组'), findsOneWidget);
    expect(listPolicyCalls, greaterThan(callsBeforeImport));
    expect(find.text('导入后分组'), findsWidgets);
    expect(tester.takeException(), isNull);

    await _drainToast(tester);
  });

  testWidgets('策略启停 409 弹窗列出引用下游且开关保持启用', (tester) async {
    var putAttempts = 0;
    final listJson = policyJson(
      id: 'p1',
      name: '主分组',
      enabled: true,
      upstreams: [
        {'upstream_id': 'u1', 'enabled': true, 'position': 0, 'weight': 1},
      ],
    );
    final client = fakeClient((request) async {
      if (request.method == 'GET' && request.url.path == '/admin/policies') {
        return _json({
          'policies': [listJson],
        });
      }
      if (request.method == 'GET' && request.url.path == '/admin/upstreams') {
        return _json({
          'upstreams': [upstreamJson(id: 'u1')],
        });
      }
      if (request.method == 'GET' && request.url.path == '/admin/policies/p1') {
        return _json(listJson);
      }
      if (request.method == 'PUT' && request.url.path == '/admin/policies/p1') {
        putAttempts++;
        return _json({
          'error': {
            'code': 'conflict',
            'message': '分组仍被启用中的下游引用',
            'retryable': false,
            'details': {
              'downstreams': [
                {'id': 'd1', 'name': '生产下游A'},
                {'id': 'd2', 'name': '生产下游B'},
              ],
            },
          },
        }, 409);
      }
      if (request.url.path == '/admin/downstreams') {
        return _json({'downstreams': const []});
      }
      return _json({}, 404);
    });

    await pumpPage(tester, PoliciesPage(client: client, onOpenSettings: () {}));

    final switchFinder = find.byKey(const Key('policy-toggle-p1'));
    expect(switchFinder, findsOneWidget);
    expect(tester.widget<Switch>(switchFinder).value, isTrue);

    await tester.ensureVisible(switchFinder);
    await tester.pumpAndSettle();
    await tester.tap(switchFinder);
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 400));

    expect(putAttempts, 1);
    expect(find.text('无法停用分组'), findsOneWidget);
    expect(find.text('生产下游A'), findsOneWidget);
    expect(find.text('生产下游B'), findsOneWidget);

    await tester.tap(find.text('知道了'));
    await tester.pumpAndSettle();
    expect(switchFinder, findsOneWidget);
    expect(tester.widget<Switch>(switchFinder).value, isTrue);
    expect(tester.takeException(), isNull);
  });

  testWidgets('下游表单 RPM 与并发范围校验、提交载荷与停用分组下拉标签', (tester) async {
    final postBodies = <Map<String, dynamic>>[];
    final client = fakeClient((request) async {
      if (request.method == 'POST' &&
          request.url.path == '/admin/downstreams') {
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        postBodies.add(body);
        return _json({
          ...downstreamJson(
            id: 'd-new',
            name: body['name'] as String? ?? 'my-model',
            policyId: body['policy_id'] as String? ?? 'p1',
          ),
          'rpm': body['rpm'],
          'max_concurrency': body['max_concurrency'],
        });
      }
      return _json({}, 404);
    });

    final policies = [
      Policy.fromJson(policyJson(id: 'p1', name: '启用分组', enabled: true)),
      Policy.fromJson(policyJson(id: 'p2', name: '停用分组', enabled: false)),
    ];

    await pumpPage(
      tester,
      DownstreamForm(client: client, policies: policies, onDone: (_) {}),
    );

    await _tapVisible(tester, find.byKey(const Key('downstream-policy-field')));
    expect(find.text('停用分组（已停用）'), findsOneWidget);
    await tester.tap(find.text('启用分组'));
    await tester.pumpAndSettle();
    expect(find.text('停用分组（已停用）'), findsNothing);

    await _enterIn(tester, const Key('downstream-name-field'), 'my-model');
    final submitButton = find.widgetWithText(FilledButton, '创建');

    await _enterIn(tester, const Key('downstream-rpm-field'), '-1');
    await _tapVisible(tester, submitButton);
    expect(find.text('RPM 限速必须是 0–1000000 的整数（0 为不限）'), findsOneWidget);
    expect(postBodies, isEmpty);

    await _enterIn(tester, const Key('downstream-rpm-field'), '1000001');
    await _tapVisible(tester, submitButton);
    expect(find.text('RPM 限速必须是 0–1000000 的整数（0 为不限）'), findsOneWidget);
    expect(postBodies, isEmpty);

    await _enterIn(tester, const Key('downstream-rpm-field'), '60');
    await _enterIn(tester, const Key('downstream-max-concurrency-field'), '5');
    await _tapVisible(tester, submitButton);

    expect(postBodies, hasLength(1));
    expect(postBodies.single['rpm'], 60);
    expect(postBodies.single['max_concurrency'], 5);
    expect(postBodies.single['policy_id'], 'p1');
    expect(postBodies.single['name'], 'my-model');
    expect(
      _editableIn(tester, const Key('downstream-rpm-field')).controller.text,
      '60',
    );
    expect(tester.takeException(), isNull);
  });

  testWidgets('用量页分组效果横比展示格式化百分比成本与空值占位且无溢出', (tester) async {
    final client = fakeClient((request) async {
      switch (request.url.path) {
        case '/admin/usage/policy-comparison':
          return _json({
            'rows': [
              {
                'policy_id': 'p1',
                'policy_name': '主分组',
                'mode': 'adaptive',
                'requests': 40,
                'success_rate': 0.983,
                'retry_rate': 0.1,
                'switch_rate': 0.05,
                'ttfb_p50_ms': 120.4,
                'ttfb_p95_ms': 350.6,
                'estimated_cost_micros': 123500,
                'currency': 'USD',
                'cache_hit_rate': 0.5,
                'input_tokens': 1000,
                'output_tokens': 200,
                'cache_read_tokens': 50,
              },
              {
                'policy_id': 'p2',
                'policy_name': '备用分组',
                'mode': 'failover',
                'requests': 0,
                'success_rate': null,
                'retry_rate': null,
                'switch_rate': null,
                'ttfb_p50_ms': null,
                'ttfb_p95_ms': null,
                'estimated_cost_micros': 0,
                'currency': '',
                'cache_hit_rate': null,
                'input_tokens': 0,
                'output_tokens': 0,
                'cache_read_tokens': 0,
              },
            ],
          });
        case '/admin/downstreams':
          return _json({'downstreams': const []});
        case '/admin/policies':
          return _json({'policies': const []});
        case '/admin/upstreams':
          return _json({'upstreams': const []});
        case '/admin/usage/summary':
          return _json({
            'total_tokens': 1200,
            'requests': 40,
            'success_rate': 0.5,
            'input_tokens': 1000,
            'output_tokens': 200,
            'cache_read_tokens': 50,
            'cache_hit_rate': 0.5,
            'avg_ttfb_ms': 120.4,
            'retry_rate': 0.1,
          });
        case '/admin/usage/trend':
          return _json({'bucket': 'hour', 'points': const []});
        case '/admin/usage/breakdown':
          return _json({'by': 'downstream', 'rows': const []});
        default:
          return _json({});
      }
    });

    await pumpPage(
      tester,
      UsagePage(
        client: client,
        onOpenSettings: () {},
        onOpenLogs: (_) {},
        timezoneLoader: () async => 'UTC',
      ),
    );

    expect(find.text('分组效果横比'), findsOneWidget);
    expect(find.text('主分组'), findsWidgets);
    expect(find.text('备用分组'), findsOneWidget);
    expect(find.text('98.3%'), findsOneWidget);
    expect(find.text('\$0.1235'), findsOneWidget);
    expect(find.text('120 / 351 ms'), findsOneWidget);
    expect(find.text('—'), findsWidgets);
    expect(tester.takeException(), isNull);
  });

  testWidgets('日志列表 upstream_error(200) 显示异常标签且详情展示中文名、429 与断流原因', (
    tester,
  ) async {
    const chosenId = 'u-uuid-1-9f8e-4b2c-8d3a-0123456789ab';
    final summaryJson = <String, dynamic>{
      'id': 'req-int-1',
      'created_at': '2026-12-19T10:20:00Z',
      'source': 'gateway',
      'protocol': 'chat_completions',
      'downstream_id': 'd1',
      'downstream_name': '入口模型',
      'policy_id': 'p1',
      'policy_name': '主分组',
      'mode': 'failover',
      'upstream_id': chosenId,
      'upstream_name': '真实上游甲',
      'attempts': 1,
      'status': 200,
      'status_class': 'upstream_error',
      'error_code': 'response_interrupted',
      'stream': true,
      'ttfb_ms': 120,
      'duration_ms': 860,
      'input_tokens': 10,
      'output_tokens': 0,
      'cache_read_tokens': 0,
    };
    final client = fakeClient((request) async {
      switch (request.url.path) {
        case '/admin/downstreams':
          return _json({'downstreams': const []});
        case '/admin/policies':
          return _json({'policies': const []});
        case '/admin/upstreams':
          return _json({'upstreams': const []});
        case '/admin/logs/requests':
          return _json({
            'items': [summaryJson],
            'next_cursor': null,
          });
        default:
          return _json({}, 404);
      }
    });

    await pumpPage(tester, RequestLogsBrowser(client: client));
    final statusText = find.text('上游异常 (200)');
    expect(statusText, findsOneWidget);
    final statusWidget = tester.widget<Text>(statusText);
    final context = tester.element(statusText);
    expect(statusWidget.style?.color, Theme.of(context).colorScheme.error);
    expect(statusWidget.style?.color, isNot(context.tokens.success));

    final detailJson = <String, dynamic>{
      ...summaryJson,
      'trace': {
        'schema': 1,
        'truncated': false,
        'route': {
          'downstream': {'id': 'd1', 'name': '入口模型'},
          'policy': {'id': 'p1', 'name': '主分组', 'mode': 'failover'},
          'retry': {
            'transport': true,
            'statuses': [429],
            'status_5xx': true,
          },
          'max_attempts': 2,
        },
        'facts': const {
          'protocol': 'chat_completions',
          'stream': true,
          'raw_bytes': 120,
          'estimated_input_tokens': 30,
          'declared_output_tokens': 64,
          'session_key_found': false,
        },
        'context': const {
          'offset': 0,
          'offset_used': false,
          'seed': 1,
          'active_upstream_id': null,
        },
        'attempts': [
          {
            'seq': 1,
            'selection': {
              'matched_rule': null,
              'rule_index': null,
              'fallback': const {'used': false, 'order': null, 'reason': null},
              'session_hit': false,
              'candidates': [
                {
                  'rank': 1,
                  'upstream_id': chosenId,
                  'name': '真实上游甲',
                  'position': 0,
                  'weight': 1,
                  'inflight': 0,
                  'explain': const {'note': '按成员顺序优先'},
                },
              ],
              'excluded': const [],
            },
            'chosen': chosenId,
            'outcome': {
              'started_at': '2026-12-19T10:20:00Z',
              'ttfb_ms': 120,
              'duration_ms': 500,
              'status': 429,
              'error_kind': 'upstream_status',
              'committed': false,
              'cooled': false,
              'retry': {'decision': 'retry', 'reason': 'status_429'},
            },
          },
        ],
        'terminal': {
          'reason': 'upstream_error',
          'status': 200,
          'error_code': 'response_interrupted',
        },
      },
      'attempts': [
        {
          'request_id': 'req-int-1',
          'seq': 1,
          'upstream_id': chosenId,
          'upstream_name': '真实上游甲',
          'status': 429,
          'duration_ms': 500,
        },
      ],
      'request_body': null,
      'response_body': null,
    };

    await pumpPage(
      tester,
      Align(
        alignment: Alignment.topLeft,
        child: SizedBox(
          width: 900,
          height: 800,
          child: RequestTraceTimeline(
            detail: RequestLogDetail.fromJson(detailJson),
          ),
        ),
      ),
    );

    expect(tester.takeException(), isNull);
    expect(find.text('选择 真实上游甲'), findsOneWidget);
    expect(find.text('选择 $chosenId'), findsNothing);
    expect(find.text('切换上游 · HTTP 429 切换'), findsOneWidget);

    await tester.dragUntilVisible(
      find.text('最终结果'),
      find.byKey(const Key('request-trace-timeline')),
      const Offset(0, -200),
    );
    await tester.pumpAndSettle();
    expect(find.text('上游错误（含断流）'), findsOneWidget);
    expect(find.text('上游断流（响应中断）（response_interrupted）'), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('设置页流空闲超时初值与日志写入器警告展示及 9 字段提交契约', (tester) async {
    final putBodies = <Map<String, dynamic>>[];
    final client = fakeClient((request) async {
      if (request.method == 'GET' && request.url.path == '/admin/settings') {
        return _json({
          'settings': {
            'gateway_key': 'sk-original',
            'cooldown_threshold': 3,
            'cooldown_duration_seconds': 60,
            'response_header_timeout_seconds': 60,
            'stream_idle_timeout_seconds': 150,
            'log_retention_days': 7,
            'capture_bodies': false,
            'updated_at': '2026-12-24T08:00:00Z',
          },
          'env': const [],
          'derived': const {
            'gateway_listen': ':12347',
            'admin_listen': ':12346',
            'redis': {'enabled': true, 'cache_ttl_seconds': 300},
          },
          'log_writer': const {
            'queued': 1,
            'written': 100,
            'dropped': 7,
            'failed_batches': 2,
          },
        });
      }
      if (request.method == 'PUT' && request.url.path == '/admin/settings') {
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        putBodies.add(body);
        return _json({
          'settings': {...body, 'updated_at': '2027-01-02T03:04:05Z'},
        });
      }
      return _json({}, 404);
    });

    await pumpPage(
      tester,
      SettingsPage(
        initial: const Settings(
          baseUrl: 'http://relay.test',
          adminKey: 'admin-secret',
        ),
        client: client,
        onSaved: (_) async {},
        embedded: true,
      ),
    );

    await _tapVisible(tester, find.text('健康与超时'));

    final streamField = tester.widget<TextField>(
      find.byKey(const Key('settings-stream-idle-timeout-field')),
    );
    expect(streamField.controller!.text, '150');
    expect(find.text('流空闲超时（秒）'), findsOneWidget);

    await tester.ensureVisible(
      find.byKey(const Key('settings-log-writer-card')),
    );
    await tester.pumpAndSettle();
    expect(find.text('请求日志写入器'), findsOneWidget);
    expect(find.text('已丢弃'), findsOneWidget);
    expect(find.text('累计写入'), findsOneWidget);
    expect(find.text('失败批次'), findsOneWidget);
    expect(find.text('日志队列已满或写入阻塞，已丢弃 7 条请求日志'), findsOneWidget);
    expect(find.text('有 2 个日志批次落库失败'), findsOneWidget);
    expect(find.textContaining('MSR_PG_MAX_CONNS'), findsOneWidget);

    TextField streamTextField() => tester.widget<TextField>(
      find.byKey(const Key('settings-stream-idle-timeout-field')),
    );
    FilledButton applyButton() => tester.widget<FilledButton>(
      find.byKey(const Key('settings-apply-button')),
    );

    await _enterIn(
      tester,
      const Key('settings-stream-idle-timeout-field'),
      '3',
    );
    expect(streamTextField().decoration?.errorText, '请输入 5–3600 的整数');
    expect(applyButton().onPressed, isNull);
    expect(putBodies, isEmpty);

    await _enterIn(
      tester,
      const Key('settings-stream-idle-timeout-field'),
      '180',
    );
    expect(streamTextField().decoration?.errorText, isNull);
    expect(applyButton().onPressed, isNotNull);

    await _tapVisible(tester, find.byKey(const Key('settings-apply-button')));

    expect(putBodies, hasLength(1));
    final body = putBodies.single;
    expect(
      body.keys,
      unorderedEquals(<String>[
        'gateway_key',
        'cooldown_threshold',
        'cooldown_duration_seconds',
        'response_header_timeout_seconds',
        'stream_idle_timeout_seconds',
        'log_retention_days',
        'capture_bodies',
        'upstream_auto_check',
        'upstream_check_timeout_seconds',
      ]),
    );
    expect(body.containsKey('updated_at'), isFalse);
    expect(body.containsKey('log_writer'), isFalse);
    expect(body['stream_idle_timeout_seconds'], 180);
    expect(body['stream_idle_timeout_seconds'], isA<int>());
    expect(find.text('配置已应用并即时生效'), findsOneWidget);
    expect(tester.takeException(), isNull);

    await _drainToast(tester);
  });
}
