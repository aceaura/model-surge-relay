import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/pages/usage_page.dart';
import 'package:msr_admin/theme.dart';

import 'test_support.dart';

void main() {
  testWidgets('用量页慢刷新期间切换页签不被 _refreshing 丢弃', (tester) async {
    final slowSummaryGate = Completer<void>();
    var summaryCalls = 0;
    final breakdownBys = <String>[];
    final client = fakeClient((request) async {
      switch (request.url.path) {
        case '/admin/downstreams':
          return http.Response(jsonEncode({'downstreams': <dynamic>[]}), 200);
        case '/admin/policies':
          return http.Response(jsonEncode({'policies': <dynamic>[]}), 200);
        case '/admin/upstreams':
          return http.Response(jsonEncode({'upstreams': <dynamic>[]}), 200);
        case '/admin/usage/summary':
          summaryCalls++;
          if (summaryCalls == 2) {
            await slowSummaryGate.future;
          }
          return http.Response(jsonEncode({'total_tokens': 10, 'requests': 1}), 200);
        case '/admin/usage/trend':
          return http.Response(jsonEncode({'bucket': 'hour', 'points': <dynamic>[]}), 200);
        case '/admin/usage/breakdown':
          final by = request.url.queryParameters['by'] ?? 'downstream';
          breakdownBys.add(by);
          return http.Response(jsonEncode({
            'by': by,
            'rows': [
              {'id': 'row-$by', 'name': 'Row-$by', 'requests': 1, 'input_tokens': 5, 'output_tokens': 5, 'cache_read_tokens': 0},
            ],
          }), 200);
      }
      return http.Response('{}', 200);
    });

    tester.view.physicalSize = const Size(1500, 1100);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);

    await tester.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: UsagePage(
          client: client,
          timezoneLoader: () async => 'UTC',
          onOpenSettings: () {},
          onOpenLogs: (_) {},
        ),
      ),
    ));
    await tester.pumpAndSettle();

    // Trigger a slow filter refresh so _refreshing becomes true.
    await tester.tap(find.byKey(const Key('log-filter-source')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('对话').last);
    await tester.pump();
    await tester.pump();

    // While refresh #2 is blocked on summary, switch to 上游统计 tab.
    await tester.scrollUntilVisible(find.byKey(const Key('usage-tab-upstream')), 200);
    await tester.pump();
    await tester.tap(find.byKey(const Key('usage-tab-upstream')), warnIfMissed: false);
    await tester.pump();

    slowSummaryGate.complete();
    for (var i = 0; i < 30; i++) {
      await tester.pump(const Duration(milliseconds: 20));
    }

    expect(breakdownBys, contains('upstream'), reason: 'switching tab during slow refresh must load the new tab breakdown');
    expect(find.text('Row-upstream'), findsOneWidget);
    expect(tester.takeException(), isNull);
  });
}
