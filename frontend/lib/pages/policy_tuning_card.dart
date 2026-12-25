import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../policy_tuning.dart';
import '../theme.dart';
import '../ui/feedback.dart';
import '../ui/styled_dropdown.dart';
import '../ui/summary_band.dart';
import 'upstream_health_tab.dart';

/// 用量页「调参建议卡」：纯确定性规则汇总，绝不自动保存或定时改权重。
class PolicyTuningCard extends StatefulWidget {
  const PolicyTuningCard({
    super.key,
    required this.client,
    this.onApplyDraft,
    this.onOpenRuntime,
    this.clock,
    this.active = true,
  });

  final ApiClient client;
  final void Function(PolicyDraftSeed seed)? onApplyDraft;
  final VoidCallback? onOpenRuntime;
  final DateTime Function()? clock;
  final bool active;

  static const windowOptions = <String>['15m', '1h', '24h'];
  static const maxEvaluatedPolicies = 20;

  @override
  State<PolicyTuningCard> createState() => _PolicyTuningCardState();
}

class _PolicyTuningCardState extends State<PolicyTuningCard> {
  String _windowKey = '15m';
  bool _loading = false;
  Object? _error;
  List<PolicyTuningAdvice>? _advice;
  List<PolicyComparisonRow> _comparisons = const [];
  bool _runtimeAvailable = true;
  int _activePolicyCount = 0;
  int _evaluatedCount = 0;
  int _generation = 0;
  DateTime? _from;
  DateTime? _to;

  @override
  void initState() {
    super.initState();
    if (widget.active) _evaluate();
  }

