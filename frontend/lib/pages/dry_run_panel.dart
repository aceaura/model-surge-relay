import 'dart:convert';

import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/collapsible_section.dart';
import '../ui/feedback.dart';
import '../ui/json_field.dart';
import '../ui/policy_reason_labels.dart';
import '../ui/styled_dropdown.dart';
import '../ui/summary_band.dart';

/// 当前已保存下游配置的无副作用路由预览。面板只调用管理 API，不在本地
/// 旋转候选、累加 offset 或把上次候选作为 tried_ids 传回服务端。
class DryRunPanel extends StatefulWidget {
  const DryRunPanel({
    super.key,
    required this.client,
    required this.downstreamId,
    this.initiallyExpanded = true,
  });

  final ApiClient client;
  final String downstreamId;
  final bool initiallyExpanded;

  @override
  State<DryRunPanel> createState() => _DryRunPanelState();
}

class _DryRunPanelState extends State<DryRunPanel> {
  String _protocol = protocols.first;
  Selection? _selection;
  Object? _error;
  bool _busy = false;
  int _generation = 0;
  final _headers = TextEditingController();
  final _body = TextEditingController();
  final _seed = TextEditingController();
  bool _headersValid = true;
  bool _bodyValid = true;

  @override
  void dispose() {
    _headers.dispose();
    _body.dispose();
    _seed.dispose();
    super.dispose();
  }

