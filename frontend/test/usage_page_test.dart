import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/usage_page.dart';
import 'package:msr_admin/theme.dart';
import 'package:msr_admin/ui/trend_chart.dart';

import 'test_support.dart';

Map<String, dynamic> _summary({
  int totalTokens = 1600,
  int requests = 20,
  double? successRate = .95,
  int inputTokens = 1000,
  int outputTokens = 500,
  int cacheReadTokens = 100,
  double? cacheHitRate = .25,
  double? avgTtfbMs = 123.5,
  double? retryRate = .1,
}) => {
  'total_tokens': totalTokens,
  'requests': requests,
  'success_rate': successRate,
  'input_tokens': inputTokens,
  'output_tokens': outputTokens,
  'cache_read_tokens': cacheReadTokens,
  'cache_hit_rate': cacheHitRate,
  'avg_ttfb_ms': avgTtfbMs,
  'retry_rate': retryRate,
};

Map<String, dynamic> _point(
  String time, {
  int requests = 1,
  int input = 10,
  int output = 20,
  int cache = 30,
  int errors = 0,
}) => {
  't': time,
  'requests': requests,
  'input_tokens': input,
  'output_tokens': output,
  'cache_read_tokens': cache,
  'errors': errors,
};

Map<String, dynamic> _row(
  String id,
  String name,
  int outputTokens, {
  int requests = 4,
  double? successRate = .75,
  int inputTokens = 40,
  int cacheReadTokens = 5,
  double? avgDurationMs = 80,
}) => {
  'id': id,
  'name': name,
  'requests': requests,
  'success_rate': successRate,
  'input_tokens': inputTokens,
  'output_tokens': outputTokens,
  'cache_read_tokens': cacheReadTokens,
  'avg_duration_ms': avgDurationMs,
};

Map<String, dynamic> _runtime({bool cooling = true}) => {
  'upstream_id': 'u1',
  'upstream_name': 'Health upstream',
  'policy_ids': ['p1'],
  'policy_names': ['Primary'],
  'enabled': true,
  'has_record': true,
  'cooling': cooling,
  if (cooling) 'cooling_until': '2026-11-28T12:30:00Z',
  'consecutive_failures': cooling ? 5 : 0,
  'usage': {
    'input_tokens': 111,
    'output_tokens': 222,
    'cache_read_tokens': 33,
    'request_count': 7,
  },
  'updated_at': '2026-11-28T12:00:00Z',
};

Future<String> _testTimezone() async => 'Asia/Shanghai';

