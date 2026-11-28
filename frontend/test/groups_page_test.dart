import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/pages/group_form.dart';
import 'package:msr_admin/pages/groups_page.dart';

import 'test_support.dart';

void main() {
  testWidgets('组表单使用内部名称，不再按公开模型名限制字符', (tester) async {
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
      '高质量 / 主备池',
    );
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();
    expect(find.text('名称包含不支持的字符'), findsNothing);
    expect(find.text('新建组'), findsNothing);
  });

  testWidgets('组页添加、排序、启停上游绑定并只提交绑定数组', (tester) async {
    final upstreams = [
      upstreamJson(id: 'u1', name: 'Alpha'),
      upstreamJson(id: 'u2', name: 'Beta'),
    ];
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      final path = request.url.path;
      if (path == '/admin/groups') {
        return http.Response(
          jsonEncode({
            'groups': [groupJson()],
          }),
          200,
        );
      }
      if (path == '/admin/upstreams') {
        return http.Response(jsonEncode({'upstreams': upstreams}), 200);
      }
      if (path == '/admin/groups/g1/upstreams') {
        if (request.method == 'PUT') {
          final body = jsonDecode(request.body) as Map<String, dynamic>;
          final input = (body['bindings'] as List).cast<Map<String, dynamic>>();
          return http.Response(
            jsonEncode({
              'bindings': [
                for (var index = 0; index < input.length; index++)
                  groupUpstreamBindingJson(
                    upstreamId: input[index]['upstream_id'] as String,
                    enabled: input[index]['enabled'] as bool,
                    position: index,
                    upstream: upstreams.firstWhere(
                      (upstream) =>
                          upstream['id'] == input[index]['upstream_id'],
                    ),
                  ),
              ],
            }),
            200,
          );
        }
        return http.Response(
          jsonEncode({
            'bindings': [
              groupUpstreamBindingJson(
                upstreamId: 'u1',
                upstream: upstreams[0],
              ),
            ],
          }),
          200,
        );
      }
      return http.Response('{}', 404);
    });
    await pumpPage(tester, GroupsPage(client: client, onOpenSettings: () {}));
    expect(find.text('Alpha'), findsOneWidget);

    await tester.tap(find.byKey(const Key('binding-add-option')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Beta').last);
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('binding-add')));
    await tester.pump();
    await tester.tap(find.byKey(const Key('binding-up-u2')));
    await tester.pump();
    await tester.tap(find.byKey(const Key('binding-toggle-u1')));
    await tester.pump();
    await tester.tap(find.byKey(const Key('binding-save')));
    await tester.pumpAndSettle();

    final put = requests.lastWhere(
      (request) =>
          request.method == 'PUT' &&
          request.url.path == '/admin/groups/g1/upstreams',
    );
    expect(jsonDecode(put.body), {
      'bindings': [
        {'upstream_id': 'u2', 'enabled': true},
        {'upstream_id': 'u1', 'enabled': false},
      ],
    });
    expect(requests.any((request) => request.method == 'DELETE'), isFalse);
    expect(find.text('组—上游绑定已保存'), findsOneWidget);
  });

  testWidgets('解除绑定不会删除独立上游', (tester) async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      if (request.url.path == '/admin/groups') {
        return http.Response(
          jsonEncode({
            'groups': [groupJson()],
          }),
          200,
        );
      }
      if (request.url.path == '/admin/upstreams') {
        return http.Response(
          jsonEncode({
            'upstreams': [upstreamJson(id: 'u1')],
          }),
          200,
        );
      }
      if (request.method == 'PUT') return http.Response('{"bindings":[]}', 200);
      return http.Response(
        jsonEncode({
          'bindings': [groupUpstreamBindingJson(upstreamId: 'u1')],
        }),
        200,
      );
    });
    await pumpPage(tester, GroupsPage(client: client, onOpenSettings: () {}));
    await tester.tap(find.byKey(const Key('binding-remove-u1')));
    await tester.pump();
    await tester.tap(find.byKey(const Key('binding-save')));
    await tester.pumpAndSettle();
    expect(jsonDecode(requests.last.body), {'bindings': []});
    expect(requests.any((request) => request.method == 'DELETE'), isFalse);
  });

  testWidgets('脏绑定切组必须确认，继续编辑保留草稿', (tester) async {
    final client = fakeClient((request) async {
      if (request.url.path == '/admin/groups') {
        return http.Response(
          jsonEncode({
            'groups': [groupJson(), groupJson(id: 'g2', name: 'backup')],
          }),
          200,
        );
      }
      if (request.url.path == '/admin/upstreams') {
        return http.Response(
          jsonEncode({
            'upstreams': [upstreamJson(id: 'u1', name: 'Alpha')],
          }),
          200,
        );
      }
      return http.Response(
        jsonEncode({
          'bindings': [groupUpstreamBindingJson(upstreamId: 'u1')],
        }),
        200,
      );
    });
    await pumpPage(tester, GroupsPage(client: client, onOpenSettings: () {}));
    await tester.tap(find.byKey(const Key('binding-toggle-u1')));
    await tester.pump();
    await tester.tap(find.text('backup'));
    await tester.pumpAndSettle();
    expect(find.text('有未保存改动'), findsOneWidget);
    await tester.tap(find.text('继续编辑'));
    await tester.pumpAndSettle();
    expect(
      tester.widget<Switch>(find.byKey(const Key('binding-toggle-u1'))).value,
      isFalse,
    );
    await tester.tap(find.text('backup'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('放弃并离开'));
    await tester.pumpAndSettle();
    expect(find.text('backup'), findsWidgets);
  });
}
