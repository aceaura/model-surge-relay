import 'package:flutter/material.dart';

import '../models.dart';

Future<Group?> showGroupForm(BuildContext context, {Group? initial}) =>
    showDialog<Group>(
      context: context,
      builder: (_) => GroupForm(initial: initial),
    );

class GroupForm extends StatefulWidget {
  const GroupForm({super.key, this.initial});
  final Group? initial;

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

  @override
  void dispose() {
    _name.dispose();
    _note.dispose();
    super.dispose();
  }

  void _submit() {
    if (!_formKey.currentState!.validate()) return;
    Navigator.of(context).pop(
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
    return AlertDialog(
      title: Text(editing ? '编辑模型组' : '新建模型组'),
      content: SizedBox(
        width: 500,
        child: Form(
          key: _formKey,
          child: SingleChildScrollView(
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
                SwitchListTile(
                  value: _enabled,
                  onChanged: (value) => setState(() => _enabled = value),
                  title: const Text('启用模型组'),
                  subtitle: const Text('禁用后数据面会拒绝此公开模型名的请求'),
                  contentPadding: EdgeInsets.zero,
                ),
              ],
            ),
          ),
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(context).pop(),
          child: const Text('取消'),
        ),
        FilledButton(onPressed: _submit, child: const Text('保存')),
      ],
    );
  }
}
