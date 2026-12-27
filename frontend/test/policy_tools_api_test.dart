import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:msr_admin/api_client.dart';
import 'package:msr_admin/models.dart';

http.Response _json(Object body, [int status = 200]) => http.Response(
  jsonEncode(body),
  status,
  headers: const {'content-type': 'application/json; charset=utf-8'},
);

Map<String, dynamic> _selectionJson({String name = '草稿'}) => {
  'policy_id': '',
  'policy_name': name,
  'mode': 'failover',
  'effective_order': 'failover',
  'max_attempts': 3,
  'offset': 0,
  'candidates': const [],
  'excluded': const [],
  'effective_sequence': const [],
  'effective_sequence_names': const [],
  'fallback': const {'used': false, 'order': null, 'reason': null},
};

Map<String, dynamic> _revisionJson(int revision) => {
  'id': 'rev-$revision',
  'policy_id': 'p 1',
  'revision': revision,
  'summary': ['模式由 failover 改为 adaptive'],
  'snapshot': {
    'name': '主分组',
    'mode': 'adaptive',
    'upstreams': [
      {'upstream_id': 'u1', 'enabled': true, 'weight': 1},
    ],
  },
  'created_at': '2026-12-24T08:00:00Z',
};

Map<String, dynamic> _policyJson() => {
  'id': 'p 1',
  'name': '主分组',
  'note': '',
  'enabled': true,
  'mode': 'failover',
  'upstreams': [
    {'upstream_id': 'u1', 'weight': 1, 'position': 0},
  ],
};

