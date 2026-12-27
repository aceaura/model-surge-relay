import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/policy_form.dart';

import 'test_support.dart';

http.Response _jsonOk(Object body) => http.Response(
  jsonEncode(body),
  200,
  headers: const {'content-type': 'application/json; charset=utf-8'},
);

Map<String, dynamic> _binding(String upstreamId) => {
  'upstream_id': upstreamId,
  'position': 0,
  'enabled': true,
  'weight': 1,
  'routing': const {},
  'upstream_name': upstreamId,
};

Policy _editingPolicy() => Policy.fromJson(
  policyJson(
    id: 'p-edit-1',
    name: '回放草稿分组',
    mode: 'failover',
    config: const {'max_attempts': 1},
    upstreams: [_binding('u1'), _binding('u2')],
  ),
);

Map<String, dynamic> _sampleJson(String id, {bool error = false}) => {
  'request_id': id,
  'created_at': '2026-12-25T01:00:00Z',
  'protocol': 'chat_completions',
  'downstream_id': 'ds-1',
  'history_policy_id': 'p-edit-1',
  'history_first_upstream_id': 'u2',
  'history_first_upstream_name': '上游B',
  'history_candidate_ids': ['u2', 'u1'],
  'history_candidate_names': ['上游B', '上游A'],
  'replay_first_upstream_id': error ? '' : 'u1',
  'replay_first_upstream_name': error ? '' : '上游A',
  'replay_candidate_ids': error ? [] : ['u1', 'u2'],
  'replay_candidate_names': error ? [] : ['上游A', '上游B'],
  'first_changed': true,
  'order_changed': !error,
  if (error) 'replay_error': 'no_available_candidates',
};

Map<String, dynamic> _replayResultJson() => {
  'policy_id': 'p-edit-1',
  'downstream_id': '',
  'policy_mode': 'failover',
  'since_hours': 24,
  'limit': 50,
  'sample_count': 3,
  'evaluated_count': 2,
  'skipped_count': 1,
  'no_candidate_count': 1,
  'first_changed_count': 1,
  'order_changed_count': 1,
  'first_change_rate': 0.5,
  'order_change_rate': 0.5,
  'samples': [_sampleJson('req-ok'), _sampleJson('req-nc', error: true)],
  'limitations': ['限制说明一：脱敏预览近似', '限制说明二：当前快照'],
};

Future<void> _tap(WidgetTester tester, Finder finder) async {
  await tester.ensureVisible(finder);
  await tester.pumpAndSettle();
  await tester.tap(finder);
  await tester.pumpAndSettle();
}

Future<void> _enterByKey(WidgetTester tester, String key, String value) async {
  final finder = find.byKey(Key(key));
  await tester.ensureVisible(finder);
  await tester.pumpAndSettle();
  await tester.enterText(finder, value);
  await tester.pumpAndSettle();
}

Future<void> _openDryRunSection(WidgetTester tester) async {
  await _tap(tester, find.text('草稿试算与改前对比'));
}

