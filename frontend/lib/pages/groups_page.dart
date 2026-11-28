import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/binding_editor.dart';
import '../ui/draft_guard.dart';
import '../ui/feedback.dart';
import '../ui/page_header.dart';
import '../ui/summary_band.dart';
import 'group_form.dart';

/// 内部组管理：组本体与 Group ↔ Upstream N:N 绑定分离保存。
class GroupsPage extends StatefulWidget {
  const GroupsPage({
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
  GroupsPageState createState() => GroupsPageState();
}

class GroupsPageState extends State<GroupsPage> {
  List<Group>? _groups;
  List<Upstream> _upstreams = const [];
  Object? _error;
  String? _selectedId;
  List<GroupUpstreamBinding> _bindings = const [];
  List<GroupUpstreamBinding> _savedBindings = const [];
  Object? _bindingsError;
  bool _groupBusy = false;
  bool _bindingBusy = false;
  bool _bindingsLoading = false;
  bool _bindingsDirty = false;
  String _query = '';
  GroupForm? _groupForm;
  bool _groupFormDirty = false;

  @override
  void initState() {
    super.initState();
    widget.draftRegistry?.register('groups', confirmLeave);
    _load();
  }

  @override
  void didUpdateWidget(GroupsPage oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.draftRegistry != widget.draftRegistry) {
      oldWidget.draftRegistry?.unregister('groups', confirmLeave);
      widget.draftRegistry?.register('groups', confirmLeave);
    }
    if (!oldWidget.active && widget.active && !hasDirtyDraft) _load();
  }

  @override
  void dispose() {
    widget.draftRegistry?.unregister('groups', confirmLeave);
    super.dispose();
  }

  bool get hasDirtyDraft => _groupFormDirty || _bindingsDirty;

  Future<bool> confirmLeave(String action) async {
    if (_groupBusy || _bindingBusy) return false;
    if (hasDirtyDraft && !await confirmDiscard(context, action: action)) {
      return false;
    }
    if (!mounted) return false;
    setState(() {
      _groupForm = null;
      _groupFormDirty = false;
      _bindings = List.of(_savedBindings);
      _bindingsDirty = false;
    });
    return true;
  }

  Future<void> _load() async {
    if (hasDirtyDraft || _bindingBusy) return;
    setState(() => _error = null);
    try {
      final groups = await widget.client.listGroups();
      final upstreams = await widget.client.listUpstreams();
      if (!mounted) return;
      final selected = groups.any((group) => group.id == _selectedId)
          ? _selectedId
          : (groups.isEmpty ? null : groups.first.id);
      final selectionChanged = selected != _selectedId;
      setState(() {
        _groups = groups;
        _upstreams = upstreams;
        _selectedId = selected;
        if (selectionChanged) {
          _bindings = const [];
          _savedBindings = const [];
        }
      });
      if (selected != null) await _loadBindings(selected);
    } catch (error) {
      if (mounted) setState(() => _error = error);
    }
  }

  Future<void> _loadBindings(String groupId) async {
    if (_bindingsDirty) return;
    setState(() {
      _bindingsLoading = true;
      _bindingsError = null;
    });
    try {
      final bindings = await widget.client.listGroupUpstreams(groupId);
      if (!mounted || _selectedId != groupId) return;
      setState(() {
        _bindings = bindings;
        _savedBindings = List.of(bindings);
        _bindingsDirty = false;
      });
    } catch (error) {
      if (mounted && _selectedId == groupId) {
        setState(() => _bindingsError = error);
      }
    } finally {
      if (mounted) setState(() => _bindingsLoading = false);
    }
  }

  Future<void> _select(Group group) async {
    if (group.id == _selectedId || !await confirmLeave('切换组')) return;
    if (!mounted) return;
    setState(() {
      _selectedId = group.id;
      _bindings = const [];
      _savedBindings = const [];
      _bindingsError = null;
    });
    await _loadBindings(group.id);
  }

  void _openGroupForm(Group? initial) {
    setState(() {
      _groupFormDirty = false;
      _groupForm = GroupForm(
        initial: initial,
        inline: true,
        onDone: _groupFormDone,
        onDirtyChanged: (dirty) => _groupFormDirty = dirty,
      );
    });
  }

  void _groupFormDone(Group? draft) {
    setState(() {
      _groupForm = null;
      _groupFormDirty = false;
    });
    if (draft != null) _saveGroup(draft);
  }

  Future<void> _saveGroup(Group draft) async {
    final creating = draft.id.isEmpty;
    setState(() => _groupBusy = true);
    try {
      if (creating) {
        final created = await widget.client.createGroup(draft);
        _selectedId = created.id;
        await _load();
        if (mounted) showInfo(context, '组 ${created.name} 已创建');
      } else {
        await widget.client.updateGroup(draft);
        await _load();
        if (mounted) showInfo(context, '组 ${draft.name} 已保存');
      }
    } catch (error) {
      if (mounted) showError(context, error);
    } finally {
      if (mounted) setState(() => _groupBusy = false);
    }
  }

  Future<void> _toggleGroup(Group group) async {
    if (!await confirmLeave('切换组启停状态') || !mounted) return;
    setState(() => _groupBusy = true);
    try {
      await widget.client.updateGroup(group.copyWith(enabled: !group.enabled));
      await _load();
    } catch (error) {
      if (mounted) showError(context, error);
    } finally {
      if (mounted) setState(() => _groupBusy = false);
    }
  }

  Future<void> _deleteGroup(Group group) async {
    final confirmed = await confirm(
      context,
      title: '删除组 ${group.name}？',
      message: '只删除组及其两类绑定；独立上游、下游和运行态不会被删除。该操作不可撤销。',
      confirmLabel: '确认删除',
    );
    if (!confirmed || !mounted || !await confirmLeave('删除组')) return;
    try {
      await widget.client.deleteGroup(group.id);
      if (_selectedId == group.id) _selectedId = null;
      await _load();
    } catch (error) {
      if (mounted) showError(context, error);
    }
  }

  void _changeBindings(List<GroupUpstreamBinding> bindings) {
    setState(() {
      _bindings = bindings;
      _bindingsDirty = true;
    });
  }

  void _addBinding(String upstreamId) {
    final upstream = _upstreams
        .where((item) => item.id == upstreamId)
        .firstOrNull;
    if (upstream == null) return;
    _changeBindings([
      ..._bindings,
      GroupUpstreamBinding(
        upstreamId: upstream.id,
        upstream: upstream,
        position: _bindings.length,
      ),
    ]);
  }

  Future<void> _saveBindings() async {
    final groupId = _selectedId;
    if (groupId == null || !_bindingsDirty) return;
    setState(() => _bindingBusy = true);
    try {
      final saved = await widget.client.replaceGroupUpstreams(
        groupId,
        _bindings,
      );
      if (!mounted) return;
      setState(() {
        _bindings = saved;
        _savedBindings = List.of(saved);
        _bindingsDirty = false;
      });
      showInfo(context, '组—上游绑定已保存');
    } catch (error) {
      if (mounted) showError(context, error);
    } finally {
      if (mounted) setState(() => _bindingBusy = false);
    }
  }

  Group? get _selected {
    for (final group in _groups ?? const <Group>[]) {
      if (group.id == _selectedId) return group;
    }
    return null;
  }

  List<Group> get _visibleGroups {
    final keywords = _query
        .toLowerCase()
        .split(RegExp(r'\s+'))
        .where((keyword) => keyword.isNotEmpty)
        .toList();
    return (_groups ?? const <Group>[]).where((group) {
      final fields = [group.name.toLowerCase(), group.note.toLowerCase()];
      return keywords.every(
        (keyword) => fields.any((field) => field.contains(keyword)),
      );
    }).toList();
  }

  @override
  Widget build(BuildContext context) {
    return Stack(
      alignment: Alignment.topLeft,
      children: [
        Offstage(offstage: _groupForm != null, child: _groupsBody()),
        ?_groupForm,
      ],
    );
  }

  Widget _groupsBody() {
    final groups = _groups;
    if (groups == null && _error == null) {
      return const Center(child: CircularProgressIndicator());
    }
    if (groups == null) {
      return ErrorPanel(
        error: _error!,
        onRetry: _load,
        onOpenSettings: widget.onOpenSettings,
      );
    }
    return Column(
      children: [
        PageHeader(
          title: '组管理',
          subtitle: '组是内部编排层，与独立上游建立有序 N:N 绑定',
          count: groups.length,
          trailing: [
            IconButton(
              tooltip: '刷新组',
              onPressed: _groupBusy || hasDirtyDraft ? null : _load,
              icon: const Icon(Icons.refresh, size: 20),
            ),
            const SizedBox(width: 8),
            FilledButton.icon(
              onPressed: _groupBusy ? null : () => _openGroupForm(null),
              icon: const Icon(Icons.add, size: 17),
              label: const Text('新建组'),
            ),
          ],
        ),
        SummaryBand(
          summary: '共 ${groups.length} 个组 · ${_upstreams.length} 个可复用上游',
          stats: [
            BandStat(
              '启用',
              groups.where((group) => group.enabled).length,
              tone: BandTone.success,
            ),
            BandStat('禁用', groups.where((group) => !group.enabled).length),
          ],
          description: '绑定只保存引用、启停与顺序；解除绑定不会删除上游',
          searchHint: '搜索组名称或备注，空格分隔多关键字',
          onSearch: (value) => setState(() => _query = value),
        ),
        if (_error != null)
          Padding(
            padding: const EdgeInsets.fromLTRB(24, 0, 24, 12),
            child: Text(
              describeError(_error!),
              style: TextStyle(color: context.tokens.danger),
            ),
          ),
        Expanded(
          child: Padding(
            padding: const EdgeInsets.fromLTRB(24, 0, 24, 24),
            child: Row(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                SizedBox(width: 270, child: _groupList(_visibleGroups)),
                const SizedBox(width: 16),
                Expanded(child: _detail()),
              ],
            ),
          ),
        ),
      ],
    );
  }

