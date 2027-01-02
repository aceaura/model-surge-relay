import 'dart:convert';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter/rendering.dart' show RenderBox, RenderParagraph;
import 'package:flutter/services.dart' show FontLoader;
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/api_client.dart';
import 'package:msr_admin/pages/logs_page.dart';
import 'package:msr_admin/theme.dart';
import 'package:msr_admin/ui/page_header.dart';
import 'package:msr_admin/ui/styled_dropdown.dart';

import 'test_support.dart';

const _controlKeys = [
  'logs-source-filter',
  'logs-upstream-filter',
  'logs-model-filter',
  'logs-level-filter',
  'logs-follow-button',
  'logs-clear-button',
];

Future<void> _loadFamilyFont(String family, String path) async {
  final file = File(path);
  if (!file.existsSync()) return;
  final bytes = file.readAsBytesSync();
  final loader = FontLoader(family)
    ..addFont(Future.value(bytes.buffer.asByteData()));
  await loader.load();
}

Map<String, dynamic> _entry(int seq, String message) => {
  'seq': seq,
  'time': null,
  'level': 'info',
  'source': 'proxy',
  'message': message,
};

http.Response _json(Object body) => http.Response(
  jsonEncode(body),
  200,
  headers: const {'content-type': 'application/json; charset=utf-8'},
);

ApiClient _mockLogsClient(
  Future<http.Response> Function(http.Request req) onLogs, {
  List<String> upstreamNames = const ['slow-upstream-A'],
  List<String> downstreamNames = const ['chat-lg2-bd2008'],
}) => fakeClient((request) async {
  switch (request.url.path) {
    case '/admin/logs/service':
      return onLogs(request);
    case '/admin/upstreams':
      return _json({
        'upstreams': [
          for (var i = 0; i < upstreamNames.length; i++)
            upstreamJson(id: 'u$i', name: upstreamNames[i]),
        ],
      });
    case '/admin/downstreams':
      return _json({
        'downstreams': [
          for (var i = 0; i < downstreamNames.length; i++)
            downstreamJson(id: 'd$i', name: downstreamNames[i]),
        ],
      });
    default:
      return _json({});
  }
});

Future<void> _pumpFrames(WidgetTester tester, [int frames = 8]) async {
  for (var i = 0; i < frames; i++) {
    await tester.pump(const Duration(milliseconds: 20));
  }
}

Map<String, Rect> _controlRects(WidgetTester tester) {
  final map = <String, Rect>{};
  for (final k in _controlKeys) {
    final box = tester.renderObject<RenderBox>(find.byKey(Key(k)));
    map[k] = box.localToGlobal(Offset.zero) & box.size;
  }
  return map;
}

void _expectNoOverlap(List<Rect> rects, List<String> names) {
  for (var i = 0; i < rects.length; i++) {
    for (var j = i + 1; j < rects.length; j++) {
      expect(
        rects[i].overlaps(rects[j]),
        isFalse,
        reason: '${names[i]} 与 ${names[j]} 不得重叠: ${rects[i]} vs ${rects[j]}',
      );
    }
  }
}

double _rowCenterDy(WidgetTester tester, String key) {
  final box = tester.renderObject<RenderBox>(find.byKey(Key(key)));
  return box.localToGlobal(Offset(0, box.size.height / 2)).dy;
}

