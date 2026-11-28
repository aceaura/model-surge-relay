import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/pages/dry_run_panel.dart';

import 'test_support.dart';

void main() {
  testWidgets('dry-run 选择协议并展示候选顺序与排除原因', (tester) async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      return http.Response(
        jsonEncode({
          'candidates': [
            {
              'id': 'm2',
              'name': 'Backup',
              'protocol': 'openai_responses',
              'native_model': 'gpt-5',
              'position': 1,
            },
            {
              'id': 'm1',
              'name': 'Primary',
              'protocol': 'openai_responses',
              'native_model': 'gpt-4',
              'position': 0,
            },
          ],
          'excluded': [
            {
              'member_id': 'm3',
              'name': 'Anthropic only',
              'reason': 'protocol_mismatch',
            },
            {'member_id': 'm4', 'name': 'Cooling', 'reason': 'cooling'},
          ],
        }),
        200,
      );
    });
    await pumpPage(tester, DryRunPanel(client: client, groupId: 'g1'));

    await tester.tap(find.byKey(const Key('dry-run-protocol-field')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('OpenAI Responses'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('安全试运行'));
    await tester.pumpAndSettle();

    final body = jsonDecode(requests.single.body) as Map<String, dynamic>;
    expect(body, {'protocol': 'openai_responses'});
    expect(find.textContaining('Backup · gpt-5'), findsOneWidget);
    expect(find.text('协议不匹配'), findsOneWidget);
    expect(find.text('成员冷却中'), findsOneWidget);
    expect(find.textContaining('不访问真实上游'), findsOneWidget);
  });

  testWidgets('dry-run 零候选显示明确空状态', (tester) async {
    final client = fakeClient(
      (_) async => http.Response('{"candidates":[],"excluded":[]}', 200),
    );
    await pumpPage(tester, DryRunPanel(client: client, groupId: 'g1'));
    await tester.tap(find.text('安全试运行'));
    await tester.pumpAndSettle();
    expect(find.textContaining('没有可用候选'), findsOneWidget);
  });
}
