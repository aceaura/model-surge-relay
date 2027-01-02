import 'dart:io';

import 'package:flutter/gestures.dart';
import 'package:flutter/material.dart';
import 'package:flutter/rendering.dart' show RenderParagraph;
import 'package:flutter/services.dart' show FontLoader;
import 'package:flutter_test/flutter_test.dart';
import 'package:msr_admin/theme.dart';
import 'package:msr_admin/ui/styled_dropdown.dart';

void main() {
  setUpAll(() async {
    for (final path in [
      r'C:\Windows\Fonts\segoeui.ttf',
      r'C:\Windows\Fonts\segoeuib.ttf',
    ]) {
      final file = File(path);
      if (file.existsSync()) {
        final loader = FontLoader('Segoe UI')
          ..addFont(Future.value(file.readAsBytesSync().buffer.asByteData()));
        await loader.load();
      }
    }
  });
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

  testWidgets('菜单打开时父组件多次传入内容相同的新 options List 不报错且菜单只有一份', (tester) async {
    var options = <String>['a', 'b', 'c'];
    var selected = 'a';
    late StateSetter setHostState;
    final follower = find.byType(CompositedTransformFollower);

    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(
          body: StatefulBuilder(
            builder: (context, setState) {
              setHostState = setState;
              return StyledDropdown(
                value: selected,
                options: options,
                onChanged: (value) =>
                    setHostState(() => selected = value ?? selected),
              );
            },
          ),
        ),
      ),
    );

    await tester.tap(find.byType(StyledDropdown));
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
    expect(follower, findsOneWidget);

    for (var round = 0; round < 5; round++) {
      setHostState(() {
        // 每次全新 List 实例但内容相同（模拟父页轮询 options 重建）。
        options = List<String>.from(const ['a', 'b', 'c']);
        if (round.isEven) selected = 'b';
      });
      await tester.pump();
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 20));
      expect(tester.takeException(), isNull, reason: 'round=$round');
      expect(follower, findsOneWidget, reason: 'round=$round 菜单应仍打开');
      final items = find.descendant(
        of: follower,
        matching: find.byType(InkResponse),
      );
      expect(items, findsNWidgets(3), reason: 'round=$round 菜单项不应翻倍');
      for (final label in ['a', 'b', 'c']) {
        expect(
          find.descendant(of: follower, matching: find.text(label)),
          findsOneWidget,
          reason: 'round=$round label=$label',
        );
      }
    }

    await tester.tap(find.descendant(of: follower, matching: find.text('b')));
    await tester.pumpAndSettle();
    expect(follower, findsNothing);
    expect(tester.takeException(), isNull);
  });

  testWidgets('菜单打开时 options/value 真变化经 post-frame 刷新菜单且可点击选择', (tester) async {
    var options = <String>['a', 'b'];
    var selected = 'a';
    String? changedValue;
    late StateSetter setHostState;
    final follower = find.byType(CompositedTransformFollower);

    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(
          body: StatefulBuilder(
            builder: (context, setState) {
              setHostState = setState;
              return StyledDropdown(
                value: selected,
                options: options,
                onChanged: (value) => setHostState(() {
                  changedValue = value;
                  selected = value ?? selected;
                }),
              );
            },
          ),
        ),
      ),
    );

    await tester.tap(find.byType(StyledDropdown));
    await tester.pumpAndSettle();
    expect(follower, findsOneWidget);
    expect(tester.takeException(), isNull);

    setHostState(() {
      options = List<String>.from(const ['a', 'b', 'new-opt']);
      selected = 'b';
    });
    await tester.pump();
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 20));
    expect(tester.takeException(), isNull);
    expect(follower, findsOneWidget);

    final newOptInMenu = find.descendant(
      of: follower,
      matching: find.text('new-opt'),
    );
    expect(newOptInMenu, findsOneWidget, reason: 'post-frame 后菜单应显示新选项');
    final selectedRowB = find
        .ancestor(of: find.text('b'), matching: find.byType(InkResponse))
        .first;
    final selectedRowA = find
        .ancestor(of: find.text('a'), matching: find.byType(InkResponse))
        .first;
    expect(
      find.descendant(of: selectedRowB, matching: find.byIcon(Icons.check)),
      findsOneWidget,
      reason: '选中勾应移动到 b',
    );
    expect(
      find.descendant(of: selectedRowA, matching: find.byIcon(Icons.check)),
      findsNothing,
    );

    final newOptItem = find.descendant(
      of: follower,
      matching: find.widgetWithText(InkResponse, 'new-opt'),
    );
    expect(newOptItem, findsOneWidget);
    await tester.ensureVisible(newOptItem);
    await tester.pump();
    expect(tester.takeException(), isNull);
    await tester.tap(newOptItem);
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
    expect(changedValue, 'new-opt');
    expect(selected, 'new-opt');
    expect(follower, findsNothing, reason: '点击选项后菜单应关闭');
  });

  testWidgets('maxFitWidth 限制触发器宽度且菜单与触发器左右同宽，长 label 省略仍可选中', (tester) async {
    tester.view.physicalSize = const Size(1000, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    const longLabel = 'very-long-upstream-option-label-0123456789abcd';
    String? selected = 'a';
    final follower = find.byType(CompositedTransformFollower);

    Future<void> pumpHost(double? maxFitWidth) => tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(
          body: Align(
            alignment: Alignment.topLeft,
            child: StyledDropdown(
              value: selected,
              options: const ['a', longLabel],
              fitContent: true,
              maxFitWidth: maxFitWidth,
              onChanged: (value) => selected = value,
            ),
          ),
        ),
      ),
    );

    await pumpHost(124);
    await tester.pumpAndSettle();
    final triggerWidth = tester.getSize(find.byType(StyledDropdown)).width;
    expect(triggerWidth, lessThanOrEqualTo(124.0));
    expect(triggerWidth, 124.0);

    await tester.tap(find.byType(StyledDropdown));
    await tester.pumpAndSettle();
    expect(follower, findsOneWidget);
    final menuRect = tester.getRect(
      find.descendant(of: follower, matching: find.byType(Container)).first,
    );
    expect(
      menuRect.width,
      triggerWidth,
      reason: '菜单应与触发器左右同宽对齐（Upstream 紧凑筛选规格）',
    );
    final menuLabel = find.descendant(
      of: follower,
      matching: find.text(longLabel),
    );
    expect(menuLabel, findsOneWidget);
    final paragraph = tester.renderObject<RenderParagraph>(menuLabel);
    expect(paragraph.didExceedMaxLines, isTrue, reason: '同宽菜单内长 label 应行内省略');

    await tester.tap(menuLabel);
    await tester.pumpAndSettle();
    expect(selected, longLabel);
    expect(follower, findsNothing);
    expect(tester.takeException(), isNull);

    // 不传 maxFitWidth 时默认仍封顶 420（长 label 宽度 + 54 超过 124），
    // 菜单仍按选项自然宽展开，表单下拉不受同宽约束影响。
    await pumpHost(null);
    await tester.pumpAndSettle();
    final defaultTriggerWidth = tester
        .getSize(find.byType(StyledDropdown))
        .width;
    expect(defaultTriggerWidth, greaterThan(124.0));
    expect(defaultTriggerWidth, lessThanOrEqualTo(420.0));
    await tester.tap(find.byType(StyledDropdown));
    await tester.pumpAndSettle();
    expect(follower, findsOneWidget);
    final defaultMenuRect = tester.getRect(
      find.descendant(of: follower, matching: find.byType(Container)).first,
    );
    expect(defaultMenuRect.width, greaterThan(124.0));
    expect(defaultMenuRect.width, greaterThanOrEqualTo(defaultTriggerWidth));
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
