import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:msr_admin/api_client.dart';
import 'package:msr_admin/models.dart';

import 'test_support.dart';

void main() {
  test('独立 Upstream CRUD 不携带 Policy 或 position', () async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      if (request.method == 'GET' && request.url.path == '/admin/upstreams') {
        return http.Response(
          jsonEncode({
            'upstreams': [upstreamJson(id: 'u1')],
          }),
          200,
        );
      }
      if (request.method == 'DELETE') return http.Response('', 204);
      return http.Response(
        jsonEncode(upstreamJson(id: 'u1')),
        request.method == 'POST' ? 201 : 200,
      );
    });
    expect((await client.listUpstreams()).single.id, 'u1');
    final created = UpstreamDraft(
      name: 'new',
      protocol: 'chat_completions',
      baseUrl: 'https://example.com',
      nativeModel: 'gpt',
      apiKey: 'secret',
    );
    await client.createUpstream(created);
    await client.getUpstream('u 1');
    await client.updateUpstream(
      UpstreamDraft.fromUpstream(
        Upstream.fromJson(upstreamJson(id: 'u1')),
      ).copyWith(apiKey: 'updated-secret', enabled: false),
    );
    await client.deleteUpstream('u1');
    expect(requests[1].url.path, '/admin/upstreams');
    expect(jsonDecode(requests[1].body)['api_key'], 'secret');
    expect(jsonDecode(requests[1].body).containsKey('policy_id'), isFalse);
    expect(requests[2].url.toString(), contains('/admin/upstreams/u%201'));
    expect(jsonDecode(requests[3].body)['api_key'], 'updated-secret');
    expect(requests[4].method, 'DELETE');
  });

  test('Upstream 启停走独立 PATCH 且只提交 enabled', () async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      return http.Response(jsonEncode(upstreamJson(id: 'u1')), 200);
    });

    final saved = await client.setUpstreamEnabled('u 1', false);

    expect(saved.id, 'u1');
    expect(requests.single.method, 'PATCH');
    expect(
      requests.single.url.toString(),
      contains('/admin/upstreams/u%201/enabled'),
    );
    expect(jsonDecode(requests.single.body), {'enabled': false});
  });

  test('Policy CRUD 使用聚合端点并一次提交 config 与有序成员', () async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      if (request.method == 'GET' && request.url.path == '/admin/policies') {
        return http.Response(
          jsonEncode({
            'policies': [policyJson(upstreamCount: 2, downstreamCount: 1)],
          }),
          200,
        );
      }
      if (request.method == 'DELETE') return http.Response('', 204);
      return http.Response(
        jsonEncode(policyJson()),
        request.method == 'POST' ? 201 : 200,
      );
    });

    final policies = await client.listPolicies();
    expect(policies.single.upstreamCount, 2);
    expect(policies.single.downstreamCount, 1);
    const config = StrategyConfig(
      maxAttempts: 3,
      retryOn: ['transport', 'status_429', 'status_5xx'],
    );
    await client.createPolicy(
      PolicyDraft(
        name: 'pool',
        note: 'primary pool',
        mode: 'round_robin',
        config: config,
        upstreams: [
          PolicyUpstreamBinding(
            upstreamId: 'u2',
            upstream: Upstream.fromJson(upstreamJson(id: 'u2')),
          ),
          PolicyUpstreamBinding(
            upstreamId: 'u1',
            upstream: Upstream.fromJson(upstreamJson(id: 'u1')),
            enabled: false,
          ),
        ],
      ),
    );
    await client.getPolicy('p 1');
    await client.updatePolicy(
      const PolicyDraft(
        id: 'p1',
        name: 'pool',
        note: 'primary pool',
        mode: 'failover',
      ),
    );
    await client.deletePolicy('p1');

    expect(requests[1].url.path, '/admin/policies');
    expect(jsonDecode(requests[1].body), {
      'name': 'pool',
      'note': 'primary pool',
      'enabled': true,
      'mode': 'round_robin',
      'config': {
        'max_attempts': 3,
        'retry_on': ['transport', 'status_429', 'status_5xx'],
        'retry_backoff_ms': 0,
      },
      'upstreams': [
        {'upstream_id': 'u2', 'enabled': true, 'weight': 1},
        {'upstream_id': 'u1', 'enabled': false, 'weight': 1},
      ],
    });
    expect(requests[2].url.toString(), contains('/admin/policies/p%201'));
    expect(requests[3].url.path, '/admin/policies/p1');
    final update = jsonDecode(requests[3].body) as Map<String, dynamic>;
    expect(update.containsKey('custom'), isFalse);
    expect(update['config'], {
      'max_attempts': 0,
      'retry_on': retryConditions,
      'retry_backoff_ms': 0,
    });
    expect(update['upstreams'], isEmpty);
    expect(requests[4].method, 'DELETE');
    expect(
      requests.every((request) => !request.url.path.contains('/groups')),
      isTrue,
    );
  });

  test('Downstream CRUD 只写 policy_id，dry-run 解析完整分组结果', () async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      if (request.url.path.endsWith('/dry-run')) {
        return http.Response(
          jsonEncode({
            'policy_id': 'p1',
            'policy_name': 'pool',
            'mode': 'sticky_failover',
            'effective_order': 'sticky_failover',
            'active_upstream_id': 'u1',
            'max_attempts': 3,
            'offset': 8,
            'seed': 42,
            'matched_rule': 'cn-tools',
            'session_key_found': true,
            'candidates': [
              {
                'id': 'u1',
                'name': 'a',
                'protocol': 'chat_completions',
                'native_model': 'gpt',
                'position': 0,
                'policy_id': 'p1',
                'policy_name': 'pool',
                'weight': 5,
                'inflight': 2,
                'score': 0.5,
                'reason': 'test',
                'active': true,
              },
            ],
            'excluded': [
              {
                'upstream_id': 'u2',
                'name': 'b',
                'policy_id': 'p1',
                'policy_name': 'pool',
                'reason': 'binding_disabled',
              },
            ],
          }),
          200,
        );
      }
      if (request.method == 'GET' && request.url.path == '/admin/downstreams') {
        return http.Response(
          jsonEncode({
            'downstreams': [downstreamJson()],
          }),
          200,
        );
      }
      if (request.method == 'DELETE') return http.Response('', 204);
      return http.Response(
        jsonEncode(downstreamJson()),
        request.method == 'POST' ? 201 : 200,
      );
    });

    expect((await client.listDownstreams()).single.policyName, 'pool');
    await client.createDownstream(
      const DownstreamDraft(name: 'public-model', policyId: 'p1'),
    );
    await client.getDownstream('d 1');
    await client.updateDownstream(
      const DownstreamDraft(
        id: 'd1',
        name: 'public-model',
        policyId: 'p2',
        enabled: false,
      ),
    );
    final selection = await client.dryRun(
      'd1',
      'chat_completions',
      triedIds: ['u0'],
      headers: const {'x-session': 'session-1'},
      body: const {
        'metadata': {'tenant': 'cn'},
      },
      seed: 42,
    );
    await client.deleteDownstream('d1');

    final create = jsonDecode(requests[1].body) as Map<String, dynamic>;
    expect(create['policy_id'], 'p1');
    expect(create.containsKey('groups'), isFalse);
    expect(create.containsKey('bindings'), isFalse);
    expect(requests[2].url.toString(), contains('/admin/downstreams/d%201'));
    expect(jsonDecode(requests[3].body)['policy_id'], 'p2');
    expect(requests[4].url.path, '/admin/downstreams/d1/dry-run');
    expect(jsonDecode(requests[4].body), {
      'protocol': 'chat_completions',
      'tried_ids': ['u0'],
      'headers': {'x-session': 'session-1'},
      'body': {
        'metadata': {'tenant': 'cn'},
      },
      'seed': 42,
    });
    expect(selection.policyId, 'p1');
    expect(selection.policyName, 'pool');
    expect(selection.mode, 'sticky_failover');
    expect(selection.effectiveOrder, 'sticky_failover');
    expect(selection.activeUpstreamId, 'u1');
    expect(selection.maxAttempts, 3);
    expect(selection.offset, 8);
    expect(selection.seed, 42);
    expect(selection.matchedRule, 'cn-tools');
    expect(selection.sessionKeyFound, isTrue);
    expect(selection.candidates.single.policyName, 'pool');
    expect(selection.candidates.single.weight, 5);
    expect(selection.candidates.single.inflight, 2);
    expect(selection.candidates.single.score, 0.5);
    expect(selection.candidates.single.active, isTrue);
    expect(selection.excluded.single.reason, 'binding_disabled');
  });

  test('runtime 按 upstream_id 重置并解析多分组归属', () async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      if (request.method == 'DELETE') return http.Response('', 204);
      return http.Response(
        jsonEncode({
          'runtime': [
            {
              'upstream_id': 'u1',
              'upstream_name': 'a',
              'policy_ids': ['p1', 'p2'],
              'policy_names': ['one', 'two'],
              'enabled': true,
              'has_record': true,
              'cooling': false,
              'consecutive_failures': 0,
              'usage': {
                'input_tokens': 1,
                'output_tokens': 2,
                'cache_read_tokens': 3,
                'request_count': 4,
              },
            },
          ],
        }),
        200,
      );
    });
    final state = (await client.listRuntime()).single;
    expect(state.policyIds, ['p1', 'p2']);
    expect(state.policyNames, ['one', 'two']);
    expect(state.usage.cacheReadTokens, 3);
    await client.resetRuntime('upstream/1');
    expect(
      requests.last.url.toString(),
      contains('/admin/runtime/upstream%2F1'),
    );
  });

  test('集合响应中的 null 列表统一返回空列表', () async {
    final client = fakeClient((request) async {
      final key = switch (request.url.path) {
        '/admin/upstreams' => 'upstreams',
        '/admin/policies' => 'policies',
        '/admin/downstreams' => 'downstreams',
        '/admin/runtime' => 'runtime',
        _ => throw StateError('unexpected path'),
      };
      return http.Response(jsonEncode({key: null}), 200);
    });

    expect(await client.listUpstreams(), isEmpty);
    expect(await client.listPolicies(), isEmpty);
    expect(await client.listDownstreams(), isEmpty);
    expect(await client.listRuntime(), isEmpty);
  });

  test('管理错误、401、传输失败与非 JSON 错误保持映射', () async {
    final invalid = fakeClient(
      (_) async => http.Response(
        jsonEncode({
          'error': {
            'code': 'invalid_request',
            'message': 'retry conditions required',
            'field': 'config.retry_on',
            'retryable': true,
          },
        }),
        400,
      ),
    );
    expect(
      invalid.createPolicy(
        const PolicyDraft(
          name: 'pool',
          mode: 'failover',
          config: StrategyConfig(maxAttempts: 2, retryOn: []),
        ),
      ),
      throwsA(
        isA<ValidationException>()
            .having((error) => error.field, 'field', 'config.retry_on')
            .having((error) => error.retryable, 'retryable', isTrue),
      ),
    );
    final unauthorized = fakeClient((_) async => http.Response('{}', 401));
    expect(unauthorized.listPolicies(), throwsA(isA<UnauthorizedException>()));
    final unreachable = ApiClient(
      baseUrl: 'http://relay.test',
      adminKey: 'k',
      httpClient: MockClient(
        (_) async => throw http.ClientException('offline'),
      ),
    );
    expect(unreachable.listPolicies(), throwsA(isA<UnreachableException>()));
    final bad = fakeClient((_) async => http.Response('oops', 503));
    expect(
      bad.listPolicies(),
      throwsA(
        isA<ValidationException>().having(
          (error) => error.retryable,
          'retryable',
          isTrue,
        ),
      ),
    );
  });

  group('上游兼容性检查 API', () {
    final reportJson = <String, dynamic>{
      'overall_status': 'compatible',
      'checked_at': '2026-12-27T08:00:00Z',
      'duration_ms': 88,
      'protocol': 'chat_completions',
      'endpoint': 'https://u.example.com/v1/chat/completions',
      'http_status': 200,
      'summary': 'ok',
      'source': 'draft',
      'items': [
        {
          'name': 'protocol_endpoint',
          'status': 'pass',
          'http_status': 200,
          'latency_ms': 88,
        },
      ],
    };

    final draft = UpstreamDraft(
      name: 'probe-draft',
      protocol: 'chat_completions',
      baseUrl: 'https://u.example.com',
      nativeModel: 'gpt-4o',
      apiKey: 'sk-secret',
    );

    test('草稿探测走 POST compatibility-check 携带 draft 且不写上游 CRUD 端点', () async {
      final requests = <http.Request>[];
      final client = fakeClient((request) async {
        requests.add(request);
        return http.Response(jsonEncode(reportJson), 200);
      });
      final report = await client.checkUpstreamDraftCompatibility(
        draft: draft,
        timeoutMs: 20000,
        probeCapabilities: false,
      );
      expect(report.overallStatus, 'compatible');
      expect(report.items.single.name, 'protocol_endpoint');
      final req = requests.single;
      expect(req.method, 'POST');
      expect(req.url.path, '/admin/upstreams/compatibility-check');
      final body = jsonDecode(req.body) as Map<String, dynamic>;
      expect(body['timeout_ms'], 20000);
      expect(body['probe_capabilities'], isFalse);
      final draftBody = body['draft'] as Map<String, dynamic>;
      expect(draftBody['api_key'], 'sk-secret');
      expect(draftBody['protocol'], 'chat_completions');
    });

    test('草稿与已存探测缺省不携带可选参数，已存探测编码 id 路径', () async {
      final requests = <http.Request>[];
      final client = fakeClient((request) async {
        requests.add(request);
        return http.Response(jsonEncode(reportJson), 200);
      });
      await client.checkUpstreamDraftCompatibility(draft: draft);
      final draftBody = jsonDecode(requests[0].body) as Map<String, dynamic>;
      expect(draftBody.containsKey('timeout_ms'), isFalse);
      expect(draftBody.containsKey('probe_capabilities'), isFalse);

      final report = await client.checkUpstreamCompatibility(
        'u 1',
        probeCapabilities: true,
      );
      expect(report.protocol, 'chat_completions');
      expect(requests[1].method, 'POST');
      expect(
        requests[1].url.path,
        '/admin/upstreams/u%201/compatibility-check',
      );
      final savedBody = jsonDecode(requests[1].body) as Map<String, dynamic>;
      expect(savedBody, {'probe_capabilities': true});
    });

    test('探测 400 透传 ValidationException 的 field 与 message', () async {
      final client = fakeClient(
        (_) async => http.Response.bytes(
          utf8.encode(
            jsonEncode({
              'error': {
                'code': 'invalid_request',
                'message': 'timeout_ms must be 1..60000',
                'field': 'timeout_ms',
              },
            }),
          ),
          400,
          headers: {'content-type': 'application/json'},
        ),
      );
      await expectLater(
        client.checkUpstreamCompatibility('u1', timeoutMs: 90000),
        throwsA(
          isA<ValidationException>()
              .having((e) => e.field, 'field', 'timeout_ms')
              .having(
                (e) => e.message,
                'message',
                'timeout_ms must be 1..60000',
              ),
        ),
      );
    });

    test('连通性检查走 POST connectivity-check 并解析结果字段', () async {
      final requests = <http.Request>[];
      final client = fakeClient((request) async {
        requests.add(request);
        return http.Response(
          jsonEncode({
            'ok': true,
            'status_code': 200,
            'latency_ms': 31,
            'error': '',
          }),
          200,
        );
      });
      final res = await client.testUpstreamConnectivity('u 1');
      expect(res.ok, isTrue);
      expect(res.statusCode, 200);
      expect(res.latencyMs, 31);
      expect(res.error, '');
      final req = requests.single;
      expect(req.method, 'POST');
      expect(
        req.url.path,
        '/admin/upstreams/${Uri.encodeComponent('u 1')}/connectivity-check',
      );
    });
  });
}
