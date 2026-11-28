import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/collapsible_section.dart';
import '../ui/feedback.dart';
import '../ui/styled_dropdown.dart';
import '../ui/summary_band.dart';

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

  Future<void> _run() async {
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
      subtitle: '只读已保存配置，不访问真实上游，也不写运行态',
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
                Row(
                  children: [
                    SizedBox(
                      width: 280,
                      child: StyledDropdown(
                        key: const Key('dry-run-protocol-field'),
                        value: _protocol,
                        options: protocols,
                        labelOf: protocolLabel,
                        decoration: const InputDecoration(
                          labelText: '入口协议',
                          border: OutlineInputBorder(),
                        ),
                        onChanged: (value) => setState(() {
                          _protocol = value ?? _protocol;
                          _selection = null;
                          _error = null;
                        }),
                      ),
                    ),
                    const SizedBox(width: 12),
                    BusyButton(
                      busy: _busy,
                      onPressed: _run,
                      child: const Text('安全试运行'),
                    ),
                  ],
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
                '没有可用候选。请检查 Upstream 协议、启用状态与冷却状态。',
                style: TextStyle(fontSize: 12, color: t.faint),
              ),
            )
          else
            for (var index = 0; index < selection.candidates.length; index++)
              _candidate(selection.candidates[index], index),
          if (selection.excluded.isNotEmpty) ...[
            const Divider(height: 22),
            Text(
              '排除上游',
              style: TextStyle(
                fontSize: 12.5,
                fontWeight: FontWeight.w600,
                color: t.ink,
              ),
            ),
            const SizedBox(height: 6),
            for (final excluded in selection.excluded)
              Padding(
                padding: const EdgeInsets.symmetric(vertical: 4),
                child: Row(
                  children: [
                    Expanded(
                      child: Text(
                        excluded.groupName.isEmpty
                            ? excluded.name
                            : '${excluded.groupName} / ${excluded.name}',
                        style: TextStyle(fontSize: 12, color: t.dim),
                      ),
                    ),
                    StatusPill(
                      label: exclusionReasonLabel(excluded.reason),
                      color: t.warn,
                      background: t.warn.withValues(alpha: .12),
                    ),
                  ],
                ),
              ),
          ],
        ],
      ),
    );
  }

  Widget _candidate(Candidate candidate, int index) {
    final t = context.tokens;
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 4),
      child: Row(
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
            child: Text(
              '${candidate.groupName} / ${candidate.name} · ${candidate.nativeModel}',
              style: TextStyle(
                fontSize: 12.5,
                fontWeight: FontWeight.w500,
                color: t.ink,
              ),
            ),
          ),
          Text(
            '组优先级 ${candidate.groupPosition} · 上游优先级 ${candidate.upstreamPosition}',
            style: TextStyle(fontSize: 11, color: t.faint),
          ),
        ],
      ),
    );
  }
}