void main() {
  test('PolicyReplayResult.fromJson 完整解析与空样本默认值', () {
    final parsed = PolicyReplayResult.fromJson(_replayResultJson());
    expect(parsed.policyId, 'p-edit-1');
    expect(parsed.policyMode, 'failover');
    expect(parsed.sampleCount, 3);
    expect(parsed.evaluatedCount, 2);
    expect(parsed.skippedCount, 1);
    expect(parsed.noCandidateCount, 1);
    expect(parsed.firstChangeRate, 0.5);
    expect(parsed.orderChangeRate, 0.5);
    expect(parsed.samples, hasLength(2));
    expect(parsed.samples[0].requestId, 'req-ok');
    expect(parsed.samples[0].firstChanged, isTrue);
    expect(parsed.samples[0].orderChanged, isTrue);
    expect(parsed.samples[0].replayError, isNull);
    expect(parsed.samples[0].replayCandidateNames, ['上游A', '上游B']);
    expect(parsed.samples[1].replayError, 'no_available_candidates');
    expect(parsed.samples[1].orderChanged, isFalse);
    expect(parsed.limitations, ['限制说明一：脱敏预览近似', '限制说明二：当前快照']);

    final empty = PolicyReplayResult.fromJson(const {'samples': null});
    expect(empty.samples, isEmpty);
    expect(empty.limitations, isEmpty);
    expect(empty.firstChangeRate, 0);
    expect(empty.sinceHours, 24);
    expect(empty.limit, 50);
  });

  testWidgets('编辑态回放默认取当前分组 ID，展示汇总、近似说明与逐样本对照且不写库', (tester) async {
    final replayBodies = <Map<String, dynamic>>[];
    final nonReplayWrites = <String>[];
    final client = fakeClient((request) async {
      if (request.method == 'POST' &&
          request.url.path == '/admin/policies/dry-run-replay') {
        replayBodies.add(jsonDecode(request.body) as Map<String, dynamic>);
        return _jsonOk(_replayResultJson());
      }
      if (request.method != 'GET') {
        nonReplayWrites.add('${request.method} ${request.url.path}');
      }
      return _jsonOk(const {});
    });

    await pumpPage(
      tester,
      PolicyForm(
        client: client,
        upstreams: [
          Upstream.fromJson(upstreamJson(id: 'u1', name: '上游A')),
          Upstream.fromJson(upstreamJson(id: 'u2', name: '上游B')),
        ],
        editing: _editingPolicy(),
        onDone: (_) {},
      ),
    );

    await _openDryRunSection(tester);
    expect(
      tester
          .widget<TextField>(
            find.byKey(const Key('policy-replay-since-hours-field')),
          )
          .controller!
          .text,
      '24',
    );
    expect(
      tester
          .widget<TextField>(find.byKey(const Key('policy-replay-limit-field')))
          .controller!
          .text,
      '50',
    );

    await _tap(tester, find.byKey(const Key('policy-replay-run')));

    expect(replayBodies, hasLength(1));
    final body = replayBodies.single;
    expect(body['policy_id'], 'p-edit-1');
    expect(body.containsKey('downstream_id'), isFalse);
    expect(body['since_hours'], 24);
    expect(body['limit'], 50);
    expect((body['policy'] as Map<String, dynamic>)['mode'], 'failover');
    expect(nonReplayWrites, isEmpty);

    expect(find.text('首选变化 50.0%（1）'), findsOneWidget);
    expect(find.text('顺序变化 50.0%（1）'), findsOneWidget);
    expect(find.text('回放无候选 1 条'), findsOneWidget);
    expect(find.text('近似口径与限制说明'), findsOneWidget);
    expect(find.text('• 限制说明一：脱敏预览近似'), findsOneWidget);
    expect(
      find.byKey(const Key('policy-replay-sample-req-ok')),
      findsOneWidget,
    );
    expect(
      find.byKey(const Key('policy-replay-sample-req-nc')),
      findsOneWidget,
    );
    expect(find.textContaining('历史首选：上游B'), findsNWidgets(2));
    expect(find.text('回放无可用候选：当前草稿下候选全部被过滤或排除'), findsOneWidget);
    expect(find.text('首选变化'), findsNWidgets(2));
    expect(find.text('顺序变化'), findsOneWidget);
    expect(find.text('顺序一致'), findsOneWidget);
  });

  testWidgets('回放参数本地校验拦截非法输入，合法自定义过滤透传且不触发整表保存', (tester) async {
    final replayBodies = <Map<String, dynamic>>[];
    final otherWrites = <String>[];
    final client = fakeClient((request) async {
      if (request.method == 'POST' &&
          request.url.path == '/admin/policies/dry-run-replay') {
        replayBodies.add(jsonDecode(request.body) as Map<String, dynamic>);
        return _jsonOk(_replayResultJson());
      }
      if (request.method != 'GET') {
        otherWrites.add('${request.method} ${request.url.path}');
      }
      return _jsonOk(const {});
    });

    // 新建态（editing=null，名称也为空）：验证只校验回放参数，不调整表 Form.validate。
    await pumpPage(
      tester,
      PolicyForm(
        client: client,
        upstreams: [Upstream.fromJson(upstreamJson(id: 'u1', name: '上游A'))],
        onDone: (_) {},
      ),
    );
    await _openDryRunSection(tester);

    await _tap(tester, find.byKey(const Key('policy-replay-run')));
    expect(replayBodies, isEmpty);
    expect(find.text('请填写历史分组 ID 或历史下游 ID 以筛选回放样本'), findsOneWidget);

    await _enterByKey(tester, 'policy-replay-policy-id-field', 'pol-hist-9');
    for (final bad in ['0', '-1', '721', 'abc', '']) {
      await _enterByKey(tester, 'policy-replay-since-hours-field', bad);
      await _tap(tester, find.byKey(const Key('policy-replay-run')));
      expect(
        replayBodies,
        isEmpty,
        reason: 'since_hours "$bad" must be blocked',
      );
      expect(find.text('回溯时长须为 1–720 的整数'), findsOneWidget);
    }

    await _enterByKey(tester, 'policy-replay-since-hours-field', '72');
    for (final bad in ['0', '-2', '101', 'abc']) {
      await _enterByKey(tester, 'policy-replay-limit-field', bad);
      await _tap(tester, find.byKey(const Key('policy-replay-run')));
      expect(replayBodies, isEmpty, reason: 'limit "$bad" must be blocked');
      expect(find.text('样本上限须为 1–100 的整数'), findsOneWidget);
    }

    await _enterByKey(tester, 'policy-replay-limit-field', '10');
    await _enterByKey(tester, 'policy-replay-downstream-id-field', 'ds-hist-3');
    await _tap(tester, find.byKey(const Key('policy-replay-run')));

    expect(replayBodies, hasLength(1));
    final body = replayBodies.single;
    expect(body['policy_id'], 'pol-hist-9');
    expect(body['downstream_id'], 'ds-hist-3');
    expect(body['since_hours'], 72);
    expect(body['limit'], 10);
    expect(otherWrites, isEmpty);
    expect(find.text('回溯时长须为 1–720 的整数'), findsNothing);
    expect(find.text('样本上限须为 1–100 的整数'), findsNothing);
  });

  testWidgets('新建态仅填历史下游 ID 不带 policy_id；后端 400 错误展示中文 message', (
    tester,
  ) async {
    final replayBodies = <Map<String, dynamic>>[];
    final client = fakeClient((request) async {
      if (request.method == 'POST' &&
          request.url.path == '/admin/policies/dry-run-replay') {
        replayBodies.add(jsonDecode(request.body) as Map<String, dynamic>);
        return http.Response(
          jsonEncode({
            'error': {
              'code': 'invalid_request',
              'message': '后端拒绝：回放窗口超限',
              'field': 'since_hours',
            },
          }),
          400,
          headers: const {'content-type': 'application/json; charset=utf-8'},
        );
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
    await _openDryRunSection(tester);
    await _enterByKey(tester, 'policy-replay-downstream-id-field', 'ds-only');
    await _tap(tester, find.byKey(const Key('policy-replay-run')));

    expect(replayBodies, hasLength(1));
    expect(replayBodies.single.containsKey('policy_id'), isFalse);
    expect(replayBodies.single['downstream_id'], 'ds-only');
    expect(find.textContaining('后端拒绝：回放窗口超限'), findsOneWidget);
    expect(find.byKey(const Key('policy-replay-limitations')), findsNothing);
  });
}
