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
const selectionOrders = <String>[
  'failover',
  'round_robin',
  'random',
  'weighted_random',
  'weighted_round_robin',
  'least_inflight',
  'adaptive',
  'quota_aware',
  'cost_first',
  'session_affinity',
  'rule_based',
  'sticky_failover',
];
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

String policyModeLabel(String mode) => switch (mode) {
  'failover' => '故障转移',
  'round_robin' => '轮询',
  'random' => '随机',
  'weighted_random' => '加权随机',
  'weighted_round_robin' => '加权轮询',
  'least_inflight' => '最少在途',
  'adaptive' => '自适应',
  'quota_aware' => '配额感知',
  'cost_first' => '成本优先',
  'session_affinity' => '会话亲和',
  'rule_based' => '规则路由',
  'sticky_failover' => '粘性故障转移',
  _ => mode.isEmpty ? '未知模式' : mode,
};

/// 调度模式的真实候选排序原理，用于菜单悬停小窗。
String policyModeDescription(String mode) => switch (mode) {
  'failover' => '严格按成员顺序尝试；只有命中允许切换的错误，才继续尝试下一个上游。',
  'round_robin' => '每个新请求按成员顺序轮换起点；同一次请求的重试不会再次推进轮询游标。',
  'random' => '根据本次请求的随机种子重排全部候选，不考虑权重；相同种子可复现相同顺序。',
  'weighted_random' => '按成员权重进行无放回随机排序，权重越大越可能靠前，同一次请求不会重复选择。',
  'weighted_round_robin' => '按权重构造循环序列，高权重成员更常成为新请求起点；同一次请求内不重复选择。',
  'least_inflight' => '按当前进程内正在处理的请求数从少到多排序；数量相同时保持成员顺序。',
  'adaptive' => '冷启动优先采集样本，随后按首 token 时延和吞吐估算完成时间，并定期探索其他上游。',
  'quota_aware' => '按网关记录的分钟与每日请求数、Token 配额利用率从低到高排序，并排除已耗尽的上游。',
  'cost_first' => '按输入、预期输出和单次请求价格估算成本，低价优先；未配置可用价格的上游排在末尾。',
  'session_affinity' => '从配置的 Header 或 Body 提取会话键，通过一致性哈希固定首选；缺少会话键时使用后备模式。',
  'rule_based' => '从上到下使用第一条命中的规则，按请求条件筛选区域、合规、能力或标签；未命中时拒绝或使用全部候选。',
  'sticky_failover' => '首次按成员顺序尝试，成功后钉住该上游；失败时从其原位置向后环绕，恢复后不自动回切。',
  _ => '',
};

String exclusionReasonLabel(String reason) => switch (reason) {
  'disabled' => '上游已禁用',
  'policy_disabled' => '分组已禁用',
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
int _intOr(Object? raw, int fallback) => raw is num ? raw.toInt() : fallback;
int? _nullableInt(Object? raw) => raw is num ? raw.toInt() : null;
double? _nullableDouble(Object? raw) => raw is num ? raw.toDouble() : null;
String _str(Object? raw) => raw is String ? raw : '';
bool _bool(Object? raw) => raw == true;
bool? _nullableBool(Object? raw) => raw is bool ? raw : null;
int _weight(Object? raw) {
  final value = _intOr(raw, 1);
  return value >= 1 && value <= 10000 ? value : 1;
}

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

Map<String, dynamic>? _nullableObject(Object? raw) =>
    raw is Map ? _object(raw) : null;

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

  EffortEntry copyWith({String? name, String? value}) =>
      EffortEntry(name: name ?? this.name, value: value ?? this.value);

  @override
  bool operator ==(Object other) =>
      other is EffortEntry && other.name == name && other.value == value;

  @override
  int get hashCode => Object.hash(name, value);
}

class AdaptiveConfig {
  const AdaptiveConfig({
    this.minSamples = 3,
    this.exploreEvery = 16,
    this.defaultOutputTokens = 1024,
  });

  final int minSamples;
  final int exploreEvery;
  final int defaultOutputTokens;

