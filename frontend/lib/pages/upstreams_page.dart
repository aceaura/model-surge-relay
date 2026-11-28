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
import '../ui/page_header.dart';
import '../ui/styled_dropdown.dart';
import '../ui/summary_band.dart';

/// 独立上游管理页。组绑定由组管理页维护，本页所有变更都直接作用于
/// 单个 Upstream，不加载组，也不经过整组保存。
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
  List<Upstream>? _upstreams;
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
  Upstream? _editing;
  Upstream? _copyFrom;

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
      final upstreams = await widget.client.listUpstreams();
      if (!mounted || _formDirty || _formBusy) return;
      setState(() => _upstreams = upstreams);
    } catch (error) {
      if (mounted) setState(() => _error = error);
    } finally {
      if (mounted) setState(() => _refreshing = false);
      _loading = false;
    }
  }

  List<Upstream> get _visible {
    final keywords = _query
        .toLowerCase()
        .split(RegExp(r'\s+'))
        .where((keyword) => keyword.isNotEmpty)
        .toList();
    return (_upstreams ?? const <Upstream>[]).where((upstream) {
      final fields = [
        upstream.name.toLowerCase(),
        upstream.nativeModel.toLowerCase(),
        upstream.baseUrl.toLowerCase(),
        upstream.protocol.toLowerCase(),
        protocolLabel(upstream.protocol).toLowerCase(),
      ];
      final searchHit = keywords.every(
        (keyword) => fields.any((field) => field.contains(keyword)),
      );
      final protocolHit =
          _protocolFilter == 'all' || upstream.protocol == _protocolFilter;
      final enabledHit = switch (_enabledFilter) {
        'enabled' => upstream.enabled,
        'disabled' => !upstream.enabled,
        _ => true,
      };
      return searchHit && protocolHit && enabledHit;
    }).toList();
  }

  void _openCreate() {
    if (_refreshing || _upstreams == null) return;
    setState(() {
      _editing = null;
      _copyFrom = null;
      _formDirty = false;
      _showForm = true;
    });
  }

  void _openEdit(Upstream upstream) {
    if (_refreshing) return;
    setState(() {
      _editing = upstream;
      _copyFrom = null;
      _formDirty = false;
      _showForm = true;
    });
  }

  void _openCopy(Upstream upstream) {
    if (_refreshing) return;
    setState(() {
      _editing = null;
      _copyFrom = upstream;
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

  Future<void> _toggle(Upstream upstream) async {
    if (_mutating.contains(upstream.id)) return;
    setState(() => _mutating.add(upstream.id));
    try {
      final saved = await widget.client.updateUpstream(
        UpstreamDraft.fromUpstream(
          upstream,
        ).copyWith(enabled: !upstream.enabled),
      );
      if (!mounted) return;
      setState(() {
        _upstreams = [
          for (final item in _upstreams ?? const <Upstream>[])
            if (item.id == upstream.id) saved else item,
        ];
      });
      showInfo(context, '${upstream.name} 已${upstream.enabled ? '停用' : '启用'}');
    } catch (error) {
      if (mounted) showError(context, error);
    } finally {
      if (mounted) setState(() => _mutating.remove(upstream.id));
    }
  }

  Future<void> _delete(Upstream upstream) async {
    if (_mutating.contains(upstream.id)) return;
    final confirmed = await confirm(
      context,
      title: '删除上游 ${upstream.name}？',
      message: '将删除此上游，并移除其所有 N:N 组绑定和运行态。该操作不可撤销。',
      confirmLabel: '确认删除',
    );
    if (!confirmed || !mounted) return;
    setState(() => _mutating.add(upstream.id));
    try {
      await widget.client.deleteUpstream(upstream.id);
      if (!mounted) return;
      setState(() {
        _upstreams = [
          for (final item in _upstreams ?? const <Upstream>[])
            if (item.id != upstream.id) item,
        ];
      });
      showInfo(context, '${upstream.name} 已删除');
    } catch (error) {
      if (mounted) showError(context, error);
    } finally {
      if (mounted) setState(() => _mutating.remove(upstream.id));
    }
  }

  @override
  Widget build(BuildContext context) {
    if (_showForm) {
      return UpstreamForm(
        key: ValueKey(
          _editing != null
              ? 'edit-${_editing!.id}'
              : _copyFrom != null
              ? 'copy-${_copyFrom!.id}'
              : 'create',
        ),
        client: widget.client,
        editing: _editing,
        copyFrom: _copyFrom,
        onDone: _formDone,
        onDirtyChanged: (dirty) => _formDirty = dirty,
        onBusyChanged: (busy) => _formBusy = busy,
      );
    }

    final upstreams = _upstreams;
    if (upstreams == null && _error == null) {
      // 常驻后台页尚未首次激活时不渲染永久 spinner，避免宿主 pumpAndSettle 卡住。
      if (!widget.active) return const SizedBox.shrink();
      return const Center(child: CircularProgressIndicator());
    }
    if (upstreams == null) {
      return ErrorPanel(
        error: _error!,
        onRetry: _load,
        onOpenSettings: widget.onOpenSettings,
      );
    }

    final visible = _visible;
    final enabled = upstreams.where((upstream) => upstream.enabled).length;
    return Column(
      children: [
        PageHeader(
          title: '上游管理',
          subtitle: '独立管理上游端点；组通过 N:N 绑定复用',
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
              onPressed: _refreshing ? null : _openCreate,
              icon: const Icon(Icons.add, size: 17),
              label: const Text('新建上游'),
            ),
          ],
        ),
        SummaryBand(
          summary: '共 ${upstreams.length} 个上游',
          stats: [
            BandStat('启用', enabled, tone: BandTone.success),
            BandStat('禁用', upstreams.length - enabled),
            for (final protocol in protocols)
              BandStat(
                protocolLabel(protocol),
                upstreams
                    .where((upstream) => upstream.protocol == protocol)
                    .length,
                tone: BandTone.primary,
              ),
          ],
          description: '默认参数补缺根键，覆盖参数强制压盖，strip 最后删除',
          searchHint: '搜索名称、真实模型或地址，空格分隔多关键字',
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
                '显示 ${visible.length} / ${upstreams.length}',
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
          child: upstreams.isEmpty
              ? _empty('还没有上游，点击右上角新建完整端点。')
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

  Widget _card(Upstream upstream) {
    final t = context.tokens;
    final busy = _mutating.contains(upstream.id);
    final params = [
      if (upstream.defaults.isNotEmpty) '默认 ${upstream.defaults.length} 项',
      if (upstream.overrides.isNotEmpty) '覆盖 ${upstream.overrides.length} 项',
      if (upstream.strip.isNotEmpty) 'strip ${upstream.strip.length} 条',
    ];
    return HoverCard(
      key: ValueKey('upstream-${upstream.id}'),
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 14),
        child: Row(
          children: [
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    upstream.name,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                      fontSize: 15,
                      fontWeight: FontWeight.w600,
                      color: t.ink,
                    ),
                  ),
                  const SizedBox(height: 5),
                  Text(
                    '${protocolLabel(upstream.protocol)} · 真实模型 ${upstream.nativeModel}',
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 12, color: t.dim),
                  ),
                  const SizedBox(height: 3),
                  Text(
                    upstream.baseUrl,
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
                key: Key('upstream-toggle-${upstream.id}'),
                value: upstream.enabled,
                onChanged: (_) => _toggle(upstream),
              ),
            _action(
              Icons.edit_outlined,
              '编辑上游',
              busy ? null : () => _openEdit(upstream),
              t,
            ),
            _action(
              Icons.copy_outlined,
              '拷贝创建',
              busy ? null : () => _openCopy(upstream),
              t,
            ),
            if (widget.onOpenRuntime != null)
              _action(
                Icons.monitor_heart_outlined,
                '查看运行态',
                busy
                    ? null
                    : () => widget.onOpenRuntime!(
                        RuntimeSeed(upstreamId: upstream.id),
                      ),
                t,
              ),
            _action(
              Icons.delete_outline,
              '删除上游',
              busy ? null : () => _delete(upstream),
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

/// 上游页的内联创建/编辑表单。拷贝创建只继承非密钥配置；已有上游的
/// API Key 默认保留，输入新值表示替换，显式开关表示清除。
class UpstreamForm extends StatefulWidget {
  const UpstreamForm({
    super.key,
    required this.client,
    required this.onDone,
    this.editing,
    this.copyFrom,
    this.onDirtyChanged,
    this.onBusyChanged,
  });

  final ApiClient client;
  final ValueChanged<bool> onDone;
  final Upstream? editing;
  final Upstream? copyFrom;
  final ValueChanged<bool>? onDirtyChanged;
  final ValueChanged<bool>? onBusyChanged;

  @override
  State<UpstreamForm> createState() => _UpstreamFormState();
}

class _UpstreamFormState extends State<UpstreamForm> {
  final _formKey = GlobalKey<FormState>();

  Upstream? get _source => widget.editing ?? widget.copyFrom;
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

    final keepSecret = !_keyTouched && !_clearKey;
    final draft = UpstreamDraft(
      id: widget.editing?.id ?? '',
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
    );

    _setBusy(true);
    try {
      if (_isEdit) {
        await widget.client.updateUpstream(draft);
      } else {
        await widget.client.createUpstream(draft);
      }
      if (!mounted) return;
      widget.onDone(true);
    } catch (error) {
      // 表单与所有控制器保持原样，运维者可直接修正或重试。
      if (mounted) showError(context, error);
    } finally {
      if (mounted) _setBusy(false);
    }
  }

  String get _basicSubtitle {
    final parts = [
      _protocol,
      _nativeModel.text.trim(),
    ].where((part) => part.isNotEmpty).toList();
    return parts.isEmpty ? '协议与上游模型' : parts.join(' · ');
  }

  bool get _hasHeaders => _source?.headers.isNotEmpty ?? false;
  bool get _hasParams =>
      (_source?.defaults.isNotEmpty ?? false) ||
      (_source?.overrides.isNotEmpty ?? false);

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
      avatar: const ModelConfigAvatar(),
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
            _basicSection(),
            const SizedBox(height: 26),
            _headersSection(),
            const SizedBox(height: 26),
            _paramsSection(),
            const SizedBox(height: 26),
            _stripSection(),
          ],
        ),
      ),
    );
  }

  Widget _basicSection() => CollapsibleSection(
    key: const Key('upstream-basic-section'),
    icon: Icons.smart_toy_outlined,
    title: '基本信息',
    subtitle: _basicSubtitle,
    initiallyExpanded: true,
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        LabeledField(
          label: '协议',
          child: StyledDropdownFormField(
            key: const Key('upstream-protocol-field'),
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
        const SizedBox(height: 20),
        LabeledField(
          label: '上游名称',
          hint: '用于在 Relay 中识别此上游端点',
          child: TextFormField(
            key: const Key('upstream-name-field'),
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
        const SizedBox(height: 20),
        LabeledField(
          label: 'Base URL',
          child: TextFormField(
            key: const Key('upstream-base-url-field'),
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
            key: const Key('upstream-native-model-field'),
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
          hint: _isEdit
              ? '留空且不改动时保留原密钥；输入即替换；清除请用下方开关'
              : '无认证上游可留空；拷贝创建不会带入来源密钥',
          child: TextFormField(
            key: const Key('upstream-api-key-field'),
            controller: _apiKey,
            enabled: !_clearKey,
            obscureText: !_revealKey,
            onChanged: (_) {
              _keyTouched = true;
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
        if (_isEdit)
          SwitchListTile(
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
        const SizedBox(height: 8),
        SwitchListTile(
          key: const Key('upstream-enabled-field'),
          value: _enabled,
          onChanged: (value) {
            _enabled = value;
            _changed();
            setState(() {});
          },
          title: const Text('启用上游'),
          subtitle: const Text('禁用上游不会进入任何路由候选'),
          contentPadding: EdgeInsets.zero,
        ),
      ],
    ),
  );

  Widget _headersSection() => CollapsibleSection(
    key: const Key('upstream-headers-section'),
    icon: Icons.http_outlined,
    title: '自定义 headers',
    subtitle: _hasHeaders
        ? '${_source!.headers.length} 个请求头 · 字符串值'
        : '字符串值 · 不覆盖 Relay 认证头',
    initiallyExpanded: _hasHeaders,
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        JsonField(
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

  Widget _paramsSection() => CollapsibleSection(
    key: const Key('upstream-params-section'),
    icon: Icons.data_object_outlined,
    title: '附加参数',
    subtitle: '默认参数补缺根键 · 覆盖参数随后强制压盖',
    initiallyExpanded: _hasParams,
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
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
        const SizedBox(height: 22),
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
  );

  Widget _stripSection() => CollapsibleSection(
    key: const Key('upstream-strip-section'),
    icon: Icons.cleaning_services_outlined,
    title: '清除配置',
    subtitle: _stripRows.isEmpty
        ? '按点路径清除上行 JSON 字段 · 最后施加'
        : '${_stripRows.length} 条路径 · 最后施加',
    initiallyExpanded: _source?.strip.isNotEmpty ?? false,
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Text(
          '请求体定稿后按点路径整键删除，优先级高于默认与覆盖参数；空行忽略。',
          style: Theme.of(context).textTheme.bodySmall,
        ),
        if (_stripRows.isNotEmpty) const SizedBox(height: 14),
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
  );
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
