import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter/rendering.dart' show RenderFlex, RenderPadding;
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/api_client.dart';
import 'package:msr_admin/pages/logs_page.dart';
import 'package:msr_admin/theme.dart';
import 'package:msr_admin/ui/confirm_dialog.dart';
import 'package:msr_admin/ui/feedback.dart';
import 'package:msr_admin/ui/page_header.dart';
import 'package:msr_admin/ui/segmented_tabs.dart';
import 'package:msr_admin/ui/styled_dropdown.dart';

import 'test_support.dart';

Map<String, dynamic> _svcEntry(
  int seq, {
  String level = 'info',
  String source = 'proxy',
  String message = '',
  String? timeIso,
  Map<String, dynamic>? attrs,
}) => {
  'seq': seq,
  'time': timeIso,
  'level': level,
  'source': source,
  'message': message.isEmpty ? 'msg-$seq' : message,
  'attrs': ?attrs,
};

Map<String, dynamic> _batch(
  List<Map<String, dynamic>> entries, {
  int next = 0,
  bool reset = false,
}) => {'entries': entries, 'next': next, 'reset': reset};

http.Response _json(Object body, [int status = 200]) => http.Response(
  jsonEncode(body),
  status,
  headers: const {'content-type': 'application/json; charset=utf-8'},
);

