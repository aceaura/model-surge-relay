import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/api_client.dart';
import 'package:msr_admin/main.dart';
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/policies_page.dart';
import 'package:msr_admin/pages/policy_tuning_card.dart';
import 'package:msr_admin/policy_tuning.dart';
import 'package:msr_admin/settings_store.dart';
import 'package:msr_admin/theme.dart';

import 'test_support.dart';

http.Response _jsonOk(Object body) => http.Response(
  jsonEncode(body),
  200,
  headers: const {'content-type': 'application/json; charset=utf-8'},
);

Future<void> _tap(WidgetTester tester, Finder finder) async {
  await tester.ensureVisible(finder);
  await tester.pumpAndSettle();
  await tester.tap(finder);
  await tester.pumpAndSettle();
}

Map<String, dynamic> _bJson(
  String upstreamId, {
  int weight = 1,
  bool enabled = true,
}) => policyUpstreamBindingJson(
  upstreamId: upstreamId,
  weight: weight,
  enabled: enabled,
);

PolicyUpstreamBinding _binding(
  String upstreamId, {
  bool enabled = true,
  int position = 0,
  int weight = 1,
}) => PolicyUpstreamBinding(
  upstreamId: upstreamId,
  upstream: Upstream.fromJson(upstreamJson(id: upstreamId)),
  enabled: enabled,
  position: position,
  weight: weight,
);

Policy _policy(
  List<PolicyUpstreamBinding> members, {
  String id = 'p1',
  String name = '分组A',
  String mode = 'failover',
  bool enabled = true,
}) => Policy(
  id: id,
  name: name,
  mode: mode,
  enabled: enabled,
  upstreams: members,
  updatedAt: DateTime.utc(2026, 12, 25, 10, 0, 0),
);

BreakdownRow _row(
  String id, {
  int requests = 20,
  double? successRate = 0.95,
  double? avgDurationMs = 500,
}) => BreakdownRow(
  id: id,
  name: id,
  requests: requests,
  successRate: successRate,
  avgDurationMs: avgDurationMs,
);

PolicyComparisonRow _cmp(
  String policyId, {
  String? policyName,
  int requests = 20,
  double? successRate = 0.95,
  double? retryRate = 0.12,
  double? switchRate = 0.08,
}) => PolicyComparisonRow(
  policyId: policyId,
  policyName: policyName ?? policyId,
  mode: 'failover',
  requests: requests,
  successRate: successRate,
  retryRate: retryRate,
  switchRate: switchRate,
  ttfbP50Ms: 210,
  ttfbP95Ms: 880,
);

RuntimeState _rt(
  String upstreamId, {
  bool cooling = false,
  int level = 0,
  String reason = '',
  int failures = 0,
}) => RuntimeState(
  upstreamId: upstreamId,
  upstreamName: upstreamId,
  enabled: true,
  hasRecord: true,
  cooling: cooling,
  cooldownLevel: level,
  cooldownReason: reason,
  consecutiveFailures: failures,
);

List<PolicyTuningAdvice> _r1Of({
  required double? firstMs,
  required double? secondMs,
  double? firstRate = 0.9,
  double? secondRate = 0.9,
  int firstReq = 10,
  int secondReq = 10,
  String mode = 'failover',
  bool includeFirstRow = true,
  bool includeSecondRow = true,
}) {
  final policy = _policy([_binding('u1'), _binding('u2')], mode: mode);
  final rows = <BreakdownRow>[
    if (includeFirstRow)
      _row(
        'u1',
        requests: firstReq,
        successRate: firstRate,
        avgDurationMs: firstMs,
      ),
    if (includeSecondRow)
      _row(
        'u2',
        requests: secondReq,
        successRate: secondRate,
        avgDurationMs: secondMs,
      ),
  ];
  return buildPolicyTuningAdvice(
    policy: policy,
    upstreamRows: rows,
  ).where((a) => a.kind == 'promote_faster').toList();
}

