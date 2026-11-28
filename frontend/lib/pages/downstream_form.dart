import 'package:flutter/material.dart';

import '../models.dart';
import '../ui/draft_guard.dart';
import '../ui/form_page.dart';

class DownstreamForm extends StatefulWidget {
  const DownstreamForm({
    super.key,
    this.initial,
    required this.onDone,
    this.onDirtyChanged,
  });

  final Downstream? initial;
  final ValueChanged<Downstream?> onDone;
  final ValueChanged<bool>? onDirtyChanged;

  @override
  State<DownstreamForm> createState() => _DownstreamFormState();
}

class _DownstreamFormState extends State<DownstreamForm> {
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

  void _changed() {
    final dirty =
        _name.text.trim() != (widget.initial?.name ?? '') ||
        _note.text.trim() != (widget.initial?.note ?? '') ||
        _enabled != (widget.initial?.enabled ?? true);
    if (dirty == _dirty) return;
    _dirty = dirty;
    widget.onDirtyChanged?.call(dirty);
    if (mounted) setState(() {});
  }

  Future<void> _cancel() async {
    if (_dirty && !await confirmDiscard(context, action: '取消编辑')) return;
    if (mounted) widget.onDone(null);
  }

  void _submit() {
    if (!(_formKey.currentState?.validate() ?? false)) return;
    widget.onDone(
      Downstream(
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
    return FormPage(
      breadcrumbs: [
        CrumbLevel('下游管理', onTap: _cancel),
        CrumbLevel(editing ? '编辑下游模型' : '新建下游模型'),
      ],
      onCancel: _cancel,
      onSubmit: _submit,
      submitLabel: '保存',
      child: Form(
        key: _formKey,
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            TextFormField(
              key: const Key('downstream-name-field'),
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
              key: const Key('downstream-note-field'),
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
                key: const Key('downstream-enabled-field'),
                value: _enabled,
                onChanged: (value) {
                  setState(() => _enabled = value);
                  _changed();
                },
                title: const Text('启用下游模型'),
                subtitle: const Text('禁用后数据面会拒绝此公开模型名的请求'),
                contentPadding: EdgeInsets.zero,
              ),
            ),
          ],
        ),
      ),
    );
  }
}