ApiClient _client(
  Future<http.Response> Function(http.Request request) onServiceLogs, {
  List<http.Request>? requests,
  List<String> upstreamNames = const ['up-a'],
  List<String> downstreamNames = const ['public-model'],
  bool failUpstreams = false,
}) {
  return fakeClient((request) async {
    requests?.add(request);
    switch (request.url.path) {
      case '/admin/logs/service':
        return onServiceLogs(request);
      case '/admin/upstreams':
        if (failUpstreams) {
          return _json({
            'error': {'code': 'internal', 'message': 'upstreams down'},
          }, 500);
        }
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
}

Future<void> pumpLogs(WidgetTester tester, Widget child) async {
  tester.view.physicalSize = const Size(1500, 1000);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(
    MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: child),
    ),
  );
  await tester.pump();
  await tester.pump(const Duration(milliseconds: 50));
}

Future<void> unmountLogs(WidgetTester tester) async {
  await tester.pumpWidget(const SizedBox.shrink());
  await tester.pump();
}

Future<void> pumpFrames(WidgetTester tester, [int frames = 4]) async {
  for (var i = 0; i < frames; i++) {
    await tester.pump(const Duration(milliseconds: 16));
  }
}

Future<void> pumpRoute(WidgetTester tester) async {
  await tester.pump();
  await tester.pump(const Duration(milliseconds: 350));
  await tester.pump(const Duration(milliseconds: 50));
}

Future<void> pumpSeconds(WidgetTester tester, int ms) async {
  await tester.pump(Duration(milliseconds: ms));
  await tester.pump();
  await tester.pump(const Duration(milliseconds: 16));
}

StyledDropdown dropdownOf(WidgetTester tester, String key) =>
    tester.widget<StyledDropdown>(find.byKey(Key(key)));

Future<void> selectOption(WidgetTester tester, String key, String value) async {
  dropdownOf(tester, key).onChanged(value);
  await pumpFrames(tester, 2);
}

List<String> visibleMessages(WidgetTester tester) => [
  for (final w in tester.widgetList<SelectableText>(
    find.byType(SelectableText),
  ))
    if (w.style?.fontSize == 12.5 && w.data != null) w.data!,
];

PageHeader pageHeader(WidgetTester tester) =>
    tester.widget<PageHeader>(find.byType(PageHeader));

void expectFollowIcon(WidgetTester tester, IconData icon) {
  expect(
    find.descendant(
      of: find.byKey(const Key('logs-follow-button')),
      matching: find.byIcon(icon),
    ),
    findsOneWidget,
  );
}

void main() {
  testWidgets(
    '页头为单流 6 项 trailing（expandedTrailing 间距 8）且无 Tab/DataTable/PG 搜索或清空按钮',
    (tester) async {
      final client = _client(
        (_) async => _json(
          _batch([
            _svcEntry(1, message: 'hello-1'),
            _svcEntry(2, level: 'warn', source: 'http', message: 'hello-2'),
            _svcEntry(3, level: 'error', source: 'policy', message: 'hello-3'),
          ], next: 3),
        ),
      );
      await pumpLogs(tester, LogsPage(client: client, active: false));
      try {
        final header = pageHeader(tester);
        expect(header.title, '日志');
        expect(header.count, 3);
        expect(header.expandedTrailing, isTrue);
        expect(header.trailingSpacing, 8.0);
        expect(header.trailingRunSpacing, 8.0);
        expect(header.subtitle, isNull);
        expect(header.crumb, isNull);
        expect(find.text('日志'), findsOneWidget);
        expect(find.text('3 个'), findsOneWidget);

        expect(header.trailing, hasLength(6));
        for (final entry in const [
          (0, 'logs-source-filter', '全部来源'),
          (1, 'logs-upstream-filter', '全部上游'),
          (2, 'logs-model-filter', '全部模型'),
          (3, 'logs-level-filter', '全部级别'),
        ]) {
          final dd = header.trailing[entry.$1] as StyledDropdown;
          expect(dd.key, ValueKey(entry.$2));
          expect(dd.value, 'all');
          expect(dd.labelOf!(dd.value!), entry.$3);
          expect(find.text(entry.$3), findsOneWidget);
          expect(dd.fitContent, isTrue);
          expect(dd.maxFitWidth, 124.0);
          expect(dd.showValue, isTrue);
          expect(dd.toolbar, isFalse);
        }
        expect(header.trailing[4], isA<Tooltip>());
        expect(header.trailing[5], isA<OutlinedButton>());
        expect(find.byKey(const Key('logs-follow-button')), findsOneWidget);
        expect(find.text('跟随'), findsOneWidget);
        expect(find.byKey(const Key('logs-clear-button')), findsOneWidget);
        expect(find.text('清空'), findsOneWidget);

        expect(find.byType(StyledDropdown), findsNWidgets(4));
        expect(find.byType(SegmentedTabs), findsNothing);
        expect(find.byType(DataTable), findsNothing);
        expect(find.text('服务日志'), findsNothing);
        expect(find.text('请求日志'), findsNothing);
        expect(find.byKey(const Key('request-id-search')), findsNothing);
        expect(find.byKey(const Key('clear-request-logs')), findsNothing);
        expect(find.byKey(const Key('auto-refresh-interval')), findsNothing);
        expect(find.text('上游异常'), findsNothing);
        expect(tester.takeException(), isNull);
      } finally {
        await unmountLogs(tester);
      }
    },
  );

  testWidgets('四个下拉精确选项与 labelOf（source 7 种子、level 严格 4 项无 debug）', (
    tester,
  ) async {
    final client = _client(
      (_) async => _json(_batch(const [], next: 0)),
      upstreamNames: const ['up-1', 'up-2'],
      downstreamNames: const ['m-1', 'm-2'],
    );
    await pumpLogs(tester, LogsPage(client: client, active: false));
    try {
      final source = dropdownOf(tester, 'logs-source-filter');
      expect(source.options, const [
        'all',
        'proxy',
        'resolve',
        'policy',
        'chat',
        'http',
        'server',
        'misc',
      ]);
      expect(source.labelOf!('all'), '全部来源');
      expect(source.labelOf!('proxy'), 'proxy');

      expect(dropdownOf(tester, 'logs-upstream-filter').options, const [
        'all',
        'up-1',
        'up-2',
      ]);
      expect(dropdownOf(tester, 'logs-model-filter').options, const [
        'all',
        'm-1',
        'm-2',
      ]);

      final level = dropdownOf(tester, 'logs-level-filter');
      expect(level.options, const ['all', 'info', 'warn', 'error']);
      expect(level.labelOf!('all'), '全部级别');
      expect(level.labelOf!('info'), 'info');
      expect(level.labelOf!('warn'), 'warn');
      expect(level.labelOf!('error'), 'error');
      expect(level.options, isNot(contains('debug')));
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('四列列头、HH:mm:ss 本地时间、null 时间与多行完整内容', (tester) async {
    final localTime = DateTime(2026, 12, 26, 9, 5, 7);
    final multiline = '→ POST /v1/messages model=m1\nline2: 中文与\n\n尾行';
    final client = _client(
      (_) async => _json(
        _batch([
          _svcEntry(
            1,
            timeIso: localTime.toIso8601String(),
            message: multiline,
          ),
          _svcEntry(2, source: 'server', message: 'no time row'),
        ], next: 2),
      ),
    );
    await pumpLogs(tester, LogsPage(client: client, active: false));
    try {
      for (final h in ['时间', '级别', '来源', '内容']) {
        expect(find.text(h), findsOneWidget);
      }
      expect(find.text('09:05:07'), findsOneWidget);
      expect(find.text('--:--:--'), findsOneWidget);
      final st = tester.widget<SelectableText>(
        find.widgetWithText(SelectableText, multiline),
      );
      expect(st.data, multiline);
      expect(st.maxLines, isNull);
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('级别胶囊颜色全部取 context.tokens 且不出现 Upstream 绿', (tester) async {
    final client = _client(
      (_) async => _json(
        _batch([
          _svcEntry(1, level: 'info', message: 'info row'),
          _svcEntry(2, level: 'warn', message: 'warn row'),
          _svcEntry(3, level: 'error', message: 'error row'),
        ], next: 3),
      ),
    );
    await pumpLogs(tester, LogsPage(client: client, active: false));
    try {
      final ctx = tester.element(find.byKey(const Key('service-log-list')));
      final t = ctx.tokens;
      expect(t.primary, const Color(0xFF4F5AFB));
      expect(tester.widget<Text>(find.text('info').first).style?.color, t.dim);
      expect(tester.widget<Text>(find.text('warn').first).style?.color, t.warn);
      expect(
        tester.widget<Text>(find.text('error').first).style?.color,
        t.danger,
      );
      for (final w in tester.widgetList<Text>(find.byType(Text))) {
        final c = w.style?.color;
        expect(c, isNot(const Color(0xFF16A34A)));
        expect(c, isNot(const Color(0xFF15803D)));
      }
      final followBtn = tester.widget<OutlinedButton>(
        find.byKey(const Key('logs-follow-button')),
      );
      expect(followBtn.style?.foregroundColor?.resolve({}), t.primaryInk);
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('缓冲空与筛选后空两种空态文案精确区分且 count 为 0 个', (tester) async {
    final client = _client((_) async => _json(_batch(const [], next: 0)));
    await pumpLogs(tester, LogsPage(client: client, active: false));
    try {
      expect(find.text('暂无日志条目，服务产生事件后会自动出现'), findsOneWidget);
      expect(find.text('当前筛选条件下暂无日志'), findsNothing);
      expect(find.text('0 个'), findsOneWidget);
      expect(pageHeader(tester).count, 0);
    } finally {
      await unmountLogs(tester);
    }

    final client2 = _client(
      (_) async => _json(
        _batch([_svcEntry(1, source: 'proxy', message: 'only proxy')], next: 1),
      ),
    );
    await pumpLogs(tester, LogsPage(client: client2, active: false));
    try {
      await selectOption(tester, 'logs-source-filter', 'resolve');
      expect(find.text('当前筛选条件下暂无日志'), findsOneWidget);
      expect(find.text('暂无日志条目，服务产生事件后会自动出现'), findsNothing);
      expect(find.text('0 个'), findsOneWidget);
      expect(pageHeader(tester).count, 0);
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('首载失败 ErrorPanel：普通 500 无打开设置、重试恢复并重启轮询', (tester) async {
    var fail = true;
    final serviceReqs = <http.Request>[];
    final client = _client((req) async {
      serviceReqs.add(req);
      if (fail) {
        return _json({
          'error': {'code': 'internal', 'message': 'db down'},
        }, 500);
      }
      return _json(_batch([_svcEntry(7, message: 'after retry ok')], next: 42));
    });
    await pumpLogs(tester, LogsPage(client: client));
    try {
      expect(find.text('请求失败'), findsOneWidget);
      expect(find.textContaining('db down'), findsOneWidget);
      expect(find.widgetWithText(FilledButton, '重试'), findsOneWidget);
      expect(find.widgetWithText(OutlinedButton, '打开设置'), findsNothing);

      await tester.pump(const Duration(seconds: 5));
      expect(serviceReqs, hasLength(1));

      fail = false;
      await tester.tap(find.widgetWithText(FilledButton, '重试'));
      await pumpFrames(tester, 3);
      expect(find.text('请求失败'), findsNothing);
      expect(visibleMessages(tester), ['after retry ok']);
      expect(serviceReqs, hasLength(2));

      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 3);
      expect(serviceReqs, hasLength(3));
      expect(serviceReqs.last.url.queryParameters['since'], '42');
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('首载 401 与连接不可达显示打开设置并触发 onOpenSettings', (tester) async {
    var mode = '401';
    final client = _client((req) async {
      if (mode == '401') {
        return _json({
          'error': {'code': 'unauthorized', 'message': 'bad key'},
        }, 401);
      }
      throw StateError('socket closed');
    });
    var openSettings = 0;
    await pumpLogs(
      tester,
      LogsPage(
        client: client,
        active: false,
        onOpenSettings: () => openSettings++,
      ),
    );
    try {
      expect(find.text('请求失败'), findsOneWidget);
      expect(find.widgetWithText(OutlinedButton, '打开设置'), findsOneWidget);
      await tester.tap(find.widgetWithText(OutlinedButton, '打开设置'));
      await pumpFrames(tester, 1);
      expect(openSettings, 1);

      mode = 'unreachable';
      // 通过重试触发第二次加载：401 后 _loading=false、_error!=null，点重试重新请求
      await tester.tap(find.widgetWithText(FilledButton, '重试'));
      await pumpFrames(tester, 3);
      expect(find.text('请求失败'), findsOneWidget);
      expect(find.widgetWithText(OutlinedButton, '打开设置'), findsOneWidget);
      await tester.tap(find.widgetWithText(OutlinedButton, '打开设置'));
      await pumpFrames(tester, 1);
      expect(openSettings, 2);
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('onOpenSettings 为空时即使 401 也不显示打开设置按钮', (tester) async {
    final client = _client(
      (_) async => _json({
        'error': {'code': 'unauthorized', 'message': 'bad key'},
      }, 401),
    );
    await pumpLogs(tester, LogsPage(client: client, active: false));
    try {
      expect(find.text('请求失败'), findsOneWidget);
      expect(find.widgetWithText(OutlinedButton, '打开设置'), findsNothing);
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('带空格与引号的 model/upstream 提取、- 排除、已知基底并集与 options 正确', (
    tester,
  ) async {
    final client = _client(
      (_) async => _json(
        _batch([
          _svcEntry(
            1,
            message:
                '→ POST /v1/messages model=model-alpha upstream="Kimi 官方 01" native=n1 protocol=anthropic policy=p attempt=1 request_id=r1 body={}',
          ),
          _svcEntry(
            2,
            level: 'warn',
            message:
                '← 200 model="Kimi 官方 01" upstream="Kimi \\"Pro\\" 02" native=n2 attempt=1 duration_ms=12 ttfb_ms=3 request_id=r2 (10 bytes) body={}',
          ),
          _svcEntry(
            3,
            source: 'http',
            message: 'GET /admin/upstreams → 200 (2ms)',
          ),
          _svcEntry(
            4,
            level: 'error',
            source: 'resolve',
            message:
                'resolve failed model=ghost-model upstream=- error=not_found',
          ),
          _svcEntry(
            5,
            source: 'policy',
            message:
                'model="model-alpha" upstream=up-bare mode=order protocol=openai_chat',
          ),
          _svcEntry(
            6,
            source: 'brand-new-source',
            message: 'model=- upstream=- custom event',
          ),
        ], next: 6),
      ),
      upstreamNames: const ['上游甲', 'Kimi 官方 01', 'up-bare'],
      downstreamNames: const ['model-alpha', 'Kimi 官方 01'],
    );
    await pumpLogs(tester, LogsPage(client: client, active: false));
    try {
      final upOptions = dropdownOf(tester, 'logs-upstream-filter').options;
      expect(upOptions.first, 'all');
      expect(upOptions.sublist(1, 4), const ['上游甲', 'Kimi 官方 01', 'up-bare']);
      expect(upOptions, contains('Kimi "Pro" 02'));
      expect(upOptions, isNot(contains('-')));

      final modelOptions = dropdownOf(tester, 'logs-model-filter').options;
      expect(modelOptions.first, 'all');
      expect(modelOptions.sublist(1, 3), const ['model-alpha', 'Kimi 官方 01']);
      expect(modelOptions, contains('ghost-model'));
      expect(modelOptions, isNot(contains('-')));

      final srcOptions = dropdownOf(tester, 'logs-source-filter').options;
      expect(srcOptions.last, 'brand-new-source');
      expect(srcOptions, hasLength(9));
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('四下拉独立与 AND 交集过滤及 overlay 实点交互', (tester) async {
    final allMessages = [
      '→ POST /v1/messages model=model-alpha upstream="Kimi 官方 01" native=n1',
      '← 200 model="Kimi 官方 01" upstream="Kimi \\"Pro\\" 02" native=n2',
      'GET /admin/upstreams → 200 (2ms)',
      'resolve failed model=ghost-model upstream=- error=not_found',
      'model="model-alpha" upstream=up-bare mode=order',
    ];
    final client = _client(
      (_) async => _json(
        _batch([
          _svcEntry(1, message: allMessages[0]),
          _svcEntry(2, level: 'warn', message: allMessages[1]),
          _svcEntry(3, source: 'http', message: allMessages[2]),
          _svcEntry(
            4,
            level: 'error',
            source: 'resolve',
            message: allMessages[3],
          ),
          _svcEntry(5, source: 'policy', message: allMessages[4]),
        ], next: 5),
      ),
      upstreamNames: const ['Kimi 官方 01', 'up-bare'],
      downstreamNames: const ['model-alpha', 'Kimi 官方 01'],
    );
    await pumpLogs(tester, LogsPage(client: client, active: false));
    try {
      // 上游 = Kimi 官方 01 -> 仅 seq 1
      await selectOption(tester, 'logs-upstream-filter', 'Kimi 官方 01');
      expect(visibleMessages(tester), [allMessages[0]]);
      expect(pageHeader(tester).count, 1);

      // 再叠加 model = Kimi 官方 01 -> AND 交集为 0
      await selectOption(tester, 'logs-model-filter', 'Kimi 官方 01');
      expect(visibleMessages(tester), isEmpty);
      expect(find.text('当前筛选条件下暂无日志'), findsOneWidget);

      // model 改回 all，upstream Kimi 官方 01 下选 source=http（无 upstream）-> 隐藏 http 行
      await selectOption(tester, 'logs-model-filter', 'all');
      await selectOption(tester, 'logs-source-filter', 'http');
      expect(find.text('当前筛选条件下暂无日志'), findsOneWidget);

      // source=http + upstream=all -> 只显示无 model 的 http 行
      await selectOption(tester, 'logs-upstream-filter', 'all');
      expect(visibleMessages(tester), [allMessages[2]]);

      // 再选 model=model-alpha -> http 行无 model 被隐藏
      await selectOption(tester, 'logs-model-filter', 'model-alpha');
      expect(find.text('当前筛选条件下暂无日志'), findsOneWidget);

      // 通过真实 overlay 点击把 level 选为 warn（当前仍被 model/source 过滤为 0）
      await selectOption(tester, 'logs-model-filter', 'all');
      await selectOption(tester, 'logs-source-filter', 'all');
      await tester.tap(find.byKey(const Key('logs-level-filter')));
      await pumpFrames(tester, 4);
      expect(find.text('warn'), findsWidgets);
      await tester.tap(find.text('warn').last);
      await pumpFrames(tester, 4);
      expect(dropdownOf(tester, 'logs-level-filter').value, 'warn');
      expect(visibleMessages(tester), [allMessages[1]]);

      // 精确相等而非子串：选上游 up-bare 只命中 seq 5（也含 model-alpha AND 验证）
      await selectOption(tester, 'logs-level-filter', 'all');
      await selectOption(tester, 'logs-upstream-filter', 'up-bare');
      await selectOption(tester, 'logs-model-filter', 'model-alpha');
      expect(visibleMessages(tester), [allMessages[4]]);

      // 全部归位后完整恢复 5 条，证明未清空 _entries
      await selectOption(tester, 'logs-upstream-filter', 'all');
      await selectOption(tester, 'logs-model-filter', 'all');
      expect(visibleMessages(tester), hasLength(5));
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('切换下拉纯客户端过滤：不发请求、不改 since 游标、不请求 level/source query', (
    tester,
  ) async {
    final requests = <http.Request>[];
    final client = _client(
      (_) async => _json(
        _batch([
          _svcEntry(1, source: 'proxy', message: 'model=m1 upstream=u1 line1'),
          _svcEntry(2, level: 'warn', source: 'http', message: 'http line2'),
        ], next: 77),
      ),
      requests: requests,
      upstreamNames: const ['u1'],
      downstreamNames: const ['m1'],
    );
    await pumpLogs(tester, LogsPage(client: client));
    try {
      int serviceGetCount() => requests
          .where(
            (r) => r.url.path == '/admin/logs/service' && r.method == 'GET',
          )
          .length;
      expect(serviceGetCount(), 1);

      await selectOption(tester, 'logs-source-filter', 'http');
      expect(visibleMessages(tester), ['http line2']);
      await selectOption(tester, 'logs-level-filter', 'warn');
      expect(visibleMessages(tester), ['http line2']);
      await selectOption(tester, 'logs-model-filter', 'all');
      await selectOption(tester, 'logs-upstream-filter', 'all');
      expect(serviceGetCount(), 1);

      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 3);
      expect(serviceGetCount(), 2);
      final lastGet = requests.lastWhere(
        (r) => r.url.path == '/admin/logs/service' && r.method == 'GET',
      );
      expect(lastGet.url.queryParameters['since'], '77');
      for (final r in requests.where(
        (r) => r.url.path == '/admin/logs/service',
      )) {
        expect(r.url.queryParameters.containsKey('level'), isFalse);
        expect(r.url.queryParameters.containsKey('source'), isFalse);
      }
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('listUpstreams 失败不影响 listDownstreams 选项基底且失败时保留旧值', (
    tester,
  ) async {
    var failUp = true;
    final client = fakeClient((request) async {
      switch (request.url.path) {
        case '/admin/logs/service':
          return _json(
            _batch([
              _svcEntry(1, message: 'model=m-known upstream=log-up body=1'),
            ], next: 1),
          );
        case '/admin/upstreams':
          if (failUp) {
            return _json({
              'error': {'code': 'internal', 'message': 'up list fail'},
            }, 500);
          }
          return _json({
            'upstreams': [upstreamJson(id: 'u9', name: 'up-recovered')],
          });
        case '/admin/downstreams':
          return _json({
            'downstreams': [downstreamJson(id: 'd9', name: 'm-known')],
          });
        default:
          return _json({});
      }
    });
    await pumpLogs(tester, LogsPage(client: client, active: false));
    try {
      expect(find.text('请求失败'), findsNothing);
      expect(dropdownOf(tester, 'logs-model-filter').options, const [
        'all',
        'm-known',
      ]);
      expect(dropdownOf(tester, 'logs-upstream-filter').options, const [
        'all',
        'log-up',
      ]);

      // 改为成功并 false->true 激活 -> _loadFilterChoices 重拉补齐
      failUp = false;
      await tester.pumpWidget(
        MaterialApp(
          theme: buildAppTheme(),
          home: Scaffold(body: LogsPage(client: client, active: true)),
        ),
      );
      await pumpFrames(tester, 4);
      expect(dropdownOf(tester, 'logs-upstream-filter').options, const [
        'all',
        'up-recovered',
        'log-up',
      ]);
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('1.5s 增量轮询、seq 合并去重升序与 reset=true 整体替换', (tester) async {
    var pollStep = 0;
    final sinceSeen = <String?>[];
    final client = _client((req) async {
      final since = req.url.queryParameters['since'];
      sinceSeen.add(since);
      if (since == '0') {
        return _json(
          _batch([
            _svcEntry(1, message: 'msg-s1'),
            _svcEntry(2, message: 'msg-s2-v1', source: 'proxy'),
          ], next: 10),
        );
      }
      pollStep++;
      if (pollStep == 1) {
        return _json(
          _batch([
            _svcEntry(2, message: 'msg-s2-v2', source: 'proxy'),
            _svcEntry(3, message: 'msg-s3', source: 'chat'),
          ], next: 12),
        );
      }
      return _json(
        _batch(
          [_svcEntry(20, message: 'after-reset-20', source: 'server')],
          next: 20,
          reset: true,
        ),
      );
    });
    await pumpLogs(tester, LogsPage(client: client));
    try {
      expect(visibleMessages(tester), ['msg-s1', 'msg-s2-v1']);

      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 3);
      expect(sinceSeen, ['0', '10']);
      // _follow 默认 true 已滚到底部，可见尾部包含更新后的 s2/s3/s4
      expect(visibleMessages(tester), contains('msg-s2-v2'));
      expect(visibleMessages(tester), contains('msg-s3'));
      expect(visibleMessages(tester), isNot(contains('msg-s2-v1')));
      expect(visibleMessages(tester), contains('msg-s1'));
      expect(pageHeader(tester).count, 3);

      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 3);
      expect(sinceSeen, ['0', '10', '12']);
      expect(pageHeader(tester).count, 1);
      expect(visibleMessages(tester), ['after-reset-20']);
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('合并与替换均按 seq 去重并裁剪保留尾部 2000 条', (tester) async {
    var step = 0;
    final client = _client((req) async {
      final since = int.parse(req.url.queryParameters['since'] ?? '0');
      if (since == 0 && step == 0) {
        step = 1;
        final list = <Map<String, dynamic>>[];
        for (var i = 1; i <= 2000; i++) {
          list.add(
            _svcEntry(
              i,
              message: 'row-$i',
              source: i == 1
                  ? 'cap-first-src'
                  : (i == 2000 ? 'cap-last-src' : 'proxy'),
            ),
          );
        }
        return _json(_batch(list, next: 2000));
      }
      return _json(
        _batch([
          _svcEntry(2001, message: 'row-2001', source: 'cap-new-src'),
          _svcEntry(2000, message: 'row-2000-dup', source: 'cap-last-src'),
        ], next: 2001),
      );
    });
    await pumpLogs(tester, LogsPage(client: client));
    try {
      expect(pageHeader(tester).count, 2000);
      final src0 = dropdownOf(tester, 'logs-source-filter').options;
      expect(src0, contains('cap-first-src'));
      expect(src0, contains('cap-last-src'));

      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 4);
      expect(pageHeader(tester).count, 2000);
      final src1 = dropdownOf(tester, 'logs-source-filter').options;
      expect(src1, isNot(contains('cap-first-src')));
      expect(src1, contains('cap-last-src'));
      expect(src1, contains('cap-new-src'));
      expect(visibleMessages(tester).last, 'row-2001');
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('_polling 防重入：慢轮询未完成时后续 tick 不发请求，完成后恢复', (tester) async {
    var call = 0;
    final completers = <Completer<http.Response>>[];
    final client = _client((req) async {
      call++;
      if (call == 1) {
        return _json(_batch([_svcEntry(1, message: 'init')], next: 1));
      }
      final c = Completer<http.Response>();
      completers.add(c);
      return c.future;
    });
    await pumpLogs(tester, LogsPage(client: client));
    try {
      expect(call, 1);
      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 2);
      expect(call, 2);
      expect(completers, hasLength(1));

      // 推进 3 个周期仍未完成 -> 不发新请求
      await tester.pump(const Duration(milliseconds: 4600));
      await pumpFrames(tester, 2);
      expect(call, 2);

      completers.single.complete(
        _json(_batch([_svcEntry(2, message: 'slow-done')], next: 2)),
      );
      await pumpFrames(tester, 3);
      expect(visibleMessages(tester), contains('slow-done'));

      // 下一个周期恢复轮询
      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 2);
      expect(call, 3);
      completers[1].complete(_json(_batch(const [], next: 2)));
      await pumpFrames(tester, 2);
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('轮询失败静默保留列表且不置 ErrorPanel，后续 tick 继续拉取', (tester) async {
    var calls = 0;
    final client = _client((req) async {
      calls++;
      if (calls == 1) {
        return _json(_batch([_svcEntry(1, message: 'keep-me')], next: 1));
      }
      if (calls == 2) {
        return _json({
          'error': {'code': 'internal', 'message': 'temp fail'},
        }, 500);
      }
      return _json(
        _batch([_svcEntry(2, message: 'after-fail-recover')], next: 2),
      );
    });
    await pumpLogs(tester, LogsPage(client: client));
    try {
      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 3);
      expect(find.text('请求失败'), findsNothing);
      expect(find.byType(ErrorPanel), findsNothing);
      expect(visibleMessages(tester), contains('keep-me'));

      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 3);
      expect(calls, 3);
      expect(visibleMessages(tester), contains('keep-me'));
      expect(visibleMessages(tester), contains('after-fail-recover'));
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('active=false 首载一次不建周期 Timer；激活沿不立即重拉只补选项并恢复轮询', (tester) async {
    final serviceReqs = <http.Request>[];
    var upCalls = 0;
    final client = fakeClient((request) async {
      if (request.url.path == '/admin/logs/service') {
        serviceReqs.add(request);
        final since = int.parse(request.url.queryParameters['since'] ?? '0');
        return _json(
          _batch([
            _svcEntry(since + 1, message: 'm-${since + 1}'),
          ], next: since + 10),
        );
      }
      if (request.url.path == '/admin/upstreams') {
        upCalls++;
        return _json({
          'upstreams': [upstreamJson(id: 'u1')],
        });
      }
      if (request.url.path == '/admin/downstreams') {
        return _json({
          'downstreams': [downstreamJson()],
        });
      }
      return _json({});
    });

    Widget host(bool active) => LogsPage(client: client, active: active);

    await pumpLogs(tester, host(false));
    await pumpFrames(tester, 4);
    try {
      expect(serviceReqs, hasLength(1));
      expect(upCalls, 1);
      await tester.pump(const Duration(seconds: 5));
      await pumpFrames(tester, 2);
      expect(serviceReqs, hasLength(1));

      await pumpLogs(tester, host(true));
      await pumpFrames(tester, 4);
      // 激活沿不立即 _reload，只重拉 filter choices
      expect(serviceReqs, hasLength(1));
      expect(upCalls, 2);

      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 3);
      expect(serviceReqs, hasLength(2));
      expect(serviceReqs.last.url.queryParameters['since'], '10');

      await pumpLogs(tester, host(false));
      await tester.pump(const Duration(seconds: 5));
      expect(serviceReqs, hasLength(2));
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('跟随五场景矩阵：初始跟随/上滚暂停/回底恢复/手动关不恢复/再开跳底', (tester) async {
    var pollAdded = 0;
    final client = _client((req) async {
      final since = int.parse(req.url.queryParameters['since'] ?? '0');
      if (since == 0) {
        return _json(
          _batch([
            for (var i = 1; i <= 60; i++)
              _svcEntry(i, message: 'row $i — 固定短消息内容用于撑出滚动区域'),
          ], next: 60),
        );
      }
      pollAdded++;
      return _json(
        _batch([
          _svcEntry(60 + pollAdded, message: 'new-poll-$pollAdded'),
        ], next: 60 + pollAdded),
      );
    });
    await pumpLogs(tester, LogsPage(client: client));
    try {
      final lv = tester.widget<ListView>(
        find.byKey(const Key('service-log-list')),
      );
      final sc = lv.controller!;
      await pumpFrames(tester, 3);

      // 场景 1：初始跟随且在底部
      expectFollowIcon(tester, Icons.vertical_align_bottom_rounded);
      expect(sc.position.maxScrollExtent, greaterThan(300));
      expect(
        (sc.position.pixels - sc.position.maxScrollExtent).abs(),
        lessThan(40.0),
      );

      // 场景 2：用户向上滚动超过 40px -> 自动暂停，新日志不拽回底部
      sc.jumpTo(sc.position.maxScrollExtent - 300);
      await pumpFrames(tester, 2);
      expectFollowIcon(tester, Icons.pause_circle_outline_rounded);
      final pausedPixels = sc.position.pixels;
      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 3);
      expect(pollAdded, 1);
      expect(sc.position.pixels, closeTo(pausedPixels, 0.5));

      // 场景 3：自动暂停后手动滚回距底 <=40px -> 自动恢复跟随
      sc.jumpTo(sc.position.maxScrollExtent - 10);
      await pumpFrames(tester, 2);
      expectFollowIcon(tester, Icons.vertical_align_bottom_rounded);

      // 场景 4：手动点「跟随」关闭 -> 滚回底部也不自动恢复
      await tester.tap(find.byKey(const Key('logs-follow-button')));
      await pumpFrames(tester, 2);
      expectFollowIcon(tester, Icons.pause_circle_outline_rounded);
      sc.jumpTo(sc.position.maxScrollExtent - 150);
      await pumpFrames(tester, 1);
      sc.jumpTo(sc.position.maxScrollExtent);
      await pumpFrames(tester, 2);
      expectFollowIcon(tester, Icons.pause_circle_outline_rounded);

      // 场景 5：手动关闭后上滚再点开「跟随」-> 立即跳回底部
      sc.jumpTo(sc.position.maxScrollExtent - 300);
      await pumpFrames(tester, 2);
      await tester.tap(find.byKey(const Key('logs-follow-button')));
      await pumpFrames(tester, 3);
      expectFollowIcon(tester, Icons.vertical_align_bottom_rounded);
      expect(
        (sc.position.pixels - sc.position.maxScrollExtent).abs(),
        lessThan(40.0),
      );
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('清空取消不发 DELETE 且列表保留', (tester) async {
    final requests = <http.Request>[];
    final client = _client(
      (req) async =>
          _json(_batch([_svcEntry(1, message: 'keep-on-cancel')], next: 5)),
      requests: requests,
    );
    await pumpLogs(tester, LogsPage(client: client, active: false));
    try {
      await tester.tap(find.byKey(const Key('logs-clear-button')));
      await pumpRoute(tester);
      final dialog = tester.widget<ConfirmDialog>(find.byType(ConfirmDialog));
      expect(dialog.severity, ConfirmSeverity.warning);
      expect(dialog.title, '清空日志');
      expect(dialog.message, '将清空服务端缓冲中本次运行的日志，界面上已展示的内容一并消失。');
      expect(dialog.confirmLabel, '清空');
      expect(find.text('清空全部请求日志？'), findsNothing);

      await tester.tap(
        find.descendant(
          of: find.byType(ConfirmDialog),
          matching: find.widgetWithText(OutlinedButton, '取消'),
        ),
      );
      await pumpRoute(tester);
      expect(find.byType(ConfirmDialog), findsNothing);
      expect(requests.where((r) => r.method == 'DELETE'), isEmpty);
      expect(visibleMessages(tester), ['keep-on-cancel']);
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('清空确认成功 DELETE、本地清空 count=0、无 toast、游标归 0 下轮 since=0', (
    tester,
  ) async {
    final requests = <http.Request>[];
    var deleted = false;
    final client = _client((req) async {
      requests.add(req);
      if (req.method == 'DELETE') {
        deleted = true;
        return http.Response('', 204);
      }
      if (deleted || req.url.queryParameters['since'] != '0') {
        return _json(_batch(const [], next: 0));
      }
      return _json(
        _batch([
          _svcEntry(1, message: 'before-clear'),
          _svcEntry(2, message: 'before-clear-2'),
        ], next: 50),
      );
    });
    await pumpLogs(tester, LogsPage(client: client));
    try {
      expect(pageHeader(tester).count, 2);
      await tester.tap(find.byKey(const Key('logs-clear-button')));
      await pumpRoute(tester);
      await tester.tap(
        find.descendant(
          of: find.byType(ConfirmDialog),
          matching: find.widgetWithText(FilledButton, '清空'),
        ),
      );
      await pumpRoute(tester);
      expect(requests.where((r) => r.method == 'DELETE').length, 1);
      expect(
        requests.firstWhere((r) => r.method == 'DELETE').url.path,
        '/admin/logs/service',
      );
      expect(pageHeader(tester).count, 0);
      expect(find.text('暂无日志条目，服务产生事件后会自动出现'), findsOneWidget);
      expect(find.byType(SnackBar), findsNothing);
      expect(find.text('请求日志已清空'), findsNothing);
      expect(find.text('日志已清空'), findsNothing);
      expect(find.textContaining('已清空'), findsNothing);

      // 下一轮轮询游标已归 0
      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 4);
      final gets = requests
          .where(
            (r) => r.method == 'GET' && r.url.path == '/admin/logs/service',
          )
          .toList();
      expect(gets.last.url.queryParameters['since'], '0');
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('清空确认失败保留列表、提示错误并复位 _clearing 可重试', (tester) async {
    var deleteFails = true;
    var deleteCalls = 0;
    final client = _client((req) async {
      if (req.method == 'DELETE') {
        deleteCalls++;
        if (deleteFails) {
          return _json({
            'error': {'code': 'internal', 'message': 'clear failed reason'},
          }, 500);
        }
        return http.Response('', 204);
      }
      return _json(_batch([_svcEntry(1, message: 'still-here')], next: 3));
    });
    await pumpLogs(tester, LogsPage(client: client, active: false));
    try {
      await tester.tap(find.byKey(const Key('logs-clear-button')));
      await pumpRoute(tester);
      await tester.tap(
        find.descendant(
          of: find.byType(ConfirmDialog),
          matching: find.widgetWithText(FilledButton, '清空'),
        ),
      );
      await pumpRoute(tester);
      expect(deleteCalls, 1);
      expect(find.textContaining('clear failed reason'), findsOneWidget);
      expect(visibleMessages(tester), ['still-here']);
      expect(find.text('暂无日志条目，服务产生事件后会自动出现'), findsNothing);

      // _clearing 已复位，可再次打开确认框并成功清空
      deleteFails = false;
      await tester.tap(find.byKey(const Key('logs-clear-button')));
      await pumpRoute(tester);
      expect(find.byType(ConfirmDialog), findsOneWidget);
      await tester.tap(
        find.descendant(
          of: find.byType(ConfirmDialog),
          matching: find.widgetWithText(FilledButton, '清空'),
        ),
      );
      await pumpRoute(tester);
      expect(deleteCalls, 2);
      expect(pageHeader(tester).count, 0);
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('清空期间在途慢 _poll 返回旧数据被代际守卫丢弃且游标不被污染', (tester) async {
    Completer<http.Response>? slowPoll;
    final sinceList = <String?>[];
    final client = _client((req) async {
      if (req.method == 'DELETE') return http.Response('', 204);
      final since = req.url.queryParameters['since']!;
      sinceList.add(since);
      if (since == '0' && slowPoll == null) {
        return _json(_batch([_svcEntry(1, message: 'initial-row')], next: 10));
      }
      if (since == '10' && slowPoll == null) {
        slowPoll = Completer<http.Response>();
        return slowPoll!.future;
      }
      return _json(
        _batch([_svcEntry(50, message: 'fresh-after-clear')], next: 50),
      );
    });
    await pumpLogs(tester, LogsPage(client: client));
    try {
      expect(visibleMessages(tester), ['initial-row']);

      // 触发 1.5s 慢轮询（挂起在 since=10）
      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 2);
      expect(slowPoll, isNotNull);
      expect(sinceList, ['0', '10']);

      // 慢轮询未完成时执行清空成功
      await tester.tap(find.byKey(const Key('logs-clear-button')));
      await pumpRoute(tester);
      await tester.tap(
        find.descendant(
          of: find.byType(ConfirmDialog),
          matching: find.widgetWithText(FilledButton, '清空'),
        ),
      );
      await pumpRoute(tester);
      expect(pageHeader(tester).count, 0);

      // 慢轮询此刻才返回旧数据：必须被丢弃
      slowPoll!.complete(
        _json(_batch([_svcEntry(2, message: 'stale-must-drop')], next: 99)),
      );
      await pumpFrames(tester, 6);
      expect(pageHeader(tester).count, 0);
      expect(visibleMessages(tester), isNot(contains('stale-must-drop')));

      // 下一轮游标是 0 而非 99
      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 4);
      expect(sinceList.last, '0');
      expect(visibleMessages(tester), contains('fresh-after-clear'));
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('DELETE 慢响应期间重复点击清空按钮只弹一个确认框（_clearing 防连点）', (tester) async {
    var deleteCalls = 0;
    final deleteCompleter = Completer<http.Response>();
    final client = _client((req) async {
      if (req.method == 'DELETE') {
        deleteCalls++;
        return deleteCompleter.future;
      }
      return _json(_batch([_svcEntry(1, message: 'row-a')], next: 1));
    });
    await pumpLogs(tester, LogsPage(client: client, active: false));
    try {
      await tester.tap(find.byKey(const Key('logs-clear-button')));
      await pumpRoute(tester);
      await tester.tap(
        find.descendant(
          of: find.byType(ConfirmDialog),
          matching: find.widgetWithText(FilledButton, '清空'),
        ),
      );
      await pumpRoute(tester);
      expect(deleteCalls, 1);
      expect(find.byType(ConfirmDialog), findsNothing);

      // DELETE 仍在途：再点清空按钮，_clearing 为 true 直接返回，不再弹框
      await tester.tap(find.byKey(const Key('logs-clear-button')));
      await pumpRoute(tester);
      expect(find.byType(ConfirmDialog), findsNothing);
      expect(deleteCalls, 1);

      deleteCompleter.complete(http.Response('', 204));
      await pumpFrames(tester, 6);
      expect(pageHeader(tester).count, 0);

      // 复位后可正常再打开
      await tester.tap(find.byKey(const Key('logs-clear-button')));
      await pumpRoute(tester);
      expect(find.byType(ConfirmDialog), findsOneWidget);
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('「全部来源」下拉打开跨多轮 1.5s 轮询来新日志不崩且关闭后页头/渲染树无孤儿节点', (tester) async {
    var nextSeq = 0;
    var pollCalls = 0;
    final client = _client((req) async {
      final since = req.url.queryParameters['since'];
      if (since != null && since != '0') pollCalls++;
      nextSeq++;
      final entries = [
        _svcEntry(
          nextSeq,
          source: 'extra-src-$nextSeq',
          message: 'tick model=model-$nextSeq upstream=up-$nextSeq',
        ),
      ];
      return _json(_batch(entries, next: nextSeq));
    });

    await pumpLogs(tester, LogsPage(client: client));
    try {
      final sourceKey = find.byKey(const Key('logs-source-filter'));
      await tester.tap(sourceKey);
      await pumpFrames(tester, 3);
      expect(tester.takeException(), isNull);
      expect(find.byType(CompositedTransformFollower), findsOneWidget);
      expect(dropdownOf(tester, 'logs-source-filter').value, 'all');

      for (var i = 0; i < 5; i++) {
        await pumpSeconds(tester, 1600);
        await pumpFrames(tester, 3);
        expect(tester.takeException(), isNull, reason: '第 $i 轮轮询后不应有异常');
        expect(find.byType(CompositedTransformFollower), findsOneWidget);
      }
      expect(pollCalls, greaterThanOrEqualTo(4), reason: '应真实推进多轮 1.5s Timer');
      // 新轮询产生的来源选项确实进入了仍打开着的下拉菜单。
      expect(
        find.descendant(
          of: find.byType(CompositedTransformFollower),
          matching: find.text('extra-src-$nextSeq'),
        ),
        findsOneWidget,
      );

      // 再次点击触发器关闭下拉。
      await tester.tap(sourceKey);
      await pumpFrames(tester, 4);
      expect(tester.takeException(), isNull);
      expect(find.byType(CompositedTransformFollower), findsNothing);

      // 关闭后再推进一轮轮询与若干帧，页头仍恰好一份。
      await pumpSeconds(tester, 1600);
      await pumpFrames(tester, 6);
      expect(tester.takeException(), isNull);
      expect(find.byType(PageHeader, skipOffstage: false), findsOneWidget);
      expect(find.text('日志', skipOffstage: false), findsOneWidget);

      // 渲染树对照 Element 树：LogsPage 下不得有任何脱离 Element 的孤儿 RenderObject（如孤儿 RenderPadding）。
      final logsElement = tester.element(find.byType(LogsPage));
      final rootColumnFinder = find
          .descendant(of: find.byType(LogsPage), matching: find.byType(Column))
          .first;
      final rootColumnRender = tester.renderObject<RenderObject>(
        rootColumnFinder,
      );
      final renderTreeObjects = <RenderObject>{};
      void collectRender(RenderObject r) {
        renderTreeObjects.add(r);
        r.visitChildren(collectRender);
      }

      collectRender(rootColumnRender);
      final elementRenderObjects = <RenderObject>{};
      void collectElements(Element e) {
        final ro = e.renderObject;
        if (ro != null) elementRenderObjects.add(ro);
        e.visitChildElements(collectElements);
      }

      collectElements(logsElement);
      final orphans = renderTreeObjects
          .difference(elementRenderObjects)
          .where((r) => r is RenderPadding || r is RenderFlex)
          .toList();
      expect(
        orphans,
        isEmpty,
        reason: '渲染树存在孤儿节点（RenderPadding/RenderFlex）: $orphans',
      );
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('_choices 排除来源/模型/上游中的 all 值使各下拉 all 不重复', (tester) async {
    final client = _client(
      (_) async => _json(
        _batch([
          _svcEntry(
            1,
            source: 'all',
            message: 'weird entry model=all upstream=all',
          ),
          _svcEntry(
            2,
            source: 'proxy',
            message: 'normal model=m-1 upstream=u-1',
          ),
        ], next: 2),
      ),
      upstreamNames: const ['all', 'up-a'],
      downstreamNames: const ['all', 'public-model'],
    );
    await pumpLogs(tester, LogsPage(client: client));
    try {
      await pumpFrames(tester, 4);
      expect(tester.takeException(), isNull);
      expect(visibleMessages(tester), isNotEmpty);

      for (final key in const [
        'logs-source-filter',
        'logs-upstream-filter',
        'logs-model-filter',
      ]) {
        final options = dropdownOf(tester, key).options;
        expect(
          options.where((o) => o == 'all').length,
          1,
          reason: '$key options 只能有一个 all: $options',
        );
        expect(options.first, 'all');
        expect(
          options.toSet().length,
          options.length,
          reason: '$key options 不应重复',
        );
      }
      expect(dropdownOf(tester, 'logs-model-filter').options, contains('m-1'));
      expect(
        dropdownOf(tester, 'logs-upstream-filter').options,
        contains('u-1'),
      );
    } finally {
      await unmountLogs(tester);
    }
  });
}