Future<void> _pumpCard(
  WidgetTester tester,
  Widget card, {
  Size size = const Size(1500, 1100),
}) async {
  tester.view.physicalSize = size;
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(
    MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: SingleChildScrollView(child: card)),
    ),
  );
  await tester.pumpAndSettle();
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  const timezoneChannel = MethodChannel('flutter_timezone');
  setUp(() {
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(
          timezoneChannel,
          (call) async => 'Asia/Shanghai',
        );
  });
  tearDown(() {
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(timezoneChannel, null);
  });

  group('buildPolicyTuningAdvice 纯函数', () {
    test('R1 触发并生成不可变交换草稿，跳过禁用首成员', () {
      final members = [
        _binding('uDis', enabled: false),
        _binding('u1'),
        _binding('u2', weight: 7),
        _binding('u3'),
      ];
      final policy = _policy(members);
      final advice = buildPolicyTuningAdvice(
        policy: policy,
        windowLabel: '近 15 分钟',
        upstreamRows: [
          _row('uDis', requests: 50, avgDurationMs: 50, successRate: 1),
          _row('u1', requests: 20, avgDurationMs: 1000, successRate: 0.95),
          _row('u2', requests: 20, avgDurationMs: 600, successRate: 0.96),
          _row('u3', requests: 20, avgDurationMs: 900, successRate: 0.99),
        ],
      );
      expect(advice, hasLength(1));
      final item = advice.single;
      expect(item.kind, 'promote_faster');
      expect(item.id, 'promote:p1:u2');
      expect(item.actionable, isTrue);
      expect(item.baseUpdatedAt, policy.updatedAt);
      expect(item.targetUpstreams!.map((b) => b.upstreamId).toList(), [
        'uDis',
        'u2',
        'u1',
        'u3',
      ]);
      expect(item.targetUpstreams!.map((b) => b.position).toList(), [
        0,
        1,
        2,
        3,
      ]);
      expect(item.targetUpstreams![1].weight, 7);
      expect(item.targetUpstreams!.map((b) => b.enabled).toList(), [
        false,
        true,
        true,
        true,
      ]);
      // 原对象不可变
      expect(policy.upstreams.map((b) => b.upstreamId).toList(), [
        'uDis',
        'u1',
        'u2',
        'u3',
      ]);
      expect(item.evidenceLines.join('\n'), contains('40.0%'));
      expect(item.evidenceLines.join('\n'), contains('近 15 分钟'));
      expect(item.evidenceLines.join('\n'), contains('判定线 ≥30%'));
      expect(item.actionLines.join('\n'), contains('交换'));
    });

    test('R1 恰好 30% 阈值、1e-6 容差、样本、成功率与正耗时护栏', () {
      expect(_r1Of(firstMs: 1000, secondMs: 700), hasLength(1));
      expect(_r1Of(firstMs: 1000, secondMs: 700.0000005), hasLength(1));
      expect(_r1Of(firstMs: 1000, secondMs: 700.01), isEmpty);
      expect(_r1Of(firstMs: 1000, secondMs: 701), isEmpty);
      expect(
        _r1Of(firstMs: 1000, secondMs: 600, firstRate: 0.90, secondRate: 0.90),
        hasLength(1),
      );
      expect(
        _r1Of(firstMs: 1000, secondMs: 600, firstRate: 0.90, secondRate: 0.899),
        isEmpty,
      );
      expect(
        _r1Of(firstMs: 1000, secondMs: 600, firstRate: 0.90, secondRate: 0.901),
        hasLength(1),
      );
      expect(_r1Of(firstMs: 1000, secondMs: 600, firstReq: 9), isEmpty);
      expect(_r1Of(firstMs: 1000, secondMs: 600, secondReq: 9), isEmpty);
      expect(_r1Of(firstMs: 0, secondMs: 0), isEmpty);
      expect(_r1Of(firstMs: null, secondMs: 100), isEmpty);
      expect(_r1Of(firstMs: 1000, secondMs: null), isEmpty);
      expect(_r1Of(firstMs: 1000, secondMs: 600, firstRate: null), isEmpty);
      expect(_r1Of(firstMs: 1000, secondMs: 600, secondRate: null), isEmpty);
      expect(
        _r1Of(firstMs: 1000, secondMs: 600, includeFirstRow: false),
        isEmpty,
      );
      expect(
        _r1Of(firstMs: 1000, secondMs: 600, includeSecondRow: false),
        isEmpty,
      );

      final oneEnabled = _policy([
        _binding('u1'),
        _binding('u2', enabled: false),
      ]);
      expect(
        buildPolicyTuningAdvice(
          policy: oneEnabled,
          upstreamRows: [
            _row('u1', avgDurationMs: 1000),
            _row('u2', avgDurationMs: 100),
          ],
        ),
        isEmpty,
      );
    });

    test('R1 仅对 failover/sticky_failover 生效，禁用分组不产任何建议', () {
      const nonOrderModes = [
        'round_robin',
        'weighted_random',
        'weighted_round_robin',
        'random',
        'least_inflight',
        'adaptive',
        'quota_aware',
        'cost_first',
        'session_affinity',
        'rule_based',
      ];
      for (final mode in nonOrderModes) {
        expect(
          _r1Of(firstMs: 1000, secondMs: 500, mode: mode),
          isEmpty,
          reason: 'mode=$mode 不应产 R1',
        );
      }
      expect(
        _r1Of(firstMs: 1000, secondMs: 500, mode: 'failover'),
        hasLength(1),
      );
      expect(
        _r1Of(firstMs: 1000, secondMs: 500, mode: 'sticky_failover'),
        hasLength(1),
      );

      final disabled = _policy([
        _binding('u1'),
        _binding('u2'),
      ], enabled: false);
      expect(
        buildPolicyTuningAdvice(
          policy: disabled,
          upstreamRows: [
            _row('u1', avgDurationMs: 1000, successRate: 0.99),
            _row('u2', avgDurationMs: 200, successRate: 0.1),
          ],
          comparisons: [
            _cmp('p1', successRate: 0.1),
            _cmp('p2', successRate: 0.99),
          ],
          runtimeStates: [_rt('u1', cooling: true, reason: 'rate_limit')],
        ),
        isEmpty,
      );
    });

    test('R2 加权模式减半向下取整仅改目标权重，下限 1 转人工提示', () {
      for (final mode in ['weighted_random', 'weighted_round_robin']) {
        final policy = _policy([
          _binding('uGood', weight: 10),
          _binding('uBad1', weight: 10),
          _binding('uBad2', weight: 3),
          _binding('uFloor', weight: 1),
        ], mode: mode);
        final advice = buildPolicyTuningAdvice(
          policy: policy,
          upstreamRows: [
            _row('uGood', successRate: 0.95),
            _row('uBad1', successRate: 0.80),
            _row('uBad2', successRate: 0.85),
            _row('uFloor', successRate: 0.85),
          ],
        );
        final r2 = advice.where((a) => a.kind == 'low_success').toList();
        expect(r2, hasLength(3));
        expect(r2.map((a) => a.id).toList(), [
          'low-success:p1:uBad1',
          'low-success:p1:uBad2',
          'low-success:p1:uFloor',
        ]);

        expect(r2[0].actionable, isTrue);
        expect(r2[0].targetUpstreams!.map((b) => b.weight).toList(), [
          10,
          5,
          3,
          1,
        ]);
        expect(r2[0].targetUpstreams!.map((b) => b.upstreamId).toList(), [
          'uGood',
          'uBad1',
          'uBad2',
          'uFloor',
        ]);
        expect(r2[0].actionLines.join('\n'), contains('10 → 5'));
        expect(r2[0].evidenceLines.join('\n'), contains('15.0 个百分点'));

        expect(r2[1].actionable, isTrue);
        expect(r2[1].targetUpstreams!.map((b) => b.weight).toList(), [
          10,
          10,
          1,
          1,
        ]);
        expect(r2[1].evidenceLines.join('\n'), contains('10.0 个百分点'));

        expect(r2[2].actionable, isFalse);
        expect(r2[2].targetUpstreams, isNull);
        expect(r2[2].actionLines.join('\n'), contains('下限 1'));
      }
    });

    test('R2 恰好 10pp 浮点边界、参照兄弟样本与启用资格护栏', () {
      List<PolicyTuningAdvice> run({
        double mRate = 0.85,
        int mReq = 20,
        double? mSuccess = -1,
        List<PolicyUpstreamBinding>? members,
        List<BreakdownRow>? rows,
        String mode = 'weighted_random',
      }) {
        final policy = _policy(
          members ?? [_binding('m'), _binding('pA')],
          mode: mode,
        );
        final stats =
            rows ??
            [
              _row('m', requests: mReq, successRate: mRate),
              _row('pA', requests: 20, successRate: 0.95),
            ];
        return buildPolicyTuningAdvice(
          policy: policy,
          upstreamRows: stats,
        ).where((a) => a.kind == 'low_success').toList();
      }

      // 0.95 - 0.85 在 IEEE754 下为 0.09999999999999998，依赖 1e-9 容差触发。
      expect(run(mRate: 0.85), hasLength(1));
      expect(run(mRate: 0.851), isEmpty);
      expect(run(mRate: 0.80, mReq: 9), isEmpty);

      // 兄弟 pSmall 有 9 次尝试（0.99 成功率），不能作参照；合格参照只有 pA(0.95)。
      final smallPeer = run(
        members: [_binding('m'), _binding('pSmall'), _binding('pA')],
        rows: [
          _row('m', successRate: 0.88),
          _row('pSmall', requests: 9, successRate: 0.99),
          _row('pA', requests: 10, successRate: 0.95),
        ],
      );
      expect(smallPeer, isEmpty);

      // 最佳参照（而非最小参照）：pA=0.95、pB=0.88、m=0.80 → 只对 pA 差 15pp。
      final bestOnly = run(
        members: [_binding('m'), _binding('pA'), _binding('pB')],
        rows: [
          _row('m', successRate: 0.80),
          _row('pA', successRate: 0.95),
          _row('pB', successRate: 0.88),
        ],
      );
      expect(bestOnly, hasLength(1));
      expect(bestOnly.single.evidenceLines.join('\n'), contains('「pA」'));
      expect(bestOnly.single.evidenceLines.join('\n'), contains('95.0%'));

      // 禁用兄弟高成功率不作参照：只看启用 pA(0.95) 与 m(0.88) 差 7pp 不触发。
      final disabledPeer = run(
        members: [
          _binding('m'),
          _binding('pDis', enabled: false),
          _binding('pA'),
        ],
        rows: [
          _row('m', successRate: 0.88),
          _row('pDis', successRate: 0.99),
          _row('pA', successRate: 0.95),
        ],
      );
      expect(disabledPeer, isEmpty);

      expect(
        run(mSuccess: 0, rows: [_row('m', successRate: null), _row('pA')]),
        isEmpty,
      );
      expect(
        run(
          rows: [
            _row('m', successRate: 0.80),
            _row('pNull', successRate: null),
            _row('pA', successRate: 0.95),
          ],
        ).where((a) => a.id == 'low-success:p1:m'),
        hasLength(1),
      );

      final adaptive = run(mode: 'adaptive', mRate: 0.80);
      expect(adaptive, hasLength(1));
      expect(adaptive.single.actionable, isFalse);
      expect(adaptive.single.targetUpstreams, isNull);
      expect(
        adaptive.single.actionLines.join('\n'),
        contains(policyModeLabel('adaptive')),
      );
    });

    test('R2 顺序敏感模式后移一位跳过禁用成员，队尾只给人工提示', () {
      final policy = _policy([
        _binding('u1'),
        _binding('uBad'),
        _binding('uDis', enabled: false),
        _binding('uNext'),
      ]);
      final advice = buildPolicyTuningAdvice(
        policy: policy,
        upstreamRows: [
          _row('u1', successRate: 0.95),
          _row('uBad', successRate: 0.80),
          _row('uDis', successRate: 0.10),
          _row('uNext', successRate: 0.95),
        ],
      );
      expect(advice, hasLength(1));
      final item = advice.single;
      expect(item.kind, 'low_success');
      expect(item.actionable, isTrue);
      expect(item.targetUpstreams!.map((b) => b.upstreamId).toList(), [
        'u1',
        'uNext',
        'uDis',
        'uBad',
      ]);
      expect(item.targetUpstreams!.map((b) => b.position).toList(), [
        0,
        1,
        2,
        3,
      ]);
      expect(item.actionLines.join('\n'), contains('uNext'));
      // 原对象不变
      expect(policy.upstreams[1].upstreamId, 'uBad');

      final tailPolicy = _policy([
        _binding('u1'),
        _binding('uBad'),
        _binding('uDis', enabled: false),
      ]);
      final tailAdvice = buildPolicyTuningAdvice(
        policy: tailPolicy,
        upstreamRows: [
          _row('u1', successRate: 0.95),
          _row('uBad', successRate: 0.80),
          _row('uDis', successRate: 0.99),
        ],
      );
      expect(tailAdvice, hasLength(1));
      expect(tailAdvice.single.actionable, isFalse);
      expect(tailAdvice.single.targetUpstreams, isNull);
      expect(tailAdvice.single.actionLines.join('\n'), contains('已处于启用成员队尾'));

      final sticky = buildPolicyTuningAdvice(
        policy: _policy([
          _binding('u1'),
          _binding('uBad'),
          _binding('uNext'),
        ], mode: 'sticky_failover'),
        upstreamRows: [
          _row('u1', successRate: 0.95),
          _row('uBad', successRate: 0.80),
          _row('uNext', successRate: 0.95),
        ],
      );
      expect(sticky.single.targetUpstreams!.map((b) => b.upstreamId), [
        'u1',
        'uNext',
        'uBad',
      ]);
    });

    test('R3 冷却只评估本组启用且 cooling==true 的成员并保留原因码', () {
      final policy = _policy([
        _binding('uCool'),
        _binding('uNotCool'),
        _binding('uDis', enabled: false),
      ]);
      final advice = buildPolicyTuningAdvice(
        policy: policy,
        windowLabel: '近 1 小时',
        upstreamRows: const [],
        runtimeStates: [
          _rt(
            'uCool',
            cooling: true,
            level: 2,
            reason: 'rate_limit',
            failures: 5,
          ),
          _rt('uNotCool', cooling: false, level: 3, reason: 'upstream_5xx'),
          _rt('uDis', cooling: true, level: 1, reason: 'permission'),
          _rt('uOther', cooling: true, level: 1, reason: 'transport'),
        ],
      );
      expect(advice, hasLength(1));
      final item = advice.single;
      expect(item.kind, 'cooling_review');
      expect(item.id, 'cooling:p1:uCool');
      expect(item.cooldownReason, 'rate_limit');
      expect(item.actionable, isFalse);
      expect(item.targetUpstreams, isNull);
      expect(item.evidenceLines.join('\n'), contains('连续失败 5 次'));
      expect(item.evidenceLines.join('\n'), contains('冷却等级 2'));
      expect(item.evidenceLines.join('\n'), contains('近 1 小时 内无该上游尝试记录'));
      expect(item.actionLines.join('\n'), contains('限额'));
    });

    test('R4 横比落后阈值、本组与他组样本护栏与横比指标展示', () {
      final policy = _policy([_binding('u1')]);
      List<PolicyTuningAdvice> lag(List<PolicyComparisonRow> comparisons) =>
          buildPolicyTuningAdvice(
            policy: policy,
            upstreamRows: [_row('u1')],
            comparisons: comparisons,
            windowLabel: '近 24 小时',
          ).where((a) => a.kind == 'group_lag').toList();

      final hit = lag([
        _cmp('p1', policyName: '本组', successRate: 0.85),
        _cmp('p2', policyName: '标杆组', successRate: 0.95),
      ]);
      expect(hit, hasLength(1));
      expect(hit.single.id, 'group-lag:p1');
      expect(hit.single.actionable, isFalse);
      expect(hit.single.targetUpstreams, isNull);
      final text = hit.single.evidenceLines.join('\n');
      expect(text, contains('标杆组'));
      expect(text, contains('95.0%'));
      expect(text, contains('重试率 12.0%'));
      expect(text, contains('切换率 8.0%'));
      expect(text, contains('TTFT P50/P95 210.0 ms / 880.0 ms'));
      expect(text, contains('近 24 小时'));
      expect(hit.single.actionLines.join('\n'), contains('不建议跨分组'));

      expect(
        lag([_cmp('p1', successRate: 0.85), _cmp('p2', successRate: 0.9499)]),
        isEmpty,
      );
      expect(
        lag([
          _cmp('p1', requests: 9, successRate: 0.80),
          _cmp('p2', successRate: 0.95),
        ]),
        isEmpty,
      );
      expect(
        lag([
          _cmp('p1', successRate: 0.85),
          _cmp('pTiny', requests: 9, successRate: 1.0),
          _cmp('pMid', requests: 20, successRate: 0.86),
        ]),
        isEmpty,
      );
      expect(lag([_cmp('p1', successRate: 0.5)]), isEmpty);
      expect(
        lag([_cmp('p1', successRate: null), _cmp('p2', successRate: 0.95)]),
        isEmpty,
      );
    });

    test('多规则同时触发按 R1→R2→R3→R4 固定顺序、id 唯一且草稿互不叠加', () {
      final policy = _policy([
        _binding('u1'),
        _binding('u2'),
        _binding('u3'),
        _binding('u4'),
      ]);
      final advice = buildPolicyTuningAdvice(
        policy: policy,
        upstreamRows: [
          _row('u1', avgDurationMs: 1000, successRate: 0.95),
          _row('u2', avgDurationMs: 600, successRate: 0.95),
          _row('u3', avgDurationMs: 500, successRate: 0.70),
          _row('u4', avgDurationMs: 500, successRate: 0.80),
        ],
        comparisons: [
          _cmp('p1', successRate: 0.60),
          _cmp('pOther', successRate: 0.95),
        ],
        runtimeStates: [
          _rt('u1', cooling: true, reason: 'transport', level: 1, failures: 3),
        ],
      );
      expect(advice.map((a) => a.kind).toList(), [
        'promote_faster',
        'low_success',
        'low_success',
        'cooling_review',
        'group_lag',
      ]);
      expect(advice.map((a) => a.id).toList(), [
        'promote:p1:u2',
        'low-success:p1:u3',
        'low-success:p1:u4',
        'cooling:p1:u1',
        'group-lag:p1',
      ]);
      expect(advice.map((a) => a.id).toSet(), hasLength(5));
      expect(advice[0].targetUpstreams!.map((b) => b.upstreamId), [
        'u2',
        'u1',
        'u3',
        'u4',
      ]);
      expect(advice[1].targetUpstreams!.map((b) => b.upstreamId), [
        'u1',
        'u2',
        'u4',
        'u3',
      ]);
      expect(advice[2].actionable, isFalse);

      final again = buildPolicyTuningAdvice(
        policy: policy,
        upstreamRows: [
          _row('u1', avgDurationMs: 1000, successRate: 0.95),
          _row('u2', avgDurationMs: 600, successRate: 0.95),
          _row('u3', avgDurationMs: 500, successRate: 0.70),
          _row('u4', avgDurationMs: 500, successRate: 0.80),
        ],
        comparisons: [
          _cmp('p1', successRate: 0.60),
          _cmp('pOther', successRate: 0.95),
        ],
        runtimeStates: [
          _rt('u1', cooling: true, reason: 'transport', level: 1, failures: 3),
        ],
      );
      expect(again.map((a) => a.id).toList(), advice.map((a) => a.id).toList());
    });
  });

  group('PolicyTuningCard widget', () {
    testWidgets('from/to 短窗口参数精确、口径文案完整、切窗口重新评估', (tester) async {
      final queries = <(String, String, Map<String, String>)>[];
      final policyDetails = {
        'p1': policyJson(
          id: 'p1',
          name: '主分组',
          mode: 'failover',
          upstreams: [_bJson('u1'), _bJson('u2'), _bJson('u3')],
        ),
        'p2': policyJson(
          id: 'p2',
          name: '参照组',
          mode: 'failover',
          upstreams: [_bJson('uPeer')],
        ),
      };
      final client = fakeClient((request) async {
        final path = request.url.path;
        queries.add((
          request.method,
          path,
          Map<String, String>.from(request.url.queryParameters),
        ));
        if (path == '/admin/usage/policy-comparison') {
          return _jsonOk({
            'rows': [
              {
                'policy_id': 'p1',
                'policy_name': '主分组',
                'mode': 'failover',
                'requests': 40,
                'success_rate': 0.85,
                'retry_rate': 0.1,
                'switch_rate': 0.2,
                'ttfb_p50_ms': 300,
                'ttfb_p95_ms': 900,
              },
              {
                'policy_id': 'p2',
                'policy_name': '参照组',
                'mode': 'failover',
                'requests': 20,
                'success_rate': 0.95,
              },
            ],
          });
        }
        if (path == '/admin/runtime') {
          return _jsonOk({
            'runtime': [
              {
                'upstream_id': 'u1',
                'upstream_name': 'u1',
                'enabled': true,
                'has_record': true,
                'cooling': true,
                'cooldown_reason': 'rate_limit',
                'cooldown_level': 2,
                'consecutive_failures': 4,
              },
            ],
          });
        }
        if (path == '/admin/usage/breakdown') {
          final pid = request.url.queryParameters['policy_id'];
          if (pid == 'p1') {
            return _jsonOk({
              'by': 'upstream',
              'rows': [
                {
                  'id': 'u1',
                  'name': 'u1',
                  'requests': 20,
                  'success_rate': 0.95,
                  'avg_duration_ms': 1000,
                },
                {
                  'id': 'u2',
                  'name': 'u2',
                  'requests': 20,
                  'success_rate': 0.96,
                  'avg_duration_ms': 600,
                },
                {
                  'id': 'u3',
                  'name': 'u3',
                  'requests': 20,
                  'success_rate': 0.70,
                  'avg_duration_ms': 500,
                },
              ],
            });
          }
          return _jsonOk({
            'by': 'upstream',
            'rows': [
              {
                'id': 'uPeer',
                'name': 'uPeer',
                'requests': 20,
                'success_rate': 0.95,
                'avg_duration_ms': 400,
              },
            ],
          });
        }
        if (path.startsWith('/admin/policies/')) {
          final id = path.split('/').last;
          return _jsonOk(policyDetails[id] ?? policyJson(id: id));
        }
        return _jsonOk(const {});
      });

      await _pumpCard(
        tester,
        PolicyTuningCard(
          client: client,
          clock: () => DateTime.utc(2026, 12, 25, 12, 0, 0),
        ),
      );

      final compCalls = queries
          .where((q) => q.$2 == '/admin/usage/policy-comparison')
          .toList();
      expect(compCalls, isNotEmpty);
      final first = compCalls.first.$3;
      expect(first.containsKey('range'), isFalse);
      expect(
        DateTime.parse(first['from']!).toUtc(),
        DateTime.utc(2026, 12, 25, 11, 45, 0),
      );
      expect(
        DateTime.parse(first['to']!).toUtc(),
        DateTime.utc(2026, 12, 25, 12, 0, 0),
      );

      final bdCalls = queries
          .where(
            (q) =>
                q.$2 == '/admin/usage/breakdown' && q.$3['policy_id'] == 'p1',
          )
          .toList();
      expect(bdCalls, isNotEmpty);
      expect(bdCalls.first.$3['by'], 'upstream');
      expect(bdCalls.first.$3.containsKey('range'), isFalse);
      expect(
        DateTime.parse(bdCalls.first.$3['from']!).toUtc(),
        DateTime.utc(2026, 12, 25, 11, 45, 0),
      );

      expect(find.textContaining('非 TTFT P95'), findsWidgets);
      expect(find.textContaining('非厂商账单'), findsWidgets);
      expect(find.textContaining('绝不自动生效'), findsOneWidget);
      expect(find.textContaining('手动保存'), findsWidgets);

      expect(
        find.byKey(const Key('usage-tuning-item-promote:p1:u2')),
        findsOneWidget,
      );
      expect(
        find.byKey(const Key('usage-tuning-apply-promote:p1:u2')),
        findsOneWidget,
      );
      // u3 是末位启用成员：R2 为纯提示，无「一键填入草稿」按钮。
      expect(
        find.byKey(const Key('usage-tuning-item-low-success:p1:u3')),
        findsOneWidget,
      );
      expect(
        find.byKey(const Key('usage-tuning-apply-low-success:p1:u3')),
        findsNothing,
      );
      // 冷却卡有中文原因与运行态入口，无调权草稿按钮。
      expect(
        find.byKey(const Key('usage-tuning-item-cooling:p1:u1')),
        findsOneWidget,
      );
      expect(
        find.byKey(const Key('usage-tuning-reason-cooling:p1:u1')),
        findsOneWidget,
      );
      expect(find.text('冷却原因：限流'), findsOneWidget);
      expect(
        find.byKey(const Key('usage-tuning-apply-cooling:p1:u1')),
        findsNothing,
      );
      expect(
        find.byKey(const Key('usage-tuning-runtime-cooling:p1:u1')),
        findsOneWidget,
      );
      expect(
        find.byKey(const Key('usage-tuning-item-group-lag:p1')),
        findsOneWidget,
      );
      expect(
        find.byKey(const Key('usage-tuning-apply-group-lag:p1')),
        findsNothing,
      );
      expect(
        find.byKey(const Key('usage-tuning-comparison-promote:p1:u2')),
        findsOneWidget,
      );

      // 切换为近 1 小时
      await _tap(tester, find.byKey(const Key('usage-tuning-window')));
      await _tap(tester, find.text('近 1 小时').last);
      var lastComp = queries
          .where((q) => q.$2 == '/admin/usage/policy-comparison')
          .last
          .$3;
      expect(lastComp.containsKey('range'), isFalse);
      expect(
        DateTime.parse(lastComp['from']!).toUtc(),
        DateTime.utc(2026, 12, 25, 11, 0, 0),
      );
      expect(
        DateTime.parse(lastComp['to']!).toUtc(),
        DateTime.utc(2026, 12, 25, 12, 0, 0),
      );

      // 切换为近 24 小时
      await _tap(tester, find.byKey(const Key('usage-tuning-window')));
      await _tap(tester, find.text('近 24 小时').last);
      lastComp = queries
          .where((q) => q.$2 == '/admin/usage/policy-comparison')
          .last
          .$3;
      expect(
        DateTime.parse(lastComp['from']!).toUtc(),
        DateTime.utc(2026, 12, 24, 12, 0, 0),
      );

      final beforeRefresh = queries
          .where((q) => q.$2 == '/admin/usage/policy-comparison')
          .length;
      await _tap(tester, find.byKey(const Key('usage-tuning-refresh')));
      final afterRefresh = queries
          .where((q) => q.$2 == '/admin/usage/policy-comparison')
          .length;
      expect(afterRefresh, beforeRefresh + 1);
    });

    testWidgets('一键填入草稿只回调 PolicyDraftSeed 绝不发写请求，运行态按钮触发回调', (tester) async {
      final writes = <http.Request>[];
      PolicyDraftSeed? captured;
      var runtimeTaps = 0;
      final detailJson = policyJson(
        id: 'p1',
        name: '主分组',
        mode: 'failover',
        upstreams: [_bJson('u1', weight: 4), _bJson('u2', weight: 2)],
      );
      final client = fakeClient((request) async {
        final path = request.url.path;
        if (request.method != 'GET') writes.add(request);
        if (path == '/admin/usage/policy-comparison') {
          return _jsonOk({
            'rows': [
              {
                'policy_id': 'p1',
                'policy_name': '主分组',
                'requests': 20,
                'success_rate': 0.95,
              },
            ],
          });
        }
        if (path == '/admin/usage/breakdown') {
          return _jsonOk({
            'by': 'upstream',
            'rows': [
              {
                'id': 'u1',
                'requests': 20,
                'success_rate': 0.95,
                'avg_duration_ms': 1000,
              },
              {
                'id': 'u2',
                'requests': 20,
                'success_rate': 0.96,
                'avg_duration_ms': 600,
              },
            ],
          });
        }
        if (path == '/admin/runtime') {
          return _jsonOk({
            'runtime': [
              {
                'upstream_id': 'u1',
                'enabled': true,
                'cooling': true,
                'cooldown_reason': 'rate_limit',
              },
            ],
          });
        }
        if (path == '/admin/policies/p1') return _jsonOk(detailJson);
        return _jsonOk(const {});
      });

      await _pumpCard(
        tester,
        PolicyTuningCard(
          client: client,
          onApplyDraft: (seed) => captured = seed,
          onOpenRuntime: () => runtimeTaps++,
        ),
      );

      await _tap(
        tester,
        find.byKey(const Key('usage-tuning-apply-promote:p1:u2')),
      );
      expect(captured, isNotNull);
      expect(captured!.policyId, 'p1');
      expect(captured!.title, contains('u2'));
      expect(captured!.upstreams.map((b) => b.upstreamId).toList(), [
        'u2',
        'u1',
      ]);
      expect(captured!.upstreams.map((b) => b.position).toList(), [0, 1]);
      expect(captured!.upstreams.map((b) => b.weight).toList(), [2, 4]);
      expect(captured!.baseUpdatedAt, Policy.fromJson(detailJson).updatedAt);
      expect(writes, isEmpty);

      await _tap(
        tester,
        find.byKey(const Key('usage-tuning-runtime-cooling:p1:u1')),
      );
      expect(runtimeTaps, 1);
      expect(writes, isEmpty);
    });

    testWidgets('active=false 不预取，切 active=true 自动评估一次', (tester) async {
      var compCalls = 0;
      final client = fakeClient((request) async {
        if (request.url.path == '/admin/usage/policy-comparison') {
          compCalls++;
          return _jsonOk({'rows': const []});
        }
        if (request.url.path == '/admin/runtime') {
          return _jsonOk({'runtime': const []});
        }
        return _jsonOk(const {});
      });
      await _pumpCard(tester, PolicyTuningCard(client: client, active: false));
      expect(compCalls, 0);
      expect(find.byKey(const Key('usage-tuning-idle')), findsOneWidget);
      expect(find.byKey(const Key('usage-tuning-loading')), findsNothing);

      await tester.pumpWidget(
        MaterialApp(
          theme: buildAppTheme(),
          home: Scaffold(
            body: SingleChildScrollView(
              child: PolicyTuningCard(client: client, active: true),
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();
      expect(compCalls, 1);
      expect(find.byKey(const Key('usage-tuning-empty')), findsOneWidget);
      expect(find.textContaining('窗口内暂无分组调用数据'), findsOneWidget);
    });

    testWidgets('policy-comparison 失败显示错误与重试恢复；运行态失败非致命降级仍出建议', (tester) async {
      var failComparison = true;
      final client = fakeClient((request) async {
        final path = request.url.path;
        if (path == '/admin/usage/policy-comparison') {
          if (failComparison) {
            return http.Response(
              '{"message":"db unavailable"}',
              500,
              headers: const {'content-type': 'application/json'},
            );
          }
          return _jsonOk({
            'rows': [
              {
                'policy_id': 'p1',
                'policy_name': '主分组',
                'requests': 20,
                'success_rate': 0.95,
              },
            ],
          });
        }
        if (path == '/admin/runtime') {
          return http.Response(
            '{"message":"runtime down"}',
            500,
            headers: const {'content-type': 'application/json'},
          );
        }
        if (path == '/admin/usage/breakdown') {
          return _jsonOk({
            'by': 'upstream',
            'rows': [
              {
                'id': 'u1',
                'requests': 20,
                'success_rate': 0.95,
                'avg_duration_ms': 1000,
              },
              {
                'id': 'u2',
                'requests': 20,
                'success_rate': 0.95,
                'avg_duration_ms': 600,
              },
            ],
          });
        }
        if (path == '/admin/policies/p1') {
          return _jsonOk(
            policyJson(id: 'p1', upstreams: [_bJson('u1'), _bJson('u2')]),
          );
        }
        return _jsonOk(const {});
      });

      await _pumpCard(tester, PolicyTuningCard(client: client));
      expect(find.byKey(const Key('usage-tuning-error')), findsOneWidget);
      expect(find.byKey(const Key('usage-tuning-retry')), findsOneWidget);

      failComparison = false;
      await _tap(tester, find.byKey(const Key('usage-tuning-retry')));
      expect(find.byKey(const Key('usage-tuning-error')), findsNothing);
      expect(
        find.byKey(const Key('usage-tuning-item-promote:p1:u2')),
        findsOneWidget,
      );
      expect(
        find.byKey(const Key('usage-tuning-runtime-degraded')),
        findsOneWidget,
      );
      expect(find.textContaining('实时运行态获取失败'), findsOneWidget);
    });

    testWidgets('最多评估前 20 个活跃分组且禁用分组不计入参与评估数', (tester) async {
      var detailCalls = 0;
      final rows = [
        for (var i = 0; i < 23; i++)
          {
            'policy_id': 'p$i',
            'policy_name': '组$i',
            'requests': 20,
            'success_rate': 0.95,
          },
      ];
      final client = fakeClient((request) async {
        final path = request.url.path;
        if (path == '/admin/usage/policy-comparison') {
          return _jsonOk({'rows': rows});
        }
        if (path == '/admin/runtime') return _jsonOk({'runtime': const []});
        if (path == '/admin/usage/breakdown') {
          final pid = request.url.queryParameters['policy_id']!;
          return _jsonOk({
            'by': 'upstream',
            'rows': [
              {
                'id': 'u$pid',
                'requests': 20,
                'success_rate': 0.95,
                'avg_duration_ms': 300,
              },
            ],
          });
        }
        if (path.startsWith('/admin/policies/p')) {
          detailCalls++;
          final id = path.split('/').last;
          return _jsonOk(
            policyJson(
              id: id,
              enabled: id != 'p1',
              upstreams: [_bJson('u$id')],
            ),
          );
        }
        return _jsonOk(const {});
      });

      await _pumpCard(tester, PolicyTuningCard(client: client));
      expect(detailCalls, 20);
      expect(find.byKey(const Key('usage-tuning-empty')), findsOneWidget);
      expect(find.textContaining('已评估 19 个活跃启用分组'), findsOneWidget);
      expect(find.textContaining('参与评估 19 个'), findsOneWidget);
    });

    testWidgets('最小 900x600 窗口下建议卡滚动到底无溢出', (tester) async {
      final client = fakeClient((request) async {
        final path = request.url.path;
        if (path == '/admin/usage/policy-comparison') {
          return _jsonOk({
            'rows': [
              {
                'policy_id': 'p1',
                'policy_name': '分组A',
                'requests': 30,
                'success_rate': 0.60,
                'retry_rate': 0.2,
                'switch_rate': 0.3,
              },
              {
                'policy_id': 'p2',
                'policy_name': '标杆组',
                'requests': 30,
                'success_rate': 0.95,
              },
            ],
          });
        }
        if (path == '/admin/usage/breakdown') {
          return _jsonOk({
            'by': 'upstream',
            'rows': [
              {
                'id': 'u1',
                'requests': 20,
                'success_rate': 0.95,
                'avg_duration_ms': 1000,
              },
              {
                'id': 'u2',
                'requests': 20,
                'success_rate': 0.95,
                'avg_duration_ms': 600,
              },
              {
                'id': 'u3',
                'requests': 20,
                'success_rate': 0.70,
                'avg_duration_ms': 500,
              },
            ],
          });
        }
        if (path == '/admin/runtime') {
          return _jsonOk({
            'runtime': [
              {
                'upstream_id': 'u1',
                'enabled': true,
                'cooling': true,
                'cooldown_reason': 'rate_limit',
                'consecutive_failures': 6,
                'cooldown_level': 3,
              },
            ],
          });
        }
        if (path == '/admin/policies/p1') {
          return _jsonOk(
            policyJson(
              id: 'p1',
              upstreams: [_bJson('u1'), _bJson('u2'), _bJson('u3')],
            ),
          );
        }
        if (path == '/admin/policies/p2') {
          return _jsonOk(policyJson(id: 'p2', upstreams: [_bJson('ux')]));
        }
        return _jsonOk(const {});
      });

      tester.view.physicalSize = const Size(900, 600);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      await tester.pumpWidget(
        MaterialApp(
          theme: buildAppTheme(),
          home: Scaffold(
            body: SingleChildScrollView(
              child: PolicyTuningCard(client: client),
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();
      expect(tester.takeException(), isNull);
      await tester.ensureVisible(
        find.byKey(const Key('usage-tuning-item-group-lag:p1')),
      );
      await tester.pumpAndSettle();
      expect(tester.takeException(), isNull);
      expect(
        find.byKey(const Key('usage-tuning-item-group-lag:p1')),
        findsOneWidget,
      );
    });
  });

  group('PoliciesPage 与 PolicyForm 预填集成', () {
    Map<String, dynamic> detailFixture() => {
      ...policyJson(
        id: 'p1',
        name: '主分组',
        mode: 'weighted_random',
        config: const {
          'max_attempts': 2,
          'retry_on': ['transport'],
        },
        upstreams: [_bJson('u1', weight: 4), _bJson('u2', weight: 2)],
      ),
      'updated_at': '2026-11-28T09:00:00Z',
    };

    PolicyDraftSeed makeSeed(DateTime baseTime) => PolicyDraftSeed(
      policyId: 'p1',
      title: '建议上移 u2',
      baseUpdatedAt: baseTime,
      upstreams: [
        _binding('u2', position: 0, weight: 9),
        _binding('u1', position: 1, weight: 4),
      ],
    );

    Future<
      ({
        ApiClient client,
        List<http.Request> puts,
        List<http.Request> creates,
        ValueNotifier<PolicyDraftSeed?> seedNotifier,
      })
    >
    pumpPolicies(
      WidgetTester tester, {
      Map<String, dynamic>? detailOverride,
      Map<String, dynamic>? rollbackSnapshot,
      ValueNotifier<PolicyDraftSeed?>? seedNotifier,
    }) async {
      final puts = <http.Request>[];
      final creates = <http.Request>[];
      final detail = detailOverride ?? detailFixture();
      var rolledBack = false;
      final notifier = seedNotifier ?? ValueNotifier<PolicyDraftSeed?>(null);
      final client = fakeClient((request) async {
        final path = request.url.path;
        if (request.method == 'PUT' && path == '/admin/policies/p1') {
          puts.add(request);
          return _jsonOk(detail);
        }
        if (request.method == 'POST' && path == '/admin/policies') {
          creates.add(request);
          return _jsonOk(detail);
        }
        if (request.method == 'GET' && path == '/admin/policies') {
          return _jsonOk({
            'policies': [rolledBack ? (rollbackSnapshot ?? detail) : detail],
          });
        }
        if (request.method == 'GET' && path == '/admin/upstreams') {
          return _jsonOk({
            'upstreams': [
              upstreamJson(id: 'u1'),
              upstreamJson(id: 'u2'),
              upstreamJson(id: 'u3'),
            ],
          });
        }
        if (request.method == 'GET' && path == '/admin/policies/p1/revisions') {
          return _jsonOk({
            'revisions': [
              {
                'id': 'r1',
                'policy_id': 'p1',
                'revision': 2,
                'summary': <String>[],
                'snapshot': rollbackSnapshot ?? detail,
              },
            ],
          });
        }
        if (request.method == 'POST' &&
            path == '/admin/policies/p1/revisions/2/rollback') {
          rolledBack = true;
          return _jsonOk(rollbackSnapshot ?? detail);
        }
        if (request.method == 'GET' && path == '/admin/policies/p1') {
          return _jsonOk(rolledBack ? (rollbackSnapshot ?? detail) : detail);
        }
        return _jsonOk(const {});
      });

      await pumpPage(
        tester,
        PoliciesPage(
          client: client,
          onOpenSettings: () {},
          draftSeed: notifier,
        ),
      );
      return (
        client: client,
        puts: puts,
        creates: creates,
        seedNotifier: notifier,
      );
    }

    bool isDryRunExpanded(WidgetTester tester) {
      final aligns = find.ancestor(
        of: find.byKey(const Key('policy-dry-run-compare')),
        matching: find.byType(Align),
      );
      for (final element in aligns.evaluate()) {
        final widget = element.widget as Align;
        if (widget.heightFactor != null) return widget.heightFactor! > 0.5;
      }
      fail('未找到 dry-run 折叠区 Align heightFactor');
    }

    String weightText(WidgetTester tester, String upstreamId) => tester
        .widget<TextFormField>(
          find.byKey(Key('policy-member-weight-$upstreamId')),
        )
        .controller!
        .text;

    testWidgets(
      'draftSeed 预填展示 banner、dirty 立即为真、dry-run 展开且保存前零写、手动保存走 PUT 原 id',
      (tester) async {
        final env = await pumpPolicies(tester);
        final baseTime = Policy.fromJson(detailFixture()).updatedAt!;
        env.seedNotifier.value = makeSeed(baseTime);
        await tester.pumpAndSettle();

        expect(
          find.byKey(const Key('policy-prefill-advice-banner')),
          findsOneWidget,
        );
        final state = tester.state<PoliciesPageState>(
          find.byType(PoliciesPage),
        );
        expect(state.hasDirtyDraft, isTrue);
        expect(isDryRunExpanded(tester), isTrue);

        await tester.ensureVisible(find.byKey(const Key('policy-member-u1')));
        await tester.pumpAndSettle();
        final u2Dy = tester
            .getTopLeft(find.byKey(const Key('policy-member-u2')))
            .dy;
        final u1Dy = tester
            .getTopLeft(find.byKey(const Key('policy-member-u1')))
            .dy;
        expect(u2Dy, lessThan(u1Dy));
        expect(weightText(tester, 'u2'), '9');

        // 保存前没有任何写请求
        expect(env.puts, isEmpty);
        expect(env.creates, isEmpty);

        await _tap(tester, find.widgetWithText(FilledButton, '保存'));
        expect(env.puts, hasLength(1));
        expect(env.creates, isEmpty);
        expect(env.puts.single.url.path, '/admin/policies/p1');
        final body = jsonDecode(env.puts.single.body) as Map<String, dynamic>;
        final sentUpstreams = (body['upstreams'] as List)
            .cast<Map<String, dynamic>>();
        expect(sentUpstreams.map((m) => m['upstream_id']).toList(), [
          'u2',
          'u1',
        ]);
        expect(sentUpstreams.map((m) => m['weight']).toList(), [9, 4]);
        expect(body['name'], '主分组');
        expect(body['mode'], 'weighted_random');
        expect((body['config'] as Map<String, dynamic>)['max_attempts'], 2);

        // 保存成功关闭表单并提示
        expect(
          find.byKey(const Key('policy-prefill-advice-banner')),
          findsNothing,
        );
        expect(find.textContaining('分组配置已保存'), findsWidgets);
      },
    );

    testWidgets('dirty 基线保持服务端原值：预填后改回原顺序与原权重恢复不脏', (tester) async {
      final env = await pumpPolicies(tester);
      final baseTime = Policy.fromJson(detailFixture()).updatedAt!;
      env.seedNotifier.value = makeSeed(baseTime);
      await tester.pumpAndSettle();
      final state = tester.state<PoliciesPageState>(find.byType(PoliciesPage));
      expect(state.hasDirtyDraft, isTrue);

      await _tap(tester, find.byKey(const Key('policy-member-up-u1')));
      expect(state.hasDirtyDraft, isTrue); // u2 权重仍是 9 != 2

      await tester.ensureVisible(
        find.byKey(const Key('policy-member-weight-u2')),
      );
      await tester.pumpAndSettle();
      await tester.enterText(
        find.byKey(const Key('policy-member-weight-u2')),
        '2',
      );
      await tester.pumpAndSettle();
      expect(state.hasDirtyDraft, isFalse);
      expect(
        find.byKey(const Key('policy-prefill-advice-banner')),
        findsOneWidget,
      );
      expect(env.puts, isEmpty);
    });

    testWidgets('普通非预填编辑的 dry-run 折叠区默认收起', (tester) async {
      await pumpPolicies(tester);
      await _tap(tester, find.byTooltip('编辑分组').first);
      expect(
        find.byKey(const Key('policy-prefill-advice-banner')),
        findsNothing,
      );
      expect(isDryRunExpanded(tester), isFalse);
    });

    testWidgets('版本不一致拒填：不进入表单、无 PUT、提示已被修改', (tester) async {
      final env = await pumpPolicies(tester);
      env.seedNotifier.value = makeSeed(DateTime.utc(2026, 11, 28, 10, 0, 0));
      await tester.pumpAndSettle();

      expect(
        find.byKey(const Key('policy-prefill-advice-banner')),
        findsNothing,
      );
      expect(find.widgetWithText(FilledButton, '保存'), findsNothing);
      expect(env.puts, isEmpty);
      expect(env.creates, isEmpty);
      expect(find.textContaining('在建议生成后已被修改'), findsWidgets);
    });

    testWidgets('普通编辑与新建不继承预填：取消放弃后清空预填状态', (tester) async {
      final env = await pumpPolicies(tester);
      final baseTime = Policy.fromJson(detailFixture()).updatedAt!;
      env.seedNotifier.value = makeSeed(baseTime);
      await tester.pumpAndSettle();
      expect(
        find.byKey(const Key('policy-prefill-advice-banner')),
        findsOneWidget,
      );

      await _tap(tester, find.text('取消').last);
      expect(find.text('有未保存改动'), findsOneWidget);
      await _tap(tester, find.text('放弃并离开'));
      expect(
        find.byKey(const Key('policy-prefill-advice-banner')),
        findsNothing,
      );

      // 普通编辑：无 banner，成员与权重回到服务端值
      await _tap(tester, find.byTooltip('编辑分组').first);
      expect(tester.takeException(), isNull);
      expect(
        find.byKey(const Key('policy-prefill-advice-banner')),
        findsNothing,
      );
      expect(weightText(tester, 'u2'), '2');
      expect(weightText(tester, 'u1'), '4');
      await tester.ensureVisible(find.byKey(const Key('policy-member-u1')));
      await tester.pumpAndSettle();
      expect(
        tester.getTopLeft(find.byKey(const Key('policy-member-u1'))).dy,
        lessThan(
          tester.getTopLeft(find.byKey(const Key('policy-member-u2'))).dy,
        ),
      );
      await _tap(tester, find.text('取消').last);

      // 再次预填后放弃，点新建：无 banner、不触发 assert
      env.seedNotifier.value = makeSeed(baseTime);
      await tester.pumpAndSettle();
      expect(
        find.byKey(const Key('policy-prefill-advice-banner')),
        findsOneWidget,
      );
      await _tap(tester, find.text('取消').last);
      await _tap(tester, find.text('放弃并离开'));
      await _tap(tester, find.byKey(const Key('policies-create')));
      expect(tester.takeException(), isNull);
      expect(
        find.byKey(const Key('policy-prefill-advice-banner')),
        findsNothing,
      );
      expect(find.text('新建分组'), findsWidgets);
    });

    testWidgets('预填表单内版本回滚清除预填并展示回滚快照成员与权重', (tester) async {
      final fresh = {
        ...policyJson(
          id: 'p1',
          name: '主分组',
          mode: 'weighted_random',
          upstreams: [_bJson('u1', weight: 8), _bJson('u2', weight: 7)],
        ),
        'updated_at': '2026-11-29T09:00:00Z',
      };
      final env = await pumpPolicies(tester, rollbackSnapshot: fresh);
      final baseTime = Policy.fromJson(detailFixture()).updatedAt!;
      env.seedNotifier.value = makeSeed(baseTime);
      await tester.pumpAndSettle();
      expect(
        find.byKey(const Key('policy-prefill-advice-banner')),
        findsOneWidget,
      );
      expect(weightText(tester, 'u2'), '9');

      await _tap(tester, find.byKey(const Key('policy-revisions-button')));
      await _tap(tester, find.byKey(const Key('policy-rollback-2')));
      await _tap(tester, find.text('确认回滚').last);
      await tester.pumpAndSettle();

      expect(
        find.byKey(const Key('policy-prefill-advice-banner')),
        findsNothing,
      );
      expect(weightText(tester, 'u1'), '8');
      expect(weightText(tester, 'u2'), '7');
      expect(env.puts, isEmpty);
    });
  });

  testWidgets('AdminShell 端到端：用量页一键填入切到分组页预填且不发任何 PUT', (tester) async {
    var putCount = 0;
    final client = ApiClient(
      baseUrl: 'http://relay.test',
      adminKey: 'secret-key-123456',
      httpClient: _ShellTuningHttpClient(onPut: () => putCount++),
    );

    tester.view.physicalSize = const Size(1440, 960);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: AdminShell(store: _FakeStore(), clientFactory: (_) => client),
      ),
    );
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 500));

    await tester.tap(find.text('用量'));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 500));
    await tester.pump(const Duration(milliseconds: 500));

    final applyFinder = find.byKey(
      const Key('usage-tuning-apply-promote:p1:u2'),
    );
    await tester.ensureVisible(applyFinder);
    await tester.pump(const Duration(milliseconds: 300));
    await tester.tap(applyFinder);
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 500));
    await tester.pump(const Duration(milliseconds: 500));

    expect(
      find.byKey(const Key('policy-prefill-advice-banner')),
      findsOneWidget,
    );
    expect(putCount, 0);
    final pageState = tester.state<PoliciesPageState>(
      find.byType(PoliciesPage),
    );
    expect(pageState.hasDirtyDraft, isTrue);
  });

  testWidgets('AdminShell 端到端：建议生成后分组被改时留在用量页拒填且不跳分组页', (tester) async {
    var putCount = 0;
    final httpClient = _ShellTuningHttpClient(onPut: () => putCount++);
    final client = ApiClient(
      baseUrl: 'http://relay.test',
      adminKey: 'secret-key-123456',
      httpClient: httpClient,
    );

    tester.view.physicalSize = const Size(1440, 960);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: AdminShell(store: _FakeStore(), clientFactory: (_) => client),
      ),
    );
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 500));

    await tester.tap(find.text('用量'));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 500));
    await tester.pump(const Duration(milliseconds: 500));

    httpClient.detailUpdatedAt = '2026-11-28T09:05:00Z';

    final applyFinder = find.byKey(
      const Key('usage-tuning-apply-promote:p1:u2'),
    );
    await tester.ensureVisible(applyFinder);
    await tester.pump(const Duration(milliseconds: 300));
    await tester.tap(applyFinder);
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 500));

    expect(applyFinder, findsOneWidget);
    expect(find.text('调参建议卡（确定性规则 · 人工确认）'), findsOneWidget);
    expect(find.textContaining('在建议生成后已被修改'), findsWidgets);
    expect(find.textContaining('未填入草稿'), findsWidgets);
    expect(find.byKey(const Key('policy-prefill-advice-banner')), findsNothing);
    expect(putCount, 0);
  });
}

