/// Relay 管理 API 的 JSON 模型。Upstream 读模型 deliberately 不含 API Key。
library;

const protocols = <String>['chat_completions', 'responses', 'anthropic'];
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
  'status_402',
  'status_409',
  'status_404',
];

String protocolLabel(String protocol) => switch (protocol) {
  'chat_completions' => 'OpenAI Chat Completions',
  'responses' => 'OpenAI Responses',
  'anthropic' => 'Anthropic Messages',
  'gemini' => 'Gemini Generate Content',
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

String exclusionReasonLabel(
  String reason, {
  String? reasonLabel,
  String detail = '',
}) {
  if (reasonLabel != null && reasonLabel.isNotEmpty) return reasonLabel;
  final label = switch (reason) {
    'disabled' => '上游已停用',
    'policy_disabled' => '分组已停用',
    'binding_disabled' => '成员绑定已停用',
    'protocol_mismatch' => '协议不匹配（仅同协议转发）',
    'cooling' => '冷却隔离中（含探针占用）',
    'already_tried' => '本次请求已尝试',
    'quota_exhausted' => '配额已用尽',
    'rule_unmatched' => '未命中路由规则',
    'rule_empty_candidates' => '命中规则但无可用成员',
    'upstream_metadata_mismatch' => '成员标签/地域等元数据不匹配',
    'vision_unsupported' => '不支持图像输入',
    'effort_unsupported' => '不支持当前推理档',
    'capability_unknown' => '模型能力未通过预检',
    _ => '',
  };
  if (label.isNotEmpty) return label;
  return reason.isNotEmpty ? reason : '未知原因';
}

bool _isCountSource(String source) =>
    source == 'output_tokens' || source == 'message_count';

Object? _numConditionValue(Object? raw) {
  if (raw is num) return raw;
  if (raw is String) {
    final text = raw.trim();
    final intValue = int.tryParse(text);
    if (intValue != null) return intValue;
    final doubleValue = double.tryParse(text);
    if (doubleValue != null) return doubleValue;
  }
  return raw;
}

const triUnknown = 'unknown';
const triSupported = 'supported';
const triUnsupported = 'unsupported';
const triStates = <String>[triUnknown, triSupported, triUnsupported];

String capabilityTriLabel(String value) => switch (value) {
  triSupported => '支持',
  triUnsupported => '不支持',
  _ => '未知',
};

String _tri(Object? raw) {
  final value = _str(raw);
  return triStates.contains(value) ? value : triUnknown;
}

bool _sameStrings(List<String>? left, List<String>? right) {
  if (identical(left, right)) return true;
  if (left == null || right == null || left.length != right.length) {
    return false;
  }
  for (var index = 0; index < left.length; index++) {
    if (left[index] != right[index]) return false;
  }
  return true;
}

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
    this.halfLifeSeconds = 300,
    this.performanceMargin = 0,
  });

  final int minSamples;
  final int exploreEvery;
  final int defaultOutputTokens;
  final int halfLifeSeconds;
  final int performanceMargin;

  factory AdaptiveConfig.fromJson(Map<String, dynamic> json) => AdaptiveConfig(
    minSamples: _intOr(json['min_samples'], 3),
    exploreEvery: _intOr(json['explore_every'], 16),
    defaultOutputTokens: _intOr(json['default_output_tokens'], 1024),
    halfLifeSeconds: _intOr(json['half_life_seconds'], 300),
    performanceMargin: _intOr(json['performance_margin'], 0),
  );

  Map<String, dynamic> toJson() => {
    'min_samples': minSamples,
    'explore_every': exploreEvery,
    'default_output_tokens': defaultOutputTokens,
    'half_life_seconds': halfLifeSeconds,
    if (performanceMargin != 0) 'performance_margin': performanceMargin,
  };

  AdaptiveConfig copyWith({
    int? minSamples,
    int? exploreEvery,
    int? defaultOutputTokens,
    int? halfLifeSeconds,
    int? performanceMargin,
  }) => AdaptiveConfig(
    minSamples: minSamples ?? this.minSamples,
    exploreEvery: exploreEvery ?? this.exploreEvery,
    defaultOutputTokens: defaultOutputTokens ?? this.defaultOutputTokens,
    halfLifeSeconds: halfLifeSeconds ?? this.halfLifeSeconds,
    performanceMargin: performanceMargin ?? this.performanceMargin,
  );
}

class AffinityConfig {
  const AffinityConfig({
    this.headers = const [],
    this.bodyPaths = const [],
    this.fallback = 'failover',
    this.autoPrefixHash = false,
    this.minPrefixChars = 4000,
    this.maxPrefixChars = 32768,
    this.scopeByDownstream = true,
    this.idleTtlSeconds = 3600,
    this.pinEnabled,
  });

  final List<String> headers;
  final List<String> bodyPaths;
  final String fallback;
  final bool autoPrefixHash;
  final int minPrefixChars;
  final int maxPrefixChars;
  final bool scopeByDownstream;
  final int idleTtlSeconds;
  final bool? pinEnabled;

  factory AffinityConfig.fromJson(Map<String, dynamic> json) {
    final minChars = _int(json['min_prefix_chars']);
    final maxChars = _int(json['max_prefix_chars']);
    final idleTtl = _int(json['idle_ttl_seconds']);
    return AffinityConfig(
      headers: _strings(json['headers']),
      bodyPaths: _strings(json['body_paths']),
      fallback: _str(json['fallback']).isEmpty
          ? 'failover'
          : _str(json['fallback']),
      autoPrefixHash: json['auto_prefix_hash'] == true,
      minPrefixChars: minChars == 0 ? 4000 : minChars,
      maxPrefixChars: maxChars == 0 ? 32768 : maxChars,
      scopeByDownstream: json['scope_by_downstream'] != false,
      idleTtlSeconds: idleTtl == 0 ? 3600 : idleTtl,
      pinEnabled: json['pin_enabled'] is bool
          ? json['pin_enabled'] as bool
          : null,
    );
  }

  Map<String, dynamic> toJson() => {
    'headers': headers,
    'body_paths': bodyPaths,
    'fallback': fallback,
    if (autoPrefixHash) 'auto_prefix_hash': true,
    if (minPrefixChars != 4000) 'min_prefix_chars': minPrefixChars,
    if (maxPrefixChars != 32768) 'max_prefix_chars': maxPrefixChars,
    if (!scopeByDownstream) 'scope_by_downstream': false,
    if (idleTtlSeconds != 3600) 'idle_ttl_seconds': idleTtlSeconds,
    if (pinEnabled != null) 'pin_enabled': pinEnabled,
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

  Map<String, dynamic> toJson() {
    if (op == 'in') {
      final rawItems = values.isNotEmpty
          ? values
          : value is String
          ? (value as String)
                .split(RegExp(r'[,，]'))
                .map((item) => item.trim())
                .where((item) => item.isNotEmpty)
                .toList()
          : value != null
          ? <dynamic>[value]
          : <dynamic>[];
      return {
        'source': source,
        'key': key,
        'op': op,
        'value': value,
        'values': source == 'hour' || _isCountSource(source)
            ? [for (final item in rawItems) _numConditionValue(item)]
            : [
                for (final item in rawItems)
                  if (source == 'weekday')
                    item.toString().trim().toLowerCase()
                  else
                    item.toString(),
              ],
      };
    }
    final isNumericSingle =
        op != 'exists' &&
        source != 'time' &&
        (source == 'hour' ||
            _isCountSource(source) ||
            op == 'gt' ||
            op == 'gte' ||
            op == 'lt' ||
            op == 'lte');
    return {
      'source': source,
      'key': key,
      'op': op,
      'value': isNumericSingle
          ? _numConditionValue(value)
          : source == 'weekday' && value is String
          ? value.trim().toLowerCase()
          : value,
      'values': values,
    };
  }

  RuleCondition copyWith({
    String? source,
    String? key,
    String? op,
    Object? value,
    List<dynamic>? values,
  }) => RuleCondition(
    source: source ?? this.source,
    key: key ?? this.key,
    op: op ?? this.op,
    value: value ?? this.value,
    values: values ?? this.values,
  );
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
    this.percent = 0,
  });

  final String name;
  final List<RuleCondition> when;
  final RuleWhere where;
  final int percent;

  factory RuleDefinition.fromJson(Map<String, dynamic> json) => RuleDefinition(
    name: _str(json['name']),
    when: _maps(json['when']).map(RuleCondition.fromJson).toList(),
    where: RuleWhere.fromJson(_object(json['where'])),
    percent: _int(json['percent']),
  );

  Map<String, dynamic> toJson() => {
    'name': name,
    'when': [for (final condition in when) condition.toJson()],
    'where': where.toJson(),
    'percent': percent,
  };

  RuleDefinition copyWith({
    String? name,
    List<RuleCondition>? when,
    RuleWhere? where,
    int? percent,
  }) => RuleDefinition(
    name: name ?? this.name,
    when: when ?? this.when,
    where: where ?? this.where,
    percent: percent ?? this.percent,
  );
}

class RuleConfig {
  const RuleConfig({
    this.rules = const [],
    this.unmatched = '',
    this.fallbackOrder = '',
    this.timezone = 'Local',
    this.continueOnEmpty = false,
  });

  final List<RuleDefinition> rules;
  final String unmatched;
  final String fallbackOrder;
  final String timezone;
  final bool continueOnEmpty;

  factory RuleConfig.fromJson(Map<String, dynamic> json) {
    final rawTimezone = _str(json['timezone']);
    return RuleConfig(
      rules: _maps(json['rules']).map(RuleDefinition.fromJson).toList(),
      unmatched: _str(json['unmatched']),
      fallbackOrder: _str(json['fallback_order']),
      timezone: rawTimezone.isEmpty ? 'Local' : rawTimezone,
      continueOnEmpty: json['continue_on_empty'] == true,
    );
  }

  Map<String, dynamic> toJson() => {
    'rules': [for (final rule in rules) rule.toJson()],
    'unmatched': unmatched,
    'fallback_order': fallbackOrder,
    'timezone': timezone.isEmpty ? 'Local' : timezone,
    'continue_on_empty': continueOnEmpty,
  };

  RuleConfig copyWith({
    List<RuleDefinition>? rules,
    String? unmatched,
    String? fallbackOrder,
    String? timezone,
    bool? continueOnEmpty,
  }) => RuleConfig(
    rules: rules ?? this.rules,
    unmatched: unmatched ?? this.unmatched,
    fallbackOrder: fallbackOrder ?? this.fallbackOrder,
    timezone: timezone ?? this.timezone,
    continueOnEmpty: continueOnEmpty ?? this.continueOnEmpty,
  );
}

class RetryBackoffConfig {
  const RetryBackoffConfig({
    this.initialMs = 0,
    this.maxMs = 5000,
    this.multiplier = 2,
    this.jitterRatio = 0,
  });

  final int initialMs;
  final int maxMs;
  final double multiplier;
  final double jitterRatio;

  factory RetryBackoffConfig.fromJson(Map<String, dynamic> json) =>
      RetryBackoffConfig(
        initialMs: _int(json['initial_ms']),
        maxMs: _intOr(json['max_ms'], 5000),
        multiplier: _nullableDouble(json['multiplier']) ?? 2,
        jitterRatio: _nullableDouble(json['jitter_ratio']) ?? 0,
      );

  Map<String, dynamic> toJson() => {
    'initial_ms': initialMs,
    'max_ms': maxMs,
    'multiplier': multiplier,
    'jitter_ratio': jitterRatio,
  };

  RetryBackoffConfig copyWith({
    int? initialMs,
    int? maxMs,
    double? multiplier,
    double? jitterRatio,
  }) => RetryBackoffConfig(
    initialMs: initialMs ?? this.initialMs,
    maxMs: maxMs ?? this.maxMs,
    multiplier: multiplier ?? this.multiplier,
    jitterRatio: jitterRatio ?? this.jitterRatio,
  );
}

