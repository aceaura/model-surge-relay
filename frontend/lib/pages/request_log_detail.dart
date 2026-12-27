import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/feedback.dart';
import '../ui/policy_reason_labels.dart';
import '../ui/reason_chip.dart';
import '../ui/segmented_tabs.dart';

/// Loads and presents one request in the right-hand drawer opened by LogsPage.
class RequestLogDetailDrawer extends StatefulWidget {
  const RequestLogDetailDrawer({
    super.key,
    required this.client,
    required this.requestId,
    this.onClose,
  });

  final ApiClient client;
  final String requestId;
  final VoidCallback? onClose;

  @override
  State<RequestLogDetailDrawer> createState() => _RequestLogDetailDrawerState();
}

class _RequestLogDetailDrawerState extends State<RequestLogDetailDrawer> {
  RequestLogDetail? _detail;
  Object? _error;
  bool _loading = false;

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void didUpdateWidget(RequestLogDetailDrawer oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.requestId != widget.requestId) _load();
  }

  Future<void> _load() async {
    if (_loading) return;
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      final detail = await widget.client.getRequestLog(widget.requestId);
      if (!mounted) return;
      setState(() => _detail = detail);
    } catch (error) {
      if (mounted) setState(() => _error = error);
    } finally {
      if (mounted) setState(() => _loading = false);
    }
  }

  Future<void> _copyJson() async {
    final detail = _detail;
    if (detail == null) return;
    const encoder = JsonEncoder.withIndent('  ');
    await Clipboard.setData(
      ClipboardData(text: encoder.convert(detail.toJson())),
    );
    if (mounted) showInfo(context, '已复制完整请求 JSON');
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final detail = _detail;
    return ColoredBox(
      color: t.surface,
      child: Column(
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(24, 18, 12, 12),
            child: Row(
              children: [
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        '请求详情',
                        style: TextStyle(
                          color: t.ink,
                          fontSize: 16,
                          fontWeight: FontWeight.w600,
                        ),
                      ),
                      const SizedBox(height: 4),
                      SelectableText(
                        widget.requestId,
                        style: TextStyle(
                          color: t.faint,
                          fontFamily: AppConst.fontMono,
                          fontSize: 11,
                        ),
                      ),
                    ],
                  ),
                ),
                if (detail != null)
                  OutlinedButton.icon(
                    key: const Key('copy-request-json'),
                    onPressed: _copyJson,
                    icon: const Icon(Icons.copy_all, size: 16),
                    label: const Text('复制 JSON'),
                  ),
                IconButton(
                  tooltip: '关闭',
                  onPressed:
                      widget.onClose ?? () => Navigator.of(context).maybePop(),
                  icon: const Icon(Icons.close),
                ),
              ],
            ),
          ),
          const Divider(height: 1),
          Expanded(
            child: detail == null
                ? _error == null
                      ? const Center(child: CircularProgressIndicator())
                      : ErrorPanel(error: _error!, onRetry: _load)
                : _DetailBody(detail: detail),
          ),
        ],
      ),
    );
  }
}

class _DetailBody extends StatefulWidget {
  const _DetailBody({required this.detail});

  final RequestLogDetail detail;

  @override
  State<_DetailBody> createState() => _DetailBodyState();
}

class _DetailBodyState extends State<_DetailBody> {
  int _tabIndex = 0;

  bool get _hasBodies =>
      widget.detail.requestBody != null || widget.detail.responseBody != null;

  @override
  Widget build(BuildContext context) {
    final detail = widget.detail;
    final summary = _RequestSummary(detail: detail);
    if (!_hasBodies) {
      return Column(
        children: [
          summary,
          Expanded(child: RequestTraceTimeline(detail: detail)),
        ],
      );
    }
    return DefaultTabController(
      length: 2,
      child: Builder(
        builder: (context) {
          final controller = DefaultTabController.of(context);
          return Column(
            children: [
              summary,
              Padding(
                padding: const EdgeInsets.symmetric(
                  horizontal: 20,
                  vertical: 12,
                ),
                child: Align(
                  alignment: Alignment.centerLeft,
                  child: SegmentedTabs(
                    items: const [
                      SegmentedTabItem(label: '路由时间线'),
                      SegmentedTabItem(label: '内容摘要'),
                    ],
                    selectedIndex: _tabIndex,
                    onSelected: (index) {
                      controller.animateTo(index);
                      setState(() => _tabIndex = index);
                    },
                  ),
                ),
              ),
              Expanded(
                child: TabBarView(
                  children: [
                    RequestTraceTimeline(detail: detail),
                    _CapturedBodies(detail: detail),
                  ],
                ),
              ),
            ],
          );
        },
      ),
    );
  }
}