void main() {
  group('策略工具新 API HTTP 契约', () {
    test(
      'dryRunPolicyDraft：POST /admin/policies/dry-run 原样发送 body 并解析 Selection',
      () async {
        http.Request? seen;
        final client = ApiClient(
          baseUrl: 'http://relay.test',
          adminKey: 'admin-key',
          httpClient: MockClient((request) async {
            seen = request;
            return _json(_selectionJson(name: '草稿甲'));
          }),
        );
        final body = {
          'policy': {
            'name': '草稿甲',
            'note': '',
            'enabled': true,
            'mode': 'failover',
            'config': {'max_attempts': 3},
            'upstreams': [
              {'upstream_id': 'u1', 'enabled': true, 'weight': 1},
            ],
          },
          'protocol': 'chat_completions',
          'body': {
            'max_tokens': 64,
            'messages': [
              {'role': 'user', 'content': 'hi'},
            ],
          },
        };
        final result = await client.dryRunPolicyDraft(body);
        expect(seen!.method, 'POST');
        expect(seen!.url.path, '/admin/policies/dry-run');
        expect(seen!.headers['Authorization'], 'Bearer admin-key');
        expect(jsonDecode(seen!.body), body);
        expect(result.policyName, '草稿甲');
        expect(result.mode, 'failover');
      },
    );

    test(
      'dryRunPolicyCompare：POST /admin/policies/dry-run-compare 并解析对比结果',
      () async {
        http.Request? seen;
        final client = ApiClient(
          baseUrl: 'http://relay.test',
          adminKey: 'admin-key',
          httpClient: MockClient((request) async {
            seen = request;
            return _json({
              'saved': _selectionJson(name: '主分组'),
              'draft': _selectionJson(name: '草稿'),
              'order_changed': true,
              'first_candidate_changed': true,
              'added': ['u2'],
              'removed': ['u3'],
              'added_names': ['上游B'],
              'removed_names': ['上游C'],
            });
          }),
        );
        final payload = {
          'policy_id': 'p 1',
          'policy': {'name': '草稿', 'mode': 'failover'},
          'protocol': 'responses',
        };
        final compare = await client.dryRunPolicyCompare(payload);
        expect(seen!.method, 'POST');
        expect(seen!.url.path, '/admin/policies/dry-run-compare');
        expect(jsonDecode(seen!.body), payload);
        expect(compare.orderChanged, isTrue);
        expect(compare.firstCandidateChanged, isTrue);
        expect(compare.saved.policyName, '主分组');
        expect(compare.draft.policyName, '草稿');
        expect(compare.addedNames, ['上游B']);
        expect(compare.removedNames, ['上游C']);
      },
    );

    test('exportPolicies：GET /admin/policies/export 且不带请求体', () async {
      http.Request? seen;
      final payload = {
        'version': 1,
        'exported_at': '2026-12-24T08:00:00Z',
        'policies': const [
          {'name': '主分组', 'mode': 'failover', 'upstreams': []},
        ],
      };
      final client = ApiClient(
        baseUrl: 'http://relay.test',
        adminKey: 'admin-key',
        httpClient: MockClient((request) async {
          seen = request;
          return _json(payload);
        }),
      );
      final exported = await client.exportPolicies();
      expect(seen!.method, 'GET');
      expect(seen!.url.path, '/admin/policies/export');
      expect(seen!.body, isEmpty);
      expect(exported, payload);
    });

    test(
      'importPolicies：POST /admin/policies/import 发送 payload 并返回响应 map',
      () async {
        http.Request? seen;
        final client = ApiClient(
          baseUrl: 'http://relay.test',
          adminKey: 'admin-key',
          httpClient: MockClient((request) async {
            seen = request;
            return _json({
              'imported': 2,
              'policies': [_policyJson(), _policyJson()],
            });
          }),
        );
        final payload = {
          'version': 1,
          'exported_at': '2026-12-24T08:00:00Z',
          'policies': [
            {'name': '主分组', 'mode': 'failover', 'upstreams': const []},
          ],
        };
        final result = await client.importPolicies(payload);
        expect(seen!.method, 'POST');
        expect(seen!.url.path, '/admin/policies/import');
        expect(jsonDecode(seen!.body), payload);
        expect(result['imported'], 2);
        expect((result['policies'] as List).length, 2);
      },
    );

    test(
      'listPolicyRevisions：GET /admin/policies/{id}/revisions 转义路径段',
      () async {
        http.Request? seen;
        final client = ApiClient(
          baseUrl: 'http://relay.test/',
          adminKey: 'admin-key',
          httpClient: MockClient((request) async {
            seen = request;
            return _json({
              'revisions': [_revisionJson(3), _revisionJson(2)],
            });
          }),
        );
        final revisions = await client.listPolicyRevisions('p 1');
        expect(seen!.method, 'GET');
        expect(seen!.url.path, '/admin/policies/p%201/revisions');
        expect(
          seen!.url.toString(),
          'http://relay.test/admin/policies/p%201/revisions',
        );
        expect(revisions.map((r) => r.revision), [3, 2]);
        expect(revisions.first.upstreamCount, 1);
        expect(revisions.first.summary.single, '模式由 failover 改为 adaptive');
      },
    );

    test(
      'getPolicyRevision：GET /admin/policies/{id}/revisions/{revision} 解析单个对象',
      () async {
        http.Request? seen;
        final client = ApiClient(
          baseUrl: 'http://relay.test',
          adminKey: 'admin-key',
          httpClient: MockClient((request) async {
            seen = request;
            return _json(_revisionJson(3));
          }),
        );
        final revision = await client.getPolicyRevision('p 1', 3);
        expect(seen!.method, 'GET');
        expect(seen!.url.path, '/admin/policies/p%201/revisions/3');
        expect(
          seen!.url.toString(),
          'http://relay.test/admin/policies/p%201/revisions/3',
        );
        expect(seen!.body, isEmpty);
        expect(revision.id, 'rev-3');
        expect(revision.mode, 'adaptive');
      },
    );

    test(
      'rollbackPolicy：POST .../rollback 发送 {} 并按 PolicyDetailRead 解析且省略 enabled 默认 true',
      () async {
        http.Request? seen;
        final client = ApiClient(
          baseUrl: 'http://relay.test',
          adminKey: 'admin-key',
          httpClient: MockClient((request) async {
            seen = request;
            return _json(_policyJson());
          }),
        );
        final policy = await client.rollbackPolicy('p 1', 3);
        expect(seen!.method, 'POST');
        expect(
          seen!.url.toString(),
          'http://relay.test/admin/policies/p%201/revisions/3/rollback',
        );
        expect(jsonDecode(seen!.body), const <String, dynamic>{});
        expect(policy.id, 'p 1');
        expect(policy.upstreams.single.enabled, isTrue);
        expect(policy.upstreams.single.upstreamId, 'u1');
      },
    );

    test(
      'usagePolicyComparison：GET /admin/usage/policy-comparison 使用 filter.toQuery()',
      () async {
        http.Request? seen;
        final client = ApiClient(
          baseUrl: 'http://relay.test',
          adminKey: 'admin-key',
          httpClient: MockClient((request) async {
            seen = request;
            return _json({
              'rows': [
                {
                  'policy_id': 'p1',
                  'policy_name': '主分组',
                  'mode': 'adaptive',
                  'requests': 12,
                  'success_rate': 0.5,
                  'retry_rate': null,
                  'switch_rate': null,
                  'ttfb_p50_ms': 100.0,
                  'ttfb_p95_ms': null,
                  'estimated_cost_micros': 250000,
                  'currency': 'USD',
                  'cache_hit_rate': 0.25,
                },
              ],
            });
          }),
        );
        const filter = LogFilter(
          range: '24h',
          policyId: 'p1',
          downstreamId: 'd1',
          statusClass: 'success',
        );
        final rows = await client.usagePolicyComparison(filter);
        expect(seen!.method, 'GET');
        expect(seen!.url.path, '/admin/usage/policy-comparison');
        expect(seen!.url.queryParameters, filter.toQuery());
        expect(seen!.url.queryParameters, {
          'range': '24h',
          'policy_id': 'p1',
          'downstream_id': 'd1',
          'status_class': 'success',
        });
        expect(rows, hasLength(1));
        expect(rows.single.successRate, 0.5);
        expect(rows.single.retryRate, isNull);
        expect(rows.single.estimatedCostMicros, 250000.0);
      },
    );

    test(
      'ValidationException.details 解析 409 downstreams 与 400 field，details 可空',
      () async {
        final conflictClient = ApiClient(
          baseUrl: 'http://relay.test',
          adminKey: 'admin-key',
          httpClient: MockClient(
            (_) async => _json({
              'error': {
                'code': 'conflict',
                'message': '分组被启用中的下游引用',
                'retryable': false,
                'details': {
                  'downstreams': [
                    {'id': 'd1', 'name': '生产下游A'},
                    {'id': 'd2', 'name': '生产下游B'},
                  ],
                },
              },
            }, 409),
          ),
        );
        try {
          await conflictClient.rollbackPolicy('p1', 1);
          fail('应当抛出 ValidationException');
        } on ValidationException catch (error) {
          expect(error.status, 409);
          expect(error.code, 'conflict');
          expect(error.details, isNotNull);
          final list = (error.details!['downstreams'] as List)
              .cast<Map<String, dynamic>>();
          expect(list.map((item) => item['name']), ['生产下游A', '生产下游B']);
        }

        final importClient = ApiClient(
          baseUrl: 'http://relay.test',
          adminKey: 'admin-key',
          httpClient: MockClient(
            (_) async => _json({
              'error': {
                'code': 'invalid_request',
                'field': 'policies',
                'message': '上游不存在：缺失上游',
              },
            }, 400),
          ),
        );
        try {
          await importClient.importPolicies(const {
            'version': 1,
            'policies': [],
          });
          fail('应当抛出 ValidationException');
        } on ValidationException catch (error) {
          expect(error.field, 'policies');
          expect(error.message, contains('缺失上游'));
          expect(error.details, isNull);
        }
      },
    );

    test('8 个新方法遇到 401 统一抛 UnauthorizedException', () async {
      final client = ApiClient(
        baseUrl: 'http://relay.test',
        adminKey: 'bad-key',
        httpClient: MockClient((request) async {
          expect(request.headers['Authorization'], 'Bearer bad-key');
          return _json({
            'error': {'code': 'unauthorized', 'message': 'invalid key'},
          }, 401);
        }),
      );
      final calls = <Future<Object?> Function()>[
        () => client.dryRunPolicyDraft(const {'protocol': 'chat_completions'}),
        () => client.dryRunPolicyCompare(const {'policy_id': 'p1'}),
        () => client.exportPolicies(),
        () => client.importPolicies(const {'version': 1, 'policies': []}),
        () => client.listPolicyRevisions('p1'),
        () => client.getPolicyRevision('p1', 1),
        () => client.rollbackPolicy('p1', 1),
        () => client.usagePolicyComparison(const LogFilter()),
      ];
      for (final call in calls) {
        await expectLater(call(), throwsA(isA<UnauthorizedException>()));
      }
    });
  });
}
