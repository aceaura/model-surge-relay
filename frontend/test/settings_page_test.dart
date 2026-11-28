import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/api_client.dart';
import 'package:msr_admin/pages/settings_page.dart';
import 'package:msr_admin/settings_store.dart';

import 'test_support.dart';

void main() {
  testWidgets('首启密钥默认遮蔽，连接错误不保存并可重试', (tester) async {
    var calls = 0;
    var saved = false;
    ApiClient clientFactory(_) => fakeClient((_) async {
      calls++;
      if (calls == 1) return http.Response('{}', 401);
      return http.Response('{"policies":[]}', 200);
    });
    await pumpPage(
      tester,
      SettingsPage(
        initial: Settings.empty,
        onSaved: (_) async => saved = true,
        clientFactory: clientFactory,
      ),
    );

    TextField keyField() => tester.widget<TextField>(
      find.byKey(const Key('settings-admin-key-field')),
    );
    expect(keyField().obscureText, isTrue);
    await tester.tap(find.byTooltip('显示管理密钥'));
    await tester.pump();
    expect(keyField().obscureText, isFalse);

    await tester.enterText(
      find.byKey(const Key('settings-base-url-field')),
      'http://127.0.0.1:12346',
    );
    await tester.enterText(
      find.byKey(const Key('settings-admin-key-field')),
      'admin-secret',
    );
    await tester.tap(find.text('测试连接并保存'));
    await tester.pumpAndSettle();
    expect(saved, isFalse);
    expect(find.text('连接失败'), findsOneWidget);
    expect(find.textContaining('管理密钥无效'), findsOneWidget);

    await tester.tap(find.text('重试'));
    await tester.pumpAndSettle();
    expect(calls, 2);
    expect(saved, isTrue);
    expect(find.textContaining('连接成功'), findsOneWidget);
  });

  testWidgets('内嵌设置非法地址不创建网络请求', (tester) async {
    var created = 0;
    await pumpPage(
      tester,
      SettingsPage(
        initial: const Settings(baseUrl: 'http://relay.test', adminKey: 'old'),
        onSaved: (_) async {},
        embedded: true,
        clientFactory: (_) {
          created++;
          return fakeClient((_) async => http.Response('{"policies":[]}', 200));
        },
      ),
    );
    await tester.enterText(
      find.byKey(const Key('settings-base-url-field')),
      'not a url',
    );
    await tester.tap(find.text('测试连接并保存'));
    await tester.pumpAndSettle();
    expect(created, 0);
    expect(find.textContaining('合法的服务地址'), findsOneWidget);
  });
}
