import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/api_client.dart';
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/upstreams_page.dart';
import 'package:msr_admin/ui/collapsible_section.dart';
import 'package:msr_admin/ui/draft_guard.dart';
import 'package:msr_admin/ui/logo_picker.dart';
import 'package:msr_admin/ui/upstream_avatar.dart';

import 'test_support.dart';

const _pngBase64 =
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=';

Map<String, dynamic> _upstreamJson({
  required String id,
  String? name,
  String protocol = 'openai_chat',
  String? baseUrl,
  String? nativeModel,
  bool apiKeyConfigured = true,
  bool enabled = true,
  Map<String, dynamic> headers = const {'X-Region': 'cn'},
  Map<String, dynamic> defaults = const {},
  Map<String, dynamic> overrides = const {},
  List<String> strip = const [],
  Map<String, dynamic>? logo,
}) => {
  'id': id,
  'name': name ?? id,
  'protocol': protocol,
  'base_url': baseUrl ?? 'https://$id.example.com',
  'api_key_configured': apiKeyConfigured,
  'native_model': nativeModel ?? 'native-$id',
  'headers': headers,
  'defaults': defaults,
  'overrides': overrides,
  'strip': strip,
  'enabled': enabled,
  'logo': ?logo,
  'created_at': '2026-11-28T08:00:00Z',
  'updated_at': '2026-11-28T09:00:00Z',
};

class _Server {
  _Server({List<Map<String, dynamic>>? upstreams})
    : upstreams = upstreams ?? [_upstreamJson(id: 'm1', name: 'Alpha')];

  List<Map<String, dynamic>> upstreams;
  final requests = <http.Request>[];
  bool failWrites = false;
  Completer<void>? writeGate;
  var _generated = 0;

  ApiClient client() => fakeClient(handle);

  Map<String, dynamic> _saved(String id, Map<String, dynamic> write) {
    final apiKeyConfigured = (write['api_key'] as String).isNotEmpty;
    return _upstreamJson(
      id: id,
      name: write['name'] as String,
      protocol: write['protocol'] as String,
      baseUrl: write['base_url'] as String,
      nativeModel: write['native_model'] as String,
      apiKeyConfigured: apiKeyConfigured,
      enabled: write['enabled'] as bool,
      headers: Map<String, dynamic>.from(write['headers'] as Map),
      defaults: Map<String, dynamic>.from(write['defaults'] as Map),
      overrides: Map<String, dynamic>.from(write['overrides'] as Map),
      strip: List<String>.from(write['strip'] as List),
      logo: Map<String, dynamic>.from(write['logo'] as Map),
    );
  }

  Future<http.Response> handle(http.Request request) async {
    requests.add(request);
    if (request.method == 'GET' && request.url.path == '/admin/upstreams') {
      return http.Response(jsonEncode({'upstreams': upstreams}), 200);
    }
    if (request.method == 'POST' && request.url.path == '/admin/upstreams') {
      if (failWrites) return _rejected();
      if (writeGate != null) await writeGate!.future;
      final write = jsonDecode(request.body) as Map<String, dynamic>;
      final saved = _saved('generated-${++_generated}', write);
      upstreams = [...upstreams, saved];
      return http.Response(jsonEncode(saved), 201);
    }
    if (request.method == 'PATCH' &&
        request.url.pathSegments.length == 4 &&
        request.url.pathSegments[0] == 'admin' &&
        request.url.pathSegments[1] == 'upstreams' &&
        request.url.pathSegments[3] == 'enabled') {
      if (failWrites) return _rejected();
      final id = request.url.pathSegments[2];
      final write = jsonDecode(request.body) as Map<String, dynamic>;
      final previous = upstreams
          .where((upstream) => upstream['id'] == id)
          .firstOrNull;
      if (previous == null) return http.Response('{}', 404);
      final saved = {...previous, 'enabled': write['enabled']};
      upstreams = [
        for (final upstream in upstreams)
          if (upstream['id'] == id) saved else upstream,
      ];
      return http.Response(jsonEncode(saved), 200);
    }
    if (request.method == 'PUT' &&
        request.url.pathSegments.length == 3 &&
        request.url.pathSegments[0] == 'admin' &&
        request.url.pathSegments[1] == 'upstreams') {
      if (failWrites) return _rejected();
      if (writeGate != null) await writeGate!.future;
      final id = request.url.pathSegments.last;
      final write = jsonDecode(request.body) as Map<String, dynamic>;
      final previous = upstreams
          .where((upstream) => upstream['id'] == id)
          .firstOrNull;
      if (previous == null) return http.Response('{}', 404);
      final saved = _saved(id, write);
      upstreams = [
        for (final upstream in upstreams)
          if (upstream['id'] == id) saved else upstream,
      ];
      return http.Response(jsonEncode(saved), 200);
    }
    if (request.method == 'DELETE' &&
        request.url.pathSegments.length == 3 &&
        request.url.pathSegments[0] == 'admin' &&
        request.url.pathSegments[1] == 'upstreams') {
      if (failWrites) return _rejected();
      final id = request.url.pathSegments.last;
      upstreams = [
        for (final upstream in upstreams)
          if (upstream['id'] != id) upstream,
      ];
      return http.Response('', 204);
    }
    return http.Response('{}', 404);
  }

