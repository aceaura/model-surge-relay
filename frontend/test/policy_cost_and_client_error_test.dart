import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/request_logs_browser.dart';
import 'package:msr_admin/pages/usage_page.dart';
import 'package:msr_admin/ui/policy_reason_labels.dart';

import 'test_support.dart';

http.Response _json(Object body, [int status = 200]) => http.Response(
  jsonEncode(body),
  status,
  headers: const {'content-type': 'application/json; charset=utf-8'},
);

Map<String, dynamic> _summaryJson({
  required String id,
  required String downstream,
  required int status,
  required String statusClass,
  String? errorMessage,
}) => {
  'id': id,
  'created_at': '2026-12-25T10:20:00Z',
  'source': 'gateway',
  'protocol': 'chat_completions',
  'downstream_id': 'd-$id',
  'downstream_name': downstream,
  'policy_id': 'p1',
  'policy_name': '主策略',
  'mode': 'failover',
  'upstream_id': 'u1',
  'upstream_name': '上游甲',
  'attempts': 1,
  'status': status,
  'status_class': statusClass,
  'error_message': ?errorMessage,
  'stream': false,
  'ttfb_ms': 30,
  'duration_ms': 45,
  'input_tokens': 100,
  'output_tokens': 0,
  'cache_read_tokens': 0,
};

Map<String, dynamic> _detailJson({
  required String id,
  required String downstream,
  required int status,
  required String statusClass,
  String? errorMessage,
}) {
  final base = _summaryJson(
    id: id,
    downstream: downstream,
    status: status,
    statusClass: statusClass,
    errorMessage: errorMessage,
  );
  return {
    ...base,
    'trace': {
      'schema': 1,
      'truncated': false,
      'route': {
        'downstream': {'id': 'd-$id', 'name': downstream},
        'policy': {'id': 'p1', 'name': '主策略', 'mode': 'failover'},
        'retry': {
          'transport': true,
          'statuses': [429],
          'status_5xx': true,
        },
        'max_attempts': 3,
      },
      'facts': {'protocol': 'chat_completions', 'stream': false, 'raw_bytes': 128},
      'context': {'offset': 1, 'seed': 7},
      'attempts': [
        {
          'seq': 1,
          'selection': {
            'fallback': {'used': false},
            'session_hit': false,
            'candidates': const [],
            'excluded': const [],
          },
          'chosen': 'u1',
          'outcome': {
            'started_at': '2026-12-25T10:20:00Z',
            'ttfb_ms': 30,
            'duration_ms': 45,
            'status': status,
            'error_kind': null,
            'committed': true,
            'cooled': false,
            'retry': {'decision': 'stop', 'reason': 'not_retryable'},
          },
        },
      ],
      'terminal': {
        'reason': statusClass == 'rejected' ? 'rejected' : 'completed',
        'status': status,
        'error_code': null,
      },
    },
    'attempts': const [],
    'request_body': null,
    'response_body': null,
  };
}

