import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/policy_form.dart';
import 'package:msr_admin/ui/styled_dropdown.dart';

import 'test_support.dart';

Map<String, dynamic> _bindingJson(String upstreamId) => {
  'upstream_id': upstreamId,
  'position': 0,
  'enabled': true,
  'weight': 1,
  'routing': const {},
  'upstream_name': upstreamId,
};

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

Future<void> _enter(WidgetTester tester, String value) async {
  final finder = find.byKey(
    const Key('policy-adaptive-performance-margin-field'),
  );
  await tester.ensureVisible(finder);
  await tester.pumpAndSettle();
  await tester.enterText(finder, value);
  await tester.pumpAndSettle();
}

Future<void> _save(WidgetTester tester) async {
  await _tap(tester, find.widgetWithText(FilledButton, '保存'));
}

Future<void> _setMode(WidgetTester tester, String mode) async {
  final dropdown = tester.widget<StyledDropdown>(
    find.descendant(
      of: find.byKey(const Key('policy-mode-field')),
      matching: find.byType(StyledDropdown),
    ),
  );
  dropdown.onChanged(mode);
  await tester.pumpAndSettle();
}

String? _marginFieldText(WidgetTester tester) => tester
    .widget<TextFormField>(
      find.byKey(const Key('policy-adaptive-performance-margin-field')),
    )
    .controller!
    .text;

Map<String, dynamic>? _marginInAdaptive(Map<String, dynamic> body) =>
    (body['config'] as Map<String, dynamic>)['adaptive']
        as Map<String, dynamic>?;

Policy _adaptivePolicy({
  int? margin,
  String id = 'p1',
  String mode = 'adaptive',
}) {
  return Policy.fromJson(
    policyJson(
      id: id,
      name: '自适应策略',
      mode: mode,
      config: {
        'max_attempts': 3,
        'retry_on': ['transport', 'status_5xx'],
        'retry_backoff_ms': 0,
        'adaptive': {
          'min_samples': 3,
          'explore_every': 16,
          'default_output_tokens': 1024,
          'half_life_seconds': 300,
          'performance_margin': ?margin,
        },
      },
      upstreams: [_bindingJson('u1')],
    ),
  );
}

