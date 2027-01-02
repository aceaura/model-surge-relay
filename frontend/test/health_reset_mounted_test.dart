import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/pages/upstream_health_tab.dart';
import 'package:msr_admin/theme.dart';

import 'test_support.dart';

http.Response _ok(Object body) => http.Response.bytes(
      utf8.encode(jsonEncode(body)),
      200,
      headers: const {'content-type': 'application/json; charset=utf-8'},
    );

void main() {
  testWidgets('重置确认框弹出期间组件被销毁后点确认不崩溃也不发请求', (tester) async {
    var deleteCalls = 0;
    final client = fakeClient((request) async {
      if (request.url.path == '/admin/runtime' && request.method == 'GET') {
        return _ok({
          'runtime': [
            {
              'upstream_id': 'u1', 'upstream_name': 'Up One', 'policy_ids': <dynamic>[], 'policy_names': <dynamic>[],
              'enabled': true, 'has_record': true, 'cooling': true, 'cooling_until': '2027-12-01T00:00:00Z', 'consecutive_failures': 3,
            },
          ],
        });
      }
      if (request.url.path == '/admin/settings') return _ok({'settings': <String, dynamic>{}});
      if (request.url.path == '/admin/upstreams') {
        return _ok({'upstreams': [upstreamJson(id: 'u1', name: 'Up One')]});
      }
      if (request.method == 'DELETE' && request.url.path.startsWith('/admin/runtime/')) {
        deleteCalls++;
        return _ok(const {});
      }
      return _ok(const {});
    });

    Widget host(int epoch) => MaterialApp(
          theme: buildAppTheme(),
          home: Scaffold(
            body: SizedBox(
              width: 1400,
              height: 900,
              child: UpstreamHealthTab(key: ValueKey(epoch), client: client, onOpenSettings: () {}),
            ),
          ),
        );

    tester.view.physicalSize = const Size(1500, 1000);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);

    await tester.pumpWidget(host(1));
    for (var i = 0; i < 20; i++) {
      await tester.pump(const Duration(milliseconds: 50));
    }
    await tester.ensureVisible(find.text('重置').first);
    for (var i = 0; i < 10; i++) {
      await tester.pump(const Duration(milliseconds: 50));
    }
    await tester.tap(find.text('重置').first, warnIfMissed: false);
    for (var i = 0; i < 10; i++) {
      await tester.pump(const Duration(milliseconds: 50));
    }
    expect(find.text('重置健康状态'), findsOneWidget);

    // Replace body subtree (disposes old tab State) while root Navigator dialog stays open.
    await tester.pumpWidget(host(2));
    for (var i = 0; i < 5; i++) {
      await tester.pump(const Duration(milliseconds: 50));
    }
    await tester.tap(find.text('重置健康状态'), warnIfMissed: false);
    for (var i = 0; i < 10; i++) {
      await tester.pump(const Duration(milliseconds: 50));
    }

    expect(tester.takeException(), isNull);
    expect(deleteCalls, 0);
  });
}
