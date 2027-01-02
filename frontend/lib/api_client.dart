/// Relay 管理面的唯一 HTTP 出口；不记录请求头、密钥或请求体。
library;

import 'dart:async';
import 'dart:convert';

import 'package:http/http.dart' as http;

import 'models.dart';

sealed class ApiException implements Exception {
  const ApiException(this.message);
  final String message;
  @override
  String toString() => message;
}

class UnreachableException extends ApiException {
  const UnreachableException(this.baseUrl, super.message);
  final String baseUrl;
}

class UnauthorizedException extends ApiException {
  const UnauthorizedException() : super('管理密钥无效');
}

class ValidationException extends ApiException {
  const ValidationException(
    this.code,
    super.message,
    this.status, {
    this.field,
    this.retryable = false,
    this.details,
  });

  final String code;
  final int status;
  final String? field;
  final bool retryable;
  final Map<String, dynamic>? details;
}

class ApiClient {
  ApiClient({
    required this.baseUrl,
    required this.adminKey,
    http.Client? httpClient,
  }) : _http = httpClient ?? http.Client();

  final String baseUrl;
  final String adminKey;
  final http.Client _http;

  static const _timeout = Duration(seconds: 15);

  Map<String, String> get _headers => {
    'Authorization': 'Bearer $adminKey',
    'Content-Type': 'application/json',
  };

  Uri _uri(String path, [Map<String, String>? query]) {
    final root = baseUrl.endsWith('/')
        ? baseUrl.substring(0, baseUrl.length - 1)
        : baseUrl;
    final uri = Uri.parse('$root$path');
    return query == null || query.isEmpty
        ? uri
        : uri.replace(queryParameters: query);
  }

  Future<Map<String, dynamic>> _send(
    String method,
    String path, {
    Map<String, dynamic>? body,
    Map<String, String>? query,
    Duration? timeout,
  }) async {
    // 放弃请求时必须连带中止底层连接：只给 Future 加 timeout 会让 socket 与
    // 在途响应流一直挂着，轮询场景下不断堆积。abortTrigger 由 http 客户端落实
    // （IOClient 中止请求、BrowserClient 触发 AbortController）。
    final abort = Completer<void>();
    final request = http.AbortableRequest(
      method,
      _uri(path, query),
      abortTrigger: abort.future,
    )..headers.addAll(_headers);
    if (body != null) request.body = jsonEncode(body);

    http.Response response;
    final effectiveTimeout = timeout ?? _timeout;
    try {
      // Cover response body streaming as well as response headers: a server that
      // sends headers then stalls body bytes must not hang callers forever.
      response = await () async {
        final streamed = await _http.send(request);
        return http.Response.fromStream(streamed);
      }().timeout(effectiveTimeout);
    } on TimeoutException {
      if (!abort.isCompleted) abort.complete();
      throw UnreachableException(
        baseUrl,
        '请求超过 ${effectiveTimeout.inSeconds} 秒未返回：服务端可能仍在处理，请勿立即重复提交',
      );
    } catch (_) {
      if (!abort.isCompleted) abort.complete();
      throw UnreachableException(baseUrl, '无法连接服务：$baseUrl');
    }

    if (response.statusCode == 401) throw const UnauthorizedException();
    if (response.statusCode == 204) return const {};
    if (response.statusCode >= 200 && response.statusCode < 300) {
      if (response.body.isEmpty) return const {};
      return jsonDecode(response.body) as Map<String, dynamic>;
    }
    throw _errorOf(response);
  }

  ValidationException _errorOf(http.Response response) {
    try {
      final decoded = jsonDecode(response.body) as Map<String, dynamic>;
      final error = decoded['error'] as Map<String, dynamic>;
      return ValidationException(
        error['code'] as String? ?? 'unknown',
        error['message'] as String? ?? '请求失败',
        response.statusCode,
        field: error['field'] as String?,
        retryable: error['retryable'] == true,
        details: error['details'] is Map
            ? Map<String, dynamic>.from(error['details'] as Map)
            : null,
      );
    } catch (_) {
      return ValidationException(
        'unknown',
        '请求失败（HTTP ${response.statusCode}）',
        response.statusCode,
        retryable: response.statusCode >= 500,
      );
    }
  }

  static String _segment(String value) => Uri.encodeComponent(value);

