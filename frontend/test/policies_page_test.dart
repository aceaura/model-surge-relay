import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/api_client.dart';
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/policies_page.dart';
import 'package:msr_admin/theme.dart';
import 'package:msr_admin/ui/collapsible_section.dart';
import 'package:msr_admin/ui/draft_guard.dart';
import 'package:msr_admin/ui/form_page.dart';
import 'package:msr_admin/ui/hover_card.dart';
import 'package:msr_admin/ui/page_header.dart';
import 'package:msr_admin/ui/styled_dropdown.dart';
import 'package:msr_admin/ui/summary_band.dart';

import 'test_support.dart';

Map<String, dynamic> _bindingJson(
  Map<String, dynamic> upstream,
  String id, {
  bool enabled = true,
  int position = 0,
  int weight = 1,
}) => {
  'upstream_id': id,
  'enabled': enabled,
  'position': position,
  'weight': weight,
  'upstream': upstream,
};

Map<String, dynamic> _policyJson({
  required String id,
  required String name,
  required List<Map<String, dynamic>> upstreams,
  List<String> upstreamIds = const [],
  Set<String> disabledMembers = const {},
  Map<String, int> weights = const {},
  String note = '',
  bool enabled = true,
  String mode = 'failover',
  Map<String, dynamic>? config,
  int downstreamCount = 0,
}) => {
  'id': id,
  'name': name,
  'note': note,
  'enabled': enabled,
  'mode': mode,
  'config': ?config,
  'upstreams': [
    for (var index = 0; index < upstreamIds.length; index++)
      _bindingJson(
        upstreams.firstWhere((item) => item['id'] == upstreamIds[index]),
        upstreamIds[index],
        enabled: !disabledMembers.contains(upstreamIds[index]),
        position: index,
        weight: weights[upstreamIds[index]] ?? 1,
      ),
  ],
  'upstream_count': upstreamIds.length,
  'downstream_count': downstreamCount,
  'created_at': '2026-11-28T08:00:00Z',
  'updated_at': '2026-11-28T09:00:00Z',
};

class _Server {
  _Server({
    List<Map<String, dynamic>>? policies,
    List<Map<String, dynamic>>? upstreams,
  }) : upstreams =
           upstreams ??
           [
             upstreamJson(id: 'u1', name: 'Alpha', nativeModel: 'gpt-alpha'),
             upstreamJson(
               id: 'u2',
               name: 'Beta',
               protocol: 'anthropic',
               nativeModel: 'claude-beta',
             ),
           ],
       policies = policies ?? const [];

  List<Map<String, dynamic>> policies;
  List<Map<String, dynamic>> upstreams;
  final requests = <http.Request>[];
  bool failWrites = false;
  bool rejectDelete = false;
  Completer<void>? writeGate;
  var _generated = 0;

  ApiClient client() => fakeClient(handle);

  Map<String, dynamic> _summary(Map<String, dynamic> policy) {
    final summary = Map<String, dynamic>.from(policy);
    summary.remove('upstreams');
    summary['upstream_count'] = (policy['upstreams'] as List).length;
    return summary;
  }

  Map<String, dynamic> _detail(Map<String, dynamic> policy) {
    final detail = Map<String, dynamic>.from(policy);
    detail.remove('upstream_count');
    detail.remove('downstream_count');
    return detail;
  }

  Map<String, dynamic> _saved(
    String id,
    Map<String, dynamic> write, {
    Map<String, dynamic>? previous,
  }) {
    final bindings = (write['upstreams'] as List).cast<Map<String, dynamic>>();
    final upstreamIds = [
      for (final binding in bindings) binding['upstream_id'] as String,
    ];
    final saved = _policyJson(
      id: id,
      name: write['name'] as String,
      note: write['note'] as String? ?? '',
      enabled: write['enabled'] as bool,
      mode: write['mode'] as String,
      config: (write['config'] as Map?)?.cast<String, dynamic>(),
      upstreams: upstreams,
      upstreamIds: upstreamIds,
      disabledMembers: {
        for (final binding in bindings)
          if (binding['enabled'] == false) binding['upstream_id'] as String,
      },
      weights: {
        for (final binding in bindings)
          binding['upstream_id'] as String: binding['weight'] as int? ?? 1,
      },
      downstreamCount: previous?['downstream_count'] as int? ?? 0,
    );
    // 保留服务端真实成员启停，而不仅是 disabled ID 投影。
    saved['upstreams'] = [
      for (var index = 0; index < bindings.length; index++)
        _bindingJson(
          upstreams.firstWhere((item) => item['id'] == upstreamIds[index]),
          upstreamIds[index],
          enabled: bindings[index]['enabled'] as bool,
          position: index,
          weight: bindings[index]['weight'] as int? ?? 1,
        ),
    ];
    return saved;
  }

  Future<http.Response> handle(http.Request request) async {
    requests.add(request);
    final path = request.url.path;
    final segments = request.url.pathSegments;
    if (request.method == 'GET' && path == '/admin/policies') {
      return http.Response(
        jsonEncode({
          'policies': [for (final policy in policies) _summary(policy)],
        }),
        200,
      );
    }
    if (request.method == 'GET' && path == '/admin/upstreams') {
      return http.Response(jsonEncode({'upstreams': upstreams}), 200);
    }
    if (request.method == 'GET' && path == '/admin/downstreams') {
      return http.Response(
        jsonEncode({
          'downstreams': [
            for (final policy in policies)
              if ((policy['downstream_count'] as int? ?? 0) > 0) ...[
                {
                  'id': 'd1',
                  'name': 'public-a',
                  'policy_id': policy['id'],
                  'enabled': true,
                },
                {
                  'id': 'd2',
                  'name': 'public-b',
                  'policy_id': policy['id'],
                  'enabled': true,
                },
              ],
          ],
        }),
        200,
      );
    }
    if (segments.length == 3 &&
        segments[0] == 'admin' &&
        segments[1] == 'policies') {
      final id = segments[2];
      final previous = policies
          .where((policy) => policy['id'] == id)
          .firstOrNull;
      if (previous == null) return http.Response('{}', 404);
      if (request.method == 'GET') {
        return http.Response(jsonEncode(_detail(previous)), 200);
      }
      if (request.method == 'PUT') {
        if (failWrites) return _rejected();
        if (writeGate != null) await writeGate!.future;
        final write = jsonDecode(request.body) as Map<String, dynamic>;
        final saved = _saved(id, write, previous: previous);
        policies = [
          for (final policy in policies)
            if (policy['id'] == id) saved else policy,
        ];
        return http.Response(jsonEncode(_detail(saved)), 200);
      }
      if (request.method == 'DELETE') {
        if (rejectDelete) {
          return http.Response.bytes(
            utf8.encode(
              jsonEncode({
                'error': {
                  'code': 'policy_in_use',
                  'message': '分组仍被下游引用',
                  'retryable': false,
                  'details': {
                    'downstreams': [
                      {'id': 'd1', 'name': 'public-a'},
                      {'id': 'd2', 'name': 'public-b'},
                    ],
                  },
                },
              }),
            ),
            409,
          );
        }
        policies = policies.where((policy) => policy['id'] != id).toList();
        return http.Response('', 204);
      }
    }
    if (request.method == 'POST' && path == '/admin/policies') {
      if (failWrites) return _rejected();
      if (writeGate != null) await writeGate!.future;
      final write = jsonDecode(request.body) as Map<String, dynamic>;
      final saved = _saved('generated-${++_generated}', write);
      policies = [...policies, saved];
      return http.Response(jsonEncode(_detail(saved)), 201);
    }
    return http.Response('{}', 404);
  }

