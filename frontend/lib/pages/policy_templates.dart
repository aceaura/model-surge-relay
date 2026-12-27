import 'dart:math' as math;

import '../models.dart';

/// 策略表单的场景预设模板：只在本地展开为现有 mode + config，
/// 不引入新运行时 mode、不落库模板名、不自动保存、不改动已选成员与顺序。
class PolicyTemplate {
  const PolicyTemplate({
    required this.id,
    required this.name,
    required this.scenario,
    required this.mode,
    required this.maxAttemptsCap,
    required this.retryBackoffMs,
    required this.retryOn,
    required this.description,
    required this.memberAdvice,
    this.adaptive,
    this.affinity,
    this.useCostDefaults = false,
  });

  final String id;
  final String name;
  final String scenario;
  final String mode;

  /// null 表示 max_attempts=0（全部有效候选）；非 null 表示 min(cap, 成员数)，
  /// 成员为空时取 cap，避免 0 被误读成「只尝试 0 次」。
  final int? maxAttemptsCap;
  final int retryBackoffMs;
  final List<String> retryOn;
  final String description;
  final String memberAdvice;
  final AdaptiveConfig? adaptive;
  final AffinityConfig? affinity;
  final bool useCostDefaults;

  int resolveMaxAttempts(int memberCount) {
    final cap = maxAttemptsCap;
    if (cap == null) return 0;
    if (memberCount <= 0) return cap;
    return math.min(cap, memberCount);
  }

  String get retrySummary {
    final labels = [
      for (final condition in retryConditions)
        if (retryOn.contains(condition)) retryConditionShortLabel(condition),
    ];
    final excluded = [
      for (final condition in retryConditions)
        if (!retryOn.contains(condition))
          retryConditionShortLabel(condition),
    ];
    final has401 = retryOn.contains('status_401');
    final has403 = retryOn.contains('status_403');
    final authNote = has401 || has403
        ? '包含 ${[if (has401) '401', if (has403) '403'].join('/')}（请注意坏凭证可能触发重试）'
        : '不含 401/403';
    return '切换条件：${labels.join('、')}（$authNote；未勾选 ${excluded.join('、')}）';
  }
}

String retryConditionShortLabel(String condition) => switch (condition) {
  'transport' => '传输错误',
  'status_401' => 'HTTP 401',
  'status_403' => 'HTTP 403',
  'status_408' => 'HTTP 408',
  'status_429' => 'HTTP 429',
  'status_5xx' => 'HTTP 5xx',
  _ => condition,
};

const defaultTemplateRetryOn = <String>[
  'transport',
  'status_429',
  'status_5xx',
];

const policyTemplates = <PolicyTemplate>[
  PolicyTemplate(
    id: 'ha_failover',
    name: '高可用主备',
    scenario: '主节点优先，故障依次切换',
    mode: 'failover',
    maxAttemptsCap: 3,
    retryBackoffMs: 200,
    retryOn: defaultTemplateRetryOn,
    description:
        '严格按成员顺序优先主节点，失败后依次切换；最大尝试次数取 min(3, 成员数)（成员为空时填 3），'
        '切换退避 200ms 线性递增。401/403 默认不重试，避免坏凭证放大请求量。',
    memberAdvice: '成员顺序建议：把最稳定、质量最高的主上游放第 1 位，其余按可靠性依次后排（模板不会替你重排已选成员）。',
  ),
  PolicyTemplate(
    id: 'sticky_ha',
    name: '会话粘滞高可用',
    scenario: '跨实例钉住当前可用上游',
    mode: 'sticky_failover',
    maxAttemptsCap: 3,
    retryBackoffMs: 200,
    retryOn: defaultTemplateRetryOn,
    description:
        '跨实例共享当前可用上游 pin，仅失败时切换且不自动回切，减少上游缓存抖动；最大尝试次数取 min(3, 成员数)，'
        '退避 200ms。如需严格固定主备优先级，请改用「高可用主备」。',
    memberAdvice: '成员顺序建议：第 1 位放希望首次优先命中的上游；钉住后顺序仅作为环绕切换起点。',
  ),
  PolicyTemplate(
    id: 'latency_adaptive',
    name: '延迟自适应优选',
    scenario: '按近期时延与成功率动态选优',
    mode: 'adaptive',
    maxAttemptsCap: null,
    retryBackoffMs: 0,
    retryOn: defaultTemplateRetryOn,
    adaptive: AdaptiveConfig(
      minSamples: 3,
      exploreEvery: 20,
      defaultOutputTokens: 1024,
      halfLifeSeconds: 300,
    ),
    description:
        '以近期成功率、TTFT 与吞吐估算完成时间并排序，每 20 次请求保留一次冷候选探索，成功率半衰期 300s；'
        '最大尝试次数 0（全部有效候选），失败立即切换。适合上游性能随时间波动的场景。',
    memberAdvice: '成员顺序建议：冷启动阶段排序与成员顺序无关，可先按预估质量排列便于阅读。',
  ),
  PolicyTemplate(
    id: 'quota_balanced',
    name: '配额均衡',
    scenario: '优先分配剩余配额充足的上游',
    mode: 'quota_aware',
    maxAttemptsCap: 3,
    retryBackoffMs: 200,
    retryOn: defaultTemplateRetryOn,
    description:
        '优先把流量分给剩余分钟/日配额充足的上游，已耗尽配额的成员会被排除；最大尝试次数取 min(3, 成员数)，退避 200ms。'
        '限额需在各 Upstream 上配置（限额为 0 表示该项不限额，按网关观测配额口径计算，非厂商账单余额）。',
    memberAdvice: '成员顺序建议：配额耗尽前的同分候选按成员顺序排列，可把主力上游放前面。',
  ),
  PolicyTemplate(
    id: 'cost_first',
    name: '成本优先',
    scenario: '按声明单价估算成本从低到高',
    mode: 'cost_first',
    maxAttemptsCap: null,
    retryBackoffMs: 200,
    retryOn: defaultTemplateRetryOn,
    useCostDefaults: true,
    description:
        '按声明单价估算输入、预期输出与缓存读取成本，低价优先；最大尝试次数 0（全部有效候选），退避 200ms。'
        '需在各 Upstream 的 routing.pricing 配置声明价（缓存读取价 0 回退输入价）；成本为本网关估算而非厂商账单，多币种不混算总额。',
    memberAdvice: '成员顺序建议：成本相同时按成员顺序优先；未配置价格的成员排在末尾。',
  ),
  PolicyTemplate(
    id: 'session_cache_affinity',
    name: '会话缓存亲和',
    scenario: '同一会话固定上游命中上下文缓存',
    mode: 'session_affinity',
    maxAttemptsCap: 3,
    retryBackoffMs: 0,
    retryOn: defaultTemplateRetryOn,
    affinity: AffinityConfig(
      headers: ['x-session-id'],
      bodyPaths: [],
      fallback: 'round_robin',
    ),
    description:
        '按 x-session-id 请求头计算一致性哈希固定首选，命中上下文缓存；会话头缺失时回退轮询，目标冷却或失败时正常切换，'
        '绝不因亲和放弃故障切换。最大尝试次数取 min(3, 成员数)，退避 0ms。',
    memberAdvice: '成员顺序建议：哈希分桶与成员顺序无关，会话头缺失走轮询时成员顺序即轮询顺序。',
  ),
];

PolicyTemplate? policyTemplateById(String? id) {
  if (id == null) return null;
  for (final template in policyTemplates) {
    if (template.id == id) return template;
  }
  return null;
}