class _RequestSummary extends StatelessWidget {
  const _RequestSummary({required this.detail});

  final RequestLogDetail detail;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final success = detail.statusClass == 'success';
    final passthrough =
        isClientPassthroughStatus(detail.status, detail.statusClass) ||
        detail.statusClass == 'client_error';
    return Container(
      width: double.infinity,
      padding: const EdgeInsets.fromLTRB(20, 12, 20, 14),
      color: t.bg,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Wrap(
            spacing: 8,
            runSpacing: 8,
            crossAxisAlignment: WrapCrossAlignment.center,
            children: [
              _Pill(
                label: success
                    ? statusClassLabelZh('success')
                    : detail.statusClass == 'client_error'
                    ? clientErrorSemanticLabelZh(
                        detail.status,
                        errorCode: detail.errorCode,
                      )
                    : (statusClassLabelZh(detail.statusClass).isNotEmpty
                          ? statusClassLabelZh(detail.statusClass)
                          : (detail.status >= 200 && detail.status < 300
                                ? '成功'
                                : statusClassLabelZh('upstream_error'))),
                color: success
                    ? t.success
                    : (detail.statusClass == 'client_error' ||
                              detail.statusClass == 'rejected'
                          ? t.warnInk
                          : t.danger),
                background: success
                    ? t.successSoft
                    : (detail.statusClass == 'client_error' ||
                              detail.statusClass == 'rejected'
                          ? t.warnSoft
                          : t.dangerSoft),
              ),
              Text('HTTP ${detail.status}', style: TextStyle(color: t.dim)),
              if (errorCodeLabelZh(detail.errorCode).isNotEmpty)
                Tooltip(
                  message: detail.errorCode!,
                  child: Text(
                    errorCodeLabelZh(detail.errorCode),
                    style: TextStyle(
                      color: t.danger,
                      fontWeight: FontWeight.w600,
                    ),
                  ),
                ),
              Text('${detail.durationMs} ms', style: TextStyle(color: t.dim)),
              Text(
                '输入 ${detail.inputTokens} / 输出 ${detail.outputTokens} tokens',
                style: TextStyle(color: t.dim),
              ),
              if (detail.upstreamName?.isNotEmpty ?? false)
                Text(
                  '最终上游 ${detail.upstreamName}',
                  style: TextStyle(color: t.ink),
                ),
            ],
          ),
          if (passthrough)
            Padding(
              padding: const EdgeInsets.only(top: 10),
              child: ClientErrorNotice(
                status: detail.status,
                errorCode: detail.errorCode,
                errorMessage: detail.errorMessage,
              ),
            ),
        ],
      ),
    );
  }
}

/// 普通 4xx 透传语义说明卡（纯展示层，不改变 status_class、冷却或重试行为）。
class ClientErrorNotice extends StatelessWidget {
  const ClientErrorNotice({
    super.key,
    required this.status,
    this.errorCode,
    this.errorMessage,
  });

  final int status;
  final String? errorCode;
  final String? errorMessage;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final message = errorMessage?.trim() ?? '';
    return Container(
      key: const Key('request-log-client-error-notice'),
      width: double.infinity,
      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
      decoration: BoxDecoration(
        color: t.warnSoft,
        borderRadius: BorderRadius.circular(8),
        border: Border.all(color: t.warnInk.withValues(alpha: .25)),
      ),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Icon(Icons.info_outline, size: 16, color: t.warnInk),
          const SizedBox(width: 8),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  'HTTP $status · ${clientErrorSemanticLabelZh(status, errorCode: errorCode)}',
                  style: TextStyle(
                    color: t.warnInk,
                    fontSize: 12.5,
                    fontWeight: FontWeight.w600,
                  ),
                ),
                const SizedBox(height: 4),
                Text(
                  clientErrorExplanationZh(status, errorCode: errorCode),
                  style: TextStyle(color: t.ink, fontSize: 12, height: 1.45),
                ),
                if (message.isNotEmpty) ...[
                  const SizedBox(height: 4),
                  Text(
                    '上游返回信息：$message',
                    style: TextStyle(color: t.dim, fontSize: 11.5),
                  ),
                ],
              ],
            ),
          ),
        ],
      ),
    );
  }
}

