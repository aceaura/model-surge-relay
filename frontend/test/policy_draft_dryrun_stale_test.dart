import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/dry_run_panel.dart';
import 'package:msr_admin/pages/policy_form.dart';

import 'test_support.dart';

Map<String, dynamic> _sel() => {
      'policy_id': 'p1',
      'policy_name': '旧草稿名',
      'mode': 'failover',
      'effective_order': 'failover',
      'max_attempts': 1,
      'offset': 0,
      'candidates': <dynamic>[],
      'excluded': <dynamic>[],
      'requirements': <String, dynamic>{},
      'plan_preview': <dynamic>[],
      'effective_sequence': <String>[],
    };

http.Response _json(Object body) => http.Response.bytes(
      utf8.encode(jsonEncode(body)),
      200,
      headers: {'content-type': 'application/json; charset=utf-8'},
    );

Future<void> _frames(WidgetTester tester, [int n = 8]) async {
  for (var i = 0; i < n; i++) {
    await tester.pump(const Duration(milliseconds: 50));
  }
}

Future<void> _tapVis(WidgetTester tester, Finder f) async {
  await tester.ensureVisible(f);
  await _frames(tester, 6);
  await tester.tap(f, warnIfMissed: false);
  await _frames(tester, 6);
}

Policy _editing() => Policy.fromJson(policyJson(
      id: 'p1',
      name: '试算分组',
      mode: 'failover',
      upstreams: const [
        {'upstream_id': 'u1', 'enabled': true, 'position': 0, 'weight': 1},
      ],
    ));

void main() {
  testWidgets('草稿试算在途改草稿后旧结果不得覆盖且可立即重试', (tester) async {
    final gates = <Completer<void>>[Completer<void>(), Completer<void>()];
    var calls = 0;
    final client = fakeClient((request) async {
      if (request.url.path == '/admin/policies/dry-run') {
        final index = calls++;
        await gates[index].future;
        return _json(_sel());
      }
      return _json(<String, dynamic>{});
    });
    final up1 = Upstream.fromJson(upstreamJson(id: 'u1', name: '上游A'));

    await pumpPage(
      tester,
      PolicyForm(
        client: client,
        upstreams: [up1],
        editing: _editing(),
        onDone: (_) {},
      ),
    );
    await _frames(tester, 10);
    await _tapVis(tester, find.text('草稿试算与改前对比'));

    final run = find.byKey(const Key('policy-dry-run-run'));
    await _tapVis(tester, run);
    expect(calls, 1);
    expect(find.byType(LinearProgressIndicator), findsOneWidget);

    // 在途期间修改草稿名称：旧响应已不对应当前草稿。
    final nameField = find.descendant(
      of: find.byKey(const Key('policy-name-field')),
      matching: find.byType(EditableText),
    );
    await tester.ensureVisible(nameField);
    await _frames(tester, 4);
    await tester.enterText(nameField, '试算期间改过名');
    await _frames(tester, 4);

    gates[0].complete();
    await _frames(tester, 15);
    expect(
      find.byType(SelectionResultView),
      findsNothing,
      reason: '草稿已改动，旧试算结果不得当作当前草稿的结论展示',
    );
    expect(find.textContaining('试算期间已修改'), findsOneWidget);
    expect(
      find.byType(LinearProgressIndicator),
      findsNothing,
      reason: '丢弃过期结果后必须复位 busy，否则草稿再也无法试算',
    );

    await _tapVis(tester, run);
    expect(calls, 2);
    gates[1].complete();
    await _frames(tester, 15);
    expect(find.byType(SelectionResultView), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('改前改后对比在途改草稿后旧对比不得覆盖且可立即重试', (tester) async {
    final gates = <Completer<void>>[Completer<void>(), Completer<void>()];
    var calls = 0;
    final client = fakeClient((request) async {
      if (request.url.path == '/admin/policies/dry-run-compare') {
        final index = calls++;
        await gates[index].future;
        return _json({
          'saved': _sel(),
          'draft': _sel(),
          'order_changed': true,
          'first_candidate_changed': true,
        });
      }
      return _json(<String, dynamic>{});
    });
    final up1 = Upstream.fromJson(upstreamJson(id: 'u1', name: '上游A'));

    await pumpPage(
      tester,
      PolicyForm(
        client: client,
        upstreams: [up1],
        editing: _editing(),
        onDone: (_) {},
      ),
    );
    await _frames(tester, 10);
    await _tapVis(tester, find.text('草稿试算与改前对比'));

    final compare = find.byKey(const Key('policy-dry-run-compare'));
    await _tapVis(tester, compare);
    expect(calls, 1);

    final nameField = find.descendant(
      of: find.byKey(const Key('policy-name-field')),
      matching: find.byType(EditableText),
    );
    await tester.ensureVisible(nameField);
    await _frames(tester, 4);
    await tester.enterText(nameField, '对比期间改过名');
    await _frames(tester, 4);

    gates[0].complete();
    await _frames(tester, 15);
    expect(
      find.byType(PolicyDryRunCompareView),
      findsNothing,
      reason: '草稿已改动，旧对比结果不得当作当前草稿的结论展示',
    );
    expect(find.textContaining('期间已修改'), findsOneWidget);
    expect(find.byType(LinearProgressIndicator), findsNothing);

    await _tapVis(tester, compare);
    expect(calls, 2);
    gates[1].complete();
    await _frames(tester, 15);
    expect(find.byType(PolicyDryRunCompareView), findsOneWidget);
    expect(tester.takeException(), isNull);
  });
}