  @override
  void didUpdateWidget(DryRunPanel oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.downstreamId != widget.downstreamId) {
      _generation++;
      _busy = false;
      _selection = null;
      _error = null;
    }
  }

  Future<void> _run() async {
    if (_busy) return;
    final (headers, headersError) = parseJsonObject(_headers.text);
    final (body, bodyError) = parseJsonObject(_body.text);
    final seedText = _seed.text.trim();
    final seed = seedText.isEmpty ? null : int.tryParse(seedText);
    String? inputError;
    if (!_headersValid || headersError != null) {
      inputError = '示例 headers 必须是合法 JSON 对象';
    } else if (!_bodyValid || bodyError != null) {
      inputError = '示例 body 必须是合法 JSON 对象';
    } else if (seedText.isNotEmpty && seed == null) {
      inputError = 'seed 必须是整数';
    } else if (headers!.entries.any((entry) => entry.value is! String)) {
      inputError = '示例 headers 的值必须是字符串';
    } else if (headers.keys.any(
      (key) => const {
        'authorization',
        'x-api-key',
        'api-key',
      }.contains(key.toLowerCase()),
    )) {
      inputError = '示例 headers 不接受认证密钥，请使用非敏感会话标识';
    }
    if (inputError != null) {
      setState(() => _error = inputError);
      return;
    }
    final generation = ++_generation;
    final downstreamId = widget.downstreamId;
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      final selection = await widget.client.dryRun(
        downstreamId,
        _protocol,
        headers: headers!,
        body: body!,
        seed: seed,
      );
      if (!mounted || generation != _generation || downstreamId != widget.downstreamId) return;
      setState(() => _selection = selection);
    } catch (error) {
      if (mounted && generation == _generation && downstreamId == widget.downstreamId) {
        setState(() => _error = error);
      }
    } finally {
      if (mounted && generation == _generation) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return CollapsibleSection(
      icon: Icons.science_outlined,
      title: '路由 dry-run',
      subtitle: '只读已保存配置，不访问真实上游、不写运行态、不推进轮询游标',
      initiallyExpanded: widget.initiallyExpanded,
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxHeight: 360),
        child: SingleChildScrollView(
          child: Container(
            padding: const EdgeInsets.all(16),
            decoration: BoxDecoration(
              color: t.surface,
              border: Border.all(color: t.border),
              borderRadius: BorderRadius.circular(AppConst.radiusCard),
            ),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              mainAxisSize: MainAxisSize.min,
              children: [
                LayoutBuilder(
                  builder: (context, constraints) {
                    final dropdown = StyledDropdown(
                      key: const Key('dry-run-protocol-field'),
                      value: _protocol,
                      options: protocols,
                      labelOf: protocolLabel,
                      decoration: const InputDecoration(
                        labelText: '入口协议',
                        border: OutlineInputBorder(),
                      ),
                      enabled: !_busy,
                      onChanged: (value) => setState(() {
                        _protocol = value ?? _protocol;
                        _selection = null;
                        _error = null;
                      }),
                    );
                    final run = BusyButton(
                      key: const Key('dry-run-run'),
                      busy: _busy,
                      onPressed: _run,
                      child: const Text('安全试运行'),
                    );
                    if (constraints.maxWidth < 430) {
                      return Column(
                        crossAxisAlignment: CrossAxisAlignment.stretch,
                        children: [
                          dropdown,
                          const SizedBox(height: 10),
                          Align(alignment: Alignment.centerLeft, child: run),
                        ],
                      );
                    }
                    return Row(
                      children: [
                        SizedBox(width: 280, child: dropdown),
                        const SizedBox(width: 12),
                        run,
                      ],
                    );
                  },
                ),
                const SizedBox(height: 14),
                Text(
                  '示例请求（可选）',
                  style: TextStyle(
                    fontSize: 12.5,
                    fontWeight: FontWeight.w600,
                    color: t.ink,
                  ),
                ),
                const SizedBox(height: 4),
                Text(
                  '仅用于本次路由计算，不保存、不在结果中回显；请勿填写真实认证密钥。',
                  style: TextStyle(fontSize: 11.5, color: t.faint),
                ),
                const SizedBox(height: 10),
                JsonField(
                  key: const Key('dry-run-headers-field'),
                  label: '示例 headers JSON',
                  helper: '字符串值，可用于会话亲和；认证头会被拒绝',
                  controller: _headers,
                  minLines: 2,
                  maxLines: 4,
                  onValidityChanged: (valid) {
                    _headersValid = valid;
                    if (mounted) setState(() {});
                  },
                ),
                const SizedBox(height: 12),
                JsonField(
                  key: const Key('dry-run-body-field'),
                  label: '示例 body JSON',
                  helper: '可包含规则条件或会话提取字段，仅参与本次路由计算',
                  controller: _body,
                  minLines: 2,
                  maxLines: 4,
                  onValidityChanged: (valid) {
                    _bodyValid = valid;
                    if (mounted) setState(() {});
                  },
                ),
                const SizedBox(height: 12),
                TextField(
                  key: const Key('dry-run-seed-field'),
                  controller: _seed,
                  enabled: !_busy,
                  keyboardType: TextInputType.number,
                  decoration: const InputDecoration(
                    labelText: '随机 seed（可选整数）',
                    hintText: '用于复现 random / weighted_random 候选顺序',
                    border: OutlineInputBorder(),
                  ),
                ),
                if (_error != null)
                  Padding(
                    padding: const EdgeInsets.only(top: 12),
                    child: Row(
                      children: [
                        Expanded(
                          child: SelectableText(
                            describeError(_error!),
                            style: TextStyle(fontSize: 12, color: t.danger),
                          ),
                        ),
                        TextButton(
                          key: const Key('dry-run-retry'),
                          onPressed: _busy ? null : _run,
                          child: const Text('重试'),
                        ),
                      ],
                    ),
                  ),
                if (_selection != null) ...[
                  const SizedBox(height: 14),
                  Container(
                    key: const Key('dry-run-result'),
                    padding: const EdgeInsets.all(12),
                    decoration: BoxDecoration(
                      color: t.bg,
                      borderRadius: BorderRadius.circular(10),
                    ),
                    child: SelectionResultView(selection: _selection!),
                  ),
                ],
              ],
            ),
          ),
        ),
      ),
    );
  }
}

/// 下游 dry-run 与策略草稿试算共用的 Selection 结果渲染。
class SelectionResultView extends StatelessWidget {
  const SelectionResultView({super.key, required this.selection});

