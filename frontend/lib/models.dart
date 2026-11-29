/// Relay 管理 API 的 JSON 模型。Upstream 读模型 deliberately 不含 API Key。
library;

const protocols = <String>['openai_chat', 'openai_responses', 'anthropic'];
const logoVendors = <String>[
  'anthropic',
  'openai',
  'gemini',
  'kimi',
  'kiro',
  'deepseek',
  'opencode',
  'ark',
  'bailian',
];
const policyModes = <String>['failover', 'round_robin', 'custom'];
const selectionOrders = <String>['failover', 'round_robin'];
const retryConditions = <String>[
  'transport',
  'status_401',
  'status_403',
  'status_408',
  'status_429',
  'status_5xx',
];

String protocolLabel(String protocol) => switch (protocol) {
  'openai_chat' => 'OpenAI Chat Completions',
  'openai_responses' => 'OpenAI Responses',
  'anthropic' => 'Anthropic Messages',
  _ => protocol,
};

String exclusionReasonLabel(String reason) => switch (reason) {
  'disabled' => '上游已禁用',
  'policy_disabled' => '策略已禁用',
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

List<Map<String, dynamic>> _maps(Object? raw) {
  if (raw is! List) return const [];
  return [
    for (final value in raw)
      if (value is Map<String, dynamic>) value,
  ];
}

List<EffortEntry> _efforts(Object? raw) {
  if (raw is! List) return const [];
  return [
    for (final value in raw)
      if (value is Map) EffortEntry.fromJson(_object(value)),
  ];
}

Map<String, int> _intMap(Object? raw) {
  if (raw is! Map) return const {};
  return {
    for (final entry in raw.entries)
      if (entry.key is String && entry.value is num)
        entry.key as String: (entry.value as num).toInt(),
  };
}

/// 一行推理档映射：name=下游档位或预算阈值，value=上行档位、预算或 none。
class EffortEntry {
  const EffortEntry({required this.name, required this.value});

  final String name;
  final String value;

  factory EffortEntry.fromJson(Map<String, dynamic> json) =>
      EffortEntry(name: _str(json['name']), value: _str(json['value']));

  Map<String, dynamic> toJson() => {'name': name, 'value': value};

  EffortEntry copyWith({String? name, String? value}) => EffortEntry(
    name: name ?? this.name,
    value: value ?? this.value,
  );

  @override
  bool operator ==(Object other) =>
      other is EffortEntry && other.name == name && other.value == value;

  @override
  int get hashCode => Object.hash(name, value);
}

class CustomStrategy {
  const CustomStrategy({
    this.order = 'failover',
    this.maxAttempts = 3,
    this.retryOn = retryConditions,
  });

  final String order;
  final int maxAttempts;
  final List<String> retryOn;

  factory CustomStrategy.fromJson(Map<String, dynamic> json) => CustomStrategy(
    order: _str(json['order']),
    maxAttempts: _int(json['max_attempts']),
    retryOn: _strings(json['retry_on']),
  );

  Map<String, dynamic> toWriteJson() => {
    'order': order,
    'max_attempts': maxAttempts,
    'retry_on': retryOn,
  };

  CustomStrategy copyWith({
    String? order,
    int? maxAttempts,
    List<String>? retryOn,
  }) => CustomStrategy(
    order: order ?? this.order,
    maxAttempts: maxAttempts ?? this.maxAttempts,
    retryOn: retryOn ?? this.retryOn,
  );
}

class Policy {
  const Policy({
    required this.id,
    required this.name,
    this.note = '',
    this.enabled = true,
    this.mode = 'failover',
    this.custom,
    this.upstreams = const [],
    this.upstreamCount = 0,
    this.downstreamCount = 0,
    this.createdAt,
    this.updatedAt,
  });

  final String id;
  final String name;
  final String note;
  final bool enabled;
  final String mode;
  final CustomStrategy? custom;
  final List<PolicyUpstreamBinding> upstreams;
  final int upstreamCount;
  final int downstreamCount;
  final DateTime? createdAt;
  final DateTime? updatedAt;

  factory Policy.fromJson(Map<String, dynamic> json) => Policy(
    id: _str(json['id']),
    name: _str(json['name']),
    note: _str(json['note']),
    enabled: _bool(json['enabled']),
    mode: _str(json['mode']),
    custom: json['custom'] is Map<String, dynamic>
        ? CustomStrategy.fromJson(json['custom'] as Map<String, dynamic>)
        : null,
    upstreams: _maps(
      json['upstreams'],
    ).map(PolicyUpstreamBinding.fromJson).toList(),
    upstreamCount: _int(json['upstream_count']),
    downstreamCount: _int(json['downstream_count']),
    createdAt: _time(json['created_at']),
    updatedAt: _time(json['updated_at']),
  );

  Policy copyWith({String? name, String? note, bool? enabled}) => Policy(
    id: id,
    name: name ?? this.name,
    note: note ?? this.note,
    enabled: enabled ?? this.enabled,
    mode: mode,
    custom: custom,
    upstreams: upstreams,
    upstreamCount: upstreamCount,
    downstreamCount: downstreamCount,
    createdAt: createdAt,
    updatedAt: updatedAt,
  );
}

/// 策略聚合写草稿；数组顺序就是服务端持久化的成员顺序。
class PolicyDraft {
  const PolicyDraft({
    this.id = '',
    required this.name,
    this.note = '',
    this.enabled = true,
    this.mode = 'failover',
    this.custom,
    this.upstreams = const [],
  });

  final String id;
  final String name;
  final String note;
  final bool enabled;
  final String mode;
  final CustomStrategy? custom;
  final List<PolicyUpstreamBinding> upstreams;

  factory PolicyDraft.fromPolicy(Policy policy) => PolicyDraft(
    id: policy.id,
    name: policy.name,
    note: policy.note,
    enabled: policy.enabled,
    mode: policy.mode,
    custom: policy.custom,
    upstreams: policy.upstreams,
  );

  PolicyDraft copyWith({
    String? name,
    String? note,
    bool? enabled,
    String? mode,
    CustomStrategy? custom,
    bool clearCustom = false,
    List<PolicyUpstreamBinding>? upstreams,
  }) => PolicyDraft(
    id: id,
    name: name ?? this.name,
    note: note ?? this.note,
    enabled: enabled ?? this.enabled,
    mode: mode ?? this.mode,
    custom: clearCustom ? null : custom ?? this.custom,
    upstreams: upstreams ?? this.upstreams,
  );

  Map<String, dynamic> toWriteJson() => {
    'name': name,
    'note': note,
    'enabled': enabled,
    'mode': mode,
    if (mode == 'custom' && custom != null) 'custom': custom!.toWriteJson(),
    'upstreams': [for (final binding in upstreams) binding.toWriteJson()],
  };
}

/// 上游标识图片。data 始终是未经 Data URL 包装的 raw base64。
class Logo {
  const Logo({
    this.kind = 'default',
    this.vendor = '',
    this.data = '',
    this.mime = '',
  });

  final String kind;
  final String vendor;
  final String data;
  final String mime;

  factory Logo.fromJson(Map<String, dynamic> json) {
    final rawKind = _str(json['kind']);
    final kind = const {'default', 'builtin', 'custom'}.contains(rawKind)
        ? rawKind
        : 'default';
    return Logo(
      kind: kind,
      vendor: _str(json['vendor']),
      data: _str(json['data']),
      mime: _str(json['mime']),
    );
  }

  Map<String, dynamic> toWriteJson() => switch (kind) {
    'builtin' => {'kind': kind, if (vendor.isNotEmpty) 'vendor': vendor},
    'custom' => {
      'kind': kind,
      if (data.isNotEmpty) 'data': data,
      if (mime.isNotEmpty) 'mime': mime,
    },
    _ => const {'kind': 'default'},
  };

  Logo copyWith({String? kind, String? vendor, String? data, String? mime}) =>
      Logo(
        kind: kind ?? this.kind,
        vendor: vendor ?? this.vendor,
        data: data ?? this.data,
        mime: mime ?? this.mime,
      );

  @override
  bool operator ==(Object other) =>
      other is Logo &&
      other.kind == kind &&
      other.vendor == vendor &&
      other.data == data &&
      other.mime == mime;

  @override
  int get hashCode => Object.hash(kind, vendor, data, mime);
}

class Upstream {
  const Upstream({
    required this.id,
    required this.name,
    required this.protocol,
    required this.baseUrl,
    required this.apiKeyConfigured,
    required this.nativeModel,
    this.logo = const Logo(),
    this.headers = const {},
    this.defaults = const {},
    this.overrides = const {},
    this.efforts = const [],
    this.effortFormat = '',
    this.effortIn = '',
    this.effortOff = '',
    this.effortBudgets = const {},
    this.effortEnabled = false,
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
  final Logo logo;
  final Map<String, String> headers;
  final Map<String, dynamic> defaults;
  final Map<String, dynamic> overrides;
  final List<EffortEntry> efforts;
  final String effortFormat;
  final String effortIn;
  final String effortOff;
  final Map<String, int> effortBudgets;
  final bool effortEnabled;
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
    logo: json['logo'] is Map<String, dynamic>
        ? Logo.fromJson(json['logo'] as Map<String, dynamic>)
        : const Logo(),
    headers: _headers(json['headers']),
    defaults: _object(json['defaults']),
    overrides: _object(json['overrides']),
    efforts: _efforts(json['efforts']),
    effortFormat: _str(json['effort_format']),
    effortIn: _str(json['effort_in']),
    effortOff: _str(json['effort_off']),
    effortBudgets: _intMap(json['effort_budgets']),
    effortEnabled: _bool(json['effort_enabled']),
    strip: _strings(json['strip']),
    enabled: _bool(json['enabled']),
    createdAt: _time(json['created_at']),
    updatedAt: _time(json['updated_at']),
  );

  Upstream copyWith({
    String? name,
    String? protocol,
    String? baseUrl,
    bool? apiKeyConfigured,
    String? nativeModel,
    Logo? logo,
    Map<String, String>? headers,
    Map<String, dynamic>? defaults,
    Map<String, dynamic>? overrides,
    List<EffortEntry>? efforts,
    String? effortFormat,
    String? effortIn,
    String? effortOff,
    Map<String, int>? effortBudgets,
    bool? effortEnabled,
    List<String>? strip,
    bool? enabled,
  }) => Upstream(
    id: id,
    name: name ?? this.name,
    protocol: protocol ?? this.protocol,
    baseUrl: baseUrl ?? this.baseUrl,
    apiKeyConfigured: apiKeyConfigured ?? this.apiKeyConfigured,
    nativeModel: nativeModel ?? this.nativeModel,
    logo: logo ?? this.logo,
    headers: headers ?? this.headers,
    defaults: defaults ?? this.defaults,
    overrides: overrides ?? this.overrides,
    efforts: efforts ?? this.efforts,
    effortFormat: effortFormat ?? this.effortFormat,
    effortIn: effortIn ?? this.effortIn,
    effortOff: effortOff ?? this.effortOff,
    effortBudgets: effortBudgets ?? this.effortBudgets,
    effortEnabled: effortEnabled ?? this.effortEnabled,
    strip: strip ?? this.strip,
    enabled: enabled ?? this.enabled,
    createdAt: createdAt,
    updatedAt: updatedAt,
  );
}

/// 独立上游写草稿。每次写入都必须重新提供非空 API Key；fromUpstream 的
/// 空串仅表示表单尚未填写，序列化时会拒绝空白密钥。绑定关系不在此草稿中。
class UpstreamDraft {
  UpstreamDraft({
    this.id = '',
    required this.name,
    required this.protocol,
    required this.baseUrl,
    required this.nativeModel,
    required this.apiKey,
    this.logo = const Logo(),
    this.headers = const {},
    this.defaults = const {},
    this.overrides = const {},
    this.efforts = const [],
    this.effortFormat = 'openai_chat',
    this.effortIn = 'openai_chat',
    this.effortOff = '',
    this.effortBudgets = const {},
    this.effortEnabled = true,
    this.strip = const [],
    this.enabled = true,
  });

  final String id;
  final String name;
  final String protocol;
  final String baseUrl;
  final String nativeModel;
  final String apiKey;
  final Logo logo;
  final Map<String, String> headers;
  final Map<String, dynamic> defaults;
  final Map<String, dynamic> overrides;
  final List<EffortEntry> efforts;
  final String effortFormat;
  final String effortIn;
  final String effortOff;
  final Map<String, int> effortBudgets;
  final bool effortEnabled;
  final List<String> strip;
  final bool enabled;

  factory UpstreamDraft.fromUpstream(Upstream upstream) => UpstreamDraft(
    id: upstream.id,
    name: upstream.name,
    protocol: upstream.protocol,
    baseUrl: upstream.baseUrl,
    nativeModel: upstream.nativeModel,
    apiKey: '',
    logo: upstream.logo,
    headers: upstream.headers,
    defaults: upstream.defaults,
    overrides: upstream.overrides,
    efforts: upstream.efforts,
    effortFormat: upstream.effortFormat,
    effortIn: upstream.effortIn,
    effortOff: upstream.effortOff,
    effortBudgets: upstream.effortBudgets,
    effortEnabled: upstream.effortEnabled,
    strip: upstream.strip,
    enabled: upstream.enabled,
  );

  UpstreamDraft copyWith({
    String? name,
    String? protocol,
    String? baseUrl,
    String? nativeModel,
    String? apiKey,
    Logo? logo,
    Map<String, String>? headers,
    Map<String, dynamic>? defaults,
    Map<String, dynamic>? overrides,
    List<EffortEntry>? efforts,
    String? effortFormat,
    String? effortIn,
    String? effortOff,
    Map<String, int>? effortBudgets,
    bool? effortEnabled,
    List<String>? strip,
    bool? enabled,
  }) => UpstreamDraft(
    id: id,
    name: name ?? this.name,
    protocol: protocol ?? this.protocol,
    baseUrl: baseUrl ?? this.baseUrl,
    nativeModel: nativeModel ?? this.nativeModel,
    apiKey: apiKey ?? this.apiKey,
    logo: logo ?? this.logo,
    headers: headers ?? this.headers,
    defaults: defaults ?? this.defaults,
    overrides: overrides ?? this.overrides,
    efforts: efforts ?? this.efforts,
    effortFormat: effortFormat ?? this.effortFormat,
    effortIn: effortIn ?? this.effortIn,
    effortOff: effortOff ?? this.effortOff,
    effortBudgets: effortBudgets ?? this.effortBudgets,
    effortEnabled: effortEnabled ?? this.effortEnabled,
    strip: strip ?? this.strip,
    enabled: enabled ?? this.enabled,
  );

  Map<String, dynamic> toWriteJson() {
    final key = apiKey.trim();
    if (key.isEmpty) {
      throw ArgumentError.value(apiKey, 'apiKey', 'API Key 不能为空');
    }
    return {
      if (id.isNotEmpty) 'id': id,
      'name': name,
      'protocol': protocol,
      'base_url': baseUrl,
      'api_key': key,
      'native_model': nativeModel,
      'logo': logo.toWriteJson(),
      'headers': headers,
      'defaults': defaults,
      'overrides': overrides,
      'efforts': [for (final effort in efforts) effort.toJson()],
      'effort_format': effortFormat,
      'effort_in': effortIn,
      'effort_off': effortOff,
      'effort_budgets': effortBudgets,
      'effort_enabled': effortEnabled,
      'strip': strip,
      'enabled': enabled,
    };
  }
}

class PolicyUpstreamBinding {
  const PolicyUpstreamBinding({
    required this.upstreamId,
    required this.upstream,
    this.enabled = true,
    this.position = 0,
  });

  final String upstreamId;
  final Upstream upstream;
  final bool enabled;
  final int position;

  factory PolicyUpstreamBinding.fromJson(Map<String, dynamic> json) =>
      PolicyUpstreamBinding(
        upstreamId: _str(json['upstream_id']),
        upstream: Upstream.fromJson(
          json['upstream'] is Map<String, dynamic>
              ? json['upstream'] as Map<String, dynamic>
              : const {},
        ),
        enabled: _bool(json['enabled']),
        position: _int(json['position']),
      );

  Map<String, dynamic> toWriteJson() => {
    'upstream_id': upstreamId,
    'enabled': enabled,
  };

  PolicyUpstreamBinding copyWith({bool? enabled, Upstream? upstream}) =>
      PolicyUpstreamBinding(
        upstreamId: upstreamId,
        upstream: upstream ?? this.upstream,
        enabled: enabled ?? this.enabled,
        position: position,
      );
}

class Downstream {
  const Downstream({
    required this.id,
    required this.name,
    required this.policyId,
    this.policyName = '',
    this.policyMode = '',
    this.upstreamCount = 0,
    this.note = '',
    this.enabled = true,
    this.createdAt,
    this.updatedAt,
  });

  final String id;
  final String name;
  final String note;
  final bool enabled;
  final String policyId;
  final String policyName;
  final String policyMode;
  final int upstreamCount;
  final DateTime? createdAt;
  final DateTime? updatedAt;

  factory Downstream.fromJson(Map<String, dynamic> json) {
    final policy = json['policy'] is Map<String, dynamic>
        ? json['policy'] as Map<String, dynamic>
        : const <String, dynamic>{};
    return Downstream(
      id: _str(json['id']),
      name: _str(json['name']),
      note: _str(json['note']),
      enabled: _bool(json['enabled']),
      policyId: _str(json['policy_id']),
      policyName: _str(policy['name']),
      policyMode: _str(policy['mode']),
      upstreamCount: _int(policy['upstream_count']),
      createdAt: _time(json['created_at']),
      updatedAt: _time(json['updated_at']),
    );
  }

  Map<String, dynamic> toWriteJson() => {
    'name': name,
    'note': note,
    'enabled': enabled,
    'policy_id': policyId,
  };

  Downstream copyWith({
    String? name,
    String? note,
    bool? enabled,
    String? policyId,
  }) => Downstream(
    id: id,
    name: name ?? this.name,
    note: note ?? this.note,
    enabled: enabled ?? this.enabled,
    policyId: policyId ?? this.policyId,
    policyName: policyName,
    policyMode: policyMode,
    upstreamCount: upstreamCount,
    createdAt: createdAt,
    updatedAt: updatedAt,
  );
}

class DownstreamDraft {
  const DownstreamDraft({
    this.id = '',
    required this.name,
    required this.policyId,
    this.note = '',
    this.enabled = true,
  });

  final String id;
  final String name;
  final String note;
  final bool enabled;
  final String policyId;

  factory DownstreamDraft.fromDownstream(Downstream downstream) =>
      DownstreamDraft(
        id: downstream.id,
        name: downstream.name,
        note: downstream.note,
        enabled: downstream.enabled,
        policyId: downstream.policyId,
      );

  DownstreamDraft copyWith({
    String? name,
    String? note,
    bool? enabled,
    String? policyId,
  }) => DownstreamDraft(
    id: id,
    name: name ?? this.name,
    note: note ?? this.note,
    enabled: enabled ?? this.enabled,
    policyId: policyId ?? this.policyId,
  );

  Map<String, dynamic> toWriteJson() => {
    'name': name,
    'note': note,
    'enabled': enabled,
    'policy_id': policyId,
  };
}

class Candidate {
  const Candidate({
    required this.id,
    required this.name,
    required this.protocol,
    required this.nativeModel,
    required this.position,
    this.policyId = '',
    this.policyName = '',
    this.upstreamPosition = 0,
  });

  final String id;
  final String name;
  final String protocol;
  final String nativeModel;
  final int position;
  final String policyId;
  final String policyName;
  final int upstreamPosition;

  factory Candidate.fromJson(Map<String, dynamic> json) => Candidate(
    id: _str(json['id']),
    name: _str(json['name']),
    protocol: _str(json['protocol']),
    nativeModel: _str(json['native_model']),
    position: _int(json['position']),
    policyId: _str(json['policy_id']),
    policyName: _str(json['policy_name']),
    upstreamPosition: _int(json['upstream_position'] ?? json['position']),
  );
}

class ExcludedUpstream {
  const ExcludedUpstream({
    required this.upstreamId,
    required this.name,
    required this.reason,
    this.policyId = '',
    this.policyName = '',
  });

  final String upstreamId;
  final String name;
  final String reason;
  final String policyId;
  final String policyName;

  factory ExcludedUpstream.fromJson(Map<String, dynamic> json) =>
      ExcludedUpstream(
        upstreamId: _str(json['upstream_id']),
        name: _str(json['name']),
        reason: _str(json['reason']),
        policyId: _str(json['policy_id']),
        policyName: _str(json['policy_name']),
      );
}

class Selection {
  const Selection({
    this.policyId = '',
    this.policyName = '',
    this.mode = '',
    this.effectiveOrder = '',
    this.maxAttempts = 0,
    this.offset = 0,
    this.candidates = const [],
    this.excluded = const [],
  });

  final String policyId;
  final String policyName;
  final String mode;
  final String effectiveOrder;
  final int maxAttempts;
  final int offset;
  final List<Candidate> candidates;
  final List<ExcludedUpstream> excluded;

  factory Selection.fromJson(Map<String, dynamic> json) => Selection(
    policyId: _str(json['policy_id']),
    policyName: _str(json['policy_name']),
    mode: _str(json['mode']),
    effectiveOrder: _str(json['effective_order']),
    maxAttempts: _int(json['max_attempts']),
    offset: _int(json['offset']),
    candidates: _maps(json['candidates']).map(Candidate.fromJson).toList(),
    excluded: _maps(json['excluded']).map(ExcludedUpstream.fromJson).toList(),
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
    this.policyIds = const [],
    this.policyNames = const [],
    this.coolingUntil,
    this.consecutiveFailures = 0,
    this.usage = const Usage(),
    this.updatedAt,
  });

  final String upstreamId;
  final String upstreamName;
  final List<String> policyIds;
  final List<String> policyNames;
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
    policyIds: _strings(json['policy_ids']),
    policyNames: _strings(json['policy_names']),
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