void main() {
  test('AdaptiveConfig performance_margin 默认省略、非零往返与 copyWith', () {
    const defaults = AdaptiveConfig();
    expect(defaults.performanceMargin, 0);
    expect(defaults.toJson(), const {
      'min_samples': 3,
      'explore_every': 16,
      'default_output_tokens': 1024,
      'half_life_seconds': 300,
    });

    final fromEmpty = AdaptiveConfig.fromJson(const {});
    expect(fromEmpty.performanceMargin, 0);
    expect(fromEmpty.toJson(), defaults.toJson());

    final fromNull = AdaptiveConfig.fromJson(const {
      'performance_margin': null,
    });
    expect(fromNull.performanceMargin, 0);

    const custom = AdaptiveConfig(performanceMargin: 12);
    final json = custom.toJson();
    expect(json['performance_margin'], 12);
    expect(AdaptiveConfig.fromJson(json).performanceMargin, 12);
    expect(custom.copyWith(performanceMargin: 8).performanceMargin, 8);
    expect(custom.copyWith().performanceMargin, 12);
    expect(
      custom
          .copyWith(performanceMargin: 0)
          .toJson()
          .containsKey('performance_margin'),
      isFalse,
    );

    const cfg = StrategyConfig(adaptive: custom);
    expect(
      (cfg.toWriteJson('adaptive')['adaptive']
          as Map<String, dynamic>)['performance_margin'],
      12,
    );
    const zeroCfg = StrategyConfig(adaptive: AdaptiveConfig());
    expect(
      (zeroCfg.toWriteJson('adaptive')['adaptive'] as Map<String, dynamic>)
          .containsKey('performance_margin'),
      isFalse,
    );
  });

  testWidgets('非零 margin 初始回填不脏、保存透传；改为 0 后保存省略键', (tester) async {
    final writes = <Map<String, dynamic>>[];
    final dirtyStates = <bool>[];
    final editing = _adaptivePolicy(margin: 15);
    final client = fakeClient((request) async {
      if (request.method == 'PUT') {
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        writes.add(body);
        return _jsonOk(
          policyJson(
            id: 'p1',
            name: body['name'] as String,
            mode: body['mode'] as String,
            config: body['config'] as Map<String, dynamic>,
            upstreams: [_bindingJson('u1')],
          ),
        );
      }
      return _jsonOk(const {});
    });
    await pumpPage(
      tester,
      PolicyForm(
        client: client,
        upstreams: [Upstream.fromJson(upstreamJson(id: 'u1', name: '上游A'))],
        editing: editing,
        onDone: (_) {},
        onDirtyChanged: dirtyStates.add,
      ),
    );

    expect(_marginFieldText(tester), '15');
    expect(dirtyStates, isEmpty);

    await _save(tester);
    expect(writes, hasLength(1));
    expect(_marginInAdaptive(writes[0])!['performance_margin'], 15);

    await _enter(tester, '0');
    expect(dirtyStates, contains(true));
    await _save(tester);
    expect(writes, hasLength(2));
    expect(
      _marginInAdaptive(writes[1])!.containsKey('performance_margin'),
      isFalse,
    );
  });

  testWidgets('越界与非整数被表单校验拦截，边界 50 与 0 放行', (tester) async {
    final writes = <Map<String, dynamic>>[];
    final editing = _adaptivePolicy();
    final client = fakeClient((request) async {
      if (request.method == 'PUT') {
        writes.add(jsonDecode(request.body) as Map<String, dynamic>);
        return _jsonOk(policyJson());
      }
      return _jsonOk(const {});
    });
    await pumpPage(
      tester,
      PolicyForm(
        client: client,
        upstreams: [Upstream.fromJson(upstreamJson(id: 'u1', name: '上游A'))],
        editing: editing,
        onDone: (_) {},
      ),
    );

    for (final bad in ['51', '-1', 'abc', '']) {
      await _enter(tester, bad);
      await _save(tester);
      expect(writes, isEmpty, reason: 'margin "$bad" should not be saved');
      expect(find.text('近优打散幅度须为 0–50 的整数'), findsOneWidget);
    }

    await _enter(tester, '50');
    await _save(tester);
    expect(writes, hasLength(1));
    expect(_marginInAdaptive(writes[0])!['performance_margin'], 50);
    expect(find.text('近优打散幅度须为 0–50 的整数'), findsNothing);

    await _enter(tester, '0');
    await _save(tester);
    expect(writes, hasLength(2));
    expect(find.text('近优打散幅度须为 0–50 的整数'), findsNothing);
    expect(
      _marginInAdaptive(writes[1])!.containsKey('performance_margin'),
      isFalse,
    );
  });

  testWidgets('非 adaptive 模式切到 adaptive、草稿试算携带 performance_margin 并展示近优中文理由', (
    tester,
  ) async {
    final dryRunBodies = <Map<String, dynamic>>[];
    final writes = <Map<String, dynamic>>[];
    final editing = _adaptivePolicy(mode: 'failover');
    final client = fakeClient((request) async {
      if (request.method == 'POST' &&
          request.url.path == '/admin/policies/dry-run') {
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        dryRunBodies.add(body);
        return _jsonOk({
          'mode': 'adaptive',
          'effective_order': 'adaptive',
          'max_attempts': 3,
          'candidates': [
            {
              'id': 'u1',
              'name': '上游A',
              'protocol': 'chat_completions',
              'native_model': 'm1',
              'position': 0,
              'active': false,
              'weight': 1,
              'inflight': 0,
              'policy_id': '',
              'policy_name': '',
              'rank': 1,
              'score': 1.02,
              'reason': '自适应调度，第 1 位，预估耗时评分 1.0200（近优打散候选）',
              'detail': 'warm effective latency score=1.0200',
              'explanation': {'score': 1.02, 'near_optimal': true},
            },
          ],
          'effective_sequence': ['u1'],
          'effective_sequence_names': ['上游A'],
        });
      }
      if (request.method == 'PUT') {
        writes.add(jsonDecode(request.body) as Map<String, dynamic>);
        return _jsonOk(policyJson());
      }
      return _jsonOk(const {});
    });
    await pumpPage(
      tester,
      PolicyForm(
        client: client,
        upstreams: [Upstream.fromJson(upstreamJson(id: 'u1', name: '上游A'))],
        editing: editing,
        onDone: (_) {},
      ),
    );

    expect(
      find.byKey(const Key('policy-adaptive-performance-margin-field')),
      findsNothing,
    );
    await _setMode(tester, 'adaptive');
    expect(_marginFieldText(tester), '0');

    await _enter(tester, '20');
    await _tap(tester, find.text('草稿试算与改前对比'));
    await _tap(tester, find.byKey(const Key('policy-dry-run-run')));
    expect(dryRunBodies, hasLength(1));
    final policyDraft = dryRunBodies.single['policy'] as Map<String, dynamic>;
    expect(
      (policyDraft['config']
          as Map<String, dynamic>)['adaptive']['performance_margin'],
      20,
    );
    expect(find.textContaining('近优打散候选'), findsWidgets);
    expect(writes, isEmpty);
  });

  testWidgets('模板应用重置近优幅度为 0；版本回滚回填快照 margin', (tester) async {
    final freshJson = policyJson(
      id: 'p1',
      name: '自适应策略',
      mode: 'adaptive',
      config: {
        'max_attempts': 3,
        'retry_on': ['transport', 'status_5xx'],
        'retry_backoff_ms': 0,
        'adaptive': {
          'min_samples': 3,
          'explore_every': 16,
          'default_output_tokens': 1024,
          'half_life_seconds': 300,
          'performance_margin': 33,
        },
      },
      upstreams: [_bindingJson('u1')],
    );
    final editing = _adaptivePolicy(margin: 10);
    final dirtyStates = <bool>[];
    final client = fakeClient((request) async {
      final path = request.url.path;
      if (request.method == 'GET' && path == '/admin/policies/p1/revisions') {
        return _jsonOk({
          'revisions': [
            {
              'id': 'r1',
              'policy_id': 'p1',
              'revision': 2,
              'summary': <String>[],
              'snapshot': freshJson,
            },
          ],
        });
      }
      if (request.method == 'POST' &&
          path == '/admin/policies/p1/revisions/2/rollback') {
        return _jsonOk(freshJson);
      }
      if (request.method == 'GET' && path == '/admin/policies/p1') {
        return _jsonOk(freshJson);
      }
      return _jsonOk(const {});
    });
    await pumpPage(
      tester,
      PolicyForm(
        client: client,
        upstreams: [Upstream.fromJson(upstreamJson(id: 'u1'))],
        editing: editing,
        onDone: (_) {},
        onDirtyChanged: dirtyStates.add,
      ),
    );

    expect(_marginFieldText(tester), '10');
    await _enter(tester, '18');
    expect(dirtyStates.last, isTrue);

    // latency_adaptive template carries performanceMargin = 0 and must reset controller.
    final templateDropdown = tester.widget<StyledDropdown>(
      find.byKey(const Key('policy-template-field')),
    );
    templateDropdown.onChanged('latency_adaptive');
    await tester.pumpAndSettle();
    await _tap(tester, find.byKey(const Key('policy-template-apply')));
    await _tap(tester, find.byKey(const Key('policy-template-confirm-apply')));
    expect(_marginFieldText(tester), '0');

    await _tap(tester, find.byKey(const Key('policy-revisions-button')));
    await _tap(tester, find.byKey(const Key('policy-rollback-2')));
    await _tap(tester, find.text('确认回滚').last);
    expect(_marginFieldText(tester), '33');
  });
}
