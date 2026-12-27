import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/api_client.dart';
import 'package:msr_admin/pages/downstream_form.dart';
import 'package:msr_admin/pages/downstreams_page.dart';
import 'package:msr_admin/pages/dry_run_panel.dart';
import 'package:msr_admin/ui/collapsible_section.dart';
import 'package:msr_admin/ui/draft_guard.dart';
import 'package:msr_admin/ui/page_header.dart';

import 'test_support.dart';

Map<String, dynamic> _policyJson({
  String id = 'p1',
  String name = 'Primary pool',
  String note = 'primary policy',
  bool enabled = true,
  String mode = 'round_robin',
  int upstreamCount = 2,
  Map<String, dynamic>? config,
}) => {
  'id': id,
  'name': name,
  'note': note,
  'enabled': enabled,
  'mode': mode,
  'config': ?config,
  'upstreams': const [],
  'upstream_count': upstreamCount,
  'downstream_count': 1,
  'created_at': '2026-11-28T08:00:00Z',
  'updated_at': '2026-11-28T09:00:00Z',
};

Map<String, dynamic> _downstreamJson({
  String id = 'd1',
  String name = 'public-model',
  String note = 'public endpoint',
  bool enabled = true,
  String policyId = 'p1',
  String policyName = 'Primary pool',
  String policyMode = 'round_robin',
  int upstreamCount = 2,
}) => {
  'id': id,
  'name': name,
  'note': note,
  'enabled': enabled,
  'policy_id': policyId,
  'policy': {
    'name': policyName,
    'mode': policyMode,
    'upstream_count': upstreamCount,
  },
  'created_at': '2026-11-28T08:00:00Z',
  'updated_at': '2026-11-28T09:00:00Z',
};

Map<String, dynamic> _selectionJson() => {
  'policy_id': 'p1',
  'policy_name': 'Primary pool',
  'mode': 'round_robin',
  'effective_order': 'round_robin',
  'max_attempts': 0,
  'offset': 8,
  'candidates': [
    {
      'id': 'u1',
      'name': 'Alpha',
      'protocol': 'chat_completions',
      'native_model': 'gpt-4.1',
      'position': 0,
      'policy_id': 'p1',
      'policy_name': 'Primary pool',
      'upstream_position': 0,
    },
  ],
  'excluded': const [],
};

class _Server {
  _Server({
    List<Map<String, dynamic>>? downstreams,
    List<Map<String, dynamic>>? policies,
  }) : downstreams = downstreams ?? [_downstreamJson()],
       policies = policies ?? [_policyJson()];

  List<Map<String, dynamic>> downstreams;
  List<Map<String, dynamic>> policies;
  final requests = <http.Request>[];
  bool failWrites = false;
  String failMessage = 'write rejected';
  Completer<void>? writeGate;
  int dryRunStatus = 200;
  var _generated = 0;

  ApiClient client() => fakeClient(handle);

  Future<http.Response> handle(http.Request request) async {
    requests.add(request);
    if (request.method == 'GET' && request.url.path == '/admin/downstreams') {
      return http.Response(jsonEncode({'downstreams': downstreams}), 200);
    }
    if (request.method == 'GET' && request.url.path == '/admin/policies') {
      return http.Response(jsonEncode({'policies': policies}), 200);
    }
    if (request.method == 'POST' && request.url.path == '/admin/downstreams') {
      if (failWrites) return _rejected();
      if (writeGate != null) await writeGate!.future;
      final write = jsonDecode(request.body) as Map<String, dynamic>;
      final saved = _saved('generated-${++_generated}', write);
      downstreams = [...downstreams, saved];
      return http.Response(jsonEncode(saved), 201);
    }
    if (request.method == 'PUT' &&
        request.url.pathSegments.length == 3 &&
        request.url.pathSegments[0] == 'admin' &&
        request.url.pathSegments[1] == 'downstreams') {
      if (failWrites) return _rejected();
      if (writeGate != null) await writeGate!.future;
      final id = request.url.pathSegments.last;
      final write = jsonDecode(request.body) as Map<String, dynamic>;
      final saved = _saved(id, write);
      downstreams = [
        for (final downstream in downstreams)
          if (downstream['id'] == id) saved else downstream,
      ];
      return http.Response(jsonEncode(saved), 200);
    }
    if (request.method == 'DELETE' &&
        request.url.pathSegments.length == 3 &&
        request.url.pathSegments[0] == 'admin' &&
        request.url.pathSegments[1] == 'downstreams') {
      final id = request.url.pathSegments.last;
      downstreams = [
        for (final downstream in downstreams)
          if (downstream['id'] != id) downstream,
      ];
      return http.Response('', 204);
    }
    if (request.method == 'POST' &&
        request.url.path == '/admin/downstreams/d1/dry-run') {
      if (dryRunStatus != 200) {
        return http.Response(
          jsonEncode({
            'error': {'code': 'preview_failed', 'message': 'preview rejected'},
          }),
          dryRunStatus,
        );
      }
      return http.Response(jsonEncode(_selectionJson()), 200);
    }
    return http.Response('{}', 404);
  }