  @override
  void didUpdateWidget(PolicyTuningCard oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.client != widget.client) {
      _advice = null;
      _comparisons = const [];
      _evaluate();
      return;
    }
    if (!oldWidget.active && widget.active) _evaluate();
  }

  @override
  void dispose() {
    _generation++;
    super.dispose();
  }

  static String _windowLabelOf(String key) => switch (key) {
    '15m' => '近 15 分钟',
    '1h' => '近 1 小时',
    '24h' => '近 24 小时',
    _ => key,
  };

  static Duration _windowDuration(String key) => switch (key) {
    '15m' => const Duration(minutes: 15),
    '1h' => const Duration(hours: 1),
    '24h' => const Duration(hours: 24),
    _ => const Duration(minutes: 15),
  };

  String get _windowLabel => _windowLabelOf(_windowKey);

  static String _fmtTime(DateTime? value) {
    if (value == null) return '—';
    final local = value.toLocal();
    String two(int v) => v.toString().padLeft(2, '0');
    return '${two(local.month)}-${two(local.day)} ${two(local.hour)}:${two(local.minute)}:${two(local.second)}';
  }

  static String _pct(double? value) =>
      value == null ? '—' : '${(value * 100).toStringAsFixed(1)}%';

  static String _ms(double? value) =>
      value == null ? '—' : '${value.toStringAsFixed(0)} ms';

  void _changeWindow(String? value) {
    if (value == null || value == _windowKey) return;
    setState(() => _windowKey = value);
    _evaluate();
  }

  Future<void> _evaluate() async {
    final generation = ++_generation;
    final to = (widget.clock ?? DateTime.now)().toUtc();
    final from = to.subtract(_windowDuration(_windowKey));
    // 后端 range 只支持 all/today/7d/30d，短窗口必须走空 range + from/to 自定义区间。
    final filter = LogFilter(range: '', from: from, to: to);
    setState(() {
      _loading = true;
      _error = null;
      _from = from;
      _to = to;
    });
    try {
      final comparisons = await widget.client.usagePolicyComparison(filter);
      if (!mounted || generation != _generation) return;
      final activeRows = [
        for (final row in comparisons)
          if (row.requests > 0 && row.policyId.isNotEmpty) row,
      ];
      final targetRows = activeRows
          .take(PolicyTuningCard.maxEvaluatedPolicies)
          .toList();

      // 实时运行态单独容错：失败只关闭冷却类建议，不拖垮窗口统计建议。
      final runtimeFuture = widget.client
          .listRuntime()
          .then<List<RuntimeState>?>((value) => value)
          .catchError((Object _) => null);
      final bundlesFuture = Future.wait([
        for (final row in targetRows) _fetchBundle(row.policyId, filter),
      ]);
      final results = await Future.wait<Object?>([
        runtimeFuture,
        bundlesFuture,
      ]);
      if (!mounted || generation != _generation) return;
      final runtimeList = results[0] as List<RuntimeState>?;
      final bundles =
          results[1] as List<({Policy policy, List<BreakdownRow> rows})>;

      final advice = <PolicyTuningAdvice>[];
      var evaluatedCount = 0;
      for (final bundle in bundles) {
        if (!bundle.policy.enabled) continue;
        evaluatedCount++;
        advice.addAll(
          buildPolicyTuningAdvice(
            policy: bundle.policy,
            upstreamRows: bundle.rows,
            comparisons: comparisons,
            runtimeStates: runtimeList ?? const [],
            windowLabel: _windowLabel,
          ),
        );
      }
      setState(() {
        _comparisons = comparisons;
        _advice = advice;
        _activePolicyCount = activeRows.length;
        _evaluatedCount = evaluatedCount;
        _runtimeAvailable = runtimeList != null;
        _loading = false;
      });
    } catch (error) {
      if (!mounted || generation != _generation) return;
      setState(() {
        _error = error;
        _loading = false;
      });
    }
  }

  Future<({Policy policy, List<BreakdownRow> rows})> _fetchBundle(
    String policyId,
    LogFilter baseFilter,
  ) async {
    final results = await Future.wait<Object>([
      widget.client.getPolicy(policyId),
      widget.client.usageBreakdown(
        baseFilter.copyWith(policyId: policyId),
        by: 'upstream',
      ),
    ]);
    return (
      policy: results[0] as Policy,
      rows: (results[1] as UsageBreakdown).rows,
    );
  }

  void _applyAdvice(PolicyTuningAdvice advice) {
    final target = advice.targetUpstreams;
    if (target == null) return;
    final seed = PolicyDraftSeed(
      policyId: advice.policyId,
      upstreams: List<PolicyUpstreamBinding>.of(target),
      title: advice.title,
      summaryLines: advice.actionLines,
      baseUpdatedAt: advice.baseUpdatedAt,
    );
    final callback = widget.onApplyDraft;
    if (callback == null) {
      showInfo(context, '当前入口未接入分组草稿跳转');
      return;
    }
    callback(seed);
  }

  PolicyComparisonRow? _comparisonFor(String policyId) {
    for (final row in _comparisons) {
      if (row.policyId == policyId) return row;
    }
    return null;
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final advice = _advice;
    return Container(
      key: const Key('usage-tuning-advice-card'),
      padding: const EdgeInsets.all(20),
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(12),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      '调参建议卡（确定性规则 · 人工确认）',
                      style: TextStyle(
                        fontSize: 14,
                        fontWeight: FontWeight.w700,
                        color: t.ink,
                      ),
                    ),
                    const SizedBox(height: 4),
                    Text(
                      '基于窗口内成员尝试统计与当前实时运行态生成解释性建议，绝不自动生效或定时改权重；一键填入仅预填编辑草稿，仍需 dry-run 对比与手动保存（生成版本记录，可回滚）',
                      style: TextStyle(
                        fontSize: 12,
                        color: t.dim,
                        height: 1.45,
                      ),
                    ),
                  ],
                ),
              ),
              const SizedBox(width: 12),
              SizedBox(
                width: 136,
                child: StyledDropdown(
                  key: const Key('usage-tuning-window'),
                  value: _windowKey,
                  options: PolicyTuningCard.windowOptions,
                  labelOf: _windowLabelOf,
                  decoration: const InputDecoration(
                    isDense: true,
                    border: OutlineInputBorder(),
                    contentPadding: EdgeInsets.symmetric(
                      horizontal: 10,
                      vertical: 8,
                    ),
                  ),
                  onChanged: _changeWindow,
                ),
              ),
              const SizedBox(width: 8),
              OutlinedButton.icon(
                key: const Key('usage-tuning-refresh'),
                onPressed: _loading ? null : _evaluate,
                icon: const Icon(Icons.refresh, size: 16),
                label: const Text('重新评估'),
              ),
            ],
          ),
          const SizedBox(height: 10),
          Text(
            '观测窗口：$_windowLabel（${_fmtTime(_from)} ~ ${_fmtTime(_to)} 本地时间）· 按窗口请求量评估前 ${PolicyTuningCard.maxEvaluatedPolicies} 个活跃启用分组（本次窗口内活跃分组 $_activePolicyCount 个，参与评估 $_evaluatedCount 个）',
            style: TextStyle(fontSize: 12, color: t.dim),
          ),
          const SizedBox(height: 4),
          Text(
            '阈值与口径：尝试样本 ≥$kTuningMinAttempts 次；提速判定为第 2 启用成员平均尝试耗时低 ≥30% 且成功率不更低（仅 failover/sticky_failover）；成功率偏低为低于同组合格最佳兄弟 ≥10 个百分点（加权模式权重减半向下取整、顺序敏感模式后移一位，其余只给人工提示）；冷却为实时运行态快照。成员指标为 by=upstream 的尝试次数、尝试成功率与平均单次尝试耗时（非 TTFT P95、非逐分钟连续序列），横比 TTFT 来自 policy-comparison，均非厂商账单或 SLA。',
            style: TextStyle(fontSize: 12, color: t.faint, height: 1.45),
          ),
          if (!_runtimeAvailable) ...[
            const SizedBox(height: 8),
            Text(
              '实时运行态获取失败（非致命）：本次冷却类建议未参与评估，窗口统计建议不受影响',
              key: const Key('usage-tuning-runtime-degraded'),
              style: TextStyle(fontSize: 12, color: t.warnInk),
            ),
          ],
          const SizedBox(height: 14),
          if (_error != null) ...[
            Text(
              '调参建议加载失败：${describeError(_error!)}',
              key: const Key('usage-tuning-error'),
              style: TextStyle(fontSize: 12.5, color: t.danger),
            ),
            const SizedBox(height: 8),
            OutlinedButton.icon(
              key: const Key('usage-tuning-retry'),
              onPressed: _loading ? null : _evaluate,
              icon: const Icon(Icons.refresh, size: 16),
              label: const Text('重试评估'),
            ),
          ] else if (advice == null && !_loading) ...[
            Text(
              '页面激活后开始评估调参建议',
              key: const Key('usage-tuning-idle'),
              style: TextStyle(fontSize: 12.5, color: t.dim),
            ),
          ] else if (advice == null || (_loading && advice.isEmpty)) ...[
            const Row(
              key: Key('usage-tuning-loading'),
              children: [
                SizedBox(
                  width: 16,
                  height: 16,
                  child: CircularProgressIndicator(strokeWidth: 2),
                ),
                SizedBox(width: 8),
                Text('正在评估窗口调参建议…'),
              ],
            ),
          ] else if (advice.isEmpty) ...[
            Text(
              _activePolicyCount == 0
                  ? '窗口内暂无分组调用数据，暂无调参建议'
                  : '已评估 $_evaluatedCount 个活跃启用分组，当前窗口未发现达到阈值的调参建议',
              key: const Key('usage-tuning-empty'),
              style: TextStyle(fontSize: 12.5, color: t.dim),
            ),
          ] else ...[
            if (_loading) ...[
              LinearProgressIndicator(color: t.primary),
              const SizedBox(height: 10),
            ],
            for (final item in advice) ...[
              _adviceTile(context, t, item),
              const SizedBox(height: 10),
            ],
          ],
        ],
      ),
    );
  }

  Widget _adviceTile(
    BuildContext context,
    AppTokens t,
    PolicyTuningAdvice item,
  ) {
    final comparison = _comparisonFor(item.policyId);
    return Container(
      key: Key('usage-tuning-item-${item.id}'),
      padding: const EdgeInsets.all(14),
      decoration: BoxDecoration(
        color: t.bg,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(10),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Wrap(
            spacing: 10,
            runSpacing: 6,
            crossAxisAlignment: WrapCrossAlignment.center,
            children: [
              Text(
                item.title,
                style: TextStyle(
                  fontSize: 13,
                  fontWeight: FontWeight.w600,
                  color: t.ink,
                ),
              ),
              StatusPill(
                label: item.actionable ? '可填入草稿' : '人工核查建议',
                color: item.actionable ? t.primaryInk : t.warnInk,
                background: item.actionable ? t.primarySoft : t.warnSoft,
              ),
            ],
          ),
          const SizedBox(height: 4),
          Text(
            '所属分组：${item.policyName}（${item.policyId}）',
            style: TextStyle(fontSize: 12, color: t.dim),
          ),
          if (comparison != null) ...[
            const SizedBox(height: 4),
            Text(
              '分组横比（同窗口）：成功率 ${_pct(comparison.successRate)} · 重试率 ${_pct(comparison.retryRate)} · 切换率 ${_pct(comparison.switchRate)} · TTFT P50/P95 ${_ms(comparison.ttfbP50Ms)} / ${_ms(comparison.ttfbP95Ms)}',
              key: Key('usage-tuning-comparison-${item.id}'),
              style: TextStyle(fontSize: 12, color: t.dim),
            ),
          ],
          const SizedBox(height: 8),
          for (final line in item.evidenceLines)
            Padding(
              padding: const EdgeInsets.only(bottom: 3),
              child: Text(
                '依据：$line',
                style: TextStyle(fontSize: 12, color: t.ink, height: 1.4),
              ),
            ),
          if (item.kind == 'cooling_review')
            Padding(
              padding: const EdgeInsets.only(bottom: 3),
              child: Text(
                '冷却原因：${cooldownReasonLabel(item.cooldownReason)}',
                key: Key('usage-tuning-reason-${item.id}'),
                style: TextStyle(fontSize: 12, color: t.ink),
              ),
            ),
          for (final line in item.actionLines)
            Padding(
              padding: const EdgeInsets.only(bottom: 3),
              child: Text(
                '建议：$line',
                style: TextStyle(
                  fontSize: 12,
                  color: t.primaryInk,
                  height: 1.4,
                ),
              ),
            ),
          if (item.actionable || item.kind == 'cooling_review') ...[
            const SizedBox(height: 8),
            Wrap(
              spacing: 10,
              runSpacing: 8,
              children: [
                if (item.actionable)
                  OutlinedButton.icon(
                    key: Key('usage-tuning-apply-${item.id}'),
                    onPressed: () => _applyAdvice(item),
                    icon: const Icon(Icons.playlist_add, size: 16),
                    label: const Text('一键填入草稿'),
                  ),
                if (item.kind == 'cooling_review')
                  TextButton.icon(
                    key: Key('usage-tuning-runtime-${item.id}'),
                    onPressed: widget.onOpenRuntime,
                    icon: const Icon(Icons.monitor_heart_outlined, size: 16),
                    label: const Text('查看上游运行态'),
                  ),
              ],
            ),
          ],
        ],
      ),
    );
  }
}
