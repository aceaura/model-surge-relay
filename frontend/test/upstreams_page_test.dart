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
import 'package:msr_admin/ui/page_header.dart';
import 'package:msr_admin/ui/styled_dropdown.dart';
import 'package:msr_admin/ui/upstream_avatar.dart';

import 'test_support.dart';

const _pngBase64 =
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=';

Map<String, dynamic> _upstreamJson({
  required String id,
  String? name,
  String protocol = 'chat_completions',
  String? baseUrl,
  String? nativeModel,
  bool apiKeyConfigured = true,
  bool enabled = true,
  Map<String, dynamic> headers = const {'X-Region': 'cn'},
  Map<String, dynamic> defaults = const {},
  Map<String, dynamic> overrides = const {},
  List<String> strip = const [],
  Map<String, dynamic>? logo,
  Map<String, dynamic>? routing,
  Map<String, dynamic>? capabilities,
  List<Map<String, dynamic>>? efforts,
  String? effortFormat,
  String? effortIn,
  String? effortOff,
  Map<String, int>? effortBudgets,
  bool? effortEnabled,
  Map<String, dynamic>? compatReport,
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
  'routing': ?routing,
  'capabilities': ?capabilities,
  'efforts': ?efforts,
  'effort_format': ?effortFormat,
  'effort_in': ?effortIn,
  'effort_off': ?effortOff,
  'effort_budgets': ?effortBudgets,
  'effort_enabled': ?effortEnabled,
  'compat_report': ?compatReport,
  'created_at': '2026-11-28T08:00:00Z',
  'updated_at': '2026-11-28T09:00:00Z',
};

Map<String, dynamic> _compatReportJson({
  String overallStatus = 'compatible',
  String source = 'draft',
  String summary = 'native protocol compatible',
  String checkedAt = '2026-12-27T08:00:00Z',
  List<Map<String, dynamic>>? items,
}) => {
  'checked_at': checkedAt,
  'duration_ms': 123,
  'overall_status': overallStatus,
  'protocol': 'chat_completions',
  'endpoint': 'https://u1.example.com/v1/chat/completions',
  'http_status': 200,
  'summary': summary,
  'source': source,
  'items':
      items ??
      const [
        {
          'name': 'protocol_endpoint',
          'status': 'pass',
          'http_status': 200,
          'latency_ms': 12,
        },
        {
          'name': 'auth',
          'status': 'pass',
          'http_status': 200,
          'latency_ms': 10,
        },
        {
          'name': 'model',
          'status': 'pass',
          'http_status': 200,
          'latency_ms': 15,
        },
        {
          'name': 'response_schema',
          'status': 'pass',
          'http_status': 200,
          'latency_ms': 18,
        },
        {
          'name': 'vision',
          'status': 'skipped',
          'http_status': 0,
          'latency_ms': 0,
          'detail': 'declared unsupported',
        },
        {
          'name': 'reasoning',
          'status': 'skipped',
          'http_status': 0,
          'latency_ms': 0,
          'detail': 'effort disabled',
        },
      ],
};

class _Server {
  _Server({List<Map<String, dynamic>>? upstreams})
    : upstreams = upstreams ?? [_upstreamJson(id: 'm1', name: 'Alpha')];

  List<Map<String, dynamic>> upstreams;
  final requests = <http.Request>[];
  bool failWrites = false;
  Completer<void>? writeGate;
  var _generated = 0;
  int compatChecks = 0;
  Completer<void>? compatGate;
  int connChecks = 0;
  Completer<void>? connGate;
  Map<String, dynamic>? nextConnResult;
  Map<String, dynamic>? nextCompatReport;
  final draftCompatBodies = <Map<String, dynamic>>[];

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
      routing: Map<String, dynamic>.from(write['routing'] as Map),
      capabilities: write['capabilities'] == null
          ? null
          : Map<String, dynamic>.from(write['capabilities'] as Map),
      efforts: [
        for (final effort in write['efforts'] as List)
          Map<String, dynamic>.from(effort as Map),
      ],
      effortFormat: write['effort_format'] as String,
      effortIn: write['effort_in'] as String,
      effortOff: write['effort_off'] as String,
      effortBudgets: Map<String, int>.from(write['effort_budgets'] as Map),
      effortEnabled: write['effort_enabled'] as bool,
    );
  }

  Future<http.Response> handle(http.Request request) async {
    requests.add(request);
    if (request.method == 'GET' && request.url.path == '/admin/upstreams') {
      return http.Response(jsonEncode({'upstreams': upstreams}), 200);
    }
    if (request.method == 'POST' &&
        request.url.path == '/admin/upstreams/compatibility-check') {
      compatChecks++;
      draftCompatBodies.add(jsonDecode(request.body) as Map<String, dynamic>);
      if (compatGate != null) await compatGate!.future;
      return http.Response(
        jsonEncode(nextCompatReport ?? _compatReportJson()),
        200,
      );
    }
    if (request.method == 'POST' &&
        request.url.pathSegments.length == 4 &&
        request.url.pathSegments[0] == 'admin' &&
        request.url.pathSegments[1] == 'upstreams' &&
        request.url.pathSegments[3] == 'compatibility-check') {
      compatChecks++;
      if (compatGate != null) await compatGate!.future;
      final id = request.url.pathSegments[2];
      final report = nextCompatReport ?? _compatReportJson(source: 'manual');
      upstreams = [
        for (final upstream in upstreams)
          if (upstream['id'] == id)
            {...upstream, 'compat_report': report}
          else
            upstream,
      ];
      return http.Response(jsonEncode(report), 200);
    }
    if (request.method == 'POST' &&
        request.url.pathSegments.length == 4 &&
        request.url.pathSegments[0] == 'admin' &&
        request.url.pathSegments[1] == 'upstreams' &&
        request.url.pathSegments[3] == 'connectivity-check') {
      connChecks++;
      if (connGate != null) await connGate!.future;
      return http.Response(
        jsonEncode(
          nextConnResult ??
              {'ok': true, 'status_code': 200, 'latency_ms': 25, 'error': ''},
        ),
        200,
      );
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

Future<void> _tapKey(WidgetTester tester, Key key) async {
  final finder = find.byKey(key);
  await tester.ensureVisible(finder);
  await tester.tap(finder);
  await tester.pumpAndSettle();
}

Future<void> _select(
  WidgetTester tester,
  Key key,
  String option, {
  String? label,
}) async {
  await _tapKey(tester, key);
  final item = find.text(label ?? option).last;
  await tester.ensureVisible(item);
  await tester.tap(item);
  await tester.pumpAndSettle();
}

String? _dropdownValue(WidgetTester tester, Key key) =>
    tester.widget<StyledDropdownFormField>(find.byKey(key)).initialValue;

void main() {
  testWidgets('空列表无需 Group 即可新建，独立 POST 携带全部参数契约', (tester) async {
    final server = _Server(upstreams: const []);
    await _pump(tester, server);
    expect(find.text('还没有上游，点击右上角新建完整端点。'), findsOneWidget);
    expect(tester.widget<PageHeader>(find.byType(PageHeader)).crumb, isNull);
    expect(
      server.requests.where((request) => request.url.path.contains('/groups')),
      isEmpty,
    );

    await _openCreate(tester);
    expect(find.byKey(const Key('upstream-group-field')), findsNothing);
    expect(find.text('API Key'), findsOneWidget);
    expect(find.text('API Key（必填）'), findsNothing);
    expect(
      tester
          .widget<Switch>(find.byKey(const Key('upstream-effort-enabled')))
          .value,
      isTrue,
    );
    expect(
      _dropdownValue(tester, const Key('upstream-effort-format')),
      'openai_chat',
    );
    expect(
      _dropdownValue(tester, const Key('upstream-effort-in')),
      'openai_chat',
    );
    expect(find.byKey(const Key('upstream-effort-off-policy')), findsNothing);
    expect(find.byKey(const Key('upstream-effort-row-0')), findsNothing);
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
    expect(created['routing'], const UpstreamRouting().toJson());
    expect(created['headers'], {'X-Region': 'eu'});
    expect(created['defaults'], {'temperature': 0.2});
    expect(created['overrides'], {'stream': true});
    expect(created['efforts'], isEmpty);
    expect(created['effort_format'], 'openai_chat');
    expect(created['effort_in'], 'openai_chat');
    expect(created['effort_off'], isEmpty);
    expect(created['effort_budgets'], isEmpty);
    expect(created['effort_enabled'], isTrue);
    expect(created['capabilities'], const UpstreamCapabilities().toJson());
    expect(created['strip'], ['metadata.user_id']);
    expect(find.text('New endpoint'), findsOneWidget);
  });

  testWidgets('Logo 选择即时更新表单与列表头像，并随创建请求保存', (tester) async {
    final server = _Server(upstreams: const []);
    await _pump(tester, server);
    await _openCreate(tester);

    expect(
      tester
          .widget<UpstreamAvatar>(find.byKey(const Key('upstream-form-avatar')))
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
          .widget<UpstreamAvatar>(find.byKey(const Key('upstream-form-avatar')))
          .logo,
      selectedLogo,
    );
    expect(find.byKey(const Key('logo-picker-preview')), findsNothing);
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
    expect(find.byType(CollapsibleSection), findsNWidgets(7));
    expect(find.text('基本信息'), findsOneWidget);
    expect(find.text('原生能力声明'), findsOneWidget);
    expect(find.text('推理参数转换'), findsOneWidget);
    expect(find.text('自定义 headers'), findsOneWidget);
    expect(find.text('附加参数'), findsOneWidget);
    expect(find.text('路由元数据'), findsOneWidget);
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
          efforts: const [
            {'name': 'low', 'value': 'medium'},
          ],
          effortFormat: 'anthropic_effort',
          effortIn: 'openai_responses',
          effortOff: 'omit',
          effortBudgets: const {'medium': 4000},
          effortEnabled: false,
        ),
        _upstreamJson(id: 'm2', name: 'Beta'),
      ],
    );
    await _pump(tester, server);
    await tester.tap(find.byTooltip('编辑上游').first);
    await tester.pumpAndSettle();

    expect(
      tester
          .widget<UpstreamAvatar>(find.byKey(const Key('upstream-form-avatar')))
          .logo,
      const Logo(kind: 'builtin', vendor: 'openai'),
    );
    expect(
      _dropdownValue(tester, const Key('upstream-effort-format')),
      'anthropic_effort',
    );
    expect(
      _dropdownValue(tester, const Key('upstream-effort-in')),
      'openai_responses',
    );
    expect(
      _dropdownValue(tester, const Key('upstream-effort-off-policy')),
      'omit',
    );
    expect(_dropdownValue(tester, const Key('upstream-effort-name-0')), 'low');
    expect(
      _dropdownValue(tester, const Key('upstream-effort-value-0')),
      'medium',
    );
    expect(
      tester
          .widget<Switch>(find.byKey(const Key('upstream-effort-enabled')))
          .value,
      isFalse,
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
    expect(saved['efforts'], [
      {'name': 'low', 'value': 'medium'},
    ]);
    expect(saved['effort_format'], 'anthropic_effort');
    expect(saved['effort_in'], 'openai_responses');
    expect(saved['effort_off'], 'omit');
    expect(saved['effort_budgets'], {'medium': 4000});
    expect(saved['effort_enabled'], isFalse);
    expect(saved['strip'], ['metadata.user_id']);
    expect(server.upstreams[1]['name'], 'Beta');
    expect(find.text('Alpha changed'), findsOneWidget);
  });

  testWidgets('路由元数据完整保存，旧字段与推理档保持原值', (tester) async {
    final server = _Server(
      upstreams: [
        _upstreamJson(
          id: 'm1',
          name: 'Routed',
          routing: const {
            'pricing': {
              'currency': 'USD',
              'input_micros_per_million': 100,
              'output_micros_per_million': 200,
              'cache_read_micros_per_million': 20,
              'request_micros': 3,
            },
            'quota': {
              'requests_per_minute': 60,
              'tokens_per_minute': 100000,
              'requests_per_day': 1000,
              'tokens_per_day': 2000000,
            },
            'region': 'us-west-1',
            'compliance': ['gdpr'],
            'capabilities': ['tools'],
            'tags': {'tier': 'silver'},
          },
        ),
      ],
    );
    await _pump(tester, server);
    await tester.tap(find.byTooltip('编辑上游'));
    await tester.pumpAndSettle();
    expect(
      tester
          .widget<CollapsibleSection>(
            find.byKey(const Key('upstream-routing-section')),
          )
          .initiallyExpanded,
      isTrue,
    );
    await _enter(
      tester,
      find.byKey(const Key('upstream-api-key-field')),
      'routing-secret',
    );
    const routingValues = <String, String>{
      'upstream-pricing-currency-field': 'EUR',
      'upstream-pricing-input-field': '110',
      'upstream-pricing-output-field': '220',
      'upstream-pricing-cache-read-field': '22',
      'upstream-pricing-request-field': '4',
      'upstream-quota-minute-requests-field': '30',
      'upstream-quota-minute-tokens-field': '50000',
      'upstream-quota-day-requests-field': '500',
      'upstream-quota-day-tokens-field': '1000000',
    };
    for (final entry in routingValues.entries) {
      await _enter(tester, find.byKey(Key(entry.key)), entry.value);
    }
    await _enter(
      tester,
      find.byKey(const Key('upstream-routing-tag-key-0')),
      'tier',
    );
    await _enter(
      tester,
      find.byKey(const Key('upstream-routing-tag-value-0')),
      'gold',
    );
    await tester.ensureVisible(
      find.byKey(const Key('upstream-routing-tag-add')),
    );
    await tester.tap(find.byKey(const Key('upstream-routing-tag-add')));
    await tester.pump();
    await _enter(
      tester,
      find.byKey(const Key('upstream-routing-tag-key-1')),
      'team',
    );
    await _enter(
      tester,
      find.byKey(const Key('upstream-routing-tag-value-1')),
      'core',
    );
    await _enter(
      tester,
      find.byKey(const Key('upstream-routing-region-field')),
      'cn-east-1',
    );
    await _enter(
      tester,
      find.byKey(const Key('upstream-routing-compliance-field')),
      'gdpr, pci',
    );
    await _enter(
      tester,
      find.byKey(const Key('upstream-routing-capabilities-field')),
      'tools, vision, json',
    );
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();
    expect(server.writeBody()['routing'], {
      'pricing': {
        'currency': 'EUR',
        'input_micros_per_million': 110,
        'output_micros_per_million': 220,
        'cache_read_micros_per_million': 22,
        'request_micros': 4,
      },
      'quota': {
        'requests_per_minute': 30,
        'tokens_per_minute': 50000,
        'requests_per_day': 500,
        'tokens_per_day': 1000000,
      },
      'region': 'cn-east-1',
      'compliance': ['gdpr', 'pci'],
      'capabilities': ['tools', 'vision', 'json'],
      'tags': {'tier': 'gold', 'team': 'core'},
    });
    expect(server.writeBody()['api_key'], 'routing-secret');
    expect(server.writeBody()['headers'], {'X-Region': 'cn'});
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
    await _expandSection(tester, '路由元数据');
    await _enter(
      tester,
      find.byKey(const Key('upstream-routing-region-field')),
      'retry-region',
    );
    await _tapKey(tester, const Key('upstream-effort-add'));
    await _select(tester, const Key('upstream-effort-value-0'), 'high');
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
    expect(
      tester
          .widget<TextFormField>(
            find.byKey(const Key('upstream-routing-region-field')),
          )
          .controller!
          .text,
      'retry-region',
    );
    expect(find.byKey(const Key('upstream-effort-row-0')), findsOneWidget);
    expect(
      _dropdownValue(tester, const Key('upstream-effort-value-0')),
      'high',
    );

    server.failWrites = false;
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();
    expect(server.writes, hasLength(2));
    expect(server.writes.every((request) => request.method == 'PUT'), isTrue);
    expect(server.writeBody(0)['api_key'], 'retry-secret');
    expect(server.writeBody(1)['api_key'], 'retry-secret');
    expect(server.writeBody(0)['efforts'], [
      {'name': 'minimal', 'value': 'high'},
    ]);
    expect(server.writeBody(1)['efforts'], [
      {'name': 'minimal', 'value': 'high'},
    ]);
    expect(server.writeBody(0)['routing']['region'], 'retry-region');
    expect(server.writeBody(1)['routing']['region'], 'retry-region');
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
          routing: const {
            'region': 'copy-region',
            'tags': {'tier': 'gold'},
          },
          logo: const {
            'kind': 'custom',
            'data': _pngBase64,
            'mime': 'image/png',
          },
          efforts: const [
            {'name': '2048', 'value': '4096'},
          ],
          effortFormat: 'anthropic_budget',
          effortIn: 'anthropic_budget',
          effortOff: 'between_tools',
          effortBudgets: const {'legacy': 2048},
          effortEnabled: false,
        ),
      ],
    );
    await _pump(tester, server);
    await tester.tap(find.byTooltip('拷贝创建'));
    await tester.pumpAndSettle();

    expect(
      tester
          .widget<UpstreamAvatar>(find.byKey(const Key('upstream-form-avatar')))
          .logo,
      const Logo(kind: 'custom', data: _pngBase64, mime: 'image/png'),
    );
    expect(
      tester
          .widget<TextField>(
            find.descendant(
              of: find.byKey(const Key('upstream-effort-name-0')),
              matching: find.byType(TextField),
            ),
          )
          .controller!
          .text,
      '2048',
    );
    expect(
      tester
          .widget<TextField>(
            find.descendant(
              of: find.byKey(const Key('upstream-effort-value-0')),
              matching: find.byType(TextField),
            ),
          )
          .controller!
          .text,
      '4096',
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
    expect(copied['routing']['region'], 'copy-region');
    expect(copied['routing']['tags'], {'tier': 'gold'});
    expect(copied['headers'], {'X-Region': 'cn'});
    expect(copied['efforts'], [
      {'name': '2048', 'value': '4096'},
    ]);
    expect(copied['effort_format'], 'anthropic_budget');
    expect(copied['effort_in'], 'anthropic_budget');
    expect(copied['effort_off'], 'between_tools');
    expect(copied['effort_budgets'], {'legacy': 2048});
    expect(copied['effort_enabled'], isFalse);
  });

  testWidgets('推理档支持添加删除映射并随创建请求完整提交', (tester) async {
    final server = _Server(upstreams: const []);
    await _pump(tester, server);
    await _openCreate(tester);
    await _fillRequired(tester, 'Effort endpoint');

    await _tapKey(tester, const Key('upstream-effort-add'));
    expect(find.byKey(const Key('upstream-effort-row-0')), findsOneWidget);
    expect(
      _dropdownValue(tester, const Key('upstream-effort-name-0')),
      'minimal',
    );
    expect(
      _dropdownValue(tester, const Key('upstream-effort-value-0')),
      'minimal',
    );
    await _select(tester, const Key('upstream-effort-name-0'), 'low');
    await _select(tester, const Key('upstream-effort-value-0'), 'high');

    await _tapKey(tester, const Key('upstream-effort-add'));
    expect(find.byKey(const Key('upstream-effort-row-1')), findsOneWidget);
    await _tapKey(tester, const Key('upstream-effort-del-1'));
    expect(find.byKey(const Key('upstream-effort-row-1')), findsNothing);
    expect(find.byKey(const Key('upstream-effort-row-0')), findsOneWidget);

    await tester.tap(find.text('创建'));
    await tester.pumpAndSettle();
    final created = server.writeBody();
    expect(created['efforts'], [
      {'name': 'low', 'value': 'high'},
    ]);
    expect(created['effort_format'], 'openai_chat');
    expect(created['effort_in'], 'openai_chat');
    expect(created['effort_off'], isEmpty);
    expect(created['effort_budgets'], isEmpty);
    expect(created['effort_enabled'], isTrue);
  });

  testWidgets('推理档格式切换矫正映射并动态显示关思考与预算输入', (tester) async {
    final server = _Server(upstreams: const []);
    await _pump(tester, server);
    await _openCreate(tester);
    await _tapKey(tester, const Key('upstream-effort-add'));

    await _select(
      tester,
      const Key('upstream-effort-format'),
      'anthropic_effort',
    );
    expect(find.byKey(const Key('upstream-effort-off-policy')), findsOneWidget);
    expect(_dropdownValue(tester, const Key('upstream-effort-value-0')), 'low');
    await _select(
      tester,
      const Key('upstream-effort-off-policy'),
      'between_tools',
      label: 'between_tools（Sonnet 5.5 顶替 disabled）',
    );
    expect(
      _dropdownValue(tester, const Key('upstream-effort-off-policy')),
      'between_tools',
    );

    await _select(tester, const Key('upstream-effort-format'), 'anthropic_off');
    expect(find.byKey(const Key('upstream-effort-off-policy')), findsNothing);
    expect(find.byKey(const Key('upstream-effort-mode-field')), findsNothing);
    expect(find.byKey(const Key('upstream-effort-row-0')), findsNothing);
    expect(find.textContaining('无档位：剥掉下游档位字段后'), findsOneWidget);

    await _select(tester, const Key('upstream-effort-format'), 'openai_chat');
    expect(find.byKey(const Key('upstream-effort-row-0')), findsOneWidget);
    await _select(tester, const Key('upstream-effort-in'), 'anthropic_budget');
    await _select(
      tester,
      const Key('upstream-effort-format'),
      'anthropic_budget',
    );
    expect(find.byKey(const Key('upstream-effort-off-policy')), findsOneWidget);
    expect(find.text('下游预算上限（tokens）'), findsOneWidget);
    expect(find.text('上行预算（tokens 或 none）'), findsOneWidget);
    expect(
      tester
          .widget<TextField>(
            find.descendant(
              of: find.byKey(const Key('upstream-effort-name-0')),
              matching: find.byType(TextField),
            ),
          )
          .controller!
          .text,
      '1024',
    );
    expect(
      tester
          .widget<TextField>(
            find.descendant(
              of: find.byKey(const Key('upstream-effort-value-0')),
              matching: find.byType(TextField),
            ),
          )
          .controller!
          .text,
      '4096',
    );
    await _enter(
      tester,
      find.byKey(const Key('upstream-effort-name-0')),
      '8192',
    );
    await _enter(
      tester,
      find.byKey(const Key('upstream-effort-value-0')),
      'none',
    );
    expect(tester.takeException(), isNull);
  });

  testWidgets('推理档开关、格式、映射与关思考落定都参与脏草稿检查', (tester) async {
    final registry = DraftGuardRegistry();
    final server = _Server(upstreams: const []);
    await _pump(tester, server, registry: registry);
    await _openCreate(tester);
    bool dirty() => tester
        .state<UpstreamsPageState>(find.byType(UpstreamsPage))
        .hasDirtyDraft;

    expect(dirty(), isFalse);
    await _tapKey(tester, const Key('upstream-effort-enabled'));
    expect(dirty(), isTrue);
    await _tapKey(tester, const Key('upstream-effort-enabled'));
    expect(dirty(), isFalse);

    await _tapKey(tester, const Key('upstream-effort-add'));
    expect(dirty(), isTrue);
    await _tapKey(tester, const Key('upstream-effort-del-0'));
    expect(dirty(), isFalse);

    await _select(
      tester,
      const Key('upstream-effort-format'),
      'anthropic_effort',
    );
    expect(dirty(), isTrue);
    await _select(
      tester,
      const Key('upstream-effort-off-policy'),
      'omit',
      label: '不写（上游思考恒开，0 档仅靠不声明承担）',
    );
    expect(dirty(), isTrue);
    await _select(
      tester,
      const Key('upstream-effort-off-policy'),
      '',
      label: 'disabled（标准：thinking 改写为 disabled）',
    );
    await _select(tester, const Key('upstream-effort-format'), 'openai_chat');
    expect(dirty(), isFalse);
    await _expandSection(tester, '路由元数据');
    await _enter(
      tester,
      find.byKey(const Key('upstream-routing-region-field')),
      'cn-east-1',
    );
    expect(dirty(), isTrue);
    await _enter(
      tester,
      find.byKey(const Key('upstream-routing-region-field')),
      '',
    );
    expect(dirty(), isFalse);

    final leave = registry.confirmLeave('upstreams', '切换页面');
    expect(await leave, isTrue);
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('upstream-effort-section')), findsNothing);
  });

  testWidgets('编辑上游原生能力声明回显并在脏检查后 PUT 完整 capabilities', (tester) async {
    final server = _Server(
      upstreams: [
        _upstreamJson(
          id: 'm1',
          name: 'Capable',
          routing: const {
            'capabilities': ['routing-tag'],
          },
          capabilities: const {
            'vision': 'supported',
            'reasoning': {
              'support': 'supported',
              'levels_known': true,
              'levels': ['low', 'high'],
              'supports_off': 'supported',
              'supports_budget': 'unsupported',
            },
          },
          efforts: const [
            {'name': 'low', 'value': 'medium'},
          ],
          effortEnabled: false,
        ),
      ],
    );
    await _pump(tester, server);
    await tester.tap(find.byTooltip('编辑上游'));
    await tester.pumpAndSettle();

    bool dirty() => tester
        .state<UpstreamsPageState>(find.byType(UpstreamsPage))
        .hasDirtyDraft;

    expect(
      _dropdownValue(tester, const Key('upstream-cap-vision')),
      'supported',
    );
    expect(
      _dropdownValue(tester, const Key('upstream-cap-reasoning-support')),
      'supported',
    );
    expect(
      _dropdownValue(tester, const Key('upstream-cap-supports-off')),
      'supported',
    );
    expect(
      _dropdownValue(tester, const Key('upstream-cap-supports-budget')),
      'unsupported',
    );
    expect(
      tester
          .widget<Switch>(find.byKey(const Key('upstream-cap-levels-known')))
          .value,
      isTrue,
    );
    final levelsFinder = find.byKey(const Key('upstream-cap-levels'));
    expect(tester.widget<TextFormField>(levelsFinder).enabled, isTrue);
    expect(
      tester.widget<TextFormField>(levelsFinder).controller!.text,
      'low, high',
    );
    expect(dirty(), isFalse);
    expect(
      tester
          .getRect(
            find.byKey(const Key('upstream-native-capabilities-section')),
          )
          .top,
      lessThan(
        tester.getRect(find.byKey(const Key('upstream-effort-section'))).top,
      ),
    );

    await _select(
      tester,
      const Key('upstream-cap-vision'),
      'unsupported',
      label: '不支持',
    );
    expect(dirty(), isTrue);
    await _select(
      tester,
      const Key('upstream-cap-vision'),
      'supported',
      label: '支持',
    );
    expect(dirty(), isFalse);

    await _tapKey(tester, const Key('upstream-cap-levels-known'));
    expect(dirty(), isTrue);
    expect(tester.widget<TextFormField>(levelsFinder).enabled, isFalse);
    await _tapKey(tester, const Key('upstream-cap-levels-known'));
    expect(dirty(), isFalse);
    expect(tester.widget<TextFormField>(levelsFinder).enabled, isTrue);
    expect(
      tester.widget<TextFormField>(levelsFinder).controller!.text,
      'low, high',
    );

    await _enter(tester, levelsFinder, 'medium, low, medium, ');
    expect(dirty(), isTrue);
    expect(find.textContaining('空项与重复档位'), findsOneWidget);
    await _select(
      tester,
      const Key('upstream-cap-reasoning-support'),
      'unsupported',
      label: '不支持',
    );
    await _select(
      tester,
      const Key('upstream-cap-supports-off'),
      'unknown',
      label: '未知',
    );
    await _select(
      tester,
      const Key('upstream-cap-supports-budget'),
      'supported',
      label: '支持',
    );
    await _select(
      tester,
      const Key('upstream-cap-vision'),
      'unsupported',
      label: '不支持',
    );
    await _enter(
      tester,
      find.byKey(const Key('upstream-api-key-field')),
      'replacement-secret',
    );
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();

    expect(server.writes, hasLength(1));
    expect(server.writes.single.method, 'PUT');
    final body = server.writeBody();
    expect(body['capabilities'], {
      'vision': 'unsupported',
      'reasoning': {
        'support': 'unsupported',
        'levels_known': true,
        'levels': ['medium', 'low'],
        'supports_off': 'unknown',
        'supports_budget': 'supported',
      },
    });
    expect(body['routing']['capabilities'], ['routing-tag']);
    expect(body['efforts'], [
      {'name': 'low', 'value': 'medium'},
    ]);
    expect(body['effort_enabled'], isFalse);
    expect(server.upstreams.single['capabilities'], body['capabilities']);
    expect(tester.takeException(), isNull);
  });

  testWidgets('旧上游缺少 capabilities 默认全 unknown 且保存 PUT 携带安全默认值', (tester) async {
    final server = _Server(upstreams: [_upstreamJson(id: 'legacy')]);
    await _pump(tester, server);
    await tester.tap(find.byTooltip('编辑上游'));
    await tester.pumpAndSettle();

    expect(_dropdownValue(tester, const Key('upstream-cap-vision')), 'unknown');
    expect(
      _dropdownValue(tester, const Key('upstream-cap-reasoning-support')),
      'unknown',
    );
    expect(
      _dropdownValue(tester, const Key('upstream-cap-supports-off')),
      'unknown',
    );
    expect(
      _dropdownValue(tester, const Key('upstream-cap-supports-budget')),
      'unknown',
    );
    expect(
      tester
          .widget<Switch>(find.byKey(const Key('upstream-cap-levels-known')))
          .value,
      isFalse,
    );
    final levels = tester.widget<TextFormField>(
      find.byKey(const Key('upstream-cap-levels')),
    );
    expect(levels.enabled, isFalse);

    await _enter(
      tester,
      find.byKey(const Key('upstream-api-key-field')),
      'secret',
    );
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();

    expect(server.writes, hasLength(1));
    expect(server.writeBody()['capabilities'], {
      'vision': 'unknown',
      'reasoning': {
        'support': 'unknown',
        'levels_known': false,
        'levels': null,
        'supports_off': 'unknown',
        'supports_budget': 'unknown',
      },
    });
  });

  testWidgets('新建原生能力表单三态无括号标签且 levels_known 关闭提交 null', (tester) async {
    final server = _Server(upstreams: const []);
    await _pump(tester, server);
    await _openCreate(tester);

    for (final label in [
      '原生能力声明',
      '识图能力',
      '推理能力',
      '档位列表已明确',
      '档位列表',
      '可关闭思考',
      '支持预算推理',
      '推理参数转换',
      '转换外部原生推理参数',
    ]) {
      expect(find.text(label), findsOneWidget, reason: label);
    }
    expect(find.textContaining('不代表模型是否支持推理'), findsOneWidget);
    expect(find.text('识图能力（vision）'), findsNothing);
    expect(find.text('支持（supported）'), findsNothing);
    expect(find.text('未知（unknown）'), findsNothing);

    await _tapKey(tester, const Key('upstream-cap-levels-known'));
    await _enter(
      tester,
      find.byKey(const Key('upstream-cap-levels')),
      'low, high',
    );
    await _select(
      tester,
      const Key('upstream-cap-vision'),
      'supported',
      label: '支持',
    );
    await _select(
      tester,
      const Key('upstream-cap-reasoning-support'),
      'supported',
      label: '支持',
    );
    await _select(
      tester,
      const Key('upstream-cap-supports-off'),
      'supported',
      label: '支持',
    );
    await _select(
      tester,
      const Key('upstream-cap-supports-budget'),
      'supported',
      label: '支持',
    );
    // 再关闭档位列表明确开关：输入保留但提交 levels=null。
    await _tapKey(tester, const Key('upstream-cap-levels-known'));

    await _fillRequired(tester, 'Native caps');
    await _expandSection(tester, '路由元数据');
    await _enter(
      tester,
      find.byKey(const Key('upstream-routing-capabilities-field')),
      'tools, vision',
    );
    await tester.tap(find.text('创建'));
    await tester.pumpAndSettle();

    expect(server.writes, hasLength(1));
    final body = server.writeBody();
    expect(body['capabilities'], {
      'vision': 'supported',
      'reasoning': {
        'support': 'supported',
        'levels_known': false,
        'levels': null,
        'supports_off': 'supported',
        'supports_budget': 'supported',
      },
    });
    expect(body['routing']['capabilities'], ['tools', 'vision']);
    expect(tester.takeException(), isNull);
  });

  testWidgets('推理档与参数区在 900×600 窗口可滚动访问且无溢出', (tester) async {
    final server = _Server(upstreams: const []);
    await _pump(tester, server);
    tester.view.physicalSize = const Size(900, 600);
    await tester.pumpAndSettle();
    await _openCreate(tester);

    await _tapKey(tester, const Key('upstream-cap-levels-known'));
    await _enter(
      tester,
      find.byKey(const Key('upstream-cap-levels')),
      'low, high',
    );
    await _select(
      tester,
      const Key('upstream-cap-vision'),
      'supported',
      label: '支持',
    );
    await _tapKey(tester, const Key('upstream-effort-add'));
    await _select(
      tester,
      const Key('upstream-effort-format'),
      'anthropic_budget',
    );
    await _enter(
      tester,
      find.byKey(const Key('upstream-effort-value-0')),
      '12000',
    );
    await _expandSection(tester, '附加参数');
    await _expandSection(tester, '路由元数据');
    await tester.ensureVisible(
      find.byKey(const Key('upstream-routing-capabilities-field')),
    );
    await _expandSection(tester, '清除配置');
    await tester.ensureVisible(find.text('创建'));
    expect(find.text('创建'), findsOneWidget);
    expect(tester.takeException(), isNull);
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
    expect(find.textContaining('所有分组绑定和运行态'), findsOneWidget);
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
      find.descendant(of: card, matching: find.text('OpenAI Chat Completions')),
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

  testWidgets('JSON 对象、路由非负整数、header 值与 strip 点路径在发请求前校验', (tester) async {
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
    await _expandSection(tester, '路由元数据');
    await _enter(
      tester,
      find.byKey(const Key('upstream-pricing-input-field')),
      '-1',
    );
    await tester.tap(find.text('创建'));
    await tester.pumpAndSettle();
    expect(find.text('必须是大于或等于 0 的整数'), findsWidgets);
    expect(server.writes, isEmpty);
    await _enter(
      tester,
      find.byKey(const Key('upstream-pricing-input-field')),
      '0',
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

  testWidgets('上游卡片展示兼容性徽标与检查时间，重新检查调用已存探测并刷新', (tester) async {
    final server = _Server(
      upstreams: [
        _upstreamJson(
          id: 'm1',
          name: 'Alpha',
          compatReport: _compatReportJson(overallStatus: 'partial'),
        ),
        _upstreamJson(id: 'm2', name: 'Beta'),
      ],
    );
    await _pump(tester, server);

    expect(find.byKey(const Key('upstream-compat-badge-m1')), findsOneWidget);
    expect(find.text('部分兼容'), findsOneWidget);
    expect(find.byKey(const Key('upstream-compat-time-m1')), findsOneWidget);
    expect(find.text('未检查'), findsOneWidget);

    server.nextCompatReport = _compatReportJson(
      overallStatus: 'compatible',
      source: 'manual',
      checkedAt: '2026-12-27T09:00:00Z',
    );
    await _tapKey(tester, const Key('upstream-recheck-m1'));
    await tester.pumpAndSettle();

    expect(server.compatChecks, 1);
    expect(
      server.requests
          .where(
            (request) =>
                request.method == 'POST' &&
                request.url.path == '/admin/upstreams/m1/compatibility-check',
          )
          .length,
      1,
    );
    expect(find.text('已兼容'), findsWidgets);
    expect(find.text('部分兼容'), findsNothing);
    expect(tester.takeException(), isNull);
  });

  testWidgets('草稿检查兼容性防重复点击、展示完整报告且应用实测能力只改草稿不保存', (tester) async {
    final server = _Server(upstreams: const []);
    server.compatGate = Completer<void>();
    server.nextCompatReport = _compatReportJson(
      overallStatus: 'partial',
      summary: 'base ok, capabilities differ',
      items: const [
        {
          'name': 'protocol_endpoint',
          'status': 'pass',
          'http_status': 200,
          'latency_ms': 12,
        },
        {
          'name': 'auth',
          'status': 'pass',
          'http_status': 200,
          'latency_ms': 10,
        },
        {
          'name': 'model',
          'status': 'pass',
          'http_status': 200,
          'latency_ms': 15,
        },
        {
          'name': 'response_schema',
          'status': 'pass',
          'http_status': 200,
          'latency_ms': 18,
        },
        {
          'name': 'vision',
          'status': 'pass',
          'http_status': 200,
          'latency_ms': 30,
          'detail': 'image accepted',
        },
        {
          'name': 'reasoning',
          'status': 'fail',
          'http_status': 400,
          'latency_ms': 22,
          'detail': 'reasoning rejected',
        },
      ],
    );
    await _pump(tester, server);
    await _openCreate(tester);
    await _fillRequired(tester, 'Draft probe');

    final checkButton = find.byKey(const Key('upstream-check-compat-button'));
    await tester.ensureVisible(checkButton);
    await tester.pumpAndSettle();
    await tester.tap(checkButton);
    await tester.pump();
    expect(find.text('检查中…'), findsOneWidget);
    expect(tester.widget<OutlinedButton>(checkButton).onPressed, isNull);
    expect(server.compatChecks, 1);
    expect(find.byKey(const Key('upstream-compat-report-panel')), findsNothing);

    server.compatGate!.complete();
    server.compatGate = null;
    await tester.pumpAndSettle();

    expect(server.compatChecks, 1);
    expect(
      server.draftCompatBodies.single['draft'],
      isA<Map<String, dynamic>>(),
    );
    expect(
      (server.draftCompatBodies.single['draft']
          as Map<String, dynamic>)['name'],
      'Draft probe',
    );
    expect(
      server.writes.where(
        (request) => !request.url.path.contains('compatibility-check'),
      ),
      isEmpty,
    );
    expect(
      find.byKey(const Key('upstream-compat-report-panel')),
      findsOneWidget,
    );
    expect(find.text('部分兼容'), findsOneWidget);
    expect(find.text('协议 OpenAI Chat Completions'), findsOneWidget);
    expect(
      find.text('https://u1.example.com/v1/chat/completions'),
      findsOneWidget,
    );
    expect(find.text('耗时 123 ms'), findsOneWidget);
    expect(find.textContaining('检查时间 2026-'), findsOneWidget);
    expect(find.textContaining('base ok, capabilities differ'), findsOneWidget);
    final visionRow = find.byKey(const Key('compat-item-vision'));
    expect(
      find.descendant(of: visionRow, matching: find.textContaining('pass')),
      findsOneWidget,
    );
    expect(find.textContaining('image accepted'), findsOneWidget);
    expect(find.textContaining('reasoning rejected'), findsOneWidget);
    expect(
      find.byKey(const Key('upstream-apply-compat-capabilities')),
      findsOneWidget,
    );
    expect(find.textContaining('识图声明 未知，实测支持'), findsOneWidget);

    await _tapKey(tester, const Key('upstream-apply-compat-capabilities'));

    expect(
      _dropdownValue(tester, const Key('upstream-cap-vision')),
      'supported',
    );
    expect(
      _dropdownValue(tester, const Key('upstream-cap-reasoning-support')),
      'unsupported',
    );
    expect(
      find.byKey(const Key('upstream-apply-compat-capabilities')),
      findsNothing,
    );
    expect(
      server.writes.where(
        (request) => !request.url.path.contains('compatibility-check'),
      ),
      isEmpty,
    );
    expect(tester.takeException(), isNull);
  });

  testWidgets('上游保存 400 展示错误横幅并保留名称与密钥草稿', (tester) async {
    final server = _Server(upstreams: const [])..failWrites = true;
    await _pump(tester, server);
    await _openCreate(tester);
    await _fillRequired(tester, 'Rejected draft', apiKey: 'keep-secret');

    await _tapKey(tester, const Key('upstream-check-compat-button'));
    await tester.pumpAndSettle();
    // 探测接口成功但保存接口返回 400 时互不影响。
    expect(
      find.byKey(const Key('upstream-compat-report-panel')),
      findsOneWidget,
    );

    await tester.ensureVisible(find.text('创建'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('创建'));
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('upstream-save-error-banner')), findsOneWidget);
    expect(find.textContaining('write rejected'), findsWidgets);
    expect(
      tester
          .widget<EditableText>(
            find.descendant(
              of: find.byKey(const Key('upstream-name-field')),
              matching: find.byType(EditableText),
            ),
          )
          .controller
          .text,
      'Rejected draft',
    );
    expect(
      tester
          .widget<EditableText>(
            find.descendant(
              of: find.byKey(const Key('upstream-api-key-field')),
              matching: find.byType(EditableText),
            ),
          )
          .controller
          .text,
      'keep-secret',
    );
    final crudWrites = server.writes
        .where((request) => !request.url.path.contains('compatibility-check'))
        .toList();
    expect(crudWrites, hasLength(1));
    expect(crudWrites.single.method, 'POST');
    expect(tester.takeException(), isNull);
  });

  testWidgets('上游卡片连通性检查按钮显示进度并用顶部提示呈现成功与失败', (tester) async {
    final server = _Server(
      upstreams: [_upstreamJson(id: 'm1', name: 'Alpha')],
    );
    await _pump(tester, server);

    const btnKey = Key('upstream-connectivity-m1');
    final btnFinder = find.byKey(btnKey);
    final copyFinder = find.ancestor(
      of: find.byTooltip('拷贝创建'),
      matching: find.byType(IconButton),
    );
    Future<void> tapConn() async {
      await tester.ensureVisible(btnFinder);
      await tester.tap(btnFinder);
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 300));
    }

    expect(btnFinder, findsOneWidget);
    expect(
      find.descendant(
        of: btnFinder,
        matching: find.byIcon(Icons.network_check),
      ),
      findsOneWidget,
    );
    expect(
      tester.getCenter(btnFinder).dx > tester.getCenter(copyFinder).dx,
      isTrue,
    );

    server.connGate = Completer<void>();
    await tapConn();
    expect(
      find.descendant(
        of: btnFinder,
        matching: find.byType(CircularProgressIndicator),
      ),
      findsOneWidget,
    );
    expect(server.connChecks, 1);
    await tester.tap(btnFinder, warnIfMissed: false);
    await tester.pump();
    expect(server.connChecks, 1);

    server.connGate!.complete();
    server.connGate = null;
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));
    expect(server.connChecks, 1);
    expect(find.text('上游 Alpha 连通 · HTTP 200 · 25 ms'), findsOneWidget);
    expect(btnFinder, findsOneWidget);
    await tester.pump(const Duration(seconds: 3));
    await tester.pumpAndSettle();

    server.nextConnResult = {
      'ok': false,
      'status_code': 401,
      'latency_ms': 8,
      'error': 'HTTP 401: unauthorized',
    };
    await tapConn();
    expect(server.connChecks, 2);
    expect(
      find.text('上游 Alpha 连通性检测失败：HTTP 401: unauthorized'),
      findsOneWidget,
    );
    expect(tester.takeException(), isNull);
    await tester.pump(const Duration(seconds: 3));
    await tester.pumpAndSettle();

    expect(
      server.requests.where(
        (r) =>
            (r.method == 'POST' && r.url.path == '/admin/upstreams') ||
            r.method == 'PUT' ||
            r.method == 'PATCH',
      ),
      isEmpty,
    );
  });
  testWidgets('上游卡片长协议展示名与兼容时间在紧凑宽度下不横向溢出', (tester) async {
    final server = _Server(
      upstreams: [
        _upstreamJson(
          id: 'u-proto-label',
          name: 'demo-native',
          compatReport: _compatReportJson(),
        ),
      ],
    );
    await _pump(tester, server);
    for (final w in [1400.0, 1180.0, 960.0]) {
      tester.view.physicalSize = Size(w, 800);
      await tester.pumpAndSettle();
      expect(find.text('OpenAI Chat Completions'), findsWidgets);
      expect(tester.takeException(), isNull, reason: 'width=$w overflowed');
    }
  });
}
