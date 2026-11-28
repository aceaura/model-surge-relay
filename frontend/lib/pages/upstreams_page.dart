import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/draft_guard.dart';
import '../ui/feedback.dart';
import '../ui/form_page.dart';
import '../ui/hover_card.dart';
import '../ui/json_field.dart';
import '../ui/page_header.dart';
import '../ui/styled_dropdown.dart';
import '../ui/summary_band.dart';

class _UpstreamEntry {
  const _UpstreamEntry(this.group, this.member);

  final Group group;
  final Member member;
}

/// 跨 Group 的 Member 管理页。所有变更都立即通过所属 Group 的整组 PUT
/// 落库；与模型组内的有序草稿编辑器不同，本页不改变 Member 顺序。
class UpstreamsPage extends StatefulWidget {
  const UpstreamsPage({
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
  UpstreamsPageState createState() => UpstreamsPageState();
}

class UpstreamsPageState extends State<UpstreamsPage> {
  List<Group>? _groups;
  Map<String, List<Member>> _members = const {};
  Object? _error;
  bool _loading = false;
  bool _refreshing = false;
  final _mutating = <String>{};

  final _searchController = TextEditingController();
  String _query = '';
  String _protocolFilter = 'all';
  String _enabledFilter = 'all';

  bool _showForm = false;
  bool _formDirty = false;
  bool _formBusy = false;
  Member? _editing;
  Member? _copyFrom;
  String _initialGroupId = '';

  @override
  void initState() {
    super.initState();
    widget.draftRegistry?.register('upstreams', confirmLeave);
    // IndexedStack 中的后台页不抢首次连接请求，首次激活时再加载。
    if (widget.active) _load();
  }

  @override
  void didUpdateWidget(UpstreamsPage oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.draftRegistry != widget.draftRegistry) {
      oldWidget.draftRegistry?.unregister('upstreams', confirmLeave);
      widget.draftRegistry?.register('upstreams', confirmLeave);
    }
    if (!oldWidget.active && widget.active) _load();
  }

  @override
  void dispose() {
    widget.draftRegistry?.unregister('upstreams', confirmLeave);
    _searchController.dispose();
    super.dispose();
  }

  bool get hasDirtyDraft => _showForm && _formDirty;

  Future<bool> confirmLeave(String action) async {
    if (!_showForm) return true;
    if (_formBusy) return false;
    if (_formDirty && !await confirmDiscard(context, action: action)) {
      return false;
    }
    if (!mounted) return false;
    setState(() {
      _showForm = false;
      _formDirty = false;
      _editing = null;
      _copyFrom = null;
    });
    return true;
  }

  Future<void> _load() async {
    // 自动激活刷新和手动刷新都不能清掉正在编辑的内容。
    if (_loading || _formDirty || _formBusy) return;
    _loading = true;
    setState(() {
      _refreshing = true;
      _error = null;
    });
    try {
      final groups = await widget.client.listGroups();
      final members = <String, List<Member>>{};
      for (final group in groups) {
        members[group.id] = await widget.client.listMembers(group.id);
      }
      if (!mounted || _formDirty || _formBusy) return;
      setState(() {
        _groups = groups;
        _members = members;
      });
    } catch (error) {
      if (mounted) setState(() => _error = error);
    } finally {
      if (mounted) setState(() => _refreshing = false);
      _loading = false;
    }
  }

  List<_UpstreamEntry> get _entries => [
    for (final group in _groups ?? const <Group>[])
      for (final member in _members[group.id] ?? const <Member>[])
        _UpstreamEntry(group, member),
  ];

  List<_UpstreamEntry> get _visible {
    final keywords = _query
        .toLowerCase()
        .split(RegExp(r'\s+'))
        .where((keyword) => keyword.isNotEmpty)
        .toList();
    return _entries.where((entry) {
      final member = entry.member;
      final fields = [
        member.name.toLowerCase(),
        entry.group.name.toLowerCase(),
        member.nativeModel.toLowerCase(),
        member.protocol.toLowerCase(),
        protocolLabel(member.protocol).toLowerCase(),
      ];
      final searchHit = keywords.every(
        (keyword) => fields.any((field) => field.contains(keyword)),
      );
      final protocolHit =
          _protocolFilter == 'all' || member.protocol == _protocolFilter;
      final enabledHit = switch (_enabledFilter) {
        'enabled' => member.enabled,
        'disabled' => !member.enabled,
        _ => true,
      };
      return searchHit && protocolHit && enabledHit;
    }).toList();
  }

  void _openCreate() {
    final groups = _groups;
    if (_refreshing || groups == null || groups.isEmpty) return;
    setState(() {
      _editing = null;
      _copyFrom = null;
      _initialGroupId = groups.first.id;
      _formDirty = false;
      _showForm = true;
    });
  }

  void _openEdit(_UpstreamEntry entry) {
    if (_refreshing) return;
    setState(() {
      _editing = entry.member;
      _copyFrom = null;
      _initialGroupId = entry.group.id;
      _formDirty = false;
      _showForm = true;
    });
  }

  void _openCopy(_UpstreamEntry entry) {
    if (_refreshing) return;
    setState(() {
      _editing = null;
      _copyFrom = entry.member;
      _initialGroupId = entry.group.id;
      _formDirty = false;
      _showForm = true;
    });
  }

  void _formDone(bool saved) {
    final editing = _editing != null;
    setState(() {
      _showForm = false;
      _formDirty = false;
      _formBusy = false;
      _editing = null;
      _copyFrom = null;
    });
    if (saved) {
      showInfo(context, editing ? '上游配置已保存' : '上游已创建');
      _load();
    }
  }

  String _mutationKey(String groupId, String memberId) => '$groupId/$memberId';

  Future<List<Member>?> _replaceGroup(
    String groupId,
    List<MemberDraft> drafts,
    String mutationKey,
  ) async {
    setState(() => _mutating.add(mutationKey));
    try {
      final saved = await widget.client.replaceMembers(groupId, drafts);
      if (!mounted) return null;
      setState(() {
        _members = {..._members, groupId: saved};
      });
      return saved;
    } catch (error) {
      if (mounted) showError(context, error);
      return null;
    } finally {
      if (mounted) setState(() => _mutating.remove(mutationKey));
    }
  }

  Future<void> _toggle(_UpstreamEntry entry) async {
    final member = entry.member;
    final key = _mutationKey(entry.group.id, member.id);
    if (_mutating.contains(key)) return;
    final drafts = [
      for (final item in _members[entry.group.id] ?? const <Member>[])
        MemberDraft.fromMember(
          item,
        ).copyWith(enabled: item.id == member.id ? !member.enabled : null),
    ];
    final saved = await _replaceGroup(entry.group.id, drafts, key);
    if (saved != null && mounted) {
      showInfo(context, '${member.name} 已${member.enabled ? '停用' : '启用'}');
    }
  }

  Future<void> _delete(_UpstreamEntry entry) async {
    final member = entry.member;
    final confirmed = await confirm(
      context,
      title: '删除上游 ${member.name}？',
      message:
          '将从模型组 ${entry.group.name} 中删除此 Member，其他 Member 及其顺序保持不变。该操作不可撤销。',
      confirmLabel: '确认删除',
    );
    if (!confirmed || !mounted) return;
    final key = _mutationKey(entry.group.id, member.id);
    final drafts = [
      for (final item in _members[entry.group.id] ?? const <Member>[])
        if (item.id != member.id) MemberDraft.fromMember(item),
    ];
    final saved = await _replaceGroup(entry.group.id, drafts, key);
    if (saved != null && mounted) showInfo(context, '${member.name} 已删除');
  }

  @override
  Widget build(BuildContext context) {
    if (_showForm) {
      return UpstreamForm(
        key: ValueKey(
          _editing != null
              ? 'edit-${_editing!.groupId}-${_editing!.id}'
              : _copyFrom != null
              ? 'copy-${_copyFrom!.groupId}-${_copyFrom!.id}'
              : 'create',
        ),
        client: widget.client,
        groups: _groups ?? const [],
        membersByGroup: _members,
        initialGroupId: _initialGroupId,
        editing: _editing,
        copyFrom: _copyFrom,
        onDone: _formDone,
        onDirtyChanged: (dirty) => _formDirty = dirty,
        onBusyChanged: (busy) => _formBusy = busy,
      );
    }

    final groups = _groups;
    if (groups == null && _error == null) {
      // 常驻后台页尚未首次激活时不渲染永久 spinner，避免宿主 pumpAndSettle 卡住。
      if (!widget.active) return const SizedBox.shrink();
      return const Center(child: CircularProgressIndicator());
    }
    if (groups == null) {
      return ErrorPanel(
        error: _error!,
        onRetry: _load,
        onOpenSettings: widget.onOpenSettings,
      );
    }

    final entries = _entries;
    final visible = _visible;
    final enabled = entries.where((entry) => entry.member.enabled).length;
    return Column(
      children: [
        PageHeader(
          title: '上游管理',
          subtitle: '集中管理所有模型组的 Member；保存时整组替换且保持原顺序',
          count: visible.length,
          trailing: [
            if (_refreshing)
              const Padding(
                padding: EdgeInsets.only(right: 10),
                child: SizedBox(
                  width: 18,
                  height: 18,
                  child: CircularProgressIndicator(strokeWidth: 2),
                ),
              ),
            OutlinedButton.icon(
              key: const Key('upstreams-refresh'),
              onPressed: _refreshing ? null : _load,
              icon: const Icon(Icons.refresh, size: 17),
              label: const Text('刷新'),
            ),
            const SizedBox(width: 8),
            FilledButton.icon(
              key: const Key('upstreams-create'),
              onPressed: _refreshing || groups.isEmpty ? null : _openCreate,
              icon: const Icon(Icons.add, size: 17),
              label: const Text('新建上游'),
            ),
          ],
        ),
        SummaryBand(
          summary: '共 ${entries.length} 个上游 · ${groups.length} 个模型组',
          stats: [
            BandStat('启用', enabled, tone: BandTone.success),
            BandStat('禁用', entries.length - enabled),
            for (final protocol in protocols)
              BandStat(
                protocolLabel(protocol),
                entries
                    .where((entry) => entry.member.protocol == protocol)
                    .length,
                tone: BandTone.primary,
              ),
          ],
          description: '默认参数补缺根键，覆盖参数强制压盖，strip 最后删除',
          searchHint: '搜索名称、Group 或真实模型，空格分隔多关键字',
          controller: _searchController,
          onSearch: (value) => setState(() => _query = value),
        ),
        Padding(
          padding: const EdgeInsets.fromLTRB(24, 0, 24, 14),
          child: Wrap(
            spacing: 10,
            runSpacing: 8,
            crossAxisAlignment: WrapCrossAlignment.center,
            children: [
              StyledDropdown(
                key: const Key('upstreams-protocol-filter'),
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
                key: const Key('upstreams-enabled-filter'),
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
              Text(
                '显示 ${visible.length} / ${entries.length}',
                style: TextStyle(fontSize: 12, color: context.tokens.faint),
              ),
            ],
          ),
        ),
        if (_error != null)
          Padding(
            padding: const EdgeInsets.fromLTRB(24, 0, 24, 12),
            child: Row(
              children: [
                Expanded(
                  child: Text(
                    describeError(_error!),
                    style: TextStyle(color: context.tokens.danger),
                  ),
                ),
                TextButton(onPressed: _load, child: const Text('重试')),
              ],
            ),
          ),
        Expanded(
          child: entries.isEmpty
              ? _empty(
                  groups.isEmpty
                      ? '还没有模型组，请先在模型组页创建公开模型名。'
                      : '还没有上游，点击右上角新建完整端点。',
                )
              : visible.isEmpty
              ? _empty('没有符合当前搜索与过滤条件的上游。')
              : ListView.separated(
                  padding: const EdgeInsets.fromLTRB(24, 0, 24, 24),
                  itemCount: visible.length,
                  separatorBuilder: (_, _) => const SizedBox(height: 12),
                  itemBuilder: (context, index) => _card(visible[index]),
                ),
        ),
      ],
    );
  }

  Widget _empty(String message) => Container(
    margin: const EdgeInsets.fromLTRB(24, 0, 24, 24),
    decoration: BoxDecoration(
      color: context.tokens.surface,
      border: Border.all(color: context.tokens.border),
      borderRadius: BorderRadius.circular(AppConst.radiusCard),
    ),
    child: Center(
      child: Text(message, style: TextStyle(color: context.tokens.faint)),
    ),
  );

  Widget _card(_UpstreamEntry entry) {
    final t = context.tokens;
    final group = entry.group;
    final member = entry.member;
    final key = _mutationKey(group.id, member.id);
    final busy = _mutating.contains(key);
    final params = [
      if (member.defaults.isNotEmpty) '默认 ${member.defaults.length} 项',
      if (member.overrides.isNotEmpty) '覆盖 ${member.overrides.length} 项',
      if (member.strip.isNotEmpty) 'strip ${member.strip.length} 条',
    ];
    return HoverCard(
      key: ValueKey('upstream-${group.id}-${member.id}'),
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 14),
        child: Row(
          children: [
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Wrap(
                    spacing: 8,
                    runSpacing: 5,
                    crossAxisAlignment: WrapCrossAlignment.center,
                    children: [
                      Text(
                        member.name,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(
                          fontSize: 15,
                          fontWeight: FontWeight.w600,
                          color: t.ink,
                        ),
                      ),
                      StatusPill(
                        label: group.name,
                        color: t.primaryInk,
                        background: t.primarySoft,
                      ),
                      if (!group.enabled)
                        StatusPill(
                          label: 'Group 已禁用',
                          color: t.dim,
                          background: t.bg,
                        ),
                    ],
                  ),
                  const SizedBox(height: 5),
                  Text(
                    '${protocolLabel(member.protocol)} · 真实模型 ${member.nativeModel}',
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 12, color: t.dim),
                  ),
                  const SizedBox(height: 3),
                  Text(
                    member.baseUrl,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 11.5, color: t.faint),
                  ),
                  const SizedBox(height: 3),
                  Text(
                    params.isEmpty ? '无附加参数' : params.join(' · '),
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 11.5, color: t.faint),
                  ),
                ],
              ),
            ),
            const SizedBox(width: 8),
            if (busy)
              const SizedBox(
                width: 30,
                height: 24,
                child: Center(
                  child: SizedBox(
                    width: 18,
                    height: 18,
                    child: CircularProgressIndicator(strokeWidth: 2),
                  ),
                ),
              )
            else
              Switch(
                key: Key('upstream-toggle-${group.id}-${member.id}'),
                value: member.enabled,
                onChanged: (_) => _toggle(entry),
              ),
            _action(
              Icons.edit_outlined,
              '编辑上游',
              busy ? null : () => _openEdit(entry),
              t,
            ),
            _action(
              Icons.copy_outlined,
              '拷贝创建',
              busy ? null : () => _openCopy(entry),
              t,
            ),
            if (widget.onOpenRuntime != null)
              _action(
                Icons.monitor_heart_outlined,
                '查看运行态',
                busy
                    ? null
                    : () => widget.onOpenRuntime!(
                        RuntimeSeed(groupId: group.id, memberId: member.id),
                      ),
                t,
              ),
            _action(
              Icons.delete_outline,
              '删除上游',
              busy ? null : () => _delete(entry),
              t,
              danger: true,
            ),
          ],
        ),
      ),
    );
  }

  Widget _action(
    IconData icon,
    String tooltip,
    VoidCallback? onPressed,
    AppTokens t, {
    bool danger = false,
  }) => IconButton(
    tooltip: tooltip,
    icon: Icon(icon, size: 18, color: danger ? t.danger : t.faint),
    splashRadius: 18,
    visualDensity: VisualDensity.compact,
    onPressed: onPressed,
  );
}

