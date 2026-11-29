import 'package:flutter/gestures.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:msr_admin/theme.dart';
import 'package:msr_admin/ui/styled_dropdown.dart';

void main() {
  testWidgets('仓内 StyledDropdown 打开自绘菜单并回报选择', (tester) async {
    String? selected = 'openai_chat';
    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(
          body: StyledDropdown(
            value: selected,
            options: const ['openai_chat', 'openai_responses', 'anthropic'],
            onChanged: (value) => selected = value,
          ),
        ),
      ),
    );
    await tester.tap(find.byType(StyledDropdown));
    await tester.pumpAndSettle();
    expect(find.text('openai_responses'), findsOneWidget);
    await tester.tap(find.text('openai_responses'));
    await tester.pumpAndSettle();
    expect(selected, 'openai_responses');
  });
  testWidgets('选项悬停显示独立原理小窗且不影响点击选择', (tester) async {
    String? selected = 'a';
    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(
          body: StyledDropdown(
            value: selected,
            options: const ['a', 'b'],
            tooltipOf: (option) => option == 'b' ? '按权重决定选择概率。' : null,
            onChanged: (value) => selected = value,
          ),
        ),
      ),
    );
    final mouse = await tester.createGesture(kind: PointerDeviceKind.mouse);
    await mouse.addPointer(location: Offset.zero);
    addTearDown(mouse.removePointer);

    await tester.tap(find.byType(StyledDropdown));
    await tester.pumpAndSettle();
    expect(find.text('按权重决定选择概率。'), findsNothing);
    await mouse.moveTo(tester.getCenter(find.text('b')));
    await tester.pump(const Duration(milliseconds: 300));
    await tester.pumpAndSettle();
    expect(find.text('按权重决定选择概率。'), findsOneWidget);

    await tester.tap(find.text('b'));
    await tester.pumpAndSettle();
    expect(selected, 'b');
  });
  testWidgets('下方空间不足时自动向上弹出且菜单不超出屏幕', (tester) async {
    tester.view.physicalSize = const Size(900, 600);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    const options = [
      'failover',
      'sticky_failover',
      'round_robin',
      'random',
      'weighted_random',
      'weighted_round_robin',
      'least_inflight',
      'adaptive',
      'quota_aware',
      'cost_first',
      'session_affinity',
      'rule_based',
    ];
    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: const Scaffold(
          body: Align(
            alignment: Alignment.bottomCenter,
            child: Padding(
              padding: EdgeInsets.only(bottom: 20),
              child: SizedBox(
                width: 300,
                child: _BottomDropdown(options: options),
              ),
            ),
          ),
        ),
      ),
    );
    await tester.tap(find.byType(StyledDropdown));
    await tester.pumpAndSettle();
    final menu = tester.getRect(find.byType(CompositedTransformFollower));
    expect(menu.top, greaterThanOrEqualTo(0));
    expect(menu.bottom, lessThanOrEqualTo(600));
    expect(tester.takeException(), isNull);
  });
}

class _BottomDropdown extends StatelessWidget {
  const _BottomDropdown({required this.options});

  final List<String> options;

  @override
  Widget build(BuildContext context) =>
      StyledDropdown(value: 'failover', options: options, onChanged: (_) {});
}
