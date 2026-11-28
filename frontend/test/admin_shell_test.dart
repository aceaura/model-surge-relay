import 'package:flutter/material.dart';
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
  testWidgets('独立 Relay 壳按模型组/上游管理/运行态/连接设置组织四页', (tester) async {
    tester.view.physicalSize = const Size(1400, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    ApiClient factory(Settings settings) => fakeForShell(settings);
    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: AdminShell(store: _FakeStore(), clientFactory: factory),
      ),
    );
    await tester.pumpAndSettle();

    expect(find.text('ModelSurge Relay'), findsOneWidget);
    expect(find.text('独立网关 v$kAppVersion'), findsOneWidget);
    expect(find.text('模型组'), findsWidgets);
    expect(find.text('上游管理'), findsOneWidget);
    expect(find.text('运行态'), findsOneWidget);
    expect(find.text('连接设置'), findsOneWidget);
    expect(find.text('集合'), findsNothing);
    expect(find.text('模型名'), findsNothing);
    expect(find.text('策略'), findsNothing);
    expect(find.textContaining('Upstream'), findsNothing);

    await tester.tap(find.text('上游管理'));
    await tester.pumpAndSettle();
    expect(find.textContaining('集中管理所有模型组'), findsOneWidget);

    await tester.tap(find.text('运行态'));
    await tester.pumpAndSettle();
    expect(find.text('按 Member 查看健康、冷却与累计用量'), findsOneWidget);

    await tester.tap(find.text('连接设置'));
    await tester.pumpAndSettle();
    expect(find.text('测试连接并保存'), findsOneWidget);
    expect(find.byType(BackButton), findsNothing);

    await tester.tap(find.text('测试连接并保存'));
    await tester.pumpAndSettle();
    expect(find.textContaining('连接成功'), findsOneWidget);
    expect(find.textContaining('新连接已生效'), findsOneWidget);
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
    final body = request.url.path == '/admin/runtime'
        ? '{"runtime":[]}'
        : '{"groups":[]}';
    return http.StreamedResponse(
      Stream.value(body.codeUnits),
      200,
      headers: {'content-type': 'application/json'},
    );
  }
}
