import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/api_client.dart';
import 'package:msr_admin/main.dart';
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/groups_page.dart';
import 'package:msr_admin/pages/members_editor.dart';
import 'package:msr_admin/pages/runtime_page.dart';
import 'package:msr_admin/pages/settings_page.dart';
import 'package:msr_admin/settings_store.dart';
import 'package:msr_admin/theme.dart';

import 'test_support.dart';

List<Member> _twoMembers() => [
  Member.fromJson(memberJson(id: 'm1', name: 'Alpha', position: 0)),
  Member.fromJson(
    memberJson(
      id: 'm2',
      name: 'Beta',
      protocol: 'anthropic',
      enabled: false,
      position: 1,
    ),
  ),
];

Map<String, dynamic> _runtime(
  String memberId,
  String memberName, {
  String groupId = 'g1',
  String groupName = 'pool',
  bool enabled = true,
  bool cooling = false,
  bool hasRecord = true,
  int requests = 4,
}) => {
  'member_id': memberId,
  'member_name': memberName,
  'group_id': groupId,
  'group_name': groupName,
  'enabled': enabled,
  'has_record': hasRecord,
  'cooling': cooling,
  if (cooling) 'cooling_until': '2026-11-28T12:30:00Z',
  'consecutive_failures': cooling ? 2 : 0,
  'usage': {
    'input_tokens': 1,
    'output_tokens': 2,
    'cache_read_tokens': 3,
    'request_count': requests,
  },
  if (hasRecord) 'updated_at': '2026-11-28T12:00:00Z',
};

