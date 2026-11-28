import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/collapsible_section.dart';
import '../ui/draft_guard.dart';
import '../ui/feedback.dart';
import '../ui/form_page.dart';
import '../ui/hover_card.dart';
import '../ui/json_field.dart';
import '../ui/styled_dropdown.dart';
import '../ui/summary_band.dart';

/// 单个 Group 的完整有序 Member 草稿。过滤只派生可见子集，保存始终 PUT
/// 完整 _drafts；校验或网络失败不回滚本地修改。
class MembersEditor extends StatefulWidget {
  const MembersEditor({
    super.key,
    required this.client,
    required this.groupId,
    required this.initialMembers,
    this.onSaved,
    this.onDirtyChanged,
    this.onOpenRuntime,
  });

  final ApiClient client;
  final String groupId;
  final List<Member> initialMembers;
  final ValueChanged<List<Member>>? onSaved;
  final ValueChanged<bool>? onDirtyChanged;
  final ValueChanged<RuntimeSeed>? onOpenRuntime;

  @override
  MembersEditorState createState() => MembersEditorState();
}

class MembersEditorState extends State<MembersEditor> {
  late List<MemberDraft> _drafts = _fromRead(widget.initialMembers);
  bool _dirty = false;
  bool _busy = false;
  Object? _error;
  String _protocolFilter = 'all';
  String _enabledFilter = 'all';
  bool _showMemberForm = false;
  bool _memberFormDirty = false;
  MemberDraft? _editing;

  static List<MemberDraft> _fromRead(List<Member> members) => [
    for (final member in members) MemberDraft.fromMember(member),
  ];

  bool get hasDirtyDraft => _dirty || (_showMemberForm && _memberFormDirty);
  bool get _filtered => _protocolFilter != 'all' || _enabledFilter != 'all';

  List<MemberDraft> get _visible => _drafts.where((draft) {
    final protocolHit =
        _protocolFilter == 'all' || draft.protocol == _protocolFilter;
    final enabledHit = switch (_enabledFilter) {
      'enabled' => draft.enabled,
      'disabled' => !draft.enabled,
      _ => true,
    };
    return protocolHit && enabledHit;
  }).toList();