class _FakeStore extends SettingsStore {
  @override
  Future<Settings> load() async => const Settings(
    baseUrl: 'http://relay.test',
    adminKey: 'secret-key-123456',
  );
  @override
  Future<void> save(Settings settings) async {}
}

class _ShellTuningHttpClient extends http.BaseClient {
  _ShellTuningHttpClient({required this.onPut});

  final VoidCallback onPut;
  String detailUpdatedAt = '2026-11-28T09:00:00Z';

  String _detailJson() => jsonEncode({
    ...policyJson(
      id: 'p1',
      name: '主分组',
      mode: 'failover',
      upstreams: [_bJson('u1'), _bJson('u2')],
    ),
    'updated_at': detailUpdatedAt,
  });

  @override
  Future<http.StreamedResponse> send(http.BaseRequest request) async {
    if (request.method == 'PUT' && request.url.path == '/admin/policies/p1') {
      onPut();
    }
    final path = request.url.path;
    final body = switch (path) {
      '/admin/upstreams' =>
        '{"upstreams":[${jsonEncode(upstreamJson(id: 'u1'))},${jsonEncode(upstreamJson(id: 'u2'))}]}',
      '/admin/policies' =>
        '{"policies":[${jsonEncode(policyJson(id: 'p1', upstreams: [_bJson('u1'), _bJson('u2')]))}]}',
      '/admin/policies/p1' => _detailJson(),
      '/admin/downstreams' => '{"downstreams":[]}',
      '/admin/runtime' => '{"runtime":[]}',
      '/admin/settings' =>
        '{"settings":{"gateway_key":"gateway-secret","cooldown_threshold":3,"cooldown_duration_seconds":60,"response_header_timeout_seconds":60,"log_retention_days":7,"capture_bodies":false},"env":[],"derived":{}}',
      '/admin/chat/sessions' => '{"sessions":[]}',
      '/admin/logs/requests' => '{"items":[],"next_cursor":null}',
      '/admin/usage/summary' => '{"requests":10,"total_tokens":100}',
      '/admin/usage/trend' => '{"points":[]}',
      '/admin/usage/policy-comparison' =>
        '{"rows":[{"policy_id":"p1","policy_name":"主分组","mode":"failover","requests":20,"success_rate":0.95}]}',
      '/admin/usage/breakdown' =>
        request.url.queryParameters['by'] == 'upstream'
            ? '{"by":"upstream","rows":[{"id":"u1","name":"u1","requests":20,"success_rate":0.95,"avg_duration_ms":1000},{"id":"u2","name":"u2","requests":20,"success_rate":0.96,"avg_duration_ms":600}]}'
            : '{"rows":[]}',
      _ => '{"bindings":[]}',
    };
    return http.StreamedResponse(
      Stream.value(utf8.encode(body)),
      200,
      headers: const {'content-type': 'application/json; charset=utf-8'},
    );
  }
}
