import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/api_client.dart';
import 'package:msr_admin/main.dart';
import 'package:msr_admin/settings_store.dart';
import 'package:msr_admin/theme.dart';

class _FakeStore extends SettingsStore {
  @override
  Future<Settings> load() async => const Settings(
    baseUrl: 'http://relay.test',
    adminKey: 'secret-key-123456',
  );
  @override
  Future<void> save(Settings settings) async {}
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

  testWidgets('主壳按管理三页与系统四页组织并沿用 Upstream 导航', (tester) async {
    tester.view.physicalSize = const Size(1400, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: AdminShell(store: _FakeStore(), clientFactory: fakeForShell),
      ),
    );
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 500));

    expect(find.text('ModelSurge Relay'), findsOneWidget);
    expect(find.text('Relay 配置中心 v$kAppVersion'), findsOneWidget);
    expect(find.text('独立网关 v$kAppVersion'), findsNothing);
    expect(find.text('管理'), findsWidgets);
    expect(find.text('系统'), findsOneWidget);
    expect(find.text('上游'), findsWidgets);
    expect(find.text('分组'), findsOneWidget);
    expect(find.text('下游'), findsOneWidget);
    expect(find.text('对话'), findsOneWidget);
    expect(find.text('用量'), findsOneWidget);
    expect(find.text('日志'), findsOneWidget);
    expect(find.text('设置'), findsOneWidget);
    expect(find.text('运行态'), findsNothing);
    expect(find.text('连接设置'), findsNothing);
    expect(find.text('已配置 0 个上游'), findsOneWidget);

    await tester.tap(find.text('分组'));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 500));
    expect(find.text('分组'), findsWidgets);

    await tester.tap(find.text('下游'));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 500));
    expect(find.text('下游'), findsWidgets);

    await tester.tap(find.text('用量'));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 500));
    expect(find.text('上游健康'), findsOneWidget);

    await tester.tap(find.text('设置'));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 500));
    final connectionSection = find.byKey(
      const Key('settings-section-connection'),
    );
    await tester.tap(
      find
          .descendant(of: connectionSection, matching: find.text('连接'))
          .first,
    );
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 500));
    expect(find.text('已连接'), findsOneWidget);
    await tester.ensureVisible(
      find.byKey(const Key('settings-admin-key-field')),
    );
    await tester.pump();
    await tester.enterText(
      find.byKey(const Key('settings-admin-key-field')),
      'secret-key-123456-new',
    );
    await tester.pump();
    final connectButton = find.byKey(const ValueKey('settings-connect'));
    expect(connectButton, findsOneWidget);
    expect(find.text('已连接'), findsNothing);
    await tester.ensureVisible(connectButton);
    await tester.pump();
    await tester.tap(connectButton);
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 500));
    await tester.pump(const Duration(milliseconds: 500));
    expect(find.textContaining('连接成功'), findsOneWidget);
  });
}

ApiClient fakeForShell(Settings settings) => ApiClient(
  baseUrl: settings.baseUrl,
  adminKey: settings.adminKey,
  httpClient: _ShellHttpClient(),
);

class _ShellHttpClient extends http.BaseClient {
  @override
  Future<http.StreamedResponse> send(http.BaseRequest request) async {
    final body = switch (request.url.path) {
      '/admin/upstreams' => '{"upstreams":[]}',
      '/admin/policies' => '{"policies":[]}',
      '/admin/downstreams' => '{"downstreams":[]}',
      '/admin/runtime' => '{"runtime":[]}',
      '/admin/settings' =>
        '{"settings":{"gateway_key":"gateway-secret","cooldown_threshold":3,"cooldown_duration_seconds":60,"response_header_timeout_seconds":60,"log_retention_days":7,"capture_bodies":false},"env":[],"derived":{}}',
      '/admin/chat/sessions' => '{"sessions":[]}',
      '/admin/logs/requests' => '{"items":[],"next_cursor":null}',
      '/admin/logs/service' => '{"entries":[],"next":0,"reset":false}',
      '/admin/usage/summary' => '{"requests":0,"total_tokens":0}',
      '/admin/usage/trend' => '{"points":[]}',
      '/admin/usage/breakdown' => '{"rows":[]}',
      _ => '{"bindings":[]}',
    };
    return http.StreamedResponse(
      Stream.value(body.codeUnits),
      200,
      headers: {'content-type': 'application/json'},
    );
  }
}
