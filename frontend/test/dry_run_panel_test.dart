import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/pages/dry_run_panel.dart';
import 'package:msr_admin/theme.dart';

import 'test_support.dart';

Map<String, dynamic> _selection({int offset = 8}) => {
  'policy_id': 'p1',
  'policy_name': 'Main pool',
  'mode': 'custom',
  'effective_order': 'round_robin',
  'max_attempts': 3,
  'offset': offset,
  'candidates': [
    {
      'id': 'u2',
      'name': 'Backup',
      'protocol': 'openai_responses',
      'native_model': 'gpt-5',
      'position': 1,
      'policy_id': 'p1',
      'policy_name': 'Main pool',
      'upstream_position': 0,
    },
    {
      'id': 'u1',
      'name': 'Primary',
      'protocol': 'openai_responses',
      'native_model': 'gpt-4',
      'position': 0,
      'policy_id': 'p1',
      'policy_name': 'Main pool',
      'upstream_position': 2,
    },
  ],
  'excluded': [
    {
      'upstream_id': 'u3',
      'name': 'Anthropic only',
      'policy_id': 'p1',
      'policy_name': 'Main pool',
      'reason': 'protocol_mismatch',
    },
    {
      'upstream_id': 'u4',
      'name': 'Cooling',
      'policy_id': 'p1',
      'policy_name': 'Main pool',
      'reason': 'cooling',
    },
    {
      'upstream_id': 'u5',
      'name': 'Disabled policy',
      'policy_id': 'p2',
      'policy_name': 'Disabled pool',
      'reason': 'policy_disabled',
    },
    {
      'upstream_id': 'u6',
      'name': 'Disabled member',
      'policy_id': 'p1',
      'policy_name': 'Main pool',
      'reason': 'binding_disabled',
    },
  ],
};

void main() {
  testWidgets('dry-run 展示策略、有效顺序、上限、偏移、候选与排除原因', (tester) async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      return http.Response(jsonEncode(_selection()), 200);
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
    expect(find.textContaining('策略 Main pool'), findsOneWidget);
    expect(find.text('自定义'), findsOneWidget);
    expect(find.textContaining('实际顺序'), findsOneWidget);
    expect(find.textContaining('尝试上限'), findsOneWidget);
    expect(find.textContaining('3 次'), findsOneWidget);
    expect(find.textContaining('本次偏移'), findsOneWidget);
    expect(find.textContaining('8'), findsWidgets);
    expect(find.text('策略 ID：p1'), findsOneWidget);
    expect(find.text('Main pool / Backup'), findsOneWidget);
    expect(find.text('Main pool / Primary'), findsOneWidget);
    expect(find.textContaining('gpt-5'), findsOneWidget);
    expect(find.textContaining('成员位置 2'), findsOneWidget);
    expect(find.text('Main pool / Anthropic only'), findsOneWidget);
    expect(find.text('协议不匹配'), findsOneWidget);
    expect(find.text('上游冷却中'), findsOneWidget);
    expect(find.text('策略已禁用'), findsOneWidget);
    expect(find.text('绑定已禁用'), findsOneWidget);
    expect(find.textContaining('不访问真实上游'), findsOneWidget);
    expect(find.textContaining('不写运行态'), findsOneWidget);
    expect(find.textContaining('不推进轮询游标'), findsOneWidget);
    expect(find.textContaining('组优先级'), findsNothing);
  });

  testWidgets('连续 dry-run 只重复调用 API，不自行推进偏移或累计 tried_ids', (tester) async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      return http.Response(jsonEncode(_selection()), 200);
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
        return http.Response(
          jsonEncode({
            'error': {'code': 'preview_failed', 'message': 'preview rejected'},
          }),
          503,
        );
      }
      return http.Response(jsonEncode(_selection()), 200);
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
    expect(find.textContaining('策略 Main pool'), findsNothing);

    await tester.tap(find.byKey(const Key('dry-run-retry')));
    await tester.pumpAndSettle();
    expect(requests, hasLength(2));
    expect(jsonDecode(requests.last.body), {'protocol': 'openai_responses'});
    expect(find.textContaining('preview rejected'), findsNothing);
    expect(find.textContaining('策略 Main pool'), findsOneWidget);
  });

  testWidgets('零候选和空排除数组显示明确空状态，固定策略显示全部有效候选', (tester) async {
    final client = fakeClient(
      (_) async => http.Response(
        jsonEncode({
          'policy_id': 'p0',
          'policy_name': 'Empty pool',
          'mode': 'failover',
          'effective_order': 'failover',
          'max_attempts': 2,
          'offset': 0,
          'candidates': const [],
          'excluded': const [],
        }),
        200,
      ),
    );
    await pumpPage(tester, DryRunPanel(client: client, downstreamId: 'd1'));
    await tester.tap(find.byKey(const Key('dry-run-run')));
    await tester.pumpAndSettle();
    expect(find.textContaining('没有可用候选'), findsOneWidget);
    expect(find.text('排除上游与原因'), findsNothing);
    expect(find.textContaining('全部有效候选'), findsOneWidget);
  });

  testWidgets('900x600 最小窗口结果区可滚动且操作无溢出', (tester) async {
    tester.view.physicalSize = const Size(900, 600);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = fakeClient(
      (_) async => http.Response(jsonEncode(_selection()), 200),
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
    expect(tester.takeException(), isNull);
  });
}
