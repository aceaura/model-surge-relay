import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:msr_admin/theme.dart';
import 'package:msr_admin/ui/collapsible_section.dart';
import 'package:msr_admin/ui/page_entrance.dart';
import 'package:msr_admin/ui/page_header.dart';
import 'package:msr_admin/ui/styled_dropdown.dart';
import 'package:msr_admin/ui/summary_band.dart';
import 'package:msr_admin/ui/top_toast.dart';

void main() {
  test('主题与 Upstream 翡翠绿及禁用框边框保持一致', () {
    expect(AppTokens.light.primary, const Color(0xFF16A34A));
    expect(AppTokens.light.primaryInk, const Color(0xFF15803D));
    expect(AppTokens.light.primarySoft, const Color(0xFFDDF2E4));
    expect(AppTokens.dark.primary, const Color(0xFF34C77B));
    final theme = buildAppTheme();
    final input = theme.inputDecorationTheme;
    expect(input.disabledBorder, isNotNull);
    expect(
      (input.disabledBorder as OutlineInputBorder).borderSide.color,
      (input.enabledBorder as OutlineInputBorder).borderSide.color,
    );
  });

  testWidgets('SummaryBand 多关键字落词、去重并可点击统计', (tester) async {
    final queries = <String>[];
    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(
          body: SummaryBand(
            summary: '2 个组',
            stats: const [BandStat('启用', 2, tone: BandTone.success)],
            searchHint: '搜索公开名或备注',
            clickableStats: true,
            onSearch: queries.add,
          ),
        ),
      ),
    );
    await tester.enterText(
      find.byKey(const Key('summary-search-field')),
      'blue ',
    );
    await tester.pump();
    await tester.enterText(
      find.byKey(const Key('summary-search-field')),
      'prod ',
    );
    await tester.pump();
    expect(queries, ['blue', 'blue prod']);
    expect(find.text('blue'), findsOneWidget);
    expect(find.text('prod'), findsOneWidget);

    await tester.tap(find.text('启用: 2'));
    await tester.pump();
    expect(queries.last, 'blue prod 启用');
    await tester.tap(find.text('blue'));
    await tester.pump();
    expect(queries.last, 'prod 启用');
  });

  testWidgets('PageHeader 复用 Upstream 的 crumb 路径与数量样式', (tester) async {
    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: const Scaffold(
          body: PageHeader(title: '上游', count: 2, crumb: '管理', trailing: []),
        ),
      ),
    );
    expect(find.text('管理'), findsOneWidget);
    expect(find.text('上游'), findsOneWidget);
    expect(find.text('2 个'), findsOneWidget);
    expect(find.byIcon(Icons.chevron_right), findsOneWidget);
  });

  testWidgets('StyledDropdown 禁用且 FormField 跟随外部值', (tester) async {
    var value = 'a';
    late StateSetter setOuterState;
    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(
          body: StatefulBuilder(
            builder: (context, setState) {
              setOuterState = setState;
              return Column(
                children: [
                  Form(
                    child: StyledDropdownFormField(
                      value: value,
                      options: const ['a', 'b'],
                      onChanged: (_) {},
                    ),
                  ),
                  StyledDropdown(
                    value: 'a',
                    options: const ['a', 'b'],
                    enabled: false,
                    onChanged: (_) {},
                  ),
                ],
              );
            },
          ),
        ),
      ),
    );
    setOuterState(() => value = 'b');
    await tester.pump();
    expect(find.text('b'), findsOneWidget);

    await tester.tap(find.byType(StyledDropdown).last);
    await tester.pumpAndSettle();
    expect(find.byType(InkResponse), findsNothing);
  });

  testWidgets('dropUp 菜单位于触发器上方', (tester) async {
    tester.view.physicalSize = const Size(800, 600);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: const Scaffold(
          body: Align(
            alignment: Alignment.bottomLeft,
            child: Padding(
              padding: EdgeInsets.only(bottom: 20),
              child: SizedBox(
                width: 180,
                child: StyledDropdown(
                  value: 'a',
                  options: ['a', 'b'],
                  dropUp: true,
                  onChanged: _ignore,
                ),
              ),
            ),
          ),
        ),
      ),
    );
    await tester.tap(find.byType(StyledDropdown));
    await tester.pumpAndSettle();
    expect(
      tester.getBottomLeft(find.text('b')).dy,
      lessThan(tester.getTopLeft(find.byType(StyledDropdown)).dy),
    );
  });

  testWidgets('PageEntrance trigger 重播动画但不替换 child', (tester) async {
    Widget wrap(String trigger) => MaterialApp(
      home: PageEntrance(trigger: trigger, child: const Text('常驻内容')),
    );
    await tester.pumpWidget(wrap('a'));
    await tester.pumpAndSettle();
    await tester.pumpWidget(wrap('b'));
    await tester.pump();
    final fade = tester.widget<FadeTransition>(
      find.descendant(
        of: find.byType(PageEntrance),
        matching: find.byType(FadeTransition),
      ),
    );
    expect(fade.opacity.value, lessThan(.05));
    expect(find.text('常驻内容'), findsOneWidget);
    await tester.pumpAndSettle();
  });

  testWidgets('CollapsibleSection 折叠不丢输入，TopToast 自动退出', (tester) async {
    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(
          body: Column(
            children: [
              CollapsibleSection(
                icon: Icons.settings,
                title: '连接',
                subtitle: '保留输入',
                initiallyExpanded: true,
                child: const TextField(key: Key('collapsed-field')),
              ),
              Builder(
                builder: (context) => TextButton(
                  onPressed: () => TopToast.show(context, '已完成'),
                  child: const Text('toast'),
                ),
              ),
            ],
          ),
        ),
      ),
    );
    await tester.enterText(find.byKey(const Key('collapsed-field')), 'draft');
    await tester.tap(find.text('连接'));
    await tester.pumpAndSettle();
    expect(find.text('draft'), findsOneWidget);
    await tester.tap(find.text('toast'));
    await tester.pump();
    expect(find.text('已完成'), findsOneWidget);
    await tester.pump(const Duration(seconds: 3));
    await tester.pumpAndSettle();
    expect(find.text('已完成'), findsNothing);
  });
}

void _ignore(String? value) {}
