import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/api_client.dart';
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/members_editor.dart';

import 'test_support.dart';

List<Member> _members() => [
  Member.fromJson(memberJson(id: 'm1', name: 'Alpha', position: 0)),
  Member.fromJson(memberJson(id: 'm2', name: 'Beta', position: 1)),
];

Future<void> _pump(
  WidgetTester tester,
  ApiClient client, {
  List<Member>? members,
}) => pumpPage(
  tester,
  MembersEditor(
    client: client,
    groupId: 'g1',
    initialMembers: members ?? _members(),
  ),
);

void main() {
  testWidgets('本地移除与放弃不发出逐行请求', (tester) async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      return http.Response('{"members":[]}', 200);
    });
    await _pump(tester, client);

    await tester.tap(find.byTooltip('移除 Member').first);
    await tester.pumpAndSettle();
    expect(requests, isEmpty);
    expect(find.text('Alpha'), findsNothing);
    expect(find.textContaining('有未保存改动'), findsOneWidget);

    await tester.tap(find.text('放弃改动'));
    await tester.pumpAndSettle();
    expect(find.text('Alpha'), findsOneWidget);
    expect(find.textContaining('有未保存改动'), findsNothing);
    expect(requests, isEmpty);
  });

  testWidgets('拖拽只改本地顺序，放弃恢复服务端顺序', (tester) async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      return http.Response('{"members":[]}', 200);
    });
    await _pump(tester, client);

    await tester.drag(
      find.byIcon(Icons.drag_indicator).first,
      const Offset(0, 180),
    );
    await tester.pumpAndSettle();
    expect(requests, isEmpty);
    expect(
      tester.getTopLeft(find.text('Beta')).dy,
      lessThan(tester.getTopLeft(find.text('Alpha')).dy),
    );
    expect(find.textContaining('有未保存改动'), findsOneWidget);

    await tester.tap(find.text('放弃改动'));
    await tester.pumpAndSettle();
    expect(
      tester.getTopLeft(find.text('Alpha')).dy,
      lessThan(tester.getTopLeft(find.text('Beta')).dy),
    );
  });

  testWidgets('保存一次提交完整有序 Member 草稿', (tester) async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      return http.Response(
        jsonEncode({
          'members': [memberJson(id: 'm2', name: 'Beta')],
        }),
        200,
      );
    });
    await _pump(tester, client);

    await tester.tap(find.byTooltip('移除 Member').first);
    await tester.pumpAndSettle();
    await tester.tap(find.text('保存整组'));
    await tester.pumpAndSettle();

    expect(requests, hasLength(1));
    expect(requests.single.method, 'PUT');
    final body = jsonDecode(requests.single.body) as Map<String, dynamic>;
    expect((body['members'] as List).single['id'], 'm2');
    expect((body['members'] as List).single.containsKey('api_key'), isFalse);
    expect(find.textContaining('有未保存改动'), findsNothing);
  });

  testWidgets('旧编辑入口保存时保留 defaults/overrides/strip', (tester) async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      return http.Response(
        jsonEncode({
          'members': [
            memberJson(
              id: 'm1',
              name: 'Alpha changed',
              defaults: const {'temperature': 0.2},
              overrides: const {'stream': true},
              strip: const ['metadata.user_id'],
            ),
          ],
        }),
        200,
      );
    });
    await _pump(
      tester,
      client,
      members: [
        Member.fromJson(
          memberJson(
            id: 'm1',
            name: 'Alpha',
            defaults: const {'temperature': 0.2},
            overrides: const {'stream': true},
            strip: const ['metadata.user_id'],
          ),
        ),
      ],
    );
    await tester.tap(find.byTooltip('编辑 Member'));
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const Key('member-name-field')),
      'Alpha changed',
    );
    await tester.tap(find.text('应用到草稿'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('保存整组'));
    await tester.pumpAndSettle();

    final body = jsonDecode(requests.single.body) as Map<String, dynamic>;
    final member = (body['members'] as List).single;
    expect(member['defaults'], {'temperature': 0.2});
    expect(member['overrides'], {'stream': true});
    expect(member['strip'], ['metadata.user_id']);
    expect(member.containsKey('api_key'), isFalse);
  });

  testWidgets('保存失败保留当前草稿并可重试', (tester) async {
    var calls = 0;
    final client = fakeClient((request) async {
      calls++;
      return http.Response(
        jsonEncode({
          'error': {
            'code': 'invalid_request',
            'message': 'invalid member',
            'retryable': false,
          },
        }),
        400,
      );
    });
    await _pump(tester, client);

    await tester.tap(find.byTooltip('移除 Member').first);
    await tester.pumpAndSettle();
    await tester.tap(find.text('保存整组'));
    await tester.pumpAndSettle();

    expect(calls, 1);
    expect(find.text('Alpha'), findsNothing);
    expect(find.text('Beta'), findsOneWidget);
    expect(find.textContaining('有未保存改动'), findsOneWidget);
    expect(find.textContaining('invalid member'), findsWidgets);
  });

  testWidgets('StyledDropdown 选择三协议且添加仍只是草稿', (tester) async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      return http.Response(
        jsonEncode({
          'members': [
            memberJson(
              id: 'new-id',
              name: 'New endpoint',
              protocol: 'anthropic',
            ),
          ],
        }),
        200,
      );
    });
    await _pump(tester, client, members: const []);

    await tester.tap(find.text('添加 Member'));
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const Key('member-name-field')),
      'New endpoint',
    );
    await tester.tap(find.byKey(const Key('member-protocol-field')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Anthropic Messages'));
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const Key('member-base-url-field')),
      'https://api.example.com',
    );
    await tester.enterText(
      find.byKey(const Key('member-native-model-field')),
      'claude-sonnet',
    );
    await tester.tap(find.text('添加到草稿'));
    await tester.pumpAndSettle();

    expect(requests, isEmpty);
    expect(find.text('New endpoint'), findsOneWidget);
    expect(find.textContaining('Anthropic Messages'), findsOneWidget);

    await tester.tap(find.text('保存整组'));
    await tester.pumpAndSettle();
    final body = jsonDecode(requests.single.body) as Map<String, dynamic>;
    final member = (body['members'] as List).single as Map<String, dynamic>;
    expect(member['protocol'], 'anthropic');
    expect(
      member.containsKey('api_key'),
      isFalse,
      reason: '新无认证成员允许缺省 api_key',
    );
  });

  testWidgets('API Key 默认遮蔽，眼睛切换不改变密钥保留语义', (tester) async {
    final client = fakeClient(
      (_) async => http.Response('{"members":[]}', 200),
    );
    await _pump(tester, client);
    await tester.tap(find.byTooltip('编辑 Member').first);
    await tester.pumpAndSettle();

    final fieldFinder = find.descendant(
      of: find.byKey(const Key('member-api-key-field')),
      matching: find.byType(TextField),
    );
    TextField field() => tester.widget<TextField>(fieldFinder);
    expect(field().obscureText, isTrue);
    expect(field().controller!.text, isEmpty);
    await tester.tap(find.byTooltip('显示 API Key'));
    await tester.pump();
    expect(field().obscureText, isFalse);
  });
}
