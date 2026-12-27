import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/api_client.dart';
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/request_log_detail.dart';
import 'package:msr_admin/pages/request_logs_browser.dart';

import 'test_support.dart';

Map<String, dynamic> _summary({
  String id = 'req-1',
  String downstream = 'sonnet',
  String policy = 'primary',
  String upstream = 'upstream-a',
  int status = 200,
  String statusClass = 'success',
}) => {
  'id': id,
  'created_at': '2026-12-19T10:20:00Z',
  'source': 'gateway',
  'protocol': 'anthropic',
  'downstream_id': 'd1',
  'downstream_name': downstream,
  'policy_id': 'p1',
  'policy_name': policy,
  'mode': 'weighted_round_robin',
  'upstream_id': 'u1',
  'upstream_name': upstream,
  'attempts': 2,
  'status': status,
  'status_class': statusClass,
  'stream': true,
  'ttfb_ms': 120,
  'duration_ms': 860,
  'input_tokens': 1200,
  'output_tokens': 340,
  'cache_read_tokens': 80,
};

Map<String, dynamic> _detail({int schema = 1, bool bodies = true}) => {
  ..._summary(),
  'trace': {
    'schema': schema,
    'truncated': false,
    'route': {
      'downstream': {'id': 'd1', 'name': 'sonnet'},
      'policy': {'id': 'p1', 'name': 'primary', 'mode': 'weighted_round_robin'},
      'retry': {
        'transport': true,
        'statuses': [429],
        'status_5xx': true,
      },
      'max_attempts': 3,
    },
    'facts': {
      'protocol': 'anthropic',
      'stream': true,
      'raw_bytes': 18234,
      'estimated_input_tokens': 4100,
      'declared_output_tokens': 8192,
      'session_key_found': true,
      'session_key_hash': '3f9a1c0b7e21',
    },
    'context': {
      'offset': 1287,
      'offset_used': true,
      'seed': 884211,
      'active_upstream_id': null,
    },
    'attempts': [
      {
        'seq': 1,
        'selection': {
          'matched_rule': null,
          'rule_index': null,
          'fallback': {'used': false, 'order': null, 'reason': null},
          'session_hit': false,
          'candidates': [
            {
              'rank': 1,
              'upstream_id': 'u1',
              'name': 'upstream-a',
              'position': 0,
              'weight': 3,
              'inflight': 2,
              'explain': {
                'weight_share': 0.6,
                'note': 'offset 1287 mod 5 = 2 → A',
              },
            },
          ],
          'excluded': [
            {
              'upstream_id': 'u3',
              'name': 'upstream-c',
              'reason': 'cooling',
              'cooling_until': '2026-12-19T10:21:00Z',
            },
          ],
        },
        'chosen': 'u1',
        'outcome': {
          'started_at': '2026-12-19T10:20:00Z',
          'ttfb_ms': 420,
          'duration_ms': 9100,
          'status': 529,
          'error_kind': 'upstream_status',
          'committed': false,
          'cooled': true,
          'retry': {'decision': 'retry', 'reason': 'status_5xx'},
        },
      },
    ],
    'terminal': {'reason': 'completed', 'status': 200, 'error_code': null},
    if (schema > 1) 'future_field': {'preserved': true},
  },
  'attempts': const [],
  'request_body': bodies ? {'messages': '[2 items]', 'model': 'sonnet'} : null,
  'response_body': bodies ? '{"content":"redacted summary"}' : null,
};

http.Response _json(Object body, [int status = 200]) => http.Response(
  jsonEncode(body),
  status,
  headers: const {'content-type': 'application/json; charset=utf-8'},
);

ApiClient _client(
  Future<http.Response> Function(http.Request request) onLogs, {
  List<http.Request>? requests,
}) {
  return fakeClient((request) async {
    requests?.add(request);
    switch (request.url.path) {
      case '/admin/downstreams':
        return _json({
          'downstreams': [downstreamJson()],
        });
      case '/admin/policies':
        return _json({
          'policies': [policyJson()],
        });
      case '/admin/upstreams':
        return _json({
          'upstreams': [upstreamJson(id: 'u1')],
        });
      default:
        return onLogs(request);
    }
  });
}