  Widget _groupList(List<Group> groups) {
    final t = context.tokens;
    return Container(
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(AppConst.radiusCard),
      ),
      clipBehavior: Clip.antiAlias,
      child: groups.isEmpty
          ? Center(
              child: Text(
                _query.isEmpty ? '还没有组。\n从右上角新建。' : '没有匹配的组。',
                textAlign: TextAlign.center,
                style: TextStyle(color: t.faint),
              ),
            )
          : ListView.separated(
              padding: const EdgeInsets.all(8),
              itemCount: groups.length,
              separatorBuilder: (_, _) => const SizedBox(height: 4),
              itemBuilder: (context, index) {
                final group = groups[index];
                final selected = group.id == _selectedId;
                return Material(
                  color: selected ? t.primarySoft : Colors.transparent,
                  borderRadius: BorderRadius.circular(10),
                  child: InkWell(
                    borderRadius: BorderRadius.circular(10),
                    onTap: () => _select(group),
                    child: Padding(
                      padding: const EdgeInsets.symmetric(
                        horizontal: 12,
                        vertical: 10,
                      ),
                      child: Row(
                        children: [
                          Expanded(
                            child: Column(
                              crossAxisAlignment: CrossAxisAlignment.start,
                              children: [
                                Text(
                                  group.name,
                                  overflow: TextOverflow.ellipsis,
                                  style: TextStyle(
                                    fontSize: 13.5,
                                    fontWeight: FontWeight.w600,
                                    color: selected ? t.primaryInk : t.ink,
                                  ),
                                ),
                                Text(
                                  group.note.isEmpty ? '无备注' : group.note,
                                  maxLines: 1,
                                  overflow: TextOverflow.ellipsis,
                                ),
                              ],
                            ),
                          ),
                          Icon(
                            group.enabled
                                ? Icons.check_circle_outline
                                : Icons.pause_circle_outline,
                            size: 18,
                            color: group.enabled ? t.success : t.faint,
                          ),
                        ],
                      ),
                    ),
                  ),
                );
              },
            ),
    );
  }

  Widget _detail() {
    final group = _selected;
    if (group == null) {
      return _emptyDetail('选择组以管理上游绑定。');
    }
    if (_bindingsError != null) {
      return ErrorPanel(
        error: _bindingsError!,
        onRetry: () => _loadBindings(group.id),
        onOpenSettings: widget.onOpenSettings,
      );
    }
    if (_bindingsLoading && _bindings.isEmpty) {
      return const Center(child: CircularProgressIndicator());
    }
    final boundIDs = _bindings.map((binding) => binding.upstreamId).toSet();
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        _groupCard(group),
        const SizedBox(height: 14),
        Expanded(
          child: BindingEditor(
            title: '上游绑定',
            description: '同一上游可绑定到多个组；此处启停只影响当前组',
            addLabel: '选择上游',
            emptyLabel: _upstreams.isEmpty ? '还没有独立上游，请先到上游管理页创建。' : '尚未绑定上游。',
            items: [
              for (final binding in _bindings)
                BindingItem(
                  id: binding.upstreamId,
                  title: binding.upstream.name,
                  subtitle:
                      '${protocolLabel(binding.upstream.protocol)} · ${binding.upstream.nativeModel}',
                  enabled: binding.enabled,
                  targetEnabled: binding.upstream.enabled,
                ),
            ],
            options: [
              for (final upstream in _upstreams)
                if (!boundIDs.contains(upstream.id))
                  BindingItem(
                    id: upstream.id,
                    title: upstream.name,
                    subtitle: upstream.nativeModel,
                    targetEnabled: upstream.enabled,
                  ),
            ],
            dirty: _bindingsDirty,
            busy: _bindingBusy,
            onAdd: _addBinding,
            onRemove: (index) => _changeBindings([
              for (var i = 0; i < _bindings.length; i++)
                if (i != index) _bindings[i],
            ]),
            onMove: (oldIndex, newIndex) {
              final bindings = List.of(_bindings);
              final item = bindings.removeAt(oldIndex);
              bindings.insert(newIndex, item);
              _changeBindings(bindings);
            },
            onToggle: (index) => _changeBindings([
              for (var i = 0; i < _bindings.length; i++)
                i == index
                    ? _bindings[i].copyWith(enabled: !_bindings[i].enabled)
                    : _bindings[i],
            ]),
            onSave: _saveBindings,
            onRevert: () {
              setState(() {
                _bindings = List.of(_savedBindings);
                _bindingsDirty = false;
              });
            },
          ),
        ),
      ],
    );
  }

  Widget _emptyDetail(String text) => Container(
    decoration: BoxDecoration(
      color: context.tokens.surface,
      border: Border.all(color: context.tokens.border),
      borderRadius: BorderRadius.circular(AppConst.radiusCard),
    ),
    child: Center(
      child: Text(text, style: TextStyle(color: context.tokens.faint)),
    ),
  );

  Widget _groupCard(Group group) {
    final t = context.tokens;
    return Container(
      padding: const EdgeInsets.all(18),
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(AppConst.radiusCard),
      ),
      child: Row(
        children: [
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Wrap(
                  spacing: 10,
                  crossAxisAlignment: WrapCrossAlignment.center,
                  children: [
                    Text(
                      group.name,
                      style: TextStyle(
                        fontSize: 17,
                        fontWeight: FontWeight.w700,
                        color: t.ink,
                      ),
                    ),
                    StatusPill(
                      label: group.enabled ? '已启用' : '已禁用',
                      color: group.enabled ? t.success : t.dim,
                      background: group.enabled ? t.successSoft : t.bg,
                    ),
                  ],
                ),
                const SizedBox(height: 6),
                Text(
                  '${group.note.isEmpty ? '无备注' : group.note} · ${_bindings.length} 条上游绑定',
                  style: TextStyle(fontSize: 12, color: t.faint),
                ),
              ],
            ),
          ),
          OutlinedButton.icon(
            onPressed: _groupBusy ? null : () => _openGroupForm(group),
            icon: const Icon(Icons.edit_outlined, size: 16),
            label: const Text('编辑'),
          ),
          const SizedBox(width: 8),
          OutlinedButton.icon(
            onPressed: _groupBusy ? null : () => _toggleGroup(group),
            icon: Icon(
              group.enabled ? Icons.pause : Icons.play_arrow,
              size: 17,
            ),
            label: Text(group.enabled ? '停用' : '启用'),
          ),
          const SizedBox(width: 8),
          IconButton(
            tooltip: '删除组',
            onPressed: _groupBusy ? null : () => _deleteGroup(group),
            icon: Icon(Icons.delete_outline, color: t.danger),
          ),
        ],
      ),
    );
  }
}
