import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/api_client.dart';
import 'package:msr_admin/main.dart';
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/chat_page.dart';
import 'package:msr_admin/pages/logs_page.dart';
import 'package:msr_admin/pages/request_log_detail.dart';
import 'package:msr_admin/pages/request_logs_browser.dart';
import 'package:msr_admin/pages/usage_page.dart';
import 'package:msr_admin/settings_store.dart';
import 'package:msr_admin/theme.dart';

import 'test_support.dart';

class _FakeStore extends SettingsStore {
  @override
  Future<Settings> load() async => const Settings(
    baseUrl: 'http://relay.test',
    adminKey: 'secret-key-123456',
  );

  @override
  Future<void> save(Settings settings) async {}
}

Map<String, dynamic> _summary({String id = 'req-1'}) => {
  'id': id,
  'created_at': '2026-12-19T10:20:00Z',
  'source': 'gateway',
  'protocol': 'anthropic',
  'downstream_id': 'd1',
  'downstream_name': 'sonnet',
  'policy_id': 'p1',
  'policy_name': 'primary',
  'mode': 'weighted_round_robin',
  'upstream_id': 'u1',
  'upstream_name': 'upstream-a',
  'attempts': 1,
  'status': 200,
  'status_class': 'success',
  'stream': true,
  'ttfb_ms': 120,
  'duration_ms': 860,
  'input_tokens': 120,
  'output_tokens': 34,
};

Map<String, dynamic> _detail(String id) => {
  ..._summary(id: id),
  'trace': {
    'schema': 1,
    'truncated': false,
    'route': {
      'downstream': {'id': 'd1', 'name': 'sonnet'},
      'policy': {'id': 'p1', 'name': 'primary', 'mode': 'weighted_round_robin'},
      'retry': {
        'transport': true,
        'statuses': [429],
        'status_5xx': true,
      },
      'max_attempts': 3,
    },
    'facts': {
      'protocol': 'anthropic',
      'stream': true,
      'raw_bytes': 100,
      'estimated_input_tokens': 20,
      'declared_output_tokens': 100,
      'session_key_found': false,
    },
    'context': {
      'offset': 0,
      'offset_used': false,
      'seed': 1,
      'active_upstream_id': null,
    },
    'attempts': const [],
    'terminal': {'reason': 'completed', 'status': 200, 'error_code': null},
  },
  'attempts': const [],
  'request_body': null,
  'response_body': null,
};

http.Response _json(Object body, [int status = 200]) => http.Response(
  jsonEncode(body),
  status,
  headers: const {'content-type': 'application/json; charset=utf-8'},
);

ApiClient _shellClient({
  required List<http.Request> requests,
  bool denyRequestList = false,
}) {
  return fakeClient((request) async {
    requests.add(request);
    final path = request.url.path;
    if (path.startsWith('/admin/logs/requests/')) {
      final id = path.substring('/admin/logs/requests/'.length);
      return _json(_detail(id));
    }
    switch (path) {
      case '/admin/upstreams':
        return _json({'upstreams': []});
      case '/admin/policies':
        return _json({'policies': []});
      case '/admin/downstreams':
        return _json({'downstreams': []});
      case '/admin/runtime':
        return _json({'runtime': []});
      case '/admin/settings':
        return _json({
          'settings': {
            'gateway_key': 'gateway-secret',
            'cooldown_threshold': 3,
            'cooldown_duration_seconds': 60,
            'response_header_timeout_seconds': 60,
            'log_retention_days': 7,
            'capture_bodies': false,
          },
          'env': [],
          'derived': {},
        });
      case '/admin/chat/sessions':
        return _json({'sessions': []});
      case '/admin/logs/requests':
        if (denyRequestList) {
          return _json({
            'error': {'code': 'unauthorized', 'message': 'invalid admin key'},
          }, 401);
        }
        return _json({
          'items': [_summary(id: 'req-usage-1')],
          'next_cursor': null,
        });
      case '/admin/logs/service':
        return _json({'entries': [], 'next': 0, 'reset': false});
      case '/admin/usage/summary':
        return _json({'requests': 0, 'total_tokens': 0});
      case '/admin/usage/trend':
        return _json({'points': []});
      case '/admin/usage/breakdown':
        return _json({'rows': []});
      case '/admin/usage/policy-comparison':
        return _json({'rows': []});
      default:
        return _json({'bindings': []});
    }
  });
}

Future<void> pumpShellFrames(WidgetTester tester, [int count = 6]) async {
  for (var i = 0; i < count; i++) {
    await tester.pump(const Duration(milliseconds: 100));
  }
}

Finder shellStackFinder(WidgetTester tester) => find
    .ancestor(
      of: find.byType(ChatPage, skipOffstage: false),
      matching: find.byType(IndexedStack),
    )
    .first;

int? shellStackIndex(WidgetTester tester) =>
    tester.widget<IndexedStack>(shellStackFinder(tester)).index;