  Future<List<Upstream>> listUpstreams() async {
    final body = await _send('GET', '/admin/upstreams');
    return (body['upstreams'] as List<dynamic>? ?? const [])
        .map((e) => Upstream.fromJson(e as Map<String, dynamic>))
        .toList();
  }

  Future<Upstream> createUpstream(UpstreamDraft draft) async {
    final body = await _send(
      'POST',
      '/admin/upstreams',
      body: draft.toWriteJson(),
    );
    return Upstream.fromJson(body);
  }

  Future<Upstream> getUpstream(String id) async {
    final body = await _send('GET', '/admin/upstreams/${_segment(id)}');
    return Upstream.fromJson(body);
  }

  Future<Upstream> updateUpstream(UpstreamDraft draft) async {
    final body = await _send(
      'PUT',
      '/admin/upstreams/${_segment(draft.id)}',
      body: draft.toWriteJson(),
    );
    return Upstream.fromJson(body);
  }

  Future<Upstream> setUpstreamEnabled(String id, bool enabled) async {
    final body = await _send(
      'PATCH',
      '/admin/upstreams/${_segment(id)}/enabled',
      body: {'enabled': enabled},
    );
    return Upstream.fromJson(body);
  }

  Future<void> deleteUpstream(String id) =>
      _send('DELETE', '/admin/upstreams/${_segment(id)}');

  Future<UpstreamCompatibilityReport> checkUpstreamDraftCompatibility({
    required UpstreamDraft draft,
    int? timeoutMs,
    bool? probeCapabilities,
  }) async {
    final body = await _send(
      'POST',
      '/admin/upstreams/compatibility-check',
      body: {
        'draft': draft.toWriteJson(),
        'timeout_ms': ?timeoutMs,
        'probe_capabilities': ?probeCapabilities,
      },
      timeout: Duration(milliseconds: (timeoutMs ?? 15000) + 15000),
    );
    return UpstreamCompatibilityReport.fromJson(body);
  }

  Future<UpstreamCompatibilityReport> checkUpstreamCompatibility(
    String id, {
    int? timeoutMs,
    bool? probeCapabilities,
  }) async {
    final body = await _send(
      'POST',
      '/admin/upstreams/${_segment(id)}/compatibility-check',
      body: {
        'timeout_ms': ?timeoutMs,
        'probe_capabilities': ?probeCapabilities,
      },
      timeout: Duration(milliseconds: (timeoutMs ?? 15000) + 15000),
    );
    return UpstreamCompatibilityReport.fromJson(body);
  }

  Future<UpstreamConnectivityResult> testUpstreamConnectivity(String id) async {
    final body = await _send(
      'POST',
      '/admin/upstreams/${_segment(id)}/connectivity-check',
      timeout: const Duration(seconds: 20),
    );
    return UpstreamConnectivityResult.fromJson(body);
  }

  Future<List<Policy>> listPolicies() async {
    final body = await _send('GET', '/admin/policies');
    return (body['policies'] as List<dynamic>? ?? const [])
        .map((e) => Policy.fromJson(e as Map<String, dynamic>))
        .toList();
  }

  Future<Policy> createPolicy(PolicyDraft draft) async {
    final body = await _send(
      'POST',
      '/admin/policies',
      body: draft.toWriteJson(),
    );
    return Policy.fromJson(body);
  }

  Future<Policy> getPolicy(String id) async {
    final body = await _send('GET', '/admin/policies/${_segment(id)}');
    return Policy.fromJson(body);
  }

  Future<Policy> updatePolicy(PolicyDraft draft) async {
    final body = await _send(
      'PUT',
      '/admin/policies/${_segment(draft.id)}',
      body: draft.toWriteJson(),
    );
    return Policy.fromJson(body);
  }

  Future<void> deletePolicy(String id) =>
      _send('DELETE', '/admin/policies/${_segment(id)}');

  Future<List<Downstream>> listDownstreams() async {
    final body = await _send('GET', '/admin/downstreams');
    return (body['downstreams'] as List<dynamic>? ?? const [])
        .map((e) => Downstream.fromJson(e as Map<String, dynamic>))
        .toList();
  }

  Future<Downstream> createDownstream(DownstreamDraft draft) async {
    final body = await _send(
      'POST',
      '/admin/downstreams',
      body: draft.toWriteJson(),
    );
    return Downstream.fromJson(body);
  }