class RetryPolicyConfig {
  const RetryPolicyConfig({
    this.perConditionMaxRetries = const {},
    this.backoff,
    this.respectRetryAfter,
    this.maxWaitMs = 5000,
    this.billingCooldownSeconds,
    this.rateLimitCooldownSeconds,
    this.allowSecondPass,
  });

  final Map<String, int> perConditionMaxRetries;
  final RetryBackoffConfig? backoff;
  final bool? respectRetryAfter;
  final int maxWaitMs;
  final int? billingCooldownSeconds;
  final int? rateLimitCooldownSeconds;
  final bool? allowSecondPass;

  factory RetryPolicyConfig.fromJson(Map<String, dynamic> json) =>
      RetryPolicyConfig(
        perConditionMaxRetries: _intMap(json['per_condition_max_retries']),
        backoff: json['backoff'] is Map
            ? RetryBackoffConfig.fromJson(_object(json['backoff']))
            : null,
        respectRetryAfter: _nullableBool(json['respect_retry_after']),
        maxWaitMs: _intOr(json['max_wait_ms'], 5000),
        billingCooldownSeconds: json['billing_cooldown_seconds'] is num
            ? (json['billing_cooldown_seconds'] as num).toInt()
            : null,
        rateLimitCooldownSeconds: json['rate_limit_cooldown_seconds'] is num
            ? (json['rate_limit_cooldown_seconds'] as num).toInt()
            : null,
        allowSecondPass: _nullableBool(json['allow_second_pass']),
      );

  Map<String, dynamic> toJson() => {
    if (perConditionMaxRetries.isNotEmpty)
      'per_condition_max_retries': perConditionMaxRetries,
    if (backoff != null) 'backoff': backoff!.toJson(),
    if (respectRetryAfter != null) 'respect_retry_after': respectRetryAfter,
    if (maxWaitMs != 0) 'max_wait_ms': maxWaitMs,
    if (billingCooldownSeconds != null)
      'billing_cooldown_seconds': billingCooldownSeconds,
    if (rateLimitCooldownSeconds != null)
      'rate_limit_cooldown_seconds': rateLimitCooldownSeconds,
    if (allowSecondPass != null) 'allow_second_pass': allowSecondPass,
  };

  RetryPolicyConfig copyWith({
    Map<String, int>? perConditionMaxRetries,
    RetryBackoffConfig? backoff,
    bool? respectRetryAfter,
    int? maxWaitMs,
    int? billingCooldownSeconds,
    int? rateLimitCooldownSeconds,
    bool? allowSecondPass,
  }) => RetryPolicyConfig(
    perConditionMaxRetries:
        perConditionMaxRetries ?? this.perConditionMaxRetries,
    backoff: backoff ?? this.backoff,
    respectRetryAfter: respectRetryAfter ?? this.respectRetryAfter,
    maxWaitMs: maxWaitMs ?? this.maxWaitMs,
    billingCooldownSeconds:
        billingCooldownSeconds ?? this.billingCooldownSeconds,
    rateLimitCooldownSeconds:
        rateLimitCooldownSeconds ?? this.rateLimitCooldownSeconds,
    allowSecondPass: allowSecondPass ?? this.allowSecondPass,
  );
}

class StrategyConfig {
  const StrategyConfig({
    this.maxAttempts = 0,
    this.retryOn = retryConditions,
    this.retryStatusRanges = '',
    this.retryBackoffMs = 0,
    this.retryPolicy,
    this.adaptive,
    this.affinity,
    this.cost,
    this.rule,
  });

  final int maxAttempts;
  final List<String> retryOn;
  final String retryStatusRanges;
  final int retryBackoffMs;
  final RetryPolicyConfig? retryPolicy;
  final AdaptiveConfig? adaptive;
  final AffinityConfig? affinity;
  final CostConfig? cost;
  final RuleConfig? rule;

  factory StrategyConfig.fromJson(Map<String, dynamic> json) => StrategyConfig(
    maxAttempts: _int(json['max_attempts']),
    retryOn: _strings(json['retry_on']),
    retryStatusRanges: _str(json['retry_status_ranges']),
    retryBackoffMs: _int(json['retry_backoff_ms']),
    retryPolicy: json['retry_policy'] is Map
        ? RetryPolicyConfig.fromJson(_object(json['retry_policy']))
        : null,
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
      if (retryStatusRanges.trim().isNotEmpty)
        'retry_status_ranges': retryStatusRanges.trim(),
      'retry_backoff_ms': retryBackoffMs,
      if (retryPolicy != null) 'retry_policy': retryPolicy!.toJson(),
      if (needsAdaptive && adaptive != null) 'adaptive': adaptive!.toJson(),
      if (needsAffinity && affinity != null) 'affinity': affinity!.toJson(),
      if (needsCost && cost != null) 'cost': cost!.toJson(),
      if (mode == 'rule_based' && rule != null) 'rule': rule!.toJson(),
    };
  }

  StrategyConfig copyWith({
    int? maxAttempts,
    List<String>? retryOn,
    String? retryStatusRanges,
    int? retryBackoffMs,
    RetryPolicyConfig? retryPolicy,
    AdaptiveConfig? adaptive,
    AffinityConfig? affinity,
    CostConfig? cost,
    RuleConfig? rule,
  }) => StrategyConfig(
    maxAttempts: maxAttempts ?? this.maxAttempts,
    retryOn: retryOn ?? this.retryOn,
    retryStatusRanges: retryStatusRanges ?? this.retryStatusRanges,
    retryBackoffMs: retryBackoffMs ?? this.retryBackoffMs,
    retryPolicy: retryPolicy ?? this.retryPolicy,
    adaptive: adaptive ?? this.adaptive,
    affinity: affinity ?? this.affinity,
    cost: cost ?? this.cost,
    rule: rule ?? this.rule,
  );
}

class Policy {
  const Policy({
    required this.id,
    required this.name,
    this.note = '',
    this.enabled = true,
    this.mode = 'failover',
    this.config,
    this.protocol = '',
    this.protocolMixed = false,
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
  final String protocol;
  final bool protocolMixed;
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
    protocol: _str(json['protocol']),
    protocolMixed: _bool(json['protocol_mixed']),
    upstreams: _maps(
      json['upstreams'],
    ).map(PolicyUpstreamBinding.fromJson).toList(),
    upstreamCount: _int(json['upstream_count']),
    downstreamCount: _int(json['downstream_count']),
    createdAt: _time(json['created_at']),
    updatedAt: _time(json['updated_at']),
  );

  Policy copyWith({
    String? name,
    String? note,
    bool? enabled,
    String? protocol,
    bool? protocolMixed,
  }) => Policy(
    id: id,
    name: name ?? this.name,
    note: note ?? this.note,
    enabled: enabled ?? this.enabled,
    mode: mode,
    config: config,
    protocol: protocol ?? this.protocol,
    protocolMixed: protocolMixed ?? this.protocolMixed,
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

/// 跨页带入分组编辑器的成员预填种子：只预填成员顺序/权重，绝不自动保存。
class PolicyDraftSeed {
  const PolicyDraftSeed({
    required this.policyId,
    required this.upstreams,
    required this.title,
    this.summaryLines = const [],
    this.baseUpdatedAt,
  });

  final String policyId;
  final List<PolicyUpstreamBinding> upstreams;
  final String title;
  final List<String> summaryLines;
  final DateTime? baseUpdatedAt;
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

/// 上游原生推理能力声明；与 efforts/effort_enabled 参数转换配置相互独立。
class ReasoningCapabilities {
  const ReasoningCapabilities({
    this.support = triUnknown,
    this.levelsKnown = false,
    this.levels,
    this.supportsOff = triUnknown,
    this.supportsBudget = triUnknown,
  });

  final String support;
  final bool levelsKnown;
  final List<String>? levels;
  final String supportsOff;
  final String supportsBudget;

  factory ReasoningCapabilities.fromJson(Map<String, dynamic> json) {
    final levelsKnown = _bool(json['levels_known']);
    return ReasoningCapabilities(
      support: _tri(json['support']),
      levelsKnown: levelsKnown,
      levels: levelsKnown
          ? List<String>.unmodifiable(_strings(json['levels']))
          : null,
      supportsOff: _tri(json['supports_off']),
      supportsBudget: _tri(json['supports_budget']),
    );
  }

  Map<String, dynamic> toJson() => {
    'support': _tri(support),
    'levels_known': levelsKnown,
    'levels': levels == null ? null : List<String>.unmodifiable(levels!),
    'supports_off': _tri(supportsOff),
    'supports_budget': _tri(supportsBudget),
  };

  ReasoningCapabilities copyWith({
    String? support,
    bool? levelsKnown,
    List<String>? levels,
    String? supportsOff,
    String? supportsBudget,
  }) {
    final nextKnown = levelsKnown ?? this.levelsKnown;
    final List<String>? nextLevels;
    if (!nextKnown) {
      nextLevels = null;
    } else if (levels != null) {
      nextLevels = List<String>.unmodifiable(levels);
    } else {
      nextLevels = List<String>.unmodifiable(this.levels ?? const <String>[]);
    }
    return ReasoningCapabilities(
      support: _tri(support ?? this.support),
      levelsKnown: nextKnown,
      levels: nextLevels,
      supportsOff: _tri(supportsOff ?? this.supportsOff),
      supportsBudget: _tri(supportsBudget ?? this.supportsBudget),
    );
  }

  @override
  bool operator ==(Object other) =>
      other is ReasoningCapabilities &&
      other.support == support &&
      other.levelsKnown == levelsKnown &&
      _sameStrings(other.levels, levels) &&
      other.supportsOff == supportsOff &&
      other.supportsBudget == supportsBudget;

  @override
  int get hashCode => Object.hash(
    support,
    levelsKnown,
    levels == null ? null : Object.hashAll(levels!),
    supportsOff,
    supportsBudget,
  );
}

/// 上游原生能力声明；旧响应缺少 capabilities 时回落全 unknown 安全结构。
class UpstreamCapabilities {
  const UpstreamCapabilities({
    this.vision = triUnknown,
    this.reasoning = const ReasoningCapabilities(),
  });

  final String vision;
  final ReasoningCapabilities reasoning;

  factory UpstreamCapabilities.fromJson(Map<String, dynamic> json) =>
      UpstreamCapabilities(
        vision: _tri(json['vision']),
        reasoning: ReasoningCapabilities.fromJson(_object(json['reasoning'])),
      );

  Map<String, dynamic> toJson() => {
    'vision': _tri(vision),
    'reasoning': reasoning.toJson(),
  };

  UpstreamCapabilities copyWith({
    String? vision,
    ReasoningCapabilities? reasoning,
  }) => UpstreamCapabilities(
    vision: _tri(vision ?? this.vision),
    reasoning: reasoning ?? this.reasoning,
  );

  @override
  bool operator ==(Object other) =>
      other is UpstreamCapabilities &&
      other.vision == vision &&
      other.reasoning == reasoning;

  @override
  int get hashCode => Object.hash(vision, reasoning);
}

class UpstreamCompatibilityItem {
  const UpstreamCompatibilityItem({
    required this.name,
    required this.status,
    this.httpStatus = 0,
    this.latencyMs = 0,
    this.detail = '',
  });

  final String name;
  final String status;
  final int httpStatus;
  final int latencyMs;
  final String detail;

  factory UpstreamCompatibilityItem.fromJson(Map<String, dynamic> json) =>
      UpstreamCompatibilityItem(
        name: _str(json['name']),
        status: _str(json['status']),
        httpStatus: _int(json['http_status']),
        latencyMs: _int(json['latency_ms']),
        detail: _str(json['detail']),
      );

  Map<String, dynamic> toJson() => {
    'name': name,
    'status': status,
    'http_status': httpStatus,
    'latency_ms': latencyMs,
    'detail': detail,
  };
}

class UpstreamCompatibilityReport {
  const UpstreamCompatibilityReport({
    required this.overallStatus,
    this.checkedAt,
    this.durationMs = 0,
    this.protocol = '',
    this.endpoint = '',
    this.httpStatus = 0,
    this.summary = '',
    this.items = const [],
    this.source = '',
  });

  final DateTime? checkedAt;
  final int durationMs;
  final String overallStatus;
  final String protocol;
  final String endpoint;
  final int httpStatus;
  final String summary;
  final List<UpstreamCompatibilityItem> items;
  final String source;

  factory UpstreamCompatibilityReport.fromJson(Map<String, dynamic> json) =>
      UpstreamCompatibilityReport(
        checkedAt: _time(json['checked_at']),
        durationMs: _int(json['duration_ms']),
        overallStatus: _str(json['overall_status']),
        protocol: _str(json['protocol']),
        endpoint: _str(json['endpoint']),
        httpStatus: _int(json['http_status']),
        summary: _str(json['summary']),
        items: _maps(
          json['items'],
        ).map(UpstreamCompatibilityItem.fromJson).toList(),
        source: _str(json['source']),
      );

  Map<String, dynamic> toJson() => {
    'checked_at': _dateText(checkedAt),
    'duration_ms': durationMs,
    'overall_status': overallStatus,
    'protocol': protocol,
    'endpoint': endpoint,
    'http_status': httpStatus,
    'summary': summary,
    'items': [for (final item in items) item.toJson()],
    'source': source,
  };

  UpstreamCompatibilityItem? itemNamed(String name) {
    for (final item in items) {
      if (item.name == name) return item;
    }
    return null;
  }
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
    this.capabilities = const UpstreamCapabilities(),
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
    this.compatibilityReport,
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
  final UpstreamCapabilities capabilities;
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
  final UpstreamCompatibilityReport? compatibilityReport;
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
    capabilities: UpstreamCapabilities.fromJson(_object(json['capabilities'])),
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
    compatibilityReport: json['compat_report'] is Map<String, dynamic>
        ? UpstreamCompatibilityReport.fromJson(
            json['compat_report'] as Map<String, dynamic>,
          )
        : null,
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
    UpstreamCapabilities? capabilities,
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
    UpstreamCompatibilityReport? compatibilityReport,
  }) => Upstream(
    id: id,
    name: name ?? this.name,
    protocol: protocol ?? this.protocol,
    baseUrl: baseUrl ?? this.baseUrl,
    apiKeyConfigured: apiKeyConfigured ?? this.apiKeyConfigured,
    nativeModel: nativeModel ?? this.nativeModel,
    logo: logo ?? this.logo,
    routing: routing ?? this.routing,
    capabilities: capabilities ?? this.capabilities,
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
    compatibilityReport: compatibilityReport ?? this.compatibilityReport,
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
    this.capabilities = const UpstreamCapabilities(),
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
  final UpstreamCapabilities capabilities;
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
    capabilities: upstream.capabilities,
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
    UpstreamCapabilities? capabilities,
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
    capabilities: capabilities ?? this.capabilities,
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
      'capabilities': capabilities.toJson(),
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
        enabled: json['enabled'] is bool ? json['enabled'] as bool : true,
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
    this.rpm = 0,
    this.maxConcurrency = 0,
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
  final int rpm;
  final int maxConcurrency;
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
      rpm: _int(json['rpm']),
      maxConcurrency: _int(json['max_concurrency']),
      createdAt: _time(json['created_at']),
      updatedAt: _time(json['updated_at']),
    );
  }

  Map<String, dynamic> toWriteJson() => {
    'name': name,
    'note': note,
    'enabled': enabled,
    'policy_id': policyId,
    'rpm': rpm,
    'max_concurrency': maxConcurrency,
  };

  Downstream copyWith({
    String? name,
    String? note,
    bool? enabled,
    String? policyId,
    int? rpm,
    int? maxConcurrency,
  }) => Downstream(
    id: id,
    name: name ?? this.name,
    note: note ?? this.note,
    enabled: enabled ?? this.enabled,
    policyId: policyId ?? this.policyId,
    policyName: policyName,
    policyMode: policyMode,
    upstreamCount: upstreamCount,
    rpm: rpm ?? this.rpm,
    maxConcurrency: maxConcurrency ?? this.maxConcurrency,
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
    this.rpm = 0,
    this.maxConcurrency = 0,
  });