  Map<String, dynamic> _saved(String id, Map<String, dynamic> write) {
    final policyId = write['policy_id'] as String;
    final policy = policies.firstWhere((policy) => policy['id'] == policyId);
    return _downstreamJson(
      id: id,
      name: write['name'] as String,
      note: write['note'] as String,
      enabled: write['enabled'] as bool,
      policyId: policyId,
      policyName: policy['name'] as String,
      policyMode: policy['mode'] as String,
      upstreamCount: policy['upstream_count'] as int,
    );
  }

  http.Response _rejected() => http.Response(
    jsonEncode({
      'error': {
        'code': 'invalid_request',
        'message': failMessage,
        'field': 'policy_id',
      },
    }),
    400,
  );

  List<http.Request> get writes => requests
      .where((request) => request.method == 'POST' || request.method == 'PUT')
      .toList();

  Map<String, dynamic> writeBody([int index = -1]) =>
      jsonDecode(writes[index < 0 ? writes.length + index : index].body)
          as Map<String, dynamic>;

  int get loadCount => requests
      .where(
        (request) =>
            request.method == 'GET' && request.url.path == '/admin/downstreams',
      )
      .length;
}

Future<void> _pump(
  WidgetTester tester,
  _Server server, {
  DraftGuardRegistry? registry,
}) => pumpPage(
  tester,
  DownstreamsPage(
    client: server.client(),
    onOpenSettings: () {},
    draftRegistry: registry,
  ),
);

Future<void> _enter(WidgetTester tester, Key key, String value) async {
  final finder = find.byKey(key);
  await tester.ensureVisible(finder);
  await tester.enterText(finder, value);
  await tester.pump();
}