  final Selection selection;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final effectiveOrder = selection.effectiveOrder.isEmpty
        ? selection.mode
        : selection.effectiveOrder;
    final effectiveLabel = policyModeLabelZh(effectiveOrder);
    final modeLabel = policyModeLabelZh(
      selection.mode.isEmpty ? effectiveOrder : selection.mode,
    );
    final names = selection.effectiveSequenceNames;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      mainAxisSize: MainAxisSize.min,
      children: [
        Wrap(
          spacing: 8,
          runSpacing: 6,
          crossAxisAlignment: WrapCrossAlignment.center,
          children: [
            Text(
              '分组 ${selection.policyName.isEmpty ? '草稿' : selection.policyName}',
              style: TextStyle(
                fontSize: 13,
                fontWeight: FontWeight.w600,
                color: t.ink,
              ),
            ),
            StatusPill(
              label: modeLabel,
              color: t.primaryInk,
              background: t.primarySoft,
            ),
            if (selection.fallback.used && effectiveLabel != modeLabel)
              StatusPill(
                label: '实际生效：$effectiveLabel',
                color: t.primaryInk,
                background: t.primarySoft,
              ),
            if (selection.activeUpstreamId.isNotEmpty)
              Tooltip(
                message: '当前活动上游：${selection.activeUpstreamId}',
                child: StatusPill(
                  label: '当前活动',
                  color: t.dim,
                  background: t.surface,
                ),
              ),
          ],
        ),
        const SizedBox(height: 8),
        Wrap(
          spacing: 14,
          runSpacing: 5,
          children: [
            _metric('实际顺序', effectiveLabel),
            _metric(
              '尝试上限',
              selection.maxAttempts == 0
                  ? '全部有效候选'
                  : '${selection.maxAttempts} 次',
            ),
            _metric('本次偏移', '${selection.offset}'),
            _metric('随机 seed', selection.seed?.toString() ?? '—'),
            _metric(
              '命中规则',
              selection.matchedRule == null || selection.matchedRule!.isEmpty
                  ? '—'
                  : selection.matchedRule!,
            ),
            _metric('找到会话键', switch (selection.sessionKeyFound) {
              true => '是',
              false => '否',
              null => '—',
            }),
          ],
        ),
        if (selection.retryPolicy != null) ...[
          const SizedBox(height: 6),
          Text(
            '细粒度重试：${retryPolicySummaryLabel(selection.retryPolicy!)}',
            key: const Key('dry-run-retry-policy-summary'),
            style: TextStyle(fontSize: 12, color: t.dim),
          ),
        ],
        if (selection.affinityKeySource != null) ...[
          const SizedBox(height: 6),
          Text(
            '会话亲和：${affinityKeySourceLabelZh(selection.affinityKeySource)}'
            ' · ${affinityPinStatusLabelZh(pinEnabled: selection.affinityPinEnabled, pinHit: selection.affinityPinHit)}'
            '${selection.affinityKeyHash.isNotEmpty ? ' · 键指纹 ${selection.affinityKeyHash}' : ''}',
            key: const Key('dry-run-affinity-summary'),
            style: TextStyle(fontSize: 12, color: t.dim),
          ),
        ],
        if (selection.ruleTrace.isNotEmpty) ...[
          const SizedBox(height: 12),
          _ruleTraceSection(context),
        ],
        if (names.isNotEmpty) ...[
          const SizedBox(height: 8),
          Text(
            '生效顺序：${[for (var i = 0; i < names.length; i++) '${i + 1}. ${names[i]}'].join(' → ')}',
            style: TextStyle(fontSize: 12, color: t.ink),
          ),
        ],
        if (selection.policyId.isNotEmpty) ...[
          const SizedBox(height: 6),
          Text(
            '分组 ID：${selection.policyId}',
            style: TextStyle(fontSize: 11, color: t.faint),
          ),
        ],
        if (selection.fallback.used) ...[
          const SizedBox(height: 10),
          _fallbackBanner(context),
        ],
        if (selection.selectionError != null &&
            selection.selectionError!.isNotEmpty) ...[
          const SizedBox(height: 8),
          Text(
            '${errorCodeLabelZh(selection.selectionError)}（${selection.selectionError}）',
            style: TextStyle(fontSize: 12, color: t.danger),
          ),
        ],
        const Divider(height: 22),
        Text(
          '候选顺序',
          style: TextStyle(
            fontSize: 12.5,
            fontWeight: FontWeight.w600,
            color: t.ink,
          ),
        ),
        const SizedBox(height: 8),
        if (selection.candidates.isEmpty)
          Padding(
            padding: const EdgeInsets.symmetric(vertical: 12),
            child: Text(
              '没有可用候选。请检查上游协议、分组与成员启停及冷却状态。',
              style: TextStyle(fontSize: 12, color: t.faint),
            ),
          )
        else
          for (var index = 0; index < selection.candidates.length; index++)
            _candidate(context, selection.candidates[index], index),
        if (selection.excluded.isNotEmpty) ...[
          const Divider(height: 22),
          Text(
            '排除上游与原因',
            style: TextStyle(
              fontSize: 12.5,
              fontWeight: FontWeight.w600,
              color: t.ink,
            ),
          ),
          const SizedBox(height: 6),
          for (final excluded in selection.excluded)
            _excluded(context, excluded),
        ],
        if (selection.trace case final trace?) ...[
          const Divider(height: 22),
          Text(
            'Trace 摘要',
            style: TextStyle(
              fontSize: 12.5,
              fontWeight: FontWeight.w600,
              color: t.ink,
            ),
          ),
          const SizedBox(height: 6),
          Wrap(
            spacing: 14,
            runSpacing: 5,
            children: [
              if (trace.terminal.reason.isNotEmpty)
                _metric('终止原因', terminalReasonLabelZh(trace.terminal.reason)),
              _metric('候选数', '${selection.candidates.length}'),
              _metric('尝试数', '${trace.attempts.length}'),
              _metric('游标偏移', '${trace.context.offset}'),
            ],
          ),
          if (trace.terminal.errorCode != null &&
              trace.terminal.errorCode!.isNotEmpty) ...[
            const SizedBox(height: 4),
            Text(
              '错误码：${errorCodeLabelZh(trace.terminal.errorCode)}',
              style: TextStyle(fontSize: 12, color: t.danger),
            ),
          ],
          const SizedBox(height: 4),
          Align(
            alignment: Alignment.centerLeft,
            child: TextButton.icon(
              onPressed: () => _showTraceJson(context, trace),
              icon: const Icon(Icons.code, size: 16),
              label: const Text('查看原始 trace JSON'),
            ),
          ),
        ],
      ],
    );
  }

  Widget _ruleTraceSection(BuildContext context) {
    final t = context.tokens;
    return Container(
      key: const Key('dry-run-rule-trace'),
      padding: const EdgeInsets.all(10),
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(8),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Text(
            '规则逐条判定（rule_based）',
            style: TextStyle(
              fontSize: 12.5,
              fontWeight: FontWeight.w600,
              color: t.ink,
            ),
          ),
          const SizedBox(height: 4),
          Text(
            '各条件独立求值；最终生效结果仍以上方「命中规则」与实际顺序为准。',
            style: TextStyle(fontSize: 11, color: t.dim),
          ),
          const SizedBox(height: 8),
          for (var i = 0; i < selection.ruleTrace.length; i++) ...[
            if (i > 0) const SizedBox(height: 6),
            _ruleTraceEntryCard(context, selection.ruleTrace[i]),
          ],
        ],
      ),
    );
  }

  Widget _ruleTraceEntryCard(BuildContext context, RuleTraceEntry entry) {
    final t = context.tokens;
    final (pillColor, pillBg) = switch (entry.outcome) {
      'matched' => (t.primaryInk, t.primarySoft),
      'empty_fallback' => (t.warnInk, t.warnSoft),
      'empty_skipped' => (t.warnInk, t.warnSoft),
      'percent_not_met' => (t.warnInk, t.warnSoft),
      _ => (t.dim, t.surface),
    };
    final percentText = entry.percent > 0 && entry.percent < 100
        ? '${entry.percent}%'
        : '全量（${entry.percent}%）';
    final passedText = switch (entry.percentPassed) {
      true => '通过',
      false => '未通过',
      null => '未判定',
    };
    final title = entry.ruleName.isEmpty
        ? '规则 ${entry.ruleIndex + 1}'
        : '规则 ${entry.ruleIndex + 1} · ${entry.ruleName}';
    return Container(
      key: Key('dry-run-rule-trace-rule-${entry.ruleIndex}'),
      padding: const EdgeInsets.all(8),
      decoration: BoxDecoration(
        color: t.bg,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(6),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Wrap(
            spacing: 8,
            runSpacing: 4,
            crossAxisAlignment: WrapCrossAlignment.center,
            children: [
              Text(
                title,
                style: TextStyle(
                  fontSize: 12,
                  fontWeight: FontWeight.w600,
                  color: t.ink,
                ),
              ),
              StatusPill(
                label: ruleTraceOutcomeLabelZh(entry.outcome),
                color: pillColor,
                background: pillBg,
              ),
            ],
          ),
          const SizedBox(height: 4),
          Text(
            '灰度 $percentText（$passedText'
            '${entry.percentBucket != null ? '，桶号 ${entry.percentBucket}' : ''}）'
            ' · 元数据过滤后候选 ${entry.whereMatchedCount} 个'
            ' · ${entry.reached ? '已轮到评估' : '未轮到评估'}',
            style: TextStyle(fontSize: 11, color: t.dim),
          ),
          const SizedBox(height: 4),
          if (entry.conditions.isEmpty)
            Text('无条件（恒满足）', style: TextStyle(fontSize: 11.5, color: t.dim))
          else
            for (var c = 0; c < entry.conditions.length; c++)
              _ruleConditionRow(
                context,
                entry.ruleIndex,
                c,
                entry.conditions[c],
              ),
        ],
      ),
    );
  }

  Widget _ruleConditionRow(
    BuildContext context,
    int ruleIndex,
    int condIndex,
    RuleConditionReport cond,
  ) {
    final t = context.tokens;
    return Padding(
      key: Key('dry-run-rule-trace-cond-$ruleIndex-$condIndex'),
      padding: const EdgeInsets.only(top: 3),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Icon(
            cond.matched ? Icons.check_circle : Icons.cancel_outlined,
            size: 14,
            color: cond.matched ? t.primaryInk : t.warnInk,
          ),
          const SizedBox(width: 6),
          Expanded(
            child: Text(
              _ruleConditionSummary(cond),
              style: TextStyle(
                fontSize: 11.5,
                color: cond.matched ? t.ink : t.dim,
              ),
            ),
          ),
        ],
      ),
    );
  }

  static String _traceValueText(Object? value) {
    if (value == null) return '无';
    if (value is String) return value.isEmpty ? '""' : value;
    return jsonEncode(value);
  }

  static String _ruleConditionSummary(RuleConditionReport cond) {
    var sourceLabel = ruleTraceSourceLabelZh(cond.source);
    if ((cond.source == 'header' || cond.source == 'body') &&
        cond.key.isNotEmpty) {
      sourceLabel = '$sourceLabel ${cond.key}';
    }
    final opLabel = ruleConditionOpLabelZh(cond.op);
    final reasonLabel = ruleConditionReasonLabelZh(cond.reason);
    if (cond.op == 'exists') {
      return '$sourceLabel $opLabel（实际：${_traceValueText(cond.actual)}） · $reasonLabel';
    }
    return '$sourceLabel $opLabel ${_traceValueText(cond.expected)}'
        '（实际：${_traceValueText(cond.actual)}） · $reasonLabel';
  }

  Widget _fallbackBanner(BuildContext context) {
    final t = context.tokens;
    final fallback = selection.fallback;
    final orderLabel = policyModeLabelZh(
      fallback.order ?? (selection.effectiveOrder),
    );
    final reason = fallbackReasonLabelZh(fallback.reason);
    final text = StringBuffer('已启用后备排序：实际按「$orderLabel」排序');
    if (reason.isNotEmpty) text.write(' · 触发原因：$reason');
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 8),
      decoration: BoxDecoration(
        color: t.warnSoft,
        borderRadius: BorderRadius.circular(8),
      ),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Icon(Icons.alt_route, size: 16, color: t.warnInk),
          const SizedBox(width: 6),
          Expanded(
            child: Text(
              text.toString(),
              style: TextStyle(fontSize: 12, color: t.warnInk, height: 1.4),
            ),
          ),
        ],
      ),
    );
  }

  Widget _metric(String label, String value) {
    return Builder(
      builder: (context) {
        final t = context.tokens;
        return Text.rich(
          TextSpan(
            children: [
              TextSpan(
                text: '$label  ',
                style: TextStyle(color: t.faint),
              ),
              TextSpan(
                text: value,
                style: TextStyle(fontWeight: FontWeight.w600, color: t.ink),
              ),
            ],
          ),
          style: const TextStyle(fontSize: 12),
        );
      },
    );
  }

  Widget _candidate(BuildContext context, Candidate candidate, int index) {
    final t = context.tokens;
    final rank = candidate.rank ?? index + 1;
    final score = candidate.score;
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 5),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Padding(
            padding: const EdgeInsets.only(top: 2),
            child: StatusPill(
              label: '#$rank',
              color: t.primaryInk,
              background: t.primarySoft,
            ),
          ),
          const SizedBox(width: 8),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Wrap(
                  spacing: 8,
                  runSpacing: 4,
                  crossAxisAlignment: WrapCrossAlignment.center,
                  children: [
                    Text(
                      candidate.policyName.isEmpty
                          ? candidate.name
                          : '${candidate.policyName} / ${candidate.name}',
                      style: TextStyle(
                        fontSize: 12.5,
                        fontWeight: FontWeight.w600,
                        color: t.ink,
                      ),
                    ),
                    if (candidate.active)
                      StatusPill(
                        label: '活动首选',
                        color: t.dim,
                        background: t.surface,
                      ),
                    if (score != null)
                      StatusPill(
                        label: '评分 ${score.toStringAsFixed(2)}',
                        color: t.primaryInk,
                        background: t.primarySoft,
                      )
                    else
                      StatusPill(
                        label: '顺位 $rank',
                        color: t.dim,
                        background: t.surface,
                      ),
                  ],
                ),
                const SizedBox(height: 3),
                Text(
                  '${candidate.nativeModel} · ${protocolLabel(candidate.protocol)} · 成员位置 ${candidate.upstreamPosition}',
                  style: TextStyle(fontSize: 11, color: t.faint),
                ),
                const SizedBox(height: 2),
                Text(
                  '权重 ${candidate.weight} · 在途 ${candidate.inflight?.toString() ?? '—'}',
                  style: TextStyle(fontSize: 11, color: t.faint),
                ),
                if (candidate.reason.isNotEmpty) ...[
                  const SizedBox(height: 3),
                  Text(
                    candidate.reason,
                    style: TextStyle(fontSize: 11.5, color: t.dim, height: 1.4),
                  ),
                ],
                if (candidate.detail.isNotEmpty) ...[
                  const SizedBox(height: 2),
                  Text(
                    candidate.detail,
                    style: TextStyle(
                      fontSize: 11,
                      color: t.faint,
                      height: 1.35,
                    ),
                  ),
                ],
              ],
            ),
          ),
        ],
      ),
    );
  }

  Widget _excluded(BuildContext context, ExcludedUpstream excluded) {
    final t = context.tokens;
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 5),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  excluded.policyName.isEmpty
                      ? excluded.name
                      : '${excluded.policyName} / ${excluded.name}',
                  style: TextStyle(fontSize: 12, color: t.dim),
                ),
                if (excluded.detail.isNotEmpty) ...[
                  const SizedBox(height: 2),
                  Text(
                    excluded.detail,
                    style: TextStyle(fontSize: 11, color: t.faint),
                  ),
                ],
              ],
            ),
          ),
          const SizedBox(width: 8),
          Flexible(
            child: StatusPill(
              label: exclusionReasonLabel(
                excluded.reason,
                reasonLabel: excluded.reasonLabel,
              ),
              color: t.warn,
              background: t.warn.withValues(alpha: .12),
            ),
          ),
        ],
      ),
    );
  }

  Future<void> _showTraceJson(BuildContext context, RouteTrace trace) {
    final pretty = const JsonEncoder.withIndent('  ').convert(trace.toJson());
    return showDialog<void>(
      context: context,
      builder: (dialogContext) => AlertDialog(
        title: const Text('原始 trace JSON'),
        content: SizedBox(
          width: 680,
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxHeight: 420),
            child: SingleChildScrollView(
              child: SelectableText(
                pretty,
                style: const TextStyle(
                  fontFamily: AppConst.fontMono,
                  fontSize: 11.5,
                ),
              ),
            ),
          ),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(dialogContext).pop(),
            child: const Text('关闭'),
          ),
        ],
      ),
    );
  }
}

