import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/policy_rule_editor.dart';
import 'package:msr_admin/theme.dart';
import 'package:msr_admin/ui/styled_dropdown.dart';

Future<void> _pump(
  WidgetTester tester, {
  RuleConfig initialValue = const RuleConfig(),
  required ValueChanged<RuleConfig> onChanged,
  bool enabled = true,
  GlobalKey<FormState>? formKey,
}) async {
  tester.view.physicalSize = const Size(1500, 1200);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(
    MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: SingleChildScrollView(
          padding: const EdgeInsets.all(20),
          child: Form(
            key: formKey,
            child: PolicyRuleEditor(
              initialValue: initialValue,
              onChanged: onChanged,
              enabled: enabled,
            ),
          ),
        ),
      ),
    ),
  );
  await tester.pumpAndSettle();
}

Future<void> _tap(WidgetTester tester, Finder finder) async {
  await tester.ensureVisible(finder);
  await tester.pumpAndSettle();
  await tester.tap(finder);
  await tester.pumpAndSettle();
}

Future<void> _enter(WidgetTester tester, Key key, String value) async {
  final finder = find.byKey(key);
  await tester.ensureVisible(finder);
  await tester.enterText(finder, value);
  await tester.pump();
}

Future<void> _select(WidgetTester tester, Key key, String label) async {
  await _tap(tester, find.byKey(key));
  final option = find.text(label).last;
  await Scrollable.ensureVisible(tester.element(option), alignment: 0.5);
  await tester.pumpAndSettle();
  await tester.tap(option);
  await tester.pumpAndSettle();
}

String _text(WidgetTester tester, Key key) =>
    tester.widget<TextFormField>(find.byKey(key)).controller!.text;

StyledDropdown _dropdown(WidgetTester tester, Key key) => tester.widget(
  find.descendant(of: find.byKey(key), matching: find.byType(StyledDropdown)),
);