  factory AdaptiveConfig.fromJson(Map<String, dynamic> json) => AdaptiveConfig(
    minSamples: _intOr(json['min_samples'], 3),
    exploreEvery: _intOr(json['explore_every'], 16),
    defaultOutputTokens: _intOr(json['default_output_tokens'], 1024),
  );

  Map<String, dynamic> toJson() => {
    'min_samples': minSamples,
    'explore_every': exploreEvery,
    'default_output_tokens': defaultOutputTokens,
  };
}

class AffinityConfig {
  const AffinityConfig({
    this.headers = const [],
    this.bodyPaths = const [],
    this.fallback = 'failover',
  });

  final List<String> headers;
  final List<String> bodyPaths;
  final String fallback;

  factory AffinityConfig.fromJson(Map<String, dynamic> json) => AffinityConfig(
    headers: _strings(json['headers']),
    bodyPaths: _strings(json['body_paths']),
    fallback: _str(json['fallback']).isEmpty
        ? 'failover'
        : _str(json['fallback']),
  );

  Map<String, dynamic> toJson() => {
    'headers': headers,
    'body_paths': bodyPaths,
    'fallback': fallback,
  };
}

class CostConfig {
  const CostConfig({
    this.currency = '',
    this.defaultOutputTokens = 0,
    this.defaultCacheReadTokens = 0,
  });

  final String currency;
  final int defaultOutputTokens;
  final int defaultCacheReadTokens;

  factory CostConfig.fromJson(Map<String, dynamic> json) => CostConfig(
    currency: _str(json['currency']),
    defaultOutputTokens: _int(json['default_output_tokens']),
    defaultCacheReadTokens: _int(json['default_cache_read_tokens']),
  );

  Map<String, dynamic> toJson() => {
    'currency': currency,
    'default_output_tokens': defaultOutputTokens,
    'default_cache_read_tokens': defaultCacheReadTokens,
  };
}

class RuleCondition {
  const RuleCondition({
    this.source = '',
    this.key = '',
    this.op = '',
    this.value,
    this.values = const [],
  });

  final String source;
  final String key;
  final String op;
  final dynamic value;
  final List<dynamic> values;

  factory RuleCondition.fromJson(Map<String, dynamic> json) => RuleCondition(
    source: _str(json['source']),
    key: _str(json['key']),
    op: _str(json['op']),
    value: json['value'],
    values: json['values'] is List
        ? List<dynamic>.from(json['values'] as List)
        : const [],
  );

  Map<String, dynamic> toJson() => {
    'source': source,
    'key': key,
    'op': op,
    'value': value,
    'values': values,
  };
}

class RuleWhere {
  const RuleWhere({
    this.regions = const [],
    this.compliance = const [],
    this.capabilities = const [],
    this.tags = const {},
  });

  final List<String> regions;
  final List<String> compliance;
  final List<String> capabilities;
  final Map<String, dynamic> tags;

  factory RuleWhere.fromJson(Map<String, dynamic> json) => RuleWhere(
    regions: _strings(json['regions']),
    compliance: _strings(json['compliance']),
    capabilities: _strings(json['capabilities']),
    tags: _object(json['tags']),
  );

  Map<String, dynamic> toJson() => {
    'regions': regions,
    'compliance': compliance,
    'capabilities': capabilities,
    'tags': tags,
  };
}

class RuleDefinition {
  const RuleDefinition({
    this.name = '',
    this.when = const [],
    this.where = const RuleWhere(),
  });

  final String name;
  final List<RuleCondition> when;
  final RuleWhere where;

  factory RuleDefinition.fromJson(Map<String, dynamic> json) => RuleDefinition(
    name: _str(json['name']),
    when: _maps(json['when']).map(RuleCondition.fromJson).toList(),
    where: RuleWhere.fromJson(_object(json['where'])),
  );

  Map<String, dynamic> toJson() => {
    'name': name,
    'when': [for (final condition in when) condition.toJson()],
    'where': where.toJson(),
  };
}

class RuleConfig {
  const RuleConfig({
    this.rules = const [],
    this.unmatched = '',
    this.fallbackOrder = '',
  });

  final List<RuleDefinition> rules;
  final String unmatched;
  final String fallbackOrder;

