import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/pages/runtime_page.dart';

import 'test_support.dart';

Map<String, dynamic> _runtime({
  required String id,
  required String name,
  bool enabled = true,
  bool hasRecord = true,
  bool cooling = false,
  int input = 101,
}) => {
  'member_id': id,
  'member_name': name,
  'group_id': 'g1',
  'group_name': 'pool',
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
  testWidgets('运行态区分冷却、禁用、无记录并展示完整用量', (tester) async {
    final client = fakeClient(
      (_) async => http.Response(
        jsonEncode({
          'runtime': [
            _runtime(id: 'm1', name: 'Cooling member', cooling: true),
            _runtime(id: 'm2', name: 'Disabled member', enabled: false),
            _runtime(id: 'm3', name: 'New member', hasRecord: false, input: 0),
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

  testWidgets('按 Member 重置只调用对应 DELETE，确认后刷新且保留用量说明', (tester) async {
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
            _runtime(id: 'm1', name: 'Primary', cooling: !reset, input: 101),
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
      '/admin/runtime/m1',
    );
    expect(requests.where((request) => request.method == 'GET'), hasLength(2));
    expect(find.text('正常'), findsOneWidget);
  });
}
