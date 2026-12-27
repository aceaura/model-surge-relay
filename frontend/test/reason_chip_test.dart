import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:msr_admin/theme.dart';
import 'package:msr_admin/ui/reason_chip.dart';

import 'test_support.dart';

void main() {
  test('九种排除原因使用设计约定的中文标签与色调', () {
    const labels = {
      'policy_disabled': '分组已停用',
      'binding_disabled': '成员已停用',
      'disabled': '上游已停用',
      'protocol_mismatch': '协议不支持',
      'cooling': '冷却中',
      'already_tried': '本请求已尝试',
      'quota_exhausted': '配额耗尽',
      'rule_unmatched': '规则未命中',
      'upstream_metadata_mismatch': '元数据不符',
    };
    for (final entry in labels.entries) {
      expect(reasonLabel(entry.key), entry.value);
    }
    expect(reasonTone('cooling'), ReasonTone.warning);
    expect(reasonTone('disabled'), ReasonTone.danger);
    expect(reasonTone('protocol_mismatch'), ReasonTone.violet);
    expect(reasonTone('already_tried'), ReasonTone.neutral);
    expect(reasonLabel('future_reason'), 'future_reason');
    expect(reasonLabel(''), '未知原因');
  });

  test('新增三种能力排除原因使用中文标签与非失败红色调', () {
    const labels = {
      'vision_unsupported': '识图能力不符',
      'effort_unsupported': '推理档不符',
      'capability_unknown': '能力未声明',
    };
    for (final entry in labels.entries) {
      expect(reasonLabel(entry.key), entry.value);
      expect(reasonTone(entry.key), isNot(ReasonTone.danger));
    }
    expect(reasonTone('vision_unsupported'), ReasonTone.warning);
    expect(reasonTone('effort_unsupported'), ReasonTone.warning);
    expect(reasonTone('capability_unknown'), ReasonTone.neutral);
  });

  testWidgets('ReasonChip 渲染能力排除中文文案且不显示英文原始码', (tester) async {
    await pumpPage(
      tester,
      const Wrap(
        children: [
          ReasonChip(reason: 'vision_unsupported'),
          ReasonChip(reason: 'effort_unsupported'),
          ReasonChip(reason: 'capability_unknown'),
        ],
      ),
    );

    expect(find.text('识图能力不符'), findsOneWidget);
    expect(find.text('推理档不符'), findsOneWidget);
    expect(find.text('能力未声明'), findsOneWidget);
    expect(find.text('vision_unsupported'), findsNothing);
    expect(find.text('effort_unsupported'), findsNothing);
    expect(find.text('capability_unknown'), findsNothing);

    final context = tester.element(find.text('识图能力不符'));
    final t = context.tokens;
    final unsupportedText = tester.widget<Text>(find.text('识图能力不符'));
    final unknownText = tester.widget<Text>(find.text('能力未声明'));
    expect(unsupportedText.style?.color, t.warnInk);
    expect(unsupportedText.style?.color, isNot(t.dangerInk));
    expect(unknownText.style?.color, t.dim);

    final chipBox = tester.widget<Container>(
      find
          .ancestor(of: find.text('识图能力不符'), matching: find.byType(Container))
          .first,
    );
    expect((chipBox.decoration as BoxDecoration).color, t.warnSoft);
    expect(tester.takeException(), isNull);
  });

  testWidgets('ReasonChip 显示中文标签，冷却原因附截止时间提示', (tester) async {
    await pumpPage(
      tester,
      Wrap(
        children: [
          const ReasonChip(reason: 'quota_exhausted'),
          ReasonChip(
            reason: 'cooling',
            coolingUntil: DateTime.utc(2026, 12, 19, 12),
          ),
        ],
      ),
    );

    expect(find.text('配额耗尽'), findsOneWidget);
    expect(find.text('冷却中'), findsOneWidget);
    expect(find.byType(Tooltip), findsOneWidget);
    expect(
      tester.widget<Tooltip>(find.byType(Tooltip)).message,
      contains('冷却截止：'),
    );
  });
}
