/// Relay 管理 API 的 JSON 模型。Member 读模型 deliberately 不含 API Key。
library;

const protocols = <String>['openai_chat', 'openai_responses', 'anthropic'];

String protocolLabel(String protocol) => switch (protocol) {
  'openai_chat' => 'OpenAI Chat Completions',
  'openai_responses' => 'OpenAI Responses',
  'anthropic' => 'Anthropic Messages',
  _ => protocol,
};

String exclusionReasonLabel(String reason) => switch (reason) {
  'disabled' => '成员已禁用',
  'protocol_mismatch' => '协议不匹配',
  'cooling' => '成员冷却中',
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

class Member {
  const Member({
    required this.id,
    required this.groupId,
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
    this.position = 0,
    this.createdAt,
    this.updatedAt,
  });

  final String id;
  final String groupId;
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
  final int position;
  final DateTime? createdAt;
  final DateTime? updatedAt;

  factory Member.fromJson(Map<String, dynamic> json) => Member(
    id: _str(json['id']),
    groupId: _str(json['group_id']),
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
    position: _int(json['position']),
    createdAt: _time(json['created_at']),
    updatedAt: _time(json['updated_at']),
  );
}

int _draftSeed = 0;

/// 本地整组草稿。apiKeyTouched=false 且已有 id 时序列化会缺省 api_key，
/// 服务端据此保留密钥；显式空串配合 touched=true 表示清除。
class MemberDraft {
  MemberDraft({
    this.id = '',
    this.groupId = '',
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
    String? localKey,
  }) : localKey = localKey ?? (id.isNotEmpty ? id : 'draft-${_draftSeed++}');

  final String id;
  final String groupId;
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
  final String localKey;

  factory MemberDraft.fromMember(Member member) => MemberDraft(
    id: member.id,
    groupId: member.groupId,
    name: member.name,
    protocol: member.protocol,
    baseUrl: member.baseUrl,
    nativeModel: member.nativeModel,
    headers: member.headers,
    defaults: member.defaults,
    overrides: member.overrides,
    strip: member.strip,
    enabled: member.enabled,
    localKey: member.id,
  );

  factory MemberDraft.blank() => MemberDraft(
    name: '',
    protocol: protocols.first,
    baseUrl: '',
    nativeModel: '',
  );

  MemberDraft copyWith({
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
  }) => MemberDraft(
    id: id,
    groupId: groupId,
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
    localKey: localKey,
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

class Candidate {
  const Candidate({
    required this.id,
    required this.name,
    required this.protocol,
    required this.nativeModel,
    required this.position,
  });

  final String id;
  final String name;
  final String protocol;
  final String nativeModel;
  final int position;

  factory Candidate.fromJson(Map<String, dynamic> json) => Candidate(
    id: _str(json['id']),
    name: _str(json['name']),
    protocol: _str(json['protocol']),
    nativeModel: _str(json['native_model']),
    position: _int(json['position']),
  );
}

class ExcludedMember {
  const ExcludedMember({
    required this.memberId,
    required this.name,
    required this.reason,
  });

  final String memberId;
  final String name;
  final String reason;

  factory ExcludedMember.fromJson(Map<String, dynamic> json) => ExcludedMember(
    memberId: _str(json['member_id']),
    name: _str(json['name']),
    reason: _str(json['reason']),
  );
}

class Selection {
  const Selection({this.candidates = const [], this.excluded = const []});

  final List<Candidate> candidates;
  final List<ExcludedMember> excluded;

  factory Selection.fromJson(Map<String, dynamic> json) => Selection(
    candidates: (json['candidates'] as List<dynamic>? ?? const [])
        .map((e) => Candidate.fromJson(e as Map<String, dynamic>))
        .toList(),
    excluded: (json['excluded'] as List<dynamic>? ?? const [])
        .map((e) => ExcludedMember.fromJson(e as Map<String, dynamic>))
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

/// 从已保存 Member 跳转运行态时使用的稳定主键种子。
class RuntimeSeed {
  const RuntimeSeed({required this.groupId, required this.memberId});

  final String groupId;
  final String memberId;
}

class RuntimeState {
  const RuntimeState({
    required this.memberId,
    required this.memberName,
    required this.groupId,
    required this.groupName,
    required this.enabled,
    required this.hasRecord,
    required this.cooling,
    this.coolingUntil,
    this.consecutiveFailures = 0,
    this.usage = const Usage(),
    this.updatedAt,
  });

  final String memberId;
  final String memberName;
  final String groupId;
  final String groupName;
  final bool enabled;
  final bool hasRecord;
  final bool cooling;
  final DateTime? coolingUntil;
  final int consecutiveFailures;
  final Usage usage;
  final DateTime? updatedAt;

  factory RuntimeState.fromJson(Map<String, dynamic> json) => RuntimeState(
    memberId: _str(json['member_id']),
    memberName: _str(json['member_name']),
    groupId: _str(json['group_id']),
    groupName: _str(json['group_name']),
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
