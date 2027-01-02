import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/api_client.dart';
import 'package:msr_admin/pages/settings_page.dart';
import 'package:msr_admin/settings_store.dart';
import 'package:msr_admin/ui/collapsible_section.dart';
import 'package:msr_admin/ui/draft_guard.dart';

import 'test_support.dart';

void main() {
  testWidgets('首启对齐 Upstream 组件，密钥默认遮蔽，连接错误不保存并可重试', (tester) async {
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

    expect(find.byType(AppBar), findsNothing);
    expect(find.byType(CollapsibleSection), findsNothing);
    expect(find.text('应用配置'), findsNothing);
    expect(find.text('ModelSurge Relay 配置中心'), findsOneWidget);
    expect(find.text('ModelSurge Relay · 连接设置'), findsNothing);
    expect(find.text('首次使用 ModelSurge Relay，请先连接独立网关的管理面。'), findsNothing);
    expect(find.text('Relay 服务根地址，不需要追加 /admin'), findsNothing);
    expect(find.text('对应 MSR_ADMIN_KEY，不是客户端网关密钥'), findsNothing);
    final logo = tester.widget<Image>(find.byType(Image));
    expect((logo.image as AssetImage).assetName, 'assets/logo.png');
    expect(logo.width, 56);
    expect(logo.height, 56);
    final card = tester.widget<Card>(find.byType(Card));
    final cardPadding = card.child as Padding;
    expect(cardPadding.padding, const EdgeInsets.all(22));

    TextField keyField() => tester.widget<TextField>(
      find.byKey(const Key('settings-admin-key-field')),
    );
    expect(keyField().obscureText, isTrue);
    await tester.tap(find.byTooltip('显示'));
    await tester.pump();
    expect(keyField().obscureText, isFalse);
    expect(find.byTooltip('隐藏'), findsOneWidget);

    await tester.enterText(
      find.byKey(const Key('settings-base-url-field')),
      'http://127.0.0.1:12346',
    );
    await tester.enterText(
      find.byKey(const Key('settings-admin-key-field')),
      'admin-secret',
    );
    final connectButton = find.byKey(const ValueKey('settings-connect'));
    expect(find.text('连接'), findsOneWidget);
    await tester.tap(connectButton);
    await tester.pumpAndSettle();
    expect(saved, isFalse);
    expect(find.text('连接失败'), findsNothing);
    expect(find.textContaining('管理密钥无效'), findsOneWidget);
    expect(connectButton, findsOneWidget);

    await tester.tap(connectButton);
    await tester.pumpAndSettle();
    expect(calls, 2);
    expect(saved, isTrue);
    expect(find.textContaining('连接成功'), findsOneWidget);
    expect(find.text('已连接'), findsOneWidget);
    expect(connectButton, findsNothing);
  });

  testWidgets('无客户端的内嵌设置非法地址不创建网络请求', (tester) async {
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
    await tester.pump();
    await tester.tap(find.byKey(const ValueKey('settings-connect')));
    await tester.pumpAndSettle();
    expect(created, 0);
    expect(find.text('请输入有效的 http:// 或 https:// 服务地址'), findsOneWidget);
  });

  testWidgets('已连接页展示摘要卡与五个可折叠分区', (tester) async {
    await pumpConnectedSettings(tester);

    expect(find.byType(CollapsibleSection), findsNWidgets(5));
    expect(find.byKey(const Key('settings-summary-gateway')), findsOneWidget);
    expect(find.byKey(const Key('settings-summary-admin')), findsOneWidget);
    expect(find.byKey(const Key('settings-summary-redis')), findsOneWidget);
    expect(find.byKey(const Key('settings-summary-updated')), findsOneWidget);
    for (final title in ['网关', '健康与超时', '日志', '连接', '环境变量']) {
      expect(find.text(title), findsOneWidget);
    }
    expect(find.text('已连接'), findsOneWidget);
    expect(find.text('http://relay.test:12347/v1'), findsWidgets);
  });

  testWidgets('网关密钥可生成指定格式并切换遮盖', (tester) async {
    await pumpConnectedSettings(tester);
    await tester.tap(find.text('网关'));
    await tester.pumpAndSettle();
    TextField gatewayField() => tester.widget<TextField>(
      find.byKey(const Key('settings-gateway-key-field')),
    );
    expect(gatewayField().obscureText, isTrue);
    expect(gatewayField().controller!.text, 'sk-original');

    await tester.tap(find.byTooltip('显示网关密钥'));
    await tester.pump();
    expect(gatewayField().obscureText, isFalse);
    await tester.tap(find.byTooltip('隐藏网关密钥'));
    await tester.pump();
    expect(gatewayField().obscureText, isTrue);

    await tester.tap(find.byKey(const Key('settings-generate-gateway-key')));
    await tester.pump();
    expect(
      gatewayField().controller!.text,
      matches(RegExp(r'^sk-[0-9a-f]{48}$')),
    );
    expect(applyButton(tester).onPressed, isNotNull);
    expect(find.text('有未保存的修改'), findsOneWidget);

    expect(
      editableText(tester, const Key('settings-client-url-field')).readOnly,
      isTrue,
    );
  });

  testWidgets('共用应用按钮三态、非法字段标红并可放弃修改', (tester) async {
    await pumpConnectedSettings(tester);
    await tester.tap(find.text('网关'));
    await tester.pumpAndSettle();
    expect(applyButton(tester).onPressed, isNull);
    expect(find.text('放弃修改'), findsNothing);

    await tester.tap(find.byKey(const Key('settings-generate-gateway-key')));
    await tester.pump();
    expect(applyButton(tester).onPressed, isNotNull);
    expect(find.text('放弃修改'), findsOneWidget);

    await tester.tap(find.text('健康与超时'));
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const Key('settings-cooldown-threshold-field')),
      '0',
    );
    await tester.pump();
    final invalidField = tester.widget<TextField>(
      find.byKey(const Key('settings-cooldown-threshold-field')),
    );
    expect(invalidField.decoration!.errorText, '请输入 1–100 的整数');
    expect(applyButton(tester).onPressed, isNull);
    expect(find.textContaining('请先修正标红字段'), findsOneWidget);

    await tester.enterText(
      find.byKey(const Key('settings-cooldown-threshold-field')),
      '8',
    );
    await tester.pump();
    expect(applyButton(tester).onPressed, isNotNull);

    await tester.ensureVisible(find.text('放弃修改'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('放弃修改'));
    await tester.pump();
    expect(applyButton(tester).onPressed, isNull);
    expect(find.text('放弃修改'), findsNothing);
    expect(
      tester
          .widget<TextField>(
            find.byKey(const Key('settings-cooldown-threshold-field')),
          )
          .controller!
          .text,
      '3',
    );
    expect(gatewayKeyText(tester), 'sk-original');
  });

  testWidgets('应用成功提示并刷新最后更新时间', (tester) async {
    Map<String, dynamic>? submitted;
    await pumpConnectedSettings(tester, onUpdate: (body) => submitted = body);
    await tester.tap(find.text('健康与超时'));
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const Key('settings-cooldown-threshold-field')),
      '9',
    );
    await tester.pump();
    await tester.ensureVisible(find.byKey(const Key('settings-apply-button')));
    await tester.tap(find.byKey(const Key('settings-apply-button')));
    await tester.pumpAndSettle();

    expect(submitted, isNotNull);
    expect(submitted!['cooldown_threshold'], 9);
    expect(submitted!['gateway_key'], 'sk-original');
    expect(find.text('已应用，对新请求与后续调度生效'), findsOneWidget);
    expect(applyButton(tester).onPressed, isNull);
    expect(find.textContaining('2027-01-02'), findsOneWidget);
    await tester.pump(const Duration(seconds: 3));
    await tester.pumpAndSettle();
  });

  testWidgets('连接分区先测试后保存，成功后恢复已连接', (tester) async {
    var probes = 0;
    Settings? saved;
    await pumpConnectedSettings(
      tester,
      clientFactory: (settings) => fakeClient((request) async {
        if (request.url.path == '/admin/policies') {
          probes++;
          return http.Response('{"policies":[]}', 200);
        }
        return settingsResponse();
      }),
      onSaved: (settings) async => saved = settings,
    );
    expect(find.text('已连接'), findsOneWidget);

    await tester.tap(
      find
          .descendant(
            of: find.byKey(const Key('settings-section-connection')),
            matching: find.text('连接'),
          )
          .first,
    );
    await tester.pumpAndSettle();
    await tester.ensureVisible(
      find.byKey(const Key('settings-admin-key-field')),
    );
    await tester.enterText(
      find.byKey(const Key('settings-admin-key-field')),
      'new-admin-secret',
    );
    await tester.pump();
    expect(find.text('已连接'), findsNothing);
    final connectButton = find.byKey(const ValueKey('settings-connect'));
    await tester.ensureVisible(connectButton);
    await tester.pump();
    await tester.tap(connectButton);
    await tester.pumpAndSettle();

    expect(probes, 1);
    expect(saved, isNotNull);
    expect(saved!.adminKey, 'new-admin-secret');
    expect(find.text('已连接'), findsOneWidget);
    expect(find.textContaining('连接成功'), findsOneWidget);
  });

  testWidgets('环境变量只读且秘密仅展示设置状态', (tester) async {
    await pumpConnectedSettings(tester);
    await tester.ensureVisible(find.text('环境变量'));
    await tester.tap(find.text('环境变量'));
    await tester.pumpAndSettle();

    expect(find.textContaining('修改需重启'), findsWidgets);
    final secret = editableText(tester, const Key('settings-env-MSR_PG_DSN'));
    final ordinary = editableText(
      tester,
      const Key('settings-env-MSR_LOG_LEVEL'),
    );
    expect(secret.readOnly, isTrue);
    expect(ordinary.readOnly, isTrue);
    expect(secret.controller.text, '已设置');
    expect(ordinary.controller.text, 'info');
    expect(find.text('postgres://must-not-leak'), findsNothing);
  });

  testWidgets('草稿离开守卫可继续编辑或确认放弃', (tester) async {
    final registry = DraftGuardRegistry();
    await pumpConnectedSettings(tester, draftRegistry: registry);
    await tester.tap(find.text('网关'));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('settings-generate-gateway-key')));
    await tester.pump();

    final stay = registry.confirmLeave('settings', '切换页面');
    await tester.pumpAndSettle();
    expect(find.text('有未保存改动'), findsOneWidget);
    await tester.tap(find.text('继续编辑'));
    await tester.pumpAndSettle();
    expect(await stay, isFalse);
    expect(gatewayKeyText(tester), isNot('sk-original'));

    final leave = registry.confirmLeave('settings', '切换页面');
    await tester.pumpAndSettle();
    await tester.tap(find.text('放弃并离开'));
    await tester.pumpAndSettle();
    expect(await leave, isTrue);
    expect(gatewayKeyText(tester), 'sk-original');
  });

  testWidgets('自动协议兼容性检查开关与 1–60 秒超时校验并随配置保存', (tester) async {
    Map<String, dynamic>? submitted;
    await pumpConnectedSettings(tester, onUpdate: (body) => submitted = body);
    await tester.tap(find.text('健康与超时'));
    await tester.pumpAndSettle();

    SwitchListTile switchTile() => tester.widget<SwitchListTile>(
      find.byKey(const Key('settings-upstream-auto-check-switch')),
    );
    expect(switchTile().value, isTrue);
    expect(
      tester
          .widget<TextField>(
            find.byKey(const Key('settings-upstream-check-timeout-field')),
          )
          .controller!
          .text,
      '15',
    );

    await tester.tap(
      find.byKey(const Key('settings-upstream-auto-check-switch')),
    );
    await tester.pump();
    expect(switchTile().value, isFalse);

    final timeoutField = find.byKey(
      const Key('settings-upstream-check-timeout-field'),
    );
    for (final invalid in ['0', '61']) {
      await tester.enterText(timeoutField, invalid);
      await tester.pump();
      expect(
        tester.widget<TextField>(timeoutField).decoration!.errorText,
        '请输入 1–60 的整数',
      );
      expect(applyButton(tester).onPressed, isNull);
    }

    await tester.enterText(timeoutField, '30');
    await tester.pump();
    expect(
      tester.widget<TextField>(timeoutField).decoration!.errorText,
      isNull,
    );
    expect(applyButton(tester).onPressed, isNotNull);

    await tester.ensureVisible(find.byKey(const Key('settings-apply-button')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('settings-apply-button')));
    await tester.pumpAndSettle();

    expect(submitted, isNotNull);
    expect(submitted!['upstream_auto_check'], isFalse);
    expect(submitted!['upstream_check_timeout_seconds'], 30);
    expect(applyButton(tester).onPressed, isNull);
    await tester.pump(const Duration(seconds: 3));
    await tester.pumpAndSettle();
  });
}