  factory RuleConfig.fromJson(Map<String, dynamic> json) => RuleConfig(
    rules: _maps(json['rules']).map(RuleDefinition.fromJson).toList(),
    unmatched: _str(json['unmatched']),
    fallbackOrder: _str(json['fallback_order']),
  );

  Map<String, dynamic> toJson() => {
    'rules': [for (final rule in rules) rule.toJson()],
    'unmatched': unmatched,
    'fallback_order': fallbackOrder,
  };
}

class StrategyConfig {
  const StrategyConfig({
    this.maxAttempts = 0,
    this.retryOn = retryConditions,
    this.adaptive,
    this.affinity,
    this.cost,
    this.rule,
  });

  final int maxAttempts;
  final List<String> retryOn;
  final AdaptiveConfig? adaptive;
  final AffinityConfig? affinity;
  final CostConfig? cost;
  final RuleConfig? rule;

  factory StrategyConfig.fromJson(Map<String, dynamic> json) => StrategyConfig(
    maxAttempts: _int(json['max_attempts']),
    retryOn: _strings(json['retry_on']),
    adaptive: _nullableObject(json['adaptive']) is Map<String, dynamic>
        ? AdaptiveConfig.fromJson(_nullableObject(json['adaptive'])!)
        : null,
    affinity: _nullableObject(json['affinity']) is Map<String, dynamic>
        ? AffinityConfig.fromJson(_nullableObject(json['affinity'])!)
        : null,
    cost: _nullableObject(json['cost']) is Map<String, dynamic>
        ? CostConfig.fromJson(_nullableObject(json['cost'])!)
        : null,
    rule: _nullableObject(json['rule']) is Map<String, dynamic>
        ? RuleConfig.fromJson(_nullableObject(json['rule'])!)
        : null,
  );

  Map<String, dynamic> toWriteJson(String mode) {
    final fallback = switch (mode) {
      'session_affinity' => affinity?.fallback ?? 'failover',
      'rule_based' =>
        rule?.unmatched == 'all' ? rule?.fallbackOrder ?? 'failover' : '',
      _ => '',
    };
    final nestedFallback =
        mode == 'rule_based' && fallback == 'session_affinity'
        ? affinity?.fallback ?? 'failover'
        : '';
    final needsAdaptive =
        mode == 'adaptive' ||
        fallback == 'adaptive' ||
        nestedFallback == 'adaptive';
    final needsAffinity =
        mode == 'session_affinity' ||
        (mode == 'rule_based' && fallback == 'session_affinity');
    final needsCost =
        mode == 'cost_first' ||
        fallback == 'cost_first' ||
        nestedFallback == 'cost_first';
    return {
      'max_attempts': maxAttempts,
      'retry_on': retryOn,
      if (needsAdaptive && adaptive != null) 'adaptive': adaptive!.toJson(),
      if (needsAffinity && affinity != null) 'affinity': affinity!.toJson(),
      if (needsCost && cost != null) 'cost': cost!.toJson(),
      if (mode == 'rule_based' && rule != null) 'rule': rule!.toJson(),
    };
  }
}

class Policy {
  const Policy({
    required this.id,
    required this.name,
    this.note = '',
    this.enabled = true,
    this.mode = 'failover',
    this.config,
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
  final StrategyConfig? config;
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
    config: json['config'] is Map<String, dynamic>
        ? StrategyConfig.fromJson(json['config'] as Map<String, dynamic>)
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
    config: config,
    upstreams: upstreams,
    upstreamCount: upstreamCount,
    downstreamCount: downstreamCount,
    createdAt: createdAt,
    updatedAt: updatedAt,
  );
}

/// 分组聚合写草稿；数组顺序就是服务端持久化的成员顺序。
class PolicyDraft {
  const PolicyDraft({
    this.id = '',
    required this.name,
    this.note = '',
    this.enabled = true,
    this.mode = 'failover',
    this.config,
    this.upstreams = const [],
  });

  final String id;
  final String name;
  final String note;
  final bool enabled;
  final String mode;
  final StrategyConfig? config;
  final List<PolicyUpstreamBinding> upstreams;

  factory PolicyDraft.fromPolicy(Policy policy) => PolicyDraft(
    id: policy.id,
    name: policy.name,
    note: policy.note,
    enabled: policy.enabled,
    mode: policy.mode,
    config: policy.config,
    upstreams: policy.upstreams,
  );