Future<void> pumpAdminShell(WidgetTester tester, ApiClient client) async {
  tester.view.physicalSize = const Size(1500, 1000);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(
    MaterialApp(
      theme: buildAppTheme(),
      home: AdminShell(store: _FakeStore(), clientFactory: (_) => client),
    ),
  );
  await tester.pump();
  await pumpShellFrames(tester, 6);
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  const timezoneChannel = MethodChannel('flutter_timezone');
  setUp(() {
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(
          timezoneChannel,
          (call) async => 'Asia/Shanghai',
        );
  });
  tearDown(() {
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(timezoneChannel, null);
  });

  testWidgets('对话页 onOpenLog 带 requestId（含首尾空白）右贴弹详情抽屉且不离开对话页', (tester) async {
    final requests = <http.Request>[];
    final client = _shellClient(requests: requests);
    await pumpAdminShell(tester, client);
    try {
      await tester.tap(find.text('对话').first);
      await pumpShellFrames(tester, 6);

      final chatFinder = find.byType(ChatPage, skipOffstage: false);
      expect(chatFinder, findsOneWidget);
      expect(tester.widget<ChatPage>(chatFinder).active, isTrue);
      final indexBefore = shellStackIndex(tester);

      tester.widget<ChatPage>(chatFinder).onOpenLog!(
        const LogFilter(requestId: '  req-1  '),
      );
      await pumpShellFrames(tester, 8);

      expect(find.byType(RequestLogDetailDrawer), findsOneWidget);
      final drawer = tester.widget<RequestLogDetailDrawer>(
        find.byType(RequestLogDetailDrawer),
      );
      expect(drawer.requestId, 'req-1');
      expect(find.text('路由起点'), findsOneWidget);
      expect(shellStackIndex(tester), indexBefore);
      expect(tester.widget<ChatPage>(chatFinder).active, isTrue);
      expect(
        tester
            .widget<LogsPage>(find.byType(LogsPage, skipOffstage: false))
            .active,
        isFalse,
      );
      expect(find.byType(RequestLogsBrowser), findsNothing);

      drawer.onClose!();
      await pumpShellFrames(tester, 8);
      expect(find.byType(RequestLogDetailDrawer), findsNothing);
      expect(shellStackIndex(tester), indexBefore);
      expect(tester.widget<ChatPage>(chatFinder).active, isTrue);
      expect(tester.takeException(), isNull);
    } finally {
      await tester.pumpWidget(const SizedBox.shrink());
      await tester.pump();
    }
  });

  testWidgets('用量页 onOpenLogs（requestId 空）弹大模态框内嵌 RequestLogsBrowser 且不离开用量页', (
    tester,
  ) async {
    final requests = <http.Request>[];
    final client = _shellClient(requests: requests);
    await pumpAdminShell(tester, client);
    try {
      await tester.tap(find.text('用量').first);
      await pumpShellFrames(tester, 8);

      final usageFinder = find.byType(UsagePage, skipOffstage: false);
      expect(usageFinder, findsOneWidget);
      expect(tester.widget<UsagePage>(usageFinder).active, isTrue);
      final indexBefore = shellStackIndex(tester);
      final usageStateBefore = tester.state(usageFinder);

      tester
          .widget<UsagePage>(usageFinder)
          .onOpenLogs(const LogFilter(requestId: '   ', policyId: 'p1'));
      await pumpShellFrames(tester, 8);

      expect(find.byType(RequestLogsBrowser), findsOneWidget);
      expect(find.text('请求日志'), findsOneWidget);
      expect(find.text('不切换当前页面，关闭后回到原视图'), findsOneWidget);
      expect(
        find.byKey(const Key('request-logs-dialog-close')),
        findsOneWidget,
      );
      expect(find.byType(RequestLogDetailDrawer), findsNothing);

      final browser = tester.widget<RequestLogsBrowser>(
        find.byType(RequestLogsBrowser),
      );
      expect(browser.initialFilter.policyId, 'p1');
      expect(browser.active, isTrue);

      final pgGets = requests
          .where(
            (r) => r.url.path == '/admin/logs/requests' && r.method == 'GET',
          )
          .toList();
      expect(pgGets, isNotEmpty);
      expect(pgGets.first.url.queryParameters['policy_id'], 'p1');
      expect(pgGets.first.url.queryParameters['limit'], '50');
      expect(
        pgGets.first.url.queryParameters.containsKey('request_id'),
        isFalse,
      );

      expect(shellStackIndex(tester), indexBefore);
      expect(identical(tester.state(usageFinder), usageStateBefore), isTrue);
      expect(tester.widget<UsagePage>(usageFinder).active, isTrue);

      await tester.tap(find.byKey(const Key('request-logs-dialog-close')));
      await pumpShellFrames(tester, 8);
      expect(find.byType(RequestLogsBrowser), findsNothing);
      expect(shellStackIndex(tester), indexBefore);
      expect(identical(tester.state(usageFinder), usageStateBefore), isTrue);
      expect(tester.takeException(), isNull);
    } finally {
      await tester.pumpWidget(const SizedBox.shrink());
      await tester.pump();
    }
  });

  testWidgets('模态框内 PG 浏览器首载 401 点「打开设置」先关弹窗再切到设置页', (tester) async {
    final requests = <http.Request>[];
    final client = _shellClient(requests: requests, denyRequestList: true);
    await pumpAdminShell(tester, client);
    try {
      await tester.tap(find.text('用量').first);
      await pumpShellFrames(tester, 8);

      final indexBefore = shellStackIndex(tester);
      tester
          .widget<UsagePage>(find.byType(UsagePage, skipOffstage: false))
          .onOpenLogs(const LogFilter(downstreamId: 'd1'));
      await pumpShellFrames(tester, 8);

      expect(find.byType(RequestLogsBrowser), findsOneWidget);
      expect(find.text('请求失败'), findsOneWidget);
      final openSettingsBtn = find.widgetWithText(OutlinedButton, '打开设置');
      expect(openSettingsBtn, findsOneWidget);

      await tester.tap(openSettingsBtn);
      await pumpShellFrames(tester, 10);

      expect(find.byType(RequestLogsBrowser), findsNothing);
      expect(shellStackIndex(tester), isNot(indexBefore));
      expect(
        find.byKey(const Key('settings-section-connection')),
        findsWidgets,
      );
      expect(tester.takeException(), isNull);
    } finally {
      await tester.pumpWidget(const SizedBox.shrink());
      await tester.pump();
    }
  });
}