FilledButton applyButton(WidgetTester tester) =>
    tester.widget<FilledButton>(find.byKey(const Key('settings-apply-button')));

String gatewayKeyText(WidgetTester tester) => tester
    .widget<TextField>(find.byKey(const Key('settings-gateway-key-field')))
    .controller!
    .text;

EditableText editableText(WidgetTester tester, Key fieldKey) =>
    tester.widget<EditableText>(
      find.descendant(
        of: find.byKey(fieldKey),
        matching: find.byType(EditableText),
      ),
    );

Future<void> pumpConnectedSettings(
  WidgetTester tester, {
  void Function(Map<String, dynamic> body)? onUpdate,
  ApiClient Function(Settings settings)? clientFactory,
  Future<void> Function(Settings settings)? onSaved,
  DraftGuardRegistry? draftRegistry,
}) async {
  final client = fakeClient((request) async {
    if (request.url.path == '/admin/settings' && request.method == 'GET') {
      return settingsResponse();
    }
    if (request.url.path == '/admin/settings' && request.method == 'PUT') {
      final body = jsonDecode(request.body) as Map<String, dynamic>;
      onUpdate?.call(body);
      return http.Response(
        jsonEncode({
          'settings': {...body, 'updated_at': '2027-01-02T03:04:05Z'},
        }),
        200,
        headers: {'content-type': 'application/json'},
      );
    }
    return http.Response('{}', 404);
  });
  await pumpPage(
    tester,
    SettingsPage(
      initial: const Settings(
        baseUrl: 'http://relay.test',
        adminKey: 'admin-secret',
      ),
      client: client,
      onSaved: onSaved ?? (_) async {},
      embedded: true,
      clientFactory: clientFactory,
      draftRegistry: draftRegistry,
    ),
  );
}

http.Response settingsResponse() => http.Response(
  jsonEncode({
    'settings': {
      'gateway_key': 'sk-original',
      'cooldown_threshold': 3,
      'cooldown_duration_seconds': 60,
      'response_header_timeout_seconds': 60,
      'stream_idle_timeout_seconds': 120,
      'log_retention_days': 7,
      'capture_bodies': false,
      'updated_at': '2026-12-31T08:00:00Z',
    },
    'env': [
      {
        'name': 'MSR_PG_DSN',
        'value': 'postgres://must-not-leak',
        'secret': true,
        'set': true,
      },
      {'name': 'MSR_LOG_LEVEL', 'value': 'info', 'secret': false, 'set': true},
      {'name': 'MSR_ADMIN_KEY', 'value': null, 'secret': true, 'set': false},
    ],
    'derived': {
      'gateway_listen': ':12347',
      'admin_listen': ':12346',
      'redis': {'enabled': true, 'cache_ttl_seconds': 300},
    },
  }),
  200,
  headers: {'content-type': 'application/json'},
);
