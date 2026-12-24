import 'package:flutter/gestures.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:msr_admin/models.dart';
import 'package:msr_admin/theme.dart';
import 'package:msr_admin/ui/trend_chart.dart';

import 'test_support.dart';

void main() {
  testWidgets('CustomPainter 绘制空桶、定位折线点并显示悬停详情', (tester) async {
    final points = [
      TrendPoint(
        time: DateTime.utc(2026, 12, 19, 10),
        requests: 2,
        inputTokens: 10,
        outputTokens: 5,
        cacheReadTokens: 2,
        errors: 1,
      ),
      TrendPoint(time: DateTime.utc(2026, 12, 19, 11)),
      TrendPoint(
        time: DateTime.utc(2026, 12, 19, 12),
        requests: 1,
        inputTokens: 4,
        outputTokens: 8,
      ),
    ];
    await pumpPage(
      tester,
      const SizedBox(
        width: 600,
        child: TrendChart(points: [], bucket: 'hour'),
      ),
    );
    expect(find.text('暂无趋势数据'), findsOneWidget);

    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(
          body: SizedBox(
            width: 600,
            child: TrendChart(points: points, bucket: 'hour'),
          ),
        ),
      ),
    );
    await tester.pumpAndSettle();

    final paintFinder = find.descendant(
      of: find.byType(TrendChart),
      matching: find.byType(CustomPaint),
    );
    final painter = tester.widget<CustomPaint>(paintFinder).painter;
    expect(painter, isA<TrendChartPainter>());
    final chartPainter = painter! as TrendChartPainter;
    expect(
      chartPainter.pointIndexAt(const Offset(142, 40), const Size(600, 240)),
      0,
    );
    expect(
      chartPainter.pointIndexAt(const Offset(2, 40), const Size(600, 240)),
      isNull,
    );
    expect(tester.takeException(), isNull);

    final gesture = await tester.createGesture(kind: PointerDeviceKind.mouse);
    addTearDown(gesture.removePointer);
    await gesture.addPointer();
    await gesture.moveTo(
      tester.getTopLeft(find.byType(TrendChart)) + const Offset(142, 40),
    );
    await tester.pump();
    expect(find.text('请求 2 · 错误 1'), findsOneWidget);
    expect(find.text('输入 10 · 输出 5'), findsOneWidget);
    expect(find.text('缓存读取 2'), findsOneWidget);
  });
}