/// 改前（已保存）与改后（草稿）试算对比视图。
class PolicyDryRunCompareView extends StatelessWidget {
  const PolicyDryRunCompareView({super.key, required this.compare});

  final PolicyDryRunCompare compare;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final added = compare.addedNames.isNotEmpty
        ? compare.addedNames
        : compare.addedIds;
    final removed = compare.removedNames.isNotEmpty
        ? compare.removedNames
        : compare.removedIds;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      mainAxisSize: MainAxisSize.min,
      children: [
        Wrap(
          spacing: 8,
          runSpacing: 6,
          children: [
            StatusPill(
              label: compare.orderChanged ? '顺序已变化' : '顺序未变',
              color: compare.orderChanged ? t.warnInk : t.primaryInk,
              background: compare.orderChanged ? t.warnSoft : t.primarySoft,
            ),
            StatusPill(
              label: compare.firstCandidateChanged ? '首选已切换' : '首选未变',
              color: compare.firstCandidateChanged ? t.warnInk : t.primaryInk,
              background: compare.firstCandidateChanged
                  ? t.warnSoft
                  : t.primarySoft,
            ),
            if (added.isNotEmpty)
              StatusPill(
                label: '新增：${added.join('、')}',
                color: t.success,
                background: t.success.withValues(alpha: .12),
              ),
            if (removed.isNotEmpty)
              StatusPill(
                label: '移除：${removed.join('、')}',
                color: t.dangerInk,
                background: t.dangerSoft,
              ),
          ],
        ),
        const SizedBox(height: 12),
        LayoutBuilder(
          builder: (context, constraints) {
            final savedPane = _pane(context, '改前（已保存）', compare.saved);
            final draftPane = _pane(context, '改后（草稿）', compare.draft);
            if (constraints.maxWidth >= 760) {
              return Row(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Expanded(child: savedPane),
                  const SizedBox(width: 12),
                  Expanded(child: draftPane),
                ],
              );
            }
            return Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [savedPane, const SizedBox(height: 12), draftPane],
            );
          },
        ),
      ],
    );
  }

  Widget _pane(BuildContext context, String title, Selection selection) {
    final t = context.tokens;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      mainAxisSize: MainAxisSize.min,
      children: [
        Text(
          title,
          style: TextStyle(
            fontSize: 13,
            fontWeight: FontWeight.w700,
            color: t.ink,
          ),
        ),
        const SizedBox(height: 8),
        Container(
          padding: const EdgeInsets.all(12),
          decoration: BoxDecoration(
            color: t.bg,
            borderRadius: BorderRadius.circular(10),
          ),
          child: SelectionResultView(selection: selection),
        ),
      ],
    );
  }
}

