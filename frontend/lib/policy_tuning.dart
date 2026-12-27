import 'models.dart';

/// 建议器最小成员尝试样本量（窗口内）。
const int kTuningMinAttempts = 10;

/// 首选提速判定：候选平均尝试耗时不高于首选的 70%（低 ≥30%）。
const double kTuningLatencyRatio = 0.7;

/// 成功率显著偏低判定：低于参照最高成功率 ≥10 个百分点（0.10 比例）。
const double kTuningSuccessDrop = 0.10;

/// 单条确定性调参建议。targetUpstreams 非空表示可生成预填草稿（仍需人工保存），
/// 为空表示仅人工核查建议（不提供自动改配置入口）。
class PolicyTuningAdvice {
  const PolicyTuningAdvice({
    required this.id,
    required this.policyId,
    required this.policyName,
    required this.kind,
    required this.title,
    required this.evidenceLines,
    required this.actionLines,
    required this.baseUpdatedAt,
    this.targetUpstreams,
    this.cooldownReason = '',
  });

  final String id;
  final String policyId;
  final String policyName;
  final String kind;
  final String title;
  final List<String> evidenceLines;
  final List<String> actionLines;
  final DateTime? baseUpdatedAt;
  final List<PolicyUpstreamBinding>? targetUpstreams;
  final String cooldownReason;

  bool get actionable => targetUpstreams != null;
}

bool _orderPriorityMode(String mode) =>
    mode == 'failover' || mode == 'sticky_failover';

bool _weightedMode(String mode) =>
    mode == 'weighted_random' || mode == 'weighted_round_robin';

String _pct(double? value) =>
    value == null ? '—' : '${(value * 100).toStringAsFixed(1)}%';

String _ms(double? value) =>
    value == null ? '—' : '${value.toStringAsFixed(1)} ms';

List<PolicyUpstreamBinding> _reindex(List<PolicyUpstreamBinding> items) => [
  for (var i = 0; i < items.length; i++)
    PolicyUpstreamBinding(
      upstreamId: items[i].upstreamId,
      upstream: items[i].upstream,
      enabled: items[i].enabled,
      weight: items[i].weight,
      position: i,
    ),
];

List<PolicyUpstreamBinding> _swapReindexed(
  List<PolicyUpstreamBinding> source,
  int i,
  int j,
) {
  final copy = List<PolicyUpstreamBinding>.of(source);
  final tmp = copy[i];
  copy[i] = copy[j];
  copy[j] = tmp;
  return _reindex(copy);
}