  http.Response _rejected() => http.Response(
    jsonEncode({
      'error': {
        'code': 'invalid_request',
        'message': 'write rejected',
        'retryable': false,
      },
    }),
    400,
  );

  List<http.Request> get writes => requests
      .where(
        (request) => const {'POST', 'PUT', 'PATCH'}.contains(request.method),
      )
      .toList();

  Map<String, dynamic> writeBody([int index = -1]) =>
      jsonDecode(writes[index < 0 ? writes.length + index : index].body)
          as Map<String, dynamic>;
}

Future<void> _pump(
  WidgetTester tester,
  _Server server, {
  DraftGuardRegistry? registry,
  ValueChanged<RuntimeSeed>? onOpenRuntime,
}) => pumpPage(
  tester,
  UpstreamsPage(
    client: server.client(),
    onOpenSettings: () {},
    onOpenRuntime: onOpenRuntime,
    draftRegistry: registry,
  ),
);

Finder _jsonInput(Key key) =>
    find.descendant(of: find.byKey(key), matching: find.byType(TextField));

Future<void> _enter(WidgetTester tester, Finder finder, String value) async {
  await tester.ensureVisible(finder);
  await tester.enterText(finder, value);
  await tester.pump();
}

Future<void> _openCreate(WidgetTester tester) async {
  await tester.tap(find.byKey(const Key('upstreams-create')));
  await tester.pumpAndSettle();
}

Future<void> _fillRequired(
  WidgetTester tester,
  String name, {
  String? apiKey = 'test-secret',
}) async {
  await _enter(tester, find.byKey(const Key('upstream-name-field')), name);
  await _enter(
    tester,
    find.byKey(const Key('upstream-base-url-field')),
    'https://new.example.com/v1',
  );
  await _enter(
    tester,
    find.byKey(const Key('upstream-native-model-field')),
    'gpt-new',
  );
  if (apiKey != null) {
    await _enter(
      tester,
      find.byKey(const Key('upstream-api-key-field')),
      apiKey,
    );
  }
}

Future<void> _expandSection(WidgetTester tester, String title) async {
  await tester.ensureVisible(find.text(title));
  await tester.tap(find.text(title));
  await tester.pumpAndSettle();
}

