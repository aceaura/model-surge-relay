import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/draft_guard.dart';
import '../ui/feedback.dart';
import '../ui/hover_card.dart';
import '../ui/page_header.dart';
import '../ui/summary_band.dart';
import 'policy_form.dart';

/// 策略中心：Upstream 同款页头、摘要搜索带和纵向 HoverCard 列表。
/// 列表只展示摘要；编辑、拷贝和启停先读取详情，再使用同一聚合写契约，
/// 避免用列表中的空成员投影覆盖服务端有序绑定。
class PoliciesPage extends StatefulWidget {
  const PoliciesPage({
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
  PoliciesPageState createState() => PoliciesPageState();
}

class PoliciesPageState extends State<PoliciesPage> {
  List<Policy>? _policies;
  List<Upstream> _upstreams = const [];
  Object? _error;
  bool _loading = false;
  bool _refreshing = false;
  final _mutating = <String>{};

  final _searchController = TextEditingController();
  String _query = '';
  bool _hideDisabled = false;

  bool _showForm = false;
  bool _formDirty = false;
  bool _formBusy = false;
  Policy? _editing;
  Policy? _copyFrom;

  @override
  void initState() {
    super.initState();
    widget.draftRegistry?.register('policies', confirmLeave);
    // IndexedStack 的后台页不抢首次连接请求。
    if (widget.active) _load();
  }

  @override
  void didUpdateWidget(PoliciesPage oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.draftRegistry != widget.draftRegistry) {
      oldWidget.draftRegistry?.unregister('policies', confirmLeave);
      widget.draftRegistry?.register('policies', confirmLeave);
    }
    // 无脏草稿时重新激活刷新策略、上游目录与引用计数；脏表单绝不重载覆盖。
    if (!oldWidget.active && widget.active) _load();
  }

  @override
  void dispose() {
    widget.draftRegistry?.unregister('policies', confirmLeave);
    _searchController.dispose();
    super.dispose();
  }

  bool get hasDirtyDraft => _showForm && _formDirty;

  Future<bool> confirmLeave(String action) async {
    if (!_showForm) return true;
    // 聚合写进行中不允许切页、切实体、取消或更换连接。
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
    if (_loading || _formDirty || _formBusy) return;
    _loading = true;
    setState(() {
      _refreshing = true;
      _error = null;
    });
    try {
      final policies = await widget.client.listPolicies();
      final upstreams = await widget.client.listUpstreams();
      // 请求期间产生的草稿优先于快照，不能用旧响应覆盖。
      if (!mounted || _formDirty || _formBusy) return;
      setState(() {
        _policies = policies;
        _upstreams = upstreams;
      });
    } catch (error) {
      if (mounted) setState(() => _error = error);
    } finally {
      if (mounted) setState(() => _refreshing = false);
      _loading = false;
    }
  }

  List<Policy> get _visible {
    final keywords = _query
        .toLowerCase()
        .split(RegExp(r'\s+'))
        .where((keyword) => keyword.isNotEmpty)
        .toList();
    return (_policies ?? const <Policy>[]).where((policy) {
      final fields = [
        policy.name.toLowerCase(),
        policy.note.toLowerCase(),
        policy.mode.toLowerCase(),
        policyModeLabel(policy.mode).toLowerCase(),
        '${policy.upstreamCount}',
        '${policy.downstreamCount}',
        policy.enabled ? '启用' : '禁用',
      ];
      final searchHit = keywords.every(
        (keyword) => fields.any((field) => field.contains(keyword)),
      );
      return searchHit && (!_hideDisabled || policy.enabled);
    }).toList();
  }

  void _openCreate() {
    if (_refreshing || _policies == null) return;
    setState(() {
      _editing = null;
      _copyFrom = null;
      _formDirty = false;
      _formBusy = false;
      _showForm = true;
    });
  }

  Future<void> _openDetail(Policy policy, {required bool copy}) async {
    if (_refreshing || _mutating.contains(policy.id)) return;
    setState(() => _mutating.add(policy.id));
    try {
      final detail = await widget.client.getPolicy(policy.id);
      if (!mounted) return;
      setState(() {
        _editing = copy ? null : detail;
        _copyFrom = copy ? detail : null;
        _formDirty = false;
        _formBusy = false;
        _showForm = true;
      });
    } catch (error) {
      if (mounted) showError(context, error);
    } finally {
      if (mounted) setState(() => _mutating.remove(policy.id));
    }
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
      showInfo(context, editing ? '策略配置已保存' : '策略已创建');
      _load();
    }
  }

