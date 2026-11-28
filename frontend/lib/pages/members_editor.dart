import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/feedback.dart';
import '../ui/json_field.dart';
import '../ui/styled_dropdown.dart';
import '../ui/summary_band.dart';

/// 单个 Group 的有序 Member 草稿。所有增删改和拖拽都先落在本机，
/// 只有整组保存才调用一次 PUT，失败时原草稿与顺序保持不动。
class MembersEditor extends StatefulWidget {
  const MembersEditor({
    super.key,
    required this.client,
    required this.groupId,
    required this.initialMembers,
    this.onSaved,
  });

  final ApiClient client;
  final String groupId;
  final List<Member> initialMembers;
  final ValueChanged<List<Member>>? onSaved;

  @override
  State<MembersEditor> createState() => _MembersEditorState();
}

class _MembersEditorState extends State<MembersEditor> {
  late List<MemberDraft> _drafts = _fromRead(widget.initialMembers);
  bool _dirty = false;
  bool _busy = false;
  Object? _error;

  static List<MemberDraft> _fromRead(List<Member> members) => [
    for (final member in members) MemberDraft.fromMember(member),
  ];

  @override
  void didUpdateWidget(MembersEditor oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.initialMembers != widget.initialMembers && !_dirty) {
      _drafts = _fromRead(widget.initialMembers);
    }
  }

  void _reorder(int oldIndex, int newIndex) {
    if (_busy) return;
    setState(() {
      final moved = _drafts.removeAt(oldIndex);
      _drafts.insert(newIndex, moved);
      _dirty = true;
      _error = null;
    });
  }

  Future<void> _add() async {
    final draft = await showMemberForm(context);
    if (draft == null) return;
    setState(() {
      _drafts.add(draft);
      _dirty = true;
      _error = null;
    });
  }

  Future<void> _edit(int index) async {
    final draft = await showMemberForm(context, initial: _drafts[index]);
    if (draft == null) return;
    setState(() {
      _drafts[index] = draft;
      _dirty = true;
      _error = null;
    });
  }

  void _remove(MemberDraft draft) {
    setState(() {
      _drafts.removeWhere((item) => item.localKey == draft.localKey);
      _dirty = true;
      _error = null;
    });
  }

  void _revert() {
    setState(() {
      _drafts = _fromRead(widget.initialMembers);
      _dirty = false;
      _error = null;
    });
  }

  Future<void> _save() async {
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      final saved = await widget.client.replaceMembers(widget.groupId, _drafts);
      if (!mounted) return;
      setState(() {
        _drafts = _fromRead(saved);
        _dirty = false;
      });
      widget.onSaved?.call(saved);
      showInfo(context, 'Member 配置与顺序已保存');
    } catch (error) {
      // 不回滚、不重新拉取：校验或网络失败后用户可修正/重试当前整组草稿。
      if (mounted) {
        setState(() => _error = error);
        showError(context, error);
      }
    } finally {
      if (mounted) setState(() => _busy = false);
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
      padding: const EdgeInsets.all(16),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Row(
            children: [
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      'Members${_dirty ? ' · 有未保存改动' : ''}',
                      style: TextStyle(
                        fontSize: 14,
                        fontWeight: FontWeight.w700,
                        color: t.ink,
                      ),
                    ),
                    const SizedBox(height: 3),
                    Text(
                      '拖拽调整故障切换顺序；保存前不会修改服务端',
                      style: TextStyle(fontSize: 11.5, color: t.faint),
                    ),
                  ],
                ),
              ),
              if (_dirty) ...[
                TextButton(
                  onPressed: _busy ? null : _revert,
                  child: const Text('放弃改动'),
                ),
                const SizedBox(width: 8),
              ],
              OutlinedButton.icon(
                onPressed: _busy ? null : _add,
                icon: const Icon(Icons.add, size: 16),
                label: const Text('添加 Member'),
              ),
              const SizedBox(width: 8),
              BusyButton(
                busy: _busy,
                onPressed: _dirty ? _save : null,
                child: const Text('保存整组'),
              ),
            ],
          ),
          if (_error != null)
            Padding(
              padding: const EdgeInsets.only(top: 10),
              child: SelectableText(
                describeError(_error!),
                style: TextStyle(fontSize: 12, color: t.danger),
              ),
            ),
          const SizedBox(height: 12),
          if (_drafts.isEmpty)
            Container(
              padding: const EdgeInsets.symmetric(vertical: 28),
              decoration: BoxDecoration(
                color: t.bg,
                borderRadius: BorderRadius.circular(10),
              ),
              child: Center(
                child: Text(
                  '还没有 Member，请先添加完整上游端点。',
                  style: TextStyle(color: t.faint),
                ),
              ),
            )
          else
            ReorderableListView.builder(
              shrinkWrap: true,
              physics: const NeverScrollableScrollPhysics(),
              buildDefaultDragHandles: false,
              itemCount: _drafts.length,
              onReorderItem: _reorder,
              proxyDecorator: (child, _, _) =>
                  Material(type: MaterialType.transparency, child: child),
              itemBuilder: (context, index) =>
                  _memberCard(_drafts[index], index),
            ),
        ],
      ),
    );
  }

  Widget _memberCard(MemberDraft draft, int index) {
    final t = context.tokens;
    return Container(
      key: ValueKey(draft.localKey),
      margin: EdgeInsets.only(bottom: index == _drafts.length - 1 ? 0 : 8),
      padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 10),
      decoration: BoxDecoration(
        color: t.bg,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
      ),
      child: Row(
        children: [
          ReorderableDragStartListener(
            index: index,
            child: MouseRegion(
              cursor: SystemMouseCursors.grab,
              child: Tooltip(
                message: '拖拽排序',
                child: Padding(
                  padding: const EdgeInsets.all(8),
                  child: Icon(Icons.drag_indicator, size: 20, color: t.faint),
                ),
              ),
            ),
          ),
          SizedBox(
            width: 28,
            child: Text(
              '${index + 1}',
              style: TextStyle(fontSize: 12, color: t.faint),
            ),
          ),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Row(
                  children: [
                    Flexible(
                      child: Text(
                        draft.name,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(
                          fontSize: 13.5,
                          fontWeight: FontWeight.w600,
                          color: t.ink,
                        ),
                      ),
                    ),
                    const SizedBox(width: 8),
                    if (!draft.enabled)
                      StatusPill(
                        label: '禁用',
                        color: t.dim,
                        background: t.border,
                      ),
                  ],
                ),
                const SizedBox(height: 4),
                Text(
                  '${protocolLabel(draft.protocol)} · ${draft.nativeModel}\n${draft.baseUrl}',
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 11.5, color: t.faint),
                ),
              ],
            ),
          ),
          IconButton(
            tooltip: '编辑 Member',
            onPressed: _busy ? null : () => _edit(index),
            icon: const Icon(Icons.edit_outlined, size: 18),
          ),
          IconButton(
            tooltip: '移除 Member',
            onPressed: _busy ? null : () => _remove(draft),
            icon: Icon(Icons.delete_outline, size: 18, color: t.danger),
          ),
        ],
      ),
    );
  }
}

