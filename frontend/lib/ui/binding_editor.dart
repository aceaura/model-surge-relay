import 'package:flutter/material.dart';

import '../theme.dart';
import 'feedback.dart';
import 'styled_dropdown.dart';
import 'summary_band.dart';

class BindingItem {
  const BindingItem({
    required this.id,
    required this.title,
    this.subtitle = '',
    this.enabled = true,
    this.targetEnabled = true,
  });

  final String id;
  final String title;
  final String subtitle;
  final bool enabled;
  final bool targetEnabled;
}

/// 两级 N:N 页面共用的有序绑定编辑器。父页面拥有数据与 API；本组件只发出
/// 添加、删除、排序、启停、保存和还原意图，不复制或修改目标实体。
class BindingEditor extends StatefulWidget {
  const BindingEditor({
    super.key,
    required this.title,
    required this.description,
    required this.addLabel,
    required this.emptyLabel,
    required this.items,
    required this.options,
    required this.dirty,
    required this.busy,
    required this.onAdd,
    required this.onRemove,
    required this.onMove,
    required this.onToggle,
    required this.onSave,
    required this.onRevert,
  });

  final String title;
  final String description;
  final String addLabel;
  final String emptyLabel;
  final List<BindingItem> items;
  final List<BindingItem> options;
  final bool dirty;
  final bool busy;
  final ValueChanged<String> onAdd;
  final ValueChanged<int> onRemove;
  final void Function(int oldIndex, int newIndex) onMove;
  final ValueChanged<int> onToggle;
  final VoidCallback onSave;
  final VoidCallback onRevert;

  @override
  State<BindingEditor> createState() => _BindingEditorState();
}

class _BindingEditorState extends State<BindingEditor> {
  String _selected = '';

  @override
  void didUpdateWidget(BindingEditor oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (!widget.options.any((option) => option.id == _selected)) {
      _selected = '';
    }
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(AppConst.radiusCard),
      ),
      padding: const EdgeInsets.all(18),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Row(
            children: [
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      widget.title,
                      style: TextStyle(
                        fontSize: 15,
                        fontWeight: FontWeight.w700,
                        color: t.ink,
                      ),
                    ),
                    const SizedBox(height: 4),
                    Text(
                      widget.description,
                      style: TextStyle(fontSize: 12, color: t.faint),
                    ),
                  ],
                ),
              ),
              if (widget.dirty)
                StatusPill(
                  label: '未保存',
                  color: t.warn,
                  background: t.warn.withValues(alpha: .12),
                ),
            ],
          ),
          const SizedBox(height: 16),
          Row(
            children: [
              Expanded(
                child: StyledDropdown(
                  key: const Key('binding-add-option'),
                  value: _selected.isEmpty ? null : _selected,
                  options: [for (final option in widget.options) option.id],
                  labelOf: (id) =>
                      widget.options
                          .where((option) => option.id == id)
                          .map((option) => option.title)
                          .firstOrNull ??
                      id,
                  enabled: !widget.busy && widget.options.isNotEmpty,
                  decoration: InputDecoration(
                    labelText: widget.addLabel,
                    hintText: widget.options.isEmpty
                        ? '没有可添加的未绑定项'
                        : '选择要绑定的项目',
                    border: const OutlineInputBorder(),
                  ),
                  onChanged: (value) => setState(() => _selected = value ?? ''),
                ),
              ),
              const SizedBox(width: 10),
              FilledButton.icon(
                key: const Key('binding-add'),
                onPressed: widget.busy || _selected.isEmpty
                    ? null
                    : () {
                        widget.onAdd(_selected);
                        setState(() => _selected = '');
                      },
                icon: const Icon(Icons.add, size: 17),
                label: const Text('添加绑定'),
              ),
            ],
          ),
          const SizedBox(height: 12),
          Expanded(
            child: widget.items.isEmpty
                ? Center(
                    child: Text(
                      widget.emptyLabel,
                      textAlign: TextAlign.center,
                      style: TextStyle(color: t.faint),
                    ),
                  )
                : ListView.separated(
                    itemCount: widget.items.length,
                    separatorBuilder: (_, _) => const SizedBox(height: 8),
                    itemBuilder: (context, index) =>
                        _row(widget.items[index], index),
                  ),
          ),
          const SizedBox(height: 12),
          Row(
            children: [
              Text(
                '数组顺序即路由优先级 · 共 ${widget.items.length} 条绑定',
                style: TextStyle(fontSize: 11.5, color: t.faint),
              ),
              const Spacer(),
              TextButton(
                key: const Key('binding-revert'),
                onPressed: widget.busy || !widget.dirty
                    ? null
                    : widget.onRevert,
                child: const Text('还原'),
              ),
              const SizedBox(width: 8),
              BusyButton(
                key: const Key('binding-save'),
                busy: widget.busy,
                onPressed: !widget.dirty ? null : widget.onSave,
                child: const Text('保存绑定'),
              ),
            ],
          ),
        ],
      ),
    );
  }

  Widget _row(BindingItem item, int index) {
    final t = context.tokens;
    return Container(
      key: ValueKey('binding-${item.id}'),
      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
      decoration: BoxDecoration(
        color: t.bg,
        borderRadius: BorderRadius.circular(10),
        border: Border.all(color: t.border),
      ),
      child: Row(
        children: [
          SizedBox(
            width: 28,
            child: Text(
              '${index + 1}',
              textAlign: TextAlign.center,
              style: TextStyle(fontSize: 12, color: t.faint),
            ),
          ),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Wrap(
                  spacing: 7,
                  crossAxisAlignment: WrapCrossAlignment.center,
                  children: [
                    Text(
                      item.title,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        fontSize: 13.5,
                        fontWeight: FontWeight.w600,
                        color: t.ink,
                      ),
                    ),
                    if (!item.targetEnabled)
                      StatusPill(
                        label: '目标已禁用',
                        color: t.dim,
                        background: t.surface,
                      ),
                  ],
                ),
                if (item.subtitle.isNotEmpty)
                  Text(
                    item.subtitle,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 11.5, color: t.faint),
                  ),
              ],
            ),
          ),
          Switch(
            key: Key('binding-toggle-${item.id}'),
            value: item.enabled,
            onChanged: widget.busy ? null : (_) => widget.onToggle(index),
          ),
          IconButton(
            key: Key('binding-up-${item.id}'),
            tooltip: '上移',
            onPressed: widget.busy || index == 0
                ? null
                : () => widget.onMove(index, index - 1),
            icon: const Icon(Icons.arrow_upward, size: 17),
          ),
          IconButton(
            key: Key('binding-down-${item.id}'),
            tooltip: '下移',
            onPressed: widget.busy || index == widget.items.length - 1
                ? null
                : () => widget.onMove(index, index + 1),
            icon: const Icon(Icons.arrow_downward, size: 17),
          ),
          IconButton(
            key: Key('binding-remove-${item.id}'),
            tooltip: '解除绑定',
            onPressed: widget.busy ? null : () => widget.onRemove(index),
            icon: Icon(Icons.link_off, size: 18, color: t.danger),
          ),
        ],
      ),
    );
  }
}
