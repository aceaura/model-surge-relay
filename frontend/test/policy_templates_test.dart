import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/policy_form.dart';
import 'package:msr_admin/pages/policy_templates.dart';
import 'package:msr_admin/ui/styled_dropdown.dart';

import 'test_support.dart';

Map<String, dynamic> _bindingJson(String upstreamId, int position) => {
  'upstream_id': upstreamId,
  'position': position,
  'enabled': true,
  'weight': 1,
  'routing': const {},
  'upstream_name': upstreamId,
};

String _editableText(WidgetTester tester, Key key) => tester
    .widget<EditableText>(
      find.descendant(of: find.byKey(key), matching: find.byType(EditableText)),
    )
    .controller
    .text;

bool _retryChecked(WidgetTester tester, String condition) =>
    tester
        .widget<CheckboxListTile>(
          find.byKey(Key('policy-retry-$condition')),
        )
        .value ??
    false;

String _modeValue(WidgetTester tester) => tester
    .widget<StyledDropdown>(
      find.descendant(
        of: find.byKey(const Key('policy-mode-field')),
        matching: find.byType(StyledDropdown),
      ),
    )
    .value!;

Future<void> _selectTemplate(WidgetTester tester, String id) async {
  await tester.ensureVisible(find.byKey(const Key('policy-template-field')));
  await tester.pumpAndSettle();
  await tester.tap(find.byKey(const Key('policy-template-field')));
  await tester.pumpAndSettle();
  final template = policyTemplateById(id)!;
  final label = '${template.name}（${template.scenario}）';
  await tester.tap(find.text(label).last);
  await tester.pumpAndSettle();
}

Future<void> _tapApply(WidgetTester tester) async {
  final button = find.byKey(const Key('policy-template-apply'));
  await tester.ensureVisible(button);
  await tester.pumpAndSettle();
  await tester.tap(button);
  await tester.pumpAndSettle();
}

