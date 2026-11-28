/// Relay 管理面的唯一 HTTP 出口；不记录请求头、密钥或请求体。
library;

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
  });

  final String code;
  final int status;
  final String? field;
  final bool retryable;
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

  Uri _uri(String path) {
    final root = baseUrl.endsWith('/')
        ? baseUrl.substring(0, baseUrl.length - 1)
        : baseUrl;
    return Uri.parse('$root$path');
  }

  Future<Map<String, dynamic>> _send(
    String method,
    String path, {
    Map<String, dynamic>? body,
  }) async {
    final request = http.Request(method, _uri(path))..headers.addAll(_headers);
    if (body != null) request.body = jsonEncode(body);

    http.Response response;
    try {
      final streamed = await _http.send(request).timeout(_timeout);
      response = await http.Response.fromStream(streamed);
    } catch (_) {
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

  Future<void> deleteUpstream(String id) =>
      _send('DELETE', '/admin/upstreams/${_segment(id)}');

  Future<List<Group>> listGroups() async {
    final body = await _send('GET', '/admin/groups');
    return (body['groups'] as List<dynamic>? ?? const [])
        .map((e) => Group.fromJson(e as Map<String, dynamic>))
        .toList();
  }

  Future<Group> createGroup(Group group) async {
    final body = await _send(
      'POST',
      '/admin/groups',
      body: group.toWriteJson(),
    );
    return Group.fromJson(body);
  }

  Future<Group> getGroup(String id) async {
    final body = await _send('GET', '/admin/groups/${_segment(id)}');
    return Group.fromJson(body);
  }

  Future<Group> updateGroup(Group group) async {
    final body = await _send(
      'PUT',
      '/admin/groups/${_segment(group.id)}',
      body: group.toWriteJson(),
    );
    return Group.fromJson(body);
  }

  Future<void> deleteGroup(String id) =>
      _send('DELETE', '/admin/groups/${_segment(id)}');

  Future<List<GroupUpstreamBinding>> listGroupUpstreams(String groupId) async {
    final body = await _send(
      'GET',
      '/admin/groups/${_segment(groupId)}/upstreams',
    );
    return (body['bindings'] as List<dynamic>? ?? const [])
        .map((e) => GroupUpstreamBinding.fromJson(e as Map<String, dynamic>))
        .toList();
  }

  Future<List<GroupUpstreamBinding>> replaceGroupUpstreams(
    String groupId,
    List<GroupUpstreamBinding> bindings,
  ) async {
    final body = await _send(
      'PUT',
      '/admin/groups/${_segment(groupId)}/upstreams',
      body: {
        'bindings': [for (final binding in bindings) binding.toWriteJson()],
      },
    );
    return (body['bindings'] as List<dynamic>? ?? const [])
        .map((e) => GroupUpstreamBinding.fromJson(e as Map<String, dynamic>))
        .toList();
  }

  Future<List<Downstream>> listDownstreams() async {
    final body = await _send('GET', '/admin/downstreams');
    return (body['downstreams'] as List<dynamic>? ?? const [])
        .map((e) => Downstream.fromJson(e as Map<String, dynamic>))
        .toList();
  }

  Future<Downstream> createDownstream(Downstream downstream) async {
    final body = await _send(
      'POST',
      '/admin/downstreams',
      body: downstream.toWriteJson(),
    );
    return Downstream.fromJson(body);
  }

  Future<Downstream> getDownstream(String id) async {
    final body = await _send('GET', '/admin/downstreams/${_segment(id)}');
    return Downstream.fromJson(body);
  }

  Future<Downstream> updateDownstream(Downstream downstream) async {
    final body = await _send(
      'PUT',
      '/admin/downstreams/${_segment(downstream.id)}',
      body: downstream.toWriteJson(),
    );
    return Downstream.fromJson(body);
  }

  Future<void> deleteDownstream(String id) =>
      _send('DELETE', '/admin/downstreams/${_segment(id)}');

  Future<List<DownstreamGroupBinding>> listDownstreamGroups(
    String downstreamId,
  ) async {
    final body = await _send(
      'GET',
      '/admin/downstreams/${_segment(downstreamId)}/groups',
    );
    return (body['bindings'] as List<dynamic>? ?? const [])
        .map((e) => DownstreamGroupBinding.fromJson(e as Map<String, dynamic>))
        .toList();
  }

  Future<List<DownstreamGroupBinding>> replaceDownstreamGroups(
    String downstreamId,
    List<DownstreamGroupBinding> bindings,
  ) async {
    final body = await _send(
      'PUT',
      '/admin/downstreams/${_segment(downstreamId)}/groups',
      body: {
        'bindings': [for (final binding in bindings) binding.toWriteJson()],
      },
    );
    return (body['bindings'] as List<dynamic>? ?? const [])
        .map((e) => DownstreamGroupBinding.fromJson(e as Map<String, dynamic>))
        .toList();
  }

  Future<Selection> dryRun(
    String downstreamId,
    String protocol, {
    List<String> triedIds = const [],
  }) async {
    final body = await _send(
      'POST',
      '/admin/downstreams/${_segment(downstreamId)}/dry-run',
      body: {
        'protocol': protocol,
        if (triedIds.isNotEmpty) 'tried_ids': triedIds,
      },
    );
    return Selection.fromJson(body);
  }

  Future<List<RuntimeState>> listRuntime() async {
    final body = await _send('GET', '/admin/runtime');
    return (body['runtime'] as List<dynamic>? ?? const [])
        .map((e) => RuntimeState.fromJson(e as Map<String, dynamic>))
        .toList();
  }

  Future<void> resetRuntime(String upstreamId) =>
      _send('DELETE', '/admin/runtime/${_segment(upstreamId)}');

  void close() => _http.close();
}
