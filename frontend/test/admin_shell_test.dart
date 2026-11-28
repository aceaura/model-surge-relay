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
  testWidgets('主壳按管理三页与系统两页组织并沿用 Upstream 导航', (tester) async {
    tester.view.physicalSize = const Size(1400, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: AdminShell(store: _FakeStore(), clientFactory: fakeForShell),
      ),
    );
    await tester.pumpAndSettle();

    expect(find.text('ModelSurge Relay'), findsOneWidget);
    expect(find.text('管理'), findsOneWidget);
    expect(find.text('系统'), findsOneWidget);
    expect(find.text('上游'), findsWidgets);
    expect(find.text('策略'), findsOneWidget);
    expect(find.text('下游'), findsOneWidget);
    expect(find.text('运行态'), findsOneWidget);
    expect(find.text('连接设置'), findsOneWidget);
    expect(find.text('已配置 0 个上游'), findsOneWidget);

    await tester.tap(find.text('策略'));
    await tester.pumpAndSettle();
    expect(find.text('策略'), findsWidgets);

    await tester.tap(find.text('下游'));
    await tester.pumpAndSettle();
    expect(find.text('下游'), findsWidgets);

    await tester.tap(find.text('运行态'));
    await tester.pumpAndSettle();
    expect(find.text('运行态'), findsWidgets);

    await tester.tap(find.text('连接设置'));
    await tester.pumpAndSettle();
    expect(find.text('测试连接并保存'), findsOneWidget);
    await tester.tap(find.text('测试连接并保存'));
    await tester.pumpAndSettle();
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
      _ => '{"bindings":[]}',
    };
    return http.StreamedResponse(
      Stream.value(body.codeUnits),
      200,
      headers: {'content-type': 'application/json'},
    );
  }
}