/// 上游页的内联创建/编辑表单。拷贝创建只继承非密钥配置；已有 Member
/// 的 API Key 默认保留，输入新值表示替换，显式开关表示清除。
class UpstreamForm extends StatefulWidget {
  const UpstreamForm({
    super.key,
    required this.client,
    required this.groups,
    required this.membersByGroup,
    required this.initialGroupId,
    required this.onDone,
    this.editing,
    this.copyFrom,
    this.onDirtyChanged,
    this.onBusyChanged,
  });

  final ApiClient client;
  final List<Group> groups;
  final Map<String, List<Member>> membersByGroup;
  final String initialGroupId;
  final ValueChanged<bool> onDone;
  final Member? editing;
  final Member? copyFrom;
  final ValueChanged<bool>? onDirtyChanged;
  final ValueChanged<bool>? onBusyChanged;

  @override
  State<UpstreamForm> createState() => _UpstreamFormState();
}

class _UpstreamFormState extends State<UpstreamForm> {
  final _formKey = GlobalKey<FormState>();

  Member? get _source => widget.editing ?? widget.copyFrom;
  bool get _isEdit => widget.editing != null;

  late final TextEditingController _name = TextEditingController(
    text:
        widget.editing?.name ??
        (widget.copyFrom == null ? '' : '${widget.copyFrom!.name}-copy'),
  );
  late final TextEditingController _baseUrl = TextEditingController(
    text: _source?.baseUrl ?? '',
  );
  late final TextEditingController _nativeModel = TextEditingController(
    text: _source?.nativeModel ?? '',
  );
  late final TextEditingController _headers = TextEditingController(
    text: prettyJson(_source?.headers),
  );
  late final TextEditingController _defaults = TextEditingController(
    text: prettyJson(_source?.defaults),
  );
  late final TextEditingController _overrides = TextEditingController(
    text: prettyJson(_source?.overrides),
  );
  final _apiKey = TextEditingController();

