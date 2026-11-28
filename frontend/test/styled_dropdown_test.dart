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
}