void main() {
  setUpAll(() async {
    // 与 Windows 桌面一致的 Segoe UI 比例字体，避免 flutter test 默认 Ahem 方块字宽把触发器虚撑。
    await _loadFamilyFont('Segoe UI', r'C:\Windows\Fonts\segoeui.ttf');
    await _loadFamilyFont('Segoe UI', r'C:\Windows\Fonts\segoeuib.ttf');
    try {
      await _loadFamilyFont('Microsoft YaHei', r'C:\Windows\Fonts\msyh.ttc');
    } catch (_) {
      // 若测试环境不支持 TTC 字体集合，CJK 字宽回退亦接近全角字号宽。
    }
  });

  testWidgets(
    '页头 U2 默认真实客户区几何（客户区 1062.9 减侧栏 236=826.9、短名上游/模型、103 条）单行与 8px 间距',
    (tester) async {
      final entries = [
        for (var i = 1; i <= 103; i++)
          _entry(i, 'row-$i model=chat-lg2 upstream=slow-up-A'),
      ];
      final client = _mockLogsClient(
        (_) async => _json({'entries': entries, 'next': 103, 'reset': false}),
        upstreamNames: const ['slow-up-A'],
        downstreamNames: const ['chat-lg2'],
      );
      tester.view.physicalSize = const Size(1062.9, 731.4);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.reset);
      await tester.pumpWidget(
        MaterialApp(
          theme: buildAppTheme(),
          home: Scaffold(
            body: Row(
              children: [
                const SizedBox(width: 236, height: 731.4),
                SizedBox(
                  width: 826.9,
                  height: 731.4,
                  child: LogsPage(client: client, active: false),
                ),
              ],
            ),
          ),
        ),
      );
      await _pumpFrames(tester);
      try {
        expect(tester.takeException(), isNull);
        expect(find.byType(PageHeader), findsOneWidget);
        final titleFinder = find.text('日志');
        expect(titleFinder, findsOneWidget);
        final titleParagraph = tester.renderObject<RenderParagraph>(
          titleFinder,
        );
        expect(titleParagraph.size.width, greaterThanOrEqualTo(32.0));
        expect(titleParagraph.didExceedMaxLines, isFalse, reason: '标题「日志」不得省略');
        final countParagraph = tester.renderObject<RenderParagraph>(
          find.text('103 个'),
        );
        expect(
          countParagraph.didExceedMaxLines,
          isFalse,
          reason: '103 个 计数须完整显示',
        );

        final rects = _controlRects(tester);
        final sorted = rects.entries.toList()
          ..sort((a, b) => a.value.left.compareTo(b.value.left));
        expect(
          sorted.map((e) => e.key).toList(),
          _controlKeys,
          reason: '从左到右控件顺序不变',
        );
        for (final e in rects.entries) {
          debugPrint(
            'U2-budget ${e.key}: width=${e.value.width.toStringAsFixed(2)} top=${e.value.top.toStringAsFixed(2)} centerDy=${e.value.center.dy.toStringAsFixed(2)}',
          );
        }
        final wrapBox = tester.renderObject<RenderBox>(
          find.descendant(
            of: find.byType(PageHeader),
            matching: find.byType(Wrap),
          ),
        );
        final sumControls = rects.values.fold<double>(0, (s, r) => s + r.width);
        debugPrint(
          'U2-budget titleWidth=${titleParagraph.size.width.toStringAsFixed(2)} countWidth=${countParagraph.size.width.toStringAsFixed(2)} wrapWidth=${wrapBox.size.width.toStringAsFixed(2)} sumControls=${sumControls.toStringAsFixed(2)} sumGaps=40 budgetSlack=${(wrapBox.size.width - sumControls - 40).toStringAsFixed(2)}',
        );

        // 同一行：垂直中心对齐（WrapCrossAlignment.center），中心线 y 两两差 < 1.0。
        for (var i = 0; i < sorted.length; i++) {
          for (var j = i + 1; j < sorted.length; j++) {
            final dyA = _rowCenterDy(tester, sorted[i].key);
            final dyB = _rowCenterDy(tester, sorted[j].key);
            expect(
              (dyA - dyB).abs(),
              lessThan(1.0),
              reason: '${sorted[i].key} 与 ${sorted[j].key} 应同一行',
            );
          }
          if (i > 0) {
            expect(
              sorted[i].value.left - sorted[i - 1].value.right,
              closeTo(8.0, 0.1),
              reason: '${sorted[i - 1].key} -> ${sorted[i].key} 间距应为 8px',
            );
          }
        }
      } finally {
        await tester.pumpWidget(const SizedBox.shrink());
        await tester.pump();
      }
    },
  );

  testWidgets('页头 U2 长选项增长并缩至内容宽 640 时标题/计数完整、6 控件不重叠不溢出', (tester) async {
    var extra = false;
    final client = _mockLogsClient((req) async {
      final since = int.parse(req.url.queryParameters['since'] ?? '0');
      if (since == 0) {
        return _json({
          'entries': [
            for (var i = 1; i <= 103; i++)
              _entry(
                i,
                'row-$i model=chat-lg2-bd2008 upstream=slow-upstream-A',
              ),
          ],
          'next': 103,
          'reset': false,
        });
      }
      if (!extra) {
        return _json({'entries': const [], 'next': since, 'reset': false});
      }
      return _json({
        'entries': [
          _entry(
            104,
            'grow model=ultra-long-model-name-for-header-overflow-check-001 upstream=ultra-long-upstream-name-for-header-overflow-check-001',
          ),
        ],
        'next': 104,
        'reset': false,
      });
    });

    var contentWidth = 826.9;
    late StateSetter setHostState;
    tester.view.physicalSize = const Size(1062.9, 731.4);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(
          body: StatefulBuilder(
            builder: (context, setState) {
              setHostState = setState;
              return Row(
                children: [
                  const SizedBox(width: 236, height: 731.4),
                  SizedBox(
                    width: contentWidth,
                    height: 731.4,
                    child: LogsPage(client: client, active: true),
                  ),
                ],
              );
            },
          ),
        ),
      ),
    );
    await _pumpFrames(tester);
    try {
      expect(find.text('103 个'), findsOneWidget);
      extra = true;
      await tester.pump(const Duration(milliseconds: 1600));
      await _pumpFrames(tester);
      expect(tester.takeException(), isNull);
      expect(find.text('104 个'), findsOneWidget);
      final upDropdown = tester.widget<StyledDropdown>(
        find.byKey(const Key('logs-upstream-filter')),
      );
      expect(upDropdown.options.any((o) => o.length > 40), isTrue);
      expect(upDropdown.fitContent, isTrue);
      final upWidth = tester
          .getSize(find.byKey(const Key('logs-upstream-filter')))
          .width;
      expect(upWidth, greaterThan(124.0));
      expect(upWidth, lessThanOrEqualTo(420.0));

      // 长选项下默认宽 826.9 也不溢出、标题与计数完整、控件不重叠。
      final titleAtDefault = tester.renderObject<RenderBox>(find.text('日志'));
      expect(titleAtDefault.size.width, greaterThanOrEqualTo(32.0));
      _expectNoOverlap(_controlRects(tester).values.toList(), _controlKeys);

      // 内容宽与窗口同步缩至 640（客户宽 876），多次 pump 不溢出、标题/计数完整、折行间距仍 8px。
      setHostState(() => contentWidth = 640);
      tester.view.physicalSize = const Size(640 + 236, 731.4);
      await _pumpFrames(tester, 12);
      expect(tester.takeException(), isNull);

      final titleBox = tester.renderObject<RenderBox>(find.text('日志'));
      expect(titleBox.size.width, greaterThanOrEqualTo(32.0));
      final countParagraph = tester.renderObject<RenderParagraph>(
        find.text('104 个'),
      );
      expect(countParagraph.didExceedMaxLines, isFalse);

      final rects = _controlRects(tester);
      final entriesList = rects.entries.toList()
        ..sort((a, b) {
          if ((a.value.center.dy - b.value.center.dy).abs() < 1.0) {
            return a.value.left.compareTo(b.value.left);
          }
          return a.value.center.dy.compareTo(b.value.center.dy);
        });
      final sortedRects = [for (final e in entriesList) e.value];
      _expectNoOverlap(sortedRects, [for (final e in entriesList) e.key]);
      for (var i = 1; i < entriesList.length; i++) {
        final prev = entriesList[i - 1];
        final cur = entriesList[i];
        if ((cur.value.center.dy - prev.value.center.dy).abs() < 1.0) {
          expect(
            cur.value.left - prev.value.right,
            closeTo(8.0, 0.1),
            reason: '${prev.key} -> ${cur.key} 同行折行间距应仍为 8px',
          );
        } else {
          expect(cur.value.center.dy, greaterThan(prev.value.center.dy));
        }
      }
      debugPrint(
        'U2-narrow-640 wrapRects=${[for (final r in sortedRects) '(${r.left.toStringAsFixed(1)},${r.top.toStringAsFixed(1)},w=${r.width.toStringAsFixed(1)})'].join(' ')}',
      );
    } finally {
      await tester.pumpWidget(const SizedBox.shrink());
      await tester.pump();
    }
  });
}