  late String _groupId = _source?.groupId.isNotEmpty == true
      ? _source!.groupId
      : widget.initialGroupId;
  late String _protocol = _source?.protocol ?? protocols.first;
  late bool _enabled = _source?.enabled ?? true;
  late final List<_StripRow> _stripRows = [
    for (final path in _source?.strip ?? const <String>[]) _StripRow(path),
  ];

  bool _revealKey = false;
  bool _keyTouched = false;
  bool _clearKey = false;
  bool _headersValid = true;
  bool _defaultsValid = true;
  bool _overridesValid = true;
  bool _dirty = false;
  bool _busy = false;
  String? _headersSemanticError;

  String get _initialName =>
      widget.editing?.name ??
      (widget.copyFrom == null ? '' : '${widget.copyFrom!.name}-copy');
  String get _initialGroup => _source?.groupId.isNotEmpty == true
      ? _source!.groupId
      : widget.initialGroupId;

  @override
  void initState() {
    super.initState();
    for (final controller in [
      _name,
      _baseUrl,
      _nativeModel,
      _headers,
      _defaults,
      _overrides,
      _apiKey,
    ]) {
      controller.addListener(_changed);
    }
    for (final row in _stripRows) {
      row.controller.addListener(_changed);
    }
  }

  @override
  void dispose() {
    for (final controller in [
      _name,
      _baseUrl,
      _nativeModel,
      _headers,
      _defaults,
      _overrides,
      _apiKey,
    ]) {
      controller
        ..removeListener(_changed)
        ..dispose();
    }
    for (final row in _stripRows) {
      row.dispose(_changed);
    }
    super.dispose();
  }