/// Public for focused rendering tests; the drawer supplies the loaded detail.
class RequestTraceTimeline extends StatelessWidget {
  const RequestTraceTimeline({super.key, required this.detail});

  final RequestLogDetail detail;

  @override
  Widget build(BuildContext context) {
    final trace = detail.trace;
    if (trace.requiresFallback) {
      return _UnsupportedTrace(trace: trace);
    }
    return ListView(
      key: const Key('request-trace-timeline'),
      padding: const EdgeInsets.fromLTRB(20, 18, 20, 28),
      children: [
        if (trace.truncated)
          const _Notice(
            icon: Icons.content_cut,
            message: '轨迹过大，候选明细已由服务端截断；路由、请求事实与最终结果仍完整保留。',
          ),
        _TimelineSection(
          icon: Icons.route_outlined,
          title: '路由起点',
          child: _RouteStart(trace: trace),
        ),
        _TimelineSection(
          icon: Icons.fact_check_outlined,
          title: '请求事实',
          child: _RequestFacts(trace: trace),
        ),
        for (final attempt in trace.attempts)
          _TimelineSection(
            icon: Icons.replay_circle_filled_outlined,
            title: '尝试 ${attempt.seq}',
            subtitle: _attemptSubtitle(detail, attempt),
            child: _AttemptDetail(attempt: attempt),
          ),
        _TimelineSection(
          icon: Icons.flag_outlined,
          title: '最终结果',
          isLast: true,
          child: _FinalResult(detail: detail),
        ),
      ],
    );
  }
}

class _RouteStart extends StatelessWidget {
  const _RouteStart({required this.trace});

  final RouteTrace trace;

  @override
  Widget build(BuildContext context) {
    final route = trace.route;
    final retry = route.retry;
    final conditions = <String>[
      if (retry.transport) 'transport',
      for (final status in retry.statuses) 'status_$status',
      if (retry.status5xx) 'status_5xx',
    ];
    return _FactWrap(
      facts: [
        ('下游', _resource(route.downstream.name, route.downstream.id)),
        ('分组', _resource(route.policy.name, route.policy.id)),
        ('调度模式', policyModeLabel(route.policy.mode)),
        ('最大尝试', '${route.maxAttempts}'),
        ('重试条件', conditions.isEmpty ? '不重试' : conditions.join('、')),
        ('轮询偏移', trace.context.offsetUsed ? '${trace.context.offset}' : '未使用'),
        ('随机种子', '${trace.context.seed}'),
        ('活动上游', trace.context.activeUpstreamId ?? '—'),
      ],
    );
  }
}

class _RequestFacts extends StatelessWidget {
  const _RequestFacts({required this.trace});

  final RouteTrace trace;

  @override
  Widget build(BuildContext context) {
    final facts = trace.facts;
    return _FactWrap(
      facts: [
        ('协议', protocolLabel(facts.protocol)),
        ('流式', facts.stream ? '是' : '否'),
        ('请求字节', '${facts.rawBytes}'),
        ('估算输入 tokens', '${facts.estimatedInputTokens}'),
        ('声明输出 tokens', '${facts.declaredOutputTokens}'),
        ('会话键', facts.sessionKeyFound ? '已找到' : '未找到'),
        if (facts.sessionKeyHash?.isNotEmpty ?? false)
          ('会话键摘要', facts.sessionKeyHash!),
      ],
    );
  }
}

class _AttemptDetail extends StatelessWidget {
  const _AttemptDetail({required this.attempt});