  Future<Downstream> getDownstream(String id) async {
    final body = await _send('GET', '/admin/downstreams/${_segment(id)}');
    return Downstream.fromJson(body);
  }

  Future<Downstream> updateDownstream(DownstreamDraft draft) async {
    final body = await _send(
      'PUT',
      '/admin/downstreams/${_segment(draft.id)}',
      body: draft.toWriteJson(),
    );
    return Downstream.fromJson(body);
  }

  Future<void> deleteDownstream(String id) =>
      _send('DELETE', '/admin/downstreams/${_segment(id)}');

  Future<Selection> dryRun(
    String downstreamId,
    String protocol, {
    List<String> triedIds = const [],
    Map<String, dynamic> headers = const {},
    Map<String, dynamic> body = const {},
    int? seed,
  }) async {
    final response = await _send(
      'POST',
      '/admin/downstreams/${_segment(downstreamId)}/dry-run',
      body: {
        'protocol': protocol,
        if (triedIds.isNotEmpty) 'tried_ids': triedIds,
        if (headers.isNotEmpty) 'headers': headers,
        if (body.isNotEmpty) 'body': body,
        'seed': ?seed,
      },
    );
    return Selection.fromJson(response);
  }

  Future<Selection> dryRunPolicyDraft(Map<String, dynamic> body) async {
    final response = await _send('POST', '/admin/policies/dry-run', body: body);
    return Selection.fromJson(response);
  }

  Future<PolicyDryRunCompare> dryRunPolicyCompare(
    Map<String, dynamic> body,
  ) async {
    final response = await _send(
      'POST',
      '/admin/policies/dry-run-compare',
      body: body,
    );
    return PolicyDryRunCompare.fromJson(response);
  }

  Future<PolicyReplayResult> dryRunPolicyReplay(
    Map<String, dynamic> body,
  ) async {
    final response = await _send(
      'POST',
      '/admin/policies/dry-run-replay',
      body: body,
    );
    return PolicyReplayResult.fromJson(response);
  }

  Future<List<PolicyRevision>> listPolicyRevisions(String policyId) async {
    final body = await _send(
      'GET',
      '/admin/policies/${_segment(policyId)}/revisions',
    );
    return _jsonObjects(
      body['revisions'],
    ).map(PolicyRevision.fromJson).toList();
  }

  Future<PolicyRevision> getPolicyRevision(
    String policyId,
    int revision,
  ) async {
    final body = await _send(
      'GET',
      '/admin/policies/${_segment(policyId)}/revisions/$revision',
    );
    return PolicyRevision.fromJson(body);
  }

  Future<Policy> rollbackPolicy(String policyId, int revision) async {
    final body = await _send(
      'POST',
      '/admin/policies/${_segment(policyId)}/revisions/$revision/rollback',
      body: const {},
    );
    return Policy.fromJson(body);
  }

  Future<List<PolicyComparisonRow>> usagePolicyComparison(
    LogFilter filter,
  ) async {
    final body = await _send(
      'GET',
      '/admin/usage/policy-comparison',
      query: filter.toQuery(),
    );
    return _jsonObjects(
      body['rows'],
    ).map(PolicyComparisonRow.fromJson).toList();
  }

  Future<List<RuntimeState>> listRuntime() async {
    final body = await _send('GET', '/admin/runtime');
    return (body['runtime'] as List<dynamic>? ?? const [])
        .map((e) => RuntimeState.fromJson(e as Map<String, dynamic>))
        .toList();
  }

  Future<void> resetRuntime(String upstreamId) =>
      _send('DELETE', '/admin/runtime/${_segment(upstreamId)}');

  Future<SettingsResponse> getSettings() async {
    final body = await _send('GET', '/admin/settings');
    return SettingsResponse.fromJson(body);
  }

  Future<AppSettings> updateSettings(AppSettings settings) async {
    final body = await _send(
      'PUT',
      '/admin/settings',
      body: settings.toWriteJson(),
    );
    final value = body['settings'];
    return AppSettings.fromJson(value is Map<String, dynamic> ? value : body);
  }

  Future<RequestLogPage> listRequestLogs(
    LogFilter filter, {
    String? cursor,
    int limit = 50,
  }) async {
    final body = await _send(
      'GET',
      '/admin/logs/requests',
      query: {
        ...filter.toQuery(),
        if (cursor?.isNotEmpty ?? false) 'cursor': cursor!,
        'limit': '$limit',
      },
    );
    return RequestLogPage.fromJson(body);
  }

