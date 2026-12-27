import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/models.dart';

import 'test_support.dart';

void main() {
  test('设置读取与更新使用约定端点和写字段', () async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      if (request.method == 'GET') {
        return http.Response(
          jsonEncode({
            'settings': _settingsJson(),
            'env': [
              {
                'name': 'MSR_PG_DSN',
                'value': null,
                'secret': true,
                'set': true,
              },
            ],
            'derived': {
              'gateway_listen': ':12347',
              'admin_listen': ':12346',
              'redis': {'enabled': false, 'cache_ttl_seconds': 0},
            },
          }),
          200,
        );
      }
      return http.Response(
        jsonEncode({'settings': _settingsJson(gatewayKey: 'sk-new')}),
        200,
      );
    });

    final response = await client.getSettings();
    final updated = await client.updateSettings(
      response.settings.copyWith(gatewayKey: 'sk-new'),
    );

    expect(response.settings.gatewayKey, 'sk-old');
    expect(updated.gatewayKey, 'sk-new');
    expect(requests.map((request) => request.method), ['GET', 'PUT']);
    expect(requests.map((request) => request.url.path), [
      '/admin/settings',
      '/admin/settings',
    ]);
    expect(jsonDecode(requests.last.body), {
      'gateway_key': 'sk-new',
      'cooldown_threshold': 3,
      'cooldown_duration_seconds': 60,
      'response_header_timeout_seconds': 60,
      'stream_idle_timeout_seconds': 120,
      'log_retention_days': 7,
      'capture_bodies': false,
      'upstream_auto_check': true,
      'upstream_check_timeout_seconds': 15,
    });
  });

  test('请求日志方法构造筛选、游标、转义详情路径和清空请求', () async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      if (request.method == 'DELETE') return http.Response('', 204);
      if (request.url.path == '/admin/logs/requests') {
        return http.Response(
          jsonEncode({
            'items': [_summaryJson()],
            'next_cursor': 'next-page',
          }),
          200,
        );
      }
      return http.Response(
        jsonEncode({
          ..._summaryJson(),
          'trace': _minimalTrace(),
          'attempts': [],
        }),
        200,
      );
    });
    final filter = LogFilter(
      range: '30d',
      source: 'gateway',
      downstreamId: 'd1',
      policyId: 'p1',
      upstreamId: 'u1',
      statusClass: 'success',
      retried: true,
      requestId: 'req-1',
    );

    final page = await client.listRequestLogs(
      filter,
      cursor: 'cursor/1',
      limit: 50,
    );
    final detail = await client.getRequestLog('req/1');
    await client.clearRequestLogs();

    expect(page.items.single.id, 'req-1');
    expect(page.nextCursor, 'next-page');
    expect(detail.trace.schema, 1);
    expect(requests[0].method, 'GET');
    expect(requests[0].url.queryParameters, {
      ...filter.toQuery(),
      'cursor': 'cursor/1',
      'limit': '50',
    });
    expect(requests[1].method, 'GET');
    expect(
      requests[1].url.toString(),
      contains('/admin/logs/requests/req%2F1'),
    );
    expect(requests[2].method, 'DELETE');
    expect(requests[2].url.path, '/admin/logs/requests');
  });

  test('服务日志增量筛选与清空使用独立端点', () async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      if (request.method == 'DELETE') return http.Response('', 204);
      return http.Response(
        jsonEncode({
          'entries': [
            {
              'seq': 4,
              'time': '2026-12-19T10:00:00Z',
              'level': 'ERROR',
              'source': 'gateway',
              'message': 'failed',
              'attrs': const {},
            },
          ],
          'next': 5,
          'reset': true,
        }),
        200,
      );
    });

    final batch = await client.listServiceLogs(
      since: 3,
      limit: 200,
      level: 'ERROR',
      source: 'gateway',
    );
    await client.clearServiceLogs();

    expect(batch.entries.single.seq, 4);
    expect(batch.next, 5);
    expect(batch.reset, isTrue);
    expect(requests.first.url.queryParameters, {
      'since': '3',
      'limit': '200',
      'level': 'ERROR',
      'source': 'gateway',
    });
    expect(requests.last.method, 'DELETE');
    expect(requests.last.url.path, '/admin/logs/service');
  });

  test('用量汇总、趋势和分组统计复用 LogFilter 并附加专属参数', () async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      final response = switch (request.url.path) {
        '/admin/usage/summary' => {
          'total_tokens': 3,
          'requests': 1,
          'success_rate': 1.0,
          'input_tokens': 1,
          'output_tokens': 1,
          'cache_read_tokens': 1,
          'cache_hit_rate': 1.0,
          'avg_ttfb_ms': 2.0,
          'retry_rate': 0.0,
        },
        '/admin/usage/trend' => {
          'bucket': 'day',
          'points': [
            {
              't': '2026-12-19T00:00:00Z',
              'requests': 1,
              'input_tokens': 1,
              'output_tokens': 1,
              'cache_read_tokens': 1,
              'errors': 0,
            },
          ],
        },
        '/admin/usage/breakdown' => {
          'by': 'upstream',
          'rows': [
            {
              'id': 'u1',
              'name': 'A',
              'requests': 1,
              'success_rate': 1.0,
              'input_tokens': 1,
              'output_tokens': 1,
              'cache_read_tokens': 1,
              'avg_duration_ms': 2.0,
            },
          ],
        },
        _ => throw StateError('unexpected path'),
      };
      return http.Response(jsonEncode(response), 200);
    });
    const filter = LogFilter(range: 'today', source: 'chat');

    final summary = await client.usageSummary(filter);
    final trend = await client.usageTrend(
      filter,
      bucket: 'auto',
      tz: 'Asia/Shanghai',
    );
    final breakdown = await client.usageBreakdown(filter, by: 'upstream');

    expect(summary.totalTokens, 3);
    expect(trend.points.single.totalTokens, 3);
    expect(breakdown.rows.single.id, 'u1');
    expect(requests[0].url.queryParameters, filter.toQuery());
    expect(requests[1].url.queryParameters, {
      ...filter.toQuery(),
      'bucket': 'auto',
      'tz': 'Asia/Shanghai',
    });
    expect(requests[2].url.queryParameters, {
      ...filter.toQuery(),
      'by': 'upstream',
    });
  });

  test('对话会话与消息七个方法的 method、path、body 正确', () async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      if (request.method == 'DELETE' || request.method == 'PATCH') {
        return http.Response('', 204);
      }
      if (request.url.path == '/admin/chat/sessions') {
        if (request.method == 'GET') {
          return http.Response(
            jsonEncode({
              'sessions': [_sessionJson()],
            }),
            200,
          );
        }
        return http.Response(jsonEncode(_sessionJson()), 201);
      }
      if (request.method == 'POST') {
        return http.Response(
          jsonEncode({
            'messages': [_messageJson(role: 'user'), _messageJson()],
          }),
          200,
        );
      }
      return http.Response(
        jsonEncode({
          'messages': [_messageJson()],
        }),
        200,
      );
    });

    expect((await client.listChatSessions()).single.id, 's1');
    expect((await client.createChatSession()).downstreamId, 'd1');
    await client.renameChatSession('s 1', '新标题');
    await client.deleteChatSession('s1');
    expect((await client.listChatMessages('s1')).single.content, 'answer');
    final sent = await client.sendChatMessage(
      's1',
      '问题',
      downstreamId: 'd1',
      protocol: 'chat_completions',
      effort: 'low',
    );
    await client.clearChatMessages('s1');

    expect(sent, hasLength(2));
    expect(requests[0].method, 'GET');
    expect(requests[0].url.path, '/admin/chat/sessions');
    expect(requests[1].method, 'POST');
    expect(requests[1].body, isEmpty);
    expect(requests[2].method, 'PATCH');
    expect(requests[2].url.toString(), contains('/admin/chat/sessions/s%201'));
    expect(jsonDecode(requests[2].body), {'title': '新标题'});
    expect(requests[3].method, 'DELETE');
    expect(requests[3].url.path, '/admin/chat/sessions/s1');
    expect(requests[4].method, 'GET');
    expect(requests[4].url.path, '/admin/chat/sessions/s1/messages');
    expect(requests[5].method, 'POST');
    expect(jsonDecode(requests[5].body), {
      'content': '问题',
      'downstream_id': 'd1',
      'protocol': 'chat_completions',
      'effort': 'low',
    });
    expect(requests[6].method, 'DELETE');
    expect(requests[6].url.path, '/admin/chat/sessions/s1/messages');
  });

  test('sendChatMessage 非空附件写 attachments 数组，空附件省略且解析返回附件', () async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      final decoded = jsonDecode(request.body) as Map<String, dynamic>;
      final sentAttachments = decoded['attachments'] as List? ?? const [];
      return http.Response(
        jsonEncode({
          'messages': [
            {
              'id': 1,
              'session_id': 's1',
              'role': 'user',
              'content': decoded['content'],
              'attachments': sentAttachments,
              'meta': const {},
              'created_at': '2026-12-19T10:00:00Z',
            },
            {
              'id': 2,
              'session_id': 's1',
              'role': 'assistant',
              'content': 'answer',
              'attachments': const [],
              'meta': const {'effective_effort': 'high'},
              'created_at': '2026-12-19T10:00:00Z',
            },
          ],
        }),
        200,
        headers: const {'content-type': 'application/json; charset=utf-8'},
      );
    });

    const attachments = [
      ChatAttachment(mime: 'image/png', data: 'aGVsbG8='),
      ChatAttachment(mime: 'image/webp', data: 'BAUG'),
    ];
    final sent = await client.sendChatMessage(
      's1',
      '',
      downstreamId: 'd1',
      protocol: 'chat_completions',
      attachments: attachments,
    );
    await client.sendChatMessage(
      's1',
      '纯文本',
      downstreamId: 'd1',
      protocol: 'chat_completions',
    );

    expect(requests, hasLength(2));
    expect(requests[0].method, 'POST');
    expect(requests[0].url.path, '/admin/chat/sessions/s1/messages');
    expect(jsonDecode(requests[0].body), {
      'content': '',
      'downstream_id': 'd1',
      'protocol': 'chat_completions',
      'attachments': [
        {'mime': 'image/png', 'data': 'aGVsbG8='},
        {'mime': 'image/webp', 'data': 'BAUG'},
      ],
    });
    expect(sent, hasLength(2));
    expect(sent.first.attachments, attachments);
    expect(sent.first.attachments.first.mime, 'image/png');
    expect(sent.last.attachments, isEmpty);
    expect(sent.last.meta['effective_effort'], 'high');

    final secondBody = jsonDecode(requests[1].body) as Map<String, dynamic>;
    expect(secondBody.containsKey('attachments'), isFalse);
    expect(secondBody.containsKey('effort'), isFalse);
  });

  test('updateUpstream 全量 PUT 携带完整 capabilities 并解析响应', () async {
    final requests = <http.Request>[];
    const capabilities = UpstreamCapabilities(
      vision: 'supported',
      reasoning: ReasoningCapabilities(
        support: 'supported',
        levelsKnown: true,
        levels: ['low', 'medium'],
        supportsOff: 'supported',
        supportsBudget: 'unsupported',
      ),
    );
    final client = fakeClient((request) async {
      requests.add(request);
      final write = jsonDecode(request.body) as Map<String, dynamic>;
      return http.Response(
        jsonEncode({
          'id': 'u1',
          'name': write['name'],
          'protocol': write['protocol'],
          'capabilities': write['capabilities'],
        }),
        200,
      );
    });
    final draft = UpstreamDraft(
      id: 'u1',
      name: 'A',
      protocol: 'chat_completions',
      baseUrl: 'https://a.example.com',
      nativeModel: 'gpt-a',
      apiKey: 'secret',
      capabilities: capabilities,
    );

    final saved = await client.updateUpstream(draft);

    expect(requests.single.method, 'PUT');
    expect(requests.single.url.path, '/admin/upstreams/u1');
    final body = jsonDecode(requests.single.body) as Map<String, dynamic>;
    expect(body['capabilities'], capabilities.toJson());
    expect(body['capabilities'], {
      'vision': 'supported',
      'reasoning': {
        'support': 'supported',
        'levels_known': true,
        'levels': ['low', 'medium'],
        'supports_off': 'supported',
        'supports_budget': 'unsupported',
      },
    });
    expect(saved.capabilities, capabilities);
  });
}