  final AttemptTrace attempt;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final selection = attempt.selection;
    final outcome = attempt.outcome;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Wrap(
          spacing: 7,
          runSpacing: 6,
          children: [
            if (selection.matchedRule?.isNotEmpty ?? false)
              _Pill(
                label:
                    '命中规则 ${selection.matchedRule} (#${selection.ruleIndex ?? '—'})',
                color: t.primaryInk,
                background: t.primarySoft,
              ),
            if (selection.fallback.used)
              _Pill(
                label:
                    '后备排序 ${selection.fallback.order == null ? '' : policyModeLabelZh(selection.fallback.order!)}${selection.fallback.reason == null || selection.fallback.reason!.isEmpty ? '' : ' · ${fallbackReasonLabelZh(selection.fallback.reason)}'}',
                color: t.warnInk,
                background: t.warnSoft,
              ),
            if (selection.sessionHit)
              _Pill(
                label: '会话亲和命中',
                color: t.primaryInk,
                background: t.primarySoft,
              ),
          ],
        ),
        if (selection.candidates.isNotEmpty) ...[
          const SizedBox(height: 12),
          Text('候选与判定依据', style: _sectionLabelStyle(context)),
          const SizedBox(height: 6),
          Container(
            decoration: BoxDecoration(
              border: Border.all(color: t.border),
              borderRadius: BorderRadius.circular(8),
            ),
            clipBehavior: Clip.antiAlias,
            child: SingleChildScrollView(
              scrollDirection: Axis.horizontal,
              child: DataTable(
                headingRowColor: WidgetStatePropertyAll(t.bg),
                columnSpacing: 16,
                horizontalMargin: 12,
                dataRowMinHeight: 38,
                dataRowMaxHeight: 64,
                columns: const [
                  DataColumn(label: Text('顺位')),
                  DataColumn(label: Text('上游')),
                  DataColumn(label: Text('位置')),
                  DataColumn(label: Text('权重')),
                  DataColumn(label: Text('在途')),
                  DataColumn(label: Text('判定依据')),
                ],
                rows: [
                  for (final candidate in selection.candidates)
                    DataRow(
                      cells: [
                        DataCell(Text('${candidate.rank}')),
                        DataCell(
                          SizedBox(
                            width: 110,
                            child: Text(
                              _resource(candidate.name, candidate.upstreamId),
                              overflow: TextOverflow.ellipsis,
                            ),
                          ),
                        ),
                        DataCell(Text('${candidate.position}')),
                        DataCell(Text('${candidate.weight}')),
                        DataCell(Text('${candidate.inflight}')),
                        DataCell(
                          ConstrainedBox(
                            constraints: const BoxConstraints(maxWidth: 280),
                            child: Text(
                              _explanation(candidate.explain),
                              style: const TextStyle(fontSize: 11.5),
                            ),
                          ),
                        ),
                      ],
                    ),
                ],
              ),
            ),
          ),
        ],
        if (selection.excluded.isNotEmpty) ...[
          const SizedBox(height: 12),
          Text('排除列表', style: _sectionLabelStyle(context)),
          const SizedBox(height: 6),
          Wrap(
            spacing: 7,
            runSpacing: 7,
            children: [
              for (final excluded in selection.excluded)
                _ExclusionChip(excluded: excluded),
            ],
          ),
        ],
        if (selection.candidates.isEmpty && selection.excluded.isEmpty)
          Padding(
            padding: const EdgeInsets.only(bottom: 8),
            child: Text('没有可用候选', style: TextStyle(color: t.faint)),
          ),
        const SizedBox(height: 12),
        Text('尝试结果与重试判定', style: _sectionLabelStyle(context)),
        const SizedBox(height: 6),
        _FactWrap(
          facts: [
            ('开始时间', _stamp(outcome.startedAt)),
            ('HTTP 状态', '${outcome.status}'),
            if (isClientPassthroughStatus(outcome.status, ''))
              ('客户端语义', clientErrorSemanticLabelZh(outcome.status)),
            ('首字节', _milliseconds(outcome.ttfbMs)),
            ('总耗时', '${outcome.durationMs} ms'),
            ('错误类别', outcome.errorKind ?? '—'),
            ('已向客户端提交', outcome.committed ? '是' : '否'),
            ('触发冷却', outcome.cooled ? '是' : '否'),
            (
              '重试判定',
              '${retryDecisionLabelZh(outcome.retry.decision)} · ${retryReasonLabelZh(outcome.retry.reason)}',
            ),
          ],
        ),
      ],
    );
  }

  static String _explanation(CandidateExplanation explain) {
    String percent(double value) => '${(value * 100).toStringAsFixed(1)}%';
    final parts = <String>[
      if (explain.score != null) '评分 ${explain.score}',
      if (explain.estimatedCost != null) '估算成本 ${explain.estimatedCost}',
      if (explain.quotaUtilization != null)
        '配额利用率 ${percent(explain.quotaUtilization!)}',
      if (explain.estimatedTtft != null) '估算 TTFT ${explain.estimatedTtft}',
      if (explain.estimatedThroughput != null)
        '估算吞吐 ${explain.estimatedThroughput}',
      if (explain.coldStart != null) '冷启动 ${explain.coldStart! ? '是' : '否'}',
      if (explain.explore != null) '探索 ${explain.explore! ? '是' : '否'}',
      if (explain.affinityHit != null)
        '亲和命中 ${explain.affinityHit! ? '是' : '否'}',
      if (explain.weightShare != null) '权重占比 ${percent(explain.weightShare!)}',
      if (explain.note?.isNotEmpty ?? false) explain.note!,
    ];
    return parts.isEmpty ? '—' : parts.join('\n');
  }
}