void main() {
  testWidgets('空列表无需 Group 即可新建，独立 POST 携带全部参数契约', (tester) async {
    final server = _Server(upstreams: const []);
    await _pump(tester, server);
    expect(find.text('还没有上游，点击右上角新建完整端点。'), findsOneWidget);
    expect(
      server.requests.where((request) => request.url.path.contains('/groups')),
      isEmpty,
    );

    await _openCreate(tester);
    expect(find.byKey(const Key('upstream-group-field')), findsNothing);
    expect(find.text('API Key'), findsOneWidget);
    expect(find.text('API Key（必填）'), findsNothing);
    await _fillRequired(tester, 'New endpoint', apiKey: null);

    await tester.tap(find.text('创建'));
    await tester.pumpAndSettle();
    expect(server.writes, isEmpty);
    expect(find.text('此项不能为空'), findsOneWidget);
    await _enter(
      tester,
      find.byKey(const Key('upstream-api-key-field')),
      '  \t  ',
    );
    await tester.tap(find.text('创建'));
    await tester.pumpAndSettle();
    expect(server.writes, isEmpty);

    await _enter(
      tester,
      find.byKey(const Key('upstream-api-key-field')),
      '  create-secret  ',
    );
    await _expandSection(tester, '自定义 headers');
    await _expandSection(tester, '附加参数');
    await _expandSection(tester, '清除配置');
    await _enter(
      tester,
      _jsonInput(const Key('upstream-headers-field')),
      '{"X-Region":"eu"}',
    );
    await _enter(
      tester,
      _jsonInput(const Key('upstream-defaults-field')),
      '{"temperature":0.2}',
    );
    await _enter(
      tester,
      _jsonInput(const Key('upstream-overrides-field')),
      '{"stream":true}',
    );
    await tester.ensureVisible(find.byKey(const Key('upstream-strip-add')));
    await tester.tap(find.byKey(const Key('upstream-strip-add')));
    await tester.pump();
    await _enter(tester, find.byType(TextFormField).last, 'metadata.user_id');
    await tester.tap(find.text('创建'));
    await tester.pumpAndSettle();

    expect(server.writes, hasLength(1));
    expect(server.writes.single.method, 'POST');
    expect(server.writes.single.url.path, '/admin/upstreams');
    final created = server.writeBody();
    expect(created['name'], 'New endpoint');
    expect(created.containsKey('id'), isFalse);
    expect(created.containsKey('group_id'), isFalse);
    expect(created['api_key'], 'create-secret');
    expect(created['logo'], {'kind': 'default'});
    expect(created['headers'], {'X-Region': 'eu'});
    expect(created['defaults'], {'temperature': 0.2});
    expect(created['overrides'], {'stream': true});
    expect(created['strip'], ['metadata.user_id']);
    expect(find.text('New endpoint'), findsOneWidget);
  });

  testWidgets('Logo 选择即时更新表单与列表头像，并随创建请求保存', (tester) async {
    final server = _Server(upstreams: const []);
    await _pump(tester, server);
    await _openCreate(tester);

    expect(
      tester
          .widget<UpstreamAvatar>(
            find.byKey(const Key('upstream-form-avatar')),
          )
          .logo
          .kind,
      'default',
    );
    expect(find.byType(LogoPicker), findsOneWidget);
    for (final vendor in logoVendors) {
      expect(find.byKey(Key('logo-vendor-$vendor')), findsOneWidget);
    }

    await tester.ensureVisible(find.byKey(const Key('logo-vendor-deepseek')));
    await tester.tap(find.byKey(const Key('logo-vendor-deepseek')));
    await tester.pumpAndSettle();
    const selectedLogo = Logo(kind: 'builtin', vendor: 'deepseek');
    expect(
      tester
          .widget<UpstreamAvatar>(
            find.byKey(const Key('upstream-form-avatar')),
          )
          .logo,
      selectedLogo,
    );
    expect(
      tester
          .widget<UpstreamAvatar>(find.byKey(const Key('logo-picker-preview')))
          .logo,
      selectedLogo,
    );
    final selectedDecoration =
        tester
                .widget<AnimatedContainer>(
                  find.byKey(const Key('logo-vendor-deepseek')),
                )
                .decoration
            as BoxDecoration;
    expect((selectedDecoration.border! as Border).top.width, 2);

    await _fillRequired(tester, 'Logo endpoint');
    await tester.tap(find.text('创建'));
    await tester.pumpAndSettle();

    expect(server.writeBody()['logo'], {
      'kind': 'builtin',
      'vendor': 'deepseek',
    });
    expect(find.text('Logo endpoint'), findsOneWidget);
    expect(
      tester.widget<UpstreamAvatar>(find.byType(UpstreamAvatar)).logo,
      selectedLogo,
    );
  });

  testWidgets('模型配置采用 Upstream 分区布局，折叠保留输入草稿', (tester) async {
    final server = _Server();
    await _pump(tester, server);
    await tester.tap(find.byTooltip('编辑上游'));
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('upstream-form-avatar')), findsOneWidget);
    expect(find.byType(LogoPicker), findsOneWidget);
    expect(find.byType(CollapsibleSection), findsNWidgets(4));
    expect(find.text('基本信息'), findsOneWidget);
    expect(find.text('自定义 headers'), findsOneWidget);
    expect(find.text('附加参数'), findsOneWidget);
    expect(find.text('清除配置'), findsOneWidget);
    expect(find.byKey(const Key('upstream-group-field')), findsNothing);
    expect(find.byKey(const Key('upstream-enabled-field')), findsNothing);
    expect(find.text('模型组'), findsNothing);

    await _enter(
      tester,
      find.byKey(const Key('upstream-name-field')),
      'Draft retained',
    );
    await tester.ensureVisible(find.text('基本信息'));
    await tester.tap(find.text('基本信息'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('基本信息'));
    await tester.pumpAndSettle();
    expect(
      tester
          .widget<TextField>(
            find.descendant(
              of: find.byKey(const Key('upstream-name-field')),
              matching: find.byType(TextField),
            ),
          )
          .controller!
          .text,
      'Draft retained',
    );
  });

  testWidgets('编辑不回显密钥，空白拦截后 PUT 当前上游与完整参数', (tester) async {
    final server = _Server(
      upstreams: [
        _upstreamJson(
          id: 'm1',
          name: 'Alpha',
          defaults: const {'temperature': 0.1},
          overrides: const {'stream': false},
          strip: const ['metadata.user_id'],
          logo: const {'kind': 'builtin', 'vendor': 'openai'},
        ),
        _upstreamJson(id: 'm2', name: 'Beta'),
      ],
    );
    await _pump(tester, server);
    await tester.tap(find.byTooltip('编辑上游').first);
    await tester.pumpAndSettle();

    expect(
      tester
          .widget<UpstreamAvatar>(
            find.byKey(const Key('upstream-form-avatar')),
          )
          .logo,
      const Logo(kind: 'builtin', vendor: 'openai'),
    );
    final keyInput = find.descendant(
      of: find.byKey(const Key('upstream-api-key-field')),
      matching: find.byType(TextField),
    );
    expect(tester.widget<TextField>(keyInput).controller!.text, isEmpty);
    expect(find.byKey(const Key('upstream-clear-key')), findsNothing);
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();
    expect(server.writes, isEmpty);
    expect(find.text('此项不能为空'), findsOneWidget);
    await _enter(
      tester,
      find.byKey(const Key('upstream-api-key-field')),
      '   ',
    );
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();
    expect(server.writes, isEmpty);

    await _enter(
      tester,
      find.byKey(const Key('upstream-api-key-field')),
      '  replacement-secret  ',
    );
    await _enter(
      tester,
      find.byKey(const Key('upstream-name-field')),
      'Alpha changed',
    );
    await _enter(
      tester,
      _jsonInput(const Key('upstream-defaults-field')),
      '{"temperature":0.8}',
    );
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();

    expect(server.writes, hasLength(1));
    expect(server.writes.single.method, 'PUT');
    expect(server.writes.single.url.path, '/admin/upstreams/m1');
    final saved = server.writeBody();
    expect(saved['id'], 'm1');
    expect(saved.containsKey('group_id'), isFalse);
    expect(saved['api_key'], 'replacement-secret');
    expect(saved['logo'], {'kind': 'builtin', 'vendor': 'openai'});
    expect(saved['defaults'], {'temperature': 0.8});
    expect(saved['overrides'], {'stream': false});
    expect(saved['strip'], ['metadata.user_id']);
    expect(server.upstreams[1]['name'], 'Beta');
    expect(find.text('Alpha changed'), findsOneWidget);
  });

  testWidgets('保存失败保留内联表单和输入，修复后可直接重试', (tester) async {
    final server = _Server()..failWrites = true;
    await _pump(tester, server);
    await tester.tap(find.byTooltip('编辑上游'));
    await tester.pumpAndSettle();
    await _enter(
      tester,
      find.byKey(const Key('upstream-name-field')),
      'Unsaved alpha',
    );
    await _enter(
      tester,
      find.byKey(const Key('upstream-api-key-field')),
      'retry-secret',
    );
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();

    expect(find.text('Unsaved alpha'), findsOneWidget);
    expect(find.textContaining('write rejected'), findsWidgets);
    expect(
      tester
          .widget<TextField>(
            find.descendant(
              of: find.byKey(const Key('upstream-name-field')),
              matching: find.byType(TextField),
            ),
          )
          .controller!
          .text,
      'Unsaved alpha',
    );
    expect(
      tester
          .widget<TextField>(
            find.descendant(
              of: find.byKey(const Key('upstream-api-key-field')),
              matching: find.byType(TextField),
            ),
          )
          .controller!
          .text,
      'retry-secret',
    );

    server.failWrites = false;
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();
    expect(server.writes, hasLength(2));
    expect(server.writes.every((request) => request.method == 'PUT'), isTrue);
    expect(server.writeBody(0)['api_key'], 'retry-secret');
    expect(server.writeBody(1)['api_key'], 'retry-secret');
    expect(find.byKey(const Key('upstream-name-field')), findsNothing);
    expect(find.text('Unsaved alpha'), findsOneWidget);
  });

  testWidgets('拷贝从空密钥开始，必填且不携带来源 id 或绑定', (tester) async {
    final server = _Server(
      upstreams: [
        _upstreamJson(
          id: 'm1',
          name: 'Alpha',
          apiKeyConfigured: true,
          logo: const {
            'kind': 'custom',
            'data': _pngBase64,
            'mime': 'image/png',
          },
        ),
      ],
    );
    await _pump(tester, server);
    await tester.tap(find.byTooltip('拷贝创建'));
    await tester.pumpAndSettle();

    expect(
      tester
          .widget<UpstreamAvatar>(
            find.byKey(const Key('upstream-form-avatar')),
          )
          .logo,
      const Logo(kind: 'custom', data: _pngBase64, mime: 'image/png'),
    );
    expect(find.byKey(const Key('upstream-clear-key')), findsNothing);
    expect(find.byKey(const Key('upstream-group-field')), findsNothing);
    expect(
      tester
          .widget<TextField>(
            find.descendant(
              of: find.byKey(const Key('upstream-api-key-field')),
              matching: find.byType(TextField),
            ),
          )
          .controller!
          .text,
      isEmpty,
    );
    await tester.tap(find.text('创建'));
    await tester.pumpAndSettle();
    expect(server.writes, isEmpty);
    expect(find.text('此项不能为空'), findsOneWidget);
    await _enter(
      tester,
      find.byKey(const Key('upstream-api-key-field')),
      ' \t ',
    );
    await tester.tap(find.text('创建'));
    await tester.pumpAndSettle();
    expect(server.writes, isEmpty);

    await _enter(
      tester,
      find.byKey(const Key('upstream-api-key-field')),
      'copy-secret',
    );
    await tester.tap(find.text('创建'));
    await tester.pumpAndSettle();

    expect(server.writes.single.method, 'POST');
    expect(server.writes.single.url.path, '/admin/upstreams');
    final copied = server.writeBody();
    expect(copied['name'], 'Alpha-copy');
    expect(copied.containsKey('id'), isFalse);
    expect(copied.containsKey('group_id'), isFalse);
    expect(copied['api_key'], 'copy-secret');
    expect(copied['logo'], {
      'kind': 'custom',
      'data': _pngBase64,
      'mime': 'image/png',
    });
    expect(copied['native_model'], 'native-m1');
    expect(copied['headers'], {'X-Region': 'cn'});
  });

  testWidgets('API Key 默认遮蔽并可通过眼睛按钮切换显示', (tester) async {
    final server = _Server();
    await _pump(tester, server);
    await tester.tap(find.byTooltip('编辑上游'));
    await tester.pumpAndSettle();
    final input = find.descendant(
      of: find.byKey(const Key('upstream-api-key-field')),
      matching: find.byType(TextField),
    );

    expect(tester.widget<TextField>(input).obscureText, isTrue);
    await tester.ensureVisible(find.byTooltip('显示 API Key'));
    await tester.tap(find.byTooltip('显示 API Key'));
    await tester.pump();
    expect(tester.widget<TextField>(input).obscureText, isFalse);
    await tester.ensureVisible(find.byTooltip('隐藏 API Key'));
    await tester.tap(find.byTooltip('隐藏 API Key'));
    await tester.pump();
    expect(tester.widget<TextField>(input).obscureText, isTrue);
    expect(server.writes, isEmpty);
  });

  testWidgets('启停使用独立 PATCH 且不携带密钥，删除仍使用 DELETE', (tester) async {
    RuntimeSeed? opened;
    final server = _Server(
      upstreams: [
        _upstreamJson(id: 'm1', name: 'Alpha'),
        _upstreamJson(id: 'm2', name: 'Beta'),
      ],
    );
    await _pump(tester, server, onOpenRuntime: (seed) => opened = seed);

    await tester.tap(find.byTooltip('查看运行态').first);
    expect(opened?.upstreamId, 'm1');

    await tester.tap(find.byKey(const Key('upstream-toggle-m1')));
    await tester.pumpAndSettle();
    expect(server.writes.single.method, 'PATCH');
    expect(server.writes.single.url.path, '/admin/upstreams/m1/enabled');
    expect(server.writeBody(), {'enabled': false});
    expect(server.writeBody().containsKey('api_key'), isFalse);
    expect(server.upstreams[0]['enabled'], isFalse);
    expect(server.upstreams[1]['name'], 'Beta');

    await tester.tap(find.byKey(const Key('upstream-toggle-m1')));
    await tester.pumpAndSettle();
    expect(server.writes, hasLength(2));
    expect(server.writes.last.method, 'PATCH');
    expect(server.writes.last.url.path, '/admin/upstreams/m1/enabled');
    expect(server.writeBody(), {'enabled': true});
    expect(server.upstreams[0]['enabled'], isTrue);

    await tester.tap(find.byTooltip('删除上游').first);
    await tester.pumpAndSettle();
    expect(find.textContaining('所有策略绑定和运行态'), findsOneWidget);
    await tester.tap(find.text('确认删除'));
    await tester.pumpAndSettle();
    final deletes = server.requests
        .where((request) => request.method == 'DELETE')
        .toList();
    expect(deletes.single.url.path, '/admin/upstreams/m1');
    expect(server.writes, hasLength(2));
    expect(
      server.requests.where((request) => request.url.path.contains('/groups')),
      isEmpty,
    );
    expect(find.text('Alpha'), findsNothing);
    expect(find.text('Beta'), findsOneWidget);
  });

  testWidgets('上游卡片按参考图压缩为名称协议与单行详情双行布局', (tester) async {
    final server = _Server(
      upstreams: [
        _upstreamJson(
          id: 'm1',
          name: 'Alpha',
          nativeModel: 'gpt-4.1',
          defaults: const {'temperature': 0.2},
          overrides: const {'stream': true},
          strip: const ['metadata.user_id'],
        ),
      ],
    );
    await _pump(tester, server);

    final card = find.byKey(const ValueKey('upstream-m1'));
    expect(tester.getSize(card).height, lessThanOrEqualTo(80));
    expect(
      find.descendant(of: card, matching: find.text('openai_chat')),
      findsOneWidget,
    );
    expect(
      find.descendant(
        of: card,
        matching: find.text(
          'gpt-4.1 · https://m1.example.com · 默认 1 项 · 覆盖 1 项 · strip 1 条',
        ),
      ),
      findsOneWidget,
    );
    expect(find.text('无附加参数'), findsNothing);
    expect(tester.takeException(), isNull);
  });

  testWidgets('多关键字搜索、统计芯片与隐藏禁用项按 Upstream 样式联动', (tester) async {
    final server = _Server(
      upstreams: [
        _upstreamJson(id: 'm1', name: 'Alpha', nativeModel: 'gpt-4.1'),
        _upstreamJson(
          id: 'm2',
          name: 'Beta',
          protocol: 'anthropic',
          nativeModel: 'claude-sonnet',
          enabled: false,
        ),
        _upstreamJson(
          id: 'm3',
          name: 'Gamma',
          protocol: 'anthropic',
          nativeModel: 'claude-haiku',
        ),
      ],
    );
    await _pump(tester, server);
    await tester.enterText(
      find.byKey(const Key('summary-search-field')),
      'claude ',
    );
    await tester.pump();
    expect(find.text('Alpha'), findsNothing);
    expect(find.text('Beta'), findsOneWidget);
    expect(find.text('Gamma'), findsOneWidget);
    expect(find.text('已配置 3 个上游'), findsOneWidget);

    await tester.tap(find.byKey(const Key('upstreams-toggle-disabled')));
    await tester.pump();
    expect(find.text('Beta'), findsNothing);
    expect(find.text('Gamma'), findsOneWidget);

    await tester.tap(find.byKey(const Key('upstreams-toggle-disabled')));
    await tester.pump();
    expect(find.text('Beta'), findsOneWidget);

    await tester.tap(find.text('Anthropic Messages: 2'));
    await tester.pump();
    expect(find.text('Beta'), findsOneWidget);
    expect(find.text('Gamma'), findsOneWidget);

    await tester.tap(find.text('OpenAI Chat Completions: 1'));
    await tester.pump();
    expect(find.text('Beta'), findsNothing);
    expect(find.text('Gamma'), findsNothing);
    expect(find.text('没有符合当前搜索与过滤条件的上游。'), findsOneWidget);
  });

  testWidgets('JSON 对象、header 字符串值与 strip 点路径在发请求前校验', (tester) async {
    final server = _Server(upstreams: const []);
    await _pump(tester, server);
    await _openCreate(tester);
    await _fillRequired(tester, 'Invalid params');
    await _expandSection(tester, '自定义 headers');
    await _expandSection(tester, '附加参数');
    await _expandSection(tester, '清除配置');
    await _enter(
      tester,
      _jsonInput(const Key('upstream-headers-field')),
      '{"X-Number":1}',
    );
    await tester.tap(find.text('创建'));
    await tester.pumpAndSettle();
    expect(find.text('header「X-Number」的值必须是字符串'), findsOneWidget);
    expect(server.writes, isEmpty);

    await _enter(
      tester,
      _jsonInput(const Key('upstream-defaults-field')),
      '[1,2]',
    );
    await tester.pump();
    expect(find.textContaining('必须是 JSON 对象'), findsOneWidget);
    final disabledSubmit = tester.widget<FilledButton>(
      find.ancestor(of: find.text('创建'), matching: find.byType(FilledButton)),
    );
    expect(disabledSubmit.onPressed, isNull);

    await _enter(
      tester,
      _jsonInput(const Key('upstream-defaults-field')),
      '{}',
    );
    await tester.ensureVisible(find.byKey(const Key('upstream-strip-add')));
    await tester.tap(find.byKey(const Key('upstream-strip-add')));
    await tester.pump();
    await _enter(tester, find.byType(TextFormField).last, 'metadata..user');
    await tester.tap(find.text('创建'));
    await tester.pumpAndSettle();
    expect(find.text('点路径每段不能为空'), findsOneWidget);
    expect(server.writes, isEmpty);
  });

  testWidgets('DraftGuard 取消离开保留草稿，active 刷新也不清输入', (tester) async {
    final registry = DraftGuardRegistry();
    final server = _Server();
    var active = false;
    late StateSetter setHostState;
    await pumpPage(
      tester,
      StatefulBuilder(
        builder: (context, setState) {
          setHostState = setState;
          return UpstreamsPage(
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
    await _openCreate(tester);
    await _enter(
      tester,
      find.byKey(const Key('upstream-name-field')),
      'dirty upstream',
    );

    final leave = registry.confirmLeave('upstreams', '切换页面');
    await tester.pumpAndSettle();
    expect(find.text('有未保存改动'), findsOneWidget);
    await tester.tap(find.text('继续编辑'));
    await tester.pumpAndSettle();
    expect(await leave, isFalse);
    expect(find.byKey(const Key('upstream-name-field')), findsOneWidget);

    final upstreamLoads = server.requests
        .where(
          (request) =>
              request.method == 'GET' && request.url.path == '/admin/upstreams',
        )
        .length;
    setHostState(() => active = false);
    await tester.pump();
    setHostState(() => active = true);
    await tester.pumpAndSettle();
    expect(
      tester
          .widget<TextField>(
            find.descendant(
              of: find.byKey(const Key('upstream-name-field')),
              matching: find.byType(TextField),
            ),
          )
          .controller!
          .text,
      'dirty upstream',
    );
    expect(
      server.requests
          .where(
            (request) =>
                request.method == 'GET' &&
                request.url.path == '/admin/upstreams',
          )
          .length,
      upstreamLoads,
    );

    final discard = registry.confirmLeave('upstreams', '切换页面');
    await tester.pumpAndSettle();
    await tester.tap(find.text('放弃并离开'));
    await tester.pumpAndSettle();
    expect(await discard, isTrue);
    expect(find.byKey(const Key('upstream-name-field')), findsNothing);
  });

  testWidgets('保存请求飞行中锁定输入，晚到编辑不会随成功响应丢失', (tester) async {
    final server = _Server();
    await _pump(tester, server);
    await tester.tap(find.byTooltip('编辑上游'));
    await tester.pumpAndSettle();
    await _enter(
      tester,
      find.byKey(const Key('upstream-name-field')),
      'before-save',
    );
    await _enter(
      tester,
      find.byKey(const Key('upstream-api-key-field')),
      'busy-secret',
    );
    server.writeGate = Completer<void>();
    await tester.tap(find.text('保存'));
    await tester.pump();
    await tester.enterText(
      find.byKey(const Key('upstream-name-field')),
      'late-edit-must-not-stick',
    );
    await tester.enterText(
      find.byKey(const Key('upstream-api-key-field')),
      'late-key-must-not-stick',
    );
    expect(
      tester
          .widget<TextField>(
            find.descendant(
              of: find.byKey(const Key('upstream-name-field')),
              matching: find.byType(TextField),
            ),
          )
          .controller!
          .text,
      'before-save',
    );
    expect(
      tester
          .widget<TextField>(
            find.descendant(
              of: find.byKey(const Key('upstream-api-key-field')),
              matching: find.byType(TextField),
            ),
          )
          .controller!
          .text,
      'busy-secret',
    );
    server.writeGate!.complete();
    await tester.pumpAndSettle();
    expect(server.writeBody()['name'], 'before-save');
    expect(server.writeBody()['api_key'], 'busy-secret');
    expect(find.text('before-save'), findsOneWidget);
    expect(find.text('late-edit-must-not-stick'), findsNothing);
  });
}