void main() {
  testWidgets('Group 公开名/备注交集搜索不丢当前选中详情', (tester) async {
    final client = fakeClient((request) async {
      if (request.url.path.endsWith('/members')) {
        return http.Response('{"members":[]}', 200);
      }
      return http.Response(
        jsonEncode({
          'groups': [
            groupJson(),
            groupJson(id: 'g2', name: 'backup', note: 'secondary pool'),
          ],
        }),
        200,
      );
    });
    await pumpPage(tester, GroupsPage(client: client, onOpenSettings: () {}));

    await tester.enterText(
      find.byKey(const Key('summary-search-field')),
      'public primary ',
    );
    await tester.pump();
    expect(find.text('public-model'), findsWidgets);
    expect(find.text('backup'), findsNothing);

    await tester.enterText(
      find.byKey(const Key('summary-search-field')),
      'missing ',
    );
    await tester.pump();
    expect(find.textContaining('没有匹配的模型组'), findsOneWidget);
    expect(find.text('public-model'), findsOneWidget);
  });

  testWidgets('Member 过滤禁拖，保存仍包含被过滤隐藏的完整草稿', (tester) async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      return http.Response(
        jsonEncode({
          'members': [
            memberJson(
              id: 'm2',
              name: 'Beta',
              protocol: 'anthropic',
              enabled: false,
            ),
          ],
        }),
        200,
      );
    });
    await pumpPage(
      tester,
      MembersEditor(
        client: client,
        groupId: 'g1',
        initialMembers: _twoMembers(),
      ),
    );

    await tester.tap(find.byKey(const Key('member-protocol-filter')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('OpenAI Chat Completions').last);
    await tester.pumpAndSettle();
    expect(find.text('Alpha'), findsOneWidget);
    expect(find.text('Beta'), findsNothing);
    expect(find.byType(ReorderableDragStartListener), findsNothing);

    await tester.tap(find.byTooltip('移除 Member'));
    await tester.pump();
    await tester.tap(find.text('保存整组'));
    await tester.pumpAndSettle();
    final body = jsonDecode(requests.single.body) as Map<String, dynamic>;
    expect((body['members'] as List).single['id'], 'm2');
  });

  testWidgets('Member 启停过滤只显示匹配项并禁拖', (tester) async {
    final client = fakeClient(
      (_) async => http.Response('{"members":[]}', 200),
    );
    await pumpPage(
      tester,
      MembersEditor(
        client: client,
        groupId: 'g1',
        initialMembers: _twoMembers(),
      ),
    );
    await tester.tap(find.byKey(const Key('member-enabled-filter')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('仅禁用'));
    await tester.pumpAndSettle();
    expect(find.text('Alpha'), findsNothing);
    expect(find.text('Beta'), findsOneWidget);
    expect(find.byType(ReorderableDragStartListener), findsNothing);
  });

  testWidgets('Member 取消编辑必须先确认，继续编辑保留字段', (tester) async {
    final client = fakeClient(
      (_) async => http.Response('{"members":[]}', 200),
    );
    await pumpPage(
      tester,
      MembersEditor(
        client: client,
        groupId: 'g1',
        initialMembers: _twoMembers(),
      ),
    );
    await tester.tap(find.byTooltip('编辑 Member').first);
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const Key('member-name-field')),
      'Alpha changed',
    );
    await tester.tap(find.text('取消'));
    await tester.pumpAndSettle();
    expect(find.text('有未保存改动'), findsOneWidget);
    await tester.tap(find.text('继续编辑'));
    await tester.pumpAndSettle();
    expect(
      tester
          .widget<TextField>(
            find.descendant(
              of: find.byKey(const Key('member-name-field')),
              matching: find.byType(TextField),
            ),
          )
          .controller!
          .text,
      'Alpha changed',
    );
    await tester.tap(find.text('取消'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('放弃并离开'));
    await tester.pumpAndSettle();
    expect(find.text('Alpha'), findsOneWidget);
  });

  testWidgets('已保存 Member 使用稳定 groupID/memberID 打开运行态', (tester) async {
    RuntimeSeed? opened;
    final client = fakeClient(
      (_) async => http.Response('{"members":[]}', 200),
    );
    await pumpPage(
      tester,
      MembersEditor(
        client: client,
        groupId: 'g1',
        initialMembers: [
          ..._twoMembers(),
          Member.fromJson(memberJson(id: '', name: 'Unsaved')),
        ],
        onOpenRuntime: (seed) => opened = seed,
      ),
    );
    expect(find.byTooltip('查看运行态'), findsNWidgets(2));
    expect(find.text('Unsaved'), findsOneWidget);
    await tester.tap(find.byTooltip('查看运行态').first);
    expect(opened?.groupId, 'g1');
    expect(opened?.memberId, 'm1');
  });

  testWidgets('脏 Member 草稿切 Group 时必须确认', (tester) async {
    final client = fakeClient((request) async {
      if (request.url.path.endsWith('/members')) {
        return http.Response('{"members":[]}', 200);
      }
      return http.Response(
        jsonEncode({
          'groups': [
            groupJson(),
            groupJson(id: 'g2', name: 'backup', note: 'secondary'),
          ],
        }),
        200,
      );
    });
    await pumpPage(tester, GroupsPage(client: client, onOpenSettings: () {}));
    await tester.tap(find.text('添加 Member'));
    await tester.pumpAndSettle();
    await tester.enterText(find.byKey(const Key('member-name-field')), 'dirty');
    await tester.tap(find.text('backup'));
    await tester.pumpAndSettle();
    expect(find.text('有未保存改动'), findsOneWidget);
    await tester.tap(find.text('继续编辑'));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('member-name-field')), findsOneWidget);
    await tester.tap(find.text('backup'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('放弃并离开'));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('member-name-field')), findsNothing);
    expect(find.text('backup'), findsWidgets);
  });

  testWidgets('Runtime seed 精确过滤，刷新与重置保留过滤及全量统计', (tester) async {
    var reset = false;
    final seed = ValueNotifier<RuntimeSeed?>(
      const RuntimeSeed(groupId: 'g1', memberId: 'm2'),
    );
    addTearDown(seed.dispose);
    final client = fakeClient((request) async {
      if (request.method == 'DELETE') {
        reset = true;
        return http.Response('', 204);
      }
      return http.Response(
        jsonEncode({
          'runtime': [
            _runtime('m1', 'Primary'),
            _runtime('m2', 'Cooling', cooling: !reset),
            _runtime(
              'm3',
              'Other group',
              groupId: 'g2',
              groupName: 'backup',
              enabled: false,
            ),
          ],
        }),
        200,
      );
    });
    await pumpPage(
      tester,
      RuntimePage(client: client, onOpenSettings: () {}, seed: seed),
    );
    expect(
      find.descendant(
        of: find.byType(DataTable),
        matching: find.text('Cooling'),
      ),
      findsOneWidget,
    );
    expect(find.text('Primary'), findsNothing);
    expect(find.text('Other group'), findsNothing);
    expect(find.text('累计 12 次上游请求'), findsOneWidget);

    await tester.tap(find.text('刷新'));
    await tester.pumpAndSettle();
    expect(
      find.descendant(
        of: find.byType(DataTable),
        matching: find.text('Cooling'),
      ),
      findsOneWidget,
    );
    expect(find.text('Primary'), findsNothing);

    await tester.ensureVisible(find.text('重置'));
    await tester.tap(find.text('重置'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('重置健康状态'));
    await tester.pumpAndSettle();
    expect(find.text('正常'), findsOneWidget);
    expect(find.text('Primary'), findsNothing);
    expect(find.text('累计 12 次上游请求'), findsOneWidget);
  });

  testWidgets('Runtime 状态过滤只改显示，统计仍来自全量数据', (tester) async {
    final client = fakeClient(
      (_) async => http.Response(
        jsonEncode({
          'runtime': [
            _runtime('m1', 'Primary'),
            _runtime('m2', 'Cooling', cooling: true),
            _runtime('m3', 'Disabled', enabled: false),
          ],
        }),
        200,
      ),
    );
    await pumpPage(tester, RuntimePage(client: client, onOpenSettings: () {}));
    await tester.tap(find.byKey(const Key('runtime-status-filter')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('禁用').last);
    await tester.pumpAndSettle();
    expect(find.text('Disabled'), findsOneWidget);
    expect(find.text('Primary'), findsNothing);
    expect(find.text('Cooling'), findsNothing);
    expect(find.text('累计 12 次上游请求'), findsOneWidget);
    expect(find.text('冷却: 1'), findsOneWidget);
  });

  testWidgets('连接更换守卫取消时不保存也不显示成功', (tester) async {
    var saved = false;
    await pumpPage(
      tester,
      SettingsPage(
        initial: const Settings(baseUrl: 'http://relay.test', adminKey: 'old'),
        onSaved: (_) async => saved = true,
        clientFactory: (_) =>
            fakeClient((_) async => http.Response('{"groups":[]}', 200)),
        beforeSave: () async => false,
      ),
    );
    await tester.enterText(
      find.byKey(const Key('settings-base-url-field')),
      'http://new.relay.test',
    );
    await tester.tap(find.text('测试连接并保存'));
    await tester.pumpAndSettle();
    expect(saved, isFalse);
    expect(find.textContaining('已取消更换连接'), findsOneWidget);
    expect(find.textContaining('连接成功'), findsNothing);
    expect(find.text('连接草稿有未保存改动'), findsOneWidget);
  });

  testWidgets('主壳切页保留搜索并在 active 时刷新', (tester) async {
    tester.view.physicalSize = const Size(1400, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    var groupLoads = 0;
    ApiClient factory(Settings settings) => ApiClient(
      baseUrl: settings.baseUrl,
      adminKey: settings.adminKey,
      httpClient: _ShellClient(onGroups: () => groupLoads++, groups: const []),
    );
    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: AdminShell(store: _Store(), clientFactory: factory),
      ),
    );
    await tester.pumpAndSettle();
    expect(groupLoads, 1);
    await tester.enterText(
      find.byKey(const Key('summary-search-field')),
      'keep ',
    );
    await tester.pump();
    await tester.tap(find.text('运行态'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('模型组'));
    await tester.pumpAndSettle();
    expect(find.text('keep'), findsOneWidget);
    expect(groupLoads, greaterThanOrEqualTo(2));
  });

  testWidgets('主壳脏 Member 草稿阻止切页，确认后才离开', (tester) async {
    tester.view.physicalSize = const Size(1400, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    ApiClient factory(Settings settings) => ApiClient(
      baseUrl: settings.baseUrl,
      adminKey: settings.adminKey,
      httpClient: _ShellClient(groups: [groupJson()]),
    );
    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: AdminShell(store: _Store(), clientFactory: factory),
      ),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.text('添加 Member'));
    await tester.pumpAndSettle();
    await tester.enterText(find.byKey(const Key('member-name-field')), 'dirty');
    await tester.tap(find.text('运行态'));
    await tester.pumpAndSettle();
    expect(find.text('有未保存改动'), findsOneWidget);
    expect(find.text('按 Member 查看健康、冷却与累计用量'), findsNothing);
    await tester.tap(find.text('继续编辑'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('运行态'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('放弃并离开'));
    await tester.pumpAndSettle();
    expect(find.text('按 Member 查看健康、冷却与累计用量'), findsOneWidget);
  });
}

class _Store extends SettingsStore {
  @override
  Future<Settings> load() async => const Settings(
    baseUrl: 'http://relay.test',
    adminKey: 'secret-key-123456',
  );

  @override
  Future<void> save(Settings settings) async {}
}

class _ShellClient extends http.BaseClient {
  _ShellClient({required this.groups, this.onGroups});

  final List<Map<String, dynamic>> groups;
  final VoidCallback? onGroups;

  @override
  Future<http.StreamedResponse> send(http.BaseRequest request) async {
    if (request.url.path == '/admin/groups') onGroups?.call();
    final body = switch (request.url.path) {
      '/admin/runtime' => '{"runtime":[]}',
      '/admin/groups' => jsonEncode({'groups': groups}),
      _ when request.url.path.endsWith('/members') => '{"members":[]}',
      _ => '{"groups":[]}',
    };
    return http.StreamedResponse(
      Stream.value(body.codeUnits),
      200,
      headers: {'content-type': 'application/json'},
    );
  }
}