  bool _sameStrip() {
    final initial = _source?.strip ?? const <String>[];
    if (initial.length != _stripRows.length) return false;
    for (var index = 0; index < initial.length; index++) {
      if (initial[index] != _stripRows[index].controller.text) return false;
    }
    return true;
  }

  bool _computeDirty() =>
      _groupId != _initialGroup ||
      _name.text.trim() != _initialName ||
      _protocol != (_source?.protocol ?? protocols.first) ||
      _baseUrl.text.trim() != (_source?.baseUrl ?? '') ||
      _nativeModel.text.trim() != (_source?.nativeModel ?? '') ||
      _headers.text != prettyJson(_source?.headers) ||
      _defaults.text != prettyJson(_source?.defaults) ||
      _overrides.text != prettyJson(_source?.overrides) ||
      !_sameStrip() ||
      _enabled != (_source?.enabled ?? true) ||
      _keyTouched ||
      _clearKey;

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

  String? _validateStrip(String? value) {
    final path = (value ?? '').trim();
    if (path.isEmpty) return null;
    if (path.split('.').any((segment) => segment.trim().isEmpty)) {
      return '点路径每段不能为空';
    }
    return null;
  }

  void _setBusy(bool value) {
    setState(() => _busy = value);
    widget.onBusyChanged?.call(value);
  }