/// 基于窗口聚合统计与当前实时运行态生成纯确定性调参建议。
///
/// 不读取时钟、不发请求、不写状态；相同输入恒产生相同顺序的相同输出。
/// 每张建议卡独立基于当前已保存成员列表计算，一次只应用一条。
List<PolicyTuningAdvice> buildPolicyTuningAdvice({
  required Policy policy,
  required List<BreakdownRow> upstreamRows,
  List<PolicyComparisonRow> comparisons = const [],
  List<RuntimeState> runtimeStates = const [],
  String windowLabel = '所选窗口',
}) {
  if (!policy.enabled) return const [];

  final byUpstream = <String, BreakdownRow>{};
  for (final row in upstreamRows) {
    if (row.id.isNotEmpty && !byUpstream.containsKey(row.id)) {
      byUpstream[row.id] = row;
    }
  }

  final enabledMembers = [
    for (final b in policy.upstreams)
      if (b.enabled) b,
  ];
  final advice = <PolicyTuningAdvice>[];

  // R1：当前首选与第 2 启用成员对比，后者窗口平均尝试耗时低 ≥30% 且成功率不更低 → 上移一位。
  if (_orderPriorityMode(policy.mode) && enabledMembers.length >= 2) {
    final first = enabledMembers[0];
    final second = enabledMembers[1];
    final firstRow = byUpstream[first.upstreamId];
    final secondRow = byUpstream[second.upstreamId];
    final firstAvg = firstRow?.avgDurationMs;
    final secondAvg = secondRow?.avgDurationMs;
    final firstRate = firstRow?.successRate;
    final secondRate = secondRow?.successRate;
    if (firstRow != null &&
        secondRow != null &&
        firstRow.requests >= kTuningMinAttempts &&
        secondRow.requests >= kTuningMinAttempts &&
        firstAvg != null &&
        secondAvg != null &&
        firstAvg > 0 &&
        firstRate != null &&
        secondRate != null &&
        secondAvg <= firstAvg * kTuningLatencyRatio + 1e-6 &&
        secondRate >= firstRate) {
      final i0 = policy.upstreams.indexOf(first);
      final i1 = policy.upstreams.indexOf(second);
      final firstName = first.upstream.name;
      final secondName = second.upstream.name;
      final dropPercent = (firstAvg - secondAvg) / firstAvg * 100;
      advice.add(
        PolicyTuningAdvice(
          id: 'promote:${policy.id}:${second.upstreamId}',
          policyId: policy.id,
          policyName: policy.name,
          kind: 'promote_faster',
          title: '建议将「$secondName」上移一位作为首选',
          evidenceLines: [
            '窗口 $windowLabel：「$secondName」平均尝试耗时 ${_ms(secondAvg)}，比当前首选「$firstName」（${_ms(firstAvg)}）低 ${dropPercent.toStringAsFixed(1)}%（判定线 ≥30%）',
            '尝试样本：「$secondName」${secondRow.requests} 次 / 成功率 ${_pct(secondRate)}；首选「$firstName」${firstRow.requests} 次 / 成功率 ${_pct(firstRate)}（成功率不更低才触发）',
          ],
          actionLines: [
            '草稿变更：交换「$secondName」与「$firstName」的成员位置（B 上移一位、原首选下移一位），其余成员顺序与调度参数不变',
          ],
          baseUpdatedAt: policy.updatedAt,
          targetUpstreams: _swapReindexed(policy.upstreams, i0, i1),
        ),
      );
    }
  }

  // R2：成员尝试成功率比同组合格最佳兄弟低 ≥10 个百分点 → 按模式给确定草稿或人工核查建议。
  for (final member in enabledMembers) {
    final row = byUpstream[member.upstreamId];
    if (row == null ||
        row.requests < kTuningMinAttempts ||
        row.successRate == null) {
      continue;
    }
    PolicyUpstreamBinding? bestPeer;
    double? bestPeerRate;
    for (final peer in enabledMembers) {
      if (peer.upstreamId == member.upstreamId) continue;
      final peerRow = byUpstream[peer.upstreamId];
      final peerRate = peerRow?.successRate;
      if (peerRow == null ||
          peerRow.requests < kTuningMinAttempts ||
          peerRate == null) {
        continue;
      }
      if (bestPeerRate == null || peerRate > bestPeerRate) {
        bestPeer = peer;
        bestPeerRate = peerRate;
      }
    }
    if (bestPeer == null || bestPeerRate == null) continue;
    final drop = bestPeerRate - row.successRate!;
    if (drop < kTuningSuccessDrop - 1e-9) continue;

    final memberName = member.upstream.name;
    final peerName = bestPeer.upstream.name;
    final evidence = [
      '窗口 $windowLabel：「$memberName」尝试 ${row.requests} 次、成功率 ${_pct(row.successRate)}；同组合格最佳兄弟「$peerName」（${byUpstream[bestPeer.upstreamId]!.requests} 次）成功率 ${_pct(bestPeerRate)}，低 ${(drop * 100).toStringAsFixed(1)} 个百分点（判定线 ≥10 个百分点）',
    ];
    List<PolicyUpstreamBinding>? target;
    String actionText;
    if (_weightedMode(policy.mode)) {
      if (member.weight > 1) {
        final newWeight = member.weight ~/ 2;
        target = _reindex([
          for (final b in policy.upstreams)
            if (b.upstreamId == member.upstreamId)
              b.copyWith(weight: newWeight)
            else
              b,
        ]);
        actionText =
            '草稿变更：将「$memberName」权重 ${member.weight} → $newWeight（减半向下取整），成员顺序不变';
      } else {
        actionText = '权重已为下限 1，不自动继续下调；建议人工检查该上游限额、Key 权限或配额配置';
      }
    } else if (_orderPriorityMode(policy.mode)) {
      final index = policy.upstreams.indexWhere(
        (b) => b.upstreamId == member.upstreamId,
      );
      var nextEnabledIndex = -1;
      for (var j = index + 1; j < policy.upstreams.length; j++) {
        if (policy.upstreams[j].enabled) {
          nextEnabledIndex = j;
          break;
        }
      }
      if (nextEnabledIndex >= 0) {
        final nextName = policy.upstreams[nextEnabledIndex].upstream.name;
        target = _swapReindexed(policy.upstreams, index, nextEnabledIndex);
        actionText = '草稿变更：将「$memberName」在成员序列中后移一位（与后方最近启用成员「$nextName」交换位置）';
      } else {
        actionText = '该成员已处于启用成员队尾，不自动生成改序草稿；建议人工检查限额、Key 或配额配置';
      }
    } else {
      actionText =
          '当前「${policyModeLabel(policy.mode)}」模式下顺序/权重不直接决定主选路，本卡不自动改配置；建议人工检查该上游限额或 Key，必要时人工评估调度模式';
    }

    advice.add(
      PolicyTuningAdvice(
        id: 'low-success:${policy.id}:${member.upstreamId}',
        policyId: policy.id,
        policyName: policy.name,
        kind: 'low_success',
        title: '「$memberName」尝试成功率显著低于同组最佳兄弟',
        evidenceLines: evidence,
        actionLines: [actionText],
        baseUpdatedAt: policy.updatedAt,
        targetUpstreams: target,
      ),
    );
  }

  // R3：当前实时处于冷却隔离的成员 → 人工核查限额/Key（不提供自动改权重草稿）。
  for (final member in enabledMembers) {
    RuntimeState? state;
    for (final item in runtimeStates) {
      if (item.upstreamId == member.upstreamId) {
        state = item;
        break;
      }
    }
    if (state == null || !state.cooling) continue;
    final row = byUpstream[member.upstreamId];
    advice.add(
      PolicyTuningAdvice(
        id: 'cooling:${policy.id}:${member.upstreamId}',
        policyId: policy.id,
        policyName: policy.name,
        kind: 'cooling_review',
        title: '「${member.upstream.name}」当前处于冷却隔离中',
        evidenceLines: [
          '实时运行态快照：正在冷却，连续失败 ${state.consecutiveFailures} 次，冷却等级 ${state.cooldownLevel}（当前实时状态，非历史窗口聚合）',
          row != null
              ? '窗口 $windowLabel 内尝试 ${row.requests} 次，成功率 ${_pct(row.successRate)}、平均尝试耗时 ${_ms(row.avgDurationMs)}'
              : '窗口 $windowLabel 内无该上游尝试记录',
        ],
        actionLines: const ['建议人工检查限额、API Key 权限与上游配额；冷却属于实时保护，本卡不提供自动改权重草稿'],
        baseUpdatedAt: policy.updatedAt,
        cooldownReason: state.cooldownReason,
      ),
    );
  }

  // R4：分组横比中本组窗口成功率显著低于其它可比分组最高值 → 纯事实参考（不建议跨分组改道）。
  PolicyComparisonRow? currentComparison;
  for (final row in comparisons) {
    if (row.policyId == policy.id) {
      currentComparison = row;
      break;
    }
  }
  final currentRate = currentComparison?.successRate;
  if (currentComparison != null &&
      currentComparison.requests >= kTuningMinAttempts &&
      currentRate != null) {
    PolicyComparisonRow? bestOther;
    for (final row in comparisons) {
      if (row.policyId == policy.id ||
          row.requests < kTuningMinAttempts ||
          row.successRate == null) {
        continue;
      }
      if (bestOther == null || row.successRate! > bestOther.successRate!) {
        bestOther = row;
      }
    }
    if (bestOther != null &&
        bestOther.successRate != null &&
        bestOther.successRate! - currentRate >= kTuningSuccessDrop - 1e-9) {
      final diff = bestOther.successRate! - currentRate;
      advice.add(
        PolicyTuningAdvice(
          id: 'group-lag:${policy.id}',
          policyId: policy.id,
          policyName: policy.name,
          kind: 'group_lag',
          title: '本组窗口成功率低于其它可比分组最高值 ≥10 个百分点',
          evidenceLines: [
            '窗口 $windowLabel 分组横比：本组「${policy.name}」请求 ${currentComparison.requests} 次、成功率 ${_pct(currentRate)}、重试率 ${_pct(currentComparison.retryRate)}、切换率 ${_pct(currentComparison.switchRate)}、TTFT P50/P95 ${_ms(currentComparison.ttfbP50Ms)} / ${_ms(currentComparison.ttfbP95Ms)}',
            '同窗口其它可比分组（请求 ≥$kTuningMinAttempts）最高成功率为「${bestOther.policyName}」的 ${_pct(bestOther.successRate)}（相差 ${(diff * 100).toStringAsFixed(1)} 个百分点）',
          ],
          actionLines: const [
            '仅作横比事实参考：不同分组可能对应不同下游或模型定位，本卡不建议跨分组合并或自动改道；可结合成员级建议逐项核查',
          ],
          baseUpdatedAt: policy.updatedAt,
        ),
      );
    }
  }

  return advice;
}
