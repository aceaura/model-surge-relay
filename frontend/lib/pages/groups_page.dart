import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/draft_guard.dart';
import '../ui/feedback.dart';
import '../ui/page_header.dart';
import '../ui/summary_band.dart';
import 'dry_run_panel.dart';
import 'group_form.dart';
import 'members_editor.dart';

class GroupsPage extends StatefulWidget {
  const GroupsPage({
    super.key,
    required this.client,
    required this.onOpenSettings,
    this.onOpenRuntime,
    this.active = true,
    this.draftRegistry,
  });

  final ApiClient client;
  final VoidCallback onOpenSettings;
  final ValueChanged<RuntimeSeed>? onOpenRuntime;
  final bool active;
  final DraftGuardRegistry? draftRegistry;

  @override
  GroupsPageState createState() => GroupsPageState();
}

class GroupsPageState extends State<GroupsPage> {
  List<Group>? _groups;
  Object? _error;
  String? _selectedId;
  List<Member>? _members;
  Object? _membersError;
  bool _groupBusy = false;
  String _query = '';
  GroupForm? _groupForm;
  bool _groupFormDirty = false;
  final GlobalKey<MembersEditorState> _membersKey = GlobalKey();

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
    if (!oldWidget.active && widget.active) _load();
  }

  @override
  void dispose() {
    widget.draftRegistry?.unregister('groups', confirmLeave);
    super.dispose();
  }

  bool get hasDirtyDraft =>
      _groupFormDirty || (_membersKey.currentState?.hasDirtyDraft ?? false);

  Future<bool> confirmLeave(String action) async {
    final form = _groupForm;
    if (form != null) {
      if (_groupFormDirty && !await confirmDiscard(context, action: action)) {
        return false;
      }
      if (!mounted) return false;
      setState(() {
        _groupForm = null;
        _groupFormDirty = false;
      });
    }
    final members = _membersKey.currentState;
    if (members != null && !await members.confirmLeave(action)) return false;
    return true;
  }

  Future<bool> _guardMembers(String action) =>
      _membersKey.currentState?.confirmLeave(action) ?? Future.value(true);

  Future<void> _load() async {
    setState(() => _error = null);
    try {
      final fetched = await widget.client.listGroups();
      if (!mounted) return;
      final previous = _selected;
      final groups = List<Group>.of(fetched);
      // 外部删除恰好发生在本地有草稿时，仍保留当前详情的状态所有者；
      // 保存会收到服务端错误，而不是在刷新中静默销毁草稿。
      if (hasDirtyDraft &&
          _selectedId != null &&
          previous != null &&
          !groups.any((group) => group.id == _selectedId)) {
        groups.add(previous);
      }
      final selected = groups.any((group) => group.id == _selectedId)
          ? _selectedId
          : (groups.isEmpty ? null : groups.first.id);
      final selectionChanged = selected != _selectedId;
      setState(() {
        _groups = groups;
        _selectedId = selected;
        if (selectionChanged) _members = null;
      });
      if (selected != null &&
          !(_membersKey.currentState?.hasDirtyDraft ?? false)) {
        await _loadMembers(selected);
      }
    } catch (error) {
      if (mounted) setState(() => _error = error);
    }
  }

  Future<void> _loadMembers(String groupId) async {
    if (_membersKey.currentState?.hasDirtyDraft ?? false) return;
    setState(() {
      _membersError = null;
      if (_selectedId == groupId && _membersKey.currentState == null) {
        _members = null;
      }
    });
    try {
      final members = await widget.client.listMembers(groupId);
      if (!mounted || _selectedId != groupId) return;
      setState(() => _members = members);
    } catch (error) {
      if (mounted && _selectedId == groupId) {
        setState(() => _membersError = error);
      }
    }
  }

  Future<void> _select(Group group) async {
    if (group.id == _selectedId || !await confirmLeave('切换模型组')) return;
    if (!mounted) return;
    setState(() {
      _selectedId = group.id;
      _members = null;
      _membersError = null;
    });
    await _loadMembers(group.id);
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

  Future<void> _create() async {
    if (!await _guardMembers('新建模型组') || !mounted) return;
    _openGroupForm(null);
  }

  Future<void> _edit(Group group) async {
    if (!await _guardMembers('编辑模型组') || !mounted) return;
    _openGroupForm(group);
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
        if (mounted) showInfo(context, '模型组 ${created.name} 已创建');
      } else {
        await widget.client.updateGroup(draft);
        await _load();
        if (mounted) showInfo(context, '模型组 ${draft.name} 已保存');
      }
    } catch (error) {
      if (mounted) showError(context, error);
    } finally {
      if (mounted) setState(() => _groupBusy = false);
    }
  }

  Future<void> _toggle(Group group) async {
    if (!await confirmLeave('切换模型组启停状态') || !mounted) return;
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

  Future<void> _delete(Group group) async {
    final count = group.id == _selectedId ? _members?.length : null;
    final confirmed = await confirm(
      context,
      title: '删除模型组 ${group.name}？',
      message:
          '该操作将级联删除${count == null ? '组内全部 Members' : ' $count 个 Members'}'
          '及其运行态，且不可撤销。客户端对该公开模型名的请求也会立即失败。',
      confirmLabel: '确认删除',
    );
    if (!confirmed || !mounted) return;
    if (!await confirmLeave('删除模型组') || !mounted) return;
    try {
      await widget.client.deleteGroup(group.id);
      if (_selectedId == group.id) {
        _selectedId = null;
        _members = null;
      }
      await _load();
    } catch (error) {
      if (mounted) showError(context, error);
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
    final visible = _visibleGroups;
    return Column(
      children: [
        PageHeader(
          title: '模型组',
          subtitle: 'Group 是公开模型名，Member 是有序的同协议上游端点',
          count: groups.length,
          trailing: [
            IconButton(
              tooltip: '刷新模型组',
              onPressed: _groupBusy ? null : _load,
              icon: const Icon(Icons.refresh, size: 20),
            ),
            const SizedBox(width: 8),
            FilledButton.icon(
              onPressed: _groupBusy ? null : _create,
              icon: const Icon(Icons.add, size: 17),
              label: const Text('新建模型组'),
            ),
          ],
        ),
        SummaryBand(
          summary: '共 ${groups.length} 个模型组',
          stats: [
            BandStat(
              '启用',
              groups.where((group) => group.enabled).length,
              tone: BandTone.success,
            ),
            BandStat('禁用', groups.where((group) => !group.enabled).length),
          ],
          description: '公开名与备注按多关键字交集搜索；组内顺序即故障切换优先级',
          searchHint: '搜索公开模型名或备注，空格分隔多关键字',
          onSearch: (value) => setState(() => _query = value),
        ),
        if (_error != null)
          Padding(
            padding: const EdgeInsets.fromLTRB(24, 0, 24, 12),
            child: Align(
              alignment: Alignment.centerLeft,
              child: Text(
                describeError(_error!),
                style: TextStyle(color: context.tokens.danger),
              ),
            ),
          ),
        Expanded(
          child: Padding(
            padding: const EdgeInsets.fromLTRB(24, 0, 24, 24),
            child: Row(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                SizedBox(
                  width: 270,
                  child: _groupList(visible, groups.isEmpty),
                ),
                const SizedBox(width: 16),
                Expanded(child: _detail()),
              ],
            ),
          ),
        ),
      ],
    );
  }

  Widget _groupList(List<Group> groups, bool noGroups) {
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
              child: Padding(
                padding: const EdgeInsets.all(20),
                child: Text(
                  noGroups
                      ? '还没有模型组。\n从右上角新建一个公开模型名。'
                      : '没有匹配的模型组；当前选中项与草稿仍保留。',
                  textAlign: TextAlign.center,
                  style: TextStyle(color: t.faint),
                ),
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
                                const SizedBox(height: 3),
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
    final t = context.tokens;
    if (group == null) {
      return Container(
        decoration: BoxDecoration(
          color: t.surface,
          border: Border.all(color: t.border),
          borderRadius: BorderRadius.circular(AppConst.radiusCard),
        ),
        child: Center(
          child: Text(
            '选择模型组以管理 Members 与路由。',
            style: TextStyle(color: t.faint),
          ),
        ),
      );
    }
    if (_membersError != null) {
      return ErrorPanel(
        error: _membersError!,
        onRetry: () => _loadMembers(group.id),
        onOpenSettings: widget.onOpenSettings,
      );
    }
    final members = _members;
    if (members == null) {
      return const Center(child: CircularProgressIndicator());
    }
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        _groupCard(group, members.length),
        const SizedBox(height: 14),
        Expanded(
          child: KeyedSubtree(
            key: ValueKey(group.id),
            child: MembersEditor(
              key: _membersKey,
              client: widget.client,
              groupId: group.id,
              initialMembers: members,
              onSaved: (saved) => setState(() => _members = saved),
              onOpenRuntime: widget.onOpenRuntime,
            ),
          ),
        ),
        const SizedBox(height: 14),
        DryRunPanel(
          client: widget.client,
          groupId: group.id,
          initiallyExpanded: false,
        ),
      ],
    );
  }

  Widget _groupCard(Group group, int memberCount) {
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
                Row(
                  children: [
                    Flexible(
                      child: Text(
                        group.name,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(
                          fontSize: 17,
                          fontWeight: FontWeight.w700,
                          color: t.ink,
                        ),
                      ),
                    ),
                    const SizedBox(width: 10),
                    StatusPill(
                      label: group.enabled ? '已启用' : '已禁用',
                      color: group.enabled ? t.success : t.dim,
                      background: group.enabled ? t.successSoft : t.bg,
                    ),
                  ],
                ),
                const SizedBox(height: 6),
                Text(
                  '${group.note.isEmpty ? '无备注' : group.note} · $memberCount 个 Members',
                  style: TextStyle(fontSize: 12, color: t.faint),
                ),
              ],
            ),
          ),
          OutlinedButton.icon(
            onPressed: _groupBusy ? null : () => _edit(group),
            icon: const Icon(Icons.edit_outlined, size: 16),
            label: const Text('编辑'),
          ),
          const SizedBox(width: 8),
          OutlinedButton.icon(
            onPressed: _groupBusy ? null : () => _toggle(group),
            icon: Icon(
              group.enabled ? Icons.pause : Icons.play_arrow,
              size: 17,
            ),
            label: Text(group.enabled ? '停用' : '启用'),
          ),
          const SizedBox(width: 8),
          IconButton(
            tooltip: '删除模型组',
            onPressed: _groupBusy ? null : () => _delete(group),
            icon: Icon(Icons.delete_outline, color: t.danger),
          ),
        ],
      ),
    );
  }
}