class _ExclusionChip extends StatelessWidget {
  const _ExclusionChip({required this.excluded});

  final ExcludedTrace excluded;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final cooling = excluded.coolingUntil;
    return Row(
      key: Key('exclusion-${excluded.upstreamId}'),
      mainAxisSize: MainAxisSize.min,
      children: [
        ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 160),
          child: Text(
            _resource(excluded.name, excluded.upstreamId),
            overflow: TextOverflow.ellipsis,
            style: TextStyle(color: t.dim, fontSize: 11.5),
          ),
        ),
        const SizedBox(width: 5),
        ReasonChip(reason: excluded.reason, coolingUntil: cooling),
        if (cooling != null) ...[
          const SizedBox(width: 5),
          Text(
            '至 ${_stamp(cooling)}',
            style: TextStyle(color: t.faint, fontSize: 10.5),
          ),
        ],
      ],
    );
  }
}

class _FinalResult extends StatelessWidget {
  const _FinalResult({required this.detail});

  final RequestLogDetail detail;

  @override
  Widget build(BuildContext context) {
    final terminal = detail.trace.terminal;
    final passthrough =
        isClientPassthroughStatus(detail.status, detail.statusClass) ||
        detail.statusClass == 'client_error';
    final reasonText = passthrough && terminal.reason == 'completed'
        ? '透传上游客户端错误（流程结束）'
        : terminal.reason.isEmpty
        ? '—'
        : terminalReasonLabelZh(terminal.reason);
    return _FactWrap(
      facts: [
        ('终止原因', reasonText),
        if (passthrough)
          (
            '客户端错误语义',
            clientErrorSemanticLabelZh(
              detail.status,
              errorCode: terminal.errorCode ?? detail.errorCode,
            ),
          ),
        ('HTTP 状态', '${terminal.status}'),
        ('错误码', _errorCodeText(terminal.errorCode ?? detail.errorCode)),
        ('错误信息', detail.errorMessage ?? '—'),
        ('最终上游', detail.upstreamName ?? detail.upstreamId ?? '—'),
        ('尝试次数', '${detail.attempts}'),
        (
          'tokens',
          '输入 ${detail.inputTokens} / 输出 ${detail.outputTokens} / 缓存读取 ${detail.cacheReadTokens}',
        ),
      ],
    );
  }
}

class _CapturedBodies extends StatelessWidget {
  const _CapturedBodies({required this.detail});

  final RequestLogDetail detail;

