import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:msr_admin/api_client.dart';
import 'package:msr_admin/models.dart';

import 'test_support.dart';

void main() {
  test('Group 列表与 CRUD 严格使用 /admin/groups 契约', () async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      if (request.method == 'GET') {
        return http.Response(
          jsonEncode({
            'groups': [groupJson()],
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

    final groups = await client.listGroups();
    expect(groups.single.name, 'public-model');
    await client.createGroup(Group(id: '', name: 'public-model', note: 'n'));
    await client.getGroup('g 1');
    await client.updateGroup(
      Group(id: 'g1', name: 'public-model', enabled: false),
    );
    await client.deleteGroup('g1');

    expect(requests[0].url.path, '/admin/groups');
    expect(requests[0].headers['Authorization'], 'Bearer admin-secret');
    expect(requests[1].method, 'POST');
    expect(jsonDecode(requests[1].body), {
      'name': 'public-model',
      'note': 'n',
      'enabled': true,
    });
    expect(requests[2].url.toString(), contains('/admin/groups/g%201'));
    expect(requests[3].method, 'PUT');
    expect(jsonDecode(requests[3].body)['enabled'], isFalse);
    expect(requests[4].method, 'DELETE');
  });

  test('Member 整组 PUT 提交有序草稿并解析 200 members', () async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      if (request.method == 'GET') {
        return http.Response(
          jsonEncode({
            'members': [memberJson(id: 'm1')],
          }),
          200,
        );
      }
      return http.Response(
        jsonEncode({
          'members': [
            memberJson(id: 'm2', position: 0),
            memberJson(id: 'm1', position: 1),
          ],
        }),
        200,
      );
    });
    expect((await client.listMembers('g1')).single.apiKeyConfigured, isTrue);

    final retained = MemberDraft.fromMember(
      Member.fromJson(memberJson(id: 'm1')),
    );
    final created = MemberDraft(
      name: 'new',
      protocol: 'anthropic',
      baseUrl: 'https://new.example.com',
      nativeModel: 'claude',
      apiKey: '',
      apiKeyTouched: true,
      defaults: const {'temperature': 0.2},
      overrides: const {'stream': true},
      strip: const ['metadata.user_id'],
      enabled: false,
    );
    final result = await client.replaceMembers('g1', [created, retained]);
    final body = jsonDecode(requests.last.body) as Map<String, dynamic>;
    final sent = (body['members'] as List).cast<Map<String, dynamic>>();
    expect(requests.last.url.path, '/admin/groups/g1/members');
    expect(sent[0]['api_key'], '');
    expect(sent[0]['defaults'], {'temperature': 0.2});
    expect(sent[0]['overrides'], {'stream': true});
    expect(sent[0]['strip'], ['metadata.user_id']);
    expect(sent[0].containsKey('position'), isFalse, reason: '数组顺序就是 position');
    expect(sent[1].containsKey('api_key'), isFalse);
    expect(sent[1]['id'], 'm1');
    expect(result.map((member) => member.id), ['m2', 'm1']);
  });

  test('dry-run body 含协议与可选 tried_ids，并解析候选/排除', () async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      return http.Response(
        jsonEncode({
          'candidates': [
            {
              'id': 'm1',
              'name': 'a',
              'protocol': 'openai_chat',
              'native_model': 'gpt',
              'position': 0,
            },
          ],
          'excluded': [
            {'member_id': 'm2', 'name': 'b', 'reason': 'protocol_mismatch'},
          ],
        }),
        200,
      );
    });
    final result = await client.dryRun('g1', 'openai_chat', triedIds: ['m0']);
    final body = jsonDecode(requests.single.body) as Map<String, dynamic>;
    expect(requests.single.url.path, '/admin/groups/g1/dry-run');
    expect(body, {
      'protocol': 'openai_chat',
      'tried_ids': ['m0'],
    });
    expect(result.candidates.single.id, 'm1');
    expect(result.excluded.single.reason, 'protocol_mismatch');
  });

  test('runtime 列表解包装，reset 按 member_id 单段编码', () async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      if (request.method == 'DELETE') return http.Response('', 204);
      return http.Response(
        jsonEncode({
          'runtime': [
            {
              'member_id': 'm1',
              'member_name': 'a',
              'group_id': 'g1',
              'group_name': 'g',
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
    expect((await client.listRuntime()).single.usage.cacheReadTokens, 3);
    await client.resetRuntime('member/1');
    expect(requests.last.method, 'DELETE');
    expect(requests.last.url.toString(), contains('/admin/runtime/member%2F1'));
  });

  test('管理错误解析 code/message/field/retryable', () async {
    final client = fakeClient(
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
    try {
      await client.listGroups();
      fail('应抛出 ValidationException');
    } on ValidationException catch (error) {
      expect(error.code, 'invalid_request');
      expect(error.field, 'base_url');
      expect(error.retryable, isTrue);
    }
  });

  test('401、传输失败与非 JSON 错误分别映射', () async {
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
    try {
      await bad.listGroups();
      fail('应抛出 ValidationException');
    } on ValidationException catch (error) {
      expect(error.message, contains('503'));
      expect(error.retryable, isTrue);
    }
  });
}
