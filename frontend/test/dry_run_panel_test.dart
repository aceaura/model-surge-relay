import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/pages/dry_run_panel.dart';

import 'test_support.dart';

void main() {
  testWidgets('dry-run 选择协议并展示三级路由顺序、组信息与排除原因', (tester) async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      return http.Response(
        jsonEncode({
          'candidates': [
            {
              'id': 'u2',
              'name': 'Backup',
              'protocol': 'openai_responses',
              'native_model': 'gpt-5',
              'position': 1,
              'group_id': 'g2',
              'group_name': 'Failover',
              'group_position': 1,
              'upstream_position': 0,
            },
            {
              'id': 'u1',
              'name': 'Primary',
              'protocol': 'openai_responses',
              'native_model': 'gpt-4',
              'position': 0,
              'group_id': 'g1',
              'group_name': 'Main',
              'group_position': 0,
              'upstream_position': 2,
            },
          ],
          'excluded': [
            {
              'upstream_id': 'u3',
              'name': 'Anthropic only',
              'group_id': 'g1',
              'group_name': 'Main',
              'reason': 'protocol_mismatch',
            },
            {
              'upstream_id': 'u4',
              'name': 'Cooling',
              'group_id': 'g2',
              'group_name': 'Failover',
              'reason': 'cooling',
            },
            {
              'upstream_id': 'u5',
              'name': 'Disabled group',
              'group_id': 'g3',
              'group_name': 'Disabled pool',
              'reason': 'group_disabled',
            },
            {
              'upstream_id': 'u6',
              'name': 'Disabled binding',
              'group_id': 'g1',
              'group_name': 'Main',
              'reason': 'binding_disabled',
            },
          ],
        }),
        200,
      );
    });
    await pumpPage(tester, DryRunPanel(client: client, downstreamId: 'd1'));

    await tester.tap(find.byKey(const Key('dry-run-protocol-field')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('OpenAI Responses'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('安全试运行'));
    await tester.pumpAndSettle();

    expect(requests.single.method, 'POST');
    expect(requests.single.url.path, '/admin/downstreams/d1/dry-run');
    final body = jsonDecode(requests.single.body) as Map<String, dynamic>;
    expect(body, {'protocol': 'openai_responses'});
    expect(find.text('Failover / Backup · gpt-5'), findsOneWidget);
    expect(find.text('Main / Primary · gpt-4'), findsOneWidget);
    expect(find.text('1'), findsOneWidget);
    expect(find.text('2'), findsOneWidget);
    expect(find.textContaining('组优先级 1 · 上游优先级 0'), findsOneWidget);
    expect(find.textContaining('组优先级 0 · 上游优先级 2'), findsOneWidget);
    expect(find.text('Main / Anthropic only'), findsOneWidget);
    expect(find.text('协议不匹配'), findsOneWidget);
    expect(find.text('上游冷却中'), findsOneWidget);
    expect(find.text('组已禁用'), findsOneWidget);
    expect(find.text('绑定已禁用'), findsOneWidget);
    expect(find.textContaining('不访问真实上游'), findsOneWidget);
    expect(find.textContaining('不写运行态'), findsOneWidget);
  });

  testWidgets('dry-run 零候选和空排除数组显示明确空状态', (tester) async {
    final client = fakeClient(
      (_) async => http.Response('{"candidates":[],"excluded":[]}', 200),
    );
    await pumpPage(tester, DryRunPanel(client: client, downstreamId: 'd1'));
    await tester.tap(find.text('安全试运行'));
    await tester.pumpAndSettle();
    expect(find.textContaining('没有可用候选'), findsOneWidget);
    expect(find.text('排除上游'), findsNothing);
  });
}
