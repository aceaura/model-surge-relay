import 'package:flutter/material.dart';

import '../models.dart';
import '../ui/draft_guard.dart';
import '../ui/form_page.dart';

/// 兼容旧调用方的弹窗入口；业务页面使用 GroupForm(inline: true)。
Future<Group?> showGroupForm(BuildContext context, {Group? initial}) =>
    showDialog<Group>(
      context: context,
      builder: (_) => GroupForm(initial: initial),
    );

class GroupForm extends StatefulWidget {
  const GroupForm({
    super.key,
    this.initial,
    this.inline = false,
    this.onDone,
    this.onDirtyChanged,
  });

  final Group? initial;
  final bool inline;
  final ValueChanged<Group?>? onDone;
  final ValueChanged<bool>? onDirtyChanged;

  @override
  State<GroupForm> createState() => _GroupFormState();
}

class _GroupFormState extends State<GroupForm> {
  final _formKey = GlobalKey<FormState>();
  late final TextEditingController _name = TextEditingController(
    text: widget.initial?.name ?? '',
  );
  late final TextEditingController _note = TextEditingController(
    text: widget.initial?.note ?? '',
  );
  late bool _enabled = widget.initial?.enabled ?? true;
  bool _dirty = false;

  @override
  void initState() {
    super.initState();
    _name.addListener(_changed);
    _note.addListener(_changed);
  }

  @override
  void dispose() {
    _name
      ..removeListener(_changed)
      ..dispose();
    _note
      ..removeListener(_changed)
      ..dispose();
    super.dispose();
  }

  bool _computeDirty() =>
      _name.text.trim() != (widget.initial?.name ?? '') ||
      _note.text.trim() != (widget.initial?.note ?? '') ||
      _enabled != (widget.initial?.enabled ?? true);

  void _changed() {
    final dirty = _computeDirty();
    if (dirty == _dirty) return;
    _dirty = dirty;
    widget.onDirtyChanged?.call(dirty);
    if (mounted) setState(() {});
  }

  void _finish(Group draft) {
    if (widget.inline) {
      widget.onDone?.call(draft);
    } else {
      Navigator.of(context).pop(draft);
    }
  }

  Future<void> _cancel() async {
    if (_dirty && !await confirmDiscard(context, action: '取消编辑')) return;
    if (!mounted) return;
    if (widget.inline) {
      widget.onDone?.call(null);
    } else {
      Navigator.of(context).pop();
    }
  }

  void _submit() {
    if (!_formKey.currentState!.validate()) return;
    _finish(
      Group(
        id: widget.initial?.id ?? '',
        name: _name.text.trim(),
        note: _note.text.trim(),
        enabled: _enabled,
        createdAt: widget.initial?.createdAt,
        updatedAt: widget.initial?.updatedAt,
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final editing = widget.initial != null;
    final title = editing ? '编辑模型组' : '新建模型组';
    final form = Form(
      key: _formKey,
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          TextFormField(
            key: const Key('group-name-field'),
            controller: _name,
            autofocus: true,
            decoration: const InputDecoration(
              labelText: '公开模型名',
              hintText: '例如 gpt-4o-pool',
              helperText: '客户端通过此名称调用；仅允许字母、数字、点、下划线和连字符',
              border: OutlineInputBorder(),
            ),
            validator: (value) {
              final name = value?.trim() ?? '';
              if (name.isEmpty) return '公开模型名不能为空';
              if (!RegExp(r'^[A-Za-z0-9._-]+$').hasMatch(name)) {
                return '名称包含不支持的字符';
              }
              return null;
            },
          ),
          if (editing) ...[
            const SizedBox(height: 8),
            Text(
              '改名会影响仍在使用旧公开模型名的客户端。',
              style: TextStyle(
                fontSize: 12,
                color: Theme.of(context).colorScheme.error,
              ),
            ),
          ],
          const SizedBox(height: 16),
          TextFormField(
            key: const Key('group-note-field'),
            controller: _note,
            minLines: 2,
            maxLines: 4,
            decoration: const InputDecoration(
              labelText: '备注（可空）',
              border: OutlineInputBorder(),
              alignLabelWithHint: true,
            ),
          ),
          Material(
            color: Colors.transparent,
            child: SwitchListTile(
              value: _enabled,
              onChanged: (value) {
                setState(() => _enabled = value);
                _changed();
              },
              title: const Text('启用模型组'),
              subtitle: const Text('禁用后数据面会拒绝此公开模型名的请求'),
              contentPadding: EdgeInsets.zero,
            ),
          ),
        ],
      ),
    );
    if (widget.inline) {
      return FormPage(
        breadcrumbs: [
          CrumbLevel('模型组', onTap: _cancel),
          CrumbLevel(title),
        ],
        onCancel: _cancel,
        onSubmit: _submit,
        submitLabel: '保存',
        child: form,
      );
    }
    return AlertDialog(
      title: Text(title),
      content: SizedBox(width: 500, child: SingleChildScrollView(child: form)),
      actions: [
        TextButton(onPressed: _cancel, child: const Text('取消')),
        FilledButton(onPressed: _submit, child: const Text('保存')),
      ],
    );
  }
}
