import 'dart:async';

import 'package:flutter/foundation.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:msr_admin/ui/auto_refresh.dart';
import 'package:msr_admin/ui/styled_dropdown.dart';

import 'test_support.dart';

void main() {
  testWidgets('控制器仅在启用且激活时计时，失活后不再刷新', (tester) async {
    var refreshes = 0;
    final controller = AutoRefreshController(
      interval: const Duration(seconds: 5),
      active: false,
      onRefresh: () => refreshes++,
    );

    expect(controller.enabled, isTrue);
    expect(controller.isTimerActive, isFalse);
    await tester.pump(const Duration(seconds: 12));
    expect(refreshes, 0);

    controller.setActive(true);
    expect(controller.isTimerActive, isTrue);
    await tester.pump(const Duration(seconds: 5));
    expect(refreshes, 1);
    await tester.pump(const Duration(seconds: 5));
    expect(refreshes, 2);

    controller.setActive(false);
    expect(controller.isTimerActive, isFalse);
    await tester.pump(const Duration(seconds: 20));
    expect(refreshes, 2);

    controller
      ..setActive(true)
      ..setInterval(Duration.zero);
    expect(controller.enabled, isFalse);
    expect(controller.isTimerActive, isFalse);
    await tester.pump(const Duration(seconds: 20));
    expect(refreshes, 2);
    controller.dispose();
  });

  testWidgets('进行中的刷新完成前跳过并发 tick', (tester) async {
    var calls = 0;
    final completer = Completer<void>();
    final controller = AutoRefreshController(
      interval: const Duration(seconds: 5),
      active: true,
      onRefresh: () {
        calls++;
        return completer.future;
      },
    );

    await tester.pump(const Duration(seconds: 5));
    await tester.pump(const Duration(seconds: 5));
    expect(calls, 1);
    expect(controller.isRefreshing, isTrue);
    completer.complete();
    await tester.pump();
    expect(controller.isRefreshing, isFalse);
    await tester.pump(const Duration(seconds: 5));
    expect(calls, 2);
    controller.dispose();
  });

  testWidgets('选择器提供关和四档秒数并通知变更', (tester) async {
    var seconds = 0;
    await pumpPage(
      tester,
      AutoRefresh(
        seconds: 0,
        active: false,
        onChanged: (value) => seconds = value,
        onRefresh: () {},
      ),
    );

    final dropdown = tester.widget<StyledDropdown>(
      find.byKey(const ValueKey('auto-refresh-interval')),
    );
    expect(dropdown.options, ['0', '5', '10', '30', '60']);
    expect(dropdown.labelOf!('0'), '关');
    expect(dropdown.labelOf!('30'), '30 秒');
    dropdown.onChanged('10');
    expect(seconds, 10);
  });
}
