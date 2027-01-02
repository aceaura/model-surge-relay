import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/pages/upstreams_page.dart';

import 'test_support.dart';

http.Response _ok(Object body) => http.Response.bytes(
      utf8.encode(jsonEncode(body)),
      200,
      headers: const {'content-type': 'application/json; charset=utf-8'},
    );

void main() {
  testWidgets('重新检查返回旧全量列表时不回滚并发切换的上游启停状态', (tester) async {
    final recheckListGate = Completer<void>();
    var listCalls = 0;
    final m2OffJson = upstreamJson(id: 'm2', name: 'Beta', enabled: false);

    final client = fakeClient((request) async {
      final p = request.url.path;
      if (request.method == 'GET' && p == '/admin/upstreams') {
        listCalls++;
        if (listCalls > 1) {
          await recheckListGate.future;
          // Stale snapshot taken BEFORE m2 was disabled.
          return _ok({'upstreams': [upstreamJson(id: 'm1', name: 'Alpha'), upstreamJson(id: 'm2', name: 'Beta', enabled: true)]});
        }
        return _ok({'upstreams': [upstreamJson(id: 'm1', name: 'Alpha'), upstreamJson(id: 'm2', name: 'Beta', enabled: true)]});
      }
      if (request.method == 'POST' && p == '/admin/upstreams/m1/compatibility-check') {
        return _ok({'overall_status': 'compatible', 'protocol': 'chat_completions', 'checked_at': '2026-12-27T09:00:00Z', 'items': <dynamic>[]});
      }
      if (request.method == 'PATCH' && p == '/admin/upstreams/m2/enabled') {
        return _ok(m2OffJson);
      }
      return _ok(const {});
    });

    tester.view.physicalSize = const Size(1500, 1100);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);

    await pumpPage(tester, UpstreamsPage(client: client, onOpenSettings: () {}));
    await tester.pumpAndSettle();

    await tester.tap(find.byKey(const Key('upstream-recheck-m1')), warnIfMissed: false);
    for (var i = 0; i < 10; i++) {
      await tester.pump(const Duration(milliseconds: 50));
    }

    // While recheck list GET is still blocked, toggle m2 to disabled.
    await tester.tap(find.byKey(const Key('upstream-toggle-m2')), warnIfMissed: false);
    for (var i = 0; i < 15; i++) {
      await tester.pump(const Duration(milliseconds: 50));
    }
    expect(tester.widget<Switch>(find.byKey(const Key('upstream-toggle-m2'))).value, isFalse);

    recheckListGate.complete();
    for (var i = 0; i < 20; i++) {
      await tester.pump(const Duration(milliseconds: 50));
    }

    expect(
      tester.widget<Switch>(find.byKey(const Key('upstream-toggle-m2'))).value,
      isFalse,
      reason: 'stale recheck list must not overwrite concurrent toggle state of m2',
    );
    expect(tester.takeException(), isNull);
  });
}