  final String id;
  final String name;
  final String note;
  final bool enabled;
  final String policyId;
  final int rpm;
  final int maxConcurrency;

  factory DownstreamDraft.fromDownstream(Downstream downstream) =>
      DownstreamDraft(
        id: downstream.id,
        name: downstream.name,
        note: downstream.note,
        enabled: downstream.enabled,
        policyId: downstream.policyId,
        rpm: downstream.rpm,
        maxConcurrency: downstream.maxConcurrency,
      );

  DownstreamDraft copyWith({
    String? name,
    String? note,
    bool? enabled,
    String? policyId,
    int? rpm,
    int? maxConcurrency,
  }) => DownstreamDraft(
    id: id,
    name: name ?? this.name,
    note: note ?? this.note,
    enabled: enabled ?? this.enabled,
    policyId: policyId ?? this.policyId,
    rpm: rpm ?? this.rpm,
    maxConcurrency: maxConcurrency ?? this.maxConcurrency,
  );

  Map<String, dynamic> toWriteJson() => {
    'name': name,
    'note': note,
    'enabled': enabled,
    'policy_id': policyId,
    'rpm': rpm,
    'max_concurrency': maxConcurrency,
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
    this.rank,
    this.detail = '',
    this.explanation,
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
  final int? rank;
  final String detail;
  final Map<String, dynamic>? explanation;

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
    rank: _nullableInt(json['rank']),
    detail: _str(json['detail']),
    explanation: _nullableObject(json['explanation']),
  );
}

class ExcludedUpstream {
  const ExcludedUpstream({
    required this.upstreamId,
    required this.name,
    required this.reason,
    this.policyId = '',
    this.policyName = '',
    this.detail = '',
    this.reasonLabel = '',
    this.coolingUntil,
  });

  final String upstreamId;
  final String name;
  final String reason;
  final String policyId;
  final String policyName;
  final String detail;
  final String reasonLabel;
  final DateTime? coolingUntil;

  factory ExcludedUpstream.fromJson(Map<String, dynamic> json) =>
      ExcludedUpstream(
        upstreamId: _str(json['upstream_id']),
        name: _str(json['name']),
        reason: _str(json['reason']),
        policyId: _str(json['policy_id']),
        policyName: _str(json['policy_name']),
        detail: _str(json['detail']),
        reasonLabel: _str(json['reason_label']),
        coolingUntil: _time(json['cooling_until']),
      );

  Map<String, dynamic> toJson() => {
    'upstream_id': upstreamId,
    'name': name,
    'reason': reason,
    'policy_id': policyId,
    'policy_name': policyName,
    if (detail.isNotEmpty) 'detail': detail,
    if (reasonLabel.isNotEmpty) 'reason_label': reasonLabel,
    if (coolingUntil != null) 'cooling_until': _dateText(coolingUntil),
  };
}

/// dry-run 返回的请求需求摘要；旧响应缺字段时使用安全默认值。
class RequestRequirements {
  const RequestRequirements({
    this.hasImages = false,
    this.imageCount = 0,
    this.imageMimes = const [],
    this.effortKind = 'none',
    this.effortName = '',
    this.budgetTokens,
    this.levelIndex,
    this.extension = false,
  });

  final bool hasImages;
  final int imageCount;
  final List<String> imageMimes;
  final String effortKind;
  final String effortName;
  final int? budgetTokens;
  final int? levelIndex;
  final bool extension;

  factory RequestRequirements.fromJson(Map<String, dynamic> json) =>
      RequestRequirements(
        hasImages: _bool(json['has_images']),
        imageCount: _int(json['image_count']),
        imageMimes: List<String>.unmodifiable(_strings(json['image_mimes'])),
        effortKind: _str(json['effort_kind']).isEmpty
            ? 'none'
            : _str(json['effort_kind']),
        effortName: _str(json['effort_name']),
        budgetTokens: _nullableInt(json['budget_tokens']),
        levelIndex: _nullableInt(json['level_index']),
        extension: _bool(json['extension']),
      );

  Map<String, dynamic> toJson() => {
    'has_images': hasImages,
    'image_count': imageCount,
    'effort_kind': effortKind,
    'effort_name': effortName,
    if (imageMimes.isNotEmpty) 'image_mimes': imageMimes,
    if (budgetTokens != null) 'budget_tokens': budgetTokens,
    if (levelIndex != null) 'level_index': levelIndex,
    if (extension) 'extension': extension,
  };
}

/// dry-run 的单个成员能力 Plan 预览，不包含 URL、密钥或内部模型名。
class PlanPreview {
  const PlanPreview({
    this.id = '',
    this.name = '',
    this.planStatus = '',
    this.mode = '',
    this.effective = '',
    this.adjusted = false,
  });

  final String id;
  final String name;
  final String planStatus;
  final String mode;
  final String effective;
  final bool adjusted;

  String get upstreamId => id;
  String get status => planStatus;
  String get effectiveValue => effective;
  bool get isOk => planStatus == 'ok';

  factory PlanPreview.fromJson(Map<String, dynamic> json) {
    final effective = _str(json['effective']);
    final planStatus = _str(json['plan_status']);
    return PlanPreview(
      id: _str(json['id']).isNotEmpty
          ? _str(json['id'])
          : _str(json['upstream_id']),
      name: _str(json['name']),
      planStatus: planStatus.isNotEmpty ? planStatus : _str(json['status']),
      mode: _str(json['mode']),
      effective: effective.isNotEmpty
          ? effective
          : _str(json['effective_value']),
      adjusted: _bool(json['adjusted']),
    );
  }

  Map<String, dynamic> toJson() => {
    'id': id,
    'name': name,
    'plan_status': planStatus,
    if (mode.isNotEmpty) 'mode': mode,
    if (effective.isNotEmpty) 'effective': effective,
    'adjusted': adjusted,
  };
}

class RuleConditionReport {
  const RuleConditionReport({
    this.source = '',
    this.key = '',
    this.op = '',
    this.expected,
    this.actual,
    this.found = false,
    this.matched = false,
    this.reason = '',
  });

  final String source;
  final String key;
  final String op;
  final dynamic expected;
  final dynamic actual;
  final bool found;
  final bool matched;
  final String reason;

  factory RuleConditionReport.fromJson(Map<String, dynamic> json) =>
      RuleConditionReport(
        source: _str(json['source']),
        key: _str(json['key']),
        op: _str(json['op']),
        expected: json['expected'],
        actual: json['actual'],
        found: json['found'] == true,
        matched: json['matched'] == true,
        reason: _str(json['reason']),
      );

  Map<String, dynamic> toJson() => {
    'source': source,
    'key': key,
    'op': op,
    'expected': expected,
    'actual': actual,
    'found': found,
    'matched': matched,
    'reason': reason,
  };
}

class RuleTraceEntry {
  const RuleTraceEntry({
    this.ruleIndex = 0,
    this.ruleName = '',
    this.percent = 100,
    this.reached = true,
    this.conditionsMet = false,
    this.percentPassed,
    this.percentBucket,
    this.whereMatchedCount = 0,
    this.outcome = '',
    this.conditions = const [],
  });

  final int ruleIndex;
  final String ruleName;
  final int percent;
  final bool reached;
  final bool conditionsMet;
  final bool? percentPassed;
  final int? percentBucket;
  final int whereMatchedCount;
  final String outcome;
  final List<RuleConditionReport> conditions;

