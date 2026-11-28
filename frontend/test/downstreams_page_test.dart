import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/pages/downstreams_page.dart';

import 'test_support.dart';

void main() {
  testWidgets('下游页动态绑定多个组并保存顺序与启停', (tester) async {
    final groups = [
      groupJson(id: 'g1', name: 'Primary'),
      groupJson(id: 'g2', name: 'Backup'),
    ];
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      if (request.url.path == '/admin/downstreams') {
        return http.Response(
          jsonEncode({
            'downstreams': [downstreamJson()],
          }),
          200,
        );
      }
      if (request.url.path == '/admin/groups') {
        return http.Response(jsonEncode({'groups': groups}), 200);
      }
      if (request.url.path == '/admin/downstreams/d1/groups') {
        if (request.method == 'PUT') {
          final body = jsonDecode(request.body) as Map<String, dynamic>;
          final input = (body['bindings'] as List).cast<Map<String, dynamic>>();
          return http.Response(
            jsonEncode({
              'bindings': [
                for (var index = 0; index < input.length; index++)
                  downstreamGroupBindingJson(
                    groupId: input[index]['group_id'] as String,
                    enabled: input[index]['enabled'] as bool,
                    position: index,
                    group: groups.firstWhere(
                      (group) => group['id'] == input[index]['group_id'],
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
              downstreamGroupBindingJson(groupId: 'g1', group: groups[0]),
            ],
          }),
          200,
        );
      }
      return http.Response('{}', 404);
    });
    await pumpPage(
      tester,
      DownstreamsPage(client: client, onOpenSettings: () {}),
    );
    await tester.tap(find.byKey(const Key('binding-add-option')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Backup').last);
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('binding-add')));
    await tester.pump();
    await tester.tap(find.byKey(const Key('binding-up-g2')));
    await tester.pump();
    await tester.tap(find.byKey(const Key('binding-toggle-g1')));
    await tester.pump();
    await tester.tap(find.byKey(const Key('binding-save')));
    await tester.pumpAndSettle();
    final put = requests.lastWhere((request) => request.method == 'PUT');
    expect(put.url.path, '/admin/downstreams/d1/groups');
    expect(jsonDecode(put.body), {
      'bindings': [
        {'group_id': 'g2', 'enabled': true},
        {'group_id': 'g1', 'enabled': false},
      ],
    });
    expect(requests.any((request) => request.method == 'DELETE'), isFalse);
    expect(find.text('下游—组绑定已保存'), findsOneWidget);
  });

  testWidgets('下游公开名仍执行模型名字符校验', (tester) async {
    final client = fakeClient((request) async {
      if (request.url.path == '/admin/downstreams') {
        return http.Response(
          jsonEncode({
            'downstreams': [downstreamJson()],
          }),
          200,
        );
      }
      if (request.url.path == '/admin/groups') {
        return http.Response('{"groups":[]}', 200);
      }
      return http.Response('{"bindings":[]}', 200);
    });
    await pumpPage(
      tester,
      DownstreamsPage(client: client, onOpenSettings: () {}),
    );
    await tester.tap(find.text('编辑'));
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const Key('downstream-name-field')),
      'not valid/name',
    );
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();
    expect(find.text('名称包含不支持的字符'), findsOneWidget);
  });

  testWidgets('小窗口展开 dry-run 不压缩绑定行', (tester) async {
    final client = fakeClient((request) async {
      if (request.url.path == '/admin/downstreams') {
        return http.Response(
          jsonEncode({
            'downstreams': [downstreamJson()],
          }),
          200,
        );
      }
      if (request.url.path == '/admin/groups') {
        return http.Response(
          jsonEncode({
            'groups': [groupJson()],
          }),
          200,
        );
      }
      return http.Response(
        jsonEncode({
          'bindings': [downstreamGroupBindingJson(groupId: 'g1')],
        }),
        200,
      );
    });
    await pumpPage(
      tester,
      DownstreamsPage(client: client, onOpenSettings: () {}),
    );
    tester.view.physicalSize = const Size(1212, 768);
    await tester.pump();
    final before = tester.getSize(find.byKey(const ValueKey('binding-g1')));
    await tester.ensureVisible(find.text('路由 dry-run'));
    await tester.tap(find.text('路由 dry-run'));
    await tester.pumpAndSettle();
    final after = tester.getSize(find.byKey(const ValueKey('binding-g1')));
    expect(before.height, greaterThan(40));
    expect(after.height, before.height);
    expect(tester.takeException(), isNull);
  });
}