/// 离线历史回放结果视图：只读展示脱敏历史样本在草稿策略下的候选重放对照与近似限制。
class PolicyReplayResultView extends StatelessWidget {
  const PolicyReplayResultView({super.key, required this.replay});

  final PolicyReplayResult replay;

  String _percent(double rate) => '${(rate * 100).toStringAsFixed(1)}%';

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      mainAxisSize: MainAxisSize.min,
      children: [
        Wrap(
          spacing: 8,
          runSpacing: 6,
          children: [
            StatusPill(
              label: '评估 ${replay.evaluatedCount} / ${replay.sampleCount} 条',
              color: t.primaryInk,
              background: t.primarySoft,
            ),
            StatusPill(
              key: const Key('policy-replay-first-rate-pill'),
              label:
                  '首选变化 ${_percent(replay.firstChangeRate)}（${replay.firstChangedCount}）',
              color: replay.firstChangedCount > 0 ? t.warnInk : t.primaryInk,
              background: replay.firstChangedCount > 0
                  ? t.warnSoft
                  : t.primarySoft,
            ),
            StatusPill(
              key: const Key('policy-replay-order-rate-pill'),
              label:
                  '顺序变化 ${_percent(replay.orderChangeRate)}（${replay.orderChangedCount}）',
              color: replay.orderChangedCount > 0 ? t.warnInk : t.primaryInk,
              background: replay.orderChangedCount > 0
                  ? t.warnSoft
                  : t.primarySoft,
            ),
            if (replay.skippedCount > 0)
              StatusPill(
                label: '跳过 ${replay.skippedCount} 条',
                color: t.ink,
                background: t.border.withValues(alpha: .35),
              ),
            if (replay.noCandidateCount > 0)
              StatusPill(
                key: const Key('policy-replay-no-candidate-pill'),
                label: '回放无候选 ${replay.noCandidateCount} 条',
                color: t.dangerInk,
                background: t.dangerSoft,
              ),
          ],
        ),
        if (replay.limitations.isNotEmpty) ...[
          const SizedBox(height: 12),
          Container(
            key: const Key('policy-replay-limitations'),
            padding: const EdgeInsets.all(10),
            decoration: BoxDecoration(
              color: t.bg,
              borderRadius: BorderRadius.circular(8),
              border: Border.all(color: t.border),
            ),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              mainAxisSize: MainAxisSize.min,
              children: [
                Text(
                  '近似口径与限制说明',
                  style: TextStyle(
                    fontSize: 12.5,
                    fontWeight: FontWeight.w700,
                    color: t.ink,
                  ),
                ),
                const SizedBox(height: 6),
                for (final item in replay.limitations)
                  Padding(
                    padding: const EdgeInsets.only(top: 3),
                    child: Text(
                      '• $item',
                      style: TextStyle(
                        fontSize: 12,
                        height: 1.45,
                        color: t.ink,
                      ),
                    ),
                  ),
              ],
            ),
          ),
        ],
        const SizedBox(height: 10),
        if (replay.samples.isEmpty)
          Padding(
            padding: const EdgeInsets.symmetric(vertical: 8),
            child: Text(
              '时间窗口内没有可回放的历史样本（跳过的无选路记录不计入明细）',
              style: TextStyle(fontSize: 12.5, color: t.ink),
            ),
          )
        else
          for (final sample in replay.samples)
            Container(
              key: Key('policy-replay-sample-${sample.requestId}'),
              margin: const EdgeInsets.only(bottom: 8),
              padding: const EdgeInsets.all(10),
              decoration: BoxDecoration(
                color: t.bg,
                borderRadius: BorderRadius.circular(8),
                border: Border.all(color: t.border),
              ),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                mainAxisSize: MainAxisSize.min,
                children: [
                  Wrap(
                    spacing: 8,
                    runSpacing: 4,
                    crossAxisAlignment: WrapCrossAlignment.center,
                    children: [
                      Text(
                        sample.requestId,
                        style: TextStyle(
                          fontSize: 12,
                          fontWeight: FontWeight.w700,
                          color: t.ink,
                        ),
                      ),
                      StatusPill(
                        label: sample.firstChanged ? '首选变化' : '首选一致',
                        color: sample.firstChanged ? t.warnInk : t.primaryInk,
                        background: sample.firstChanged
                            ? t.warnSoft
                            : t.primarySoft,
                      ),
                      StatusPill(
                        label: sample.orderChanged ? '顺序变化' : '顺序一致',
                        color: sample.orderChanged ? t.warnInk : t.primaryInk,
                        background: sample.orderChanged
                            ? t.warnSoft
                            : t.primarySoft,
                      ),
                    ],
                  ),
                  const SizedBox(height: 6),
                  Text(
                    '历史首选：${sample.historyFirstUpstreamName.isNotEmpty ? sample.historyFirstUpstreamName : (sample.historyFirstUpstreamId.isNotEmpty ? sample.historyFirstUpstreamId : '—')}   →   回放首选：${sample.replayFirstUpstreamName.isNotEmpty ? sample.replayFirstUpstreamName : (sample.replayFirstUpstreamId.isNotEmpty ? sample.replayFirstUpstreamId : '无')}',
                    style: TextStyle(fontSize: 12.5, color: t.ink),
                  ),
                  const SizedBox(height: 3),
                  Text(
                    '历史顺序：${_chain(sample.historyCandidateNames, sample.historyCandidateIds)}\n回放顺序：${_chain(sample.replayCandidateNames, sample.replayCandidateIds)}',
                    style: TextStyle(fontSize: 12, height: 1.45, color: t.ink),
                  ),
                  if (sample.replayError != null &&
                      sample.replayError!.isNotEmpty) ...[
                    const SizedBox(height: 4),
                    Text(
                      sample.replayError == 'no_available_candidates'
                          ? '回放无可用候选：当前草稿下候选全部被过滤或排除'
                          : '回放错误：${sample.replayError}',
                      style: TextStyle(fontSize: 12, color: t.dangerInk),
                    ),
                  ],
                ],
              ),
            ),
      ],
    );
  }

  String _chain(List<String> names, List<String> ids) {
    final source = names.isNotEmpty ? names : ids;
    if (source.isEmpty) return '（空）';
    return source.join(' → ');
  }
}