Future<MemberDraft?> showMemberForm(
  BuildContext context, {
  MemberDraft? initial,
}) => showDialog<MemberDraft>(
  context: context,
  builder: (_) => MemberForm(initial: initial),
);

class MemberForm extends StatefulWidget {
  const MemberForm({super.key, this.initial});
  final MemberDraft? initial;

  @override
  State<MemberForm> createState() => _MemberFormState();
}

class _MemberFormState extends State<MemberForm> {
  final _formKey = GlobalKey<FormState>();
  late final TextEditingController _name = TextEditingController(
    text: widget.initial?.name ?? '',
  );
  late final TextEditingController _baseUrl = TextEditingController(
    text: widget.initial?.baseUrl ?? '',
  );
  late final TextEditingController _nativeModel = TextEditingController(
    text: widget.initial?.nativeModel ?? '',
  );
  late final TextEditingController _headers = TextEditingController(
    text: prettyJson(widget.initial?.headers),
  );
  final _apiKey = TextEditingController();

  late String _protocol = widget.initial?.protocol ?? protocols.first;
  late bool _enabled = widget.initial?.enabled ?? true;
  bool _revealKey = false;
  bool _keyTouched = false;
  bool _clearKey = false;
  bool _headersValid = true;
  String? _headersSemanticError;

  bool get _existing => widget.initial?.id.isNotEmpty ?? false;

  @override
  void dispose() {
    _name.dispose();
    _baseUrl.dispose();
    _nativeModel.dispose();
    _headers.dispose();
    _apiKey.dispose();
    super.dispose();
  }

  String? _required(String? value) =>
      value == null || value.trim().isEmpty ? '此项不能为空' : null;

  String? _validateBaseUrl(String? value) {
    final required = _required(value);
    if (required != null) return required;
    final uri = Uri.tryParse(value!.trim());
    if (uri == null ||
        !(uri.scheme == 'http' || uri.scheme == 'https') ||
        uri.host.isEmpty) {
      return '请输入合法的 HTTP(S) Base URL';
    }
    return null;
  }

