/// Relay 管理 API 的 JSON 模型。Upstream 读模型 deliberately 不含 API Key。
library;

const protocols = <String>['openai_chat', 'openai_responses', 'anthropic'];

String protocolLabel(String protocol) => switch (protocol) {
  'openai_chat' => 'OpenAI Chat Completions',
  'openai_responses' => 'OpenAI Responses',
  'anthropic' => 'Anthropic Messages',
  _ => protocol,
};

String exclusionReasonLabel(String reason) => switch (reason) {
  'disabled' => '上游已禁用',
  'group_disabled' => '组已禁用',
  'binding_disabled' => '绑定已禁用',
  'protocol_mismatch' => '协议不匹配',
  'cooling' => '上游冷却中',
  'already_tried' => '本次已尝试',
  _ => reason,
};

DateTime? _time(Object? raw) {
  if (raw is! String || raw.isEmpty) return null;
  return DateTime.tryParse(raw)?.toLocal();
}

int _int(Object? raw) => raw is num ? raw.toInt() : 0;
String _str(Object? raw) => raw is String ? raw : '';
bool _bool(Object? raw) => raw == true;

Map<String, String> _headers(Object? raw) {
  if (raw is! Map) return const {};
  return {
    for (final entry in raw.entries)
      if (entry.key is String && entry.value is String)
        entry.key as String: entry.value as String,
  };
}

Map<String, dynamic> _object(Object? raw) {
  if (raw is! Map) return const {};
  return {
    for (final entry in raw.entries)
      if (entry.key is String) entry.key as String: entry.value,
  };
}

List<String> _strings(Object? raw) {
  if (raw is! List) return const [];
  return [
    for (final value in raw)
      if (value is String) value,
  ];
}

class Group {
  const Group({
    required this.id,
    required this.name,
    this.note = '',
    this.enabled = true,
    this.createdAt,
    this.updatedAt,
  });

  final String id;
  final String name;
  final String note;
  final bool enabled;
  final DateTime? createdAt;
  final DateTime? updatedAt;

  factory Group.fromJson(Map<String, dynamic> json) => Group(
    id: _str(json['id']),
    name: _str(json['name']),
    note: _str(json['note']),
    enabled: _bool(json['enabled']),
    createdAt: _time(json['created_at']),
    updatedAt: _time(json['updated_at']),
  );

  Map<String, dynamic> toWriteJson() => {
    'name': name,
    'note': note,
    'enabled': enabled,
  };

  Group copyWith({String? name, String? note, bool? enabled}) => Group(
    id: id,
    name: name ?? this.name,
    note: note ?? this.note,
    enabled: enabled ?? this.enabled,
    createdAt: createdAt,
    updatedAt: updatedAt,
  );
}

class Upstream {
  const Upstream({
    required this.id,
    required this.name,
    required this.protocol,
    required this.baseUrl,
    required this.apiKeyConfigured,
    required this.nativeModel,
    this.headers = const {},
    this.defaults = const {},
    this.overrides = const {},
    this.strip = const [],
    this.enabled = true,
    this.createdAt,
    this.updatedAt,
  });

  final String id;
  final String name;
  final String protocol;
  final String baseUrl;
  final bool apiKeyConfigured;
  final String nativeModel;
  final Map<String, String> headers;
  final Map<String, dynamic> defaults;
  final Map<String, dynamic> overrides;
  final List<String> strip;
  final bool enabled;
  final DateTime? createdAt;
  final DateTime? updatedAt;

  factory Upstream.fromJson(Map<String, dynamic> json) => Upstream(
    id: _str(json['id']),
    name: _str(json['name']),
    protocol: _str(json['protocol']),
    baseUrl: _str(json['base_url']),
    apiKeyConfigured: _bool(json['api_key_configured']),
    nativeModel: _str(json['native_model']),
    headers: _headers(json['headers']),
    defaults: _object(json['defaults']),
    overrides: _object(json['overrides']),
    strip: _strings(json['strip']),
    enabled: _bool(json['enabled']),
    createdAt: _time(json['created_at']),
    updatedAt: _time(json['updated_at']),
  );
}

/// 独立上游写草稿。apiKeyTouched=false 且已有 id 时缺省 api_key，服务端保留
/// 原密钥；显式空串配合 touched=true 表示清除。绑定关系不在此草稿中。
class UpstreamDraft {
  UpstreamDraft({
    this.id = '',
    required this.name,
    required this.protocol,
    required this.baseUrl,
    required this.nativeModel,
    this.headers = const {},
    this.defaults = const {},
    this.overrides = const {},
    this.strip = const [],
    this.enabled = true,
    this.apiKey,
    this.apiKeyTouched = false,
  });

