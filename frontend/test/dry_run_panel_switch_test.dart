import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/pages/dry_run_panel.dart';
import 'package:msr_admin/theme.dart';
import 'package:msr_admin/ui/feedback.dart';

import 'test_support.dart';

Map<String, dynamic> _sel() => {
      'policy_id': 'p1', 'policy_name': 'P', 'mode': 'failover', 'effective_order': 'failover',
      'max_attempts': 1, 'offset': 0, 'candidates': <dynamic>[], 'excluded': <dynamic>[],
      'requirements': <String, dynamic>{}, 'plan_preview': <dynamic>[], 'effective_sequence': <String>[],
    };

void main() {
  testWidgets('DryRunPanel 切换下游后旧在途结果不串入且新下游可立即发起试算', (tester) async {
    final gateD1 = Completer<void>();
    final gateD2 = Completer<void>();
    final calledIds = <String>[];
    final client = fakeClient((request) async {
      final m = RegExp(r'/admin/downstreams/([^/]+)/dry-run').firstMatch(request.url.path);
      final id = m?.group(1) ?? '';
      calledIds.add(id);
      if (id == 'd1') await gateD1.future;
      if (id == 'd2') await gateD2.future;
      return http.Response.bytes(utf8.encode(jsonEncode(_sel())), 200, headers: {'content-type': 'application/json; charset=utf-8'});
    });

    Widget host(String ds) => MaterialApp(
          theme: buildAppTheme(),
          home: Scaffold(body: SizedBox(width: 900, child: DryRunPanel(client: client, downstreamId: ds))),
        );

    tester.view.physicalSize = const Size(1200, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);

    await tester.pumpWidget(host('d1'));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('dry-run-run')), warnIfMissed: false);
    for (var i = 0; i < 6; i++) {
      await tester.pump(const Duration(milliseconds: 50));
    }
    expect(calledIds, ['d1']);

    // Reuse same State with a different downstreamId while d1 request is in flight.
    await tester.pumpWidget(host('d2'));
    for (var i = 0; i < 5; i++) {
      await tester.pump(const Duration(milliseconds: 50));
    }
    expect(tester.widget<BusyButton>(find.byKey(const Key('dry-run-run'))).busy, isFalse, reason: '切换下游后 busy 应立即复位');

    await tester.tap(find.byKey(const Key('dry-run-run')), warnIfMissed: false);
    for (var i = 0; i < 8; i++) {
      await tester.pump(const Duration(milliseconds: 50));
    }
    expect(calledIds, contains('d2'));

    gateD1.complete();
    for (var i = 0; i < 15; i++) {
      await tester.pump(const Duration(milliseconds: 50));
    }
    expect(find.byKey(const Key('dry-run-result')), findsNothing, reason: 'd1 late response must not populate d2 panel');
    gateD2.complete();
    for (var i = 0; i < 15; i++) {
      await tester.pump(const Duration(milliseconds: 50));
    }
    expect(find.byKey(const Key('dry-run-result')), findsOneWidget);
    expect(tester.takeException(), isNull);
  });
}