  http.Response _rejected() => http.Response(
    jsonEncode({
      'error': {
        'code': 'invalid_request',
        'message': 'write rejected',
        'field': 'name',
        'retryable': false,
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

  int get listLoads => requests
      .where(
        (request) =>
            request.method == 'GET' && request.url.path == '/admin/policies',
      )
      .length;
}

Map<String, dynamic> _config({
  int maxAttempts = 4,
  List<String> retryOn = const ['transport', 'status_429', 'status_5xx'],
}) => {'max_attempts': maxAttempts, 'retry_on': retryOn, 'retry_backoff_ms': 0};

Future<void> _pump(
  WidgetTester tester,
  _Server server, {
  DraftGuardRegistry? registry,
  bool active = true,
}) => pumpPage(
  tester,
  PoliciesPage(
    client: server.client(),
    onOpenSettings: () {},
    draftRegistry: registry,
    active: active,
  ),
);

Future<void> _enter(WidgetTester tester, Finder finder, String value) async {
  await tester.ensureVisible(finder);
  await tester.enterText(finder, value);
  await tester.pump();
}

Future<void> _tap(WidgetTester tester, Finder finder) async {
  await Scrollable.ensureVisible(tester.element(finder), alignment: 0.5);
  await tester.pump();
  await tester.tap(finder);
  await tester.pump();
}

Future<void> _openCreate(WidgetTester tester) async {
  await tester.tap(find.byKey(const Key('policies-create')));
  await tester.pumpAndSettle();
}

Future<void> _selectOption(WidgetTester tester, String id) async {
  await _tap(tester, find.byKey(Key('policy-upstream-name-$id')));
}

Future<void> _selectDropdown(WidgetTester tester, Key key, String label) async {
  await _tap(tester, find.byKey(key));
  await tester.pumpAndSettle();
  final option = find.text(label).last;
  final itemRect = tester.getRect(option);
  final scrollable = find.descendant(
    of: find.byType(CompositedTransformFollower).last,
    matching: find.byType(SingleChildScrollView),
  );
  final scrollRect = tester.getRect(scrollable);
  if (itemRect.top < scrollRect.top || itemRect.bottom > scrollRect.bottom) {
    await tester.drag(
      scrollable,
      Offset(0, -(itemRect.center.dy - scrollRect.center.dy)),
    );
    await tester.pumpAndSettle();
  }
  await tester.tap(option);
  await tester.pumpAndSettle();
}

Future<void> _save(WidgetTester tester, [String label = '创建']) async {
  await _tap(tester, find.text(label));
  await tester.pumpAndSettle();
}

Map<String, dynamic> _capUpstream(
  String id, {
  String protocol = 'chat_completions',
  String vision = 'unknown',
  bool levelsKnown = false,
  List<String> levels = const [],
  String support = 'unknown',
  String off = 'unknown',
  String budget = 'unknown',
  List<Map<String, String>> efforts = const [],
}) => {
  ...upstreamJson(
    id: id,
    name: 'Upstream $id',
    protocol: protocol,
    efforts: efforts,
  ),
  'capabilities': {
    'vision': vision,
    'reasoning': {
      'support': support,
      'levels_known': levelsKnown,
      'levels': levelsKnown ? levels : null,
      'supports_off': off,
      'supports_budget': budget,
    },
  },
};

void main() {
  testWidgets('列表采用 Upstream 页头摘要带与纵向 HoverCard，并显示完整分组摘要', (tester) async {
    final upstreams = [
      upstreamJson(id: 'u1', name: 'Alpha'),
      upstreamJson(id: 'u2', name: 'Beta'),
    ];
    final server = _Server(
      upstreams: upstreams,
      policies: [
        _policyJson(
          id: 'p1',
          name: 'Primary',
          note: 'production pool',
          upstreams: upstreams,
          upstreamIds: const ['u1', 'u2'],
          downstreamCount: 2,
        ),
        _policyJson(
          id: 'p2',
          name: 'Backup',
          note: 'standby',
          enabled: false,
          mode: 'round_robin',
          upstreams: upstreams,
        ),
        _policyJson(
          id: 'p3',
          name: 'Adaptive',
          mode: 'adaptive',
          config: _config(),
          upstreams: upstreams,
        ),
      ],
    );
    await _pump(tester, server);

    expect(find.byType(PageHeader), findsOneWidget);
    expect(tester.widget<PageHeader>(find.byType(PageHeader)).crumb, isNull);
    expect(find.byType(SummaryBand), findsOneWidget);
    expect(find.byType(HoverCard), findsNWidgets(3));
    expect(find.text('分组'), findsOneWidget);
    expect(find.text('已配置 3 个分组'), findsOneWidget);
    expect(find.text('故障转移'), findsOneWidget);
    expect(find.text('轮询'), findsOneWidget);
    expect(find.text('自适应'), findsOneWidget);
    expect(find.text('自定义'), findsNothing);
    expect(find.text('自适应: 1'), findsOneWidget);
    expect(find.text('随机: 0'), findsNothing);
    expect(find.text('上游模型 2 个 · 下游引用 2 个'), findsOneWidget);
    expect(
      tester.getSize(find.byKey(const Key('policy-p1'))).height,
      lessThanOrEqualTo(80),
    );

    await tester.enterText(
      find.byKey(const Key('summary-search-field')),
      'standby ',
    );
    await tester.pump();
    expect(find.text('Primary'), findsNothing);
    expect(find.text('Backup'), findsOneWidget);
    expect(find.text('Adaptive'), findsNothing);

    await tester.tap(find.byKey(const Key('policies-toggle-disabled')));
    await tester.pump();
    expect(find.text('Backup'), findsNothing);
    expect(find.text('没有符合当前搜索与过滤条件的分组。'), findsOneWidget);
  });

  testWidgets('搜索关键字进入编辑并取消返回后芯片与过滤结果保持一致', (tester) async {
    final upstreams = [
      upstreamJson(id: 'u1', name: 'Alpha', nativeModel: 'gpt-alpha'),
      upstreamJson(id: 'u2', name: 'Beta', nativeModel: 'gpt-beta'),
    ];
    final server = _Server(
      upstreams: upstreams,
      policies: [
        _policyJson(
          id: 'p1',
          name: 'Primary standby',
          note: 'primary',
          upstreams: upstreams,
          upstreamIds: const ['u1'],
        ),
        _policyJson(
          id: 'p2',
          name: 'Secondary pool',
          note: 'secondary',
          upstreams: upstreams,
          upstreamIds: const ['u2'],
        ),
      ],
    );
    await _pump(tester, server);

    await tester.enterText(
      find.byKey(const Key('summary-search-field')),
      'standby ',
    );
    await tester.pump();
    expect(find.text('Primary standby'), findsOneWidget);
    expect(find.text('Secondary pool'), findsNothing);

    await tester.tap(find.byTooltip('编辑分组').first);
    await tester.pumpAndSettle();
    expect(find.byType(FormPage), findsOneWidget);

    await _tap(tester, find.text('取消').last);
    await tester.pumpAndSettle();

    expect(find.byType(FormPage), findsNothing);
    expect(find.text('standby'), findsOneWidget);
    expect(find.text('Primary standby'), findsOneWidget);
    expect(find.text('Secondary pool'), findsNothing);

    await _tap(tester, find.text('standby'));
    expect(find.text('standby'), findsNothing);
    expect(find.text('Primary standby'), findsOneWidget);
    expect(find.text('Secondary pool'), findsOneWidget);
  });

  testWidgets('复选目录去重，按钮排序和成员启停随分组本体一次 POST 聚合保存', (tester) async {
    final server = _Server(
      upstreams: [
        upstreamJson(id: 'u1', name: 'Alpha', nativeModel: 'gpt-alpha'),
        upstreamJson(id: 'u2', name: 'Beta', nativeModel: 'gpt-beta'),
      ],
    );
    await _pump(tester, server);
    await _openCreate(tester);

    expect(find.byType(FormPage), findsOneWidget);
    expect(find.byType(CollapsibleSection), findsNWidgets(6));
    expect(find.text('拖拽顺序'), findsOneWidget);
    expect(find.text('启用分组'), findsNothing);
    await _enter(
      tester,
      find.byKey(const Key('policy-name-field')),
      'Ordered pool',
    );
    await _enter(
      tester,
      find.byKey(const Key('policy-note-field')),
      'ordered note',
    );
    await _selectOption(tester, 'u1');
    await _selectOption(tester, 'u2');
    expect(find.byKey(const Key('policy-upstream-option-u1')), findsOneWidget);
    expect(find.byKey(const Key('policy-member-u1')), findsOneWidget);
    expect(
      tester.getRect(find.byKey(const Key('policy-upstreams-section'))).top,
      lessThan(
        tester.getRect(find.byKey(const Key('policy-strategy-section'))).top,
      ),
    );
    expect(
      find.descendant(
        of: find.byKey(const Key('policy-upstreams-section')),
        matching: find.byKey(const Key('policy-member-u1')),
      ),
      findsNothing,
    );
    expect(
      find.descendant(
        of: find.byKey(const Key('policy-strategy-section')),
        matching: find.byKey(const Key('policy-member-u1')),
      ),
      findsOneWidget,
    );
    expect(
      find.descendant(
        of: find.byKey(const Key('policy-member-order-section')),
        matching: find.byKey(const Key('policy-member-u1')),
      ),
      findsOneWidget,
    );
    expect(
      tester
          .widget<Checkbox>(find.byKey(const Key('policy-upstream-option-u1')))
          .value,
      isTrue,
    );
    final catalogRow = tester.getRect(
      find.byKey(const Key('policy-upstream-card-u1')),
    );
    final catalogGrid = tester.getRect(
      find.byKey(const Key('policy-upstream-catalog-list')),
    );
    expect(catalogRow.height, 104);
    expect(catalogRow.width, closeTo((catalogGrid.width - 32) / 3, 1));
    expect(catalogGrid.height, lessThan(150));
    expect(
      tester.getRect(find.byKey(const Key('policy-upstream-native-u1'))).top,
      greaterThan(
        tester.getRect(find.byKey(const Key('policy-upstream-name-u1'))).bottom,
      ),
    );
    expect(
      tester.getRect(find.byKey(const Key('policy-upstream-url-u1'))).top,
      greaterThan(
        tester
            .getRect(find.byKey(const Key('policy-upstream-native-u1')))
            .bottom,
      ),
    );
    expect(find.byKey(const Key('upstream-avatar-default')), findsNWidgets(2));

    await _tap(tester, find.byKey(const Key('policy-member-up-u2')));
    await _tap(tester, find.byKey(const Key('policy-member-toggle-u1')));
    await _save(tester);

    expect(server.writes, hasLength(1));
    expect(server.writes.single.method, 'POST');
    expect(server.writes.single.url.path, '/admin/policies');
    expect(server.writeBody(), {
      'name': 'Ordered pool',
      'note': 'ordered note',
      'enabled': true,
      'mode': 'failover',
      'config': {
        'max_attempts': 0,
        'retry_on': retryConditions,
        'retry_backoff_ms': 0,
      },
      'upstreams': [
        {'upstream_id': 'u2', 'enabled': true, 'weight': 1},
        {'upstream_id': 'u1', 'enabled': false, 'weight': 1},
      ],
    });
    expect(find.text('Ordered pool'), findsOneWidget);
  });

  testWidgets('三列目录使用上游内置真实 Logo', (tester) async {
    final upstreams = [
      {
        ...upstreamJson(id: 'u1', name: 'OpenAI'),
        'logo': const {'kind': 'builtin', 'vendor': 'openai'},
      },
      {
        ...upstreamJson(id: 'u2', name: 'Claude', protocol: 'anthropic'),
        'logo': const {'kind': 'builtin', 'vendor': 'anthropic'},
      },
      {
        ...upstreamJson(id: 'u3', name: 'Gemini'),
        'logo': const {'kind': 'builtin', 'vendor': 'gemini'},
      },
    ];
    final server = _Server(policies: const [], upstreams: upstreams);
    await _pump(tester, server);
    await _openCreate(tester);
    expect(
      find.byKey(const Key('upstream-avatar-builtin-openai')),
      findsOneWidget,
    );
    expect(
      find.byKey(const Key('upstream-avatar-builtin-anthropic')),
      findsOneWidget,
    );
    expect(
      find.byKey(const Key('upstream-avatar-builtin-gemini')),
      findsOneWidget,
    );
    final first = tester.getRect(
      find.byKey(const Key('policy-upstream-card-u1')),
    );
    final second = tester.getRect(
      find.byKey(const Key('policy-upstream-card-u2')),
    );
    final third = tester.getRect(
      find.byKey(const Key('policy-upstream-card-u3')),
    );
    expect(first.center.dy, closeTo(second.center.dy, 0.1));
    expect(second.center.dy, closeTo(third.center.dy, 0.1));
    expect(first.width, closeTo(second.width, 0.1));
    expect(second.width, closeTo(third.width, 0.1));
  });

  testWidgets('故障转移、轮询和粘性故障转移可拖动成员并按新顺序保存', (tester) async {
    final server = _Server(
      policies: const [],
      upstreams: [
        upstreamJson(id: 'u1', name: 'Alpha', nativeModel: 'gpt-alpha'),
        upstreamJson(id: 'u2', name: 'Beta', nativeModel: 'gpt-beta'),
      ],
    );
    await _pump(tester, server);
    for (final entry in const {
      'failover': '故障转移',
      'round_robin': '轮询',
      'sticky_failover': '粘性故障转移',
    }.entries) {
      await _openCreate(tester);
      await _enter(
        tester,
        find.byKey(const Key('policy-name-field')),
        'Drag ${entry.key}',
      );
      await _selectDropdown(
        tester,
        const Key('policy-mode-field'),
        entry.value,
      );
      await _selectOption(tester, 'u1');
      await _selectOption(tester, 'u2');
      expect(find.byKey(const Key('policy-member-drag-u1')), findsOneWidget);
      expect(find.byKey(const Key('policy-member-drag-u2')), findsOneWidget);

      final handle = find.byKey(const Key('policy-member-drag-u1'));
      await tester.ensureVisible(handle);
      await tester.pumpAndSettle();
      final barRect = tester.getRect(handle);
      expect(barRect.width, greaterThan(300));
      expect(
        tester
            .getRect(find.byKey(const Key('policy-member-drag-icon-u1')))
            .left,
        lessThan(barRect.left + 40),
      );
      final gesture = await tester.startGesture(tester.getCenter(handle));
      await tester.pump();
      for (var step = 0; step < 5; step++) {
        await gesture.moveBy(const Offset(0, 26));
        await tester.pump(const Duration(milliseconds: 50));
      }
      await gesture.up();
      await tester.pumpAndSettle();
      await _save(tester);
      expect(server.writeBody()['mode'], entry.key);
      expect(server.writeBody()['upstreams'], [
        {'upstream_id': 'u2', 'enabled': true, 'weight': 1},
        {'upstream_id': 'u1', 'enabled': true, 'weight': 1},
      ]);
    }

    await _openCreate(tester);
    await _selectDropdown(tester, const Key('policy-mode-field'), '随机');
    await _selectOption(tester, 'u1');
    expect(find.byKey(const Key('policy-member-drag-u1')), findsNothing);
  });

  testWidgets('唯一调度模式下拉完整展示十二种 mode 与中文标签', (tester) async {
    final server = _Server(policies: const []);
    await _pump(tester, server);
    await _openCreate(tester);
    final dropdown = tester.widget<StyledDropdown>(
      find.descendant(
        of: find.byKey(const Key('policy-mode-field')),
        matching: find.byType(StyledDropdown),
      ),
    );
    expect(dropdown.options, selectionOrders);
    expect(dropdown.tooltipOf, isNotNull);
    for (final order in selectionOrders) {
      expect(dropdown.tooltipOf!(order), policyModeDescription(order));
    }
    await _tap(tester, find.byKey(const Key('policy-mode-field')));
    for (final order in selectionOrders) {
      expect(find.text(policyModeLabel(order)), findsWidgets);
    }
  });

  testWidgets('sticky_failover 摘要搜索与拷贝使用统一默认配置', (tester) async {
    final upstreams = [upstreamJson(id: 'u1', name: 'Alpha')];
    final server = _Server(
      upstreams: upstreams,
      policies: [
        _policyJson(
          id: 'p1',
          name: 'Sticky source',
          mode: 'sticky_failover',
          upstreams: upstreams,
          upstreamIds: const ['u1'],
        ),
        _policyJson(
          id: 'p2',
          name: 'Ordered source',
          upstreams: upstreams,
          upstreamIds: const ['u1'],
        ),
      ],
    );
    await _pump(tester, server);

    expect(find.text('粘性故障转移'), findsOneWidget);
    expect(find.text('粘性故障转移: 1'), findsOneWidget);
    expect(
      tester.getSize(find.byKey(const Key('policy-p1'))).height,
      lessThanOrEqualTo(80),
    );
    await tester.enterText(
      find.byKey(const Key('summary-search-field')),
      '粘性故障转移 ',
    );
    await tester.pump();
    expect(find.text('Sticky source'), findsOneWidget);
    expect(find.text('Ordered source'), findsNothing);
    await tester.enterText(
      find.byKey(const Key('summary-search-field')),
      'sticky_failover ',
    );
    await tester.pump();
    expect(find.text('Sticky source'), findsOneWidget);

    await tester.tap(find.byTooltip('拷贝创建'));
    await tester.pumpAndSettle();
    final dropdown = tester.widget<StyledDropdown>(
      find.descendant(
        of: find.byKey(const Key('policy-mode-field')),
        matching: find.byType(StyledDropdown),
      ),
    );
    expect(dropdown.value, 'sticky_failover');
    expect(find.text('失败切换；上游完整成功后保持为后续首选，恢复后不自动回切'), findsOneWidget);
    expect(
      tester
          .widget<TextFormField>(
            find.byKey(const Key('policy-max-attempts-field')),
          )
          .controller!
          .text,
      '0',
    );
    for (final condition in retryConditions) {
      expect(
        tester
            .widget<CheckboxListTile>(
              find.byKey(Key('policy-retry-$condition')),
            )
            .value,
        isTrue,
      );
    }
    for (final name in const ['adaptive', 'affinity', 'cost', 'rule']) {
      expect(find.byKey(Key('policy-$name-field')), findsNothing);
    }

    await _save(tester);
    expect(server.writes.single.method, 'POST');
    expect(server.writeBody()['name'], 'Sticky source-copy');
    expect(server.writeBody()['mode'], 'sticky_failover');
    expect(server.writeBody()['config'], {
      'max_attempts': 0,
      'retry_on': retryConditions,
      'retry_backoff_ms': 0,
    });
    expect(server.writeBody().containsKey('id'), isFalse);
  });

  testWidgets('加权成员校验并保存 weight，切到非加权顺序仍保留权重', (tester) async {
    final server = _Server(policies: const []);
    await _pump(tester, server);
    await _openCreate(tester);
    await _enter(
      tester,
      find.byKey(const Key('policy-name-field')),
      'Weighted',
    );
    await _selectOption(tester, 'u1');
    await _selectDropdown(tester, const Key('policy-mode-field'), '加权随机');
    final weight = find.byKey(const Key('policy-member-weight-u1'));
    expect(weight, findsOneWidget);
    await _enter(tester, weight, '0');
    await _save(tester);
    expect(find.text('权重必须是 1 至 10000 的整数'), findsOneWidget);
    expect(server.writes, isEmpty);
    await _enter(tester, weight, '250');
    await _selectDropdown(tester, const Key('policy-mode-field'), '加权轮询');
    expect(weight, findsOneWidget);
    await _selectDropdown(tester, const Key('policy-mode-field'), '轮询');
    expect(weight, findsNothing);
    await _save(tester);
    expect(server.writeBody()['mode'], 'round_robin');
    expect(server.writeBody()['config'].containsKey('order'), isFalse);
    expect(server.writeBody()['upstreams'], [
      {'upstream_id': 'u1', 'enabled': true, 'weight': 250},
    ]);
  });

  testWidgets('专属结构化配置按 mode 显示、校验并在切换后保留且只提交当前配置', (tester) async {
    final server = _Server(policies: const []);
    await _pump(tester, server);
    await _openCreate(tester);
    await _enter(
      tester,
      find.byKey(const Key('policy-name-field')),
      'Advanced',
    );
    await _selectOption(tester, 'u1');
    const fields = <String, String>{
      '自适应': 'policy-adaptive-min-samples-field',
      '会话亲和': 'policy-affinity-headers-field',
      '成本优先': 'policy-cost-currency-field',
      '规则路由': 'policy-rule-editor',
    };
    for (final entry in fields.entries) {
      await _selectDropdown(tester, const Key('policy-mode-field'), entry.key);
      for (final field in fields.values) {
        expect(
          find.byKey(Key(field)),
          field == entry.value ? findsOneWidget : findsNothing,
        );
      }
    }
    await _selectDropdown(tester, const Key('policy-mode-field'), '自适应');
    await _enter(
      tester,
      find.byKey(const Key('policy-adaptive-min-samples-field')),
      '0',
    );
    await _save(tester);
    expect(find.text('必须是大于或等于 1 的整数'), findsOneWidget);
    expect(server.writes, isEmpty);
    await _enter(
      tester,
      find.byKey(const Key('policy-adaptive-min-samples-field')),
      '5',
    );
    await _selectDropdown(tester, const Key('policy-mode-field'), '成本优先');
    await _enter(
      tester,
      find.byKey(const Key('policy-cost-currency-field')),
      'USD',
    );
    await _enter(
      tester,
      find.byKey(const Key('policy-cost-output-tokens-field')),
      '512',
    );
    await _selectDropdown(tester, const Key('policy-mode-field'), '会话亲和');
    await _enter(
      tester,
      find.byKey(const Key('policy-affinity-headers-field')),
      'x-session',
    );
    await _enter(
      tester,
      find.byKey(const Key('policy-affinity-body-paths-field')),
      '/metadata/session',
    );
    await _selectDropdown(tester, const Key('policy-mode-field'), '规则路由');
    await _tap(tester, find.byKey(const Key('policy-rule-add')));
    await _enter(tester, find.byKey(const Key('policy-rule-name-0')), 'cn');
    await _tap(tester, find.byKey(const Key('policy-rule-condition-add-0')));
    await _selectDropdown(
      tester,
      const Key('policy-rule-condition-source-0-0'),
      'header',
    );
    await _enter(
      tester,
      find.byKey(const Key('policy-rule-condition-key-0-0')),
      'x-region',
    );
    await _enter(
      tester,
      find.byKey(const Key('policy-rule-condition-value-0-0')),
      'cn',
    );
    await _enter(
      tester,
      find.byKey(const Key('policy-rule-where-regions-0')),
      'cn',
    );
    await _enter(
      tester,
      find.byKey(const Key('policy-rule-where-capabilities-0')),
      'tools',
    );
    await _selectDropdown(
      tester,
      const Key('policy-rule-unmatched-field'),
      '使用全部候选',
    );

    await _selectDropdown(tester, const Key('policy-mode-field'), '自适应');
    expect(
      tester
          .widget<TextFormField>(
            find.byKey(const Key('policy-adaptive-min-samples-field')),
          )
          .controller!
          .text,
      '5',
    );
    await _selectDropdown(tester, const Key('policy-mode-field'), '成本优先');
    expect(
      tester
          .widget<TextFormField>(
            find.byKey(const Key('policy-cost-output-tokens-field')),
          )
          .controller!
          .text,
      '512',
    );
    await _selectDropdown(tester, const Key('policy-mode-field'), '会话亲和');
    expect(
      tester
          .widget<TextFormField>(
            find.byKey(const Key('policy-affinity-headers-field')),
          )
          .controller!
          .text,
      'x-session',
    );
    await _selectDropdown(tester, const Key('policy-mode-field'), '规则路由');
    expect(
      tester
          .widget<TextFormField>(find.byKey(const Key('policy-rule-name-0')))
          .controller!
          .text,
      'cn',
    );

    await _selectDropdown(tester, const Key('policy-mode-field'), '粘性故障转移');
    for (final field in fields.values) {
      expect(find.byKey(Key(field)), findsNothing);
    }
    server.failWrites = true;
    await _save(tester);
    expect(find.textContaining('write rejected'), findsWidgets);
    await _selectDropdown(tester, const Key('policy-mode-field'), '规则路由');
    expect(
      tester
          .widget<TextFormField>(find.byKey(const Key('policy-rule-name-0')))
          .controller!
          .text,
      'cn',
    );
    await _selectDropdown(tester, const Key('policy-mode-field'), '粘性故障转移');
    server.failWrites = false;
    await _save(tester);
    expect(server.writeBody()['mode'], 'sticky_failover');
    expect(server.writeBody()['config'], {
      'max_attempts': 0,
      'retry_on': retryConditions,
      'retry_backoff_ms': 0,
    });
  });

  testWidgets('高级配置保存失败保留并在成功后拷贝，成员 weight 不丢失', (tester) async {
    final upstreams = [upstreamJson(id: 'u1', name: 'Alpha')];
    final server = _Server(
      upstreams: upstreams,
      policies: [
        _policyJson(
          id: 'p1',
          name: 'Adaptive source',
          mode: 'adaptive',
          config: {
            ..._config(),
            'adaptive': {'min_samples': 5},
          },
          upstreams: upstreams,
          upstreamIds: const ['u1'],
          weights: const {'u1': 7},
        ),
      ],
    )..failWrites = true;
    await _pump(tester, server);
    await tester.tap(find.byTooltip('编辑分组'));
    await tester.pumpAndSettle();
    final adaptiveInput = find.byKey(
      const Key('policy-adaptive-min-samples-field'),
    );
    expect(tester.widget<TextFormField>(adaptiveInput).controller!.text, '5');
    await _enter(tester, adaptiveInput, '9');
    await _save(tester, '保存');
    expect(find.textContaining('write rejected'), findsWidgets);
    expect(tester.widget<TextFormField>(adaptiveInput).controller!.text, '9');
    server.failWrites = false;
    await _save(tester, '保存');
    expect(server.writeBody()['config']['adaptive'], {
      'min_samples': 9,
      'explore_every': 16,
      'default_output_tokens': 1024,
      'half_life_seconds': 300,
    });
    expect(server.writeBody()['upstreams'].single['weight'], 7);
    await tester.tap(find.byTooltip('拷贝创建'));
    await tester.pumpAndSettle();
    expect(tester.widget<TextFormField>(adaptiveInput).controller!.text, '9');
    await _selectDropdown(tester, const Key('policy-mode-field'), '加权随机');
    expect(
      tester
          .widget<TextField>(
            find.descendant(
              of: find.byKey(const Key('policy-member-weight-u1')),
              matching: find.byType(TextField),
            ),
          )
          .controller!
          .text,
      '7',
    );
  });

  testWidgets('加权、配额和成本模式展示对应成员配置并保存成本参数', (tester) async {
    final upstreams = [
      {
        ...upstreamJson(id: 'u1', name: 'Alpha'),
        'routing': const {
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
        },
      },
    ];
    final server = _Server(policies: const [], upstreams: upstreams);
    await _pump(tester, server);
    await _openCreate(tester);
    await _enter(
      tester,
      find.byKey(const Key('policy-name-field')),
      'Routed pool',
    );
    await _selectOption(tester, 'u1');

    await _selectDropdown(tester, const Key('policy-mode-field'), '加权随机');
    expect(find.text('成员权重'), findsOneWidget);
    expect(find.byKey(const Key('policy-member-weight-u1')), findsOneWidget);
    await _selectDropdown(tester, const Key('policy-mode-field'), '配额感知');
    expect(find.text('上游配额'), findsOneWidget);
    expect(find.textContaining('60 请求/分'), findsOneWidget);
    expect(find.byKey(const Key('policy-member-weight-u1')), findsNothing);
    await _selectDropdown(tester, const Key('policy-mode-field'), '成本优先');
    expect(find.textContaining('输入 100'), findsOneWidget);
    expect(find.textContaining('缓存 20'), findsOneWidget);
    expect(find.textContaining('单次请求 3'), findsOneWidget);
    await _enter(
      tester,
      find.byKey(const Key('policy-cost-currency-field')),
      'USD',
    );
    await _enter(
      tester,
      find.byKey(const Key('policy-cost-output-tokens-field')),
      '512',
    );
    await _enter(
      tester,
      find.byKey(const Key('policy-cost-cache-read-tokens-field')),
      '-1',
    );
    await _save(tester);
    expect(find.text('必须是大于或等于 0 的整数'), findsOneWidget);
    expect(server.writes, isEmpty);
    await _enter(
      tester,
      find.byKey(const Key('policy-cost-cache-read-tokens-field')),
      '256',
    );
    await _save(tester);
    expect(server.writeBody()['config']['cost'], {
      'currency': 'USD',
      'default_output_tokens': 512,
      'default_cache_read_tokens': 256,
    });
  });

  testWidgets('会话亲和与规则路由通过结构化控件提交完整配置', (tester) async {
    final server = _Server(policies: const []);
    await _pump(tester, server);
    await _openCreate(tester);
    await _enter(
      tester,
      find.byKey(const Key('policy-name-field')),
      'Affinity pool',
    );
    await _selectOption(tester, 'u1');
    await _selectDropdown(tester, const Key('policy-mode-field'), '会话亲和');
    await _enter(
      tester,
      find.byKey(const Key('policy-affinity-headers-field')),
      'x-session-id, x-tenant-id',
    );
    await _enter(
      tester,
      find.byKey(const Key('policy-affinity-body-paths-field')),
      '/metadata/session, /user/id',
    );
    await _selectDropdown(
      tester,
      const Key('policy-affinity-fallback-field'),
      '轮询',
    );
    await _save(tester);
    expect(server.writeBody()['config']['affinity'], {
      'headers': ['x-session-id', 'x-tenant-id'],
      'body_paths': ['/metadata/session', '/user/id'],
      'fallback': 'round_robin',
    });

    await _openCreate(tester);
    await _enter(
      tester,
      find.byKey(const Key('policy-name-field')),
      'Rule pool',
    );
    await _selectOption(tester, 'u1');
    await _selectDropdown(tester, const Key('policy-mode-field'), '规则路由');
    await _tap(tester, find.byKey(const Key('policy-rule-add')));
    await _enter(
      tester,
      find.byKey(const Key('policy-rule-name-0')),
      'duplicate',
    );
    await _tap(tester, find.byKey(const Key('policy-rule-add')));
    await _enter(
      tester,
      find.byKey(const Key('policy-rule-name-1')),
      'duplicate',
    );
    await _save(tester);
    expect(find.text('规则名称不能重复'), findsOneWidget);
    expect(server.writes, hasLength(1));
    await _tap(tester, find.byKey(const Key('policy-rule-remove-1')));
    await _save(tester);
    expect(server.writeBody()['config']['rule'], {
      'rules': [
        {
          'name': 'duplicate',
          'when': <dynamic>[],
          'where': {
            'regions': <dynamic>[],
            'compliance': <dynamic>[],
            'capabilities': <dynamic>[],
            'tags': <String, dynamic>{},
          },
          'percent': 0,
        },
      ],
      'unmatched': 'reject',
      'fallback_order': 'failover',
      'timezone': 'Local',
      'continue_on_empty': false,
    });
  });

  testWidgets('后备模式动态展示权重、自适应、成本及嵌套会话配置并完整保存', (tester) async {
    final server = _Server(policies: const []);
    await _pump(tester, server);

    await _openCreate(tester);
    await _enter(
      tester,
      find.byKey(const Key('policy-name-field')),
      'Session adaptive fallback',
    );
    await _selectOption(tester, 'u1');
    await _selectDropdown(tester, const Key('policy-mode-field'), '会话亲和');
    await _selectDropdown(
      tester,
      const Key('policy-affinity-fallback-field'),
      '自适应',
    );
    expect(find.text('后备自适应参数'), findsOneWidget);
    await _enter(
      tester,
      find.byKey(const Key('policy-adaptive-min-samples-field')),
      '7',
    );
    await _save(tester);
    expect(server.writeBody()['config']['affinity']['fallback'], 'adaptive');
    expect(server.writeBody()['config']['adaptive']['min_samples'], 7);
    expect(server.writeBody()['config'].containsKey('cost'), isFalse);

    await _openCreate(tester);
    await _enter(
      tester,
      find.byKey(const Key('policy-name-field')),
      'Session weighted fallback',
    );
    await _selectOption(tester, 'u1');
    await _selectOption(tester, 'u2');
    await _selectDropdown(tester, const Key('policy-mode-field'), '会话亲和');
    await _selectDropdown(
      tester,
      const Key('policy-affinity-fallback-field'),
      '加权随机',
    );
    expect(find.text('后备成员权重'), findsOneWidget);
    expect(find.byKey(const Key('policy-member-weight-u1')), findsOneWidget);
    await _enter(tester, find.byKey(const Key('policy-member-weight-u1')), '9');
    await _save(tester);
    expect(
      server.writeBody()['config']['affinity']['fallback'],
      'weighted_random',
    );
    expect(server.writeBody()['upstreams'][0]['weight'], 9);

    await _openCreate(tester);
    await _enter(
      tester,
      find.byKey(const Key('policy-name-field')),
      'Rule session cost fallback',
    );
    await _selectOption(tester, 'u1');
    await _selectDropdown(tester, const Key('policy-mode-field'), '规则路由');
    await _selectDropdown(
      tester,
      const Key('policy-rule-unmatched-field'),
      '使用全部候选',
    );
    await _selectDropdown(
      tester,
      const Key('policy-rule-fallback-field'),
      '会话亲和',
    );
    expect(find.text('后备会话键与调度'), findsOneWidget);
    await _selectDropdown(
      tester,
      const Key('policy-affinity-fallback-field'),
      '成本优先',
    );
    expect(find.text('后备成本估算'), findsOneWidget);
    await _enter(
      tester,
      find.byKey(const Key('policy-affinity-headers-field')),
      'x-tenant-id',
    );
    await _enter(
      tester,
      find.byKey(const Key('policy-cost-currency-field')),
      'USD',
    );
    await _enter(
      tester,
      find.byKey(const Key('policy-cost-output-tokens-field')),
      '512',
    );
    await _enter(
      tester,
      find.byKey(const Key('policy-cost-cache-read-tokens-field')),
      '128',
    );
    await _save(tester);
    final config = server.writeBody()['config'];
    expect(config['rule']['fallback_order'], 'session_affinity');
    expect(config['affinity'], {
      'headers': ['x-tenant-id'],
      'body_paths': <dynamic>[],
      'fallback': 'cost_first',
    });
    expect(config['cost'], {
      'currency': 'USD',
      'default_output_tokens': 512,
      'default_cache_read_tokens': 128,
    });
    expect(config.containsKey('adaptive'), isFalse);

    await _openCreate(tester);
    await _enter(
      tester,
      find.byKey(const Key('policy-name-field')),
      'Rejected rule fallback',
    );
    await _selectOption(tester, 'u1');
    await _selectDropdown(tester, const Key('policy-mode-field'), '规则路由');
    await _selectDropdown(
      tester,
      const Key('policy-rule-unmatched-field'),
      '使用全部候选',
    );
    await _selectDropdown(
      tester,
      const Key('policy-rule-fallback-field'),
      '加权随机',
    );
    expect(find.byKey(const Key('policy-member-weight-u1')), findsOneWidget);
    await _selectDropdown(
      tester,
      const Key('policy-rule-fallback-field'),
      '会话亲和',
    );
    await _selectDropdown(
      tester,
      const Key('policy-affinity-fallback-field'),
      '成本优先',
    );
    expect(find.text('后备会话键与调度'), findsOneWidget);
    expect(find.text('后备成本估算'), findsOneWidget);
    await _selectDropdown(
      tester,
      const Key('policy-rule-unmatched-field'),
      '拒绝未匹配请求',
    );
    expect(find.byKey(const Key('policy-member-weight-u1')), findsNothing);
    expect(find.text('后备会话键与调度'), findsNothing);
    expect(find.text('后备成本估算'), findsNothing);
    await _save(tester);
    final rejected = server.writeBody()['config'];
    expect(rejected['rule']['unmatched'], 'reject');
    expect(rejected.containsKey('affinity'), isFalse);
    expect(rejected.containsKey('cost'), isFalse);
    expect(rejected.containsKey('adaptive'), isFalse);
  });

  testWidgets('所有模式共享 0/1/N 尝试边界与有序 retry_on 校验', (tester) async {
    final server = _Server(policies: const []);
    await _pump(tester, server);
    await _openCreate(tester);
    await _enter(
      tester,
      find.byKey(const Key('policy-name-field')),
      'Retry pool',
    );
    await _selectOption(tester, 'u1');

    final attemptsField = find.byKey(const Key('policy-max-attempts-field'));
    expect(find.byKey(const Key('policy-mode-field')), findsOneWidget);
    expect(attemptsField, findsOneWidget);
    expect(tester.widget<TextFormField>(attemptsField).controller!.text, '0');
    for (final condition in retryConditions) {
      expect(
        tester
            .widget<CheckboxListTile>(
              find.byKey(Key('policy-retry-$condition')),
            )
            .value,
        isTrue,
      );
    }
    for (final condition in retryConditions) {
      expect(find.text(condition), findsNothing);
    }
    final firstRetry = tester.getCenter(
      find.byKey(const Key('policy-retry-transport')),
    );
    final secondRetry = tester.getCenter(
      find.byKey(const Key('policy-retry-status_401')),
    );
    final thirdRetry = tester.getCenter(
      find.byKey(const Key('policy-retry-status_403')),
    );
    expect(firstRetry.dy, closeTo(secondRetry.dy, 0.1));
    expect(secondRetry.dy, closeTo(thirdRetry.dy, 0.1));

    await _enter(tester, attemptsField, '-1');
    await _save(tester);
    expect(find.text('尝试次数必须是 0 至 32 的整数'), findsOneWidget);
    await _enter(tester, attemptsField, '33');
    await _save(tester);
    expect(find.text('尝试次数必须是 0 至 32 的整数'), findsOneWidget);
    expect(server.writes, isEmpty);

    await _enter(tester, attemptsField, '0');
    for (final condition in retryConditions) {
      await _tap(tester, find.byKey(Key('policy-retry-$condition')));
    }
    await _save(tester);
    expect(find.text('全部候选或多次尝试至少需要选择一个切换条件'), findsOneWidget);
    await _enter(tester, attemptsField, '2');
    await _save(tester);
    expect(find.text('全部候选或多次尝试至少需要选择一个切换条件'), findsOneWidget);
    expect(server.writes, isEmpty);

    await _tap(tester, find.byKey(const Key('policy-retry-status_5xx')));
    await _tap(tester, find.byKey(const Key('policy-retry-status_429')));
    await _selectDropdown(tester, const Key('policy-mode-field'), '轮询');
    await _save(tester);
    expect(server.writes, hasLength(1));
    expect(server.writeBody()['mode'], 'round_robin');
    expect(server.writeBody()['config'], {
      'max_attempts': 2,
      'retry_on': ['status_429', 'status_5xx'],
      'retry_backoff_ms': 0,
    });

    await _openCreate(tester);
    await _enter(
      tester,
      find.byKey(const Key('policy-name-field')),
      'Single attempt',
    );
    await _selectOption(tester, 'u1');
    await _enter(tester, attemptsField, '1');
    for (final condition in retryConditions) {
      await _tap(tester, find.byKey(Key('policy-retry-$condition')));
    }
    await _save(tester);
    expect(server.writes, hasLength(2));
    expect(server.writeBody()['config'], {
      'max_attempts': 1,
      'retry_on': <String>[],
      'retry_backoff_ms': 0,
    });
  });

  testWidgets('启用分组空成员会被拦截，所有模式都提交完整 config', (tester) async {
    final server = _Server(policies: const []);
    await _pump(tester, server);
    await _openCreate(tester);
    await _enter(
      tester,
      find.byKey(const Key('policy-name-field')),
      'Empty pool',
    );
    await _save(tester);
    expect(find.text('启用分组至少需要一个上游模型'), findsOneWidget);
    expect(server.writes, isEmpty);

    await _selectOption(tester, 'u1');
    await _enter(
      tester,
      find.byKey(const Key('policy-max-attempts-field')),
      '8',
    );
    await _selectDropdown(tester, const Key('policy-mode-field'), '故障转移');
    expect(find.byKey(const Key('policy-mode-field')), findsOneWidget);
    await _save(tester);
    expect(server.writeBody().containsKey('custom'), isFalse);
    expect(server.writeBody()['config'], {
      'max_attempts': 8,
      'retry_on': retryConditions,
      'retry_backoff_ms': 0,
    });
  });

  testWidgets('保存失败保留名称、成员顺序启停与 config 草稿，active 刷新不清脏表单', (tester) async {
    final registry = DraftGuardRegistry();
    final upstreams = [
      upstreamJson(id: 'u1', name: 'Alpha'),
      upstreamJson(id: 'u2', name: 'Beta'),
    ];
    final server = _Server(
      upstreams: upstreams,
      policies: [
        _policyJson(
          id: 'p1',
          name: 'Original',
          mode: 'round_robin',
          config: _config(),
          upstreams: upstreams,
          upstreamIds: const ['u1', 'u2'],
        ),
      ],
    )..failWrites = true;
    var active = true;
    late StateSetter setHostState;
    await pumpPage(
      tester,
      StatefulBuilder(
        builder: (context, setState) {
          setHostState = setState;
          return PoliciesPage(
            client: server.client(),
            onOpenSettings: () {},
            active: active,
            draftRegistry: registry,
          );
        },
      ),
    );
    await tester.tap(find.byTooltip('编辑分组'));
    await tester.pumpAndSettle();
    await _enter(
      tester,
      find.byKey(const Key('policy-name-field')),
      'Dirty draft',
    );
    await _tap(tester, find.byKey(const Key('policy-member-up-u2')));
    await _tap(tester, find.byKey(const Key('policy-member-toggle-u1')));
    await _enter(
      tester,
      find.byKey(const Key('policy-max-attempts-field')),
      '7',
    );
    await _save(tester, '保存');
    expect(find.textContaining('write rejected'), findsWidgets);
    expect(
      tester
          .widget<TextField>(
            find.descendant(
              of: find.byKey(const Key('policy-name-field')),
              matching: find.byType(TextField),
            ),
          )
          .controller!
          .text,
      'Dirty draft',
    );

    final loads = server.listLoads;
    setHostState(() => active = false);
    await tester.pump();
    setHostState(() => active = true);
    await tester.pumpAndSettle();
    expect(server.listLoads, loads);
    expect(find.byKey(const Key('policy-name-field')), findsOneWidget);

    final leave = registry.confirmLeave('policies', '切换页面');
    await tester.pumpAndSettle();
    expect(find.text('有未保存改动'), findsOneWidget);
    await tester.tap(find.text('继续编辑'));
    await tester.pumpAndSettle();
    expect(await leave, isFalse);

    server.failWrites = false;
    await _save(tester, '保存');
    expect(server.writes, hasLength(2));
    expect(server.writeBody()['name'], 'Dirty draft');
    expect(server.writeBody()['config'], {
      'max_attempts': 7,
      'retry_on': ['transport', 'status_429', 'status_5xx'],
      'retry_backoff_ms': 0,
    });
    expect(server.writeBody()['upstreams'], [
      {'upstream_id': 'u2', 'enabled': true, 'weight': 1},
      {'upstream_id': 'u1', 'enabled': false, 'weight': 1},
    ]);
  });

  testWidgets('保存中的 DraftGuard 拒绝离开，完成后允许关闭干净表单', (tester) async {
    final registry = DraftGuardRegistry();
    final upstreams = [upstreamJson(id: 'u1', name: 'Alpha')];
    final server = _Server(
      upstreams: upstreams,
      policies: [
        _policyJson(
          id: 'p1',
          name: 'Busy pool',
          upstreams: upstreams,
          upstreamIds: const ['u1'],
        ),
      ],
    );
    await _pump(tester, server, registry: registry);
    await tester.tap(find.byTooltip('编辑分组'));
    await tester.pumpAndSettle();
    await _enter(
      tester,
      find.byKey(const Key('policy-name-field')),
      'Busy changed',
    );
    server.writeGate = Completer<void>();
    await tester.tap(find.text('保存'));
    await tester.pump();
    await tester.enterText(
      find.byKey(const Key('policy-name-field')),
      'late-edit-must-not-stick',
    );
    expect(
      tester
          .widget<TextField>(
            find.descendant(
              of: find.byKey(const Key('policy-name-field')),
              matching: find.byType(TextField),
            ),
          )
          .controller!
          .text,
      'Busy changed',
    );
    expect(await registry.confirmLeave('policies', '切换页面'), isFalse);
    expect(find.byKey(const Key('policy-name-field')), findsOneWidget);
    server.writeGate!.complete();
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('policy-name-field')), findsNothing);
    expect(await registry.confirmLeave('policies', '切换页面'), isTrue);
  });

  testWidgets('卡片启停先取详情并完整 PUT；删除 409 展示下游名称', (tester) async {
    final upstreams = [
      upstreamJson(id: 'u1', name: 'Alpha'),
      upstreamJson(id: 'u2', name: 'Beta'),
    ];
    final server = _Server(
      upstreams: upstreams,
      policies: [
        _policyJson(
          id: 'p1',
          name: 'Referenced',
          mode: 'round_robin',
          config: _config(),
          downstreamCount: 2,
          upstreams: upstreams,
          upstreamIds: const ['u1', 'u2'],
          disabledMembers: const {'u2'},
        ),
      ],
    )..rejectDelete = true;
    await _pump(tester, server);
    await tester.tap(find.byKey(const Key('policy-toggle-p1')));
    await tester.pumpAndSettle();

    expect(server.writes.single.method, 'PUT');
    expect(server.writeBody()['enabled'], isFalse);
    expect(server.writeBody()['mode'], 'round_robin');
    expect(server.writeBody()['config'], _config());
    expect(server.writeBody()['upstreams'], [
      {'upstream_id': 'u1', 'enabled': true, 'weight': 1},
      {'upstream_id': 'u2', 'enabled': false, 'weight': 1},
    ]);
    expect(find.text('上游模型 2 个 · 下游引用 2 个'), findsOneWidget);

    await tester.tap(find.byTooltip('删除分组'));
    await tester.pumpAndSettle();
    expect(find.textContaining('2 个下游引用'), findsOneWidget);
    await tester.tap(find.text('确认删除'));
    await tester.pumpAndSettle();
    expect(find.textContaining('public-a、public-b'), findsWidgets);
    expect(find.byKey(const Key('policy-p1')), findsOneWidget);

    server.rejectDelete = false;
    await tester.tap(find.byTooltip('删除分组'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('确认删除'));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('policy-p1')), findsNothing);
    expect(server.upstreams, hasLength(2));
  });

  testWidgets('拷贝读取详情并去重预填有序成员，按新建 POST 且不携带来源 id', (tester) async {
    final upstreams = [upstreamJson(id: 'u1', name: 'Alpha')];
    final server = _Server(
      upstreams: upstreams,
      policies: [
        _policyJson(
          id: 'p1',
          name: 'Source',
          note: 'copy me',
          enabled: false,
          mode: 'round_robin',
          config: _config(),
          upstreams: upstreams,
          upstreamIds: const ['u1'],
        ),
      ],
    );
    final bindings = server.policies.single['upstreams'] as List;
    server.policies.single['upstreams'] = [...bindings, bindings.single];
    await _pump(tester, server);
    await tester.tap(find.byTooltip('拷贝创建'));
    await tester.pumpAndSettle();
    expect(find.text('拷贝 Source'), findsOneWidget);
    expect(find.byKey(const Key('policy-member-u1')), findsOneWidget);
    await _enter(tester, find.byKey(const Key('policy-note-field')), 'changed');
    await _enter(tester, find.byKey(const Key('policy-note-field')), 'copy me');
    await tester.tap(find.text('取消'));
    await tester.pumpAndSettle();
    expect(find.text('有未保存改动'), findsNothing);
    await tester.tap(find.byTooltip('拷贝创建'));
    await tester.pumpAndSettle();
    await _save(tester);

    expect(server.writes.single.method, 'POST');
    expect(server.writeBody()['name'], 'Source-copy');
    expect(server.writeBody()['enabled'], isFalse);
    expect(server.writeBody()['mode'], 'round_robin');
    expect(server.writeBody()['config'], _config());
    expect(server.writeBody().containsKey('id'), isFalse);
    expect(server.writeBody()['upstreams'], [
      {'upstream_id': 'u1', 'enabled': true, 'weight': 1},
    ]);
  });

  testWidgets('取消编辑使用统一脏草稿确认，放弃后恢复纵向列表', (tester) async {
    final upstreams = [upstreamJson(id: 'u1', name: 'Alpha')];
    final server = _Server(
      upstreams: upstreams,
      policies: [
        _policyJson(
          id: 'p1',
          name: 'Cancel pool',
          upstreams: upstreams,
          upstreamIds: const ['u1'],
        ),
      ],
    );
    await _pump(tester, server);
    await tester.tap(find.byTooltip('编辑分组'));
    await tester.pumpAndSettle();
    await _enter(
      tester,
      find.byKey(const Key('policy-note-field')),
      'unsaved note',
    );
    await tester.tap(find.text('取消'));
    await tester.pumpAndSettle();
    expect(find.text('有未保存改动'), findsOneWidget);
    await tester.tap(find.text('继续编辑'));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('policy-note-field')), findsOneWidget);
    await tester.tap(find.text('取消'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('放弃并离开'));
    await tester.pumpAndSettle();
    expect(find.byType(FormPage), findsNothing);
    expect(find.byKey(const Key('policy-p1')), findsOneWidget);
  });

