import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/pages/connection_section.dart';
import 'package:msr_admin/settings_store.dart';

import 'test_support.dart';

void main() {
  testWidgets('连接探测进行中地址与密钥输入框禁用防止输入被覆盖', (tester) async {
    final gate = Completer<void>();
    var savedCount = 0;
    final client = fakeClient((request) async {
      await gate.future;
      return http.Response.bytes(
        utf8.encode(jsonEncode({'policies': <dynamic>[]})),
        200,
        headers: const {'content-type': 'application/json; charset=utf-8'},
      );
    });

    await pumpPage(
      tester,
      ConnectionSection(
        initial: const Settings(baseUrl: 'http://relay.test', adminKey: 'old-key'),
        onSaved: (_) async => savedCount++,
        clientFactory: (_) => client,
      ),
    );
    await tester.pumpAndSettle();

    await tester.enterText(find.byKey(const Key('settings-admin-key-field')), 'draft-key');
    await tester.pump();
    await tester.tap(find.byKey(const ValueKey('settings-connect')), warnIfMissed: false);
    for (var i = 0; i < 6; i++) {
      await tester.pump(const Duration(milliseconds: 30));
    }

    final urlField = tester.widget<TextField>(find.byKey(const Key('settings-base-url-field')));
    final keyField = tester.widget<TextField>(find.byKey(const Key('settings-admin-key-field')));
    expect(urlField.enabled, isFalse, reason: '探测期间服务地址输入框应禁用');
    expect(keyField.enabled, isFalse, reason: '探测期间管理密钥输入框应禁用');

    gate.complete();
    for (var i = 0; i < 20; i++) {
      await tester.pump(const Duration(milliseconds: 50));
    }
    expect(savedCount, 1);
    expect(tester.widget<TextField>(find.byKey(const Key('settings-base-url-field'))).enabled, isTrue);
    expect(tester.takeException(), isNull);
  });
}
