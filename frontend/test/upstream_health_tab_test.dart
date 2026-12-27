import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/upstream_health_tab.dart';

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
  int? inflight,
  double? ttftMs,
  double? throughputTps,
  Map<String, dynamic>? windowUsage,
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
  'inflight': ?inflight,
  'ttft_ms': ?ttftMs,
  'throughput_tps': ?throughputTps,
  'window_usage': ?windowUsage,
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
    await pumpPage(
      tester,
      UpstreamHealthTab(client: client, onOpenSettings: () {}),
    );

    expect(find.text('冷却中'), findsOneWidget);
    expect(find.text('禁用'), findsOneWidget);
    expect(find.text('无记录'), findsOneWidget);
    expect(find.text('202'), findsNWidgets(3));
    expect(find.text('303'), findsNWidgets(3));
    expect(find.text('缓存读取 tokens'), findsOneWidget);
    expect(find.textContaining('2026-11-28'), findsWidgets);
    expect(find.text('重置'), findsNWidgets(3));
  });

  testWidgets('可选调度指标完整展示，旧响应空值显示破折号且最小窗口可滚动', (tester) async {
    final client = fakeClient(
      (_) async => http.Response(
        jsonEncode({
          'runtime': [
            _runtime(
              id: 'u1',
              name: 'Measured',
              inflight: 7,
              ttftMs: 125.5,
              throughputTps: 88.25,
              windowUsage: const {'requests': 12, 'tokens': 3456},
            ),
            _runtime(id: 'u2', name: 'Legacy'),
          ],
        }),
        200,
      ),
    );
    await pumpPage(
      tester,
      UpstreamHealthTab(client: client, onOpenSettings: () {}),
    );
    tester.view.physicalSize = const Size(900, 600);
    tester.view.devicePixelRatio = 1;
    await tester.pumpAndSettle();
    expect(find.text('在途请求'), findsOneWidget);
    expect(find.text('TTFT (ms)'), findsOneWidget);
    expect(find.text('吞吐 (tokens/s)'), findsOneWidget);
    expect(find.text('窗口用量'), findsOneWidget);
    expect(find.byKey(const Key('runtime-inflight-u1')), findsOneWidget);
    expect(find.text('7'), findsOneWidget);
    expect(find.text('125.5'), findsOneWidget);
    expect(find.text('88.25'), findsOneWidget);
    expect(find.text('{"requests":12,"tokens":3456}'), findsOneWidget);
    for (final key in ['inflight', 'ttft', 'throughput', 'window']) {
      expect(tester.widget<Text>(find.byKey(Key('runtime-$key-u2'))).data, '—');
    }
    await tester.ensureVisible(find.byKey(const Key('runtime-window-u1')));
    expect(tester.takeException(), isNull);
  });

  testWidgets('多分组上游按 policyIds 过滤并连接分组名，空数组仍可展示', (tester) async {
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
    await pumpPage(
      tester,
      UpstreamHealthTab(client: client, onOpenSettings: () {}),
    );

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
      UpstreamHealthTab(client: client, onOpenSettings: () {}, seed: seed),
    );

    expect(find.text('First upstream'), findsNothing);
    expect(find.text('Seeded upstream'), findsWidgets);
    expect(find.byKey(const Key('runtime-upstream-filter')), findsOneWidget);
  });

  testWidgets('受限高度下健康控制区与表格可滚动且不溢出', (tester) async {
    final client = fakeClient(
      (_) async => http.Response(
        jsonEncode({
          'runtime': [_runtime(id: 'u1', name: 'Primary')],
        }),
        200,
      ),
    );
    await pumpPage(
      tester,
      Align(
        alignment: Alignment.topLeft,
        child: SizedBox(
          width: 900,
          height: 160,
          child: UpstreamHealthTab(client: client, onOpenSettings: () {}),
        ),
      ),
    );

    expect(tester.takeException(), isNull);
    await tester.ensureVisible(find.text('重置'));
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
    expect(find.text('冷却阈值：3 次连续失败'), findsOneWidget);
    expect(find.text('Primary'), findsOneWidget);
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
    await pumpPage(
      tester,
      UpstreamHealthTab(client: client, onOpenSettings: () {}),
    );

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
    expect(
      requests.where(
        (request) =>
            request.method == 'GET' && request.url.path == '/admin/runtime',
      ),
      hasLength(2),
    );
    expect(find.text('正常'), findsOneWidget);
  });

  testWidgets('健康页展示协议兼容性徽标与检查时间，重新检查后刷新报告', (tester) async {
    var u1Report = <String, dynamic>{
      'checked_at': '2026-12-27T08:00:00Z',
      'duration_ms': 88,
      'overall_status': 'compatible',
      'protocol': 'chat_completions',
      'endpoint': 'https://u1.example.com/v1/chat/completions',
      'http_status': 200,
      'summary': 'ok',
      'source': 'auto',
      'items': const [],
    };
    var savedProbeCalls = 0;
    final client = fakeClient((request) async {
      if (request.url.path == '/admin/runtime') {
        return http.Response(
          jsonEncode({
            'runtime': [
              _runtime(id: 'u1', name: 'Up One'),
              _runtime(id: 'u2', name: 'Up Two'),
            ],
          }),
          200,
        );
      }
      if (request.url.path == '/admin/settings') {
        return http.Response(
          jsonEncode({'settings': <String, dynamic>{}}),
          200,
        );
      }
      if (request.method == 'GET' && request.url.path == '/admin/upstreams') {
        return http.Response(
          jsonEncode({
            'upstreams': [
              {
                ...upstreamJson(id: 'u1', name: 'Up One'),
                'compat_report': u1Report,
              },
              upstreamJson(id: 'u2', name: 'Up Two'),
            ],
          }),
          200,
        );
      }
      if (request.method == 'POST' &&
          request.url.path == '/admin/upstreams/u1/compatibility-check') {
        savedProbeCalls++;
        u1Report = {
          ...u1Report,
          'overall_status': 'incompatible',
          'summary': 'wrong protocol response',
          'checked_at': '2026-12-27T09:00:00Z',
        };
        return http.Response(jsonEncode(u1Report), 200);
      }
      return http.Response('{}', 404);
    });
    await pumpPage(
      tester,
      UpstreamHealthTab(client: client, onOpenSettings: () {}),
    );

    expect(find.byKey(const Key('health-compat-badge-u1')), findsOneWidget);
    expect(find.text('已兼容'), findsOneWidget);
    expect(find.byKey(const Key('health-compat-time-u1')), findsOneWidget);
    expect(find.text('未检查'), findsOneWidget);

    final recheck = find.byKey(const Key('health-recheck-u1'));
    await tester.ensureVisible(recheck);
    await tester.pumpAndSettle();
    await tester.tap(recheck);
    await tester.pumpAndSettle();

    expect(savedProbeCalls, 1);
    expect(find.text('协议不兼容'), findsOneWidget);
    expect(find.text('已兼容'), findsNothing);
    expect(tester.takeException(), isNull);
  });
}