void main() {
  testWidgets('单分组新建只提交 DownstreamDraft，不再调用多组绑定接口', (tester) async {
    final server = _Server(
      policies: [
        _policyJson(),
        _policyJson(
          id: 'p2',
          name: 'Backup pool',
          note: 'backup note',
          mode: 'failover',
          upstreamCount: 3,
          config: const {
            'max_attempts': 4,
            'retry_on': ['transport'],
          },
        ),
      ],
    );
    await _pump(tester, server);

    expect(tester.widget<PageHeader>(find.byType(PageHeader)).crumb, isNull);
    expect(find.textContaining('Primary pool'), findsWidgets);
    expect(find.textContaining('分组 Primary pool · 2 个上游模型'), findsOneWidget);
    expect(
      tester.getSize(find.byKey(const Key('downstream-d1'))).height,
      lessThan(80),
    );
    expect(find.text('组绑定'), findsNothing);
    await tester.tap(find.byKey(const Key('downstreams-create')));
    await tester.pumpAndSettle();
    expect(find.byType(CollapsibleSection), findsNWidgets(2));
    expect(find.text('基本信息'), findsOneWidget);
    expect(find.text('出口分组'), findsOneWidget);

    await tester.tap(find.text('创建'));
    await tester.pumpAndSettle();
    expect(find.text('公开模型名不能为空'), findsOneWidget);
    expect(find.text('请选择分组'), findsWidgets);
    await _enter(
      tester,
      const Key('downstream-name-field'),
      'new-public_model-1',
    );
    await _enter(tester, const Key('downstream-note-field'), 'draft note');
    await tester.ensureVisible(
      find.byKey(const Key('downstream-policy-field')),
    );
    await tester.tap(find.byKey(const Key('downstream-policy-field')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Backup pool').last);
    await tester.pumpAndSettle();

    expect(find.text('Backup pool'), findsWidgets);
    expect(find.textContaining('模式 故障转移'), findsOneWidget);
    expect(find.textContaining('3 个上游模型'), findsWidgets);
    expect(find.textContaining('最多 4 次尝试'), findsOneWidget);
    await tester.tap(find.text('创建'));
    await tester.pumpAndSettle();

    expect(server.writes, hasLength(1));
    expect(server.writes.single.method, 'POST');
    expect(server.writes.single.url.path, '/admin/downstreams');
    expect(server.writeBody(), {
      'name': 'new-public_model-1',
      'note': 'draft note',
      'enabled': true,
      'policy_id': 'p2',
      'rpm': 0,
      'max_concurrency': 0,
    });
    expect(
      server.requests.where(
        (request) =>
            request.url.path.contains('/groups') ||
            request.url.path.contains('/bindings'),
      ),
      isEmpty,
    );
    expect(find.text('new-public_model-1'), findsOneWidget);
  });

  testWidgets('公开模型名沿用原字符校验且非法输入不会发请求', (tester) async {
    final server = _Server(
      policies: [
        _policyJson(
          config: const {
            'max_attempts': 0,
            'retry_on': ['transport'],
          },
        ),
      ],
    );
    await _pump(tester, server);
    await tester.tap(find.byTooltip('编辑下游'));
    await tester.pumpAndSettle();
    expect(find.textContaining('全部有效候选'), findsOneWidget);
    await _enter(tester, const Key('downstream-name-field'), 'not valid/name');
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();
    expect(find.text('名称包含不支持的字符'), findsOneWidget);
    expect(server.writes, isEmpty);
  });

  testWidgets('无分组时禁用新建与拷贝并显示先建分组引导', (tester) async {
    final server = _Server(downstreams: const [], policies: const []);
    await _pump(tester, server);
    final create = tester.widget<FilledButton>(
      find.ancestor(of: find.text('新建下游'), matching: find.byType(FilledButton)),
    );
    expect(create.onPressed, isNull);
    expect(find.textContaining('请先到「分组」页创建分组'), findsOneWidget);
    expect(find.textContaining('请先在「分组」页创建分组'), findsOneWidget);
    await tester.tap(find.byKey(const Key('downstreams-create')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('downstream-name-field')), findsNothing);
    expect(server.writes, isEmpty);
  });

  testWidgets('保存失败保留单分组草稿，恢复后可直接重试', (tester) async {
    final server = _Server()..failWrites = true;
    await _pump(tester, server);
    await tester.tap(find.byTooltip('编辑下游'));
    await tester.pumpAndSettle();
    await _enter(tester, const Key('downstream-name-field'), 'unsaved-public');
    await _enter(tester, const Key('downstream-note-field'), 'unsaved note');
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('downstream-name-field')), findsOneWidget);
    expect(find.text('unsaved-public'), findsWidgets);
    expect(find.textContaining('policy_id：write rejected'), findsWidgets);
    expect(server.writes, hasLength(1));

    server.failWrites = false;
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();
    expect(server.writes, hasLength(2));
    expect(server.writeBody()['name'], 'unsaved-public');
    expect(server.writeBody()['note'], 'unsaved note');
    expect(server.writeBody()['policy_id'], 'p1');
    expect(find.byKey(const Key('downstream-name-field')), findsNothing);
    expect(find.text('unsaved-public'), findsWidgets);
  });

  test('policyFieldErrorLabel 已知 policy_id 英文错误映射中文，未知文案透传', () {
    expect(policyFieldErrorLabel('policy_id is required'), '请选择要绑定的分组');
    expect(
      policyFieldErrorLabel('policy does not exist'),
      '所选分组不存在（可能已被删除），请重新选择分组',
    );
    expect(
      policyFieldErrorLabel(
        'cannot enable a downstream bound to a disabled policy',
      ),
      '所选分组已停用：请先启用该分组、改用其他分组，或先停用本下游后再保存',
    );
    expect(policyFieldErrorLabel('write rejected'), 'write rejected');
  });

  testWidgets('服务端停用分组拒绝时内联展示中文可执行说明', (tester) async {
    final server = _Server()
      ..failWrites = true
      ..failMessage = 'cannot enable a downstream bound to a disabled policy';
    await _pump(tester, server);
    await tester.tap(find.byTooltip('编辑下游'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();

    expect(find.text('所选分组已停用：请先启用该分组、改用其他分组，或先停用本下游后再保存'), findsOneWidget);
    expect(
      find.text('cannot enable a downstream bound to a disabled policy'),
      findsNothing,
    );
    expect(server.writes, hasLength(1));
  });

  testWidgets('DraftGuard 注册 downstreams，active 刷新不覆盖脏草稿', (tester) async {
    final registry = DraftGuardRegistry();
    final server = _Server();
    var active = false;
    late StateSetter setHostState;
    await pumpPage(
      tester,
      StatefulBuilder(
        builder: (context, setState) {
          setHostState = setState;
          return DownstreamsPage(
            client: server.client(),
            onOpenSettings: () {},
            active: active,
            draftRegistry: registry,
          );
        },
      ),
    );
    setHostState(() => active = true);
    await tester.pumpAndSettle();
    await tester.tap(find.byTooltip('编辑下游'));
    await tester.pumpAndSettle();
    await _enter(
      tester,
      const Key('downstream-name-field'),
      'dirty downstream',
    );

    final leave = registry.confirmLeave('downstreams', '切换页面');
    await tester.pumpAndSettle();
    expect(find.text('有未保存改动'), findsOneWidget);
    await tester.tap(find.text('继续编辑'));
    await tester.pumpAndSettle();
    expect(await leave, isFalse);

    final before = server.loadCount;
    setHostState(() => active = false);
    await tester.pump();
    setHostState(() => active = true);
    await tester.pumpAndSettle();
    expect(server.loadCount, before);
    expect(find.text('dirty downstream'), findsWidgets);

    final discard = registry.confirmLeave('downstreams', '切换页面');
    await tester.pumpAndSettle();
    await tester.tap(find.text('放弃并离开'));
    await tester.pumpAndSettle();
    expect(await discard, isTrue);
    expect(find.byKey(const Key('downstream-name-field')), findsNothing);
  });

  testWidgets('卡片展开 dry-run，启停使用同一 policy_id 写契约', (tester) async {
    final server = _Server();
    await _pump(tester, server);
    await tester.tap(find.byTooltip('路由 dry-run'));
    await tester.pumpAndSettle();
    expect(find.byType(DryRunPanel), findsOneWidget);
    await tester.ensureVisible(find.byKey(const Key('dry-run-run')));
    await tester.tap(find.byKey(const Key('dry-run-run')));
    await tester.pumpAndSettle();
    expect(find.textContaining('分组 Primary pool'), findsWidgets);
    expect(find.textContaining('本次偏移'), findsOneWidget);
    expect(
      server.requests
          .singleWhere((request) => request.url.path.endsWith('/dry-run'))
          .body,
      '{"protocol":"chat_completions"}',
    );

    await tester.ensureVisible(find.byKey(const Key('downstream-toggle-d1')));
    await tester.tap(find.byKey(const Key('downstream-toggle-d1')));
    await tester.pumpAndSettle();
    final toggle = server.writes.singleWhere(
      (request) => request.method == 'PUT',
    );
    expect(toggle.method, 'PUT');
    expect(toggle.url.path, '/admin/downstreams/d1');
    expect(server.writeBody(), {
      'name': 'public-model',
      'note': 'public endpoint',
      'enabled': false,
      'policy_id': 'p1',
      'rpm': 0,
      'max_concurrency': 0,
    });
    expect(
      tester
          .widget<Switch>(find.byKey(const Key('downstream-toggle-d1')))
          .value,
      isFalse,
    );
  });

  testWidgets('最小窗口卡片、dry-run 与内联表单操作均可访问且无溢出', (tester) async {
    final server = _Server();
    await _pump(tester, server);
    tester.view.physicalSize = const Size(900, 600);
    tester.view.devicePixelRatio = 1;
    await tester.pumpAndSettle();

    await tester.tap(find.byTooltip('路由 dry-run'));
    await tester.pumpAndSettle();
    await tester.ensureVisible(find.byKey(const Key('dry-run-run')));
    await tester.tap(find.byKey(const Key('dry-run-run')));
    await tester.pumpAndSettle();
    expect(find.text('候选顺序'), findsOneWidget);
    expect(tester.takeException(), isNull);

    await tester.pumpWidget(const SizedBox());
    await tester.pumpAndSettle();
    await _pump(tester, server);
    tester.view.physicalSize = const Size(900, 600);
    await tester.pumpAndSettle();
    await tester.ensureVisible(find.byIcon(Icons.edit_outlined));
    await tester.tap(find.byIcon(Icons.edit_outlined));
    await tester.pumpAndSettle();
    expect(find.byType(CollapsibleSection), findsNWidgets(2));
    await tester.ensureVisible(
      find.byKey(const Key('downstream-policy-field')),
    );
    expect(find.text('保存'), findsOneWidget);
    await tester.ensureVisible(find.text('保存'));
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();
    expect(
      server.writes.singleWhere((request) => request.method == 'PUT').method,
      'PUT',
    );
    expect(tester.takeException(), isNull);
  });

  testWidgets('保存请求飞行中锁定名称备注与分组输入', (tester) async {
    final server = _Server();
    await _pump(tester, server);
    await tester.tap(find.byTooltip('编辑下游'));
    await tester.pumpAndSettle();
    await _enter(tester, const Key('downstream-name-field'), 'before-save');
    server.writeGate = Completer<void>();
    await tester.tap(find.text('保存'));
    await tester.pump();
    await tester.enterText(
      find.byKey(const Key('downstream-name-field')),
      'late-edit-must-not-stick',
    );
    expect(
      tester
          .widget<TextField>(
            find.descendant(
              of: find.byKey(const Key('downstream-name-field')),
              matching: find.byType(TextField),
            ),
          )
          .controller!
          .text,
      'before-save',
    );
    server.writeGate!.complete();
    await tester.pumpAndSettle();
    expect(server.writeBody()['name'], 'before-save');
    expect(find.text('before-save'), findsOneWidget);
    expect(find.text('late-edit-must-not-stick'), findsNothing);
  });
}
