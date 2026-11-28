import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/collapsible_section.dart';
import '../ui/feedback.dart';
import '../ui/styled_dropdown.dart';
import '../ui/summary_band.dart';
import 'downstream_form.dart';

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

  @override
  void didUpdateWidget(DryRunPanel oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.downstreamId != widget.downstreamId) {
      _selection = null;
      _error = null;
    }
  }

  Future<void> _run() async {
    if (_busy) return;
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      final selection = await widget.client.dryRun(
        widget.downstreamId,
        _protocol,
      );
      if (!mounted) return;
      setState(() => _selection = selection);
    } catch (error) {
      if (mounted) setState(() => _error = error);
    } finally {
      if (mounted) setState(() => _busy = false);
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
                  _result(context, _selection!),
                ],
              ],
            ),
          ),
        ),
      ),
    );
  }

  Widget _result(BuildContext context, Selection selection) {
    final t = context.tokens;
    return Container(
      padding: const EdgeInsets.all(12),
      decoration: BoxDecoration(
        color: t.bg,
        borderRadius: BorderRadius.circular(10),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        mainAxisSize: MainAxisSize.min,
        children: [
          Wrap(
            spacing: 8,
            runSpacing: 6,
            crossAxisAlignment: WrapCrossAlignment.center,
            children: [
              Text(
                '策略 ${selection.policyName}',
                style: TextStyle(
                  fontSize: 13,
                  fontWeight: FontWeight.w600,
                  color: t.ink,
                ),
              ),
              StatusPill(
                label: policyModeLabel(selection.mode),
                color: t.primaryInk,
                background: t.primarySoft,
              ),
            ],
          ),
          const SizedBox(height: 8),
          Wrap(
            spacing: 14,
            runSpacing: 5,
            children: [
              _metric('实际顺序', selectionOrderLabel(selection.effectiveOrder)),
              _metric(
                '尝试上限',
                selection.mode == 'custom' && selection.maxAttempts > 0
                    ? '${selection.maxAttempts} 次'
                    : '全部有效候选',
              ),
              _metric('本次偏移', '${selection.offset}'),
            ],
          ),
          const SizedBox(height: 6),
          Text(
            '策略 ID：${selection.policyId}',
            style: TextStyle(fontSize: 11, color: t.faint),
          ),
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
                '没有可用候选。请检查上游协议、策略与成员启停及冷却状态。',
                style: TextStyle(fontSize: 12, color: t.faint),
              ),
            )
          else
            for (var index = 0; index < selection.candidates.length; index++)
              _candidate(selection.candidates[index], index),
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
            for (final excluded in selection.excluded) _excluded(excluded),
          ],
        ],
      ),
    );
  }

  Widget _metric(String label, String value) {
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
  }

  Widget _candidate(Candidate candidate, int index) {
    final t = context.tokens;
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 5),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          CircleAvatar(
            radius: 12,
            backgroundColor: t.primarySoft,
            child: Text(
              '${index + 1}',
              style: TextStyle(fontSize: 11, color: t.primaryInk),
            ),
          ),
          const SizedBox(width: 9),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  '${candidate.policyName} / ${candidate.name}',
                  style: TextStyle(
                    fontSize: 12.5,
                    fontWeight: FontWeight.w500,
                    color: t.ink,
                  ),
                ),
                const SizedBox(height: 2),
                Text(
                  '${candidate.nativeModel} · ${protocolLabel(candidate.protocol)} · 成员位置 ${candidate.upstreamPosition}',
                  style: TextStyle(fontSize: 11, color: t.faint),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }

  Widget _excluded(ExcludedUpstream excluded) {
    final t = context.tokens;
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 5),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Expanded(
            child: Text(
              excluded.policyName.isEmpty
                  ? excluded.name
                  : '${excluded.policyName} / ${excluded.name}',
              style: TextStyle(fontSize: 12, color: t.dim),
            ),
          ),
          const SizedBox(width: 8),
          Flexible(
            child: StatusPill(
              label: exclusionReasonLabel(excluded.reason),
              color: t.warn,
              background: t.warn.withValues(alpha: .12),
            ),
          ),
        ],
      ),
    );
  }
}
