import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/binding_editor.dart';
import '../ui/draft_guard.dart';
import '../ui/feedback.dart';
import '../ui/page_header.dart';
import '../ui/summary_band.dart';
import 'downstream_form.dart';
import 'dry_run_panel.dart';

/// 公开下游模型管理：Downstream ↔ Group N:N 绑定决定三级路由的组顺序。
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
  List<Group> _groups = const [];
  Object? _error;
  String? _selectedId;
  List<DownstreamGroupBinding> _bindings = const [];
  List<DownstreamGroupBinding> _savedBindings = const [];
  Object? _bindingsError;
  bool _entityBusy = false;
  bool _bindingBusy = false;
  bool _bindingsLoading = false;
  bool _bindingsDirty = false;
  String _query = '';
  DownstreamForm? _form;
  bool _formDirty = false;

  @override
  void initState() {
    super.initState();
    widget.draftRegistry?.register('downstreams', confirmLeave);
    if (widget.active) _load();
  }

  @override
  void didUpdateWidget(DownstreamsPage oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.draftRegistry != widget.draftRegistry) {
      oldWidget.draftRegistry?.unregister('downstreams', confirmLeave);
      widget.draftRegistry?.register('downstreams', confirmLeave);
    }
    if (!oldWidget.active && widget.active && !hasDirtyDraft) _load();
  }

  @override
  void dispose() {
    widget.draftRegistry?.unregister('downstreams', confirmLeave);
    super.dispose();
  }

  bool get hasDirtyDraft => _formDirty || _bindingsDirty;

  Future<bool> confirmLeave(String action) async {
    if (_entityBusy || _bindingBusy) return false;
    if (hasDirtyDraft && !await confirmDiscard(context, action: action)) {
      return false;
    }
    if (!mounted) return false;
    setState(() {
      _form = null;
      _formDirty = false;
      _bindings = List.of(_savedBindings);
      _bindingsDirty = false;
    });
    return true;
  }

  Future<void> _load() async {
    if (hasDirtyDraft || _bindingBusy) return;
    setState(() => _error = null);
    try {
      final downstreams = await widget.client.listDownstreams();
      final groups = await widget.client.listGroups();
      if (!mounted) return;
      final selected = downstreams.any((item) => item.id == _selectedId)
          ? _selectedId
          : (downstreams.isEmpty ? null : downstreams.first.id);
      final selectionChanged = selected != _selectedId;
      setState(() {
        _downstreams = downstreams;
        _groups = groups;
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

  Future<void> _loadBindings(String downstreamId) async {
    if (_bindingsDirty) return;
    setState(() {
      _bindingsLoading = true;
      _bindingsError = null;
    });
    try {
      final bindings = await widget.client.listDownstreamGroups(downstreamId);
      if (!mounted || _selectedId != downstreamId) return;
      setState(() {
        _bindings = bindings;
        _savedBindings = List.of(bindings);
        _bindingsDirty = false;
      });
    } catch (error) {
      if (mounted && _selectedId == downstreamId) {
        setState(() => _bindingsError = error);
      }
    } finally {
      if (mounted) setState(() => _bindingsLoading = false);
    }
  }

  Future<void> _select(Downstream downstream) async {
    if (downstream.id == _selectedId || !await confirmLeave('切换下游')) return;
    if (!mounted) return;
    setState(() {
      _selectedId = downstream.id;
      _bindings = const [];
      _savedBindings = const [];
      _bindingsError = null;
    });
    await _loadBindings(downstream.id);
  }

  void _openForm(Downstream? initial) {
    setState(() {
      _formDirty = false;
      _form = DownstreamForm(
        initial: initial,
        onDone: _formDone,
        onDirtyChanged: (dirty) => _formDirty = dirty,
      );
    });
  }

  void _formDone(Downstream? draft) {
    setState(() {
      _form = null;
      _formDirty = false;
    });
    if (draft != null) _saveEntity(draft);
  }

  Future<void> _saveEntity(Downstream draft) async {
    final creating = draft.id.isEmpty;
    setState(() => _entityBusy = true);
    try {
      if (creating) {
        final created = await widget.client.createDownstream(draft);
        _selectedId = created.id;
        await _load();
        if (mounted) showInfo(context, '下游 ${created.name} 已创建');
      } else {
        await widget.client.updateDownstream(draft);
        await _load();
        if (mounted) showInfo(context, '下游 ${draft.name} 已保存');
      }
    } catch (error) {
      if (mounted) showError(context, error);
    } finally {
      if (mounted) setState(() => _entityBusy = false);
    }
  }

  Future<void> _toggleEntity(Downstream downstream) async {
    if (!await confirmLeave('切换下游启停状态') || !mounted) return;
    setState(() => _entityBusy = true);
    try {
      await widget.client.updateDownstream(
        downstream.copyWith(enabled: !downstream.enabled),
      );
      await _load();
    } catch (error) {
      if (mounted) showError(context, error);
    } finally {
      if (mounted) setState(() => _entityBusy = false);
    }
  }

  Future<void> _deleteEntity(Downstream downstream) async {
    final confirmed = await confirm(
      context,
      title: '删除下游 ${downstream.name}？',
      message: '只删除公开模型及其组绑定；组、上游和运行态不会被删除。客户端对此模型名的请求将立即失败。',
      confirmLabel: '确认删除',
    );
    if (!confirmed || !mounted || !await confirmLeave('删除下游')) return;
    try {
      await widget.client.deleteDownstream(downstream.id);
      if (_selectedId == downstream.id) _selectedId = null;
      await _load();
    } catch (error) {
      if (mounted) showError(context, error);
    }
  }

  void _changeBindings(List<DownstreamGroupBinding> bindings) {
    setState(() {
      _bindings = bindings;
      _bindingsDirty = true;
    });
  }

  void _addBinding(String groupId) {
    final group = _groups.where((item) => item.id == groupId).firstOrNull;
    if (group == null) return;
    _changeBindings([
      ..._bindings,
      DownstreamGroupBinding(
        groupId: group.id,
        group: group,
        position: _bindings.length,
      ),
    ]);
  }

  Future<void> _saveBindings() async {
    final downstreamId = _selectedId;
    if (downstreamId == null || !_bindingsDirty) return;
    setState(() => _bindingBusy = true);
    try {
      final saved = await widget.client.replaceDownstreamGroups(
        downstreamId,
        _bindings,
      );
      if (!mounted) return;
      setState(() {
        _bindings = saved;
        _savedBindings = List.of(saved);
        _bindingsDirty = false;
      });
      showInfo(context, '下游—组绑定已保存');
    } catch (error) {
      if (mounted) showError(context, error);
    } finally {
      if (mounted) setState(() => _bindingBusy = false);
    }
  }

  Downstream? get _selected {
    for (final downstream in _downstreams ?? const <Downstream>[]) {
      if (downstream.id == _selectedId) return downstream;
    }
    return null;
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
      ];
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
        Offstage(offstage: _form != null, child: _body()),
        ?_form,
      ],
    );
  }

  Widget _body() {
    final downstreams = _downstreams;
    if (downstreams == null && _error == null) {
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
    return Column(
      children: [
        PageHeader(
          title: '下游管理',
          subtitle: '公开模型通过有序 N:N 绑定复用内部组',
          count: downstreams.length,
          trailing: [
            IconButton(
              tooltip: '刷新下游',
              onPressed: _entityBusy || hasDirtyDraft ? null : _load,
              icon: const Icon(Icons.refresh, size: 20),
            ),
            const SizedBox(width: 8),
            FilledButton.icon(
              key: const Key('downstreams-create'),
              onPressed: _entityBusy ? null : () => _openForm(null),
              icon: const Icon(Icons.add, size: 17),
              label: const Text('新建下游'),
            ),
          ],
        ),
        SummaryBand(
          summary: '共 ${downstreams.length} 个公开模型 · ${_groups.length} 个可复用组',
          stats: [
            BandStat(
              '启用',
              downstreams.where((item) => item.enabled).length,
              tone: BandTone.success,
            ),
            BandStat('禁用', downstreams.where((item) => !item.enabled).length),
          ],
          description: '客户端只看见下游模型名；组与上游拓扑可动态调整',
          searchHint: '搜索公开模型名或备注，空格分隔多关键字',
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
                SizedBox(width: 270, child: _list(_visible)),
                const SizedBox(width: 16),
                Expanded(child: _detail()),
              ],
            ),
          ),
        ),
      ],
    );
  }

  Widget _list(List<Downstream> downstreams) {
    final t = context.tokens;
    return Container(
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(AppConst.radiusCard),
      ),
      clipBehavior: Clip.antiAlias,
      child: downstreams.isEmpty
          ? Center(
              child: Text(
                _query.isEmpty ? '还没有下游模型。\n从右上角新建。' : '没有匹配的下游。',
                textAlign: TextAlign.center,
                style: TextStyle(color: t.faint),
              ),
            )
          : ListView.separated(
              padding: const EdgeInsets.all(8),
              itemCount: downstreams.length,
              separatorBuilder: (_, _) => const SizedBox(height: 4),
              itemBuilder: (context, index) {
                final downstream = downstreams[index];
                final selected = downstream.id == _selectedId;
                return Material(
                  color: selected ? t.primarySoft : Colors.transparent,
                  borderRadius: BorderRadius.circular(10),
                  child: InkWell(
                    borderRadius: BorderRadius.circular(10),
                    onTap: () => _select(downstream),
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
                                  downstream.name,
                                  overflow: TextOverflow.ellipsis,
                                  style: TextStyle(
                                    fontSize: 13.5,
                                    fontWeight: FontWeight.w600,
                                    color: selected ? t.primaryInk : t.ink,
                                  ),
                                ),
                                Text(
                                  downstream.note.isEmpty
                                      ? '无备注'
                                      : downstream.note,
                                  maxLines: 1,
                                  overflow: TextOverflow.ellipsis,
                                ),
                              ],
                            ),
                          ),
                          Icon(
                            downstream.enabled
                                ? Icons.check_circle_outline
                                : Icons.pause_circle_outline,
                            size: 18,
                            color: downstream.enabled ? t.success : t.faint,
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
    final downstream = _selected;
    if (downstream == null) return _emptyDetail('选择下游模型以管理组绑定。');
    if (_bindingsError != null) {
      return ErrorPanel(
        error: _bindingsError!,
        onRetry: () => _loadBindings(downstream.id),
        onOpenSettings: widget.onOpenSettings,
      );
    }
    if (_bindingsLoading && _bindings.isEmpty) {
      return const Center(child: CircularProgressIndicator());
    }
    final boundIDs = _bindings.map((binding) => binding.groupId).toSet();
    return SingleChildScrollView(
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          _entityCard(downstream),
          const SizedBox(height: 14),
          SizedBox(
            height: 360,
            child: BindingEditor(
              title: '组绑定',
              description: '同一组可绑定到多个下游；此处启停只影响当前下游',
              addLabel: '选择组',
              emptyLabel: _groups.isEmpty ? '还没有组，请先到组管理页创建。' : '尚未绑定组。',
              items: [
                for (final binding in _bindings)
                  BindingItem(
                    id: binding.groupId,
                    title: binding.group.name,
                    subtitle: binding.group.note.isEmpty
                        ? '内部组'
                        : binding.group.note,
                    enabled: binding.enabled,
                    targetEnabled: binding.group.enabled,
                  ),
              ],
              options: [
                for (final group in _groups)
                  if (!boundIDs.contains(group.id))
                    BindingItem(
                      id: group.id,
                      title: group.name,
                      subtitle: group.note,
                      targetEnabled: group.enabled,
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
          const SizedBox(height: 14),
          DryRunPanel(
            client: widget.client,
            downstreamId: downstream.id,
            initiallyExpanded: false,
          ),
        ],
      ),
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

  Widget _entityCard(Downstream downstream) {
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
                      downstream.name,
                      style: TextStyle(
                        fontSize: 17,
                        fontWeight: FontWeight.w700,
                        color: t.ink,
                      ),
                    ),
                    StatusPill(
                      label: downstream.enabled ? '已启用' : '已禁用',
                      color: downstream.enabled ? t.success : t.dim,
                      background: downstream.enabled ? t.successSoft : t.bg,
                    ),
                  ],
                ),
                const SizedBox(height: 6),
                Text(
                  '${downstream.note.isEmpty ? '无备注' : downstream.note} · ${_bindings.length} 条组绑定',
                  style: TextStyle(fontSize: 12, color: t.faint),
                ),
              ],
            ),
          ),
          OutlinedButton.icon(
            onPressed: _entityBusy ? null : () => _openForm(downstream),
            icon: const Icon(Icons.edit_outlined, size: 16),
            label: const Text('编辑'),
          ),
          const SizedBox(width: 8),
          OutlinedButton.icon(
            onPressed: _entityBusy ? null : () => _toggleEntity(downstream),
            icon: Icon(
              downstream.enabled ? Icons.pause : Icons.play_arrow,
              size: 17,
            ),
            label: Text(downstream.enabled ? '停用' : '启用'),
          ),
          const SizedBox(width: 8),
          IconButton(
            tooltip: '删除下游',
            onPressed: _entityBusy ? null : () => _deleteEntity(downstream),
            icon: Icon(Icons.delete_outline, color: t.danger),
          ),
        ],
      ),
    );
  }
}