  factory RuleTraceEntry.fromJson(Map<String, dynamic> json) => RuleTraceEntry(
    ruleIndex: _int(json['rule_index']),
    ruleName: _str(json['rule_name']),
    percent: json['percent'] == null ? 100 : _int(json['percent']),
    reached: json['reached'] == true,
    conditionsMet: json['conditions_met'] == true,
    percentPassed: _nullableBool(json['percent_passed']),
    percentBucket: _nullableInt(json['percent_bucket']),
    whereMatchedCount: _int(json['where_matched_count']),
    outcome: _str(json['outcome']),
    conditions: json['conditions'] is List
        ? _maps(json['conditions']).map(RuleConditionReport.fromJson).toList()
        : const [],
  );

  Map<String, dynamic> toJson() => {
    'rule_index': ruleIndex,
    'rule_name': ruleName,
    'percent': percent,
    'reached': reached,
    'conditions_met': conditionsMet,
    'percent_passed': percentPassed,
    'percent_bucket': percentBucket,
    'where_matched_count': whereMatchedCount,
    'outcome': outcome,
    'conditions': [for (final item in conditions) item.toJson()],
  };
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
    this.requirements = const RequestRequirements(),
    this.requirementsSatisfied = true,
    this.planPreview = const [],
    this.trace,
    this.effectiveSequence = const [],
    this.effectiveSequenceNames = const [],
    this.fallback = const FallbackTrace(),
    this.selectionError,
    this.retryPolicy,
    this.affinityKeySource,
    this.affinityPinEnabled = false,
    this.affinityPinHit = false,
    this.affinityKeyHash = '',
    this.ruleTrace = const [],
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
  final RequestRequirements requirements;
  final bool requirementsSatisfied;
  final List<PlanPreview> planPreview;
  final RouteTrace? trace;
  final List<String> effectiveSequence;
  final List<String> effectiveSequenceNames;
  final FallbackTrace fallback;
  final String? selectionError;
  final RetryPolicyConfig? retryPolicy;
  final String? affinityKeySource;
  final bool affinityPinEnabled;
  final bool affinityPinHit;
  final String affinityKeyHash;
  final List<RuleTraceEntry> ruleTrace;

  List<PlanPreview> get planPreviews => planPreview;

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
    requirements: RequestRequirements.fromJson(_object(json['requirements'])),
    requirementsSatisfied: json['requirements_satisfied'] is bool
        ? json['requirements_satisfied'] as bool
        : true,
    planPreview: _objects(
      json['plan_preview'],
    ).map(PlanPreview.fromJson).toList(),
    trace: json['trace'] is Map
        ? RouteTrace.fromJson(_object(json['trace']))
        : null,
    effectiveSequence: _strings(json['effective_sequence']),
    effectiveSequenceNames: _strings(json['effective_sequence_names']),
    fallback: FallbackTrace.fromJson(_object(json['fallback'])),
    selectionError: _nullableString(json['selection_error']),
    retryPolicy: json['retry_policy'] is Map
        ? RetryPolicyConfig.fromJson(_object(json['retry_policy']))
        : null,
    affinityKeySource: json['affinity_key_source'] is String
        ? json['affinity_key_source'] as String
        : null,
    affinityPinEnabled: json['affinity_pin_enabled'] == true,
    affinityPinHit: json['affinity_pin_hit'] == true,
    affinityKeyHash: _str(json['affinity_key_hash']),
    ruleTrace: json['rule_trace'] is List
        ? _maps(json['rule_trace']).map(RuleTraceEntry.fromJson).toList()
        : const [],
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
    this.cooldownLevel = 0,
    this.cooldownReason = '',
    this.cooldownBaseSeconds = 0,
    this.credentialFingerprint = '',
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
  final int cooldownLevel;
  final String cooldownReason;
  final int cooldownBaseSeconds;
  final String credentialFingerprint;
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
    cooldownLevel: _intOr(json['cooldown_level'], 0),
    cooldownReason: _str(json['cooldown_reason']),
    cooldownBaseSeconds: _intOr(json['cooldown_base_seconds'], 0),
    credentialFingerprint: _str(json['credential_fingerprint']),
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

String? _nullableString(Object? raw) => raw is String ? raw : null;
String? _dateText(DateTime? value) => value?.toUtc().toIso8601String();

List<Map<String, dynamic>> _objects(Object? raw) {
  if (raw is! List) return const [];
  return [
    for (final value in raw)
      if (value is Map) _object(value),
  ];
}

class AppSettings {
  const AppSettings({
    this.gatewayKey = '',
    this.cooldownThreshold = 3,
    this.cooldownDurationSeconds = 60,
    this.responseHeaderTimeoutSeconds = 60,
    this.streamIdleTimeoutSeconds = 120,
    this.logRetentionDays = 7,
    this.captureBodies = false,
    this.upstreamAutoCheck = true,
    this.upstreamCheckTimeoutSeconds = 15,
    this.updatedAt,
  });

  final String gatewayKey;
  final int cooldownThreshold;
  final int cooldownDurationSeconds;
  final int responseHeaderTimeoutSeconds;
  final int streamIdleTimeoutSeconds;
  final int logRetentionDays;
  final bool captureBodies;
  final bool upstreamAutoCheck;
  final int upstreamCheckTimeoutSeconds;
  final DateTime? updatedAt;

  factory AppSettings.fromJson(Map<String, dynamic> json) => AppSettings(
    gatewayKey: _str(json['gateway_key']),
    cooldownThreshold: _intOr(json['cooldown_threshold'], 3),
    cooldownDurationSeconds: _intOr(json['cooldown_duration_seconds'], 60),
    responseHeaderTimeoutSeconds: _intOr(
      json['response_header_timeout_seconds'],
      60,
    ),
    streamIdleTimeoutSeconds: _intOr(json['stream_idle_timeout_seconds'], 120),
    logRetentionDays: _intOr(json['log_retention_days'], 7),
    captureBodies: _bool(json['capture_bodies']),
    upstreamAutoCheck: json['upstream_auto_check'] is bool
        ? json['upstream_auto_check'] as bool
        : true,
    upstreamCheckTimeoutSeconds: _intOr(
      json['upstream_check_timeout_seconds'],
      15,
    ),
    updatedAt: _time(json['updated_at']),
  );

  Map<String, dynamic> toJson() => {
    'gateway_key': gatewayKey,
    'cooldown_threshold': cooldownThreshold,
    'cooldown_duration_seconds': cooldownDurationSeconds,
    'response_header_timeout_seconds': responseHeaderTimeoutSeconds,
    'stream_idle_timeout_seconds': streamIdleTimeoutSeconds,
    'log_retention_days': logRetentionDays,
    'capture_bodies': captureBodies,
    'upstream_auto_check': upstreamAutoCheck,
    'upstream_check_timeout_seconds': upstreamCheckTimeoutSeconds,
    'updated_at': _dateText(updatedAt),
  };

  Map<String, dynamic> toWriteJson() => {
    'gateway_key': gatewayKey,
    'cooldown_threshold': cooldownThreshold,
    'cooldown_duration_seconds': cooldownDurationSeconds,
    'response_header_timeout_seconds': responseHeaderTimeoutSeconds,
    'stream_idle_timeout_seconds': streamIdleTimeoutSeconds,
    'log_retention_days': logRetentionDays,
    'capture_bodies': captureBodies,
    'upstream_auto_check': upstreamAutoCheck,
    'upstream_check_timeout_seconds': upstreamCheckTimeoutSeconds,
  };

  AppSettings copyWith({
    String? gatewayKey,
    int? cooldownThreshold,
    int? cooldownDurationSeconds,
    int? responseHeaderTimeoutSeconds,
    int? streamIdleTimeoutSeconds,
    int? logRetentionDays,
    bool? captureBodies,
    bool? upstreamAutoCheck,
    int? upstreamCheckTimeoutSeconds,
    DateTime? updatedAt,
  }) => AppSettings(
    gatewayKey: gatewayKey ?? this.gatewayKey,
    cooldownThreshold: cooldownThreshold ?? this.cooldownThreshold,
    cooldownDurationSeconds:
        cooldownDurationSeconds ?? this.cooldownDurationSeconds,
    responseHeaderTimeoutSeconds:
        responseHeaderTimeoutSeconds ?? this.responseHeaderTimeoutSeconds,
    streamIdleTimeoutSeconds:
        streamIdleTimeoutSeconds ?? this.streamIdleTimeoutSeconds,
    logRetentionDays: logRetentionDays ?? this.logRetentionDays,
    captureBodies: captureBodies ?? this.captureBodies,
    upstreamAutoCheck: upstreamAutoCheck ?? this.upstreamAutoCheck,
    upstreamCheckTimeoutSeconds:
        upstreamCheckTimeoutSeconds ?? this.upstreamCheckTimeoutSeconds,
    updatedAt: updatedAt ?? this.updatedAt,
  );
}

class EnvEntry {
  const EnvEntry({
    this.name = '',
    this.value,
    this.secret = false,
    this.isSet = false,
  });

  final String name;
  final String? value;
  final bool secret;
  final bool isSet;

  factory EnvEntry.fromJson(Map<String, dynamic> json) => EnvEntry(
    name: _str(json['name']),
    value: _nullableString(json['value']),
    secret: _bool(json['secret']),
    isSet: _bool(json['set']),
  );

  Map<String, dynamic> toJson() => {
    'name': name,
    'value': value,
    'secret': secret,
    'set': isSet,
  };
}

class SettingsDerived {
  const SettingsDerived({
    this.gatewayListen = '',
    this.adminListen = '',
    this.redisEnabled = false,
    this.redisCacheTtlSeconds = 0,
  });

  final String gatewayListen;
  final String adminListen;
  final bool redisEnabled;
  final int redisCacheTtlSeconds;

  factory SettingsDerived.fromJson(Map<String, dynamic> json) {
    final redis = _object(json['redis']);
    return SettingsDerived(
      gatewayListen: _str(json['gateway_listen']),
      adminListen: _str(json['admin_listen']),
      redisEnabled: _bool(redis['enabled']),
      redisCacheTtlSeconds: _int(redis['cache_ttl_seconds']),
    );
  }

  Map<String, dynamic> toJson() => {
    'gateway_listen': gatewayListen,
    'admin_listen': adminListen,
    'redis': {
      'enabled': redisEnabled,
      'cache_ttl_seconds': redisCacheTtlSeconds,
    },
  };
}

class LogWriterStats {
  const LogWriterStats({
    this.queued = 0,
    this.written = 0,
    this.dropped = 0,
    this.failedBatches = 0,
  });

  final int queued;
  final int written;
  final int dropped;
  final int failedBatches;

  factory LogWriterStats.fromJson(Map<String, dynamic> json) => LogWriterStats(
    queued: _int(json['queued']),
    written: _int(json['written']),
    dropped: _int(json['dropped']),
    failedBatches: _int(json['failed_batches']),
  );

  Map<String, dynamic> toJson() => {
    'queued': queued,
    'written': written,
    'dropped': dropped,
    'failed_batches': failedBatches,
  };
}

class SettingsResponse {
  const SettingsResponse({
    this.settings = const AppSettings(),
    this.env = const [],
    this.derived = const SettingsDerived(),
    this.logWriter = const LogWriterStats(),
  });

  final AppSettings settings;
  final List<EnvEntry> env;
  final SettingsDerived derived;
  final LogWriterStats logWriter;

  factory SettingsResponse.fromJson(Map<String, dynamic> json) =>
      SettingsResponse(
        settings: AppSettings.fromJson(_object(json['settings'])),
        env: _objects(json['env']).map(EnvEntry.fromJson).toList(),
        derived: SettingsDerived.fromJson(_object(json['derived'])),
        logWriter: LogWriterStats.fromJson(_object(json['log_writer'])),
      );

  Map<String, dynamic> toJson() => {
    'settings': settings.toJson(),
    'env': [for (final entry in env) entry.toJson()],
    'derived': derived.toJson(),
    'log_writer': logWriter.toJson(),
  };
}

class PolicyCurrencyCost {
  const PolicyCurrencyCost({
    this.currency = '',
    this.estimatedCostMicros = 0,
    this.estimatedCacheSavingsMicros = 0,
    this.cacheReadTokens = 0,
  });

