import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/dry_run_panel.dart';
import 'package:msr_admin/theme.dart';

import 'test_support.dart';

Map<String, dynamic> _traceJson({
  int offset = 0,
  String reason = 'completed',
  String? errorCode,
  int status = 200,
  List<Map<String, dynamic>>? attempts,
}) => {
  'schema': 1,
  'truncated': false,
  'route': {
    'downstream': {'id': 'd1', 'name': 'client'},
    'policy': {'id': 'p1', 'name': 'Main pool', 'mode': 'round_robin'},
    'retry': {
      'transport': true,
      'statuses': [429],
      'status_5xx': true,
    },
    'max_attempts': 3,
  },
  'facts': {
    'protocol': 'openai_chat',
    'stream': false,
    'raw_bytes': 128,
    'estimated_input_tokens': 32,
    'declared_output_tokens': 64,
    'session_key_found': false,
  },
  'context': {
    'offset': offset,
    'offset_used': false,
    'seed': 42,
    'active_upstream_id': null,
  },
  'attempts': attempts ?? const [],
  'terminal': {'reason': reason, 'status': status, 'error_code': errorCode},
};

Map<String, dynamic> _candidateJson({
  required String id,
  required String name,
  required String nativeModel,
  required int position,
  required int upstreamPosition,
  required int rank,
  required String reason,
  double? score,
  bool active = false,
  int weight = 1,
  int inflight = 0,
  String policyName = 'Main pool',
  Map<String, dynamic>? explanation,
}) => {
  'id': id,
  'name': name,
  'protocol': 'openai_responses',
  'native_model': nativeModel,
  'position': position,
  'policy_id': 'p1',
  'policy_name': policyName,
  'upstream_position': upstreamPosition,
  'active': active,
  'weight': weight,
  'inflight': inflight,
  'rank': rank,
  'score': score,
  'reason': reason,
  'detail': '',
  'explanation': explanation,
};

Map<String, dynamic> _selection({
  int offset = 8,
  bool diagnostics = false,
  bool sticky = false,
}) => {
  'requirements': {
    'has_images': false,
    'image_count': 0,
    'effort_kind': '',
    'effort_name': '',
  },
  'requirements_satisfied': true,
  'plan_preview': [
    {
      'id': 'u2',
      'name': 'Backup',
      'plan_status': 'native',
      'mode': '',
      'effective': '',
      'adjusted': false,
    },
  ],
  'policy_id': 'p1',
  'policy_name': 'Main pool',
  'mode': sticky ? 'sticky_failover' : 'round_robin',
  'effective_order': sticky ? 'sticky_failover' : 'round_robin',
  'max_attempts': 3,
  'offset': offset,
  if (sticky) 'active_upstream_id': 'u2',
  'seed': diagnostics ? 42 : null,
  'matched_rule': diagnostics ? 'cn-tools' : null,
  'session_key_found': diagnostics ? true : null,
  'candidates': [
    _candidateJson(
      id: 'u2',
      name: 'Backup',
      nativeModel: 'gpt-5',
      position: 1,
      upstreamPosition: 2,
      rank: 1,
      active: sticky,
      weight: diagnostics ? 25 : 1,
      inflight: diagnostics ? 2 : 0,
      score: diagnostics ? 0.75 : null,
      reason: diagnostics ? '综合评分 0.75，第 1 位' : '按轮询游标顺序优先，第 1 位',
      explanation: diagnostics ? const {'score': 0.75, 'note': '综合评分最高'} : null,
    ),
    _candidateJson(
      id: 'u1',
      name: 'Primary',
      nativeModel: 'gpt-4',
      position: 0,
      upstreamPosition: 1,
      rank: 2,
      reason: '按轮询游标顺序其次，第 2 位',
    ),
  ],
  'effective_sequence': ['u2', 'u1'],
  'effective_sequence_names': ['Backup', 'Primary'],
  'excluded': [
    {
      'upstream_id': 'u3',
      'name': 'Anthropic only',
      'policy_id': 'p1',
      'policy_name': 'Main pool',
      'reason': 'protocol_mismatch',
      'reason_label': '协议不匹配（仅同协议转发）',
    },
    {
      'upstream_id': 'u4',
      'name': 'Cooling',
      'policy_id': 'p1',
      'policy_name': 'Main pool',
      'reason': 'cooling',
      'reason_label': '冷却隔离中（含探针占用）',
      'cooling_until': '2026-12-24T10:00:00Z',
    },
    {
      'upstream_id': 'u5',
      'name': 'Disabled policy',
      'policy_id': 'p2',
      'policy_name': 'Disabled pool',
      'reason': 'policy_disabled',
      'reason_label': '分组已停用',
    },
    {
      'upstream_id': 'u6',
      'name': 'Disabled member',
      'policy_id': 'p1',
      'policy_name': 'Main pool',
      'reason': 'binding_disabled',
      'reason_label': '成员绑定已停用',
    },
  ],
  'scores': const <String, dynamic>{},
  'fallback': {'used': false, 'order': null, 'reason': null},
  'trace': _traceJson(offset: offset),
};

