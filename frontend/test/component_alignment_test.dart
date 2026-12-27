import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:msr_admin/theme.dart';
import 'package:msr_admin/ui/collapsible_section.dart';
import 'package:msr_admin/ui/icon_tag.dart';
import 'package:msr_admin/ui/page_entrance.dart';
import 'package:msr_admin/ui/page_header.dart';
import 'package:msr_admin/ui/styled_dropdown.dart';
import 'package:msr_admin/ui/summary_band.dart';
import 'package:msr_admin/ui/top_toast.dart';

void main() {
  test('主题主色与蓝紫品牌 ICON 对齐且禁用框边框一致', () {
    expect(AppTokens.light.primary, const Color(0xFF4F5AFB));
    expect(AppTokens.light.primaryInk, const Color(0xFF4338CA));
    expect(AppTokens.light.primarySoft, const Color(0xFFE8EAFE));
    expect(AppTokens.dark.primary, const Color(0xFF6366F1));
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
            stats: const [BandStat('启用', 2)],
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

  testWidgets('SummaryBand 落词与删词同步外部 controller，重建后芯片不丢且不清输入草稿', (
    tester,
  ) async {
    final controller = TextEditingController();
    addTearDown(controller.dispose);
    final queries = <String>[];
    var showBand = true;
    late StateSetter setHostState;

    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(
          body: StatefulBuilder(
            builder: (context, setState) {
              setHostState = setState;
              return showBand
                  ? SummaryBand(
                      summary: '2 个组',
                      stats: const [BandStat('启用', 2)],
                      searchHint: '搜索',
                      clickableStats: true,
                      controller: controller,
                      onSearch: (value) {
                        queries.add(value);
                        setState(() {});
                      },
                    )
                  : const SizedBox.shrink();
            },
          ),
        ),
      ),
    );

    await tester.enterText(
      find.byKey(const Key('summary-search-field')),
      'blue ',
    );
    await tester.pump();
    expect(controller.text, 'blue');

    await tester.enterText(
      find.byKey(const Key('summary-search-field')),
      'uncommitted',
    );
    await tester.pump();
    await tester.tap(find.text('启用: 2'));
    await tester.pump();
    expect(controller.text, 'blue 启用');
    expect(
      tester
          .widget<TextField>(find.byKey(const Key('summary-search-field')))
          .controller
          ?.text,
      'uncommitted',
    );

    setHostState(() => showBand = false);
    await tester.pump();
    setHostState(() => showBand = true);
    await tester.pump();

    expect(find.text('blue'), findsOneWidget);
    expect(find.text('启用'), findsWidgets);
    expect(controller.text, 'blue 启用');

    await tester.tap(find.text('blue'));
    await tester.pump();
    expect(controller.text, '启用');
    expect(queries.last, '启用');
  });

  testWidgets('卡片标签用 Upstream 浅蓝且 SummaryBand 胶囊尺寸对齐', (tester) async {
    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: const Scaffold(
          body: Column(
            children: [
              SummaryBand(
                summary: '2 个分组',
                stats: [BandStat('轮询', 2)],
                searchHint: '搜索',
              ),
              IconTag(label: '轮询'),
            ],
          ),
        ),
      ),
    );

    final tagContainer = tester.widget<Container>(
      find
          .ancestor(of: find.text('轮询'), matching: find.byType(Container))
          .first,
    );
    final statContainer = tester.widget<Container>(
      find
          .ancestor(of: find.text('轮询: 2'), matching: find.byType(Container))
          .first,
    );
    final expected = iconPaletteColors('轮询', dark: false);
    expect(
      (tagContainer.decoration as BoxDecoration).color,
      const Color(0xFFE7F0FB),
    );
    expect((statContainer.decoration as BoxDecoration).color, expected.$1);
    expect(
      tagContainer.padding,
      const EdgeInsets.symmetric(horizontal: 7, vertical: 2),
    );
    expect(
      statContainer.padding,
      const EdgeInsets.symmetric(horizontal: 8, vertical: 2),
    );
  });

  testWidgets('IconTag 暗色为 Upstream 深底浅蓝且 BandStat 优先按 colorKey 取色', (
    tester,
  ) async {
    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme().copyWith(brightness: Brightness.dark),
        home: const Scaffold(
          body: Column(
            children: [
              IconTag(label: 'Anthropic Messages'),
              SummaryBand(
                summary: '1 个上游',
                stats: [
                  BandStat('Anthropic Messages', 1, colorKey: 'anthropic'),
                ],
              ),
            ],
          ),
        ),
      ),
    );
    final tagContainer = tester.widget<Container>(
      find
          .ancestor(
            of: find.text('Anthropic Messages'),
            matching: find.byType(Container),
          )
          .first,
    );
    final statContainer = tester.widget<Container>(
      find
          .ancestor(
            of: find.text('Anthropic Messages: 1'),
            matching: find.byType(Container),
          )
          .first,
    );
    expect(
      (tagContainer.decoration as BoxDecoration).color,
      const Color(0xFF2B4560),
    );
    final expected = iconPaletteColors('anthropic', dark: true);
    expect((statContainer.decoration as BoxDecoration).color, expected.$1);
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
