import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:msr_admin/api_client.dart';
import 'package:msr_admin/models.dart';

import 'test_support.dart';

void main() {
  test('独立 Upstream CRUD 不携带 Group 或 position', () async {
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
      protocol: 'openai_chat',
      baseUrl: 'https://example.com',
      nativeModel: 'gpt',
      apiKey: 'secret',
    );
    await client.createUpstream(created);
    await client.getUpstream('u 1');
    await client.updateUpstream(
      UpstreamDraft.fromUpstream(
        Upstream.fromJson(upstreamJson(id: 'u1')),
      ).copyWith(enabled: false),
    );
    await client.deleteUpstream('u1');
    expect(requests[1].url.path, '/admin/upstreams');
    expect(jsonDecode(requests[1].body)['api_key'], 'secret');
    expect(jsonDecode(requests[1].body).containsKey('group_id'), isFalse);
    expect(requests[2].url.toString(), contains('/admin/upstreams/u%201'));
    expect(jsonDecode(requests[3].body).containsKey('api_key'), isFalse);
    expect(requests[4].method, 'DELETE');
  });

  test('Group CRUD 与上游 N:N 绑定使用独立端点', () async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      if (request.method == 'GET' && request.url.path == '/admin/groups') {
        return http.Response(
          jsonEncode({
            'groups': [groupJson()],
          }),
          200,
        );
      }
      if (request.url.path.endsWith('/upstreams')) {
        if (request.method == 'PUT') {
          return http.Response(
            jsonEncode({
              'bindings': [
                groupUpstreamBindingJson(upstreamId: 'u2'),
                groupUpstreamBindingJson(upstreamId: 'u1', position: 1),
              ],
            }),
            200,
          );
        }
        return http.Response(
          jsonEncode({
            'bindings': [groupUpstreamBindingJson(upstreamId: 'u1')],
          }),
          200,
        );
      }
      if (request.method == 'DELETE') return http.Response('', 204);
      return http.Response(
        jsonEncode(groupJson()),
        request.method == 'POST' ? 201 : 200,
      );
    });
    await client.listGroups();
    await client.createGroup(Group(id: '', name: 'pool'));
    await client.getGroup('g1');
    await client.updateGroup(Group(id: 'g1', name: 'pool'));
    final initial = await client.listGroupUpstreams('g1');
    final result = await client.replaceGroupUpstreams('g1', [
      GroupUpstreamBinding(
        upstreamId: 'u2',
        upstream: Upstream.fromJson(upstreamJson(id: 'u2')),
      ),
      initial.single.copyWith(enabled: false),
    ]);
    expect(requests[5].url.path, '/admin/groups/g1/upstreams');
    expect(jsonDecode(requests[5].body), {
      'bindings': [
        {'upstream_id': 'u2', 'enabled': true},
        {'upstream_id': 'u1', 'enabled': false},
      ],
    });
    expect(result.map((binding) => binding.upstreamId), ['u2', 'u1']);
    await client.deleteGroup('g1');
  });

  test('Downstream CRUD、组绑定和 dry-run 完整使用新契约', () async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      if (request.url.path.endsWith('/dry-run')) {
        return http.Response(
          jsonEncode({
            'candidates': [
              {
                'id': 'u1',
                'name': 'a',
                'protocol': 'openai_chat',
                'native_model': 'gpt',
                'position': 0,
                'group_id': 'g1',
                'group_name': 'pool',
                'group_position': 0,
                'upstream_position': 0,
              },
            ],
            'excluded': [
              {
                'upstream_id': 'u2',
                'name': 'b',
                'group_id': 'g1',
                'group_name': 'pool',
                'reason': 'binding_disabled',
              },
            ],
          }),
          200,
        );
      }
      if (request.url.path.endsWith('/groups') &&
          request.url.path != '/admin/groups') {
        return http.Response(
          jsonEncode({
            'bindings': [downstreamGroupBindingJson(groupId: 'g1')],
          }),
          200,
        );
      }
      if (request.method == 'GET') {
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
    expect((await client.listDownstreams()).single.name, 'public-model');
    await client.createDownstream(Downstream(id: '', name: 'public-model'));
    await client.getDownstream('d1');
    await client.updateDownstream(Downstream(id: 'd1', name: 'public-model'));
    final bindings = await client.listDownstreamGroups('d1');
    await client.replaceDownstreamGroups('d1', bindings);
    final selection = await client.dryRun(
      'd1',
      'openai_chat',
      triedIds: ['u0'],
    );
    expect(requests[5].url.path, '/admin/downstreams/d1/groups');
    expect(requests[6].url.path, '/admin/downstreams/d1/dry-run');
    expect(jsonDecode(requests[6].body), {
      'protocol': 'openai_chat',
      'tried_ids': ['u0'],
    });
    expect(selection.candidates.single.groupName, 'pool');
    expect(selection.excluded.single.reason, 'binding_disabled');
    await client.deleteDownstream('d1');
  });

  test('runtime 按 upstream_id 重置并解析多组', () async {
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
              'group_ids': ['g1', 'g2'],
              'group_names': ['one', 'two'],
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
    expect(state.groupNames, ['one', 'two']);
    expect(state.usage.cacheReadTokens, 3);
    await client.resetRuntime('upstream/1');
    expect(
      requests.last.url.toString(),
      contains('/admin/runtime/upstream%2F1'),
    );
  });

  test('管理错误、401、传输失败与非 JSON 错误保持映射', () async {
    final invalid = fakeClient(
      (_) async => http.Response(
        jsonEncode({
          'error': {
            'code': 'invalid_request',
            'message': 'bad base url',
            'field': 'base_url',
            'retryable': true,
          },
        }),
        400,
      ),
    );
    expect(
      invalid.listGroups(),
      throwsA(
        isA<ValidationException>()
            .having((error) => error.field, 'field', 'base_url')
            .having((error) => error.retryable, 'retryable', isTrue),
      ),
    );
    final unauthorized = fakeClient((_) async => http.Response('{}', 401));
    expect(unauthorized.listGroups(), throwsA(isA<UnauthorizedException>()));
    final unreachable = ApiClient(
      baseUrl: 'http://relay.test',
      adminKey: 'k',
      httpClient: MockClient(
        (_) async => throw http.ClientException('offline'),
      ),
    );
    expect(unreachable.listGroups(), throwsA(isA<UnreachableException>()));
    final bad = fakeClient((_) async => http.Response('oops', 503));
    expect(
      bad.listGroups(),
      throwsA(
        isA<ValidationException>().having(
          (error) => error.retryable,
          'retryable',
          isTrue,
        ),
      ),
    );
  });
}
