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
  final billingSecs = policy.billingCooldownSeconds ?? 1800;
  final rateLimitSecs = policy.rateLimitCooldownSeconds ?? 0;
  final secondPass = policy.allowSecondPass ?? true;
  return [
    if (limits.isNotEmpty) '分类上限：${limits.join('、')}' else '分类上限：不限',
    backoffText,
    respectText,
    billingSecs == 0 ? '欠费冷却已关闭' : '欠费冷却 ${billingSecs}s',
    if (rateLimitSecs > 0) '429 最小冷却 ${rateLimitSecs}s' else '429 最小冷却 0s',
    secondPass ? '二轮重试开启' : '二轮重试关闭',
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

bool isClientPassthroughStatus(int status, String statusClass) =>
    status >= 400 &&
    status < 500 &&
    status != 401 &&
    status != 403 &&
    status != 429 &&
    statusClass != 'rejected' &&
    statusClass != 'upstream_error';

String clientErrorSemanticLabelZh(int status, {String? errorCode}) {
  final code = (errorCode ?? '').trim();
  if (status == 400 || status == 422) {
    if (code == 'invalid_request') return '请求参数非法';
  }
  return switch (status) {
    400 => '请求参数/格式错误',
    404 => '模型或接口路径不存在',
    408 => '请求处理超时',
    409 => '请求状态冲突',
    413 => '请求体过大',
    422 => '参数语义校验未通过',
    431 => '请求头过大',
    451 => '合规原因不可用',
    499 => '客户端主动断开',
    _ when status >= 400 && status < 500 => '客户端请求错误',
    _ => '非客户端透传错误',
  };
}

String clientErrorExplanationZh(int status, {String? errorCode}) {
  if (status == 401 || status == 403) {
    return '鉴权/权限类错误（HTTP $status）：若来自网关鉴权或限速门控，不会请求上游；若来自上游 401/403，按权限冷却规则独立判断（达到阈值才短暂冷却），凭证问题请检查上游 API Key 或权限配置。';
  }
  if (status == 429) {
    return '限流响应（HTTP 429）：下游主动限速（rate_limit_exceeded）发生在选路前，不推游标、不请求上游；上游 429 按重试策略与配额窗口处理。请结合错误码区分来源。';
  }
  final specific = switch (status) {
    400 || 422 =>
      '多由请求参数组合、消息格式或该上游特定参数限制引起；同协议不同上游的限制可能不同，但当前策略对普通 4xx 不切换重试。请检查请求体、模型参数与目标上游支持的参数范围。',
    404 => '目标模型名或端点在该上游不存在，请核对上游「原生模型」配置与所选协议是否匹配。',
    408 => '上游在超时窗口内未完成处理返回超时；可稍后重试或检查上游负载，网关不会因此冷却该上游。',
    409 => '请求与上游当前状态冲突（如并发会话或版本状态冲突），请调整请求后重发。',
    413 => '请求体超过上游大小限制，请缩减消息历史、附件或单次输入规模。',
    431 => '请求头总大小超过上游限制，请精简自定义请求头。',
    451 => '上游因法律或内容合规策略拒绝该请求，请调整请求内容。',
    499 => '客户端在上游返回前主动断开连接，网关已终止该请求处理。',
    _ => '上游返回客户端错误状态（HTTP $status），请结合请求体与上游错误信息排查。',
  };
  return '$specific 网关已将上游响应原样透传给客户端，未切换其他上游重试、未冷却上游、未惩罚失败率（仅记录已发生用量）。';
}

String protocolLabelZh(String protocol) => protocolLabel(protocol);

String ruleTraceSourceLabelZh(String source) => switch (source.trim()) {
  'protocol' => '协议',
  'stream' => '流式标识',
  'text' => '请求文本',
  'header' => '请求头',
  'body' => '请求体字段',
  'hour' => '小时',
  'weekday' => '星期',
  'time' => '时段',
  'output_tokens' => '输出 token 上限',
  'message_count' => '消息条数',
  final other => other,
};

String ruleConditionOpLabelZh(String op) => switch (op.trim()) {
  'exists' => '存在',
  'eq' => '等于',
  'neq' => '不等于',
  'in' => '属于',
  'contains' => '包含',
  'prefix' => '前缀为',
  'suffix' => '后缀为',
  'gt' => '大于',
  'gte' => '大于等于',
  'lt' => '小于',
  'lte' => '小于等于',
  'regex' => '正则匹配',
  final other => other,
};

String ruleConditionReasonLabelZh(String reason) => switch (reason.trim()) {
  'exists_present' => '值存在，存在性检查通过',
  'matched' => '条件比较成立',
  'comparison_false' => '值存在但比较不成立',
  'value_missing' => '值不存在（除 exists 外均不命中，含不等于）',
  'eval_error' => '条件求值异常，按不命中处理',
  '' => '—',
  final other => other,
};

String ruleTraceOutcomeLabelZh(String outcome) => switch (outcome.trim()) {
  'matched' => '直接命中',
  'empty_fallback' => '滤空后触发后备',
  'empty_skipped' => '命中但滤空，已跳过',
  'condition_not_met' => '条件未满足',
  'percent_not_met' => '灰度抽样未中',
  'not_reached' => '未轮到（前序规则已截断）',
  final other => other,
};