Map<String, dynamic> _settingsJson({String gatewayKey = 'sk-old'}) => {
  'gateway_key': gatewayKey,
  'cooldown_threshold': 3,
  'cooldown_duration_seconds': 60,
  'response_header_timeout_seconds': 60,
  'stream_idle_timeout_seconds': 120,
  'log_retention_days': 7,
  'capture_bodies': false,
  'updated_at': '2026-12-19T10:00:00Z',
};

Map<String, dynamic> _summaryJson() => {
  'id': 'req-1',
  'created_at': '2026-12-19T10:00:00Z',
  'source': 'gateway',
  'protocol': 'chat_completions',
  'downstream_id': 'd1',
  'downstream_name': 'gpt',
  'policy_id': 'p1',
  'policy_name': 'pool',
  'mode': 'failover',
  'upstream_id': 'u1',
  'upstream_name': 'A',
  'attempts': 1,
  'status': 200,
  'status_class': 'success',
  'error_code': null,
  'error_message': null,
  'stream': false,
  'ttfb_ms': 10,
  'duration_ms': 20,
  'input_tokens': 1,
  'output_tokens': 1,
  'cache_read_tokens': 1,
};

Map<String, dynamic> _minimalTrace() => {
  'schema': 1,
  'truncated': false,
  'route': const {},
  'facts': const {},
  'context': const {},
  'attempts': const [],
  'terminal': const {'reason': 'completed', 'status': 200},
};

Map<String, dynamic> _sessionJson() => {
  'id': 's1',
  'title': 'New chat',
  'downstream_id': 'd1',
  'protocol': 'chat_completions',
  'created_at': '2026-12-19T09:00:00Z',
  'updated_at': '2026-12-19T10:00:00Z',
};

Map<String, dynamic> _messageJson({String role = 'assistant'}) => {
  'id': role == 'user' ? 1 : 2,
  'session_id': 's1',
  'role': role,
  'content': role == 'user' ? 'question' : 'answer',
  'request_id': 'req-1',
  'meta': const {},
  'created_at': '2026-12-19T10:00:00Z',
};