  @override
  Widget build(BuildContext context) {
    const encoder = JsonEncoder.withIndent('  ');
    final request = detail.requestBody;
    final response = detail.responseBody;
    return ListView(
      padding: const EdgeInsets.all(20),
      children: [
        if (request != null) ...[
          Text('请求内容摘要', style: _sectionLabelStyle(context)),
          const SizedBox(height: 8),
          _CodeBlock(text: encoder.convert(request)),
          const SizedBox(height: 20),
        ],
        if (response != null) ...[
          Text('响应内容摘要', style: _sectionLabelStyle(context)),
          const SizedBox(height: 8),
          _CodeBlock(text: response),
        ],
      ],
    );
  }
}

class _CodeBlock extends StatelessWidget {
  const _CodeBlock({super.key, required this.text});

  final String text;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      width: double.infinity,
      padding: const EdgeInsets.all(12),
      decoration: BoxDecoration(
        color: t.bg,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(8),
      ),
      child: SelectableText(
        text,
        style: TextStyle(
          color: t.ink,
          fontFamily: AppConst.fontMono,
          fontSize: 11.5,
          height: 1.5,
        ),
      ),
    );
  }
}

class _UnsupportedTrace extends StatelessWidget {
  const _UnsupportedTrace({required this.trace});

  final RouteTrace trace;

  @override
  Widget build(BuildContext context) {
    const encoder = JsonEncoder.withIndent('  ');
    return ListView(
      padding: const EdgeInsets.all(20),
      children: [
        _Notice(
          icon: Icons.warning_amber_rounded,
          message:
              '轨迹 schema ${trace.schema} 高于前端支持的 ${RouteTrace.supportedSchema}，版本不匹配；已降级显示原始 JSON。',
        ),
        const SizedBox(height: 12),
        _CodeBlock(
          key: const Key('unsupported-trace-json'),
          text: encoder.convert(trace.toJson()),
        ),
      ],
    );
  }
}

class _Notice extends StatelessWidget {
  const _Notice({required this.icon, required this.message});

  final IconData icon;
  final String message;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      margin: const EdgeInsets.only(bottom: 14),
      padding: const EdgeInsets.all(10),
      decoration: BoxDecoration(
        color: t.warnSoft,
        borderRadius: BorderRadius.circular(8),
      ),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Icon(icon, size: 18, color: t.warnInk),
          const SizedBox(width: 8),
          Expanded(
            child: Text(
              message,
              style: TextStyle(color: t.warnInk, fontSize: 12),
            ),
          ),
        ],
      ),
    );
  }
}

class _TimelineSection extends StatelessWidget {
  const _TimelineSection({
    required this.icon,
    required this.title,
    required this.child,
    this.subtitle,
    this.isLast = false,
  });

  final IconData icon;
  final String title;
  final String? subtitle;
  final Widget child;
  final bool isLast;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Stack(
      children: [
        if (!isLast)
          Positioned(
            left: 13,
            top: 26,
            bottom: 0,
            child: Container(width: 1, color: t.border),
          ),
        Row(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            SizedBox(
              width: 30,
              child: Container(
                width: 26,
                height: 26,
                decoration: BoxDecoration(
                  color: t.primarySoft,
                  shape: BoxShape.circle,
                ),
                child: Icon(icon, size: 15, color: t.primaryInk),
              ),
            ),
            const SizedBox(width: 10),
            Expanded(
              child: Padding(
                padding: const EdgeInsets.only(bottom: 24),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    SizedBox(
                      height: 26,
                      child: Row(
                        children: [
                          Text(
                            title,
                            style: TextStyle(
                              color: t.ink,
                              fontWeight: FontWeight.w700,
                              fontSize: 13.5,
                            ),
                          ),
                          if (subtitle != null) ...[
                            const SizedBox(width: 8),
                            Flexible(
                              child: Text(
                                subtitle!,
                                overflow: TextOverflow.ellipsis,
                                style: TextStyle(
                                  color: t.faint,
                                  fontSize: 11.5,
                                ),
                              ),
                            ),
                          ],
                        ],
                      ),
                    ),
                    const SizedBox(height: 8),
                    child,
                  ],
                ),
              ),
            ),
          ],
        ),
      ],
    );
  }
}

class _FactWrap extends StatelessWidget {
  const _FactWrap({required this.facts});

