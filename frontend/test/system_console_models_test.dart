import 'package:flutter_test/flutter_test.dart';
import 'package:msr_admin/models.dart';

void main() {
  test('设置响应模型完整往返，写设置不包含 updated_at', () {
    final json = <String, dynamic>{
      'settings': {
        'gateway_key': 'sk-test',
        'cooldown_threshold': 4,
        'cooldown_duration_seconds': 90,
        'response_header_timeout_seconds': 45,
        'stream_idle_timeout_seconds': 120,
        'log_retention_days': 14,
        'capture_bodies': true,
        'upstream_auto_check': false,
        'upstream_check_timeout_seconds': 25,
        'updated_at': '2026-12-19T10:00:00.000Z',
        'future_field': 'ignored',
      },
      'env': [
        {'name': 'MSR_PG_DSN', 'value': null, 'secret': true, 'set': true},
        {'name': 'MSR_LISTEN', 'value': ':12346', 'secret': false, 'set': true},
      ],
      'derived': {
        'gateway_listen': ':12347',
        'admin_listen': ':12346',
        'redis': {'enabled': true, 'cache_ttl_seconds': 300},
      },
      'log_writer': {
        'queued': 0,
        'written': 0,
        'dropped': 0,
        'failed_batches': 0,
      },
    };

    final response = SettingsResponse.fromJson(json);
    expect(response.toJson(), {
      ...json,
      'settings': {...(json['settings'] as Map)..remove('future_field')},
    });
    expect(response.settings.toWriteJson().containsKey('updated_at'), isFalse);
    expect(response.env.first.value, isNull);
    expect(response.env.first.isSet, isTrue);
    expect(response.derived.redisCacheTtlSeconds, 300);
    expect(
      response.settings.copyWith(captureBodies: false).captureBodies,
      isFalse,
    );
  });

  test('LogFilter 统一生成日志与用量查询并支持清空可选项', () {
    final filter = LogFilter(
      range: 'custom',
      from: DateTime.parse('2026-12-01T00:00:00Z'),
      to: DateTime.parse('2026-12-19T00:00:00Z'),
      source: 'chat',
      downstreamId: 'd1',
      policyId: 'p1',
      upstreamId: 'u1',
      statusClass: 'upstream_error',
      retried: false,
      requestId: ' req-1 ',
    );
    expect(filter.toQuery(), {
      'from': '2026-12-01T00:00:00.000Z',
      'to': '2026-12-19T00:00:00.000Z',
      'source': 'chat',
      'downstream_id': 'd1',
      'policy_id': 'p1',
      'upstream_id': 'u1',
      'status_class': 'upstream_error',
      'retried': 'false',
      'request_id': 'req-1',
    });
    expect(const LogFilter().toQuery(), {'range': '7d'});
    final cleared = filter.copyWith(
      source: null,
      downstreamId: null,
      policyId: null,
      upstreamId: null,
      statusClass: null,
      retried: null,
      requestId: null,
      range: 'all',
    );
    expect(cleared.toQuery().keys, {'range', 'from', 'to'});
    expect(cleared, cleared.copyWith());
  });

  test('请求摘要、尝试行和详情兼容 request_id 与未知字段', () {
    final summaryJson = <String, dynamic>{
      'id': 'req-1',
      'created_at': '2026-12-19T10:00:00.000Z',
      'source': 'gateway',
      'protocol': 'anthropic',
      'downstream_id': 'd1',
      'downstream_name': 'claude',
      'policy_id': 'p1',
      'policy_name': '主力组',
      'mode': 'adaptive',
      'upstream_id': 'u1',
      'upstream_name': 'A',
      'attempts': 2,
      'status': 200,
      'status_class': 'success',
      'error_code': null,
      'error_message': null,
      'stream': true,
      'ttfb_ms': 420,
      'duration_ms': 9100,
      'input_tokens': 100,
      'output_tokens': 20,
      'cache_read_tokens': 8,
      'unknown': true,
    };
    final summary = RequestLogSummary.fromJson(summaryJson);
    expect(summary.toJson(), {...summaryJson}..remove('unknown'));
    expect(
      RequestLogSummary.fromJson(const {'request_id': 'legacy'}).id,
      'legacy',
    );

    final traceJson = _traceJson();
    final attemptJson = <String, dynamic>{
      'request_id': 'req-1',
      'seq': 1,
      'upstream_id': 'u1',
      'upstream_name': 'A',
      'started_at': '2026-12-19T10:00:00.000Z',
      'ttfb_ms': 420,
      'duration_ms': 9100,
      'status': 200,
      'error_kind': null,
      'committed': true,
      'cooled': false,
      'retried': false,
      'retry_reason': 'success',
      'input_tokens': 100,
      'output_tokens': 20,
      'cache_read_tokens': 8,
    };
    final detail = RequestLogDetail.fromJson({
      ...summaryJson,
      'trace': traceJson,
      'attempts': [attemptJson],
      'request_body': {'model': 'claude'},
      'response_body': 'ok',
    });
    expect(detail.trace.schema, 1);
    expect(detail.trace.isSupported, isTrue);
    expect(detail.trace.route.retry.statuses, [401, 429]);
    expect(detail.trace.context.activeUpstreamId, isNull);
    expect(
      detail
          .trace
          .attempts
          .single
          .selection
          .candidates
          .single
          .explain
          .weightShare,
      .6,
    );
    expect(
      detail.trace.attempts.single.selection.excluded.single.coolingUntil,
      isNotNull,
    );
    expect(detail.trace.attempts.single.outcome.retry.decision, 'stop');
    expect(detail.attemptRows.single.toJson(), attemptJson);
    expect(detail.trace.toJson(), traceJson);
    expect(detail.toJson()['request_body'], {'model': 'claude'});
    expect(detail.requestId, 'req-1');
  });

  test('未来 trace schema 保留原始 JSON 并要求降级展示', () {
    final json = {
      'schema': 2,
      'future': {'value': 1},
      'attempts': null,
    };
    final trace = RouteTrace.fromJson(json);
    expect(trace.requiresFallback, isTrue);
    expect(trace.attempts, isEmpty);
    expect(trace.toJson(), json);
    expect(const RouteTrace().schema, RouteTrace.supportedSchema);
  });

  test('用量、趋势、统计与服务日志模型支持 null 比率和空列表', () {
    final summaryJson = <String, dynamic>{
      'total_tokens': 128,
      'requests': 4,
      'success_rate': null,
      'input_tokens': 100,
      'output_tokens': 20,
      'cache_read_tokens': 8,
      'cache_hit_rate': null,
      'avg_ttfb_ms': null,
      'retry_rate': null,
    };
    final summary = UsageSummary.fromJson(summaryJson);
    expect(summary.toJson(), summaryJson);
    expect(summary.successRate, isNull);

    final trendJson = <String, dynamic>{
      'bucket': 'hour',
      'points': [
        {
          't': '2026-12-19T10:00:00.000Z',
          'requests': 2,
          'input_tokens': 100,
          'output_tokens': 20,
          'cache_read_tokens': 8,
          'errors': 1,
        },
      ],
    };
    final trend = UsageTrend.fromJson(trendJson);
    expect(trend.toJson(), trendJson);
    expect(trend.points.single.totalTokens, 128);
    expect(trend.points.single.t, trend.points.single.time);

    final breakdownJson = <String, dynamic>{
      'by': 'upstream',
      'rows': [
        {
          'id': 'u1',
          'name': 'A',
          'requests': 2,
          'success_rate': .5,
          'input_tokens': 100,
          'output_tokens': 20,
          'cache_read_tokens': 8,
          'avg_duration_ms': 91.5,
        },
      ],
    };
    expect(UsageBreakdown.fromJson(breakdownJson).toJson(), breakdownJson);

    final serviceJson = <String, dynamic>{
      'entries': [
        {
          'seq': 12,
          'time': '2026-12-19T10:00:00.000Z',
          'level': 'WARN',
          'source': 'gateway',
          'message': 'retry',
          'attrs': {'attempt': 2},
        },
      ],
      'next': 13,
      'reset': false,
    };
    expect(ServiceLogBatch.fromJson(serviceJson).toJson(), serviceJson);
    expect(ServiceLogBatch.fromJson(const {'entries': null}).entries, isEmpty);
    expect(RequestLogPage.fromJson(const {'items': null}).items, isEmpty);
  });

  test('对话会话与消息模型完整往返并暴露助手元数据', () {
    final sessionJson = <String, dynamic>{
      'id': 's1',
      'title': '测试会话',
      'downstream_id': 'd1',
      'protocol': 'chat_completions',
      'created_at': '2026-12-19T09:00:00.000Z',
      'updated_at': '2026-12-19T10:00:00.000Z',
    };
    expect(ChatSession.fromJson(sessionJson).toJson(), sessionJson);
    final messageJson = <String, dynamic>{
      'id': 2,
      'session_id': 's1',
      'role': 'assistant',
      'content': '你好',
      'attachments': <Map<String, dynamic>>[],
      'request_id': 'req-1',
      'meta': {
        'upstream_name': 'A',
        'duration_ms': 91,
        'input_tokens': 100,
        'output_tokens': 20,
        'cache_read_tokens': 8,
      },
      'created_at': '2026-12-19T10:00:00.000Z',
    };
    final message = ChatMessage.fromJson(messageJson);
    expect(message.toJson(), messageJson);
    expect(message.upstreamName, 'A');
    expect(message.durationMs, 91);
    expect(message.inputTokens, 100);
    expect(message.outputTokens, 20);
    expect(message.cacheReadTokens, 8);
    expect(message.attachments, isEmpty);
  });

  test('原生能力模型兼容缺失、部分与非法 JSON 并完整序列化与 copyWith', () {
    const defaultReasoningJson = {
      'support': 'unknown',
      'levels_known': false,
      'levels': null,
      'supports_off': 'unknown',
      'supports_budget': 'unknown',
    };
    const defaultCapabilitiesJson = {
      'vision': 'unknown',
      'reasoning': defaultReasoningJson,
    };

    expect(const UpstreamCapabilities().toJson(), defaultCapabilitiesJson);
    expect(const ReasoningCapabilities().toJson(), defaultReasoningJson);
    expect(
      UpstreamCapabilities.fromJson(const {}).toJson(),
      defaultCapabilitiesJson,
    );
    expect(
      UpstreamCapabilities.fromJson(const {'reasoning': null}).toJson(),
      defaultCapabilitiesJson,
    );
    expect(
      Upstream.fromJson(const {}).capabilities,
      const UpstreamCapabilities(),
    );
    expect(
      Upstream.fromJson(const {'capabilities': 'invalid'}).capabilities.vision,
      'unknown',
    );

    final partial = UpstreamCapabilities.fromJson(const {
      'vision': 'supported',
      'reasoning': {'levels_known': true},
    });
    expect(partial.vision, 'supported');
    expect(partial.reasoning.support, 'unknown');
    expect(partial.reasoning.levelsKnown, isTrue);
    expect(partial.reasoning.levels, isEmpty);
    expect(partial.toJson(), {
      'vision': 'supported',
      'reasoning': {
        ...defaultReasoningJson,
        'levels_known': true,
        'levels': <String>[],
      },
    });

    final invalidTri = ReasoningCapabilities.fromJson(const {
      'support': 'yes',
      'supports_off': 1,
      'supports_budget': null,
      'levels_known': false,
      'levels': ['low'],
    });
    expect(invalidTri.support, 'unknown');
    expect(invalidTri.supportsOff, 'unknown');
    expect(invalidTri.supportsBudget, 'unknown');
    expect(invalidTri.levels, isNull);
    expect(invalidTri.toJson(), defaultReasoningJson);
    expect(
      ReasoningCapabilities.fromJson(const {
        'levels_known': false,
        'levels': ['low'],
      }).toJson(),
      defaultReasoningJson,
    );

    const full = UpstreamCapabilities(
      vision: 'supported',
      reasoning: ReasoningCapabilities(
        support: 'supported',
        levelsKnown: true,
        levels: ['low', 'high'],
        supportsOff: 'unsupported',
        supportsBudget: 'supported',
      ),
    );
    final parsed = UpstreamCapabilities.fromJson(full.toJson());
    expect(parsed, full);
    expect(parsed.hashCode, full.hashCode);
    final serializedLevels =
        (parsed.toJson()['reasoning'] as Map<String, dynamic>)['levels']
            as List<dynamic>;
    expect(
      () => serializedLevels.add('medium'),
      throwsA(isA<UnsupportedError>()),
    );

    final offCopy = full.copyWith(
      vision: 'unsupported',
      reasoning: full.reasoning.copyWith(levelsKnown: false, support: 'bad'),
    );
    expect(offCopy.vision, 'unsupported');
    expect(offCopy.reasoning.support, 'unknown');
    expect(offCopy.reasoning.levels, isNull);
    expect(
      (offCopy.toJson()['reasoning'] as Map<String, dynamic>)['levels'],
      isNull,
    );
    expect(full.reasoning.levels, ['low', 'high']);

    final upstream = Upstream.fromJson({
      'id': 'u1',
      'capabilities': full.toJson(),
    });
    expect(upstream.capabilities, full);
    final copiedUpstream = upstream.copyWith(capabilities: offCopy);
    expect(copiedUpstream.capabilities, offCopy);

    final draft = UpstreamDraft.fromUpstream(upstream);
    expect(draft.capabilities, full);
    final write = draft.copyWith(apiKey: 'secret').toWriteJson();
    expect(write['capabilities'], full.toJson());
    final draftCopy = draft.copyWith(
      apiKey: 'secret',
      capabilities: const UpstreamCapabilities(),
    );
    expect(draftCopy.toWriteJson()['capabilities'], defaultCapabilitiesJson);
    expect(
      UpstreamDraft(
        name: 'new',
        protocol: 'chat_completions',
        baseUrl: 'https://example.com',
        nativeModel: 'gpt',
        apiKey: 'secret',
      ).toWriteJson()['capabilities'],
      defaultCapabilitiesJson,
    );
  });

  test('ChatAttachment 与消息附件容错解析、往返及 meta 保留', () {
    const attachment = ChatAttachment(mime: 'image/png', data: 'aGVsbG8=');
    expect(attachment.toJson(), {'mime': 'image/png', 'data': 'aGVsbG8='});
    expect(ChatAttachment.fromJson(attachment.toJson()), attachment);
    expect(attachment.copyWith(mime: 'image/webp').mime, 'image/webp');

    expect(
      ChatMessage.fromJson(const {'attachments': 'not-a-list'}).attachments,
      isEmpty,
    );
    expect(ChatMessage.fromJson(const {}).attachments, isEmpty);
    expect(
      ChatMessage.fromJson(const {
        'attachments': [
          null,
          'bad',
          {'mime': 'image/jpeg', 'data': 'QQ=='},
        ],
      }).attachments,
      const [ChatAttachment(mime: 'image/jpeg', data: 'QQ==')],
    );

    final message = ChatMessage(
      id: 7,
      sessionId: 's1',
      role: 'user',
      content: '',
      attachments: const [
        attachment,
        ChatAttachment(mime: 'image/webp', data: 'BBBB'),
      ],
      meta: const {'effective_effort': 'medium'},
      createdAt: DateTime.utc(2026, 12, 19, 10),
    );
    final json = message.toJson();
    expect(json['attachments'], [
      {'mime': 'image/png', 'data': 'aGVsbG8='},
      {'mime': 'image/webp', 'data': 'BBBB'},
    ]);
    expect(
      (json['meta'] as Map<String, dynamic>)['effective_effort'],
      'medium',
    );
    final roundTrip = ChatMessage.fromJson(json);
    expect(roundTrip.attachments, message.attachments);
    expect(roundTrip.toJson(), json);
    expect(
      ChatMessage.fromJson({...json, 'attachments': null}).attachments,
      isEmpty,
    );
  });

  test('Excluded.detail、新排除标签与 dry-run 新字段解析兼容旧响应', () {
    final excludedUpstream = ExcludedUpstream.fromJson(const {
      'upstream_id': 'u1',
      'name': 'A',
      'reason': 'vision_unsupported',
      'detail': 'vision required',
    });
    expect(excludedUpstream.detail, 'vision required');
    expect(excludedUpstream.toJson()['detail'], 'vision required');
    final legacyExcluded = ExcludedUpstream.fromJson(const {
      'upstream_id': 'u2',
      'reason': 'cooling',
    });
    expect(legacyExcluded.detail, isEmpty);
    expect(legacyExcluded.toJson().containsKey('detail'), isFalse);

    final excludedTrace = ExcludedTrace.fromJson(const {
      'upstream_id': 'u1',
      'reason': 'effort_unsupported',
      'detail': 'level xhigh unsupported',
    });
    expect(excludedTrace.detail, 'level xhigh unsupported');
    expect(excludedTrace.toJson()['detail'], 'level xhigh unsupported');
    expect(
      ExcludedTrace.fromJson(const {
        'reason': 'cooling',
      }).toJson().containsKey('detail'),
      isFalse,
    );

    expect(exclusionReasonLabel('vision_unsupported'), '不支持图像输入');
    expect(exclusionReasonLabel('effort_unsupported'), '不支持当前推理档');
    expect(exclusionReasonLabel('capability_unknown'), '模型能力未通过预检');

    final legacy = Selection.fromJson(const {});
    expect(legacy.requirementsSatisfied, isTrue);
    expect(legacy.requirements.hasImages, isFalse);
    expect(legacy.requirements.effortKind, 'none');
    expect(legacy.planPreview, isEmpty);
    expect(legacy.trace, isNull);

    final dryRun = Selection.fromJson({
      'policy_id': 'p1',
      'requirements': {
        'has_images': true,
        'image_count': 1,
        'effort_kind': 'level',
        'effort_name': 'low',
      },
      'requirements_satisfied': false,
      'plan_preview': [
        {
          'id': 'u1',
          'name': 'A',
          'plan_status': 'ok',
          'effective': 'low',
          'adjusted': false,
        },
        {
          'upstream_id': 'u2',
          'name': 'B',
          'plan_status': 'unsupported',
          'adjusted': true,
        },
      ],
      'excluded': [
        {
          'upstream_id': 'u2',
          'name': 'B',
          'reason': 'vision_unsupported',
          'detail': 'vision=unsupported',
        },
      ],
      'trace': {
        'terminal': {
          'reason': 'all_excluded',
          'status': 400,
          'error_code': 'capability_unsupported',
        },
      },
    });
    expect(dryRun.requirements.hasImages, isTrue);
    expect(dryRun.requirements.imageCount, 1);
    expect(dryRun.requirements.effortKind, 'level');
    expect(dryRun.requirements.effortName, 'low');
    expect(dryRun.requirementsSatisfied, isFalse);
    expect(dryRun.planPreview, hasLength(2));
    expect(dryRun.planPreview[0].id, 'u1');
    expect(dryRun.planPreview[0].upstreamId, 'u1');
    expect(dryRun.planPreview[0].planStatus, 'ok');
    expect(dryRun.planPreview[0].isOk, isTrue);
    expect(dryRun.planPreview[0].effective, 'low');
    expect(dryRun.planPreview[1].id, 'u2');
    expect(dryRun.planPreview[1].planStatus, 'unsupported');
    expect(dryRun.planPreview[1].adjusted, isTrue);
    expect(dryRun.excluded.single.detail, 'vision=unsupported');
    expect(dryRun.trace, isNotNull);
    expect(dryRun.trace!.terminal.status, 400);
    expect(dryRun.trace!.terminal.errorCode, 'capability_unsupported');

    expect(
      Selection.fromJson(const {'plan_preview': 'bad', 'trace': 1}).planPreview,
      isEmpty,
    );
  });
}

Map<String, dynamic> _traceJson() => {
  'schema': 1,
  'truncated': false,
  'route': {
    'downstream': {'id': 'd1', 'name': 'claude'},
    'policy': {'id': 'p1', 'name': '主力组', 'mode': 'weighted_round_robin'},
    'retry': {
      'transport': true,
      'statuses': [401, 429],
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
            'name': 'A',
            'position': 0,
            'weight': 3,
            'inflight': 2,
            'explain': {'weight_share': .6, 'note': 'offset'},
          },
        ],
        'excluded': [
          {
            'upstream_id': 'u3',
            'name': 'C',
            'reason': 'cooling',
            'cooling_until': '2026-12-19T10:21:00.000Z',
          },
        ],
      },
      'chosen': 'u1',
      'outcome': {
        'started_at': '2026-12-19T10:00:00.000Z',
        'ttfb_ms': 420,
        'duration_ms': 9100,
        'status': 200,
        'error_kind': null,
        'committed': true,
        'cooled': false,
        'retry': {'decision': 'stop', 'reason': 'success'},
      },
    },
  ],
  'terminal': {'reason': 'completed', 'status': 200, 'error_code': null},
  'future_field': 'preserved',
};
