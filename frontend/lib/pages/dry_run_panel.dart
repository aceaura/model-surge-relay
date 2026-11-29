import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/collapsible_section.dart';
import '../ui/feedback.dart';
import '../ui/json_field.dart';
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
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      final selection = await widget.client.dryRun(
        widget.downstreamId,
        _protocol,
        headers: headers!,
        body: body!,
        seed: seed,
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
      key: const Key('dry-run-result'),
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
              _metric('实际顺序', policyModeLabel(selection.effectiveOrder)),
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
              _metric(
                '找到会话键',
                switch (selection.sessionKeyFound) {
                  true => '是',
                  false => '否',
                  null => '—',
                },
              ),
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
                Wrap(
                  spacing: 8,
                  runSpacing: 2,
                  crossAxisAlignment: WrapCrossAlignment.center,
                  children: [
                    Text(
                      '${candidate.policyName} / ${candidate.name}',
                      style: TextStyle(
                        fontSize: 12.5,
                        fontWeight: FontWeight.w500,
                        color: t.ink,
                      ),
                    ),
                    if (candidate.active)
                      StatusPill(
                        label: '活动首选',
                        color: t.dim,
                        background: t.surface,
                      ),
                  ],
                ),
                const SizedBox(height: 2),
                Text(
                  '${candidate.nativeModel} · ${protocolLabel(candidate.protocol)} · 成员位置 ${candidate.upstreamPosition}',
                  style: TextStyle(fontSize: 11, color: t.faint),
                ),
                const SizedBox(height: 2),
                Text(
                  '权重 ${candidate.weight} · 在途 ${candidate.inflight?.toString() ?? '—'} · 评分 ${candidate.score?.toString() ?? '—'}',
                  style: TextStyle(fontSize: 11, color: t.faint),
                ),
                const SizedBox(height: 2),
                Text(
                  '调度原因：${candidate.reason.isEmpty ? '—' : candidate.reason}',
                  style: TextStyle(fontSize: 11, color: t.dim),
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
