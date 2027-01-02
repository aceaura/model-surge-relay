import 'dart:convert';
import 'package:flutter/material.dart';
import 'package:http/http.dart' as http;
import 'package:flutter_test/flutter_test.dart';
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/policy_form.dart';

import 'test_support.dart';

Future<void> _tapVis(WidgetTester tester, Finder f) async {
  await tester.ensureVisible(f);
  for (var i = 0; i < 8; i++) {
    await tester.pump(const Duration(milliseconds: 50));
  }
  await tester.tap(f, warnIfMissed: false);
  for (var i = 0; i < 8; i++) {
    await tester.pump(const Duration(milliseconds: 50));
  }
}

void main() {
  testWidgets('移除上游后重新勾选不残留旧权重控制器', (tester) async {
    final client = fakeClient((request) async => http.Response.bytes(utf8.encode('{}'), 200));
    final editing = Policy.fromJson(policyJson(
      id: 'p1', name: '权重测试', mode: 'weighted_random',
      upstreams: const [{'upstream_id': 'u1', 'enabled': true, 'position': 0, 'weight': 1}],
    ));
    final up1 = Upstream.fromJson(upstreamJson(id: 'u1', name: '上游A'));

    tester.view.physicalSize = const Size(1500, 1100);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);

    await pumpPage(tester, PolicyForm(client: client, upstreams: [up1], editing: editing, onDone: (_) {}));
    for (var i = 0; i < 10; i++) {
      await tester.pump(const Duration(milliseconds: 50));
    }

    final wFinder = find.byKey(const Key('policy-member-weight-u1'));
    expect(wFinder, findsOneWidget);
    await tester.ensureVisible(wFinder);
    await tester.pump();
    await tester.enterText(wFinder, '80');
    await tester.pump();

    await _tapVis(tester, find.byKey(const Key('policy-member-remove-u1')));
    expect(wFinder, findsNothing);

    await _tapVis(tester, find.byKey(const Key('policy-upstream-option-u1')));
    expect(wFinder, findsOneWidget);
    final text = tester.widget<TextFormField>(wFinder).controller?.text;
    expect(text, '1', reason: 're-adding removed member must start with default weight 1, not stale controller text');
    expect(tester.takeException(), isNull);
  });
}