  final String id;
  final String name;
  final String protocol;
  final String baseUrl;
  final String nativeModel;
  final Map<String, String> headers;
  final Map<String, dynamic> defaults;
  final Map<String, dynamic> overrides;
  final List<String> strip;
  final bool enabled;
  final String? apiKey;
  final bool apiKeyTouched;

  factory UpstreamDraft.fromUpstream(Upstream upstream) => UpstreamDraft(
    id: upstream.id,
    name: upstream.name,
    protocol: upstream.protocol,
    baseUrl: upstream.baseUrl,
    nativeModel: upstream.nativeModel,
    headers: upstream.headers,
    defaults: upstream.defaults,
    overrides: upstream.overrides,
    strip: upstream.strip,
    enabled: upstream.enabled,
  );

  UpstreamDraft copyWith({
    String? name,
    String? protocol,
    String? baseUrl,
    String? nativeModel,
    Map<String, String>? headers,
    Map<String, dynamic>? defaults,
    Map<String, dynamic>? overrides,
    List<String>? strip,
    bool? enabled,
    String? apiKey,
    bool? apiKeyTouched,
  }) => UpstreamDraft(
    id: id,
    name: name ?? this.name,
    protocol: protocol ?? this.protocol,
    baseUrl: baseUrl ?? this.baseUrl,
    nativeModel: nativeModel ?? this.nativeModel,
    headers: headers ?? this.headers,
    defaults: defaults ?? this.defaults,
    overrides: overrides ?? this.overrides,
    strip: strip ?? this.strip,
    enabled: enabled ?? this.enabled,
    apiKey: apiKey ?? this.apiKey,
    apiKeyTouched: apiKeyTouched ?? this.apiKeyTouched,
  );

  Map<String, dynamic> toWriteJson() => {
    if (id.isNotEmpty) 'id': id,
    'name': name,
    'protocol': protocol,
    'base_url': baseUrl,
    if (apiKeyTouched || (id.isEmpty && apiKey != null))
      'api_key': apiKey ?? '',
    'native_model': nativeModel,
    'headers': headers,
    'defaults': defaults,
    'overrides': overrides,
    'strip': strip,
    'enabled': enabled,
  };
}

class GroupUpstreamBinding {
  const GroupUpstreamBinding({
    required this.upstreamId,
    required this.upstream,
    this.enabled = true,
    this.position = 0,
  });

  final String upstreamId;
  final Upstream upstream;
  final bool enabled;
  final int position;

  factory GroupUpstreamBinding.fromJson(Map<String, dynamic> json) =>
      GroupUpstreamBinding(
        upstreamId: _str(json['upstream_id']),
        upstream: Upstream.fromJson(
          json['upstream'] as Map<String, dynamic>? ?? const {},
        ),
        enabled: _bool(json['enabled']),
        position: _int(json['position']),
      );

  Map<String, dynamic> toWriteJson() => {
    'upstream_id': upstreamId,
    'enabled': enabled,
  };

  GroupUpstreamBinding copyWith({bool? enabled}) => GroupUpstreamBinding(
    upstreamId: upstreamId,
    upstream: upstream,
    enabled: enabled ?? this.enabled,
    position: position,
  );
}

class Downstream {
  const Downstream({
    required this.id,
    required this.name,
    this.note = '',
    this.enabled = true,
    this.createdAt,
    this.updatedAt,
  });

  final String id;
  final String name;
  final String note;
  final bool enabled;
  final DateTime? createdAt;
  final DateTime? updatedAt;

  factory Downstream.fromJson(Map<String, dynamic> json) => Downstream(
    id: _str(json['id']),
    name: _str(json['name']),
    note: _str(json['note']),
    enabled: _bool(json['enabled']),
    createdAt: _time(json['created_at']),
    updatedAt: _time(json['updated_at']),
  );

  Map<String, dynamic> toWriteJson() => {
    'name': name,
    'note': note,
    'enabled': enabled,
  };

  Downstream copyWith({String? name, String? note, bool? enabled}) =>
      Downstream(
        id: id,
        name: name ?? this.name,
        note: note ?? this.note,
        enabled: enabled ?? this.enabled,
        createdAt: createdAt,
        updatedAt: updatedAt,
      );
}

class DownstreamGroupBinding {
  const DownstreamGroupBinding({
    required this.groupId,
    required this.group,
    this.enabled = true,
    this.position = 0,
  });

  final String groupId;
  final Group group;
  final bool enabled;
  final int position;

  factory DownstreamGroupBinding.fromJson(Map<String, dynamic> json) =>
      DownstreamGroupBinding(
        groupId: _str(json['group_id']),
        group: Group.fromJson(
          json['group'] as Map<String, dynamic>? ?? const {},
        ),
        enabled: _bool(json['enabled']),
        position: _int(json['position']),
      );