void main() {
  testWidgets('初始值渲染到规则、条件、元数据和标签控件', (tester) async {
    var callbackCount = 0;
    const initial = RuleConfig(
      unmatched: 'all',
      fallbackOrder: 'least_inflight',
      rules: [
        RuleDefinition(
          name: 'China tools',
          when: [
            RuleCondition(
              source: 'header',
              key: 'x-region',
              op: 'eq',
              value: 'cn',
            ),
          ],
          where: RuleWhere(
            regions: ['cn', 'us'],
            compliance: ['pii'],
            capabilities: ['tools'],
            tags: {'tier': 'gold'},
          ),
        ),
      ],
    );
    await _pump(
      tester,
      initialValue: initial,
      onChanged: (_) => callbackCount++,
    );

    expect(callbackCount, 0);
    expect(_text(tester, const Key('policy-rule-name-0')), 'China tools');
    expect(
      _text(tester, const Key('policy-rule-condition-key-0-0')),
      'x-region',
    );
    expect(_text(tester, const Key('policy-rule-condition-value-0-0')), 'cn');
    expect(_text(tester, const Key('policy-rule-where-regions-0')), 'cn, us');
    expect(_text(tester, const Key('policy-rule-where-compliance-0')), 'pii');
    expect(
      _text(tester, const Key('policy-rule-where-capabilities-0')),
      'tools',
    );
    expect(_text(tester, const Key('policy-rule-where-tag-key-0-0')), 'tier');
    expect(_text(tester, const Key('policy-rule-where-tag-value-0-0')), 'gold');
    expect(
      _dropdown(tester, const Key('policy-rule-unmatched-field')).value,
      'all',
    );
    expect(
      _dropdown(tester, const Key('policy-rule-fallback-field')).value,
      'least_inflight',
    );
    expect(
      _dropdown(tester, const Key('policy-rule-condition-source-0-0')).value,
      'header',
    );
    expect(
      _dropdown(tester, const Key('policy-rule-condition-op-0-0')).value,
      'eq',
    );
    expect(tester.takeException(), isNull);
  });

  testWidgets('空值采用安全默认，添加与删除规则和条件会输出完整草稿', (tester) async {
    RuleConfig? latest;
    await _pump(tester, onChanged: (value) => latest = value);

    expect(find.byKey(const Key('policy-rule-empty')), findsOneWidget);
    expect(
      _dropdown(tester, const Key('policy-rule-unmatched-field')).value,
      'reject',
    );
    expect(
      _dropdown(tester, const Key('policy-rule-fallback-field')).value,
      'failover',
    );
    expect(
      _dropdown(tester, const Key('policy-rule-fallback-field')).enabled,
      isFalse,
    );

    await _tap(tester, find.byKey(const Key('policy-rule-add')));
    expect(latest, isNotNull);
    expect(latest!.unmatched, 'reject');
    expect(latest!.fallbackOrder, 'failover');
    expect(latest!.rules, hasLength(1));
    expect(find.byKey(const Key('policy-rule-empty')), findsNothing);
    await _enter(tester, const Key('policy-rule-name-0'), 'first');
    expect(latest!.rules.single.name, 'first');

    await _tap(tester, find.byKey(const Key('policy-rule-condition-add-0')));
    expect(latest!.rules.single.when, hasLength(1));
    expect(latest!.rules.single.when.single.source, 'protocol');
    expect(latest!.rules.single.when.single.op, 'eq');
    expect(latest!.rules.single.when.single.key, isEmpty);
    expect(
      find.byKey(const Key('policy-rule-condition-key-0-0')),
      findsNothing,
    );
    expect(
      find.byKey(const Key('policy-rule-condition-value-0-0')),
      findsOneWidget,
    );

    await _tap(
      tester,
      find.byKey(const Key('policy-rule-condition-remove-0-0')),
    );
    expect(latest!.rules.single.when, isEmpty);
    await _tap(tester, find.byKey(const Key('policy-rule-remove-0')));
    expect(latest!.rules, isEmpty);
    expect(find.byKey(const Key('policy-rule-empty')), findsOneWidget);
  });

  testWidgets('条件输入解码为结构化值，in 写 values，exists 不写匹配值', (tester) async {
    RuleConfig? latest;
    const initial = RuleConfig(
      rules: [RuleDefinition(name: 'structured')],
      unmatched: 'all',
      fallbackOrder: 'failover',
    );
    await _pump(
      tester,
      initialValue: initial,
      onChanged: (value) => latest = value,
    );
    await _tap(tester, find.byKey(const Key('policy-rule-condition-add-0')));
    await _select(
      tester,
      const Key('policy-rule-condition-source-0-0'),
      'header',
    );
    await _enter(
      tester,
      const Key('policy-rule-condition-key-0-0'),
      'x-region',
    );
    await _select(tester, const Key('policy-rule-condition-op-0-0'), 'in');
    await _enter(
      tester,
      const Key('policy-rule-condition-value-0-0'),
      '["a","b"]',
    );
    var condition = latest!.rules.single.when.single;
    expect(condition.value, isNull);
    expect(condition.values, ['a', 'b']);

    await _select(tester, const Key('policy-rule-condition-op-0-0'), 'eq');
    const examples = <String, Object?>{
      'cn': 'cn',
      '5': 5,
      'true': true,
      '["a","b"]': ['a', 'b'],
    };
    for (final example in examples.entries) {
      await _enter(
        tester,
        const Key('policy-rule-condition-value-0-0'),
        example.key,
      );
      condition = latest!.rules.single.when.single;
      expect(condition.value, example.value);
      expect(condition.values, isEmpty);
    }

    await _select(tester, const Key('policy-rule-condition-op-0-0'), 'gt');
    await _enter(tester, const Key('policy-rule-condition-value-0-0'), '5');
    expect(latest!.rules.single.when.single.value, 5);
    await _select(
      tester,
      const Key('policy-rule-condition-source-0-0'),
      'body',
    );
    await _enter(tester, const Key('policy-rule-condition-key-0-0'), '/tokens');
    expect(latest!.rules.single.when.single.key, '/tokens');
    await _select(tester, const Key('policy-rule-condition-op-0-0'), 'exists');
    expect(
      find.byKey(const Key('policy-rule-condition-value-0-0')),
      findsNothing,
    );
    condition = latest!.rules.single.when.single;
    expect(condition.value, isNull);
    expect(condition.values, isEmpty);
    await _select(
      tester,
      const Key('policy-rule-condition-source-0-0'),
      'protocol',
    );
    expect(
      find.byKey(const Key('policy-rule-condition-key-0-0')),
      findsNothing,
    );
    expect(latest!.rules.single.when.single.key, isEmpty);
    expect(latest!.rules.single.name, 'structured');
    expect(latest!.unmatched, 'all');
    expect(latest!.fallbackOrder, 'failover');
  });

  testWidgets('元数据逗号列表和可增删标签随每次编辑输出', (tester) async {
    RuleConfig? latest;
    await _pump(
      tester,
      initialValue: const RuleConfig(rules: [RuleDefinition(name: 'metadata')]),
      onChanged: (value) => latest = value,
    );
    await _enter(tester, const Key('policy-rule-where-regions-0'), ' cn, us，');
    await _enter(
      tester,
      const Key('policy-rule-where-compliance-0'),
      'pii, soc2',
    );
    await _enter(
      tester,
      const Key('policy-rule-where-capabilities-0'),
      'tools, vision',
    );
    await _tap(tester, find.byKey(const Key('policy-rule-where-tag-add-0')));
    await _enter(tester, const Key('policy-rule-where-tag-key-0-0'), 'tier');
    await _enter(tester, const Key('policy-rule-where-tag-value-0-0'), 'gold');
    await _tap(tester, find.byKey(const Key('policy-rule-where-tag-add-0')));
    await _enter(tester, const Key('policy-rule-where-tag-key-0-1'), 'env');
    await _enter(tester, const Key('policy-rule-where-tag-value-0-1'), 'prod');

    var where = latest!.rules.single.where;
    expect(where.regions, ['cn', 'us']);
    expect(where.compliance, ['pii', 'soc2']);
    expect(where.capabilities, ['tools', 'vision']);
    expect(where.tags, {'tier': 'gold', 'env': 'prod'});

    await _tap(
      tester,
      find.byKey(const Key('policy-rule-where-tag-remove-0-0')),
    );
    where = latest!.rules.single.where;
    expect(where.tags, {'env': 'prod'});
    expect(_text(tester, const Key('policy-rule-where-tag-key-0-0')), 'env');
  });

  testWidgets('未匹配与后备下拉只提供允许值，reject 禁用后备模式', (tester) async {
    RuleConfig? latest;
    await _pump(
      tester,
      initialValue: const RuleConfig(
        unmatched: 'all',
        fallbackOrder: 'failover',
      ),
      onChanged: (value) => latest = value,
    );
    final unmatched = tester.widget<StyledDropdown>(
      find.descendant(
        of: find.byKey(const Key('policy-rule-unmatched-field')),
        matching: find.byType(StyledDropdown),
      ),
    );
    final fallback = tester.widget<StyledDropdown>(
      find.descendant(
        of: find.byKey(const Key('policy-rule-fallback-field')),
        matching: find.byType(StyledDropdown),
      ),
    );
    expect(unmatched.options, ['reject', 'all']);
    expect(fallback.options, [
      'failover',
      'round_robin',
      'random',
      'weighted_random',
      'weighted_round_robin',
      'least_inflight',
      'adaptive',
      'quota_aware',
      'cost_first',
      'session_affinity',
    ]);

    await _select(tester, const Key('policy-rule-fallback-field'), '成本优先');
    expect(latest!.fallbackOrder, 'cost_first');
    await _select(tester, const Key('policy-rule-unmatched-field'), '拒绝未匹配请求');
    expect(latest!.unmatched, 'reject');
    expect(latest!.fallbackOrder, 'cost_first');
    expect(
      _dropdown(tester, const Key('policy-rule-fallback-field')).enabled,
      isFalse,
    );
    await _select(tester, const Key('policy-rule-unmatched-field'), '使用全部候选');
    expect(latest!.unmatched, 'all');
    expect(
      _dropdown(tester, const Key('policy-rule-fallback-field')).enabled,
      isTrue,
    );
  });

  testWidgets('外层 Form 校验名称、敏感 Header、Body 指针、数值和标签 key', (tester) async {
    final formKey = GlobalKey<FormState>();
    RuleConfig? latest;
    const initial = RuleConfig(
      rules: [
        RuleDefinition(
          when: [
            RuleCondition(
              source: 'header',
              key: 'Authorization',
              op: 'eq',
              value: 'secret',
            ),
            RuleCondition(
              source: 'body',
              key: 'user.region',
              op: 'eq',
              value: 'cn',
            ),
            RuleCondition(source: 'body', key: '/tokens', op: 'gt', value: 1),
          ],
        ),
      ],
    );
    await _pump(
      tester,
      initialValue: initial,
      formKey: formKey,
      onChanged: (value) => latest = value,
    );
    await _enter(tester, const Key('policy-rule-condition-value-0-2'), 'abc');
    for (var index = 0; index < 3; index++) {
      await _tap(tester, find.byKey(const Key('policy-rule-where-tag-add-0')));
    }
    await _enter(tester, const Key('policy-rule-where-tag-key-0-0'), 'dup');
    await _enter(tester, const Key('policy-rule-where-tag-key-0-1'), 'dup');

    expect(formKey.currentState!.validate(), isFalse);
    await tester.pump();
    expect(find.text('规则名称不能为空'), findsOneWidget);
    expect(find.text('该 Header 涉及凭据，不能用于规则'), findsOneWidget);
    expect(find.text('Body key 必须是以 / 开头的 JSON Pointer'), findsOneWidget);
    expect(find.text('比较值必须是数值'), findsOneWidget);
    expect(find.text('标签 key 不能重复'), findsNWidgets(2));
    expect(find.text('标签键不能为空'), findsOneWidget);

    await _enter(tester, const Key('policy-rule-name-0'), 'valid');
    await _enter(tester, const Key('policy-rule-condition-key-0-0'), 'x-safe');
    await _enter(tester, const Key('policy-rule-condition-key-0-1'), '');
    expect(formKey.currentState!.validate(), isFalse);
    await tester.pump();
    expect(find.text('Body key 不能为空'), findsOneWidget);
    await _enter(
      tester,
      const Key('policy-rule-condition-key-0-1'),
      '/user/region',
    );
    await _enter(tester, const Key('policy-rule-condition-value-0-2'), '6');
    await _enter(tester, const Key('policy-rule-where-tag-key-0-1'), 'unique');
    await _enter(tester, const Key('policy-rule-where-tag-key-0-2'), 'third');
    expect(formKey.currentState!.validate(), isTrue);
    await tester.pump();
    expect(find.text('Body key 必须是以 / 开头的 JSON Pointer'), findsNothing);
    expect(latest!.rules.single.when[1].key, '/user/region');
    expect(latest!.rules.single.when[2].value, 6);
  });

  testWidgets('上下移动保持首条命中顺序和各自控制器草稿', (tester) async {
    RuleConfig? latest;
    const initial = RuleConfig(
      rules: [
        RuleDefinition(name: 'first'),
        RuleDefinition(name: 'second'),
      ],
    );
    await _pump(
      tester,
      initialValue: initial,
      onChanged: (value) => latest = value,
    );
    await _enter(tester, const Key('policy-rule-name-0'), 'first draft');
    await _tap(tester, find.byKey(const Key('policy-rule-down-0')));

    expect(
      [for (final rule in latest!.rules) rule.name],
      ['second', 'first draft'],
    );
    expect(_text(tester, const Key('policy-rule-name-0')), 'second');
    expect(_text(tester, const Key('policy-rule-name-1')), 'first draft');
    expect(
      tester
          .widget<IconButton>(find.byKey(const Key('policy-rule-up-0')))
          .onPressed,
      isNull,
    );
    expect(
      tester
          .widget<IconButton>(find.byKey(const Key('policy-rule-down-1')))
          .onPressed,
      isNull,
    );

    await _tap(tester, find.byKey(const Key('policy-rule-up-1')));
    expect(
      [for (final rule in latest!.rules) rule.name],
      ['first draft', 'second'],
    );
    expect(_text(tester, const Key('policy-rule-name-0')), 'first draft');
    expect(_text(tester, const Key('policy-rule-name-1')), 'second');
  });

  testWidgets('enabled=false 禁用全部编辑控件且不产生回调', (tester) async {
    var callbackCount = 0;
    await _pump(
      tester,
      initialValue: const RuleConfig(
        rules: [
          RuleDefinition(
            name: 'readonly',
            when: [RuleCondition(source: 'header', key: 'x-region', op: 'eq')],
          ),
        ],
      ),
      enabled: false,
      onChanged: (_) => callbackCount++,
    );
    for (final field in tester.widgetList<TextFormField>(
      find.byType(TextFormField),
    )) {
      expect(field.enabled, isFalse);
    }
    for (final dropdown in tester.widgetList<StyledDropdown>(
      find.byType(StyledDropdown),
    )) {
      expect(dropdown.enabled, isFalse);
    }
    for (final button in tester.widgetList<TextButton>(
      find.byType(TextButton),
    )) {
      expect(button.onPressed, isNull);
    }
    for (final button in tester.widgetList<IconButton>(
      find.byType(IconButton),
    )) {
      expect(button.onPressed, isNull);
    }
    await _tap(tester, find.byKey(const Key('policy-rule-add')));
    expect(callbackCount, 0);
    expect(_text(tester, const Key('policy-rule-name-0')), 'readonly');
  });
}