  PolicyDraft copyWith({
    String? name,
    String? note,
    bool? enabled,
    String? mode,
    StrategyConfig? config,
    List<PolicyUpstreamBinding>? upstreams,
  }) => PolicyDraft(
    id: id,
    name: name ?? this.name,
    note: note ?? this.note,
    enabled: enabled ?? this.enabled,
    mode: mode ?? this.mode,
    config: config ?? this.config,
    upstreams: upstreams ?? this.upstreams,
  );

  Map<String, dynamic> toWriteJson() => {
    'name': name,
    'note': note,
    'enabled': enabled,
    'mode': mode,
    'config': (config ?? const StrategyConfig()).toWriteJson(mode),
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

class RoutingPricing {
  const RoutingPricing({
    this.currency = '',
    this.inputMicrosPerMillion = 0,
    this.outputMicrosPerMillion = 0,
    this.cacheReadMicrosPerMillion = 0,
    this.requestMicros = 0,
  });

  final String currency;
  final int inputMicrosPerMillion;
  final int outputMicrosPerMillion;
  final int cacheReadMicrosPerMillion;
  final int requestMicros;

  bool get isEmpty =>
      currency.isEmpty &&
      inputMicrosPerMillion == 0 &&
      outputMicrosPerMillion == 0 &&
      cacheReadMicrosPerMillion == 0 &&
      requestMicros == 0;

  factory RoutingPricing.fromJson(Map<String, dynamic> json) => RoutingPricing(
    currency: _str(json['currency']),
    inputMicrosPerMillion: _int(json['input_micros_per_million']),
    outputMicrosPerMillion: _int(json['output_micros_per_million']),
    cacheReadMicrosPerMillion: _int(json['cache_read_micros_per_million']),
    requestMicros: _int(json['request_micros']),
  );

  Map<String, dynamic> toJson() => {
    'currency': currency,
    'input_micros_per_million': inputMicrosPerMillion,
    'output_micros_per_million': outputMicrosPerMillion,
    'cache_read_micros_per_million': cacheReadMicrosPerMillion,
    'request_micros': requestMicros,
  };
}

class RoutingQuota {
  const RoutingQuota({
    this.requestsPerMinute = 0,
    this.tokensPerMinute = 0,
    this.requestsPerDay = 0,
    this.tokensPerDay = 0,
  });

  final int requestsPerMinute;
  final int tokensPerMinute;
  final int requestsPerDay;
  final int tokensPerDay;

  bool get isEmpty =>
      requestsPerMinute == 0 &&
      tokensPerMinute == 0 &&
      requestsPerDay == 0 &&
      tokensPerDay == 0;

  factory RoutingQuota.fromJson(Map<String, dynamic> json) => RoutingQuota(
    requestsPerMinute: _int(json['requests_per_minute']),
    tokensPerMinute: _int(json['tokens_per_minute']),
    requestsPerDay: _int(json['requests_per_day']),
    tokensPerDay: _int(json['tokens_per_day']),
  );

  Map<String, dynamic> toJson() => {
    'requests_per_minute': requestsPerMinute,
    'tokens_per_minute': tokensPerMinute,
    'requests_per_day': requestsPerDay,
    'tokens_per_day': tokensPerDay,
  };
}

class UpstreamRouting {
  const UpstreamRouting({
    this.pricing = const RoutingPricing(),
    this.quota = const RoutingQuota(),
    this.region = '',
    this.compliance = const [],
    this.capabilities = const [],
    this.tags = const {},
  });

  final RoutingPricing pricing;
  final RoutingQuota quota;
  final String region;
  final List<String> compliance;
  final List<String> capabilities;
  final Map<String, dynamic> tags;

  bool get isEmpty =>
      pricing.isEmpty &&
      quota.isEmpty &&
      region.isEmpty &&
      compliance.isEmpty &&
      capabilities.isEmpty &&
      tags.isEmpty;

  factory UpstreamRouting.fromJson(Map<String, dynamic> json) =>
      UpstreamRouting(
        pricing: RoutingPricing.fromJson(_object(json['pricing'])),
        quota: RoutingQuota.fromJson(_object(json['quota'])),
        region: _str(json['region']),
        compliance: _strings(json['compliance']),
        capabilities: _strings(json['capabilities']),
        tags: _object(json['tags']),
      );

  Map<String, dynamic> toJson() => {
    'pricing': pricing.toJson(),
    'quota': quota.toJson(),
    'region': region,
    'compliance': compliance,
    'capabilities': capabilities,
    'tags': tags,
  };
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
    this.routing = const UpstreamRouting(),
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
  final UpstreamRouting routing;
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
    routing: UpstreamRouting.fromJson(_object(json['routing'])),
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
    UpstreamRouting? routing,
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
    routing: routing ?? this.routing,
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
    this.routing = const UpstreamRouting(),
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
  final UpstreamRouting routing;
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
    routing: upstream.routing,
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
    UpstreamRouting? routing,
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
    routing: routing ?? this.routing,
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
      'routing': routing.toJson(),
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
    this.weight = 1,
  });