  Policy _preserveSummaryCounts(Policy detail, Policy summary) => Policy(
    id: detail.id,
    name: detail.name,
    note: detail.note,
    enabled: detail.enabled,
    mode: detail.mode,
    custom: detail.custom,
    upstreams: detail.upstreams,
    // 详情/PUT 响应不含列表统计；启停不改变成员或下游引用。
    upstreamCount: summary.upstreamCount,
    downstreamCount: summary.downstreamCount,
    createdAt: detail.createdAt,
    updatedAt: detail.updatedAt,
  );

  Future<void> _toggle(Policy policy) async {
    if (_mutating.contains(policy.id)) return;
    setState(() => _mutating.add(policy.id));
    try {
      // 列表不含完整 upstreams，必须基于详情做聚合 PUT，保留模式与成员原值。
      final detail = await widget.client.getPolicy(policy.id);
      final saved = _preserveSummaryCounts(
        await widget.client.updatePolicy(
          PolicyDraft.fromPolicy(detail).copyWith(enabled: !policy.enabled),
        ),
        policy,
      );
      if (!mounted) return;
      setState(() {
        _policies = [
          for (final item in _policies ?? const <Policy>[])
            if (item.id == policy.id) saved else item,
        ];
      });
      showInfo(context, '${policy.name} 已${policy.enabled ? '停用' : '启用'}');
    } catch (error) {
      if (mounted) showError(context, error);
    } finally {
      if (mounted) setState(() => _mutating.remove(policy.id));
    }
  }

  Future<Object> _deleteError(Policy policy, Object error) async {
    if (error is! ValidationException || error.status != 409) return error;
    try {
      // ValidationException 当前只暴露 message；若名称仅在 details 中，使用
      // 公开下游列表补齐，而不改变共享 API 错误模型。
      final downstreams = await widget.client.listDownstreams();
      final names = [
        for (final downstream in downstreams)
          if (downstream.policyId == policy.id) downstream.name,
      ];
      if (names.isEmpty) return error;
      return '${describeError(error)}\n引用下游：${names.join('、')}';
    } catch (_) {
      return error; // 回退查询失败时仍展示原始 409，绝不掩盖删除错误。
    }
  }

  Future<void> _delete(Policy policy) async {
    if (_mutating.contains(policy.id)) return;
    final confirmed = await confirm(
      context,
      title: '删除策略 ${policy.name}？',
      message: policy.downstreamCount == 0
          ? '只删除策略、成员绑定和轮询游标，不删除上游或其运行态。该操作不可撤销。'
          : '该策略当前有 ${policy.downstreamCount} 个下游引用；仍存在引用时服务端会拒绝删除。该操作不可撤销。',
      confirmLabel: '确认删除',
    );
    if (!confirmed || !mounted) return;
    setState(() => _mutating.add(policy.id));
    try {
      await widget.client.deletePolicy(policy.id);
      if (!mounted) return;
      setState(() {
        _policies = [
          for (final item in _policies ?? const <Policy>[])
            if (item.id != policy.id) item,
        ];
        _error = null;
      });
      showInfo(context, '${policy.name} 已删除');
    } catch (error) {
      // 409 优先补齐引用下游名称，并同时保留 Toast 与全局错误区。
      final displayError = await _deleteError(policy, error);
      if (mounted) {
        setState(() => _error = displayError);
        showError(context, displayError);
      }
    } finally {
      if (mounted) setState(() => _mutating.remove(policy.id));
    }
  }

