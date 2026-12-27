import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/policy_form.dart';
import 'package:msr_admin/pages/upstream_health_tab.dart';
import 'package:msr_admin/ui/styled_dropdown.dart';

import 'test_support.dart';

http.Response _jsonOk(Object body) => http.Response(
  jsonEncode(body),
  200,
  headers: const {'content-type': 'application/json; charset=utf-8'},
);

Map<String, dynamic> _runtimeRow({
  required String id,
  bool cooling = true,
  int level = 0,
  String reason = '',
  int baseSeconds = 60,
  String fingerprint = '',
}) => {
  'upstream_id': id,
  'upstream_name': '上游-$id',
  'policy_ids': ['p1'],
  'policy_names': ['pool'],
  'enabled': true,
  'has_record': true,
  'cooling': cooling,
  if (cooling) 'cooling_until': '2026-12-25T12:30:00Z',
  'consecutive_failures': cooling ? 6 : 0,
  'cooldown_level': level,
  if (reason.isNotEmpty) 'cooldown_reason': reason,
  'cooldown_base_seconds': baseSeconds,
  if (fingerprint.isNotEmpty) 'credential_fingerprint': fingerprint,
  'usage': const {
    'input_tokens': 10,
    'output_tokens': 5,
    'cache_read_tokens': 2,
    'request_count': 8,
  },
  'updated_at': '2026-12-25T12:00:00Z',
};

void main() {
  test('RuntimeState 解析冷却阶梯/原因/指纹并兼容旧响应缺省', () {
    final parsed = RuntimeState.fromJson(_runtimeRow(
      id: 'u1',
      level: 3,
      reason: 'rate_limit',
      baseSeconds: 30,
      fingerprint: 'deadbeef',
    ));
    expect(parsed.cooldownLevel, 3);
    expect(parsed.cooldownReason, 'rate_limit');
    expect(parsed.cooldownBaseSeconds, 30);
    expect(parsed.credentialFingerprint, 'deadbeef');

    final legacy = RuntimeState.fromJson(const {
      'upstream_id': 'u2',
      'upstream_name': 'legacy',
      'enabled': true,
      'has_record': false,
      'cooling': false,
      'consecutive_failures': 0,
    });
    expect(legacy.cooldownLevel, 0);
    expect(legacy.cooldownReason, '');
    expect(legacy.cooldownBaseSeconds, 0);
    expect(legacy.credentialFingerprint, '');
  });

  test('冷却原因与档位中文标签只映射受控枚举，未知原文不回显', () {
    expect(cooldownReasonLabel('rate_limit'), '限流');
    expect(cooldownReasonLabel('permission'), '权限拒绝');
    expect(cooldownReasonLabel('upstream_5xx'), '上游 5xx');
    expect(cooldownReasonLabel('transport'), '传输失败');
    expect(cooldownReasonLabel('stream_idle'), '流空闲超时');
    expect(cooldownReasonLabel('manual'), '手动冷却');
    expect(cooldownReasonLabel(''), '—');
    const rawError = '401 Unauthorized: invalid key sk-secret-leak';
    expect(cooldownReasonLabel(rawError), '—');

    expect(cooldownLevelLabel(0), '基础档');
    expect(cooldownLevelLabel(-1), '基础档');
    expect(cooldownLevelLabel(2), '第 2 档');
  });

  testWidgets('健康页展示冷却档位与受控中文原因且无布局溢出', (tester) async {
    final client = fakeClient(
      (_) async => _jsonOk({
        'runtime': [
          _runtimeRow(id: 'u1', level: 2, reason: 'rate_limit', baseSeconds: 30),
          _runtimeRow(
            id: 'u2',
            cooling: true,
            level: 0,
            reason: 'permission',
            baseSeconds: 15,
          ),
          _runtimeRow(id: 'u3', cooling: false, level: 0),
        ],
      }),
    );
    await pumpPage(
      tester,
      UpstreamHealthTab(client: client, onOpenSettings: () {}),
    );

    expect(find.text('档位 / 原因'), findsOneWidget);
    expect(find.byKey(const Key('upstream-health-ladder-note')), findsOneWidget);
    expect(
      tester
          .widget<Text>(find.byKey(const Key('runtime-cooldown-level-u1')))
          .data,
      '第 2 档',
    );
    expect(
      tester
          .widget<Text>(find.byKey(const Key('runtime-cooldown-reason-u1')))
          .data,
      '限流',
    );
    expect(
      tester
          .widget<Text>(find.byKey(const Key('runtime-cooldown-reason-u2')))
          .data,
      '权限拒绝',
    );
    expect(
      tester
          .widget<Text>(find.byKey(const Key('runtime-cooldown-level-u3')))
          .data,
      '基础档',
    );
    expect(
      tester
          .widget<Text>(find.byKey(const Key('runtime-cooldown-reason-u3')))
          .data,
      '—',
    );
    await tester.ensureVisible(
      find.byKey(const Key('runtime-cooldown-reason-u1')),
    );
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
  });

  testWidgets('调度模式在 failover/sticky_failover 间给出准确回切说明', (tester) async {
    final client = fakeClient((request) async {
      if (request.url.path.contains('upstream')) {
        return _jsonOk({'upstreams': <Object>[]});
      }
      return _jsonOk(const {});
    });
    await pumpPage(
      tester,
      PolicyForm(
        client: client,
        upstreams: [Upstream.fromJson(upstreamJson(id: 'u1', name: '上游A'))],
        onDone: (_) {},
      ),
    );

    Finder hintFinder() => find.byKey(const Key('policy-failover-recovery-hint'));
    await tester.ensureVisible(hintFinder());
    await tester.pumpAndSettle();
    expect(hintFinder(), findsOneWidget);
    expect(
      tester.widget<Text>(hintFinder()).data,
      contains('排前上游冷却恢复后自动回切'),
    );

    Future<void> pickMode(String mode) async {
      final dropdown = tester.widget<StyledDropdown>(
        find.descendant(
          of: find.byKey(const Key('policy-mode-field')),
          matching: find.byType(StyledDropdown),
        ),
      );
      dropdown.onChanged(mode);
      await tester.pumpAndSettle();
    }

    await pickMode('sticky_failover');
    await tester.ensureVisible(hintFinder());
    await tester.pumpAndSettle();
    expect(tester.widget<Text>(hintFinder()).data, contains('原主上游恢复后不自动回切'));
    expect(tester.widget<Text>(hintFinder()).data, contains('需自动回切请选 failover'));

    await pickMode('round_robin');
    expect(hintFinder(), findsNothing);

    await pickMode('failover');
    expect(hintFinder(), findsOneWidget);
    expect(tester.takeException(), isNull);
  });
}
