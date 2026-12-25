import '../models.dart';

export '../models.dart'
    show exclusionReasonLabel, policyModeLabel, protocolLabel;

/// 调度模式中文名，与 `models.dart` 的 `policyModeLabel` 保持一致。
String policyModeLabelZh(String mode) => policyModeLabel(mode);

String retryConditionCategoryLabel(String category) => switch (category) {
  'rate_limit' => '限流 429',
  'auth' => '认证 401/403',
  'server_error' => '服务端 5xx',
  'transport' => '传输错误',
  'timeout' => '超时 408',
  _ => category,
};

String retryPolicySummaryLabel(RetryPolicyConfig policy) {
  final limits = [
    for (final entry in policy.perConditionMaxRetries.entries)
      '${retryConditionCategoryLabel(entry.key)} ≤ ${entry.value} 次',
  ];
  final backoff = policy.backoff;
  final backoffText = backoff != null
      ? '指数退避 ${backoff.initialMs}ms × ${backoff.multiplier}（上限 ${backoff.maxMs}ms，抖动 ${(backoff.jitterRatio * 100).round()}%）'
      : '沿用线性切换退避';
  final respect = policy.respectRetryAfter ?? true;
  final respectText = respect
      ? '尊重 Retry-After（单次等待 ≤ ${policy.maxWaitMs}ms，401/403 零退避）'
      : '不等待 Retry-After（单次等待 ≤ ${policy.maxWaitMs}ms）';
  return [
    if (limits.isNotEmpty) '分类上限：${limits.join('、')}' else '分类上限：不限',
    backoffText,
    respectText,
  ].join('；');
}

/// 触发后备排序的原因链（后端用 ` -> ` 连接多段英文 code）。
String fallbackReasonLabelZh(String? reason) {
  if (reason == null || reason.trim().isEmpty) return '';
  const map = {
    'rule_unmatched': '未命中路由规则',
    'rule_empty_candidates': '规则命中但无可用成员',
    'session_key_not_found': '未找到会话键',
  };
  return reason
      .split(' -> ')
      .map((part) {
        final key = part.trim();
        return map[key] ?? key;
      })
      .join(' → ');
}

/// 单次尝试触发重试/切换的原因中文标签。
String retryReasonLabelZh(String? reason) {
  if (reason == null || reason.trim().isEmpty) return '—';
  final trimmed = reason.trim();
  final statusMatch = RegExp(r'^status_(\d{3})$').firstMatch(trimmed);
  if (statusMatch != null) return 'HTTP ${statusMatch.group(1)} 切换';
  return switch (trimmed) {
    'transport' => '传输错误切换',
    'status_5xx' => 'HTTP 5xx 切换',
    'status_429' => 'HTTP 429 切换',
    'committed' => '响应已提交不可切换',
    'client_canceled' => '客户端已取消',
    'not_retryable' => '未命中重试条件',
    'condition_max_retries' => '已达该类错误的重试次数上限',
    'max_attempts' => '已达最大尝试次数',
    'no_candidates' => '无剩余可用上游',
    'success' => '请求成功',
    'response_interrupted' => '上游断流（响应中断）',
    'stream_idle_timeout' => '流空闲超时',
    'retry' => '按策略重试切换',
    'no_retry' => '不重试',
    _ => trimmed,
  };
}

/// 重试决策（`RetryTrace.decision`）中文标签。
String retryDecisionLabelZh(String? decision) => switch (decision?.trim()) {
  'retry' => '切换上游',
  'stop' || 'no_retry' => '停止重试',
  'abort' => '终止',
  null || '' => '—',
  final other => other,
};

String affinityKeySourceLabelZh(String? source) => switch (source?.trim()) {
  'explicit' => '显式会话键',
  'default' => '默认会话字段',
  'prefix_hash' => 'Prompt 前缀哈希',
  null || '' || 'none' => '无会话键',
  final other => other,
};

String affinityPinStatusLabelZh({
  required bool pinEnabled,
  required bool pinHit,
}) => !pinEnabled
    ? '未开启 pin'
    : pinHit
    ? '固定命中 pin'
    : '开启 pin，未命中（按哈希分配）';

String terminalReasonLabelZh(String reason) => switch (reason.trim()) {
  'completed' => '正常完成',
  'no_candidates' => '无可用候选',
  'all_excluded' => '候选全部被排除',
  'max_attempts' => '达到最大尝试次数',
  'client_canceled' => '客户端取消',
  'rejected' => '请求被拒绝/限速',
  'invalid_request' => '请求参数非法',
  'internal' => '内部错误',
  'upstream_error' => '上游错误（含断流）',
  _ => reason,
};

String errorCodeLabelZh(String? code) {
  if (code == null || code.trim().isEmpty) return '';
  return switch (code.trim()) {
    'response_interrupted' => '上游断流（响应中断）',
    'stream_idle_timeout' => '流空闲超时',
    'rate_limit_exceeded' => '触发下游限速',
    'no_available_upstream' => '无可用上游',
    'capability_unsupported' => '模型/协议能力不支持',
    'invalid_request' => '请求参数非法',
    'unauthorized' => '鉴权失败',
    'forbidden' => '权限不足',
    final other => other,
  };
}

String statusClassLabelZh(String statusClass) => switch (statusClass.trim()) {
  'success' => '成功',
  'client_error' => '客户端错误',
  'upstream_error' => '上游异常',
  'rejected' => '已拒绝',
  'canceled' => '已取消',
  _ => '',
};

String protocolLabelZh(String protocol) => protocolLabel(protocol);