  final String currency;
  final double estimatedCostMicros;
  final double estimatedCacheSavingsMicros;
  final int cacheReadTokens;

  factory PolicyCurrencyCost.fromJson(Map<String, dynamic> json) =>
      PolicyCurrencyCost(
        currency: _str(json['currency']),
        estimatedCostMicros:
            _nullableDouble(json['estimated_cost_micros']) ?? 0,
        estimatedCacheSavingsMicros:
            _nullableDouble(json['estimated_cache_savings_micros']) ?? 0,
        cacheReadTokens: _int(json['cache_read_tokens']),
      );

  Map<String, dynamic> toJson() => {
    'currency': currency,
    'estimated_cost_micros': estimatedCostMicros,
    'estimated_cache_savings_micros': estimatedCacheSavingsMicros,
    'cache_read_tokens': cacheReadTokens,
  };
}

class PolicyComparisonRow {
  const PolicyComparisonRow({
    this.policyId = '',
    this.policyName = '',
    this.mode = '',
    this.requests = 0,
    this.successRate,
    this.retryRate,
    this.switchRate,
    this.ttfbP50Ms,
    this.ttfbP95Ms,
    this.estimatedCostMicros = 0,
    this.currency = '',
    this.costs = const [],
    this.cacheHitRate,
    this.inputTokens = 0,
    this.outputTokens = 0,
    this.cacheReadTokens = 0,
  });

  final String policyId;
  final String policyName;
  final String mode;
  final int requests;
  final double? successRate;
  final double? retryRate;
  final double? switchRate;
  final double? ttfbP50Ms;
  final double? ttfbP95Ms;
  final double estimatedCostMicros;
  final String currency;
  final List<PolicyCurrencyCost> costs;
  final double? cacheHitRate;
  final int inputTokens;
  final int outputTokens;
  final int cacheReadTokens;

  factory PolicyComparisonRow.fromJson(Map<String, dynamic> json) {
    final costMicros = _nullableDouble(json['estimated_cost_micros']) ?? 0;
    final currency = _str(json['currency']);
    final rawCosts = json['costs'];
    final List<PolicyCurrencyCost> costs;
    if (rawCosts is List) {
      costs = [
        for (final item in rawCosts) PolicyCurrencyCost.fromJson(_object(item)),
      ];
    } else if (currency.isNotEmpty || costMicros != 0) {
      costs = [
        PolicyCurrencyCost(currency: currency, estimatedCostMicros: costMicros),
      ];
    } else {
      costs = const [];
    }
    return PolicyComparisonRow(
      policyId: _str(json['policy_id']),
      policyName: _str(json['policy_name']),
      mode: _str(json['mode']),
      requests: _int(json['requests']),
      successRate: _nullableDouble(json['success_rate']),
      retryRate: _nullableDouble(json['retry_rate']),
      switchRate: _nullableDouble(json['switch_rate']),
      ttfbP50Ms: _nullableDouble(json['ttfb_p50_ms']),
      ttfbP95Ms: _nullableDouble(json['ttfb_p95_ms']),
      estimatedCostMicros: costMicros,
      currency: currency,
      costs: costs,
      cacheHitRate: _nullableDouble(json['cache_hit_rate']),
      inputTokens: _int(json['input_tokens']),
      outputTokens: _int(json['output_tokens']),
      cacheReadTokens: _int(json['cache_read_tokens']),
    );
  }

  Map<String, dynamic> toJson() => {
    'policy_id': policyId,
    'policy_name': policyName,
    'mode': mode,
    'requests': requests,
    'success_rate': successRate,
    'retry_rate': retryRate,
    'switch_rate': switchRate,
    'ttfb_p50_ms': ttfbP50Ms,
    'ttfb_p95_ms': ttfbP95Ms,
    'estimated_cost_micros': estimatedCostMicros,
    'currency': currency,
    'costs': [for (final item in costs) item.toJson()],
    'cache_hit_rate': cacheHitRate,
    'input_tokens': inputTokens,
    'output_tokens': outputTokens,
    'cache_read_tokens': cacheReadTokens,
  };
}

class PolicyRevision {
  const PolicyRevision({
    this.id = '',
    this.policyId = '',
    this.revision = 0,
    this.summary = const [],
    this.snapshot = const {},
    this.createdAt,
  });

  final String id;
  final String policyId;
  final int revision;
  final List<String> summary;
  final Map<String, dynamic> snapshot;
  final DateTime? createdAt;

  String get name => _str(snapshot['name']);
  String get mode => _str(snapshot['mode']);
  String get note => _str(snapshot['note']);
  bool get enabled =>
      snapshot['enabled'] is! bool || snapshot['enabled'] == true;
  List<Map<String, dynamic>> get upstreams => _objects(snapshot['upstreams']);
  int get upstreamCount => upstreams.length;

  factory PolicyRevision.fromJson(Map<String, dynamic> json) => PolicyRevision(
    id: _str(json['id']),
    policyId: _str(json['policy_id']),
    revision: _int(json['revision']),
    summary: _strings(json['summary']),
    snapshot: _object(json['snapshot']),
    createdAt: _time(json['created_at']),
  );

  Map<String, dynamic> toJson() => {
    'id': id,
    'policy_id': policyId,
    'revision': revision,
    'summary': summary,
    'snapshot': snapshot,
    if (createdAt != null) 'created_at': _dateText(createdAt),
  };
}

class PolicyDryRunCompare {
  const PolicyDryRunCompare({
    this.saved = const Selection(),
    this.draft = const Selection(),
    this.orderChanged = false,
    this.firstCandidateChanged = false,
    this.addedIds = const [],
    this.removedIds = const [],
    this.addedNames = const [],
    this.removedNames = const [],
  });

  final Selection saved;
  final Selection draft;
  final bool orderChanged;
  final bool firstCandidateChanged;
  final List<String> addedIds;
  final List<String> removedIds;
  final List<String> addedNames;
  final List<String> removedNames;

  factory PolicyDryRunCompare.fromJson(Map<String, dynamic> json) =>
      PolicyDryRunCompare(
        saved: Selection.fromJson(_object(json['saved'])),
        draft: Selection.fromJson(_object(json['draft'])),
        orderChanged: json['order_changed'] == true,
        firstCandidateChanged: json['first_candidate_changed'] == true,
        addedIds: _strings(json['added']),
        removedIds: _strings(json['removed']),
        addedNames: _strings(json['added_names']),
        removedNames: _strings(json['removed_names']),
      );
}

class PolicyReplaySample {
  const PolicyReplaySample({
    required this.requestId,
    this.createdAt = '',
    this.protocol = '',
    this.downstreamId = '',
    this.historyPolicyId = '',
    this.historyFirstUpstreamId = '',
    this.historyFirstUpstreamName = '',
    this.historyCandidateIds = const [],
    this.historyCandidateNames = const [],
    this.replayFirstUpstreamId = '',
    this.replayFirstUpstreamName = '',
    this.replayCandidateIds = const [],
    this.replayCandidateNames = const [],
    this.firstChanged = false,
    this.orderChanged = false,
    this.replayError,
  });

  final String requestId;
  final String createdAt;
  final String protocol;
  final String downstreamId;
  final String historyPolicyId;
  final String historyFirstUpstreamId;
  final String historyFirstUpstreamName;
  final List<String> historyCandidateIds;
  final List<String> historyCandidateNames;
  final String replayFirstUpstreamId;
  final String replayFirstUpstreamName;
  final List<String> replayCandidateIds;
  final List<String> replayCandidateNames;
  final bool firstChanged;
  final bool orderChanged;
  final String? replayError;

  factory PolicyReplaySample.fromJson(
    Map<String, dynamic> json,
  ) => PolicyReplaySample(
    requestId: json['request_id'] as String? ?? '',
    createdAt: json['created_at'] as String? ?? '',
    protocol: json['protocol'] as String? ?? '',
    downstreamId: json['downstream_id'] as String? ?? '',
    historyPolicyId: json['history_policy_id'] as String? ?? '',
    historyFirstUpstreamId: json['history_first_upstream_id'] as String? ?? '',
    historyFirstUpstreamName:
        json['history_first_upstream_name'] as String? ?? '',
    historyCandidateIds: _strings(json['history_candidate_ids']),
    historyCandidateNames: _strings(json['history_candidate_names']),
    replayFirstUpstreamId: json['replay_first_upstream_id'] as String? ?? '',
    replayFirstUpstreamName:
        json['replay_first_upstream_name'] as String? ?? '',
    replayCandidateIds: _strings(json['replay_candidate_ids']),
    replayCandidateNames: _strings(json['replay_candidate_names']),
    firstChanged: json['first_changed'] == true,
    orderChanged: json['order_changed'] == true,
    replayError: json['replay_error'] as String?,
  );
}

class PolicyReplayResult {
  const PolicyReplayResult({
    this.policyId = '',
    this.downstreamId = '',
    this.policyMode = '',
    this.sinceHours = 24,
    this.limit = 50,
    this.sampleCount = 0,
    this.evaluatedCount = 0,
    this.skippedCount = 0,
    this.noCandidateCount = 0,
    this.firstChangedCount = 0,
    this.orderChangedCount = 0,
    this.firstChangeRate = 0,
    this.orderChangeRate = 0,
    this.samples = const [],
    this.limitations = const [],
  });

  final String policyId;
  final String downstreamId;
  final String policyMode;
  final int sinceHours;
  final int limit;
  final int sampleCount;
  final int evaluatedCount;
  final int skippedCount;
  final int noCandidateCount;
  final int firstChangedCount;
  final int orderChangedCount;
  final double firstChangeRate;
  final double orderChangeRate;
  final List<PolicyReplaySample> samples;
  final List<String> limitations;

  factory PolicyReplayResult.fromJson(Map<String, dynamic> json) =>
      PolicyReplayResult(
        policyId: json['policy_id'] as String? ?? '',
        downstreamId: json['downstream_id'] as String? ?? '',
        policyMode: json['policy_mode'] as String? ?? '',
        sinceHours: (json['since_hours'] as num?)?.toInt() ?? 24,
        limit: (json['limit'] as num?)?.toInt() ?? 50,
        sampleCount: (json['sample_count'] as num?)?.toInt() ?? 0,
        evaluatedCount: (json['evaluated_count'] as num?)?.toInt() ?? 0,
        skippedCount: (json['skipped_count'] as num?)?.toInt() ?? 0,
        noCandidateCount: (json['no_candidate_count'] as num?)?.toInt() ?? 0,
        firstChangedCount: (json['first_changed_count'] as num?)?.toInt() ?? 0,
        orderChangedCount: (json['order_changed_count'] as num?)?.toInt() ?? 0,
        firstChangeRate: (json['first_change_rate'] as num?)?.toDouble() ?? 0,
        orderChangeRate: (json['order_change_rate'] as num?)?.toDouble() ?? 0,
        samples: [
          for (final item in (json['samples'] as List? ?? const []))
            PolicyReplaySample.fromJson(_object(item)),
        ],
        limitations: _strings(json['limitations']),
      );
}

const Object _filterUnset = Object();

/// 请求日志与用量接口共用的筛选条件；空值不进入查询字符串。
class LogFilter {
  const LogFilter({
    this.range = '7d',
    this.from,
    this.to,
    this.source,
    this.downstreamId,
    this.policyId,
    this.upstreamId,
    this.statusClass,
    this.retried,
    this.requestId,
  });

  final String range;
  final DateTime? from;
  final DateTime? to;
  final String? source;
  final String? downstreamId;
  final String? policyId;
  final String? upstreamId;
  final String? statusClass;
  final bool? retried;
  final String? requestId;