  Future<RequestLogDetail> getRequestLog(String requestId) async {
    final body = await _send(
      'GET',
      '/admin/logs/requests/${_segment(requestId)}',
    );
    return RequestLogDetail.fromJson(body);
  }

  Future<void> clearRequestLogs() => _send('DELETE', '/admin/logs/requests');

  Future<ServiceLogBatch> listServiceLogs({
    int since = 0,
    int limit = 500,
    String? level,
    String? source,
  }) async {
    final body = await _send(
      'GET',
      '/admin/logs/service',
      query: {
        'since': '$since',
        'limit': '$limit',
        if (level?.isNotEmpty ?? false) 'level': level!,
        if (source?.isNotEmpty ?? false) 'source': source!,
      },
    );
    return ServiceLogBatch.fromJson(body);
  }

  Future<void> clearServiceLogs() => _send('DELETE', '/admin/logs/service');

  Future<UsageSummary> usageSummary(LogFilter filter) async {
    final body = await _send(
      'GET',
      '/admin/usage/summary',
      query: filter.toQuery(),
    );
    return UsageSummary.fromJson(body);
  }

  Future<UsageTrend> usageTrend(
    LogFilter filter, {
    String bucket = 'auto',
    String? tz,
  }) async {
    final body = await _send(
      'GET',
      '/admin/usage/trend',
      query: {
        ...filter.toQuery(),
        'bucket': bucket,
        if (tz?.isNotEmpty ?? false) 'tz': tz!,
      },
    );
    return UsageTrend.fromJson(body);
  }

  Future<UsageBreakdown> usageBreakdown(
    LogFilter filter, {
    String by = 'downstream',
  }) async {
    final body = await _send(
      'GET',
      '/admin/usage/breakdown',
      query: {...filter.toQuery(), 'by': by},
    );
    return UsageBreakdown.fromJson(body);
  }

  Future<List<ChatSession>> listChatSessions() async {
    final body = await _send('GET', '/admin/chat/sessions');
    return _jsonObjects(body['sessions']).map(ChatSession.fromJson).toList();
  }

  Future<ChatSession> createChatSession() async {
    final body = await _send('POST', '/admin/chat/sessions');
    final value = body['session'];
    return ChatSession.fromJson(value is Map<String, dynamic> ? value : body);
  }

  Future<void> renameChatSession(String sessionId, String title) => _send(
    'PATCH',
    '/admin/chat/sessions/${_segment(sessionId)}',
    body: {'title': title},
  );

  Future<void> deleteChatSession(String sessionId) =>
      _send('DELETE', '/admin/chat/sessions/${_segment(sessionId)}');

  Future<List<ChatMessage>> listChatMessages(String sessionId) async {
    final body = await _send(
      'GET',
      '/admin/chat/sessions/${_segment(sessionId)}/messages',
    );
    return _jsonObjects(body['messages']).map(ChatMessage.fromJson).toList();
  }

  Future<List<ChatMessage>> sendChatMessage(
    String sessionId,
    String content, {
    required String downstreamId,
    required String protocol,
    String effort = '',
    List<ChatAttachment> attachments = const [],
    Duration? timeout,
  }) async {
    final body = await _send(
      'POST',
      '/admin/chat/sessions/${_segment(sessionId)}/messages',
      // Backend response_header_timeout_seconds allows up to 600s; give chat turns
      // 630s so slow model generation never fails client-side at 15s and double-bills.
      timeout: timeout ?? const Duration(seconds: 630),
      body: {
        'content': content,
        'downstream_id': downstreamId,
        'protocol': protocol,
        if (effort.isNotEmpty) 'effort': effort,
        if (attachments.isNotEmpty)
          'attachments': [
            for (final attachment in attachments) attachment.toJson(),
          ],
      },
    );
    return _jsonObjects(body['messages']).map(ChatMessage.fromJson).toList();
  }

  Future<void> clearChatMessages(String sessionId) =>
      _send('DELETE', '/admin/chat/sessions/${_segment(sessionId)}/messages');

  void close() => _http.close();
}

List<Map<String, dynamic>> _jsonObjects(Object? value) {
  if (value is! List) return const [];
  return [
    for (final item in value)
      if (item is Map<String, dynamic>) item,
  ];
}
