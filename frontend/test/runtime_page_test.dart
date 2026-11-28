import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/runtime_page.dart';

import 'test_support.dart';

Map<String, dynamic> _runtime({
  required String id,
  required String name,
  List<String> policyIds = const ['g1'],
  List<String> policyNames = const ['pool'],
  bool enabled = true,
  bool hasRecord = true,
  bool cooling = false,
  int input = 101,
}) => {
  'upstream_id': id,
  'upstream_name': name,
  'policy_ids': policyIds,
  'policy_names': policyNames,
  'enabled': enabled,
  'has_record': hasRecord,
  'cooling': cooling,
  if (cooling) 'cooling_until': '2026-11-28T12:30:00Z',
  'consecutive_failures': cooling ? 3 : 0,
  'usage': {
    'input_tokens': input,
    'output_tokens': 202,
    'cache_read_tokens': 303,
    'request_count': 4,
  },
  if (hasRecord) 'updated_at': '2026-11-28T12:00:00Z',
};

void main() {
  testWidgets('运行态按上游区分冷却、禁用、无记录并展示完整用量', (tester) async {
    final client = fakeClient(
      (_) async => http.Response(
        jsonEncode({
          'runtime': [
            _runtime(id: 'u1', name: 'Cooling upstream', cooling: true),
            _runtime(id: 'u2', name: 'Disabled upstream', enabled: false),
            _runtime(
              id: 'u3',
              name: 'New upstream',
              hasRecord: false,
              input: 0,
            ),
          ],
        }),
        200,
      ),
    );
    await pumpPage(tester, RuntimePage(client: client, onOpenSettings: () {}));

    expect(find.text('冷却中'), findsOneWidget);
    expect(find.text('禁用'), findsOneWidget);
    expect(find.text('无记录'), findsOneWidget);
    expect(find.text('202'), findsNWidgets(3));
    expect(find.text('303'), findsNWidgets(3));
    expect(find.text('缓存读取 tokens'), findsOneWidget);
    expect(find.textContaining('2026-11-28'), findsWidgets);
    expect(find.text('重置'), findsNWidgets(3));
  });

  testWidgets('多策略上游按 policyIds 过滤并连接策略名，空数组仍可展示', (tester) async {
    final client = fakeClient(
      (_) async => http.Response(
        jsonEncode({
          'runtime': [
            _runtime(
              id: 'u1',
              name: 'Shared upstream',
              policyIds: ['g1', 'g2'],
              policyNames: ['Primary', 'Backup'],
            ),
            _runtime(
              id: 'u2',
              name: 'Backup only upstream',
              policyIds: ['g2'],
              policyNames: ['Backup'],
            ),
            _runtime(
              id: 'u3',
              name: 'Ungrouped upstream',
              policyIds: [],
              policyNames: [],
            ),
          ],
        }),
        200,
      ),
    );
    await pumpPage(tester, RuntimePage(client: client, onOpenSettings: () {}));

    expect(find.text('Primary、Backup'), findsOneWidget);
    expect(find.text('Ungrouped upstream'), findsOneWidget);

    await tester.tap(find.byKey(const Key('runtime-policy-filter')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Primary'));
    await tester.pumpAndSettle();
    expect(find.text('Shared upstream'), findsOneWidget);
    expect(find.text('Backup only upstream'), findsNothing);
    expect(find.text('Ungrouped upstream'), findsNothing);

    await tester.tap(find.byKey(const Key('runtime-policy-filter')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Backup'));
    await tester.pumpAndSettle();
    expect(find.text('Shared upstream'), findsOneWidget);
    expect(find.text('Backup only upstream'), findsOneWidget);

    await tester.tap(find.byKey(const Key('runtime-upstream-filter')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Backup only upstream').last);
    await tester.pumpAndSettle();
    expect(find.text('Shared upstream'), findsNothing);
    expect(find.text('Backup only upstream'), findsWidgets);
  });

  testWidgets('RuntimeSeed 仅按 upstreamId 定位上游', (tester) async {
    final seed = ValueNotifier<RuntimeSeed?>(
      const RuntimeSeed(upstreamId: 'u2'),
    );
    addTearDown(seed.dispose);
    final client = fakeClient(
      (_) async => http.Response(
        jsonEncode({
          'runtime': [
            _runtime(id: 'u1', name: 'First upstream'),
            _runtime(id: 'u2', name: 'Seeded upstream'),
          ],
        }),
        200,
      ),
    );
    await pumpPage(
      tester,
      RuntimePage(client: client, onOpenSettings: () {}, seed: seed),
    );

    expect(find.text('First upstream'), findsNothing);
    expect(find.text('Seeded upstream'), findsWidgets);
    expect(find.byKey(const Key('runtime-upstream-filter')), findsOneWidget);
  });

  testWidgets('按 Upstream 重置只调用对应 DELETE，确认后刷新且保留用量说明', (tester) async {
    final requests = <http.Request>[];
    var reset = false;
    final client = fakeClient((request) async {
      requests.add(request);
      if (request.method == 'DELETE') {
        reset = true;
        return http.Response('', 204);
      }
      return http.Response(
        jsonEncode({
          'runtime': [
            _runtime(id: 'u1', name: 'Primary', cooling: !reset, input: 101),
          ],
        }),
        200,
      );
    });
    await pumpPage(tester, RuntimePage(client: client, onOpenSettings: () {}));

    await tester.ensureVisible(find.text('重置'));
    await tester.tap(find.text('重置'));
    await tester.pumpAndSettle();
    expect(find.textContaining('累计 tokens 与请求数会保留'), findsOneWidget);
    await tester.tap(find.text('重置健康状态'));
    await tester.pumpAndSettle();

    expect(
      requests.where((request) => request.method == 'DELETE').single.url.path,
      '/admin/runtime/u1',
    );
    expect(requests.where((request) => request.method == 'GET'), hasLength(2));
    expect(find.text('正常'), findsOneWidget);
  });
}
