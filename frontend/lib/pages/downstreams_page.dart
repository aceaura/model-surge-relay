import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/draft_guard.dart';
import '../ui/feedback.dart';
import '../ui/hover_card.dart';
import '../ui/page_header.dart';
import '../ui/summary_band.dart';
import 'downstream_form.dart';
import 'dry_run_panel.dart';

/// 公开下游模型管理。每个出口模型只引用一个 Policy，策略成员与顺序由
/// 策略页统一维护；本页不再持有任何 Downstream ↔ Group 绑定草稿。
class DownstreamsPage extends StatefulWidget {
  const DownstreamsPage({
    super.key,
    required this.client,
    required this.onOpenSettings,
    this.active = true,
    this.draftRegistry,
  });

  final ApiClient client;
  final VoidCallback onOpenSettings;
  final bool active;
  final DraftGuardRegistry? draftRegistry;

  @override
  DownstreamsPageState createState() => DownstreamsPageState();
}

class DownstreamsPageState extends State<DownstreamsPage> {
  List<Downstream>? _downstreams;
  List<Policy> _policies = const [];
  Object? _error;
  bool _loading = false;
  bool _refreshing = false;
  final _mutating = <String>{};
  final _dryRunExpanded = <String>{};

  final _searchController = TextEditingController();
  String _query = '';
  bool _hideDisabled = false;

  bool _showForm = false;
  bool _formDirty = false;
  bool _formBusy = false;
  Downstream? _editing;
  Downstream? _copyFrom;

  @override
  void initState() {
    super.initState();
    widget.draftRegistry?.register('downstreams', confirmLeave);
    // IndexedStack 中的后台页不抢首次连接请求，首次激活时再加载。
    if (widget.active) _load();
  }