  final String upstreamId;
  final Upstream upstream;
  final bool enabled;
  final int position;
  final int weight;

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
        weight: _weight(json['weight']),
      );

  Map<String, dynamic> toWriteJson() => {
    'upstream_id': upstreamId,
    'enabled': enabled,
    'weight': weight,
  };

  PolicyUpstreamBinding copyWith({
    bool? enabled,
    Upstream? upstream,
    int? weight,
  }) => PolicyUpstreamBinding(
    upstreamId: upstreamId,
    upstream: upstream ?? this.upstream,
    enabled: enabled ?? this.enabled,
    position: position,
    weight: weight ?? this.weight,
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
    this.weight = 1,
    this.inflight,
    this.score,
    this.reason = '',
    this.active = false,
  });

  final String id;
  final String name;
  final String protocol;
  final String nativeModel;
  final int position;
  final String policyId;
  final String policyName;
  final int upstreamPosition;
  final int weight;
  final int? inflight;
  final double? score;
  final String reason;
  final bool active;

  factory Candidate.fromJson(Map<String, dynamic> json) => Candidate(
    id: _str(json['id']),
    name: _str(json['name']),
    protocol: _str(json['protocol']),
    nativeModel: _str(json['native_model']),
    position: _int(json['position']),
    policyId: _str(json['policy_id']),
    policyName: _str(json['policy_name']),
    upstreamPosition: _int(json['upstream_position'] ?? json['position']),
    weight: _weight(json['weight']),
    inflight: _nullableInt(json['inflight']),
    score: _nullableDouble(json['score']),
    reason: _str(json['reason']),
    active: _bool(json['active']),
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
    this.seed,
    this.matchedRule,
    this.sessionKeyFound,
    this.activeUpstreamId = '',
    this.candidates = const [],
    this.excluded = const [],
  });

  final String policyId;
  final String policyName;
  final String mode;
  final String effectiveOrder;
  final int maxAttempts;
  final int offset;
  final int? seed;
  final String? matchedRule;
  final bool? sessionKeyFound;
  final String activeUpstreamId;
  final List<Candidate> candidates;
  final List<ExcludedUpstream> excluded;

  factory Selection.fromJson(Map<String, dynamic> json) => Selection(
    policyId: _str(json['policy_id']),
    policyName: _str(json['policy_name']),
    mode: _str(json['mode']),
    effectiveOrder: _str(json['effective_order']),
    maxAttempts: _int(json['max_attempts']),
    offset: _int(json['offset']),
    seed: _nullableInt(json['seed']),
    matchedRule: json['matched_rule'] is String
        ? json['matched_rule'] as String
        : null,
    sessionKeyFound: _nullableBool(json['session_key_found']),
    activeUpstreamId: _str(json['active_upstream_id']),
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
    this.inflight,
    this.ttftMs,
    this.throughputTps,
    this.windowUsage,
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
  final int? inflight;
  final double? ttftMs;
  final double? throughputTps;
  final Map<String, dynamic>? windowUsage;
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
    inflight: _nullableInt(json['inflight']),
    ttftMs: _nullableDouble(json['ttft_ms']),
    throughputTps: _nullableDouble(json['throughput_tps']),
    windowUsage: _nullableObject(json['window_usage']),
    updatedAt: _time(json['updated_at']),
  );
}