  Map<String, String> toQuery() => {
    if (range.isNotEmpty && range != 'custom') 'range': range,
    if (from != null) 'from': _dateText(from)!,
    if (to != null) 'to': _dateText(to)!,
    if (source?.isNotEmpty ?? false) 'source': source!,
    if (downstreamId?.isNotEmpty ?? false) 'downstream_id': downstreamId!,
    if (policyId?.isNotEmpty ?? false) 'policy_id': policyId!,
    if (upstreamId?.isNotEmpty ?? false) 'upstream_id': upstreamId!,
    if (statusClass?.isNotEmpty ?? false) 'status_class': statusClass!,
    if (retried != null) 'retried': retried! ? 'true' : 'false',
    if (requestId?.trim().isNotEmpty ?? false) 'request_id': requestId!.trim(),
  };

  LogFilter copyWith({
    String? range,
    Object? from = _filterUnset,
    Object? to = _filterUnset,
    Object? source = _filterUnset,
    Object? downstreamId = _filterUnset,
    Object? policyId = _filterUnset,
    Object? upstreamId = _filterUnset,
    Object? statusClass = _filterUnset,
    Object? retried = _filterUnset,
    Object? requestId = _filterUnset,
  }) => LogFilter(
    range: range ?? this.range,
    from: identical(from, _filterUnset) ? this.from : from as DateTime?,
    to: identical(to, _filterUnset) ? this.to : to as DateTime?,
    source: identical(source, _filterUnset) ? this.source : source as String?,
    downstreamId: identical(downstreamId, _filterUnset)
        ? this.downstreamId
        : downstreamId as String?,
    policyId: identical(policyId, _filterUnset)
        ? this.policyId
        : policyId as String?,
    upstreamId: identical(upstreamId, _filterUnset)
        ? this.upstreamId
        : upstreamId as String?,
    statusClass: identical(statusClass, _filterUnset)
        ? this.statusClass
        : statusClass as String?,
    retried: identical(retried, _filterUnset) ? this.retried : retried as bool?,
    requestId: identical(requestId, _filterUnset)
        ? this.requestId
        : requestId as String?,
  );

  @override
  bool operator ==(Object other) =>
      other is LogFilter &&
      other.range == range &&
      other.from == from &&
      other.to == to &&
      other.source == source &&
      other.downstreamId == downstreamId &&
      other.policyId == policyId &&
      other.upstreamId == upstreamId &&
      other.statusClass == statusClass &&
      other.retried == retried &&
      other.requestId == requestId;

  @override
  int get hashCode => Object.hash(
    range,
    from,
    to,
    source,
    downstreamId,
    policyId,
    upstreamId,
    statusClass,
    retried,
    requestId,
  );
}

class RequestLogSummary {
  const RequestLogSummary({
    this.id = '',
    this.createdAt,
    this.source = '',
    this.protocol = '',
    this.downstreamId,
    this.downstreamName,
    this.policyId,
    this.policyName,
    this.mode = '',
    this.upstreamId,
    this.upstreamName,
    this.attempts = 0,
    this.status = 0,
    this.statusClass = '',
    this.errorCode,
    this.errorMessage,
    this.stream = false,
    this.ttfbMs,
    this.durationMs = 0,
    this.inputTokens = 0,
    this.outputTokens = 0,
    this.cacheReadTokens = 0,
  });

  final String id;
  final DateTime? createdAt;
  final String source;
  final String protocol;
  final String? downstreamId;
  final String? downstreamName;
  final String? policyId;
  final String? policyName;
  final String mode;
  final String? upstreamId;
  final String? upstreamName;
  final int attempts;
  final int status;
  final String statusClass;
  final String? errorCode;
  final String? errorMessage;
  final bool stream;
  final int? ttfbMs;
  final int durationMs;
  final int inputTokens;
  final int outputTokens;
  final int cacheReadTokens;

  String get requestId => id;

  factory RequestLogSummary.fromJson(Map<String, dynamic> json) =>
      RequestLogSummary(
        id: _str(json['id']).isNotEmpty
            ? _str(json['id'])
            : _str(json['request_id']),
        createdAt: _time(json['created_at']),
        source: _str(json['source']),
        protocol: _str(json['protocol']),
        downstreamId: _nullableString(json['downstream_id']),
        downstreamName: _nullableString(json['downstream_name']),
        policyId: _nullableString(json['policy_id']),
        policyName: _nullableString(json['policy_name']),
        mode: _str(json['mode']),
        upstreamId: _nullableString(json['upstream_id']),
        upstreamName: _nullableString(json['upstream_name']),
        attempts: _int(json['attempts']),
        status: _int(json['status']),
        statusClass: _str(json['status_class']),
        errorCode: _nullableString(json['error_code']),
        errorMessage: _nullableString(json['error_message']),
        stream: _bool(json['stream']),
        ttfbMs: _nullableInt(json['ttfb_ms']),
        durationMs: _int(json['duration_ms']),
        inputTokens: _int(json['input_tokens']),
        outputTokens: _int(json['output_tokens']),
        cacheReadTokens: _int(json['cache_read_tokens']),
      );

  Map<String, dynamic> toJson() => {
    'id': id,
    'created_at': _dateText(createdAt),
    'source': source,
    'protocol': protocol,
    'downstream_id': downstreamId,
    'downstream_name': downstreamName,
    'policy_id': policyId,
    'policy_name': policyName,
    'mode': mode,
    'upstream_id': upstreamId,
    'upstream_name': upstreamName,
    'attempts': attempts,
    'status': status,
    'status_class': statusClass,
    'error_code': errorCode,
    'error_message': errorMessage,
    'stream': stream,
    'ttfb_ms': ttfbMs,
    'duration_ms': durationMs,
    'input_tokens': inputTokens,
    'output_tokens': outputTokens,
    'cache_read_tokens': cacheReadTokens,
  };
}

class AttemptRow {
  const AttemptRow({
    this.requestId = '',
    this.seq = 0,
    this.upstreamId = '',
    this.upstreamName = '',
    this.startedAt,
    this.ttfbMs,
    this.durationMs = 0,
    this.status = 0,
    this.errorKind,
    this.committed = false,
    this.cooled = false,
    this.retried = false,
    this.retryReason,
    this.inputTokens = 0,
    this.outputTokens = 0,
    this.cacheReadTokens = 0,
  });

  final String requestId;
  final int seq;
  final String upstreamId;
  final String upstreamName;
  final DateTime? startedAt;
  final int? ttfbMs;
  final int durationMs;
  final int status;
  final String? errorKind;
  final bool committed;
  final bool cooled;
  final bool retried;
  final String? retryReason;
  final int inputTokens;
  final int outputTokens;
  final int cacheReadTokens;

  factory AttemptRow.fromJson(Map<String, dynamic> json) => AttemptRow(
    requestId: _str(json['request_id']),
    seq: _int(json['seq']),
    upstreamId: _str(json['upstream_id']),
    upstreamName: _str(json['upstream_name']),
    startedAt: _time(json['started_at']),
    ttfbMs: _nullableInt(json['ttfb_ms']),
    durationMs: _int(json['duration_ms']),
    status: _int(json['status']),
    errorKind: _nullableString(json['error_kind']),
    committed: _bool(json['committed']),
    cooled: _bool(json['cooled']),
    retried: _bool(json['retried']),
    retryReason: _nullableString(json['retry_reason']),
    inputTokens: _int(json['input_tokens']),
    outputTokens: _int(json['output_tokens']),
    cacheReadTokens: _int(json['cache_read_tokens']),
  );

  Map<String, dynamic> toJson() => {
    'request_id': requestId,
    'seq': seq,
    'upstream_id': upstreamId,
    'upstream_name': upstreamName,
    'started_at': _dateText(startedAt),
    'ttfb_ms': ttfbMs,
    'duration_ms': durationMs,
    'status': status,
    'error_kind': errorKind,
    'committed': committed,
    'cooled': cooled,
    'retried': retried,
    'retry_reason': retryReason,
    'input_tokens': inputTokens,
    'output_tokens': outputTokens,
    'cache_read_tokens': cacheReadTokens,
  };
}

class TraceResource {
  const TraceResource({this.id = '', this.name = ''});

  final String id;
  final String name;

  factory TraceResource.fromJson(Map<String, dynamic> json) =>
      TraceResource(id: _str(json['id']), name: _str(json['name']));

  Map<String, dynamic> toJson() => {'id': id, 'name': name};
}

class TracePolicy {
  const TracePolicy({this.id = '', this.name = '', this.mode = ''});

  final String id;
  final String name;
  final String mode;

  factory TracePolicy.fromJson(Map<String, dynamic> json) => TracePolicy(
    id: _str(json['id']),
    name: _str(json['name']),
    mode: _str(json['mode']),
  );

  Map<String, dynamic> toJson() => {'id': id, 'name': name, 'mode': mode};
}

class TraceRetry {
  const TraceRetry({
    this.transport = false,
    this.statuses = const [],
    this.status5xx = false,
  });

  final bool transport;
  final List<int> statuses;
  final bool status5xx;

  factory TraceRetry.fromJson(Map<String, dynamic> json) => TraceRetry(
    transport: _bool(json['transport']),
    statuses: json['statuses'] is List
        ? [
            for (final value in json['statuses'] as List)
              if (value is num) value.toInt(),
          ]
        : const [],
    status5xx: _bool(json['status_5xx']),
  );

  Map<String, dynamic> toJson() => {
    'transport': transport,
    'statuses': statuses,
    'status_5xx': status5xx,
  };
}

class TraceRoute {
  const TraceRoute({
    this.downstream = const TraceResource(),
    this.policy = const TracePolicy(),
    this.retry = const TraceRetry(),
    this.maxAttempts = 0,
  });

  final TraceResource downstream;
  final TracePolicy policy;
  final TraceRetry retry;
  final int maxAttempts;

  factory TraceRoute.fromJson(Map<String, dynamic> json) => TraceRoute(
    downstream: TraceResource.fromJson(_object(json['downstream'])),
    policy: TracePolicy.fromJson(_object(json['policy'])),
    retry: TraceRetry.fromJson(_object(json['retry'])),
    maxAttempts: _int(json['max_attempts']),
  );

  Map<String, dynamic> toJson() => {
    'downstream': downstream.toJson(),
    'policy': policy.toJson(),
    'retry': retry.toJson(),
    'max_attempts': maxAttempts,
  };
}

class TraceFacts {
  const TraceFacts({
    this.protocol = '',
    this.stream = false,
    this.rawBytes = 0,
    this.estimatedInputTokens = 0,
    this.declaredOutputTokens = 0,
    this.sessionKeyFound = false,
    this.sessionKeyHash,
  });

  final String protocol;
  final bool stream;
  final int rawBytes;
  final int estimatedInputTokens;
  final int declaredOutputTokens;
  final bool sessionKeyFound;
  final String? sessionKeyHash;

  factory TraceFacts.fromJson(Map<String, dynamic> json) => TraceFacts(
    protocol: _str(json['protocol']),
    stream: _bool(json['stream']),
    rawBytes: _int(json['raw_bytes']),
    estimatedInputTokens: _int(json['estimated_input_tokens']),
    declaredOutputTokens: _int(json['declared_output_tokens']),
    sessionKeyFound: _bool(json['session_key_found']),
    sessionKeyHash: _nullableString(json['session_key_hash']),
  );

  Map<String, dynamic> toJson() => {
    'protocol': protocol,
    'stream': stream,
    'raw_bytes': rawBytes,
    'estimated_input_tokens': estimatedInputTokens,
    'declared_output_tokens': declaredOutputTokens,
    'session_key_found': sessionKeyFound,
    'session_key_hash': sessionKeyHash,
  };
}

class TraceContext {
  const TraceContext({
    this.offset = 0,
    this.offsetUsed = false,
    this.seed = 0,
    this.activeUpstreamId,
  });

  final int offset;
  final bool offsetUsed;
  final int seed;
  final String? activeUpstreamId;

  factory TraceContext.fromJson(Map<String, dynamic> json) => TraceContext(
    offset: _int(json['offset']),
    offsetUsed: _bool(json['offset_used']),
    seed: _int(json['seed']),
    activeUpstreamId: _nullableString(json['active_upstream_id']),
  );

