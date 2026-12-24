import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/api_client.dart';
import 'package:msr_admin/pages/service_log_tab.dart';
import 'package:msr_admin/theme.dart';

import 'test_support.dart';

Map<String, dynamic> _entry(
  int seq, {
  String level = 'INFO',
  String source = 'gateway',
}) => {
  'seq': seq,
  'time': '2026-12-19T10:20:${(seq % 60).toString().padLeft(2, '0')}Z',
  'level': level,
  'source': source,
  'message': 'message-$seq',
  'attrs': {'request_id': 'req-$seq'},
};

List<Map<String, dynamic>> _entries(int start, int count) => [
  for (var seq = start; seq < start + count; seq++)
    _entry(seq, source: seq.isEven ? 'gateway' : 'http'),
];

http.Response _batch(
  List<Map<String, dynamic>> entries,
  int next, {
  bool reset = false,
}) => http.Response(
  jsonEncode({'entries': entries, 'next': next, 'reset': reset}),
  200,
);

Future<void> _replace(
  WidgetTester tester,
  ApiClient client,
  bool active,
) async {
  await tester.pumpWidget(
    MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: ServiceLogTab(client: client, active: active),
      ),
    ),
  );
}

Future<void> _dispose(WidgetTester tester) async {
  await tester.pumpWidget(const SizedBox.shrink());
  await tester.pump();
}

void main() {
  testWidgets('1.5 秒增量合并按 seq 去重，reset 时丢弃旧缓冲', (tester) async {
    var call = 0;
    final since = <int>[];
    final client = fakeClient((request) async {
      since.add(int.parse(request.url.queryParameters['since']!));
      call++;
      return switch (call) {
        1 => _batch(_entries(1, 2), 2),
        2 => _batch(_entries(2, 2), 3),
        _ => _batch(_entries(10, 1), 10, reset: true),
      };
    });
    await pumpPage(tester, ServiceLogTab(client: client));
    expect(find.text('2 / 2000'), findsOneWidget);

    await tester.pump(const Duration(milliseconds: 1500));
    await tester.pumpAndSettle();
    expect(find.text('3 / 2000'), findsOneWidget);
    var state = tester.state<ServiceLogTabState>(find.byType(ServiceLogTab));
    expect(state.entries.map((entry) => entry.seq), [1, 2, 3]);

    await tester.pump(const Duration(milliseconds: 1500));
    await tester.pumpAndSettle();
    state = tester.state<ServiceLogTabState>(find.byType(ServiceLogTab));
    expect(state.entries.map((entry) => entry.seq), [10]);
    expect(since, [0, 2, 3]);
    await _dispose(tester);
  });

  testWidgets('仅激活时轮询，激活沿立即拉取，失活后计时器停止', (tester) async {
    var calls = 0;
    final client = fakeClient((_) async {
      calls++;
      return _batch([_entry(calls)], calls);
    });
    await pumpPage(tester, ServiceLogTab(client: client, active: false));
    await tester.pump(const Duration(seconds: 4));
    expect(calls, 0);
    var state = tester.state<ServiceLogTabState>(find.byType(ServiceLogTab));
    expect(state.isPolling, isFalse);

    await _replace(tester, client, true);
    await tester.pumpAndSettle();
    expect(calls, 1);
    state = tester.state<ServiceLogTabState>(find.byType(ServiceLogTab));
    expect(state.isPolling, isTrue);
    await tester.pump(const Duration(milliseconds: 1500));
    await tester.pumpAndSettle();
    expect(calls, 2);

    await _replace(tester, client, false);
    await tester.pump(const Duration(seconds: 5));
    expect(calls, 2);
    expect(state.isPolling, isFalse);
    await _dispose(tester);
  });

  testWidgets('跟随停在底部，关闭后不追滚动，重新开启立即回到底部', (tester) async {
    var call = 0;
    final client = fakeClient((_) async {
      call++;
      return call == 1
          ? _batch(_entries(1, 40), 40)
          : _batch(_entries(41, 1), 40 + call - 1);
    });
    await pumpPage(tester, ServiceLogTab(client: client));
    final list = find.byKey(const Key('service-log-list'));
    final controller = tester.widget<ListView>(list).controller!;
    expect(controller.position.maxScrollExtent, greaterThan(0));
    expect(controller.position.pixels, controller.position.maxScrollExtent);

    await tester.tap(find.byKey(const Key('service-log-follow')));
    await tester.pumpAndSettle();
    final oldOffset = controller.position.pixels;
    await tester.pump(const Duration(milliseconds: 1500));
    await tester.pumpAndSettle();
    expect(controller.position.pixels, oldOffset);
    expect(
      controller.position.pixels,
      lessThan(controller.position.maxScrollExtent),
    );

    await tester.tap(find.byKey(const Key('service-log-follow')));
    await tester.pumpAndSettle();
    expect(controller.position.pixels, controller.position.maxScrollExtent);
    await _dispose(tester);
  });

  testWidgets('客户端严格保留最后 2000 条', (tester) async {
    final client = fakeClient((_) async => _batch(_entries(1, 2005), 2005));
    await pumpPage(tester, ServiceLogTab(client: client));

    final state = tester.state<ServiceLogTabState>(find.byType(ServiceLogTab));
    expect(state.entries, hasLength(2000));
    expect(state.entries.first.seq, 6);
    expect(state.entries.last.seq, 2005);
    expect(find.text('2000 / 2000'), findsOneWidget);
    await _dispose(tester);
  });

  testWidgets('级别与来源筛选重置游标，清空后重置本地状态', (tester) async {
    final requests = <http.Request>[];
    var cleared = false;
    final client = fakeClient((request) async {
      requests.add(request);
      if (request.method == 'DELETE') {
        cleared = true;
        return http.Response('', 204);
      }
      if (cleared) return _batch(const [], 0);
      final query = request.url.queryParameters;
      if (query['source'] == 'http') {
        return _batch([_entry(3, level: 'ERROR', source: 'http')], 3);
      }
      if (query['level'] == 'ERROR') {
        return _batch([_entry(2, level: 'ERROR')], 2);
      }
      return _batch(_entries(1, 2), 2);
    });
    await pumpPage(tester, ServiceLogTab(client: client));

    await tester.tap(find.byKey(const Key('service-level-filter')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('ERROR').last);
    await tester.pumpAndSettle();
    var query = requests.last.url.queryParameters;
    expect(query['since'], '0');
    expect(query['level'], 'ERROR');

    await tester.tap(find.byKey(const Key('service-source-filter')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('http').last);
    await tester.pumpAndSettle();
    query = requests.last.url.queryParameters;
    expect(query['since'], '0');
    expect(query['level'], 'ERROR');
    expect(query['source'], 'http');

    await tester.tap(find.byKey(const Key('clear-service-logs')));
    await tester.pumpAndSettle();
    expect(
      requests.lastWhere((request) => request.method == 'DELETE').url.path,
      '/admin/logs/service',
    );
    expect(find.text('暂无服务日志'), findsOneWidget);
    final state = tester.state<ServiceLogTabState>(find.byType(ServiceLogTab));
    expect(state.entries, isEmpty);
    await _dispose(tester);
  });
}
