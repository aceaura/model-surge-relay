import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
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
  });

  final ApiClient client;
  final VoidCallback onOpenSettings;

  @override
  State<GroupsPage> createState() => _GroupsPageState();
}

class _GroupsPageState extends State<GroupsPage> {
  List<Group>? _groups;
  Object? _error;
  String? _selectedId;
  List<Member>? _members;
  Object? _membersError;
  bool _groupBusy = false;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    setState(() => _error = null);
    try {
      final groups = await widget.client.listGroups();
      if (!mounted) return;
      final selected = groups.any((group) => group.id == _selectedId)
          ? _selectedId
          : (groups.isEmpty ? null : groups.first.id);
      final selectionChanged = selected != _selectedId;
      setState(() {
        _groups = groups;
        _selectedId = selected;
        if (selectionChanged) _members = null;
      });
      if (selected != null) await _loadMembers(selected);
    } catch (error) {
      if (mounted) setState(() => _error = error);
    }
  }

  Future<void> _loadMembers(String groupId) async {
    setState(() {
      _membersError = null;
      if (_selectedId == groupId) _members = null;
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

  void _select(Group group) {
    if (group.id == _selectedId) return;
    setState(() {
      _selectedId = group.id;
      _members = null;
      _membersError = null;
    });
    _loadMembers(group.id);
  }

  Future<void> _create() async {
    final draft = await showGroupForm(context);
    if (draft == null) return;
    try {
      final created = await widget.client.createGroup(draft);
      _selectedId = created.id;
      await _load();
      if (mounted) showInfo(context, '模型组 ${created.name} 已创建');
    } catch (error) {
      if (mounted) showError(context, error);
    }
  }

  Future<void> _edit(Group group) async {
    final draft = await showGroupForm(context, initial: group);
    if (draft == null) return;
    try {
      await widget.client.updateGroup(draft);
      await _load();
    } catch (error) {
      if (mounted) showError(context, error);
    }
  }

  Future<void> _toggle(Group group) async {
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
    if (!confirmed) return;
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

  @override
  Widget build(BuildContext context) {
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
          description: '组内顺序即故障切换优先级',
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
                SizedBox(width: 270, child: _groupList(groups)),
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
              child: Padding(
                padding: const EdgeInsets.all(20),
                child: Text(
                  '还没有模型组。\n从右上角新建一个公开模型名。',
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
                  child: ListTile(
                    shape: RoundedRectangleBorder(
                      borderRadius: BorderRadius.circular(10),
                    ),
                    selected: selected,
                    onTap: () => _select(group),
                    title: Text(
                      group.name,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        fontSize: 13.5,
                        fontWeight: FontWeight.w600,
                        color: selected ? t.primaryInk : t.ink,
                      ),
                    ),
                    subtitle: Text(
                      group.note.isEmpty ? '无备注' : group.note,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                    ),
                    trailing: Icon(
                      group.enabled
                          ? Icons.check_circle_outline
                          : Icons.pause_circle_outline,
                      size: 18,
                      color: group.enabled ? t.success : t.faint,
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
    return SingleChildScrollView(
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          _groupCard(group, members.length),
          const SizedBox(height: 14),
          MembersEditor(
            key: ValueKey(group.id),
            client: widget.client,
            groupId: group.id,
            initialMembers: members,
            onSaved: (saved) => setState(() => _members = saved),
          ),
          const SizedBox(height: 14),
          DryRunPanel(client: widget.client, groupId: group.id),
        ],
      ),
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