  @override
  Widget build(BuildContext context) {
    if (_showForm) {
      return PolicyForm(
        key: ValueKey(
          _editing != null
              ? 'edit-${_editing!.id}'
              : _copyFrom != null
              ? 'copy-${_copyFrom!.id}'
              : 'create',
        ),
        client: widget.client,
        upstreams: _upstreams,
        editing: _editing,
        copyFrom: _copyFrom,
        onDone: _formDone,
        onDirtyChanged: (dirty) => _formDirty = dirty,
        onBusyChanged: (busy) => _formBusy = busy,
      );
    }

    final policies = _policies;
    if (policies == null && _error == null) {
      if (!widget.active) return const SizedBox.shrink();
      return const Center(child: CircularProgressIndicator());
    }
    if (policies == null) {
      return ErrorPanel(
        error: _error!,
        onRetry: _load,
        onOpenSettings: widget.onOpenSettings,
      );
    }

    final visible = _visible;
    final enabled = policies.where((policy) => policy.enabled).length;
    return Column(
      children: [
        PageHeader(
          title: '策略',
          crumb: '管理',
          count: policies.length,
          trailing: [
            FilledButton.icon(
              key: const Key('policies-create'),
              onPressed: _refreshing ? null : _openCreate,
              icon: const Icon(Icons.add, size: 16),
              label: const Text('新建策略'),
            ),
          ],
        ),
        SummaryBand(
          summary: '已配置 ${policies.length} 个策略',
          stats: [
            BandStat('启用', enabled, tone: BandTone.success),
            BandStat('禁用', policies.length - enabled),
            for (var index = 0; index < policyModes.length; index++)
              BandStat(
                policyModeLabel(policyModes[index]),
                policies
                    .where((policy) => policy.mode == policyModes[index])
                    .length,
                tone: switch (index) {
                  0 => BandTone.primary,
                  1 => BandTone.violet,
                  _ => BandTone.warn,
                },
              ),
          ],
          searchHint: '搜索名称、备注或调度模式，空格分隔多关键字取交集',
          controller: _searchController,
          clickableStats: true,
          onSearch: (value) => setState(() => _query = value),
          trailing: IconButton(
            key: const Key('policies-toggle-disabled'),
            tooltip: _hideDisabled ? '显示已停用策略' : '隐藏已停用策略',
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
        Expanded(
          child: policies.isEmpty
              ? _empty('还没有策略，点击右上角新建并选择上游成员。')
              : visible.isEmpty
              ? _empty('没有符合当前搜索与过滤条件的策略。')
              : ListView.separated(
                  padding: const EdgeInsets.fromLTRB(24, 0, 24, 24),
                  itemCount: visible.length,
                  separatorBuilder: (_, _) => const SizedBox(height: 12),
                  itemBuilder: (context, index) => _card(visible[index]),
                ),
        ),
      ],
    );
  }

  Widget _empty(String message) => Center(
    child: Padding(
      padding: const EdgeInsets.all(24),
      child: Text(message, style: TextStyle(color: context.tokens.faint)),
    ),
  );

  Widget _card(Policy policy) {
    final t = context.tokens;
    final busy = _mutating.contains(policy.id);
    return HoverCard(
      key: ValueKey('policy-${policy.id}'),
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 14),
        child: Row(
          children: [
            CircleAvatar(
              radius: 20,
              backgroundColor: t.primarySoft,
              child: Icon(Icons.alt_route, size: 20, color: t.primaryInk),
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
                          policy.name,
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
                        label: policyModeLabel(policy.mode),
                        color: policy.mode == 'custom'
                            ? t.violet
                            : t.primaryInk,
                        background: policy.mode == 'custom'
                            ? t.violet.withValues(alpha: .10)
                            : t.primarySoft,
                      ),
                    ],
                  ),
                  const SizedBox(height: 4),
                  Row(
                    children: [
                      Flexible(
                        child: Text(
                          policy.note.isEmpty ? '无备注' : policy.note,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(fontSize: 12, color: t.dim),
                        ),
                      ),
                      const SizedBox(width: 10),
                      Text(
                        '上游成员 ${policy.upstreamCount} 个 · 下游引用 ${policy.downstreamCount} 个',
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(fontSize: 11.5, color: t.faint),
                      ),
                    ],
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
                key: Key('policy-toggle-${policy.id}'),
                value: policy.enabled,
                onChanged: (_) => _toggle(policy),
              ),
            _action(
              Icons.edit_outlined,
              '编辑策略',
              busy ? null : () => _openDetail(policy, copy: false),
              t,
            ),
            _action(
              Icons.copy_outlined,
              '拷贝创建',
              busy ? null : () => _openDetail(policy, copy: true),
              t,
            ),
            _action(
              Icons.delete_outline,
              '删除策略',
              busy ? null : () => _delete(policy),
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