void main() {
  testWidgets('摘要完整展示九项指标，自动小时趋势保留空桶', (tester) async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      final body = switch (request.url.path) {
        '/admin/downstreams' => {'downstreams': <dynamic>[]},
        '/admin/policies' => {'policies': <dynamic>[]},
        '/admin/upstreams' => {'upstreams': <dynamic>[]},
        '/admin/usage/summary' => _summary(),
        '/admin/usage/trend' => {
          'bucket': 'hour',
          'points': [
            _point('2026-11-28T08:00:00Z'),
            _point(
              '2026-11-28T09:00:00Z',
              requests: 0,
              input: 0,
              output: 0,
              cache: 0,
            ),
            _point('2026-11-28T10:00:00Z'),
          ],
        },
        '/admin/usage/breakdown' => {'by': 'downstream', 'rows': <dynamic>[]},
        _ => <String, dynamic>{},
      };
      return http.Response(jsonEncode(body), 200);
    });
    await pumpPage(
      tester,
      UsagePage(
        client: client,
        timezoneLoader: _testTimezone,
        onOpenSettings: () {},
        onOpenLogs: (_) {},
      ),
    );

    const expected = {
      'total-tokens': '1600',
      'requests': '20',
      'success-rate': '95.0%',
      'input-tokens': '1000',
      'output-tokens': '500',
      'cache-read-tokens': '100',
      'cache-hit-rate': '25.0%',
      'avg-ttfb': '123.5 ms',
      'retry-rate': '10.0%',
    };
    for (final entry in expected.entries) {
      expect(
        tester.widget<Text>(find.byKey(Key('usage-summary-${entry.key}'))).data,
        entry.value,
      );
    }
    final chart = tester.widget<TrendChart>(find.byType(TrendChart));
    expect(chart.bucket, 'hour');
    expect(chart.points, hasLength(3));
    expect(chart.points[1].requests, 0);
    expect(chart.points[1].totalTokens, 0);
    final trendRequest = requests.singleWhere(
      (request) => request.url.path == '/admin/usage/trend',
    );
    expect(trendRequest.url.queryParameters['bucket'], 'auto');
    expect(trendRequest.url.queryParameters['range'], '7d');
    expect(trendRequest.url.queryParameters['tz'], 'Asia/Shanghai');
  });

  testWidgets('聚合比率和平均首字节为空时显示破折号', (tester) async {
    final client = fakeClient((request) async {
      final body = switch (request.url.path) {
        '/admin/downstreams' => {'downstreams': <dynamic>[]},
        '/admin/policies' => {'policies': <dynamic>[]},
        '/admin/upstreams' => {'upstreams': <dynamic>[]},
        '/admin/usage/summary' => _summary(
          successRate: null,
          cacheHitRate: null,
          avgTtfbMs: null,
          retryRate: null,
        ),
        '/admin/usage/trend' => {'bucket': 'day', 'points': <dynamic>[]},
        '/admin/usage/breakdown' => {'by': 'downstream', 'rows': <dynamic>[]},
        _ => <String, dynamic>{},
      };
      return http.Response(jsonEncode(body), 200);
    });
    await pumpPage(
      tester,
      UsagePage(
        client: client,
        timezoneLoader: _testTimezone,
        onOpenSettings: () {},
        onOpenLogs: (_) {},
      ),
    );

    for (final metric in [
      'success-rate',
      'cache-hit-rate',
      'avg-ttfb',
      'retry-rate',
    ]) {
      expect(
        tester.widget<Text>(find.byKey(Key('usage-summary-$metric'))).data,
        '—',
      );
    }
  });

  testWidgets('三类统计均按输出 tokens 降序并携带行筛选查看日志', (tester) async {
    final opened = <LogFilter>[];
    final dimensions = <String>[];
    final client = fakeClient((request) async {
      if (request.url.path == '/admin/usage/breakdown') {
        final by = request.url.queryParameters['by']!;
        dimensions.add(by);
        return http.Response(
          jsonEncode({
            'by': by,
            'rows': [
              _row('$by-low', '$by low', 20),
              _row('$by-high', '$by high', 200),
            ],
          }),
          200,
        );
      }
      final body = switch (request.url.path) {
        '/admin/downstreams' => {'downstreams': <dynamic>[]},
        '/admin/policies' => {'policies': <dynamic>[]},
        '/admin/upstreams' => {'upstreams': <dynamic>[]},
        '/admin/usage/summary' => _summary(),
        '/admin/usage/trend' => {'bucket': 'hour', 'points': <dynamic>[]},
        _ => <String, dynamic>{},
      };
      return http.Response(jsonEncode(body), 200);
    });
    await pumpPage(
      tester,
      UsagePage(
        client: client,
        timezoneLoader: _testTimezone,
        onOpenSettings: () {},
        onOpenLogs: opened.add,
      ),
    );

    for (final item in [
      ('downstream', '下游统计'),
      ('upstream', '上游统计'),
      ('policy', '分组统计'),
    ]) {
      if (item.$1 != 'downstream') {
        await tester.tap(find.text(item.$2));
        await tester.pumpAndSettle();
      }
      final high = find.byKey(Key('usage-output-${item.$1}-${item.$1}-high'));
      final low = find.byKey(Key('usage-output-${item.$1}-${item.$1}-low'));
      expect(high, findsOneWidget);
      expect(low, findsOneWidget);
      expect(tester.getTopLeft(high).dy, lessThan(tester.getTopLeft(low).dy));
      await tester.tap(
        find.byKey(Key('usage-view-logs-${item.$1}-${item.$1}-high')),
      );
      expect(opened, hasLength(dimensions.length));
      expect(opened.last.range, '7d');
      expect(switch (item.$1) {
        'downstream' => opened.last.downstreamId,
        'upstream' => opened.last.upstreamId,
        _ => opened.last.policyId,
      }, '${item.$1}-high');
    }
    expect(dimensions, ['downstream', 'upstream', 'policy']);
  });

  testWidgets('共享筛选触发重查，自动刷新仅在激活时计时', (tester) async {
    final summaries = <Uri>[];
    final client = fakeClient((request) async {
      if (request.url.path == '/admin/usage/summary') {
        summaries.add(request.url);
      }
      final body = switch (request.url.path) {
        '/admin/downstreams' => {'downstreams': <dynamic>[]},
        '/admin/policies' => {'policies': <dynamic>[]},
        '/admin/upstreams' => {'upstreams': <dynamic>[]},
        '/admin/usage/summary' => _summary(),
        '/admin/usage/trend' => {'bucket': 'hour', 'points': <dynamic>[]},
        '/admin/usage/breakdown' => {'by': 'downstream', 'rows': <dynamic>[]},
        _ => <String, dynamic>{},
      };
      return http.Response(jsonEncode(body), 200);
    });
    Widget app({bool active = true}) => MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: UsagePage(
          client: client,
          timezoneLoader: _testTimezone,
          onOpenSettings: () {},
          onOpenLogs: (_) {},
          active: active,
        ),
      ),
    );
    tester.view.physicalSize = const Size(1500, 1000);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(app());
    await tester.pumpAndSettle();
    expect(summaries, hasLength(1));

    await tester.tap(find.byKey(const Key('log-filter-source')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('对话').last);
    await tester.pumpAndSettle();
    expect(summaries, hasLength(2));
    expect(summaries.last.queryParameters['source'], 'chat');

    await tester.tap(find.byKey(const Key('auto-refresh-interval')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('5 秒').last);
    await tester.pumpAndSettle();
    await tester.pump(const Duration(seconds: 5));
    await tester.pumpAndSettle();
    expect(summaries, hasLength(3));

    await tester.pumpWidget(app(active: false));
    await tester.pumpAndSettle();
    final inactiveCount = summaries.length;
    await tester.pump(const Duration(seconds: 10));
    await tester.pumpAndSettle();
    expect(summaries, hasLength(inactiveCount));
  });

  testWidgets('上游健康显示当前冷却参数，确认重置后累计用量仍在', (tester) async {
    final requests = <http.Request>[];
    var reset = false;
    final client = fakeClient((request) async {
      requests.add(request);
      if (request.method == 'DELETE' &&
          request.url.path == '/admin/runtime/u1') {
        reset = true;
        return http.Response('', 204);
      }
      final body = switch (request.url.path) {
        '/admin/downstreams' => {'downstreams': <dynamic>[]},
        '/admin/policies' => {'policies': <dynamic>[]},
        '/admin/upstreams' => {'upstreams': <dynamic>[]},
        '/admin/usage/summary' => _summary(
          totalTokens: 0,
          requests: 0,
          inputTokens: 0,
          outputTokens: 0,
          cacheReadTokens: 0,
        ),
        '/admin/usage/trend' => {'bucket': 'hour', 'points': <dynamic>[]},
        '/admin/usage/breakdown' => {'by': 'downstream', 'rows': <dynamic>[]},
        '/admin/runtime' => {
          'runtime': [_runtime(cooling: !reset)],
        },
        '/admin/settings' => {
          'settings': {
            'cooldown_threshold': 5,
            'cooldown_duration_seconds': 120,
          },
          'env': <dynamic>[],
          'derived': <String, dynamic>{},
        },
        _ => <String, dynamic>{},
      };
      return http.Response(jsonEncode(body), 200);
    });
    await pumpPage(
      tester,
      UsagePage(
        client: client,
        timezoneLoader: _testTimezone,
        onOpenSettings: () {},
        onOpenLogs: (_) {},
      ),
    );
    await tester.tap(find.text('上游健康'));
    await tester.pumpAndSettle();

    expect(find.text('冷却阈值：5 次连续失败'), findsOneWidget);
    expect(find.text('冷却时长：120 秒'), findsOneWidget);
    expect(find.text('222'), findsOneWidget);
    await tester.ensureVisible(find.text('重置'));
    await tester.tap(find.text('重置'));
    await tester.pumpAndSettle();
    expect(find.textContaining('累计 tokens 与请求数会保留'), findsOneWidget);
    await tester.tap(find.text('重置健康状态'));
    await tester.pumpAndSettle();

    expect(
      requests.where(
        (request) =>
            request.method == 'DELETE' &&
            request.url.path == '/admin/runtime/u1',
      ),
      hasLength(1),
    );
    expect(find.text('正常'), findsOneWidget);
    expect(find.text('222'), findsOneWidget);
    expect(find.text('7'), findsWidgets);
  });
}