void main() {
  testWidgets('请求日志展示全部列并使用 keyset 游标加载更多', (tester) async {
    final requests = <http.Request>[];
    final client = _client((request) async {
      if (request.url.queryParameters['cursor'] == 'next-page') {
        return _json({
          'items': [_summary(id: 'req-2', downstream: 'second-model')],
          'next_cursor': null,
        });
      }
      return _json({
        'items': [_summary()],
        'next_cursor': 'next-page',
      });
    }, requests: requests);

    await pumpPage(tester, RequestLogsBrowser(client: client));

    for (final label in [
      '时间',
      '来源',
      '下游',
      '分组',
      '最终上游',
      '尝试',
      '状态',
      '首字节',
      '总耗时',
      '输入 / 输出 tokens',
    ]) {
      expect(find.text(label), findsWidgets);
    }
    expect(find.text('sonnet'), findsOneWidget);
    expect(find.text('1200 / 340'), findsOneWidget);
    expect(find.text('120 ms'), findsOneWidget);
    expect(find.text('860 ms'), findsOneWidget);

    await tester.tap(find.byKey(const Key('load-more-request-logs')));
    await tester.pumpAndSettle();

    expect(find.text('second-model'), findsOneWidget);
    final logRequests = requests
        .where((request) => request.url.path == '/admin/logs/requests')
        .toList();
    expect(logRequests, hasLength(2));
    expect(logRequests[0].url.queryParameters['limit'], '50');
    expect(logRequests[1].url.queryParameters['cursor'], 'next-page');
    expect(logRequests[1].url.queryParameters['limit'], '50');
    expect(find.byKey(const Key('load-more-request-logs')), findsNothing);
  });

  testWidgets('跨页筛选完整传递且 request_id 精确查找保留组合条件', (tester) async {
    final requests = <http.Request>[];
    final seed = ValueNotifier<LogFilter?>(
      const LogFilter(
        range: '30d',
        source: 'chat',
        downstreamId: 'd1',
        policyId: 'p1',
        upstreamId: 'u1',
        statusClass: 'success',
        retried: true,
      ),
    );
    addTearDown(seed.dispose);
    final client = _client(
      (_) async => _json({'items': const [], 'next_cursor': null}),
      requests: requests,
    );
    await pumpPage(
      tester,
      RequestLogsBrowser(
        client: client,
        initialFilter: seed.value!,
        onFilterChanged: (next) => seed.value = next,
      ),
    );

    Iterable<http.Request> logRequests() =>
        requests.where((request) => request.url.path == '/admin/logs/requests');
    expect(logRequests().single.url.queryParameters, {
      'range': '30d',
      'source': 'chat',
      'downstream_id': 'd1',
      'policy_id': 'p1',
      'upstream_id': 'u1',
      'status_class': 'success',
      'retried': 'true',
      'limit': '50',
    });

    await tester.enterText(
      find.byKey(const Key('request-id-search')),
      '  req-exact-123  ',
    );
    await tester.tap(find.byKey(const Key('request-id-search-submit')));
    await tester.pumpAndSettle();

    final lookup = logRequests().last.url.queryParameters;
    expect(lookup['request_id'], 'req-exact-123');
    expect(lookup['source'], 'chat');
    expect(lookup['downstream_id'], 'd1');
    expect(lookup['policy_id'], 'p1');
    expect(lookup['upstream_id'], 'u1');
    expect(lookup['retried'], 'true');
    expect(seed.value?.requestId, 'req-exact-123');
    expect(seed.value?.source, 'chat');
    expect(seed.value?.downstreamId, 'd1');
    expect(seed.value?.policyId, 'p1');
    expect(seed.value?.upstreamId, 'u1');
  });

  testWidgets('加载失败显示错误面板，重试后展示区间空状态', (tester) async {
    var fail = true;
    final client = _client((_) async {
      if (fail) {
        return _json({
          'error': {'code': 'internal', 'message': 'database unavailable'},
        }, 500);
      }
      return _json({'items': const [], 'next_cursor': null});
    });
    await pumpPage(tester, RequestLogsBrowser(client: client));

    expect(find.text('请求失败'), findsOneWidget);
    expect(find.textContaining('database unavailable'), findsOneWidget);
    fail = false;
    await tester.tap(find.widgetWithText(FilledButton, '重试'));
    await tester.pumpAndSettle();

    expect(find.text('该区间暂无请求'), findsOneWidget);
    expect(find.text('请求失败'), findsNothing);
  });

  testWidgets('详情时间线包含候选解释排除原因重试与结果并复制完整 JSON', (tester) async {
    String? clipboard;
    final messenger =
        TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger;
    messenger.setMockMethodCallHandler(SystemChannels.platform, (call) async {
      if (call.method == 'Clipboard.setData') {
        clipboard =
            (call.arguments as Map<Object?, Object?>)['text'] as String?;
      }
      if (call.method == 'Clipboard.getData') {
        return <String, dynamic>{'text': clipboard};
      }
      return null;
    });
    addTearDown(
      () => messenger.setMockMethodCallHandler(SystemChannels.platform, null),
    );

    final client = _client((request) async {
      if (request.url.path.endsWith('/req-1')) return _json(_detail());
      return _json({
        'items': [_summary()],
        'next_cursor': null,
      });
    });
    await pumpPage(tester, RequestLogsBrowser(client: client));
    await tester.tap(find.text('sonnet'));
    await tester.pumpAndSettle();

    expect(find.text('路由起点'), findsOneWidget);
    expect(find.text('请求事实'), findsOneWidget);
    expect(find.text('尝试 1'), findsOneWidget);
    expect(find.text('候选与判定依据'), findsOneWidget);
    expect(find.textContaining('offset 1287'), findsOneWidget);
    expect(find.text('排除列表'), findsOneWidget);
    expect(find.text('冷却中'), findsOneWidget);
    expect(find.text('尝试结果与重试判定'), findsOneWidget);
    expect(find.textContaining('切换上游 · HTTP 5xx 切换'), findsOneWidget);
    await tester.drag(
      find.byKey(const Key('request-trace-timeline')),
      const Offset(0, -600),
    );
    await tester.pumpAndSettle();
    expect(find.text('最终结果'), findsOneWidget);

    await tester.tap(find.byKey(const Key('copy-request-json')));
    await tester.pumpAndSettle();
    expect(clipboard, contains('"id": "req-1"'));
    expect(clipboard, contains('"weight_share": 0.6'));

    await tester.tap(find.text('内容摘要'));
    await tester.pumpAndSettle();
    expect(find.text('请求内容摘要'), findsOneWidget);
    expect(find.text('响应内容摘要'), findsOneWidget);
    expect(find.textContaining('"model": "sonnet"'), findsOneWidget);
  });

  testWidgets('窄抽屉中的多段轨迹不产生布局溢出', (tester) async {
    final json = _detail(bodies: false);
    final trace = json['trace'] as Map<String, dynamic>;
    final attempts = trace['attempts'] as List<dynamic>;
    final second =
        (jsonDecode(jsonEncode(attempts.single)) as Map<dynamic, dynamic>)
            .cast<String, Object>();
    second['seq'] = 2;
    second['chosen'] = 'u2';
    attempts.add(second);
    expect(RequestLogDetail.fromJson(json).attempts, 2);

    await pumpPage(
      tester,
      Align(
        alignment: Alignment.topLeft,
        child: SizedBox(
          width: 570,
          height: 700,
          child: RequestTraceTimeline(detail: RequestLogDetail.fromJson(json)),
        ),
      ),
    );
    expect(tester.takeException(), isNull);

    await tester.dragUntilVisible(
      find.text('最终结果'),
      find.byKey(const Key('request-trace-timeline')),
      const Offset(0, -200),
    );
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
    expect(find.text('尝试 2'), findsOneWidget);
    expect(find.text('最终结果'), findsOneWidget);
  });

  testWidgets('高版本轨迹降级为原始 JSON 并明确提示版本不匹配', (tester) async {
    final client = _client((request) async {
      if (request.url.path.endsWith('/req-1')) {
        return _json(_detail(schema: 99, bodies: false));
      }
      return _json({
        'items': [_summary()],
        'next_cursor': null,
      });
    });
    await pumpPage(tester, RequestLogsBrowser(client: client));
    await tester.tap(find.text('sonnet'));
    await tester.pumpAndSettle();

    expect(find.textContaining('schema 99'), findsOneWidget);
    expect(find.textContaining('版本不匹配'), findsOneWidget);
    expect(find.byKey(const Key('unsupported-trace-json')), findsOneWidget);
    expect(find.textContaining('future_field'), findsOneWidget);
    expect(find.byKey(const Key('request-trace-timeline')), findsNothing);
  });

  testWidgets('清空请求日志必须确认，确认后 DELETE 并刷新为空', (tester) async {
    final requests = <http.Request>[];
    var cleared = false;
    final client = _client((request) async {
      if (request.method == 'DELETE') {
        cleared = true;
        return http.Response('', 204);
      }
      return _json({
        'items': cleared ? const [] : [_summary()],
        'next_cursor': null,
      });
    }, requests: requests);
    await pumpPage(tester, RequestLogsBrowser(client: client));

    await tester.tap(find.byKey(const Key('clear-request-logs')));
    await tester.pumpAndSettle();
    expect(find.text('清空全部请求日志？'), findsOneWidget);
    expect(requests.where((request) => request.method == 'DELETE'), isEmpty);

    await tester.tap(find.text('确认清空'));
    await tester.pumpAndSettle();
    expect(
      requests.singleWhere((request) => request.method == 'DELETE').url.path,
      '/admin/logs/requests',
    );
    expect(find.text('该区间暂无请求'), findsOneWidget);
  });
}