  Map<String, dynamic> toJson() => {
    'offset': offset,
    'offset_used': offsetUsed,
    'seed': seed,
    'active_upstream_id': activeUpstreamId,
  };
}

class CandidateExplanation {
  const CandidateExplanation({
    this.score,
    this.estimatedCost,
    this.quotaUtilization,
    this.estimatedTtft,
    this.estimatedThroughput,
    this.coldStart,
    this.explore,
    this.affinityHit,
    this.weightShare,
    this.note,
  });

  final double? score;
  final double? estimatedCost;
  final double? quotaUtilization;
  final double? estimatedTtft;
  final double? estimatedThroughput;
  final bool? coldStart;
  final bool? explore;
  final bool? affinityHit;
  final double? weightShare;
  final String? note;

  factory CandidateExplanation.fromJson(Map<String, dynamic> json) =>
      CandidateExplanation(
        score: _nullableDouble(json['score']),
        estimatedCost: _nullableDouble(json['estimated_cost']),
        quotaUtilization: _nullableDouble(json['quota_utilization']),
        estimatedTtft: _nullableDouble(json['estimated_ttft']),
        estimatedThroughput: _nullableDouble(json['estimated_throughput']),
        coldStart: _nullableBool(json['cold_start']),
        explore: _nullableBool(json['explore']),
        affinityHit: _nullableBool(json['affinity_hit']),
        weightShare: _nullableDouble(json['weight_share']),
        note: _nullableString(json['note']),
      );

  Map<String, dynamic> toJson() => {
    if (score != null) 'score': score,
    if (estimatedCost != null) 'estimated_cost': estimatedCost,
    if (quotaUtilization != null) 'quota_utilization': quotaUtilization,
    if (estimatedTtft != null) 'estimated_ttft': estimatedTtft,
    if (estimatedThroughput != null)
      'estimated_throughput': estimatedThroughput,
    if (coldStart != null) 'cold_start': coldStart,
    if (explore != null) 'explore': explore,
    if (affinityHit != null) 'affinity_hit': affinityHit,
    if (weightShare != null) 'weight_share': weightShare,
    if (note != null) 'note': note,
  };
}

class CandidateTrace {
  const CandidateTrace({
    this.rank = 0,
    this.upstreamId = '',
    this.name = '',
    this.position = 0,
    this.weight = 1,
    this.inflight = 0,
    this.explain = const CandidateExplanation(),
  });

  final int rank;
  final String upstreamId;
  final String name;
  final int position;
  final int weight;
  final int inflight;
  final CandidateExplanation explain;

  factory CandidateTrace.fromJson(Map<String, dynamic> json) => CandidateTrace(
    rank: _int(json['rank']),
    upstreamId: _str(json['upstream_id']),
    name: _str(json['name']),
    position: _int(json['position']),
    weight: _intOr(json['weight'], 1),
    inflight: _int(json['inflight']),
    explain: CandidateExplanation.fromJson(_object(json['explain'])),
  );

  Map<String, dynamic> toJson() => {
    'rank': rank,
    'upstream_id': upstreamId,
    'name': name,
    'position': position,
    'weight': weight,
    'inflight': inflight,
    'explain': explain.toJson(),
  };
}

class ExcludedTrace {
  const ExcludedTrace({
    this.upstreamId = '',
    this.name = '',
    this.reason = '',
    this.coolingUntil,
    this.detail = '',
  });

  final String upstreamId;
  final String name;
  final String reason;
  final DateTime? coolingUntil;
  final String detail;

  factory ExcludedTrace.fromJson(Map<String, dynamic> json) => ExcludedTrace(
    upstreamId: _str(json['upstream_id']),
    name: _str(json['name']),
    reason: _str(json['reason']),
    coolingUntil: _time(json['cooling_until']),
    detail: _str(json['detail']),
  );

  Map<String, dynamic> toJson() => {
    'upstream_id': upstreamId,
    'name': name,
    'reason': reason,
    'cooling_until': _dateText(coolingUntil),
    if (detail.isNotEmpty) 'detail': detail,
  };
}

class FallbackTrace {
  const FallbackTrace({this.used = false, this.order, this.reason});

  final bool used;
  final String? order;
  final String? reason;

  factory FallbackTrace.fromJson(Map<String, dynamic> json) => FallbackTrace(
    used: _bool(json['used']),
    order: _nullableString(json['order']),
    reason: _nullableString(json['reason']),
  );

  Map<String, dynamic> toJson() => {
    'used': used,
    'order': order,
    'reason': reason,
  };
}

class SelectionTrace {
  const SelectionTrace({
    this.matchedRule,
    this.ruleIndex,
    this.fallback = const FallbackTrace(),
    this.sessionHit = false,
    this.candidates = const [],
    this.excluded = const [],
  });

  final String? matchedRule;
  final int? ruleIndex;
  final FallbackTrace fallback;
  final bool sessionHit;
  final List<CandidateTrace> candidates;
  final List<ExcludedTrace> excluded;

  factory SelectionTrace.fromJson(Map<String, dynamic> json) => SelectionTrace(
    matchedRule: _nullableString(json['matched_rule']),
    ruleIndex: _nullableInt(json['rule_index']),
    fallback: FallbackTrace.fromJson(_object(json['fallback'])),
    sessionHit: _bool(json['session_hit']),
    candidates: _objects(
      json['candidates'],
    ).map(CandidateTrace.fromJson).toList(),
    excluded: _objects(json['excluded']).map(ExcludedTrace.fromJson).toList(),
  );

  Map<String, dynamic> toJson() => {
    'matched_rule': matchedRule,
    'rule_index': ruleIndex,
    'fallback': fallback.toJson(),
    'session_hit': sessionHit,
    'candidates': [for (final candidate in candidates) candidate.toJson()],
    'excluded': [for (final item in excluded) item.toJson()],
  };
}

class RetryTrace {
  const RetryTrace({this.decision = '', this.reason = ''});

  final String decision;
  final String reason;

  factory RetryTrace.fromJson(Map<String, dynamic> json) => RetryTrace(
    decision: _str(json['decision']),
    reason: _str(json['reason']),
  );

  Map<String, dynamic> toJson() => {'decision': decision, 'reason': reason};
}

class AttemptOutcome {
  const AttemptOutcome({
    this.startedAt,
    this.ttfbMs,
    this.durationMs = 0,
    this.status = 0,
    this.errorKind,
    this.committed = false,
    this.cooled = false,
    this.retry = const RetryTrace(),
  });

  final DateTime? startedAt;
  final int? ttfbMs;
  final int durationMs;
  final int status;
  final String? errorKind;
  final bool committed;
  final bool cooled;
  final RetryTrace retry;

  factory AttemptOutcome.fromJson(Map<String, dynamic> json) => AttemptOutcome(
    startedAt: _time(json['started_at']),
    ttfbMs: _nullableInt(json['ttfb_ms']),
    durationMs: _int(json['duration_ms']),
    status: _int(json['status']),
    errorKind: _nullableString(json['error_kind']),
    committed: _bool(json['committed']),
    cooled: _bool(json['cooled']),
    retry: RetryTrace.fromJson(_object(json['retry'])),
  );

  Map<String, dynamic> toJson() => {
    'started_at': _dateText(startedAt),
    'ttfb_ms': ttfbMs,
    'duration_ms': durationMs,
    'status': status,
    'error_kind': errorKind,
    'committed': committed,
    'cooled': cooled,
    'retry': retry.toJson(),
  };
}

class AttemptTrace {
  const AttemptTrace({
    this.seq = 0,
    this.selection = const SelectionTrace(),
    this.chosen,
    this.outcome = const AttemptOutcome(),
  });

  final int seq;
  final SelectionTrace selection;
  final String? chosen;
  final AttemptOutcome outcome;

  factory AttemptTrace.fromJson(Map<String, dynamic> json) => AttemptTrace(
    seq: _int(json['seq']),
    selection: SelectionTrace.fromJson(_object(json['selection'])),
    chosen: _nullableString(json['chosen']),
    outcome: AttemptOutcome.fromJson(_object(json['outcome'])),
  );

  Map<String, dynamic> toJson() => {
    'seq': seq,
    'selection': selection.toJson(),
    'chosen': chosen,
    'outcome': outcome.toJson(),
  };
}

class TerminalTrace {
  const TerminalTrace({this.reason = '', this.status = 0, this.errorCode});

  final String reason;
  final int status;
  final String? errorCode;

  factory TerminalTrace.fromJson(Map<String, dynamic> json) => TerminalTrace(
    reason: _str(json['reason']),
    status: _int(json['status']),
    errorCode: _nullableString(json['error_code']),
  );

  Map<String, dynamic> toJson() => {
    'reason': reason,
    'status': status,
    'error_code': errorCode,
  };
}

class RouteTrace {
  const RouteTrace({
    this.schema = supportedSchema,
    this.truncated = false,
    this.route = const TraceRoute(),
    this.facts = const TraceFacts(),
    this.context = const TraceContext(),
    this.attempts = const [],
    this.terminal = const TerminalTrace(),
    this.raw,
  });

  static const supportedSchema = 1;

  final int schema;
  final bool truncated;
  final TraceRoute route;
  final TraceFacts facts;
  final TraceContext context;
  final List<AttemptTrace> attempts;
  final TerminalTrace terminal;

  /// 原始对象保留未知字段，供未来 schema 的降级展示与复制。
  final Map<String, dynamic>? raw;

  bool get isSupported => schema <= supportedSchema;
  bool get requiresFallback => !isSupported;

  factory RouteTrace.fromJson(Map<String, dynamic> json) => RouteTrace(
    schema: _intOr(json['schema'], supportedSchema),
    truncated: _bool(json['truncated']),
    route: TraceRoute.fromJson(_object(json['route'])),
    facts: TraceFacts.fromJson(_object(json['facts'])),
    context: TraceContext.fromJson(_object(json['context'])),
    attempts: _objects(json['attempts']).map(AttemptTrace.fromJson).toList(),
    terminal: TerminalTrace.fromJson(_object(json['terminal'])),
    raw: Map<String, dynamic>.from(json),
  );

  Map<String, dynamic> toJson() =>
      raw ??
      {
        'schema': schema,
        'truncated': truncated,
        'route': route.toJson(),
        'facts': facts.toJson(),
        'context': context.toJson(),
        'attempts': [for (final attempt in attempts) attempt.toJson()],
        'terminal': terminal.toJson(),
      };
}

class RequestLogDetail extends RequestLogSummary {
  const RequestLogDetail({
    super.id,
    super.createdAt,
    super.source,
    super.protocol,
    super.downstreamId,
    super.downstreamName,
    super.policyId,
    super.policyName,
    super.mode,
    super.upstreamId,
    super.upstreamName,
    super.attempts,
    super.status,
    super.statusClass,
    super.errorCode,
    super.errorMessage,
    super.stream,
    super.ttfbMs,
    super.durationMs,
    super.inputTokens,
    super.outputTokens,
    super.cacheReadTokens,
    this.trace = const RouteTrace(),
    this.attemptRows = const [],
    this.requestBody,
    this.responseBody,
  });

  final RouteTrace trace;
  final List<AttemptRow> attemptRows;
  final Map<String, dynamic>? requestBody;
  final String? responseBody;