  @override
  void didUpdateWidget(MembersEditor oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.initialMembers != widget.initialMembers &&
        !_dirty &&
        !_showMemberForm) {
      _drafts = _fromRead(widget.initialMembers);
    }
  }

  void _notifyDirty() => widget.onDirtyChanged?.call(hasDirtyDraft);

  /// 主从页切 Group、主壳切导航和换连接共用此出口。
  Future<bool> confirmLeave(String action) async {
    if (_busy) return false;
    if (hasDirtyDraft && !await confirmDiscard(context, action: action)) {
      return false;
    }
    if (!mounted) return false;
    setState(() {
      _drafts = _fromRead(widget.initialMembers);
      _dirty = false;
      _error = null;
      _showMemberForm = false;
      _memberFormDirty = false;
      _editing = null;
    });
    _notifyDirty();
    return true;
  }

  void _reorder(int oldIndex, int newIndex) {
    if (_busy || _filtered) return;
    setState(() {
      final moved = _drafts.removeAt(oldIndex);
      _drafts.insert(newIndex, moved);
      _dirty = true;
      _error = null;
    });
    _notifyDirty();
  }

  void _openForm(MemberDraft? initial) {
    if (_busy) return;
    setState(() {
      _editing = initial;
      _memberFormDirty = false;
      _showMemberForm = true;
    });
  }

  void _memberFormDone(MemberDraft? draft) {
    setState(() {
      if (draft != null) {
        final editing = _editing;
        if (editing == null) {
          _drafts.add(draft);
        } else {
          final index = _drafts.indexWhere(
            (item) => item.localKey == editing.localKey,
          );
          if (index >= 0) {
            _drafts[index] = draft;
          } else {
            // 外部刷新碰巧移除了原行时也不丢弃用户刚提交的编辑。
            _drafts.add(draft);
          }
        }
        _dirty = true;
        _error = null;
      }
      _showMemberForm = false;
      _memberFormDirty = false;
      _editing = null;
    });
    _notifyDirty();
  }

  void _remove(MemberDraft draft) {
    setState(() {
      _drafts.removeWhere((item) => item.localKey == draft.localKey);
      _dirty = true;
      _error = null;
    });
    _notifyDirty();
  }

  void _revert() {
    setState(() {
      _drafts = _fromRead(widget.initialMembers);
      _dirty = false;
      _error = null;
    });
    _notifyDirty();
  }

  Future<void> _save() async {
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      // 不过滤、不按可见索引重排：一次 PUT 提交完整本地草稿。
      final saved = await widget.client.replaceMembers(widget.groupId, _drafts);
      if (!mounted) return;
      setState(() {
        _drafts = _fromRead(saved);
        _dirty = false;
      });
      _notifyDirty();
      widget.onSaved?.call(saved);
      showInfo(context, 'Member 配置与顺序已保存');
    } catch (error) {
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
    return Stack(
      alignment: Alignment.topLeft,
      children: [
        Offstage(offstage: _showMemberForm, child: _editor()),
        if (_showMemberForm)
          MemberForm(
            key: const Key('member-inline-form'),
            initial: _editing,
            inline: true,
            onDone: _memberFormDone,
            onDirtyChanged: (dirty) {
              _memberFormDirty = dirty;
              _notifyDirty();
            },
          ),
      ],
    );
  }

  Widget _editor() {
    final t = context.tokens;
    final visible = _visible;
    return SingleChildScrollView(
      child: Container(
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
            Wrap(
              spacing: 8,
              runSpacing: 8,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: [
                ConstrainedBox(
                  constraints: const BoxConstraints(minWidth: 240),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    mainAxisSize: MainAxisSize.min,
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
                        _filtered
                            ? '过滤仅影响显示；过滤态禁拖，保存仍提交完整草稿'
                            : '拖拽调整故障切换顺序；保存前不会修改服务端',
                        style: TextStyle(fontSize: 11.5, color: t.faint),
                      ),
                    ],
                  ),
                ),
                if (_dirty)
                  TextButton(
                    onPressed: _busy ? null : _revert,
                    child: const Text('放弃改动'),
                  ),
                OutlinedButton.icon(
                  onPressed: _busy ? null : () => _openForm(null),
                  icon: const Icon(Icons.add, size: 16),
                  label: const Text('添加 Member'),
                ),
                BusyButton(
                  busy: _busy,
                  onPressed: _dirty ? _save : null,
                  child: const Text('保存整组'),
                ),
              ],
            ),
            const SizedBox(height: 12),
            Wrap(
              spacing: 10,
              runSpacing: 8,
              children: [
                StyledDropdown(
                  key: const Key('member-protocol-filter'),
                  value: _protocolFilter,
                  options: const ['all', ...protocols],
                  labelOf: (value) =>
                      value == 'all' ? '全部协议' : protocolLabel(value),
                  fitContent: true,
                  decoration: const InputDecoration(
                    labelText: '协议',
                    border: OutlineInputBorder(),
                  ),
                  onChanged: (value) =>
                      setState(() => _protocolFilter = value ?? 'all'),
                ),
                StyledDropdown(
                  key: const Key('member-enabled-filter'),
                  value: _enabledFilter,
                  options: const ['all', 'enabled', 'disabled'],
                  labelOf: (value) => switch (value) {
                    'enabled' => '仅启用',
                    'disabled' => '仅禁用',
                    _ => '全部启停状态',
                  },
                  fitContent: true,
                  decoration: const InputDecoration(
                    labelText: '启停',
                    border: OutlineInputBorder(),
                  ),
                  onChanged: (value) =>
                      setState(() => _enabledFilter = value ?? 'all'),
                ),
                if (_filtered)
                  Padding(
                    padding: const EdgeInsets.symmetric(vertical: 12),
                    child: Text(
                      '显示 ${visible.length} / ${_drafts.length}',
                      style: TextStyle(fontSize: 12, color: t.faint),
                    ),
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
              _empty('还没有 Member，请先添加完整上游端点。')
            else if (visible.isEmpty)
              _empty('没有符合当前过滤条件的 Member；完整草稿仍保留。')
            else if (_filtered)
              Column(
                children: [
                  for (final draft in visible)
                    _memberCard(draft, _drafts.indexOf(draft), null),
                ],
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
                    _memberCard(_drafts[index], index, index),
              ),
          ],
        ),
      ),
    );
  }

  Widget _empty(String message) => Container(
    padding: const EdgeInsets.symmetric(vertical: 28),
    decoration: BoxDecoration(
      color: context.tokens.bg,
      borderRadius: BorderRadius.circular(10),
    ),
    child: Center(
      child: Text(message, style: TextStyle(color: context.tokens.faint)),
    ),
  );

  Widget _memberCard(MemberDraft draft, int index, int? dragIndex) {
    final t = context.tokens;
    return Padding(
      key: ValueKey(draft.localKey),
      padding: EdgeInsets.only(bottom: index == _drafts.length - 1 ? 0 : 8),
      child: HoverCard(
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 10),
          child: Row(
            children: [
              if (dragIndex != null)
                ReorderableDragStartListener(
                  index: dragIndex,
                  child: MouseRegion(
                    cursor: SystemMouseCursors.grab,
                    child: Tooltip(
                      message: '拖拽排序',
                      child: Padding(
                        padding: const EdgeInsets.all(8),
                        child: Icon(
                          Icons.drag_indicator,
                          size: 20,
                          color: t.faint,
                        ),
                      ),
                    ),
                  ),
                )
              else
                Padding(
                  padding: const EdgeInsets.all(8),
                  child: Tooltip(
                    message: '过滤状态禁用拖拽',
                    child: Icon(
                      Icons.filter_alt_outlined,
                      size: 18,
                      color: t.faint,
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
              if (draft.id.isNotEmpty && widget.onOpenRuntime != null)
                IconButton(
                  tooltip: '查看运行态',
                  onPressed: _busy
                      ? null
                      : () => widget.onOpenRuntime!(
                          RuntimeSeed(
                            groupId: widget.groupId,
                            memberId: draft.id,
                          ),
                        ),
                  icon: const Icon(Icons.monitor_heart_outlined, size: 18),
                ),
              IconButton(
                tooltip: '编辑 Member',
                onPressed: _busy ? null : () => _openForm(draft),
                icon: const Icon(Icons.edit_outlined, size: 18),
              ),
              IconButton(
                tooltip: '移除 Member',
                onPressed: _busy ? null : () => _remove(draft),
                icon: Icon(Icons.delete_outline, size: 18, color: t.danger),
              ),
            ],
          ),
        ),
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
  const MemberForm({
    super.key,
    this.initial,
    this.inline = false,
    this.onDone,
    this.onDirtyChanged,
  });

  final MemberDraft? initial;
  final bool inline;
  final ValueChanged<MemberDraft?>? onDone;
  final ValueChanged<bool>? onDirtyChanged;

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
  bool _dirty = false;
  String? _headersSemanticError;

  bool get _existing => widget.initial?.id.isNotEmpty ?? false;

  @override
  void initState() {
    super.initState();
    for (final controller in [
      _name,
      _baseUrl,
      _nativeModel,
      _headers,
      _apiKey,
    ]) {
      controller.addListener(_changed);
    }
  }

  @override
  void dispose() {
    for (final controller in [
      _name,
      _baseUrl,
      _nativeModel,
      _headers,
      _apiKey,
    ]) {
      controller
        ..removeListener(_changed)
        ..dispose();
    }
    super.dispose();
  }

  bool _computeDirty() {
    final initial = widget.initial;
    return _name.text.trim() != (initial?.name ?? '') ||
        _protocol != (initial?.protocol ?? protocols.first) ||
        _baseUrl.text.trim() != (initial?.baseUrl ?? '') ||
        _nativeModel.text.trim() != (initial?.nativeModel ?? '') ||
        _headers.text != prettyJson(initial?.headers) ||
        _enabled != (initial?.enabled ?? true) ||
        _keyTouched ||
        _clearKey;
  }

  void _changed() {
    final dirty = _computeDirty();
    if (dirty == _dirty) return;
    _dirty = dirty;
    widget.onDirtyChanged?.call(dirty);
    if (mounted) setState(() {});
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

  Future<void> _cancel() async {
    if (_dirty && !await confirmDiscard(context, action: '取消编辑')) return;
    if (!mounted) return;
    if (widget.inline) {
      widget.onDone?.call(null);
    } else {
      Navigator.of(context).pop();
    }
  }

  void _finish(MemberDraft draft) {
    if (widget.inline) {
      widget.onDone?.call(draft);
    } else {
      Navigator.of(context).pop(draft);
    }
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
    final keepSecret = !_keyTouched && !_clearKey;
    _finish(
      MemberDraft(
        id: initial?.id ?? '',
        groupId: initial?.groupId ?? '',
        name: _name.text.trim(),
        protocol: _protocol,
        baseUrl: _baseUrl.text.trim(),
        nativeModel: _nativeModel.text.trim(),
        headers: headers,
        defaults: initial?.defaults ?? const {},
        overrides: initial?.overrides ?? const {},
        strip: initial?.strip ?? const [],
        enabled: _enabled,
        apiKey: keepSecret ? null : (_clearKey ? '' : _apiKey.text),
        apiKeyTouched: !keepSecret,
        localKey: initial?.localKey,
      ),
    );
  }

  String get _basicSubtitle {
    final parts = [
      _name.text.trim(),
      _protocol,
      _nativeModel.text.trim(),
    ].where((part) => part.isNotEmpty).toList();
    return parts.isEmpty ? 'Member、协议与上游模型' : parts.join(' · ');
  }

  Widget _basicSection() => CollapsibleSection(
    key: const Key('member-basic-section'),
    icon: Icons.smart_toy_outlined,
    title: '基本信息',
    subtitle: _basicSubtitle,
    initiallyExpanded: true,
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        FormRow2(
          LabeledField(
            label: 'Member 名称',
            child: TextFormField(
              key: const Key('member-name-field'),
              controller: _name,
              autofocus: true,
              decoration: const InputDecoration(
                hintText: '例如 主账号 / 备用端点',
                border: OutlineInputBorder(),
              ),
              onChanged: (_) => setState(() {}),
              validator: _required,
            ),
          ),
          LabeledField(
            label: '协议',
            child: StyledDropdownFormField(
              key: const Key('member-protocol-field'),
              value: _protocol,
              options: protocols,
              labelOf: protocolLabel,
              decoration: const InputDecoration(border: OutlineInputBorder()),
              onChanged: (value) {
                setState(() => _protocol = value ?? _protocol);
                _changed();
              },
            ),
          ),
        ),
        const SizedBox(height: 20),
        LabeledField(
          label: 'Base URL',
          child: TextFormField(
            key: const Key('member-base-url-field'),
            controller: _baseUrl,
            decoration: const InputDecoration(
              hintText: 'https://api.example.com 或 https://host/v1',
              border: OutlineInputBorder(),
            ),
            validator: _validateBaseUrl,
          ),
        ),
        const SizedBox(height: 20),
        LabeledField(
          label: '上游模型名',
          hint: '转发时仅改写 body.model，入站与上游协议必须一致',
          child: TextFormField(
            key: const Key('member-native-model-field'),
            controller: _nativeModel,
            decoration: const InputDecoration(
              hintText: '输入上游实际接受的模型名',
              border: OutlineInputBorder(),
            ),
            onChanged: (_) => setState(() {}),
            validator: _required,
          ),
        ),
        const SizedBox(height: 20),
        LabeledField(
          label: 'API Key（可空）',
          hint: _existing ? '未修改时保留原密钥；显式清除请使用下方开关' : '无认证上游可留空',
          child: TextFormField(
            key: const Key('member-api-key-field'),
            controller: _apiKey,
            enabled: !_clearKey,
            obscureText: !_revealKey,
            onChanged: (_) {
              _keyTouched = true;
              _headersSemanticError = null;
              _changed();
            },
            decoration: InputDecoration(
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
        ),
        if (_existing)
          SwitchListTile(
            value: _clearKey,
            onChanged: (value) {
              setState(() {
                _clearKey = value;
                _keyTouched = true;
                if (value) _apiKey.clear();
              });
              _changed();
            },
            title: const Text('清除已配置 API Key'),
            subtitle: const Text('开启并保存后改为无认证上游；关闭不会自动恢复原密钥'),
            contentPadding: EdgeInsets.zero,
          ),
        const SizedBox(height: 8),
        SwitchListTile(
          value: _enabled,
          onChanged: (value) {
            setState(() => _enabled = value);
            _changed();
          },
          title: const Text('启用 Member'),
          subtitle: const Text('禁用成员不会进入路由候选'),
          contentPadding: EdgeInsets.zero,
        ),
      ],
    ),
  );

  Widget _headersSection() => CollapsibleSection(
    key: const Key('member-headers-section'),
    icon: Icons.http_outlined,
    title: '自定义 headers',
    subtitle: widget.initial?.headers.isNotEmpty == true
        ? '${widget.initial!.headers.length} 个请求头 · 字符串值'
        : '字符串值 · 不覆盖 Relay 认证头',
    initiallyExpanded: widget.initial?.headers.isNotEmpty ?? false,
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        JsonField(
          key: const Key('member-headers-field'),
          label: 'headers JSON（可空）',
          helper: '值必须是字符串；不能覆盖 Relay 生成的认证头',
          controller: _headers,
          onValidityChanged: (valid) {
            _headersValid = valid;
            if (valid) _headersSemanticError = null;
            if (mounted) setState(() {});
          },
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
      ],
    ),
  );

  @override
  Widget build(BuildContext context) {
    final editing = widget.initial != null;
    final title = editing ? '编辑 ${widget.initial!.name}' : '添加 Member';
    final form = Form(
      key: _formKey,
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          _basicSection(),
          const SizedBox(height: 26),
          _headersSection(),
        ],
      ),
    );
    if (widget.inline) {
      return FormPage(
        breadcrumbs: [
          CrumbLevel('模型组', onTap: _cancel),
          CrumbLevel('Members', onTap: _cancel),
          CrumbLevel(title),
        ],
        avatar: const ModelConfigAvatar(),
        onCancel: _cancel,
        onSubmit: _submit,
        submitEnabled: _headersValid,
        submitLabel: editing ? '应用到草稿' : '添加到草稿',
        child: form,
      );
    }
    return AlertDialog(
      title: Text(title),
      content: SizedBox(width: 580, child: SingleChildScrollView(child: form)),
      actions: [
        TextButton(onPressed: _cancel, child: const Text('取消')),
        FilledButton(
          onPressed: _headersValid ? _submit : null,
          child: Text(editing ? '应用到草稿' : '添加到草稿'),
        ),
      ],
    );
  }
}
