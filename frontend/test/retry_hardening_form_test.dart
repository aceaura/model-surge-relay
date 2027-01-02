import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/policy_form.dart';

import 'test_support.dart';

void main() {
  Future<Map<String, dynamic>?> pumpAndCollect(WidgetTester tester) async {
    final writes = <Map<String, dynamic>>[];
    final client = fakeClient((request) async {
      if (request.method == 'POST' || request.method == 'PUT') {
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        writes.add(body);
        return http.Response(
          jsonEncode(
            policyJson(
              id: 'p1',
              name: body['name'],
              config: body['config'],
              upstreams: [_bjson('u1')],
            ),
          ),
          200,
        );
      }
      return http.Response('{}', 200);
    });
    await pumpPage(
      tester,
      PolicyForm(
        client: client,
        upstreams: [Upstream.fromJson(upstreamJson(id: 'u1', name: '上游A'))],
        onDone: (_) {},
      ),
    );

    Future<void> tapF(Key key) async {
      final f = find.byKey(key);
      await tester.ensureVisible(f);
      await tester.pumpAndSettle();
      await tester.tap(f);
      await tester.pumpAndSettle();
    }

    Future<void> enterF(Key key, String v) async {
      final f = find.byKey(key);
      await tester.ensureVisible(f);
      await tester.pumpAndSettle();
      await tester.enterText(f, v);
      await tester.pumpAndSettle();
    }

    await tapF(const Key('policy-upstream-name-u1'));
    await enterF(const Key('policy-name-field'), 'hardening-pool');
    await enterF(
      const Key('policy-retry-status-ranges-field'),
      ' 418, 529-530 ',
    );
    // Invalid status range must block save.
    await enterF(const Key('policy-retry-status-ranges-field'), '700');
    var createBtn = find.widgetWithText(FilledButton, '创建');
    await tester.ensureVisible(createBtn);
    await tester.pumpAndSettle();
    await tester.tap(createBtn);
    await tester.pumpAndSettle();
    expect(writes, isEmpty);

    await enterF(
      const Key('policy-retry-status-ranges-field'),
      ' 418, 529-530 ',
    );
    final sectionTitle = find.text('细粒度重试与退避（高级）');
    await tester.ensureVisible(sectionTitle);
    await tester.pumpAndSettle();
    await tester.tap(sectionTitle);
    await tester.pumpAndSettle();
    await tapF(const Key('policy-retry-policy-enabled'));
    await enterF(const Key('policy-billing-cooldown-field'), '3600');
    await enterF(const Key('policy-rate-limit-cooldown-field'), '900');
    await tapF(const Key('policy-allow-second-pass'));

    createBtn = find.widgetWithText(FilledButton, '创建');
    await tester.ensureVisible(createBtn);
    await tester.pumpAndSettle();
    await tester.tap(createBtn);
    await tester.pumpAndSettle();
    return writes.isEmpty ? null : writes.last;
  }

  testWidgets('新增切流区间、欠费长冷却、429最小冷却与二轮开关写入契约，非法区间拦截', (tester) async {
    final body = await pumpAndCollect(tester);
    expect(body, isNotNull);
    final config = body!['config'] as Map<String, dynamic>;
    expect(config['retry_status_ranges'], '418, 529-530');
    expect(
      config['retry_on'],
      containsAll(<String>['status_402', 'status_409', 'status_404']),
    );
    final rp = config['retry_policy'] as Map<String, dynamic>;
    expect(rp['billing_cooldown_seconds'], 3600);
    expect(rp['rate_limit_cooldown_seconds'], 900);
    expect(rp['allow_second_pass'], isFalse);
  });
}

Map<String, dynamic> _bjson(String id) => {
  'upstream_id': id,
  'position': 0,
  'enabled': true,
  'weight': 1,
  'routing': const {},
  'upstream_name': id,
};
