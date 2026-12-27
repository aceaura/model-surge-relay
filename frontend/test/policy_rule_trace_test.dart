import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/dry_run_panel.dart';
import 'package:msr_admin/pages/policy_rule_editor.dart';
import 'package:msr_admin/theme.dart';
import 'package:msr_admin/ui/policy_reason_labels.dart';
import 'package:msr_admin/ui/styled_dropdown.dart';

Map<String, dynamic> _roundTrip(Object? value) =>
    jsonDecode(jsonEncode(value)) as Map<String, dynamic>;

Future<void> _pumpEditor(
  WidgetTester tester, {
  required RuleConfig initialValue,
  required ValueChanged<RuleConfig> onChanged,
  GlobalKey<FormState>? formKey,
}) async {
  tester.view.physicalSize = const Size(1500, 1400);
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

StyledDropdown _dropdown(WidgetTester tester, Key key) => tester.widget(
  find.descendant(of: find.byKey(key), matching: find.byType(StyledDropdown)),
);

List<String> _textsInside(WidgetTester tester, Finder parent) => [
  for (final element
      in find.descendant(of: parent, matching: find.byType(Text)).evaluate())
    (element.widget as Text).data ?? '',
];

Map<String, dynamic> _traceFixture() => _roundTrip({
  'mode': 'rule_based',
  'effective_order': 'rule_based',
  'max_attempts': 2,
  'matched_rule': 'big-out',
  'candidates': const [],
  'excluded': const [],
  'rule_trace': [
    {
      'rule_index': 0,
      'rule_name': 'big-out',
      'percent': 100,
      'reached': true,
      'conditions_met': true,
      'percent_passed': true,
      'percent_bucket': null,
      'where_matched_count': 2,
      'outcome': 'matched',
      'conditions': [
        {
          'source': 'output_tokens',
          'key': '',
          'op': 'gte',
          'expected': 4096,
          'actual': 8192,
          'found': true,
          'matched': true,
          'reason': 'matched',
        },
        {
          'source': 'header',
          'key': 'x-tier',
          'op': 'in',
          'expected': ['pro', 'max'],
          'actual': 'pro',
          'found': true,
          'matched': true,
          'reason': 'exists_present',
        },
      ],
    },
    {
      'rule_index': 1,
      'rule_name': 'gray-long',
      'percent': 10,
      'reached': false,
      'conditions_met': true,
      'percent_passed': null,
      'percent_bucket': null,
      'where_matched_count': 1,
      'outcome': 'not_reached',
      'conditions': [
        {
          'source': 'message_count',
          'key': '',
          'op': 'lt',
          'expected': 5,
          'actual': 3,
          'found': true,
          'matched': true,
          'reason': 'matched',
        },
      ],
    },
    {
      'rule_index': 2,
      'rule_name': 'missing-out',
      'percent': 50,
      'reached': true,
      'conditions_met': false,
      'percent_passed': null,
      'percent_bucket': null,
      'where_matched_count': 2,
      'outcome': 'condition_not_met',
      'conditions': [
        {
          'source': 'output_tokens',
          'key': '',
          'op': 'neq',
          'expected': 1024,
          'actual': null,
          'found': false,
          'matched': false,
          'reason': 'value_missing',
        },
      ],
    },
    {
      'rule_index': 3,
      'rule_name': 'bucket-miss',
      'percent': 10,
      'reached': true,
      'conditions_met': true,
      'percent_passed': false,
      'percent_bucket': 42,
      'where_matched_count': 2,
      'outcome': 'percent_not_met',
      'conditions': const [],
    },
    {
      'rule_index': 4,
      'rule_name': 'empty-fb',
      'percent': 100,
      'reached': true,
      'conditions_met': true,
      'percent_passed': true,
      'percent_bucket': null,
      'where_matched_count': 0,
      'outcome': 'empty_fallback',
      'conditions': [
        {
          'source': 'message_count',
          'key': '',
          'op': 'exists',
          'expected': null,
          'actual': 4,
          'found': true,
          'matched': true,
          'reason': 'exists_present',
        },
      ],
    },
    {
      'rule_index': 5,
      'rule_name': 'empty-skip',
      'percent': 100,
      'reached': true,
      'conditions_met': true,
      'percent_passed': true,
      'percent_bucket': null,
      'where_matched_count': 0,
      'outcome': 'empty_skipped',
      'conditions': [
        {
          'source': 'message_count',
          'key': '',
          'op': 'gt',
          'expected': 0,
          'actual': 2,
          'found': true,
          'matched': false,
          'reason': 'comparison_false',
        },
      ],
    },
  ],
});

void main() {
  test('RuleCondition 新来源单值与 in 列表按数值序列化', () {
    expect(
      const RuleCondition(
        source: 'output_tokens',
        op: 'eq',
        value: '4096',
      ).toJson()['value'],
      4096,
    );
    expect(
      const RuleCondition(
        source: 'output_tokens',
        op: 'neq',
        value: '0',
      ).toJson()['value'],
      0,
    );
    expect(
      const RuleCondition(
        source: 'message_count',
        op: 'eq',
        value: '4',
      ).toJson()['value'],
      4,
    );
    expect(
      const RuleCondition(
        source: 'output_tokens',
        op: 'in',
        values: ['1024', '4096'],
      ).toJson()['values'],
      [1024, 4096],
    );
    expect(
      const RuleCondition(
        source: 'message_count',
        op: 'in',
        value: '2, 4, 8',
      ).toJson()['values'],
      [2, 4, 8],
    );

    // 非计数来源与 hour/weekday 原有序列化规则保持不变。
    final bodyEq = const RuleCondition(
      source: 'body',
      key: '/n',
      op: 'eq',
      value: '5',
    ).toJson();
    expect(bodyEq['value'], '5');
    final bodyIn = const RuleCondition(
      source: 'body',
      key: '/tags',
      op: 'in',
      values: ['a', 'b'],
    ).toJson();
    expect(bodyIn['values'], ['a', 'b']);
    expect(
      const RuleCondition(
        source: 'hour',
        op: 'in',
        values: ['9', '10'],
      ).toJson()['values'],
      [9, 10],
    );
    expect(
      const RuleCondition(
        source: 'weekday',
        op: 'eq',
        value: 'Friday',
      ).toJson()['value'],
      'friday',
    );
    final existsJson = const RuleCondition(
      source: 'output_tokens',
      op: 'exists',
    ).toJson();
    expect(existsJson['value'], isNull);
  });

  test('RuleTraceEntry 与 RuleConditionReport 解析及往返', () {
    final entry = RuleTraceEntry.fromJson(
      _traceFixture()['rule_trace'][0] as Map<String, dynamic>,
    );
    expect(entry.ruleIndex, 0);
    expect(entry.ruleName, 'big-out');
    expect(entry.percent, 100);
    expect(entry.reached, isTrue);
    expect(entry.conditionsMet, isTrue);
    expect(entry.percentPassed, isTrue);
    expect(entry.percentBucket, isNull);
    expect(entry.whereMatchedCount, 2);
    expect(entry.outcome, 'matched');
    expect(entry.conditions, hasLength(2));
    expect(entry.conditions[0].expected, 4096);
    expect(entry.conditions[0].actual, 8192);
    expect(entry.conditions[0].found, isTrue);
    expect(entry.conditions[0].matched, isTrue);
    expect(entry.conditions[1].expected, ['pro', 'max']);

    final again = RuleTraceEntry.fromJson(_roundTrip(entry.toJson()));
    expect(again.outcome, 'matched');
    expect(again.conditions, hasLength(2));
    expect(again.conditions[1].expected, ['pro', 'max']);

    final missing = RuleTraceEntry.fromJson({
      'rule_index': 3,
      'conditions': null,
    });
    expect(missing.percent, 100);
    expect(missing.percentPassed, isNull);
    expect(missing.percentBucket, isNull);
    expect(missing.conditions, isEmpty);
  });

  test('Selection.fromJson 解析 rule_trace 并在缺失/非数组时回退空列表', () {
    final sel = Selection.fromJson(_traceFixture());
    expect(sel.ruleTrace, hasLength(6));
    expect(sel.ruleTrace[2].conditions.single.found, isFalse);
    expect(sel.ruleTrace[2].conditions.single.reason, 'value_missing');
    expect(sel.ruleTrace[3].percentBucket, 42);
    expect(sel.ruleTrace[3].percentPassed, isFalse);
    expect(sel.ruleTrace[1].percentPassed, isNull);

    expect(Selection.fromJson(const {'mode': 'failover'}).ruleTrace, isEmpty);
    expect(Selection.fromJson(const {'rule_trace': null}).ruleTrace, isEmpty);
    expect(Selection.fromJson(const {'rule_trace': 'bad'}).ruleTrace, isEmpty);
    expect(Selection.fromJson(const {'rule_trace': []}).ruleTrace, isEmpty);
  });

  test('规则判定中文标签覆盖全部 outcome、reason、source 与算子', () {
    expect(ruleTraceOutcomeLabelZh('matched'), '直接命中');
    expect(ruleTraceOutcomeLabelZh('empty_fallback'), '滤空后触发后备');
    expect(ruleTraceOutcomeLabelZh('empty_skipped'), '命中但滤空，已跳过');
    expect(ruleTraceOutcomeLabelZh('condition_not_met'), '条件未满足');
    expect(ruleTraceOutcomeLabelZh('percent_not_met'), '灰度抽样未中');
    expect(ruleTraceOutcomeLabelZh('not_reached'), '未轮到（前序规则已截断）');

    expect(ruleConditionReasonLabelZh('exists_present'), '值存在，存在性检查通过');
    expect(ruleConditionReasonLabelZh('matched'), '条件比较成立');
    expect(ruleConditionReasonLabelZh('comparison_false'), '值存在但比较不成立');
    expect(ruleConditionReasonLabelZh('value_missing'), contains('值不存在'));
    expect(ruleConditionReasonLabelZh('value_missing'), contains('不等于'));
    expect(ruleConditionReasonLabelZh('eval_error'), '条件求值异常，按不命中处理');

    expect(ruleTraceSourceLabelZh('output_tokens'), '输出 token 上限');
    expect(ruleTraceSourceLabelZh('message_count'), '消息条数');
    expect(ruleTraceSourceLabelZh('header'), '请求头');
    expect(ruleTraceSourceLabelZh('body'), '请求体字段');
    expect(ruleTraceSourceLabelZh('hour'), '小时');
    expect(ruleTraceSourceLabelZh('weekday'), '星期');
    expect(ruleTraceSourceLabelZh('time'), '时段');

    expect(ruleConditionOpLabelZh('eq'), '等于');
    expect(ruleConditionOpLabelZh('neq'), '不等于');
    expect(ruleConditionOpLabelZh('gte'), '大于等于');
    expect(ruleConditionOpLabelZh('lt'), '小于');
    expect(ruleConditionOpLabelZh('in'), '属于');
    expect(ruleConditionOpLabelZh('exists'), '存在');
  });

  testWidgets('规则编辑器新来源隐藏 key、清空旧 key 并收敛算子白名单', (tester) async {
    RuleConfig? latest;
    const initial = RuleConfig(
      rules: [
        RuleDefinition(
          name: 'r0',
          when: [
            RuleCondition(
              source: 'header',
              key: 'x-region',
              op: 'contains',
              value: 'cn',
            ),
          ],
        ),
      ],
      unmatched: 'all',
      fallbackOrder: 'failover',
    );
    await _pumpEditor(
      tester,
      initialValue: initial,
      onChanged: (v) => latest = v,
    );
    expect(
      find.byKey(const Key('policy-rule-condition-key-0-0')),
      findsOneWidget,
    );

    await _select(
      tester,
      const Key('policy-rule-condition-source-0-0'),
      '输出 token 上限',
    );
    expect(
      find.byKey(const Key('policy-rule-condition-key-0-0')),
      findsNothing,
    );
    expect(latest!.rules.single.when.single.source, 'output_tokens');
    expect(latest!.rules.single.when.single.key, isEmpty);
    expect(latest!.rules.single.when.single.op, 'eq');
    expect(
      _dropdown(tester, const Key('policy-rule-condition-op-0-0')).options,
      ['exists', 'eq', 'neq', 'in', 'gt', 'gte', 'lt', 'lte'],
    );

    await _select(
      tester,
      const Key('policy-rule-condition-source-0-0'),
      '消息条数',
    );
    expect(latest!.rules.single.when.single.source, 'message_count');
    expect(latest!.rules.single.when.single.key, isEmpty);
    expect(
      _dropdown(tester, const Key('policy-rule-condition-op-0-0')).options,
      ['exists', 'eq', 'neq', 'in', 'gt', 'gte', 'lt', 'lte'],
    );

    final keyField = find.byKey(const Key('policy-rule-condition-key-0-0'));
    await _select(
      tester,
      const Key('policy-rule-condition-source-0-0'),
      'header',
    );
    expect(latest!.rules.single.when.single.key, isEmpty);
    expect(tester.widget<TextFormField>(keyField).controller!.text, isEmpty);

    await _enter(
      tester,
      const Key('policy-rule-condition-key-0-0'),
      'x-tenant',
    );
    await _select(
      tester,
      const Key('policy-rule-condition-source-0-0'),
      'body',
    );
    expect(tester.widget<TextFormField>(keyField).controller!.text, 'x-tenant');
    await _select(
      tester,
      const Key('policy-rule-condition-source-0-0'),
      '消息条数',
    );
    await _select(
      tester,
      const Key('policy-rule-condition-source-0-0'),
      'header',
    );
    expect(tester.widget<TextFormField>(keyField).controller!.text, isEmpty);
    expect(tester.takeException(), isNull);
  });

  testWidgets('规则编辑器新来源校验非负整数、in 列表与零值边界', (tester) async {
    final formKey = GlobalKey<FormState>();
    RuleConfig? latest;
    const initial = RuleConfig(
      rules: [
        RuleDefinition(
          name: 'count-check',
          when: [RuleCondition(source: 'output_tokens', op: 'eq', value: 4096)],
        ),
      ],
      unmatched: 'all',
      fallbackOrder: 'failover',
    );
    await _pumpEditor(
      tester,
      initialValue: initial,
      formKey: formKey,
      onChanged: (v) => latest = v,
    );

    const valueKey = Key('policy-rule-condition-value-0-0');
    const opKey = Key('policy-rule-condition-op-0-0');
    const sourceKey = Key('policy-rule-condition-source-0-0');

    expect(formKey.currentState!.validate(), isTrue);
    await tester.pumpAndSettle();
    expect(latest?.rules.single.when.single.value ?? 4096, 4096);

    await _enter(tester, valueKey, '8192');
    expect(latest!.rules.single.when.single.value, 8192);
    expect(latest!.rules.single.when.single.value, isA<int>());
    expect(formKey.currentState!.validate(), isTrue);

    for (final bad in ['-1', '1.5', 'abc', '']) {
      await _enter(tester, valueKey, bad);
      expect(formKey.currentState!.validate(), isFalse, reason: 'bad=$bad');
      await tester.pumpAndSettle();
      expect(find.text('输出 token 上限 须为非负整数'), findsWidgets, reason: 'bad=$bad');
    }

    await _select(tester, opKey, 'in');
    await _enter(tester, valueKey, '1024, 4096');
    expect(formKey.currentState!.validate(), isTrue);
    expect(latest!.rules.single.when.single.values, [1024, 4096]);
    expect(latest!.rules.single.when.single.toJson()['values'], [1024, 4096]);

    for (final badIn in ['1024, -1', '1024, x', '', '[]']) {
      await _enter(tester, valueKey, badIn);
      expect(formKey.currentState!.validate(), isFalse, reason: 'badIn=$badIn');
      await tester.pumpAndSettle();
      expect(find.text('输出 token 上限 须为非负整数（in 用逗号分隔）'), findsWidgets);
    }

    await _select(tester, sourceKey, '消息条数');
    await _select(tester, opKey, 'eq');
    await _enter(tester, valueKey, '0');
    expect(formKey.currentState!.validate(), isTrue);
    expect(latest!.rules.single.when.single.value, 0);
    expect(latest!.rules.single.when.single.key, isEmpty);

    await _enter(tester, valueKey, '3.5');
    expect(formKey.currentState!.validate(), isFalse);
    await tester.pumpAndSettle();
    expect(find.text('消息条数 须为非负整数'), findsWidgets);

    await _select(tester, opKey, 'in');
    await _enter(tester, valueKey, '2, 4, 8');
    expect(formKey.currentState!.validate(), isTrue);
    expect(latest!.rules.single.when.single.values, [2, 4, 8]);
    expect(latest!.rules.single.when.single.toJson()['values'], [2, 4, 8]);

    await _enter(tester, valueKey, '2, 2.5');
    expect(formKey.currentState!.validate(), isFalse);
    await tester.pumpAndSettle();
    expect(find.text('消息条数 须为非负整数（in 用逗号分隔）'), findsWidgets);

    await _select(tester, opKey, 'exists');
    expect(find.byKey(valueKey), findsNothing);
    expect(formKey.currentState!.validate(), isTrue);
    expect(latest!.rules.single.when.single.toJson()['value'], isNull);
    expect(tester.takeException(), isNull);
  });

  Future<void> pumpResult(
    WidgetTester tester,
    Selection selection, {
    Size size = const Size(1400, 1600),
  }) async {
    tester.view.physicalSize = size;
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(
          body: SingleChildScrollView(
            padding: const EdgeInsets.all(12),
            child: SelectionResultView(selection: selection),
          ),
        ),
      ),
    );
    await tester.pumpAndSettle();
  }

  testWidgets('dry-run 结果展示全部规则结局、桶号与逐条条件原因', (tester) async {
    final selection = Selection.fromJson(_traceFixture());
    await pumpResult(tester, selection);

    expect(find.byKey(const Key('dry-run-rule-trace')), findsOneWidget);
    expect(find.text('规则逐条判定（rule_based）'), findsOneWidget);
    expect(find.text('直接命中'), findsOneWidget);
    expect(find.text('未轮到（前序规则已截断）'), findsOneWidget);
    expect(find.text('条件未满足'), findsOneWidget);
    expect(find.text('灰度抽样未中'), findsOneWidget);
    expect(find.text('滤空后触发后备'), findsOneWidget);
    expect(find.text('命中但滤空，已跳过'), findsOneWidget);

    for (var i = 0; i < 6; i++) {
      expect(find.byKey(Key('dry-run-rule-trace-rule-$i')), findsOneWidget);
    }

    final c00 = find.byKey(const Key('dry-run-rule-trace-cond-0-0'));
    expect(c00, findsOneWidget);
    final c00Text = _textsInside(tester, c00).join(' ');
    expect(c00Text, contains('输出 token 上限 大于等于 4096'));
    expect(c00Text, contains('实际：8192'));
    expect(c00Text, contains('条件比较成立'));

    final c01Text = _textsInside(
      tester,
      find.byKey(const Key('dry-run-rule-trace-cond-0-1')),
    ).join(' ');
    expect(c01Text, contains('请求头 x-tier 属于'));
    expect(c01Text, contains('pro'));

    final c20Text = _textsInside(
      tester,
      find.byKey(const Key('dry-run-rule-trace-cond-2-0')),
    ).join(' ');
    expect(c20Text, contains('不等于 1024'));
    expect(c20Text, contains('实际：无'));
    expect(c20Text, contains('值不存在（除 exists 外均不命中，含不等于）'));

    final card3Text = _textsInside(
      tester,
      find.byKey(const Key('dry-run-rule-trace-rule-3')),
    ).join(' ');
    expect(card3Text, contains('桶号 42'));
    expect(card3Text, contains('未通过'));
    expect(card3Text, contains('无条件（恒满足）'));

    final card4Text = _textsInside(
      tester,
      find.byKey(const Key('dry-run-rule-trace-rule-4')),
    ).join(' ');
    expect(card4Text, contains('元数据过滤后候选 0 个'));

    final c40Text = _textsInside(
      tester,
      find.byKey(const Key('dry-run-rule-trace-cond-4-0')),
    ).join(' ');
    expect(c40Text, contains('消息条数 存在'));
    expect(c40Text, contains('存在性检查通过'));
    expect(tester.takeException(), isNull);
  });

  testWidgets('无 rule_trace 时不渲染逐条判定区块', (tester) async {
    await pumpResult(
      tester,
      const Selection(mode: 'failover', effectiveOrder: 'failover'),
    );
    expect(find.byKey(const Key('dry-run-rule-trace')), findsNothing);
    expect(tester.takeException(), isNull);
  });

  testWidgets('最小 900x600 窗口下逐条判定区滚动到底无溢出', (tester) async {
    final raw = _traceFixture();
    final rules = raw['rule_trace'] as List;
    for (final item in rules) {
      final map = item as Map<String, dynamic>;
      map['rule_name'] = '这是一条名称很长的规则-${map['rule_index']}-用于验证窄窗口折行不溢出';
    }
    await pumpResult(
      tester,
      Selection.fromJson(raw),
      size: const Size(900, 600),
    );
    await tester.scrollUntilVisible(
      find.byKey(const Key('dry-run-rule-trace-cond-5-0')),
      200,
    );
    await tester.pumpAndSettle();
    expect(
      find.byKey(const Key('dry-run-rule-trace-cond-5-0')),
      findsOneWidget,
    );
    expect(tester.takeException(), isNull);
  });
}