  final List<(String, String)> facts;

  @override
  Widget build(BuildContext context) {
    return Wrap(
      spacing: 8,
      runSpacing: 8,
      children: [
        for (final fact in facts) _Fact(label: fact.$1, value: fact.$2),
      ],
    );
  }
}

class _Fact extends StatelessWidget {
  const _Fact({required this.label, required this.value});

  final String label;
  final String value;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      constraints: const BoxConstraints(minWidth: 118, maxWidth: 245),
      padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 8),
      decoration: BoxDecoration(
        color: t.bg,
        borderRadius: BorderRadius.circular(7),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(label, style: TextStyle(color: t.faint, fontSize: 10.5)),
          const SizedBox(height: 3),
          Text(value, style: TextStyle(color: t.ink, fontSize: 12)),
        ],
      ),
    );
  }
}

class _Pill extends StatelessWidget {
  const _Pill({
    required this.label,
    required this.color,
    required this.background,
  });

  final String label;
  final Color color;
  final Color background;

  @override
  Widget build(BuildContext context) {
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 4),
      decoration: BoxDecoration(
        color: background,
        borderRadius: BorderRadius.circular(6),
      ),
      child: Text(label, style: TextStyle(color: color, fontSize: 11.5)),
    );
  }
}

TextStyle _sectionLabelStyle(BuildContext context) => TextStyle(
  color: context.tokens.dim,
  fontWeight: FontWeight.w600,
  fontSize: 12,
);

String _resource(String name, String id) {
  if (name.isNotEmpty && id.isNotEmpty && name != id) return '$name ($id)';
  if (name.isNotEmpty) return name;
  return id.isEmpty ? '—' : id;
}

String _milliseconds(int? value) => value == null ? '—' : '$value ms';

String _stamp(DateTime? value) {
  if (value == null) return '—';
  final local = value.toLocal();
  String two(int number) => number.toString().padLeft(2, '0');
  return '${local.year}-${two(local.month)}-${two(local.day)} '
      '${two(local.hour)}:${two(local.minute)}:${two(local.second)}';
}

String? _attemptSubtitle(RequestLogDetail detail, AttemptTrace attempt) {
  final chosen = attempt.chosen;
  if (chosen == null || chosen.isEmpty) return null;
  final name = _resolveAttemptUpstreamName(detail, attempt, chosen);
  return '选择 $name';
}

String _resolveAttemptUpstreamName(
  RequestLogDetail detail,
  AttemptTrace attempt,
  String chosen,
) {
  // ① DB 尝试行（AttemptRow）：同 seq 且 upstreamId 匹配优先，其次同 seq 有名称。
  for (final row in detail.attemptRows) {
    if (row.seq == attempt.seq &&
        row.upstreamName.isNotEmpty &&
        (row.upstreamId == chosen || row.upstreamId.isEmpty)) {
      return row.upstreamName;
    }
  }
  for (final row in detail.attemptRows) {
    if (row.seq == attempt.seq && row.upstreamName.isNotEmpty) {
      return row.upstreamName;
    }
  }
  // ② 本次候选快照中 upstreamId 对应的名称。
  for (final candidate in attempt.selection.candidates) {
    if (candidate.upstreamId == chosen && candidate.name.isNotEmpty) {
      return candidate.name;
    }
  }
  // ③ 日志最终上游名称兜底（仅最后一次/唯一尝试或 upstreamId 一致）。
  final traceAttempts = detail.trace.attempts;
  final isLast =
      traceAttempts.isEmpty || identical(attempt, traceAttempts.last);
  final upstreamName = detail.upstreamName;
  if (upstreamName != null &&
      upstreamName.isNotEmpty &&
      (isLast || traceAttempts.length == 1 || detail.upstreamId == chosen)) {
    return upstreamName;
  }
  // ④ 短 ID 兜底，避免完整 UUID 独占一行。
  return chosen.length > 12 ? '${chosen.substring(0, 8)}…' : chosen;
}

String _errorCodeText(String? code) {
  final label = errorCodeLabelZh(code);
  if (label.isEmpty) return '—';
  final raw = code!.trim();
  return label == raw ? label : '$label（$raw）';
}