  testWidgets('最小窗口下目录、调度配置、成员按钮与提交动作均可访问且无溢出', (tester) async {
    tester.view.physicalSize = const Size(900, 600);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final server = _Server(
      policies: const [],
      upstreams: [
        upstreamJson(id: 'u1', name: 'Alpha', nativeModel: 'gpt-alpha'),
        upstreamJson(id: 'u2', name: 'Beta', nativeModel: 'gpt-beta'),
      ],
    );
    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(
          body: PoliciesPage(client: server.client(), onOpenSettings: () {}),
        ),
      ),
    );
    await tester.pumpAndSettle();
    await _openCreate(tester);
    await _enter(
      tester,
      find.byKey(const Key('policy-name-field')),
      'Narrow pool',
    );
    await _selectOption(tester, 'u1');
    await _selectOption(tester, 'u2');
    await _selectDropdown(tester, const Key('policy-mode-field'), '加权随机');
    expect(find.byKey(const Key('policy-member-weight-u1')), findsOneWidget);
    await _selectDropdown(tester, const Key('policy-mode-field'), '自适应');
    await tester.ensureVisible(
      find.byKey(const Key('policy-adaptive-min-samples-field')),
    );
    await _selectDropdown(tester, const Key('policy-mode-field'), '粘性故障转移');
    expect(
      find.byKey(const Key('policy-adaptive-min-samples-field')),
      findsNothing,
    );
    await _tap(tester, find.byKey(const Key('policy-member-up-u2')));
    await tester.ensureVisible(find.text('创建'));
    expect(find.text('创建'), findsOneWidget);
    expect(find.byKey(const Key('policy-member-toggle-u1')), findsOneWidget);
    await _save(tester);
    expect(server.writeBody()['mode'], 'sticky_failover');
    expect(tester.takeException(), isNull);
  });

  testWidgets('成员原生能力概览为末尾默认折叠子栏目，展开后按协议汇总并跟随勾选移除', (tester) async {
    final upstreams = [
      _capUpstream(
        'u1',
        vision: 'supported',
        levelsKnown: true,
        levels: const ['low', 'high'],
        support: 'supported',
        off: 'supported',
        budget: 'unsupported',
        efforts: const [
          {'name': 'low', 'value': 'low'},
          {'name': 'high', 'value': 'high'},
        ],
      ),
      _capUpstream(
        'u2',
        vision: 'unsupported',
        levelsKnown: true,
        levels: const ['low'],
        support: 'supported',
        off: 'unsupported',
        budget: 'supported',
        efforts: const [
          {'name': 'low', 'value': 'medium'},
        ],
      ),
      _capUpstream('u3'),
      _capUpstream(
        'u4',
        protocol: 'anthropic',
        vision: 'supported',
        levelsKnown: true,
        levels: const ['low'],
      ),
    ];
    final legacyPolicy = _policyJson(
      id: 'p-mixed',
      name: 'Legacy mixed',
      upstreams: upstreams,
      upstreamIds: const ['u1', 'u2', 'u3', 'u4'],
    );
    final server = _Server(policies: [legacyPolicy], upstreams: upstreams);
    await _pump(tester, server);
    await tester.tap(find.byTooltip('编辑分组').first);
    await tester.pumpAndSettle();

    const note = '混合组可保存；带显式图片或档位的请求只调度到满足条件的成员，未指定需求仍按分组策略选择。';
    final section = find.byKey(const Key('policy-capabilities-section'));
    final sectionBody = find.descendant(
      of: section,
      matching: find.byType(Align),
    );
    expect(find.byType(FormPage), findsOneWidget);
    expect(find.byType(CollapsibleSection), findsNWidgets(6));
    expect(
      find.byKey(const Key('policy-protocol-mixed-banner')),
      findsOneWidget,
    );
    expect(find.text('成员原生能力概览'), findsOneWidget);
    expect(section, findsOneWidget);

    // 位于所有原有子栏目之后，不放在表单顶部。
    final sectionTop = tester.getTopLeft(section).dy;
    for (final key in [
      'policy-basic-section',
      'policy-upstreams-section',
      'policy-strategy-section',
      'policy-retry-policy-section',
    ]) {
      expect(
        sectionTop,
        greaterThan(tester.getTopLeft(find.byKey(Key(key))).dy),
      );
    }

    // 默认折叠，内容区裁剪高度为 0。
    final sectionWidget = tester.widget<CollapsibleSection>(section);
    expect(sectionWidget.initiallyExpanded, isFalse);
    expect(tester.getSize(sectionBody).height, 0);

    await _tap(
      tester,
      find.descendant(of: section, matching: find.text('成员原生能力概览')),
    );
    await tester.pumpAndSettle();
    expect(tester.getSize(sectionBody).height, greaterThan(0));
    expect(find.text(note), findsOneWidget);
    expect(find.text('4 个已选成员 · 按协议汇总识图与推理档'), findsOneWidget);
    expect(find.text('mixed'), findsOneWidget);
    expect(find.text('unknown'), findsWidgets);
    expect(find.textContaining('未知（unknown）'), findsOneWidget);
    expect(find.textContaining('levels_known=false'), findsWidgets);
    expect(
      find.byKey(const Key('policy-cap-protocol-anthropic')),
      findsOneWidget,
    );

    await _tap(tester, find.byKey(const Key('policy-member-remove-u2')));
    await tester.pumpAndSettle();
    expect(find.text('3 个已选成员 · 按协议汇总识图与推理档'), findsOneWidget);
    expect(
      tester
          .widget<Text>(find.byKey(const Key('policy-cap-vision-chat_completions')))
          .data,
      contains('支持 1/2'),
    );
    expect(tester.takeException(), isNull);
  });

  testWidgets('Policy 混合能力与 unknown 概览不阻断保存且不改变既有空成员校验', (tester) async {
    final upstreams = [
      _capUpstream(
        'u1',
        vision: 'supported',
        levelsKnown: true,
        levels: const ['low', 'high'],
      ),
      _capUpstream(
        'u2',
        vision: 'unsupported',
        levelsKnown: true,
        levels: const ['low'],
      ),
      _capUpstream('u3'),
    ];
    final server = _Server(policies: const [], upstreams: upstreams);
    await _pump(tester, server);
    await _openCreate(tester);

    await _enter(
      tester,
      find.byKey(const Key('policy-name-field')),
      'Mixed pool',
    );
    // 概览只读展示，不影响原有启用空成员拦截。
    await _save(tester);
    expect(find.text('启用分组至少需要一个上游模型'), findsOneWidget);
    expect(server.writes, isEmpty);

    await _selectOption(tester, 'u1');
    await _selectOption(tester, 'u2');
    await tester.pumpAndSettle();
    expect(find.text('mixed'), findsOneWidget);
    expect(
      find.text('混合组可保存；带显式图片或档位的请求只调度到满足条件的成员，未指定需求仍按分组策略选择。'),
      findsOneWidget,
    );

    await _save(tester);
    expect(server.writes, hasLength(1));
    expect(server.writes.single.method, 'POST');
    final written = server.writeBody();
    expect(written['name'], 'Mixed pool');
    expect(written['upstreams'], [
      {'upstream_id': 'u1', 'enabled': true, 'weight': 1},
      {'upstream_id': 'u2', 'enabled': true, 'weight': 1},
    ]);
    expect(find.byType(FormPage), findsNothing);
    expect(find.text('Mixed pool'), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('编辑既有分组末尾子栏目汇总预选成员能力，展开后含 unknown 组合提示', (tester) async {
    final upstreams = [
      _capUpstream(
        'u1',
        vision: 'supported',
        levelsKnown: true,
        levels: const ['low'],
      ),
      _capUpstream('u2'),
    ];
    final policies = [
      _policyJson(
        id: 'p1',
        name: 'Existing mix',
        upstreams: upstreams,
        upstreamIds: const ['u1', 'u2'],
      ),
    ];
    final server = _Server(policies: policies, upstreams: upstreams);
    await _pump(tester, server);
    await tester.tap(find.byTooltip('编辑分组').first);
    await tester.pumpAndSettle();

    final section = find.byKey(const Key('policy-capabilities-section'));
    expect(find.text('2 个已选成员 · 按协议汇总识图与推理档'), findsOneWidget);
    expect(
      tester
          .getSize(find.descendant(of: section, matching: find.byType(Align)))
          .height,
      0,
    );

    await _tap(
      tester,
      find.descendant(of: section, matching: find.text('成员原生能力概览')),
    );
    await tester.pumpAndSettle();
    expect(find.text('mixed'), findsOneWidget);
    expect(find.text('unknown'), findsOneWidget);
    expect(find.textContaining('未知（unknown）'), findsOneWidget);
    expect(find.text('有未保存改动'), findsNothing);

    await _save(tester, '保存');
    expect(server.writes, hasLength(1));
    expect(server.writeBody()['upstreams'], [
      {'upstream_id': 'u1', 'enabled': true, 'weight': 1},
      {'upstream_id': 'u2', 'enabled': true, 'weight': 1},
    ]);
    expect(tester.takeException(), isNull);
  });

  testWidgets('已选成员锁定协议：异协议目录行禁用勾选与点击并显示锁定提示', (tester) async {
    final upstreams = [
      upstreamJson(id: 'u1', name: 'Alpha', nativeModel: 'gpt-alpha'),
      upstreamJson(
        id: 'u2',
        name: 'Beta',
        protocol: 'anthropic',
        nativeModel: 'claude-beta',
      ),
      upstreamJson(
        id: 'u3',
        name: 'Gamma',
        protocol: 'responses',
        nativeModel: 'gpt-resp',
      ),
    ];
    final server = _Server(policies: const [], upstreams: upstreams);
    await _pump(tester, server);
    await _openCreate(tester);

    expect(find.byKey(const Key('policy-protocol-lock-hint')), findsNothing);
    await _selectOption(tester, 'u1');
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('policy-protocol-lock-hint')), findsOneWidget);
    expect(find.textContaining('OpenAI Chat Completions'), findsWidgets);
    expect(find.byKey(const Key('policy-upstream-locked-u2')), findsOneWidget);
    expect(find.byKey(const Key('policy-upstream-locked-u3')), findsOneWidget);
    expect(find.byKey(const Key('policy-upstream-locked-u1')), findsNothing);

    final u2Checkbox = tester.widget<Checkbox>(
      find.byKey(const Key('policy-upstream-option-u2')),
    );
    expect(u2Checkbox.value, isFalse);
    expect(u2Checkbox.onChanged, isNull);

    await _selectOption(tester, 'u2');
    await _selectOption(tester, 'u3');
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('policy-member-u2')), findsNothing);
    expect(find.byKey(const Key('policy-member-u3')), findsNothing);
    expect(tester.takeException(), isNull);
  });

  testWidgets('历史混用分组显示警告横幅并拦截保存，移除异协议成员收敛后可保存', (tester) async {
    final upstreams = [
      upstreamJson(id: 'u1', name: 'Alpha', nativeModel: 'gpt-alpha'),
      upstreamJson(
        id: 'u2',
        name: 'Beta',
        protocol: 'anthropic',
        nativeModel: 'claude-beta',
      ),
    ];
    final mixed = {
      ..._policyJson(
        id: 'p-mixed',
        name: 'Legacy mixed',
        upstreams: upstreams,
        upstreamIds: const ['u1', 'u2'],
      ),
      'protocol': '',
      'protocol_mixed': true,
    };
    final server = _Server(policies: [mixed], upstreams: upstreams);
    await _pump(tester, server);
    await tester.tap(find.byTooltip('编辑分组').first);
    await tester.pumpAndSettle();

    expect(
      find.byKey(const Key('policy-protocol-mixed-banner')),
      findsOneWidget,
    );
    const mixedBanner = Key('policy-protocol-mixed-banner');
    expect(
      find.descendant(
        of: find.byKey(mixedBanner),
        matching: find.textContaining('OpenAI Chat Completions'),
      ),
      findsOneWidget,
    );
    expect(
      find.descendant(
        of: find.byKey(mixedBanner),
        matching: find.textContaining('Anthropic Messages'),
      ),
      findsOneWidget,
    );

    await _save(tester, '保存');
    expect(server.writes, isEmpty);
    expect(find.textContaining('仅支持同协议上游转发'), findsWidgets);
    expect(find.byType(FormPage), findsOneWidget);

    await _tap(tester, find.byKey(const Key('policy-member-remove-u2')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('policy-protocol-mixed-banner')), findsNothing);

    await _save(tester, '保存');
    expect(server.writes, hasLength(1));
    expect(server.writes.single.method, 'PUT');
    expect(server.writes.single.url.path, '/admin/policies/p-mixed');
    final body = server.writeBody();
    expect(body['upstreams'], [
      {'upstream_id': 'u1', 'enabled': true, 'weight': 1},
    ]);
    expect(tester.takeException(), isNull);
  });

  testWidgets('分组列表卡片展示统一协议标签与协议混用警告徽标', (tester) async {
    final upstreams = [
      upstreamJson(id: 'u1', name: 'Alpha', nativeModel: 'gpt-alpha'),
      upstreamJson(
        id: 'u2',
        name: 'Beta',
        protocol: 'anthropic',
        nativeModel: 'claude-beta',
      ),
    ];
    final server = _Server(
      upstreams: upstreams,
      policies: [
        {
          ..._policyJson(
            id: 'p-chat',
            name: 'Chat pool',
            upstreams: upstreams,
            upstreamIds: const ['u1'],
          ),
          'protocol': 'chat_completions',
          'protocol_mixed': false,
        },
        {
          ..._policyJson(
            id: 'p-mixed',
            name: 'Mixed pool',
            upstreams: upstreams,
            upstreamIds: const ['u1', 'u2'],
          ),
          'protocol': '',
          'protocol_mixed': true,
        },
      ],
    );
    await _pump(tester, server);

    final chatBadge = find.byKey(const Key('policy-protocol-badge-p-chat'));
    final mixedBadge = find.byKey(const Key('policy-protocol-badge-p-mixed'));
    expect(chatBadge, findsOneWidget);
    expect(mixedBadge, findsOneWidget);
    expect(
      find.descendant(
        of: chatBadge,
        matching: find.text(protocolLabel('chat_completions')),
      ),
      findsOneWidget,
    );
    expect(
      find.descendant(of: mixedBadge, matching: find.text('协议混用')),
      findsOneWidget,
    );
    expect(tester.takeException(), isNull);
  });
}
