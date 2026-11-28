import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/pages/group_form.dart';
import 'package:msr_admin/pages/groups_page.dart';

import 'test_support.dart';

void main() {
  testWidgets('Group 表单拒绝非法公开模型名', (tester) async {
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: Builder(
            builder: (context) => FilledButton(
              onPressed: () => showGroupForm(context),
              child: const Text('open'),
            ),
          ),
        ),
      ),
    );
    await tester.tap(find.text('open'));
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const Key('group-name-field')),
      'not valid/name',
    );
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();
    expect(find.text('名称包含不支持的字符'), findsOneWidget);
    expect(find.text('新建模型组'), findsOneWidget);
  });

  testWidgets('模型组主从页支持创建、启停与删除确认', (tester) async {
    final requests = <http.Request>[];
    var groups = [groupJson()];
    var enabled = true;
    final client = fakeClient((request) async {
      requests.add(request);
      final path = request.url.path;
      if (request.method == 'GET' && path == '/admin/groups') {
        return http.Response(jsonEncode({'groups': groups}), 200);
      }
      if (request.method == 'GET' && path.endsWith('/members')) {
        return http.Response('{"members":[]}', 200);
      }
      if (request.method == 'POST') {
        groups = [groupJson(id: 'g2', name: 'new-pool')];
        return http.Response(jsonEncode(groups.single), 201);
      }
      if (request.method == 'PUT') {
        enabled =
            (jsonDecode(request.body) as Map<String, dynamic>)['enabled']
                as bool;
        groups = [groupJson(id: 'g2', name: 'new-pool', enabled: enabled)];
        return http.Response(jsonEncode(groups.single), 200);
      }
      if (request.method == 'DELETE') {
        groups = [];
        return http.Response('', 204);
      }
      return http.Response('{}', 404);
    });
    await pumpPage(tester, GroupsPage(client: client, onOpenSettings: () {}));
    expect(find.text('public-model'), findsWidgets);

    await tester.tap(find.text('新建模型组'));
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const Key('group-name-field')),
      'new-pool',
    );
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();
    expect(
      requests.any(
        (request) =>
            request.method == 'POST' && request.url.path == '/admin/groups',
      ),
      isTrue,
    );
    expect(find.text('new-pool'), findsWidgets);

    await tester.tap(find.text('停用'));
    await tester.pumpAndSettle();
    expect(enabled, isFalse);

    await tester.tap(find.byTooltip('删除模型组'));
    await tester.pumpAndSettle();
    expect(find.textContaining('级联删除'), findsOneWidget);
    await tester.tap(find.text('确认删除'));
    await tester.pumpAndSettle();
    expect(groups, isEmpty);
    expect(find.textContaining('还没有模型组'), findsOneWidget);
  });
}