void main() {
  test('6 个场景模板定义完整且默认 retry_on 均不含 401/403', () {
    expect(policyTemplates, hasLength(6));
    expect(policyTemplates.map((t) => t.id).toSet(), hasLength(6));
    for (final template in policyTemplates) {
      expect(selectionOrders, contains(template.mode), reason: template.id);
      expect(template.retryOn, isNotEmpty);
      expect(template.retryOn, isNot(contains('status_401')));
      expect(template.retryOn, isNot(contains('status_403')));
      expect(template.retrySummary, contains('不含 401/403'));
    }
    expect(policyTemplateById('ha_failover')!.resolveMaxAttempts(0), 3);
    expect(policyTemplateById('ha_failover')!.resolveMaxAttempts(1), 1);
    expect(policyTemplateById('ha_failover')!.resolveMaxAttempts(2), 2);
    expect(policyTemplateById('ha_failover')!.resolveMaxAttempts(8), 3);
    expect(
      policyTemplateById('latency_adaptive')!.resolveMaxAttempts(8),
      0,
    );
  });

  testWidgets('空表单先预览再应用：预览不改模式，应用后填草稿且不自动保存', (tester) async {
    final requests = <http.Request>[];
    final dirtyStates = <bool>[];
    final client = fakeClient((request) async {
      requests.add(request);
      return http.Response('{}', 200);
    });
    await pumpPage(
      tester,
      PolicyForm(
        client: client,
        upstreams: [
          Upstream.fromJson(upstreamJson(id: 'u1', name: '上游A')),
          Upstream.fromJson(upstreamJson(id: 'u2', name: '上游B')),
        ],
        onDone: (_) {},
        onDirtyChanged: dirtyStates.add,
      ),
    );

    final applyButton = tester.widget<FilledButton>(
      find.byKey(const Key('policy-template-apply')),
    );
    expect(applyButton.onPressed, isNull);

    await _selectTemplate(tester, 'latency_adaptive');
    expect(find.byKey(const Key('policy-template-description')), findsOneWidget);
    expect(_modeValue(tester), 'failover');
    expect(dirtyStates, isEmpty);

    await _tapApply(tester);
    expect(_modeValue(tester), 'adaptive');
    expect(_editableText(tester, const Key('policy-max-attempts-field')), '0');
    expect(_editableText(tester, const Key('policy-retry-backoff-field')), '0');
    expect(
      _editableText(tester, const Key('policy-adaptive-explore-every-field')),
      '20',
    );
    expect(
      _editableText(tester, const Key('policy-adaptive-min-samples-field')),
      '3',
    );
    expect(_retryChecked(tester, 'transport'), isTrue);
    expect(_retryChecked(tester, 'status_5xx'), isTrue);
    expect(_retryChecked(tester, 'status_429'), isTrue);
    expect(_retryChecked(tester, 'status_401'), isFalse);
    expect(_retryChecked(tester, 'status_403'), isFalse);
    expect(_retryChecked(tester, 'status_408'), isFalse);
    expect(
      find.byKey(const Key('policy-template-applied-badge')),
      findsOneWidget,
    );
    expect(dirtyStates, contains(true));
    expect(requests, isEmpty);
  });

  testWidgets('已有成员与脏配置时确认弹窗可取消，确认后保留成员顺序与名称', (tester) async {
    final writes = <Map<String, dynamic>>[];
    final upstreams = [
      Upstream.fromJson(upstreamJson(id: 'u1', name: '上游A')),
      Upstream.fromJson(upstreamJson(id: 'u2', name: '上游B')),
    ];
    final editing = Policy.fromJson(
      policyJson(
        id: 'p1',
        name: '现有分组',
        mode: 'weighted_random',
        config: const {
          'max_attempts': 8,
          'retry_on': ['transport', 'status_401'],
          'retry_backoff_ms': 50,
        },
        upstreams: [_bindingJson('u2', 0), _bindingJson('u1', 1)],
        upstreamCount: 2,
      ),
    );
    final client = fakeClient((request) async {
      if (request.method == 'PUT' || request.method == 'POST') {
        writes.add(jsonDecode(request.body) as Map<String, dynamic>);
        return http.Response(
          jsonEncode(policyJson(id: 'p1', name: '现有分组', mode: 'session_affinity')),
          200,
        );
      }
      return http.Response('{}', 200);
    });
    await pumpPage(
      tester,
      PolicyForm(
        client: client,
        upstreams: upstreams,
        editing: editing,
        onDone: (_) {},
      ),
    );

    await _selectTemplate(tester, 'session_cache_affinity');
    await _tapApply(tester);
    expect(find.text('应用「会话缓存亲和」模板'), findsOneWidget);

    await tester.tap(find.byKey(const Key('policy-template-confirm-cancel')));
    await tester.pumpAndSettle();
    expect(_modeValue(tester), 'weighted_random');
    expect(_retryChecked(tester, 'status_401'), isTrue);
    expect(writes, isEmpty);

    await _tapApply(tester);
    await tester.tap(find.byKey(const Key('policy-template-confirm-apply')));
    await tester.pumpAndSettle();

    expect(_modeValue(tester), 'session_affinity');
    expect(_editableText(tester, const Key('policy-name-field')), '现有分组');
    expect(
      _editableText(tester, const Key('policy-max-attempts-field')),
      '2',
    );
    expect(
      _editableText(tester, const Key('policy-affinity-headers-field')),
      'x-session-id',
    );
    expect(_retryChecked(tester, 'status_401'), isFalse);
    expect(_retryChecked(tester, 'status_429'), isTrue);

    await tester.ensureVisible(find.text('保存'));
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();

    expect(writes, hasLength(1));
    final body = writes.single;
    expect(body['mode'], 'session_affinity');
    expect(body['name'], '现有分组');
    final config = body['config'] as Map<String, dynamic>;
    expect(config['max_attempts'], 2);
    expect(config['retry_on'], ['transport', 'status_429', 'status_5xx']);
    expect(config['retry_backoff_ms'], 0);
    expect(config['affinity'], {
      'headers': ['x-session-id'],
      'body_paths': <String>[],
      'fallback': 'round_robin',
    });
    expect(config.containsKey('adaptive'), isFalse);
    final members = (body['upstreams'] as List).cast<Map<String, dynamic>>();
    expect(members.map((m) => m['upstream_id']).toList(), ['u2', 'u1']);
  });

  testWidgets('6 个模板在 4 成员表单上展开后均可直接通过校验并生成对应 config', (tester) async {
    final upstreams = [
      for (var i = 1; i <= 4; i++)
        Upstream.fromJson(upstreamJson(id: 'u$i', name: '上游$i')),
    ];
    final bindings = [
      for (var i = 0; i < 4; i++) _bindingJson('u${i + 1}', i),
    ];

    for (final template in policyTemplates) {
      var savedCount = 0;
      Map<String, dynamic>? lastWrite;
      final client = fakeClient((request) async {
        if (request.method == 'POST') {
          savedCount++;
          lastWrite = jsonDecode(request.body) as Map<String, dynamic>;
          return http.Response(
            jsonEncode(policyJson(id: 'new', name: '模板池', mode: template.mode)),
            201,
          );
        }
        return http.Response('{}', 200);
      });
      await tester.pumpWidget(const SizedBox());
      await tester.pumpAndSettle();
      await pumpPage(
        tester,
        PolicyForm(
          client: client,
          upstreams: upstreams,
          copyFrom: Policy.fromJson(
            policyJson(
              id: 'src',
              name: '模板池',
              mode: template.mode,
              upstreams: bindings,
              upstreamCount: 4,
            ),
          ),
          onDone: (_) {},
        ),
      );

      // 先污染再套模板，验证模板完整覆盖对应参数。
      await tester.enterText(
        find.descendant(
          of: find.byKey(const Key('policy-max-attempts-field')),
          matching: find.byType(EditableText),
        ),
        '19',
      );
      await tester.pump();

      await _selectTemplate(tester, template.id);
      await _tapApply(tester);
      await tester.tap(find.byKey(const Key('policy-template-confirm-apply')));
      await tester.pumpAndSettle();

      expect(_modeValue(tester), template.mode, reason: template.id);
      expect(
        _editableText(tester, const Key('policy-max-attempts-field')),
        '${template.resolveMaxAttempts(4)}',
        reason: template.id,
      );
      expect(
        _editableText(tester, const Key('policy-retry-backoff-field')),
        '${template.retryBackoffMs}',
        reason: template.id,
      );

      await tester.ensureVisible(find.text('创建'));
      await tester.tap(find.text('创建'));
      await tester.pumpAndSettle();

      expect(savedCount, 1, reason: template.id);
      expect(lastWrite!['mode'], template.mode);
      final config = lastWrite!['config'] as Map<String, dynamic>;
      expect(config['retry_on'], template.retryOn, reason: template.id);
      expect(config.containsKey('rule'), isFalse);
      if (template.mode == 'adaptive') {
        expect((config['adaptive'] as Map)['explore_every'], 20);
      }
      if (template.mode == 'session_affinity') {
        expect((config['affinity'] as Map)['fallback'], 'round_robin');
      }
      if (template.mode == 'cost_first') {
        expect((config['cost'] as Map)['default_output_tokens'], 1024);
      }
    }
  });
}