  void _submit() {
    if (!_formKey.currentState!.validate() || !_headersValid) return;
    final (json, error) = parseJsonObject(_headers.text);
    if (error != null || json == null) return;
    final headers = <String, String>{};
    for (final entry in json.entries) {
      if (entry.value is! String) {
        setState(() => _headersSemanticError = 'header「${entry.key}」的值必须是字符串');
        return;
      }
      if (const {
        'authorization',
        'x-api-key',
      }.contains(entry.key.toLowerCase())) {
        setState(
          () => _headersSemanticError =
              '自定义 headers 不能覆盖 Authorization 或 x-api-key',
        );
        return;
      }
      headers[entry.key] = entry.value as String;
    }

    final initial = widget.initial;
    // 新建未触碰与编辑未修改都省略 api_key；只有显式输入/清除才发送。
    final keepSecret = !_keyTouched && !_clearKey;
    Navigator.of(context).pop(
      MemberDraft(
        id: initial?.id ?? '',
        groupId: initial?.groupId ?? '',
        name: _name.text.trim(),
        protocol: _protocol,
        baseUrl: _baseUrl.text.trim(),
        nativeModel: _nativeModel.text.trim(),
        headers: headers,
        enabled: _enabled,
        apiKey: keepSecret ? null : (_clearKey ? '' : _apiKey.text),
        apiKeyTouched: !keepSecret,
        localKey: initial?.localKey,
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final editing = widget.initial != null;
    return AlertDialog(
      title: Text(editing ? '编辑 Member' : '添加 Member'),
      content: SizedBox(
        width: 580,
        child: Form(
          key: _formKey,
          child: SingleChildScrollView(
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                TextFormField(
                  key: const Key('member-name-field'),
                  controller: _name,
                  autofocus: true,
                  decoration: const InputDecoration(
                    labelText: 'Member 名称',
                    hintText: '例如 主账号 / 备用端点',
                    border: OutlineInputBorder(),
                  ),
                  validator: _required,
                ),
                const SizedBox(height: 14),
                StyledDropdownFormField(
                  key: const Key('member-protocol-field'),
                  value: _protocol,
                  options: protocols,
                  labelOf: protocolLabel,
                  decoration: const InputDecoration(
                    labelText: '上游协议',
                    border: OutlineInputBorder(),
                  ),
                  onChanged: (value) =>
                      setState(() => _protocol = value ?? _protocol),
                ),
                const SizedBox(height: 14),
                TextFormField(
                  key: const Key('member-base-url-field'),
                  controller: _baseUrl,
                  decoration: const InputDecoration(
                    labelText: 'Base URL',
                    hintText: 'https://api.example.com 或 https://host/v1',
                    border: OutlineInputBorder(),
                  ),
                  validator: _validateBaseUrl,
                ),
                const SizedBox(height: 14),
                TextFormField(
                  key: const Key('member-native-model-field'),
                  controller: _nativeModel,
                  decoration: const InputDecoration(
                    labelText: '真实模型名',
                    helperText: '转发时仅改写 body.model，入站与上游协议必须一致',
                    border: OutlineInputBorder(),
                  ),
                  validator: _required,
                ),
                const SizedBox(height: 14),
                TextFormField(
                  key: const Key('member-api-key-field'),
                  controller: _apiKey,
                  enabled: !_clearKey,
                  obscureText: !_revealKey,
                  onChanged: (_) => setState(() {
                    _keyTouched = true;
                    _headersSemanticError = null;
                  }),
                  decoration: InputDecoration(
                    labelText: 'API Key（可空）',
                    helperText: _existing
                        ? '未修改时保留原密钥；显式清除请使用下方开关'
                        : '无认证上游可留空',
                    border: const OutlineInputBorder(),
                    suffixIcon: IconButton(
                      tooltip: _revealKey ? '隐藏 API Key' : '显示 API Key',
                      icon: Icon(
                        _revealKey ? Icons.visibility_off : Icons.visibility,
                      ),
                      onPressed: () => setState(() => _revealKey = !_revealKey),
                    ),
                  ),
                ),
                if (_existing)
                  SwitchListTile(
                    value: _clearKey,
                    onChanged: (value) => setState(() {
                      _clearKey = value;
                      if (value) _apiKey.clear();
                    }),
                    title: const Text('清除已配置 API Key'),
                    subtitle: const Text('开启并保存后改为无认证上游；关闭不会自动恢复原密钥'),
                    contentPadding: EdgeInsets.zero,
                  ),
                const SizedBox(height: 8),
                JsonField(
                  key: const Key('member-headers-field'),
                  label: '自定义 headers JSON（可空）',
                  helper: '值必须是字符串；不能覆盖 Relay 生成的认证头',
                  controller: _headers,
                  onValidityChanged: (valid) => setState(() {
                    _headersValid = valid;
                    if (valid) _headersSemanticError = null;
                  }),
                ),
                if (_headersSemanticError != null)
                  Padding(
                    padding: const EdgeInsets.only(top: 6),
                    child: Text(
                      _headersSemanticError!,
                      style: TextStyle(
                        fontSize: 12,
                        color: Theme.of(context).colorScheme.error,
                      ),
                    ),
                  ),
                SwitchListTile(
                  value: _enabled,
                  onChanged: (value) => setState(() => _enabled = value),
                  title: const Text('启用 Member'),
                  subtitle: const Text('禁用成员不会进入路由候选'),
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
        FilledButton(
          onPressed: _headersValid ? _submit : null,
          child: Text(editing ? '应用到草稿' : '添加到草稿'),
        ),
      ],
    );
  }
}