  Future<void> _cancel() async {
    if (_busy) return;
    if (_dirty && !await confirmDiscard(context, action: '取消编辑')) return;
    if (mounted) widget.onDone(false);
  }

  Future<void> _submit() async {
    if (_busy || !(_formKey.currentState?.validate() ?? false)) return;
    if (!_headersValid || !_defaultsValid || !_overridesValid) return;
    final (headerJson, headersError) = parseJsonObject(_headers.text);
    final (defaults, defaultsError) = parseJsonObject(_defaults.text);
    final (overrides, overridesError) = parseJsonObject(_overrides.text);
    if (headersError != null ||
        defaultsError != null ||
        overridesError != null) {
      return;
    }

    final headers = <String, String>{};
    for (final entry in headerJson!.entries) {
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
    _headersSemanticError = null;

    final current = widget.membersByGroup[_groupId];
    if (current == null ||
        !widget.groups.any((group) => group.id == _groupId)) {
      showError(context, '所选模型组已不可用，请取消后刷新列表');
      return;
    }
    final drafts = [
      for (final member in current) MemberDraft.fromMember(member),
    ];
    final keepSecret = !_keyTouched && !_clearKey;
    final changed = MemberDraft(
      id: widget.editing?.id ?? '',
      groupId: _groupId,
      name: _name.text.trim(),
      protocol: _protocol,
      baseUrl: _baseUrl.text.trim(),
      nativeModel: _nativeModel.text.trim(),
      headers: headers,
      defaults: defaults!,
      overrides: overrides!,
      strip: [
        for (final row in _stripRows)
          if (row.controller.text.trim().isNotEmpty) row.controller.text.trim(),
      ],
      enabled: _enabled,
      apiKey: keepSecret ? null : (_clearKey ? '' : _apiKey.text),
      apiKeyTouched: !keepSecret,
      localKey: widget.editing?.id,
    );
    if (_isEdit) {
      final index = drafts.indexWhere(
        (draft) => draft.id == widget.editing!.id,
      );
      if (index < 0) {
        showError(context, '原 Member 已不存在，请取消后刷新列表');
        return;
      }
      drafts[index] = changed;
    } else {
      drafts.add(changed);
    }

    _setBusy(true);
    try {
      await widget.client.replaceMembers(_groupId, drafts);
      if (!mounted) return;
      widget.onDone(true);
    } catch (error) {
      // 表单与所有控制器保持原样，运维者可直接修正或重试。
      if (mounted) showError(context, error);
    } finally {
      if (mounted) _setBusy(false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final title = _isEdit
        ? '编辑 ${widget.editing!.name}'
        : widget.copyFrom != null
        ? '拷贝 ${widget.copyFrom!.name}'
        : '新建上游';
    return FormPage(
      breadcrumbs: [
        CrumbLevel('上游管理', onTap: _cancel),
        CrumbLevel(title),
      ],
      onCancel: _cancel,
      onSubmit: _submit,
      submitEnabled: _headersValid && _defaultsValid && _overridesValid,
      submitLabel: _isEdit ? '保存' : '创建',
      busy: _busy,
      child: Form(
        key: _formKey,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            FormSection(
              title: '基本信息',
              desc: '编辑时不可移动 Group；拷贝创建可重新选择 Group，但不会继承旧密钥',
              child: Column(
                children: [
                  FormRow2(
                    StyledDropdownFormField(
                      key: const Key('upstream-group-field'),
                      value: _groupId,
                      options: [for (final group in widget.groups) group.id],
                      labelOf: (id) =>
                          widget.groups
                              .where((group) => group.id == id)
                              .map((group) => group.name)
                              .firstOrNull ??
                          id,
                      enabled: !_isEdit,
                      decoration: const InputDecoration(
                        labelText: 'Group',
                        border: OutlineInputBorder(),
                      ),
                      onChanged: (value) {
                        if (value == null) return;
                        _groupId = value;
                        _changed();
                      },
                      validator: (value) =>
                          value == null || value.isEmpty ? '请选择 Group' : null,
                    ),
                    StyledDropdownFormField(
                      key: const Key('upstream-protocol-field'),
                      value: _protocol,
                      options: protocols,
                      labelOf: protocolLabel,
                      decoration: const InputDecoration(
                        labelText: '上游协议',
                        border: OutlineInputBorder(),
                      ),
                      onChanged: (value) {
                        _protocol = value ?? _protocol;
                        _changed();
                      },
                    ),
                  ),
                  const SizedBox(height: 14),
                  TextFormField(
                    key: const Key('upstream-name-field'),
                    controller: _name,
                    autofocus: true,
                    decoration: const InputDecoration(
                      labelText: '名称',
                      hintText: '例如 主账号 / 备用端点',
                      border: OutlineInputBorder(),
                    ),
                    validator: _required,
                  ),
                  const SizedBox(height: 14),
                  TextFormField(
                    key: const Key('upstream-base-url-field'),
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
                    key: const Key('upstream-native-model-field'),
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
                    key: const Key('upstream-api-key-field'),
                    controller: _apiKey,
                    enabled: !_clearKey,
                    obscureText: !_revealKey,
                    onChanged: (_) {
                      _keyTouched = true;
                      _changed();
                    },
                    decoration: InputDecoration(
                      labelText: 'API Key（可空）',
                      helperText: _isEdit
                          ? '留空且不改动时保留原密钥；输入即替换；清除请用下方开关'
                          : '无认证上游可留空；拷贝创建不会带入来源密钥',
                      border: const OutlineInputBorder(),
                      suffixIcon: IconButton(
                        tooltip: _revealKey ? '隐藏 API Key' : '显示 API Key',
                        icon: Icon(
                          _revealKey ? Icons.visibility_off : Icons.visibility,
                        ),
                        onPressed: () =>
                            setState(() => _revealKey = !_revealKey),
                      ),
                    ),
                  ),
                  if (_isEdit)
                    Material(
                      color: Colors.transparent,
                      child: SwitchListTile(
                        key: const Key('upstream-clear-key'),
                        value: _clearKey,
                        onChanged: (value) {
                          _clearKey = value;
                          _keyTouched = true;
                          if (value) _apiKey.clear();
                          _changed();
                          setState(() {});
                        },
                        title: const Text('清除已配置 API Key'),
                        subtitle: const Text('保存后改为无认证上游；关闭开关不会恢复原密钥'),
                        contentPadding: EdgeInsets.zero,
                      ),
                    ),
                  const SizedBox(height: 8),
                  Material(
                    color: Colors.transparent,
                    child: SwitchListTile(
                      key: const Key('upstream-enabled-field'),
                      value: _enabled,
                      onChanged: (value) {
                        _enabled = value;
                        _changed();
                        setState(() {});
                      },
                      title: const Text('启用 Member'),
                      subtitle: const Text('禁用成员不会进入路由候选'),
                      contentPadding: EdgeInsets.zero,
                    ),
                  ),
                ],
              ),
            ),
            const SizedBox(height: 26),
            FormSection(
              title: '自定义 headers',
              desc: '值必须是字符串，不能覆盖 Relay 生成的认证头',
              child: JsonField(
                key: const Key('upstream-headers-field'),
                label: 'headers JSON（可空）',
                helper: '例如 {"X-Region":"cn"}',
                controller: _headers,
                onValidityChanged: (valid) {
                  _headersValid = valid;
                  if (valid) _headersSemanticError = null;
                  if (mounted) setState(() {});
                },
              ),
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
            const SizedBox(height: 26),
            FormSection(
              title: '附加参数',
              desc: '默认参数仅在根键缺失时填入；覆盖参数随后强制压盖同名根键',
              child: Column(
                children: [
                  JsonField(
                    key: const Key('upstream-defaults-field'),
                    label: '默认参数 defaults JSON（可空）',
                    helper: '根键缺失才填，例如 {"temperature":0.2}',
                    controller: _defaults,
                    onValidityChanged: (valid) {
                      _defaultsValid = valid;
                      if (mounted) setState(() {});
                    },
                  ),
                  const SizedBox(height: 18),
                  JsonField(
                    key: const Key('upstream-overrides-field'),
                    label: '覆盖参数 overrides JSON（可空）',
                    helper: '强制压盖，例如 {"stream":true}',
                    controller: _overrides,
                    onValidityChanged: (valid) {
                      _overridesValid = valid;
                      if (mounted) setState(() {});
                    },
                  ),
                ],
              ),
            ),
            const SizedBox(height: 26),
            FormSection(
              title: 'strip 点路径',
              desc: '请求体定稿后按点路径整键删除，最后施加；空行忽略',
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  for (var index = 0; index < _stripRows.length; index++)
                    Padding(
                      padding: const EdgeInsets.only(bottom: 10),
                      child: Row(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Expanded(
                            child: TextFormField(
                              key: _stripRows[index].key,
                              controller: _stripRows[index].controller,
                              decoration: const InputDecoration(
                                hintText: '点路径，如 metadata.user_id',
                                border: OutlineInputBorder(),
                              ),
                              validator: _validateStrip,
                            ),
                          ),
                          IconButton(
                            key: ValueKey('upstream-strip-del-$index'),
                            tooltip: '删除路径',
                            icon: const Icon(Icons.remove_circle_outline),
                            onPressed: () {
                              final row = _stripRows.removeAt(index);
                              row.dispose(_changed);
                              _changed();
                              setState(() {});
                            },
                          ),
                        ],
                      ),
                    ),
                  Align(
                    alignment: Alignment.centerLeft,
                    child: TextButton.icon(
                      key: const Key('upstream-strip-add'),
                      onPressed: () {
                        final row = _StripRow();
                        row.controller.addListener(_changed);
                        _stripRows.add(row);
                        _changed();
                        setState(() {});
                      },
                      icon: const Icon(Icons.add, size: 16),
                      label: const Text('添加路径'),
                    ),
                  ),
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }
}

class _StripRow {
  _StripRow([String path = ''])
    : controller = TextEditingController(text: path);

  final TextEditingController controller;
  final key = UniqueKey();

  void dispose(VoidCallback listener) {
    controller
      ..removeListener(listener)
      ..dispose();
  }
}