  Map<String, dynamic> toWriteJson() => {
    'group_id': groupId,
    'enabled': enabled,
  };

  DownstreamGroupBinding copyWith({bool? enabled}) => DownstreamGroupBinding(
    groupId: groupId,
    group: group,
    enabled: enabled ?? this.enabled,
    position: position,
  );
}

class Candidate {
  const Candidate({
    required this.id,
    required this.name,
    required this.protocol,
    required this.nativeModel,
    required this.position,
    this.groupId = '',
    this.groupName = '',
    this.groupPosition = 0,
    this.upstreamPosition = 0,
  });

  final String id;
  final String name;
  final String protocol;
  final String nativeModel;
  final int position;
  final String groupId;
  final String groupName;
  final int groupPosition;
  final int upstreamPosition;

  factory Candidate.fromJson(Map<String, dynamic> json) => Candidate(
    id: _str(json['id']),
    name: _str(json['name']),
    protocol: _str(json['protocol']),
    nativeModel: _str(json['native_model']),
    position: _int(json['position']),
    groupId: _str(json['group_id']),
    groupName: _str(json['group_name']),
    groupPosition: _int(json['group_position']),
    upstreamPosition: _int(json['upstream_position']),
  );
}

class ExcludedUpstream {
  const ExcludedUpstream({
    required this.upstreamId,
    required this.name,
    required this.reason,
    this.groupId = '',
    this.groupName = '',
  });

  final String upstreamId;
  final String name;
  final String reason;
  final String groupId;
  final String groupName;

  factory ExcludedUpstream.fromJson(Map<String, dynamic> json) =>
      ExcludedUpstream(
        upstreamId: _str(json['upstream_id']),
        name: _str(json['name']),
        reason: _str(json['reason']),
        groupId: _str(json['group_id']),
        groupName: _str(json['group_name']),
      );
}

class Selection {
  const Selection({this.candidates = const [], this.excluded = const []});

  final List<Candidate> candidates;
  final List<ExcludedUpstream> excluded;

  factory Selection.fromJson(Map<String, dynamic> json) => Selection(
    candidates: (json['candidates'] as List<dynamic>? ?? const [])
        .map((e) => Candidate.fromJson(e as Map<String, dynamic>))
        .toList(),
    excluded: (json['excluded'] as List<dynamic>? ?? const [])
        .map((e) => ExcludedUpstream.fromJson(e as Map<String, dynamic>))
        .toList(),
  );
}

class Usage {
  const Usage({
    this.inputTokens = 0,
    this.outputTokens = 0,
    this.cacheReadTokens = 0,
    this.requestCount = 0,
  });

  final int inputTokens;
  final int outputTokens;
  final int cacheReadTokens;
  final int requestCount;

  factory Usage.fromJson(Map<String, dynamic> json) => Usage(
    inputTokens: _int(json['input_tokens']),
    outputTokens: _int(json['output_tokens']),
    cacheReadTokens: _int(json['cache_read_tokens']),
    requestCount: _int(json['request_count']),
  );
}

/// 从已保存上游跳转运行态时使用的稳定主键种子。
class RuntimeSeed {
  const RuntimeSeed({required this.upstreamId});
  final String upstreamId;
}

class RuntimeState {
  const RuntimeState({
    required this.upstreamId,
    required this.upstreamName,
    required this.enabled,
    required this.hasRecord,
    required this.cooling,
    this.groupIds = const [],
    this.groupNames = const [],
    this.coolingUntil,
    this.consecutiveFailures = 0,
    this.usage = const Usage(),
    this.updatedAt,
  });

  final String upstreamId;
  final String upstreamName;
  final List<String> groupIds;
  final List<String> groupNames;
  final bool enabled;
  final bool hasRecord;
  final bool cooling;
  final DateTime? coolingUntil;
  final int consecutiveFailures;
  final Usage usage;
  final DateTime? updatedAt;

  factory RuntimeState.fromJson(Map<String, dynamic> json) => RuntimeState(
    upstreamId: _str(json['upstream_id']),
    upstreamName: _str(json['upstream_name']),
    groupIds: _strings(json['group_ids']),
    groupNames: _strings(json['group_names']),
    enabled: _bool(json['enabled']),
    hasRecord: _bool(json['has_record']),
    cooling: _bool(json['cooling']),
    coolingUntil: _time(json['cooling_until']),
    consecutiveFailures: _int(json['consecutive_failures']),
    usage: json['usage'] is Map<String, dynamic>
        ? Usage.fromJson(json['usage'] as Map<String, dynamic>)
        : const Usage(),
    updatedAt: _time(json['updated_at']),
  );
}