http.Response _jsonResponse(Object body, [int status = 200]) => http.Response(
  jsonEncode(body),
  status,
  headers: const {'content-type': 'application/json; charset=utf-8'},
);

Finder _jsonInput(Key key) =>
    find.descendant(of: find.byKey(key), matching: find.byType(TextField));

Future<void> _enter(WidgetTester tester, Finder finder, String value) async {
  await tester.ensureVisible(finder);
  await tester.enterText(finder, value);
  await tester.pump();
}

void main() {
  testWidgets('dry-run 展示分组、有效顺序、上限、偏移、候选与排除原因', (tester) async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      return _jsonResponse(_selection());
    });
    await pumpPage(tester, DryRunPanel(client: client, downstreamId: 'd1'));

    await tester.tap(find.byKey(const Key('dry-run-protocol-field')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('OpenAI Responses'));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('dry-run-run')));
    await tester.pumpAndSettle();

    expect(requests.single.method, 'POST');
    expect(requests.single.url.path, '/admin/downstreams/d1/dry-run');
    expect(jsonDecode(requests.single.body), {'protocol': 'openai_responses'});
    expect(find.textContaining('分组 Main pool'), findsOneWidget);
    expect(find.text('轮询'), findsWidgets);
    expect(find.textContaining('实际顺序'), findsOneWidget);
    expect(find.textContaining('尝试上限'), findsOneWidget);
    expect(find.textContaining('3 次'), findsOneWidget);
    expect(find.textContaining('本次偏移'), findsOneWidget);
    expect(find.textContaining('8'), findsWidgets);
    expect(find.text('分组 ID：p1'), findsOneWidget);
    expect(find.textContaining('生效顺序：1. Backup'), findsOneWidget);
    expect(find.text('Main pool / Backup'), findsOneWidget);
    expect(find.text('Main pool / Primary'), findsOneWidget);
    expect(find.textContaining('gpt-5'), findsOneWidget);
    expect(find.textContaining('成员位置 2'), findsOneWidget);
    expect(find.text('Main pool / Anthropic only'), findsOneWidget);
    expect(find.text('协议不匹配（仅同协议转发）'), findsOneWidget);
    expect(find.text('冷却隔离中（含探针占用）'), findsOneWidget);
    expect(find.text('分组已停用'), findsOneWidget);
    expect(find.text('成员绑定已停用'), findsOneWidget);
    expect(find.textContaining('不访问真实上游'), findsOneWidget);
    expect(find.textContaining('不写运行态'), findsOneWidget);
    expect(find.textContaining('不推进轮询游标'), findsOneWidget);
    expect(find.textContaining('组优先级'), findsNothing);
  });

  testWidgets('sticky_failover dry-run 显示当前活动与候选活动首选标签', (tester) async {
    final client = fakeClient(
      (_) async => _jsonResponse(_selection(sticky: true)),
    );
    await pumpPage(tester, DryRunPanel(client: client, downstreamId: 'd1'));

    await tester.tap(find.byKey(const Key('dry-run-run')));
    await tester.pumpAndSettle();

    expect(find.text('粘性故障转移'), findsWidgets);
    expect(find.text('当前活动'), findsOneWidget);
    expect(find.byTooltip('当前活动上游：u2'), findsOneWidget);
    expect(find.text('活动首选'), findsOneWidget);
    expect(find.text('Main pool / Backup'), findsOneWidget);
    expect(find.text('Main pool / Primary'), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('示例 headers/body/seed 参与请求且诊断完整展示、不回显示例内容', (tester) async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      return _jsonResponse(_selection(diagnostics: true));
    });
    await pumpPage(tester, DryRunPanel(client: client, downstreamId: 'd1'));
    await _enter(
      tester,
      _jsonInput(const Key('dry-run-headers-field')),
      '{"x-session":"session-draft"}',
    );
    await _enter(
      tester,
      _jsonInput(const Key('dry-run-body-field')),
      '{"metadata":{"tenant":"body-draft"}}',
    );
    await _enter(tester, find.byKey(const Key('dry-run-seed-field')), '42');
    await tester.ensureVisible(find.byKey(const Key('dry-run-run')));
    await tester.tap(find.byKey(const Key('dry-run-run')));
    await tester.pumpAndSettle();
    expect(jsonDecode(requests.single.body), {
      'protocol': 'openai_chat',
      'headers': {'x-session': 'session-draft'},
      'body': {
        'metadata': {'tenant': 'body-draft'},
      },
      'seed': 42,
    });
    expect(find.textContaining('随机 seed'), findsWidgets);
    expect(find.textContaining('42'), findsWidgets);
    expect(find.textContaining('命中规则'), findsOneWidget);
    expect(find.textContaining('cn-tools'), findsOneWidget);
    expect(find.textContaining('找到会话键'), findsOneWidget);
    expect(find.textContaining('是'), findsWidgets);
    expect(find.textContaining('权重 25'), findsOneWidget);
    expect(find.textContaining('在途 2'), findsOneWidget);
    expect(find.text('评分 0.75'), findsOneWidget);
    expect(find.text('综合评分 0.75，第 1 位'), findsOneWidget);
    final result = find.byKey(const Key('dry-run-result'));
    expect(
      find.descendant(of: result, matching: find.text('session-draft')),
      findsNothing,
    );
    expect(
      find.descendant(of: result, matching: find.text('body-draft')),
      findsNothing,
    );
  });

  testWidgets('dry-run 拒绝认证头与非法 seed，旧响应缺省诊断显示破折号且无分数占位', (tester) async {
    final requests = <http.Request>[];
    final legacy = _selection()
      ..remove('seed')
      ..remove('matched_rule')
      ..remove('session_key_found');
    for (final candidate
        in (legacy['candidates'] as List).cast<Map<String, dynamic>>()) {
      candidate
        ..remove('score')
        ..remove('rank')
        ..remove('reason')
        ..remove('inflight');
    }
    final client = fakeClient((request) async {
      requests.add(request);
      return _jsonResponse(legacy);
    });
    await pumpPage(tester, DryRunPanel(client: client, downstreamId: 'd1'));
    await _enter(
      tester,
      _jsonInput(const Key('dry-run-headers-field')),
      '{"Authorization":"must-not-be-sent"}',
    );
    await tester.ensureVisible(find.byKey(const Key('dry-run-run')));
    await tester.tap(find.byKey(const Key('dry-run-run')));
    await tester.pumpAndSettle();
    expect(requests, isEmpty);
    expect(find.textContaining('不接受认证密钥'), findsOneWidget);
    expect(find.byKey(const Key('dry-run-result')), findsNothing);
    await _enter(tester, _jsonInput(const Key('dry-run-headers-field')), '{}');
    await _enter(tester, find.byKey(const Key('dry-run-seed-field')), 'bad');
    await tester.ensureVisible(find.byKey(const Key('dry-run-run')));
    await tester.tap(find.byKey(const Key('dry-run-run')));
    await tester.pumpAndSettle();
    expect(requests, isEmpty);
    expect(find.text('seed 必须是整数'), findsOneWidget);
    await _enter(tester, find.byKey(const Key('dry-run-seed-field')), '');
    await tester.ensureVisible(find.byKey(const Key('dry-run-run')));
    await tester.tap(find.byKey(const Key('dry-run-run')));
    await tester.pumpAndSettle();
    expect(requests, hasLength(1));
    expect(find.textContaining('随机 seed  —'), findsOneWidget);
    expect(find.textContaining('命中规则  —'), findsOneWidget);
    expect(find.textContaining('找到会话键  —'), findsOneWidget);
    expect(find.textContaining('在途 —'), findsWidgets);
    expect(find.textContaining('评分 —'), findsNothing);
    expect(find.text('顺位 1'), findsOneWidget);
    expect(find.text('顺位 2'), findsOneWidget);
    expect(find.text('当前活动'), findsNothing);
    expect(find.text('活动首选'), findsNothing);
  });

  testWidgets('连续 dry-run 只重复调用 API，不自行推进偏移或累计 tried_ids', (tester) async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      return _jsonResponse(_selection());
    });
    await pumpPage(tester, DryRunPanel(client: client, downstreamId: 'd1'));

    await tester.tap(find.byKey(const Key('dry-run-run')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('dry-run-run')));
    await tester.pumpAndSettle();

    expect(requests, hasLength(2));
    for (final request in requests) {
      expect(request.method, 'POST');
      expect(jsonDecode(request.body), {'protocol': 'openai_chat'});
      expect(request.body.contains('offset'), isFalse);
      expect(request.body.contains('tried_ids'), isFalse);
    }
    expect(find.textContaining('本次偏移'), findsOneWidget);
    expect(find.textContaining('8'), findsWidgets);
    expect(find.textContaining('9'), findsNothing);
  });

  testWidgets('dry-run 失败保留协议选择，错误恢复后重试成功', (tester) async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      if (requests.length == 1) {
        return _jsonResponse({
          'error': {'code': 'preview_failed', 'message': 'preview rejected'},
        }, 503);
      }
      return _jsonResponse(_selection());
    });
    await pumpPage(tester, DryRunPanel(client: client, downstreamId: 'd1'));
    await tester.tap(find.byKey(const Key('dry-run-protocol-field')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('OpenAI Responses'));
    await tester.pumpAndSettle();

    await tester.tap(find.byKey(const Key('dry-run-run')));
    await tester.pumpAndSettle();
    expect(find.textContaining('preview rejected'), findsOneWidget);
    expect(find.text('OpenAI Responses'), findsOneWidget);
    expect(find.textContaining('分组 Main pool'), findsNothing);

    await tester.ensureVisible(find.byKey(const Key('dry-run-retry')));
    await tester.tap(find.byKey(const Key('dry-run-retry')));
    await tester.pumpAndSettle();
    expect(requests, hasLength(2));
    expect(jsonDecode(requests.last.body), {'protocol': 'openai_responses'});
    expect(find.textContaining('preview rejected'), findsNothing);
    expect(find.textContaining('分组 Main pool'), findsOneWidget);
  });

  testWidgets('零候选和空排除数组显示明确空状态与 selection_error 中文', (tester) async {
    final client = fakeClient(
      (_) async => _jsonResponse({
        'policy_id': '',
        'policy_name': 'Empty pool',
        'mode': 'failover',
        'effective_order': 'failover',
        'max_attempts': 0,
        'offset': 0,
        'candidates': const [],
        'effective_sequence': const [],
        'effective_sequence_names': const [],
        'excluded': const [],
        'fallback': const {'used': false, 'order': null, 'reason': null},
        'selection_error': 'no_available_upstream',
        'trace': _traceJson(
          reason: 'no_candidates',
          status: 503,
          errorCode: 'no_available_upstream',
        ),
      }, 200),
    );
    await pumpPage(tester, DryRunPanel(client: client, downstreamId: 'd1'));
    await tester.tap(find.byKey(const Key('dry-run-run')));
    await tester.pumpAndSettle();
    expect(find.textContaining('没有可用候选'), findsWidgets);
    expect(find.text('排除上游与原因'), findsNothing);
    expect(find.textContaining('全部有效候选'), findsOneWidget);
    expect(find.textContaining('无可用上游'), findsWidgets);
    expect(find.textContaining('无可用候选'), findsWidgets);
  });

  testWidgets('900x600 最小窗口结果区可滚动且操作无溢出', (tester) async {
    tester.view.physicalSize = const Size(900, 600);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = fakeClient(
      (_) async => _jsonResponse(_selection(sticky: true)),
    );
    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(
          body: Padding(
            padding: const EdgeInsets.all(24),
            child: DryRunPanel(client: client, downstreamId: 'd1'),
          ),
        ),
      ),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('dry-run-run')));
    await tester.pumpAndSettle();
    await tester.ensureVisible(find.text('排除上游与原因'));
    expect(find.text('Main pool / Disabled member'), findsOneWidget);
    expect(find.text('当前活动'), findsOneWidget);
    expect(find.text('活动首选'), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('failover 无评分模式展示名次、中文 reason、reason_label 优先与原始 trace 弹窗', (
    tester,
  ) async {
    final selectionJson = <String, dynamic>{
      ..._selection(),
      'mode': 'failover',
      'effective_order': 'failover',
      'candidates': [
        _candidateJson(
          id: 'u1',
          name: '上游A',
          nativeModel: 'm1',
          position: 0,
          upstreamPosition: 0,
          rank: 1,
          policyName: '',
          reason: '按成员顺序依次优先，第 1 位',
        ),
        _candidateJson(
          id: 'u2',
          name: '上游B',
          nativeModel: 'm1',
          position: 1,
          upstreamPosition: 1,
          rank: 2,
          policyName: '',
          reason: '按成员顺序依次靠后，第 2 位',
        ),
      ],
      'effective_sequence': ['u1', 'u2'],
      'effective_sequence_names': ['上游A', '上游B'],
      'excluded': [
        {
          'upstream_id': 'u3',
          'name': '上游C',
          'policy_id': '',
          'policy_name': '',
          'reason': 'cooling',
          'reason_label': '冷却隔离中（含探针占用）',
        },
      ],
      'trace': _traceJson(reason: 'completed'),
    };
    final client = fakeClient((_) async => _jsonResponse(selectionJson));
    await pumpPage(tester, DryRunPanel(client: client, downstreamId: 'd1'));
    await tester.tap(find.byKey(const Key('dry-run-run')));
    await tester.pumpAndSettle();

    expect(find.text('按成员顺序依次优先，第 1 位'), findsOneWidget);
    expect(find.text('按成员顺序依次靠后，第 2 位'), findsOneWidget);
    expect(find.text('#1'), findsOneWidget);
    expect(find.text('#2'), findsOneWidget);
    expect(find.text('顺位 1'), findsOneWidget);
    expect(find.textContaining('生效顺序：1. 上游A → 2. 上游B'), findsOneWidget);
    expect(find.text('冷却隔离中（含探针占用）'), findsOneWidget);
    expect(find.textContaining('评分'), findsNothing);
    expect(find.text('Trace 摘要'), findsOneWidget);
    expect(find.textContaining('终止原因'), findsOneWidget);
    expect(find.textContaining('正常完成'), findsOneWidget);

    final rawButton = find.text('查看原始 trace JSON');
    await tester.ensureVisible(rawButton);
    await tester.pumpAndSettle();
    await tester.tap(rawButton);
    await tester.pumpAndSettle();
    expect(find.text('原始 trace JSON'), findsOneWidget);
    expect(find.textContaining('"schema": 1'), findsOneWidget);
    await tester.tap(find.text('关闭'));
    await tester.pumpAndSettle();
    expect(find.text('原始 trace JSON'), findsNothing);
  });

  testWidgets('rule_based 触发后备排序显示中文后备横幅与 adaptive 评分 12.50 及 Trace 摘要', (
    tester,
  ) async {
    final selectionJson = <String, dynamic>{
      ..._selection(),
      'mode': 'rule_based',
      'effective_order': 'failover',
      'fallback': {
        'used': true,
        'order': 'failover',
        'reason': 'rule_unmatched',
      },
      'candidates': [
        _candidateJson(
          id: 'u1',
          name: '上游A',
          nativeModel: 'm1',
          position: 0,
          upstreamPosition: 0,
          rank: 1,
          policyName: '',
          score: 12.5,
          reason: '综合评分 12.5，第 1 位',
        ),
      ],
      'effective_sequence': ['u1'],
      'effective_sequence_names': ['上游A'],
      'excluded': const [],
      'trace': _traceJson(
        reason: 'max_attempts',
        attempts: [
          {
            'seq': 1,
            'selection': const {
              'fallback': {'used': false, 'order': null, 'reason': null},
              'session_hit': false,
              'candidates': [],
              'excluded': [],
            },
            'chosen': 'u1',
            'outcome': const {
              'status': 429,
              'duration_ms': 20,
              'committed': false,
              'cooled': false,
              'retry': {'decision': 'stop', 'reason': 'max_attempts'},
            },
          },
        ],
      ),
    };
    final client = fakeClient((_) async => _jsonResponse(selectionJson));
    await pumpPage(tester, DryRunPanel(client: client, downstreamId: 'd1'));
    await tester.tap(find.byKey(const Key('dry-run-run')));
    await tester.pumpAndSettle();

    expect(find.text('规则路由'), findsOneWidget);
    expect(find.text('实际生效：故障转移'), findsOneWidget);
    expect(find.text('已启用后备排序：实际按「故障转移」排序 · 触发原因：未命中路由规则'), findsOneWidget);
    expect(find.textContaining('rule_unmatched'), findsNothing);
    expect(find.text('评分 12.50'), findsOneWidget);
    expect(find.text('综合评分 12.5，第 1 位'), findsOneWidget);
    expect(find.text('Trace 摘要'), findsOneWidget);
    expect(find.textContaining('达到最大尝试次数'), findsOneWidget);
  });

  testWidgets('SelectionResultView 支持 fallback 原因链与 model 单元解析', (
    tester,
  ) async {
    final selection = Selection.fromJson({
      ..._selection(),
      'fallback': {
        'used': true,
        'order': 'failover',
        'reason': 'session_key_not_found -> rule_unmatched',
      },
    });
    expect(selection.fallback.used, isTrue);
    expect(selection.effectiveSequence, ['u2', 'u1']);
    expect(selection.effectiveSequenceNames, ['Backup', 'Primary']);
    expect(selection.candidates.first.rank, 1);

    await pumpPage(tester, SelectionResultView(selection: selection));
    expect(
      find.text('已启用后备排序：实际按「故障转移」排序 · 触发原因：未找到会话键 → 未命中路由规则'),
      findsOneWidget,
    );
  });
}