void main() {
  group('PolicyCurrencyCost 与 PolicyComparisonRow.costs 模型解析', () {
    test('多币种 costs 按各自币种字段解析且互不混加', () {
      final row = PolicyComparisonRow.fromJson({
        'policy_id': 'p-multi',
        'estimated_cost_micros': 0,
        'currency': '',
        'costs': [
          {
            'currency': 'CNY',
            'estimated_cost_micros': 2500000,
            'estimated_cache_savings_micros': 500000,
            'cache_read_tokens': 200,
          },
          {
            'currency': 'USD',
            'estimated_cost_micros': 80000,
            'estimated_cache_savings_micros': 12000,
            'cache_read_tokens': 80,
          },
        ],
      });
      expect(row.costs, hasLength(2));
      expect(row.costs[0].currency, 'CNY');
      expect(row.costs[0].estimatedCostMicros, 2500000);
      expect(row.costs[0].estimatedCacheSavingsMicros, 500000);
      expect(row.costs[0].cacheReadTokens, 200);
      expect(row.costs[1].currency, 'USD');
      expect(row.costs[1].estimatedCostMicros, 80000);
      expect(row.costs[1].estimatedCacheSavingsMicros, 12000);
      expect(row.costs[1].cacheReadTokens, 80);

      final roundTrip = PolicyComparisonRow.fromJson(row.toJson());
      expect(roundTrip.costs, hasLength(2));
      expect(roundTrip.costs[1].estimatedCacheSavingsMicros, 12000);
      expect((row.toJson()['costs'] as List), hasLength(2));
    });

    test('空 costs 数组解析为非 null 空列表', () {
      final row = PolicyComparisonRow.fromJson({
        'policy_id': 'p-none',
        'estimated_cost_micros': 0,
        'currency': '',
        'costs': const [],
      });
      expect(row.costs, isNotNull);
      expect(row.costs, isEmpty);
      expect(row.toJson()['costs'], isEmpty);
    });

    test('旧响应缺少 costs 字段时按顶层单币种合成兼容项', () {
      final legacy = PolicyComparisonRow.fromJson({
        'policy_id': 'p-legacy',
        'estimated_cost_micros': 123500,
        'currency': 'USD',
      });
      expect(legacy.costs, hasLength(1));
      expect(legacy.costs.single.currency, 'USD');
      expect(legacy.costs.single.estimatedCostMicros, 123500);
      expect(legacy.costs.single.estimatedCacheSavingsMicros, 0);

      final emptyLegacy = PolicyComparisonRow.fromJson({
        'policy_id': 'p-zero',
        'estimated_cost_micros': 0,
        'currency': '',
      });
      expect(emptyLegacy.costs, isEmpty);

      final bare = PolicyCurrencyCost.fromJson(const {});
      expect(bare.currency, '');
      expect(bare.estimatedCostMicros, 0);
      expect(bare.estimatedCacheSavingsMicros, 0);
      expect(bare.cacheReadTokens, 0);
    });
  });

  group('4xx 客户端语义中文标签与说明', () {
    test('状态码与 errorCode 映射到具体中文语义', () {
      expect(
        clientErrorSemanticLabelZh(400, errorCode: 'invalid_request'),
        '请求参数非法',
      );
      expect(
        clientErrorSemanticLabelZh(422, errorCode: ' invalid_request '),
        '请求参数非法',
      );
      final expected = {
        400: '请求参数/格式错误',
        404: '模型或接口路径不存在',
        408: '请求处理超时',
        409: '请求状态冲突',
        413: '请求体过大',
        422: '参数语义校验未通过',
        431: '请求头过大',
        451: '合规原因不可用',
        499: '客户端主动断开',
        418: '客户端请求错误',
        500: '非客户端透传错误',
      };
      for (final entry in expected.entries) {
        expect(clientErrorSemanticLabelZh(entry.key), entry.value);
      }
    });

    test('isClientPassthroughStatus 仅对非 401/403/429 普通 4xx 为真', () {
      expect(isClientPassthroughStatus(400, 'client_error'), isTrue);
      expect(isClientPassthroughStatus(404, ''), isTrue);
      expect(isClientPassthroughStatus(499, 'client_error'), isTrue);
      expect(isClientPassthroughStatus(401, 'rejected'), isFalse);
      expect(isClientPassthroughStatus(403, 'client_error'), isFalse);
      expect(isClientPassthroughStatus(429, 'upstream_error'), isFalse);
      expect(isClientPassthroughStatus(400, 'rejected'), isFalse);
      expect(isClientPassthroughStatus(400, 'upstream_error'), isFalse);
      expect(isClientPassthroughStatus(200, 'success'), isFalse);
      expect(isClientPassthroughStatus(502, 'upstream_error'), isFalse);
    });

    test('普通 4xx 说明包含未切换、未冷却、未惩罚健康尾句，401/429 单独说明', () {
      for (final status in [400, 404, 408, 409, 413, 422, 431, 451, 499, 418]) {
        final text = clientErrorExplanationZh(status);
        expect(text, contains('未切换其他上游重试'), reason: '$status');
        expect(text, contains('未冷却上游'), reason: '$status');
        expect(text, contains('未惩罚失败率'), reason: '$status');
        expect(text, contains('仅记录已发生用量'), reason: '$status');
      }
      expect(clientErrorExplanationZh(404), contains('原生模型'));
      expect(clientErrorExplanationZh(400), contains('不切换重试'));
      expect(clientErrorExplanationZh(401), contains('鉴权/权限'));
      expect(clientErrorExplanationZh(401), isNot(contains('原样透传给客户端')));
      expect(clientErrorExplanationZh(403), contains('鉴权/权限'));
      expect(clientErrorExplanationZh(429), contains('rate_limit_exceeded'));
      expect(clientErrorExplanationZh(429), contains('不推游标'));
    });
  });

  group('UsagePage 横比成本与缓存节省按币种分行展示', () {
    Future<void> pumpUsage(WidgetTester tester) async {
      final client = fakeClient((request) async {
        switch (request.url.path) {
          case '/admin/usage/policy-comparison':
            return _json({
              'rows': [
                {
                  'policy_id': 'p-usd',
                  'policy_name': '美元策略',
                  'mode': 'cost_first',
                  'requests': 10,
                  'estimated_cost_micros': 123500,
                  'currency': 'USD',
                  'costs': [
                    {
                      'currency': 'USD',
                      'estimated_cost_micros': 123500,
                      'estimated_cache_savings_micros': 45000,
                      'cache_read_tokens': 300,
                    },
                  ],
                  'cache_hit_rate': 0.5,
                  'input_tokens': 1000,
                  'output_tokens': 200,
                  'cache_read_tokens': 300,
                },
                {
                  'policy_id': 'p-multi',
                  'policy_name': '多币种策略',
                  'mode': 'failover',
                  'requests': 8,
                  'estimated_cost_micros': 0,
                  'currency': '',
                  'costs': [
                    {
                      'currency': 'CNY',
                      'estimated_cost_micros': 2500000,
                      'estimated_cache_savings_micros': 500000,
                      'cache_read_tokens': 200,
                    },
                    {
                      'currency': 'USD',
                      'estimated_cost_micros': 80000,
                      'estimated_cache_savings_micros': 12000,
                      'cache_read_tokens': 80,
                    },
                  ],
                  'input_tokens': 2000,
                  'output_tokens': 300,
                  'cache_read_tokens': 280,
                },
                {
                  'policy_id': 'p-none',
                  'policy_name': '未定价策略',
                  'mode': 'round_robin',
                  'requests': 2,
                  'estimated_cost_micros': 0,
                  'currency': '',
                  'costs': const [],
                  'input_tokens': 100,
                  'output_tokens': 20,
                  'cache_read_tokens': 0,
                },
              ],
            });
          case '/admin/downstreams':
            return _json({'downstreams': const []});
          case '/admin/policies':
            return _json({'policies': const []});
          case '/admin/upstreams':
            return _json({'upstreams': const []});
          case '/admin/usage/summary':
            return _json({
              'total_tokens': 0,
              'requests': 20,
              'success_rate': 1.0,
              'input_tokens': 0,
              'output_tokens': 0,
              'cache_read_tokens': 0,
            });
          case '/admin/usage/trend':
            return _json({'bucket': 'hour', 'points': const []});
          case '/admin/usage/breakdown':
            return _json({'by': 'downstream', 'rows': const []});
          default:
            return _json({});
        }
      });
      await pumpPage(
        tester,
        UsagePage(
          client: client,
          onOpenSettings: () {},
          onOpenLogs: (_) {},
          timezoneLoader: () async => 'UTC',
        ),
      );
    }

    testWidgets('单币种、多币种、无定价三种行分别展示且不混算总额', (tester) async {
      await pumpUsage(tester);

      expect(find.text('缓存节省'), findsOneWidget);
      expect(
        find.text('按上游声明价估算（1 主单位 = 1,000,000 micros），非厂商账单；多币种分行展示，绝不混加'),
        findsOneWidget,
      );

      String? textOfKey(String key) =>
          (tester.widget(find.byKey(Key(key))) as Text).data;

      expect(textOfKey('policy-comparison-cost-p-usd-0'), '\$0.1235');
      expect(textOfKey('policy-comparison-savings-p-usd-0'), '\$0.0450');
      expect(textOfKey('policy-comparison-cost-p-multi-0'), '¥2.5000');
      expect(textOfKey('policy-comparison-cost-p-multi-1'), '\$0.0800');
      expect(textOfKey('policy-comparison-savings-p-multi-0'), '¥0.5000');
      expect(textOfKey('policy-comparison-savings-p-multi-1'), '\$0.0120');

      expect(
        find.byKey(const Key('policy-comparison-cost-p-none-0')),
        findsNothing,
      );
      expect(
        find.byKey(const Key('policy-comparison-savings-p-none-0')),
        findsNothing,
      );
      expect(find.textContaining('2.5800'), findsNothing);
      expect(find.textContaining('0.0935'), findsNothing);
      expect(tester.takeException(), isNull);
    });

    testWidgets('最小 900x600 窗口下多币种表格不产生布局溢出', (tester) async {
      await pumpUsage(tester);
      tester.view.physicalSize = const Size(900, 600);
      await tester.pumpAndSettle();
      expect(find.text('缓存节省'), findsOneWidget);
      expect(tester.takeException(), isNull);
    });
  });

  group('日志列表与详情 4xx 透传语义展示', () {
    testWidgets('列表展示具体中文短标签与解释 tooltip，详情展示说明卡且不显示正常完成', (tester) async {
      final summaries = [
        _summaryJson(
          id: 'req-400',
          downstream: 'ds-400',
          status: 400,
          statusClass: 'client_error',
          errorMessage: 'max_tokens: Invalid value',
        ),
        _summaryJson(
          id: 'req-404',
          downstream: 'ds-404',
          status: 404,
          statusClass: 'client_error',
        ),
        _summaryJson(
          id: 'req-401',
          downstream: 'ds-401',
          status: 401,
          statusClass: 'rejected',
        ),
      ];
      final client = fakeClient((request) async {
        if (request.url.path.endsWith('/req-400')) {
          return _json(
            _detailJson(
              id: 'req-400',
              downstream: 'ds-400',
              status: 400,
              statusClass: 'client_error',
              errorMessage: 'max_tokens: Invalid value',
            ),
          );
        }
        if (request.url.path.endsWith('/req-401')) {
          return _json(
            _detailJson(
              id: 'req-401',
              downstream: 'ds-401',
              status: 401,
              statusClass: 'rejected',
            ),
          );
        }
        switch (request.url.path) {
          case '/admin/logs/requests':
            return _json({'items': summaries, 'next_cursor': null});
          case '/admin/downstreams':
            return _json({'downstreams': const []});
          case '/admin/policies':
            return _json({'policies': const []});
          case '/admin/upstreams':
            return _json({'upstreams': const []});
          default:
            return _json({});
        }
      });

      await pumpPage(tester, RequestLogsBrowser(client: client));

      expect(find.text('请求参数/格式错误 400'), findsOneWidget);
      expect(find.text('模型或接口路径不存在 404'), findsOneWidget);
      expect(find.text('已拒绝 401'), findsOneWidget);
      expect(find.text('客户端错误 400'), findsNothing);

      final tooltip400 = tester.widget<Tooltip>(
        find.widgetWithText(Tooltip, '请求参数/格式错误 400'),
      );
      expect(tooltip400.message, contains('未切换其他上游重试、未冷却上游'));
      expect(tooltip400.message, contains('上游返回信息：max_tokens: Invalid value'));

      final tooltip404 = tester.widget<Tooltip>(
        find.widgetWithText(Tooltip, '模型或接口路径不存在 404'),
      );
      expect(tooltip404.message, contains('目标模型名或端点在该上游不存在'));

      await tester.tap(find.text('ds-400'));
      await tester.pumpAndSettle();

      expect(
        find.byKey(const Key('request-log-client-error-notice')),
        findsOneWidget,
      );
      expect(find.text('HTTP 400 · 请求参数/格式错误'), findsOneWidget);
      expect(
        find.textContaining('网关已将上游响应原样透传给客户端，未切换其他上游重试、未冷却上游'),
        findsOneWidget,
      );
      expect(find.text('上游返回信息：max_tokens: Invalid value'), findsOneWidget);
      expect(find.text('客户端语义'), findsOneWidget);

      await tester.dragUntilVisible(
        find.text('透传上游客户端错误（流程结束）'),
        find.byKey(const Key('request-trace-timeline')),
        const Offset(0, -250),
      );
      await tester.pumpAndSettle();
      expect(find.text('透传上游客户端错误（流程结束）'), findsOneWidget);
      expect(find.text('客户端错误语义'), findsOneWidget);
      expect(find.text('正常完成'), findsNothing);
      expect(tester.takeException(), isNull);

      await tester.tap(find.byTooltip('关闭'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('ds-401'));
      await tester.pumpAndSettle();

      expect(
        find.byKey(const Key('request-log-client-error-notice')),
        findsNothing,
      );
      expect(find.text('透传上游客户端错误（流程结束）'), findsNothing);
      expect(tester.takeException(), isNull);
    });
  });
}