  factory RequestLogDetail.fromJson(Map<String, dynamic> json) {
    final summary = RequestLogSummary.fromJson(json);
    final trace = RouteTrace.fromJson(_object(json['trace']));
    final attemptRows = _objects(
      json['attempts'],
    ).map(AttemptRow.fromJson).toList();
    return RequestLogDetail(
      id: summary.id,
      createdAt: summary.createdAt,
      source: summary.source,
      protocol: summary.protocol,
      downstreamId: summary.downstreamId,
      downstreamName: summary.downstreamName,
      policyId: summary.policyId,
      policyName: summary.policyName,
      mode: summary.mode,
      upstreamId: summary.upstreamId,
      upstreamName: summary.upstreamName,
      attempts: summary.attempts > 0 ? summary.attempts : trace.attempts.length,
      status: summary.status,
      statusClass: summary.statusClass,
      errorCode: summary.errorCode,
      errorMessage: summary.errorMessage,
      stream: summary.stream,
      ttfbMs: summary.ttfbMs,
      durationMs: summary.durationMs,
      inputTokens: summary.inputTokens,
      outputTokens: summary.outputTokens,
      cacheReadTokens: summary.cacheReadTokens,
      trace: trace,
      attemptRows: attemptRows,
      requestBody: _nullableObject(json['request_body']),
      responseBody: _nullableString(json['response_body']),
    );
  }

  @override
  Map<String, dynamic> toJson() => {
    ...super.toJson(),
    'trace': trace.toJson(),
    'attempts': [for (final attempt in attemptRows) attempt.toJson()],
    'request_body': requestBody,
    'response_body': responseBody,
  };
}

class RequestLogPage {
  const RequestLogPage({this.items = const [], this.nextCursor});

  final List<RequestLogSummary> items;
  final String? nextCursor;

  factory RequestLogPage.fromJson(Map<String, dynamic> json) => RequestLogPage(
    items: _objects(json['items']).map(RequestLogSummary.fromJson).toList(),
    nextCursor: _nullableString(json['next_cursor']),
  );

  Map<String, dynamic> toJson() => {
    'items': [for (final item in items) item.toJson()],
    'next_cursor': nextCursor,
  };
}

class ServiceLogEntry {
  const ServiceLogEntry({
    this.seq = 0,
    this.time,
    this.level = '',
    this.source = '',
    this.message = '',
    this.attrs = const {},
  });

  final int seq;
  final DateTime? time;
  final String level;
  final String source;
  final String message;
  final Map<String, dynamic> attrs;

  factory ServiceLogEntry.fromJson(Map<String, dynamic> json) =>
      ServiceLogEntry(
        seq: _int(json['seq']),
        time: _time(json['time']),
        level: _str(json['level']),
        source: _str(json['source']),
        message: _str(json['message']),
        attrs: _object(json['attrs']),
      );

  Map<String, dynamic> toJson() => {
    'seq': seq,
    'time': _dateText(time),
    'level': level,
    'source': source,
    'message': message,
    'attrs': attrs,
  };
}

class ServiceLogBatch {
  const ServiceLogBatch({
    this.entries = const [],
    this.next = 0,
    this.reset = false,
  });

  final List<ServiceLogEntry> entries;
  final int next;
  final bool reset;

  factory ServiceLogBatch.fromJson(Map<String, dynamic> json) =>
      ServiceLogBatch(
        entries: _objects(
          json['entries'],
        ).map(ServiceLogEntry.fromJson).toList(),
        next: _int(json['next']),
        reset: _bool(json['reset']),
      );

  Map<String, dynamic> toJson() => {
    'entries': [for (final entry in entries) entry.toJson()],
    'next': next,
    'reset': reset,
  };
}

class UsageSummary {
  const UsageSummary({
    this.totalTokens = 0,
    this.requests = 0,
    this.successRate,
    this.inputTokens = 0,
    this.outputTokens = 0,
    this.cacheReadTokens = 0,
    this.cacheHitRate,
    this.avgTtfbMs,
    this.retryRate,
  });

  final int totalTokens;
  final int requests;
  final double? successRate;
  final int inputTokens;
  final int outputTokens;
  final int cacheReadTokens;
  final double? cacheHitRate;
  final double? avgTtfbMs;
  final double? retryRate;

  factory UsageSummary.fromJson(Map<String, dynamic> json) => UsageSummary(
    totalTokens: _int(json['total_tokens']),
    requests: _int(json['requests']),
    successRate: _nullableDouble(json['success_rate']),
    inputTokens: _int(json['input_tokens']),
    outputTokens: _int(json['output_tokens']),
    cacheReadTokens: _int(json['cache_read_tokens']),
    cacheHitRate: _nullableDouble(json['cache_hit_rate']),
    avgTtfbMs: _nullableDouble(json['avg_ttfb_ms']),
    retryRate: _nullableDouble(json['retry_rate']),
  );

  Map<String, dynamic> toJson() => {
    'total_tokens': totalTokens,
    'requests': requests,
    'success_rate': successRate,
    'input_tokens': inputTokens,
    'output_tokens': outputTokens,
    'cache_read_tokens': cacheReadTokens,
    'cache_hit_rate': cacheHitRate,
    'avg_ttfb_ms': avgTtfbMs,
    'retry_rate': retryRate,
  };
}

class TrendPoint {
  const TrendPoint({
    this.time,
    this.requests = 0,
    this.inputTokens = 0,
    this.outputTokens = 0,
    this.cacheReadTokens = 0,
    this.errors = 0,
  });

  final DateTime? time;
  final int requests;
  final int inputTokens;
  final int outputTokens;
  final int cacheReadTokens;
  final int errors;

  DateTime? get t => time;
  int get totalTokens => inputTokens + outputTokens + cacheReadTokens;

  factory TrendPoint.fromJson(Map<String, dynamic> json) => TrendPoint(
    time: _time(json['t']),
    requests: _int(json['requests']),
    inputTokens: _int(json['input_tokens']),
    outputTokens: _int(json['output_tokens']),
    cacheReadTokens: _int(json['cache_read_tokens']),
    errors: _int(json['errors']),
  );

  Map<String, dynamic> toJson() => {
    't': _dateText(time),
    'requests': requests,
    'input_tokens': inputTokens,
    'output_tokens': outputTokens,
    'cache_read_tokens': cacheReadTokens,
    'errors': errors,
  };
}

class UsageTrend {
  const UsageTrend({this.bucket = '', this.points = const []});

  final String bucket;
  final List<TrendPoint> points;

  factory UsageTrend.fromJson(Map<String, dynamic> json) => UsageTrend(
    bucket: _str(json['bucket']),
    points: _objects(json['points']).map(TrendPoint.fromJson).toList(),
  );

  Map<String, dynamic> toJson() => {
    'bucket': bucket,
    'points': [for (final point in points) point.toJson()],
  };
}

class BreakdownRow {
  const BreakdownRow({
    this.id = '',
    this.name = '',
    this.requests = 0,
    this.successRate,
    this.inputTokens = 0,
    this.outputTokens = 0,
    this.cacheReadTokens = 0,
    this.avgDurationMs,
  });

  final String id;
  final String name;
  final int requests;
  final double? successRate;
  final int inputTokens;
  final int outputTokens;
  final int cacheReadTokens;
  final double? avgDurationMs;

  factory BreakdownRow.fromJson(Map<String, dynamic> json) => BreakdownRow(
    id: _str(json['id']),
    name: _str(json['name']),
    requests: _int(json['requests']),
    successRate: _nullableDouble(json['success_rate']),
    inputTokens: _int(json['input_tokens']),
    outputTokens: _int(json['output_tokens']),
    cacheReadTokens: _int(json['cache_read_tokens']),
    avgDurationMs: _nullableDouble(json['avg_duration_ms']),
  );

  Map<String, dynamic> toJson() => {
    'id': id,
    'name': name,
    'requests': requests,
    'success_rate': successRate,
    'input_tokens': inputTokens,
    'output_tokens': outputTokens,
    'cache_read_tokens': cacheReadTokens,
    'avg_duration_ms': avgDurationMs,
  };
}

class UsageBreakdown {
  const UsageBreakdown({this.by = '', this.rows = const []});

  final String by;
  final List<BreakdownRow> rows;

  factory UsageBreakdown.fromJson(Map<String, dynamic> json) => UsageBreakdown(
    by: _str(json['by']),
    rows: _objects(json['rows']).map(BreakdownRow.fromJson).toList(),
  );

  Map<String, dynamic> toJson() => {
    'by': by,
    'rows': [for (final row in rows) row.toJson()],
  };
}

class ChatSession {
  const ChatSession({
    this.id = '',
    this.title = '',
    this.downstreamId,
    this.protocol = '',
    this.createdAt,
    this.updatedAt,
  });

  final String id;
  final String title;
  final String? downstreamId;
  final String protocol;
  final DateTime? createdAt;
  final DateTime? updatedAt;

  factory ChatSession.fromJson(Map<String, dynamic> json) => ChatSession(
    id: _str(json['id']),
    title: _str(json['title']),
    downstreamId: _nullableString(json['downstream_id']),
    protocol: _str(json['protocol']),
    createdAt: _time(json['created_at']),
    updatedAt: _time(json['updated_at']),
  );

  Map<String, dynamic> toJson() => {
    'id': id,
    'title': title,
    'downstream_id': downstreamId,
    'protocol': protocol,
    'created_at': _dateText(createdAt),
    'updated_at': _dateText(updatedAt),
  };
}

/// 管理端对话图片附件：data 为不含 Data URL 前缀的 base64。
class ChatAttachment {
  const ChatAttachment({this.mime = '', this.data = ''});

  final String mime;
  final String data;

  factory ChatAttachment.fromJson(Map<String, dynamic> json) =>
      ChatAttachment(mime: _str(json['mime']), data: _str(json['data']));

  Map<String, dynamic> toJson() => {'mime': mime, 'data': data};

  ChatAttachment copyWith({String? mime, String? data}) =>
      ChatAttachment(mime: mime ?? this.mime, data: data ?? this.data);

  @override
  bool operator ==(Object other) =>
      other is ChatAttachment && other.mime == mime && other.data == data;

  @override
  int get hashCode => Object.hash(mime, data);
}

List<ChatAttachment> _chatAttachments(Object? raw) {
  if (raw is! List) return const [];
  return [
    for (final item in raw)
      if (item is Map) ChatAttachment.fromJson(_object(item)),
  ];
}

class ChatMessage {
  const ChatMessage({
    this.id = 0,
    this.sessionId = '',
    this.role = '',
    this.content = '',
    this.attachments = const [],
    this.requestId,
    this.meta = const {},
    this.createdAt,
  });

  final int id;
  final String sessionId;
  final String role;
  final String content;
  final List<ChatAttachment> attachments;
  final String? requestId;
  final Map<String, dynamic> meta;
  final DateTime? createdAt;

  String? get upstreamName => _nullableString(meta['upstream_name']);
  int? get durationMs => _nullableInt(meta['duration_ms']);
  int? get inputTokens => _nullableInt(meta['input_tokens']);
  int? get outputTokens => _nullableInt(meta['output_tokens']);
  int? get cacheReadTokens => _nullableInt(meta['cache_read_tokens']);

  factory ChatMessage.fromJson(Map<String, dynamic> json) => ChatMessage(
    id: _int(json['id']),
    sessionId: _str(json['session_id']),
    role: _str(json['role']),
    content: _str(json['content']),
    attachments: _chatAttachments(json['attachments']),
    requestId: _nullableString(json['request_id']),
    meta: _object(json['meta']),
    createdAt: _time(json['created_at']),
  );

  Map<String, dynamic> toJson() => {
    'id': id,
    'session_id': sessionId,
    'role': role,
    'content': content,
    'attachments': [for (final item in attachments) item.toJson()],
    'request_id': requestId,
    'meta': meta,
    'created_at': _dateText(createdAt),
  };
}

class UpstreamConnectivityResult {
  const UpstreamConnectivityResult({
    required this.ok,
    required this.statusCode,
    required this.latencyMs,
    required this.error,
  });

  final bool ok;
  final int statusCode;
  final int latencyMs;
  final String error;

  factory UpstreamConnectivityResult.fromJson(Map<String, dynamic> json) =>
      UpstreamConnectivityResult(
        ok: json['ok'] as bool? ?? false,
        statusCode: (json['status_code'] as num?)?.toInt() ?? 0,
        latencyMs: (json['latency_ms'] as num?)?.toInt() ?? 0,
        error: json['error'] as String? ?? '',
      );
}