  @override
  void didUpdateWidget(DownstreamsPage oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.draftRegistry != widget.draftRegistry) {
      oldWidget.draftRegistry?.unregister('downstreams', confirmLeave);
      widget.draftRegistry?.register('downstreams', confirmLeave);
    }
    if (!oldWidget.active && widget.active) _load();
  }

  @override
  void dispose() {
    widget.draftRegistry?.unregister('downstreams', confirmLeave);
    _searchController.dispose();
    super.dispose();
  }

  bool get hasDirtyDraft => _showForm && _formDirty;

  Future<bool> confirmLeave(String action) async {
    if (!_showForm) return true;
    if (_formBusy) return false;
    if (_formDirty && !await confirmDiscard(context, action: action)) {
      return false;
    }
    if (!mounted) return false;
    setState(() {
      _showForm = false;
      _formDirty = false;
      _editing = null;
      _copyFrom = null;
    });
    return true;
  }

  Future<void> _load() async {
    // 自动激活刷新和手动重试都不能覆盖正在编辑或提交的草稿。
    if (_loading || _formDirty || _formBusy) return;
    _loading = true;
    setState(() {
      _refreshing = true;
      _error = null;
    });
    try {
      final downstreams = await widget.client.listDownstreams();
      final policies = await widget.client.listPolicies();
      if (!mounted || _formDirty || _formBusy) return;
      setState(() {
        _downstreams = downstreams;
        _policies = policies;
      });
    } catch (error) {
      if (mounted) setState(() => _error = error);
    } finally {
      if (mounted) setState(() => _refreshing = false);
      _loading = false;
    }
  }

  List<Downstream> get _visible {
    final keywords = _query
        .toLowerCase()
        .split(RegExp(r'\s+'))
        .where((keyword) => keyword.isNotEmpty)
        .toList();
    return (_downstreams ?? const <Downstream>[]).where((downstream) {
      final fields = [
        downstream.name.toLowerCase(),
        downstream.note.toLowerCase(),
        downstream.policyName.toLowerCase(),
        downstream.policyMode.toLowerCase(),
        policyModeLabel(downstream.policyMode).toLowerCase(),
        downstream.enabled ? '启用' : '禁用',
      ];
      final searchHit = keywords.every(
        (keyword) => fields.any((field) => field.contains(keyword)),
      );
      return searchHit && (!_hideDisabled || downstream.enabled);
    }).toList();
  }

  void _openCreate() {
    if (_refreshing || _downstreams == null || _policies.isEmpty) return;
    setState(() {
      _editing = null;
      _copyFrom = null;
      _formDirty = false;
      _showForm = true;
    });
  }

  void _openEdit(Downstream downstream) {
    if (_refreshing) return;
    setState(() {
      _editing = downstream;
      _copyFrom = null;
      _formDirty = false;
      _showForm = true;
    });
  }

  void _openCopy(Downstream downstream) {
    if (_refreshing || _policies.isEmpty) return;
    setState(() {
      _editing = null;
      _copyFrom = downstream;
      _formDirty = false;
      _showForm = true;
    });
  }

  void _formDone(bool saved) {
    final editing = _editing != null;
    setState(() {
      _showForm = false;
      _formDirty = false;
      _formBusy = false;
      _editing = null;
      _copyFrom = null;
    });
    if (saved) {
      showInfo(context, editing ? '下游配置已保存' : '下游已创建');
      _load();
    }
  }

  Future<void> _toggle(Downstream downstream) async {
    if (_mutating.contains(downstream.id)) return;
    setState(() => _mutating.add(downstream.id));
    try {
      final saved = await widget.client.updateDownstream(
        DownstreamDraft.fromDownstream(
          downstream,
        ).copyWith(enabled: !downstream.enabled),
      );
      if (!mounted) return;
      setState(() {
        _downstreams = [
          for (final item in _downstreams ?? const <Downstream>[])
            if (item.id == downstream.id) saved else item,
        ];
      });
      showInfo(
        context,
        '${downstream.name} 已${downstream.enabled ? '停用' : '启用'}',
      );
    } catch (error) {
      if (mounted) showError(context, error);
    } finally {
      if (mounted) setState(() => _mutating.remove(downstream.id));
    }
  }

  Future<void> _delete(Downstream downstream) async {
    if (_mutating.contains(downstream.id)) return;
    final confirmed = await confirm(
      context,
      title: '删除下游 ${downstream.name}？',
      message: '只删除公开模型及其唯一策略引用；策略、上游和运行态不会被删除。客户端对此模型名的请求将立即失败。',
      confirmLabel: '确认删除',
    );
    if (!confirmed || !mounted) return;
    setState(() => _mutating.add(downstream.id));
    try {
      await widget.client.deleteDownstream(downstream.id);
      if (!mounted) return;
      setState(() {
        _downstreams = [
          for (final item in _downstreams ?? const <Downstream>[])
            if (item.id != downstream.id) item,
        ];
        _dryRunExpanded.remove(downstream.id);
      });
      showInfo(context, '${downstream.name} 已删除');
    } catch (error) {
      if (mounted) showError(context, error);
    } finally {
      if (mounted) setState(() => _mutating.remove(downstream.id));
    }
  }

  void _toggleDryRun(Downstream downstream) {
    setState(() {
      if (!_dryRunExpanded.add(downstream.id)) {
        _dryRunExpanded.remove(downstream.id);
      }
    });
  }

  @override
  Widget build(BuildContext context) {
    if (_showForm) {
      return DownstreamForm(
        key: ValueKey(
          _editing != null
              ? 'edit-${_editing!.id}'
              : _copyFrom != null
              ? 'copy-${_copyFrom!.id}'
              : 'create',
        ),
        client: widget.client,
        policies: _policies,
        editing: _editing,
        copyFrom: _copyFrom,
        onDone: _formDone,
        onDirtyChanged: (dirty) => _formDirty = dirty,
        onBusyChanged: (busy) => _formBusy = busy,
      );
    }

    final downstreams = _downstreams;
    if (downstreams == null && _error == null) {
      // 常驻后台页尚未首次激活时不渲染永久 spinner。
      if (!widget.active) return const SizedBox.shrink();
      return const Center(child: CircularProgressIndicator());
    }
    if (downstreams == null) {
      return ErrorPanel(
        error: _error!,
        onRetry: _load,
        onOpenSettings: widget.onOpenSettings,
      );
    }

    final visible = _visible;
    final enabled = downstreams.where((item) => item.enabled).length;
    return Column(
      children: [
        PageHeader(
          title: '下游',
          crumb: '管理',
          count: downstreams.length,
          trailing: [
            FilledButton.icon(
              key: const Key('downstreams-create'),
              onPressed: _refreshing || _policies.isEmpty ? null : _openCreate,
              icon: const Icon(Icons.add, size: 16),
              label: const Text('新建下游'),
            ),
          ],
        ),
        SummaryBand(
          summary: '已配置 ${downstreams.length} 个下游',
          stats: [
            BandStat('启用', enabled, tone: BandTone.success),
            BandStat('禁用', downstreams.length - enabled),
            for (var index = 0; index < selectionOrders.length; index++)
              if (downstreams.any(
                (item) => item.policyMode == selectionOrders[index],
              ))
                BandStat(
                  policyModeLabel(selectionOrders[index]),
                  downstreams
                      .where(
                        (item) => item.policyMode == selectionOrders[index],
                      )
                      .length,
                  tone: switch (index) {
                    0 => BandTone.primary,
                    1 => BandTone.violet,
                    _ => BandTone.warn,
                  },
                ),
          ],
          searchHint: '搜索公开模型、策略或备注，空格分隔多关键字取交集',
          controller: _searchController,
          clickableStats: true,
          onSearch: (value) => setState(() => _query = value),
          trailing: IconButton(
            key: const Key('downstreams-toggle-disabled'),
            tooltip: _hideDisabled ? '显示已停用下游' : '隐藏已停用下游',
            icon: Icon(
              _hideDisabled
                  ? Icons.visibility_outlined
                  : Icons.visibility_off_outlined,
              size: 18,
              color: context.tokens.faint,
            ),
            splashRadius: 18,
            visualDensity: VisualDensity.compact,
            onPressed: () => setState(() => _hideDisabled = !_hideDisabled),
          ),
        ),
        if (_error != null)
          Padding(
            padding: const EdgeInsets.fromLTRB(24, 0, 24, 12),
            child: Row(
              children: [
                Expanded(
                  child: Text(
                    describeError(_error!),
                    style: TextStyle(color: context.tokens.danger),
                  ),
                ),
                TextButton(onPressed: _load, child: const Text('重试')),
              ],
            ),
          ),
        if (_policies.isEmpty)
          Padding(
            padding: const EdgeInsets.fromLTRB(24, 0, 24, 12),
            child: _noPolicyGuidance(),
          ),
        Expanded(
          child: downstreams.isEmpty
              ? _empty(
                  _policies.isEmpty
                      ? '请先在「策略」页创建策略，再回来配置公开下游模型。'
                      : '还没有下游，点击右上角新建公开模型。',
                )
              : visible.isEmpty
              ? _empty('没有符合当前搜索与过滤条件的下游。')
              : ListView.separated(
                  padding: const EdgeInsets.fromLTRB(24, 0, 24, 24),
                  itemCount: visible.length,
                  separatorBuilder: (_, _) => const SizedBox(height: 12),
                  itemBuilder: (context, index) => _cardItem(visible[index]),
                ),
        ),
      ],
    );
  }

  Widget _noPolicyGuidance() {
    final t = context.tokens;
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 11),
      decoration: BoxDecoration(
        color: t.warn.withValues(alpha: .08),
        border: Border.all(color: t.warn.withValues(alpha: .3)),
        borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
      ),
      child: Row(
        children: [
          Icon(Icons.alt_route, size: 18, color: t.warn),
          const SizedBox(width: 10),
          Expanded(
            child: Text(
              '还没有可用策略。请先到「策略」页创建策略；每个下游必须选择恰好一个策略。',
              style: TextStyle(fontSize: 12.5, color: t.dim),
            ),
          ),
        ],
      ),
    );
  }

  Widget _empty(String message) => Center(
    child: Padding(
      padding: const EdgeInsets.all(24),
      child: Text(
        message,
        textAlign: TextAlign.center,
        style: TextStyle(color: context.tokens.faint),
      ),
    ),
  );

  Widget _cardItem(Downstream downstream) {
    final expanded = _dryRunExpanded.contains(downstream.id);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        _card(downstream),
        if (expanded)
          Padding(
            padding: const EdgeInsets.only(top: 12),
            child: DryRunPanel(
              key: ValueKey('dry-run-${downstream.id}'),
              client: widget.client,
              downstreamId: downstream.id,
            ),
          ),
      ],
    );
  }

  Widget _card(Downstream downstream) {
    final t = context.tokens;
    final busy = _mutating.contains(downstream.id);
    final dryRunOpen = _dryRunExpanded.contains(downstream.id);
    return HoverCard(
      key: ValueKey('downstream-${downstream.id}'),
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 14),
        child: Row(
          children: [
            CircleAvatar(
              radius: 20,
              backgroundColor: t.primarySoft,
              child: Icon(Icons.public_outlined, size: 20, color: t.primaryInk),
            ),
            const SizedBox(width: 13),
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Row(
                    children: [
                      Flexible(
                        child: Text(
                          downstream.name,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(
                            fontSize: 15,
                            fontWeight: FontWeight.w600,
                            color: t.ink,
                          ),
                        ),
                      ),
                      const SizedBox(width: 8),
                      StatusPill(
                        label: policyModeLabel(downstream.policyMode),
                        color: t.primaryInk,
                        background: t.primarySoft,
                      ),
                    ],
                  ),
                  const SizedBox(height: 5),
                  Text(
                    '策略 ${downstream.policyName} · ${downstream.upstreamCount} 个上游成员',
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 12, color: t.dim),
                  ),
                  const SizedBox(height: 3),
                  Text(
                    downstream.note.isEmpty ? '无备注' : downstream.note,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 11.5, color: t.faint),
                  ),
                ],
              ),
            ),
            const SizedBox(width: 8),
            if (busy)
              const SizedBox(
                width: 30,
                height: 24,
                child: Center(
                  child: SizedBox(
                    width: 18,
                    height: 18,
                    child: CircularProgressIndicator(strokeWidth: 2),
                  ),
                ),
              )
            else
              Switch(
                key: Key('downstream-toggle-${downstream.id}'),
                value: downstream.enabled,
                onChanged: (_) => _toggle(downstream),
              ),
            _action(
              Icons.edit_outlined,
              '编辑下游',
              busy || _refreshing ? null : () => _openEdit(downstream),
              t,
            ),
            _action(
              Icons.copy_outlined,
              '拷贝创建',
              busy || _refreshing || _policies.isEmpty
                  ? null
                  : () => _openCopy(downstream),
              t,
            ),
            _action(
              dryRunOpen ? Icons.science : Icons.science_outlined,
              dryRunOpen ? '收起 dry-run' : '路由 dry-run',
              busy ? null : () => _toggleDryRun(downstream),
              t,
            ),
            _action(
              Icons.delete_outline,
              '删除下游',
              busy ? null : () => _delete(downstream),
              t,
              danger: true,
            ),
          ],
        ),
      ),
    );
  }

  Widget _action(
    IconData icon,
    String tooltip,
    VoidCallback? onPressed,
    AppTokens t, {
    bool danger = false,
  }) => IconButton(
    tooltip: tooltip,
    icon: Icon(icon, size: 18, color: danger ? t.danger : t.faint),
    splashRadius: 18,
    visualDensity: VisualDensity.compact,
    onPressed: onPressed,
  );
}
