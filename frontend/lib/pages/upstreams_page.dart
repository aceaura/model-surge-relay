import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/collapsible_section.dart';
import '../ui/compat_status.dart';
import '../ui/draft_guard.dart';
import '../ui/feedback.dart';
import '../ui/form_page.dart';
import '../ui/hover_card.dart';
import '../ui/icon_tag.dart';
import '../ui/json_field.dart';
import '../ui/logo_picker.dart';
import '../ui/page_header.dart';
import '../ui/styled_dropdown.dart';
import '../ui/summary_band.dart';
import '../ui/top_toast.dart';
import '../ui/upstream_avatar.dart';

/// 独立上游模型中心。分组只保存 Upstream 引用，本页所有变更都直接作用于
/// 单个 Upstream；视觉与交互高保真对齐 ModelSurge Upstream 配置中心。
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
  final _rechecking = <String>{};
  final _testingConnectivity = <String>{};

  final _searchController = TextEditingController();
  String _query = '';
  bool _hideDisabled = false;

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
        upstream.enabled ? '启用' : '禁用',
      ];
      final searchHit = keywords.every(
        (keyword) => fields.any((field) => field.contains(keyword)),
      );
      return searchHit && (!_hideDisabled || upstream.enabled);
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
      final saved = await widget.client.setUpstreamEnabled(
        upstream.id,
        !upstream.enabled,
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
      message: '将删除此上游，并移除其所有分组绑定和运行态。该操作不可撤销。',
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
          title: '上游',
          count: upstreams.length,
          trailing: [
            FilledButton.icon(
              key: const Key('upstreams-create'),
              onPressed: _refreshing ? null : _openCreate,
              icon: const Icon(Icons.add, size: 16),
              label: const Text('新建上游'),
            ),
          ],
        ),
        SummaryBand(
          summary: '已配置 ${upstreams.length} 个上游',
          stats: [
            BandStat('启用', enabled),
            BandStat('禁用', upstreams.length - enabled),
            for (var index = 0; index < protocols.length; index++)
              BandStat(
                protocolLabel(protocols[index]),
                upstreams
                    .where((upstream) => upstream.protocol == protocols[index])
                    .length,
                colorKey: protocols[index],
              ),
          ],
          searchHint: '搜索名称、真实模型或地址，空格分隔多关键字取交集',
          controller: _searchController,
          clickableStats: true,
          onSearch: (value) => setState(() => _query = value),
          trailing: IconButton(
            key: const Key('upstreams-toggle-disabled'),
            tooltip: _hideDisabled ? '显示已停用上游' : '隐藏已停用上游',
            icon: Icon(
              _hideDisabled
                  ? Icons.visibility_outlined
                  : Icons.visibility_off_outlined,
              size: 18,
              color: context.tokens.faint,
            ),
            splashRadius: 18,
            visualDensity: VisualDensity.compact,
            onPressed: () => setState(() => _hideDisabled = !_hideDisabled),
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

  Widget _empty(String message) => Center(
    child: Padding(
      padding: const EdgeInsets.all(24),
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
            UpstreamAvatar(logo: upstream.logo),
            const SizedBox(width: 13),
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Row(
                    children: [
                      Flexible(
                        child: Text(
                          upstream.name,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(
                            fontSize: 15,
                            fontWeight: FontWeight.w600,
                            color: t.ink,
                          ),
                        ),
                      ),
                      const SizedBox(width: 8),
                      IconTag(label: protocolLabel(upstream.protocol)),
                    ],
                  ),
                  const SizedBox(height: 4),
                  Row(
                    children: [
                      compatStatusPill(
                        context,
                        upstream.compatibilityReport?.overallStatus,
                        key: Key('upstream-compat-badge-${upstream.id}'),
                      ),
                      if (upstream.compatibilityReport?.checkedAt != null) ...[
                        const SizedBox(width: 6),
                        Text(
                          formatCompatTime(
                            upstream.compatibilityReport!.checkedAt,
                          ),
                          key: Key('upstream-compat-time-${upstream.id}'),
                          style: TextStyle(fontSize: 11, color: t.faint),
                        ),
                      ],
                      const SizedBox(width: 8),
                      Expanded(
                        child: Text(
                          [
                            upstream.nativeModel,
                            upstream.baseUrl,
                            ...params,
                          ].join(' · '),
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(fontSize: 12, color: t.faint),
                        ),
                      ),
                    ],
                  ),
                ],
              ),
            ),
            const SizedBox(width: 8),
            if (_rechecking.contains(upstream.id))
              const Padding(
                padding: EdgeInsets.symmetric(horizontal: 8),
                child: SizedBox(
                  width: 16,
                  height: 16,
                  child: CircularProgressIndicator(strokeWidth: 2),
                ),
              )
            else
              TextButton(
                key: Key('upstream-recheck-${upstream.id}'),
                style: TextButton.styleFrom(
                  visualDensity: VisualDensity.compact,
                  padding: const EdgeInsets.symmetric(horizontal: 8),
                ),
                onPressed: () => _recheck(upstream),
                child: const Text('重新检查', style: TextStyle(fontSize: 12)),
              ),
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
            if (_testingConnectivity.contains(upstream.id))
              IconButton(
                key: Key('upstream-connectivity-${upstream.id}'),
                tooltip: '检测连通性',
                visualDensity: VisualDensity.compact,
                onPressed: null,
                icon: const SizedBox(
                  width: 18,
                  height: 18,
                  child: CircularProgressIndicator(strokeWidth: 2),
                ),
              )
            else
              _action(
                Icons.network_check,
                '检测连通性',
                busy ? null : () => _testConnectivity(upstream),
                t,
                key: Key('upstream-connectivity-${upstream.id}'),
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
            ),
          ],
        ),
      ),
    );
  }

  Future<void> _recheck(Upstream upstream) async {
    if (_rechecking.contains(upstream.id)) return;
    setState(() => _rechecking.add(upstream.id));
    try {
      await widget.client.checkUpstreamCompatibility(upstream.id);
      final fresh = await widget.client.listUpstreams();
      if (!mounted) return;
      setState(() {
        final current = _upstreams;
        if (current == null) return;
        final matches = fresh.where((item) => item.id == upstream.id);
        final target = matches.isEmpty ? null : matches.first;
        // Only the compatibility report was refreshed by this recheck; merge that
        // field into the live list so concurrent toggles/edits/deletions of any row
        // (or a newer edit on this row) are never overwritten by a stale snapshot.
        _upstreams = [
          for (final item in current)
            if (item.id == upstream.id && target?.compatibilityReport != null)
              item.copyWith(compatibilityReport: target!.compatibilityReport)
            else
              item,
        ];
      });
    } catch (error) {
      if (mounted) showError(context, error);
    } finally {
      if (mounted) setState(() => _rechecking.remove(upstream.id));
    }
  }

  Future<void> _testConnectivity(Upstream upstream) async {
    if (_testingConnectivity.contains(upstream.id)) return;
    setState(() => _testingConnectivity.add(upstream.id));
    try {
      final res = await widget.client.testUpstreamConnectivity(upstream.id);
      if (!mounted) return;
      if (res.ok) {
        TopToast.show(
          context,
          '上游 ${upstream.name} 连通 · HTTP ${res.statusCode} · ${res.latencyMs} ms',
        );
      } else {
        TopToast.show(
          context,
          '上游 ${upstream.name} 连通性检测失败：${res.error}',
          error: true,
        );
      }
    } catch (error) {
      if (mounted) showError(context, error);
    } finally {
      if (mounted) setState(() => _testingConnectivity.remove(upstream.id));
    }
  }

  Widget _action(
    IconData icon,
    String tooltip,
    VoidCallback? onPressed,
    AppTokens t, {
    Key? key,
  }) => IconButton(
    key: key,
    tooltip: tooltip,
    icon: Icon(icon, size: 18, color: t.faint),
    splashRadius: 18,
    visualDensity: VisualDensity.compact,
    onPressed: onPressed,
  );
}

/// Upstream 模型卡片同款浅蓝协议标签，避免使用较高的 Material Chip。
/// 上游页的内联创建/编辑表单。拷贝创建只继承非密钥配置；创建、编辑和
/// 拷贝都必须重新手动输入 API Key，已有密钥不会回显。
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
  late final TextEditingController _pricingCurrency = TextEditingController(
    text: _source?.routing.pricing.currency ?? '',
  );
  late final TextEditingController _pricingInput = TextEditingController(
    text: '${_source?.routing.pricing.inputMicrosPerMillion ?? 0}',
  );
  late final TextEditingController _pricingOutput = TextEditingController(
    text: '${_source?.routing.pricing.outputMicrosPerMillion ?? 0}',
  );
  late final TextEditingController _pricingCacheRead = TextEditingController(
    text: '${_source?.routing.pricing.cacheReadMicrosPerMillion ?? 0}',
  );
  late final TextEditingController _pricingRequest = TextEditingController(
    text: '${_source?.routing.pricing.requestMicros ?? 0}',
  );
  late final TextEditingController _quotaMinuteRequests = TextEditingController(
    text: '${_source?.routing.quota.requestsPerMinute ?? 0}',
  );
  late final TextEditingController _quotaMinuteTokens = TextEditingController(
    text: '${_source?.routing.quota.tokensPerMinute ?? 0}',
  );
  late final TextEditingController _quotaDayRequests = TextEditingController(
    text: '${_source?.routing.quota.requestsPerDay ?? 0}',
  );
  late final TextEditingController _quotaDayTokens = TextEditingController(
    text: '${_source?.routing.quota.tokensPerDay ?? 0}',
  );
  int _nextRoutingTagRowId = 0;
  late final List<_RoutingTagRow> _routingTagRows = [
    for (final entry
        in _source?.routing.tags.entries ?? const <MapEntry<String, dynamic>>[])
      _makeRoutingTagRow(entry.key, '${entry.value}'),
  ];
  late final TextEditingController _region = TextEditingController(
    text: _source?.routing.region ?? '',
  );
  late final TextEditingController _compliance = TextEditingController(
    text: _source?.routing.compliance.join(', ') ?? '',
  );
  late final TextEditingController _capabilities = TextEditingController(
    text: _source?.routing.capabilities.join(', ') ?? '',
  );
  final _apiKey = TextEditingController();

  late String _protocol = _source?.protocol ?? protocols.first;
  late Logo _logo = _source?.logo ?? const Logo();
  late final bool _enabled = _source?.enabled ?? true;

  // 推理档与 Upstream 模型表单一致：格式切换只矫正显示行，不卸载草稿。
  int _nextEffortRowId = 0;
  late final List<_EffortRow> _effortRows = _initialEffort();
  late final List<EffortEntry> _initialEfforts = [
    for (final row in _effortRows)
      EffortEntry(name: row.name, value: row.value),
  ];
  late String _effortFormat;
  late String _effortIn;
  late String _effortOff = _source?.effortOff ?? '';
  late bool _effortEnabled = _source?.effortEnabled ?? true;
  late final Map<String, int> _effortBudgets = Map<String, int>.from(
    _source?.effortBudgets ?? const {},
  );

  // 原生能力声明与推理参数转换分属两套状态，分别编辑、合并提交。
  late final TextEditingController _nativeLevels = TextEditingController(
    text: (_source?.capabilities.reasoning.levels ?? const <String>[]).join(
      ', ',
    ),
  );
  late String _capVision = _triValue(_source?.capabilities.vision);
  late String _capReasoningSupport = _triValue(
    _source?.capabilities.reasoning.support,
  );
  late bool _capLevelsKnown =
      _source?.capabilities.reasoning.levelsKnown ?? false;
  late String _capSupportsOff = _triValue(
    _source?.capabilities.reasoning.supportsOff,
  );
  late String _capSupportsBudget = _triValue(
    _source?.capabilities.reasoning.supportsBudget,
  );

  late final List<_StripRow> _stripRows = [
    for (final path in _source?.strip ?? const <String>[]) _StripRow(path),
  ];

  bool _revealKey = false;
  bool _headersValid = true;
  bool _defaultsValid = true;
  bool _overridesValid = true;
  bool _dirty = false;
  bool _busy = false;
  String? _headersSemanticError;
  bool _compatChecking = false;
  late UpstreamCompatibilityReport? _compatReport =
      widget.editing?.compatibilityReport;
  String? _compatError;
  String? _saveError;

  String get _initialName =>
      widget.editing?.name ??
      (widget.copyFrom == null ? '' : '${widget.copyFrom!.name}-copy');

  _RoutingTagRow _makeRoutingTagRow([String key = '', String value = '']) =>
      _RoutingTagRow(_nextRoutingTagRowId++, key, value);

  Map<String, String> get _routingTagValues => {
    for (final row in _routingTagRows)
      if (row.key.text.trim().isNotEmpty)
        row.key.text.trim(): row.value.text.trim(),
  };

  bool _sameRoutingTags() {
    final initial = <String, String>{
      for (final entry
          in _source?.routing.tags.entries ??
              const <MapEntry<String, dynamic>>[])
        entry.key: '${entry.value}',
    };
    if (_routingTagRows.any((row) => row.key.text.trim().isEmpty)) return false;
    if (_routingTagValues.length != _routingTagRows.length) return false;
    return mapEquals(initial, _routingTagValues);
  }

  List<String> get _complianceValues => [
    for (final value in _compliance.text.split(','))
      if (value.trim().isNotEmpty) value.trim(),
  ];

  List<String> get _capabilityValues => [
    for (final value in _capabilities.text.split(','))
      if (value.trim().isNotEmpty) value.trim(),
  ];

  static List<String> _normalizeLevels(Iterable<String> raw) {
    final seen = <String>{};
    return [
      for (final value in raw)
        if (value.trim().isNotEmpty && seen.add(value.trim())) value.trim(),
    ];
  }

  List<String> get _nativeLevelValues =>
      _normalizeLevels(_nativeLevels.text.split(','));

  UpstreamCapabilities get _currentCapabilities => UpstreamCapabilities(
    vision: _capVision,
    reasoning: ReasoningCapabilities(
      support: _capReasoningSupport,
      levelsKnown: _capLevelsKnown,
      levels: _capLevelsKnown ? _nativeLevelValues : null,
      supportsOff: _capSupportsOff,
      supportsBudget: _capSupportsBudget,
    ),
  );

  bool _sameNativeCapabilities() {
    final initial = _source?.capabilities ?? const UpstreamCapabilities();
    if (_capVision != _triValue(initial.vision) ||
        _capReasoningSupport != _triValue(initial.reasoning.support) ||
        _capLevelsKnown != initial.reasoning.levelsKnown ||
        _capSupportsOff != _triValue(initial.reasoning.supportsOff) ||
        _capSupportsBudget != _triValue(initial.reasoning.supportsBudget)) {
      return false;
    }
    if (!_capLevelsKnown) return true;
    return listEquals(
      _nativeLevelValues,
      _normalizeLevels(initial.reasoning.levels ?? const <String>[]),
    );
  }

  _EffortRow _makeEffortRow([String name = '', String value = '']) =>
      _EffortRow(_nextEffortRowId++, name, value);

  List<_EffortRow> _initialEffort() {
    final source = _source;
    if (source == null) return <_EffortRow>[];
    final budgetEntry = source.effortIn == 'anthropic_budget';
    final seen = <String>{};
    final rows = <_EffortRow>[];
    for (final entry in source.efforts) {
      var name = entry.name.trim();
      final value = entry.value.trim();
      if (value.isEmpty) continue;
      if (int.tryParse(name) != null && !budgetEntry) {
        name = value.toLowerCase() == 'none' ? 'none' : value;
      }
      if (name.isEmpty) name = value;
      if (!seen.add(name)) continue;
      rows.add(_makeEffortRow(name, value));
    }
    return rows;
  }

  @override
  void initState() {
    super.initState();
    _effortFormat = _upstreamInit(_source?.effortFormat ?? '');
    _effortIn = _entryInit(_source?.effortIn ?? '');
    for (final controller in [
      _name,
      _baseUrl,
      _nativeModel,
      _headers,
      _defaults,
      _overrides,
      _pricingCurrency,
      _pricingInput,
      _pricingOutput,
      _pricingCacheRead,
      _pricingRequest,
      _quotaMinuteRequests,
      _quotaMinuteTokens,
      _quotaDayRequests,
      _quotaDayTokens,
      _region,
      _compliance,
      _capabilities,
      _nativeLevels,
      _apiKey,
    ]) {
      controller.addListener(_changed);
    }
    for (final row in _routingTagRows) {
      row.addListener(_changed);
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
      _pricingCurrency,
      _pricingInput,
      _pricingOutput,
      _pricingCacheRead,
      _pricingRequest,
      _quotaMinuteRequests,
      _quotaMinuteTokens,
      _quotaDayRequests,
      _quotaDayTokens,
      _region,
      _compliance,
      _capabilities,
      _nativeLevels,
      _apiKey,
    ]) {
      controller
        ..removeListener(_changed)
        ..dispose();
    }
    for (final row in _routingTagRows) {
      row.dispose(_changed);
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

  bool _sameEfforts() {
    if (_initialEfforts.length != _effortRows.length) return false;
    for (var index = 0; index < _effortRows.length; index++) {
      if (_initialEfforts[index].name != _effortRows[index].name ||
          _initialEfforts[index].value != _effortRows[index].value) {
        return false;
      }
    }
    return true;
  }

  bool _computeDirty() =>
      _name.text.trim() != _initialName ||
      _protocol != (_source?.protocol ?? protocols.first) ||
      _logo != (_source?.logo ?? const Logo()) ||
      _baseUrl.text.trim() != (_source?.baseUrl ?? '') ||
      _nativeModel.text.trim() != (_source?.nativeModel ?? '') ||
      _headers.text != prettyJson(_source?.headers) ||
      _defaults.text != prettyJson(_source?.defaults) ||
      _overrides.text != prettyJson(_source?.overrides) ||
      _pricingCurrency.text.trim() !=
          (_source?.routing.pricing.currency ?? '') ||
      _pricingInput.text.trim() !=
          '${_source?.routing.pricing.inputMicrosPerMillion ?? 0}' ||
      _pricingOutput.text.trim() !=
          '${_source?.routing.pricing.outputMicrosPerMillion ?? 0}' ||
      _pricingCacheRead.text.trim() !=
          '${_source?.routing.pricing.cacheReadMicrosPerMillion ?? 0}' ||
      _pricingRequest.text.trim() !=
          '${_source?.routing.pricing.requestMicros ?? 0}' ||
      _quotaMinuteRequests.text.trim() !=
          '${_source?.routing.quota.requestsPerMinute ?? 0}' ||
      _quotaMinuteTokens.text.trim() !=
          '${_source?.routing.quota.tokensPerMinute ?? 0}' ||
      _quotaDayRequests.text.trim() !=
          '${_source?.routing.quota.requestsPerDay ?? 0}' ||
      _quotaDayTokens.text.trim() !=
          '${_source?.routing.quota.tokensPerDay ?? 0}' ||
      !_sameRoutingTags() ||
      _region.text.trim() != (_source?.routing.region ?? '') ||
      _compliance.text != (_source?.routing.compliance.join(', ') ?? '') ||
      _capabilities.text != (_source?.routing.capabilities.join(', ') ?? '') ||
      !_sameNativeCapabilities() ||
      !_sameEfforts() ||
      _effortFormat != _upstreamInit(_source?.effortFormat ?? '') ||
      _effortIn != _entryInit(_source?.effortIn ?? '') ||
      _effortOff != (_source?.effortOff ?? '') ||
      !mapEquals(_effortBudgets, _source?.effortBudgets ?? const {}) ||
      _effortEnabled != (_source?.effortEnabled ?? true) ||
      !_sameStrip() ||
      _apiKey.text.isNotEmpty;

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

  String? _validateNonNegativeInt(String? value) {
    final number = int.tryParse((value ?? '').trim());
    return number == null || number < 0 ? '必须是大于或等于 0 的整数' : null;
  }

  String? _validateTagKey(String? value) {
    final key = (value ?? '').trim();
    if (key.isEmpty) return '标签名不能为空';
    final duplicates = _routingTagRows.where(
      (row) => row.key.text.trim() == key,
    );
    return duplicates.length > 1 ? '标签名不能重复' : null;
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
    final draft = _buildDraft();
    if (draft == null) return;

    _setBusy(true);
    setState(() => _saveError = null);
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
      if (mounted) {
        setState(() => _saveError = describeError(error));
        showError(context, error);
      }
    } finally {
      if (mounted) _setBusy(false);
    }
  }

  UpstreamDraft? _buildDraft() {
    if (!_headersValid || !_defaultsValid || !_overridesValid) return null;
    final (headerJson, headersError) = parseJsonObject(_headers.text);
    final (defaults, defaultsError) = parseJsonObject(_defaults.text);
    final (overrides, overridesError) = parseJsonObject(_overrides.text);
    if (headersError != null ||
        defaultsError != null ||
        overridesError != null) {
      return null;
    }

    final headers = <String, String>{};
    for (final entry in headerJson!.entries) {
      if (entry.value is! String) {
        setState(() => _headersSemanticError = 'header「${entry.key}」的值必须是字符串');
        return null;
      }
      if (const {
        'authorization',
        'x-api-key',
      }.contains(entry.key.toLowerCase())) {
        setState(
          () => _headersSemanticError =
              '自定义 headers 不能覆盖 Authorization 或 x-api-key',
        );
        return null;
      }
      headers[entry.key] = entry.value as String;
    }
    _headersSemanticError = null;

    return UpstreamDraft(
      id: widget.editing?.id ?? '',
      name: _name.text.trim(),
      protocol: _protocol,
      baseUrl: _baseUrl.text.trim(),
      nativeModel: _nativeModel.text.trim(),
      apiKey: _apiKey.text.trim(),
      logo: _logo,
      routing: UpstreamRouting(
        pricing: RoutingPricing(
          currency: _pricingCurrency.text.trim(),
          inputMicrosPerMillion: int.parse(_pricingInput.text.trim()),
          outputMicrosPerMillion: int.parse(_pricingOutput.text.trim()),
          cacheReadMicrosPerMillion: int.parse(_pricingCacheRead.text.trim()),
          requestMicros: int.parse(_pricingRequest.text.trim()),
        ),
        quota: RoutingQuota(
          requestsPerMinute: int.parse(_quotaMinuteRequests.text.trim()),
          tokensPerMinute: int.parse(_quotaMinuteTokens.text.trim()),
          requestsPerDay: int.parse(_quotaDayRequests.text.trim()),
          tokensPerDay: int.parse(_quotaDayTokens.text.trim()),
        ),
        region: _region.text.trim(),
        compliance: _complianceValues,
        capabilities: _capabilityValues,
        tags: _routingTagValues,
      ),
      capabilities: _currentCapabilities,
      headers: headers,
      defaults: defaults!,
      overrides: overrides!,
      efforts: _efforts,
      effortFormat: _effortFormat,
      effortIn: _effortIn,
      effortOff: _effortOff,
      effortBudgets: _effortBudgets,
      effortEnabled: _effortEnabled,
      strip: [
        for (final row in _stripRows)
          if (row.controller.text.trim().isNotEmpty) row.controller.text.trim(),
      ],
      enabled: _enabled,
    );
  }

  Future<void> _checkCompatibility() async {
    if (_compatChecking || _busy) return;
    if (_apiKey.text.trim().isEmpty) {
      setState(() => _compatError = 'API Key 不能为空，填写后才能进行协议兼容性检查');
      return;
    }
    if (!(_formKey.currentState?.validate() ?? false)) return;
    final draft = _buildDraft();
    if (draft == null) return;

    setState(() {
      _compatChecking = true;
      _compatError = null;
    });
    try {
      final report = await widget.client.checkUpstreamDraftCompatibility(
        draft: draft,
      );
      if (!mounted) return;
      setState(() {
        _compatReport = report;
        _compatChecking = false;
      });
    } catch (error) {
      if (!mounted) return;
      setState(() {
        _compatError = describeError(error);
        _compatChecking = false;
      });
    }
  }

  ({UpstreamCapabilities capabilities, String reason})?
  _capabilitySuggestion() {
    final report = _compatReport;
    if (report == null) return null;
    if (report.itemNamed('protocol_endpoint')?.status != 'pass' ||
        report.itemNamed('response_schema')?.status != 'pass') {
      return null;
    }
    var next = _currentCapabilities;
    final reasons = <String>[];
    final vision = report.itemNamed('vision');
    if (vision != null &&
        (vision.status == 'pass' || vision.status == 'fail')) {
      final suggested = vision.status == 'pass' ? triSupported : triUnsupported;
      if (suggested != _capVision) {
        next = next.copyWith(vision: suggested);
        reasons.add(
          '识图声明 ${capabilityTriLabel(_capVision)}，实测${vision.status == 'pass' ? '支持' : '不支持'}',
        );
      }
    }
    final reasoning = report.itemNamed('reasoning');
    if (reasoning != null &&
        (reasoning.status == 'pass' || reasoning.status == 'fail')) {
      final suggested = reasoning.status == 'pass'
          ? triSupported
          : triUnsupported;
      if (suggested != _capReasoningSupport) {
        next = next.copyWith(
          reasoning: next.reasoning.copyWith(support: suggested),
        );
        reasons.add(
          '推理声明 ${capabilityTriLabel(_capReasoningSupport)}，实测${reasoning.status == 'pass' ? '支持' : '不支持'}',
        );
      }
    }
    if (reasons.isEmpty) return null;
    return (capabilities: next, reason: reasons.join('；'));
  }

  void _applyMeasuredCapabilities() {
    final suggestion = _capabilitySuggestion();
    if (suggestion == null) return;
    setState(() {
      _capVision = suggestion.capabilities.vision;
      _capReasoningSupport = suggestion.capabilities.reasoning.support;
    });
    _changed();
  }

  Widget _compatibilitySection() {
    final t = context.tokens;
    final suggestion = _capabilitySuggestion();
    return Container(
      key: const Key('upstream-compatibility-section'),
      padding: const EdgeInsets.all(16),
      decoration: BoxDecoration(
        color: t.bg,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(12),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Row(
            children: [
              Expanded(
                child: Text(
                  '协议兼容性检查',
                  style: TextStyle(
                    fontSize: 14,
                    fontWeight: FontWeight.w600,
                    color: t.ink,
                  ),
                ),
              ),
              OutlinedButton.icon(
                key: const Key('upstream-check-compat-button'),
                onPressed: (_compatChecking || _busy)
                    ? null
                    : _checkCompatibility,
                icon: _compatChecking
                    ? const SizedBox(
                        width: 14,
                        height: 14,
                        child: CircularProgressIndicator(strokeWidth: 2),
                      )
                    : const Icon(Icons.fact_check_outlined, size: 17),
                label: Text(_compatChecking ? '检查中…' : '检查兼容性'),
              ),
            ],
          ),
          const SizedBox(height: 8),
          Text(
            '按当前表单草稿向目标端点发送原生非流式探测请求；草稿检查不会保存上游配置。',
            style: TextStyle(fontSize: 12, color: t.faint),
          ),
          if (_compatError != null)
            Padding(
              padding: const EdgeInsets.only(top: 10),
              child: Text(
                _compatError!,
                key: const Key('upstream-compat-error'),
                style: TextStyle(fontSize: 12.5, color: t.danger),
              ),
            ),
          if (_compatReport != null) ...[
            const SizedBox(height: 12),
            UpstreamCompatReportPanel(
              report: _compatReport!,
              onApplyCapabilities: suggestion == null
                  ? null
                  : _applyMeasuredCapabilities,
              capabilityDiffText: suggestion?.reason,
            ),
          ],
        ],
      ),
    );
  }

  String get _basicSubtitle {
    final parts = [
      protocolLabel(_protocol),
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
        CrumbLevel('上游', onTap: _cancel),
        CrumbLevel(title),
      ],
      avatar: UpstreamAvatar(
        key: const Key('upstream-form-avatar'),
        logo: _logo,
        size: 56,
      ),
      onCancel: _cancel,
      onSubmit: _submit,
      submitEnabled: _headersValid && _defaultsValid && _overridesValid,
      submitLabel: _isEdit ? '保存' : '创建',
      busy: _busy,
      child: FocusScope(
        canRequestFocus: !_busy,
        child: AbsorbPointer(
          absorbing: _busy,
          child: Form(
            key: _formKey,
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                if (_saveError != null) ...[
                  Container(
                    key: const Key('upstream-save-error-banner'),
                    padding: const EdgeInsets.all(12),
                    decoration: BoxDecoration(
                      color: context.tokens.dangerSoft,
                      border: Border.all(color: context.tokens.danger),
                      borderRadius: BorderRadius.circular(10),
                    ),
                    child: Text(
                      _saveError!,
                      style: TextStyle(
                        fontSize: 12.5,
                        color: context.tokens.dangerInk,
                      ),
                    ),
                  ),
                  const SizedBox(height: 18),
                ],
                _basicSection(),
                const SizedBox(height: 26),
                _compatibilitySection(),
                const SizedBox(height: 26),
                _nativeCapabilitiesSection(),
                const SizedBox(height: 26),
                _effortSection(),
                const SizedBox(height: 26),
                _headersSection(),
                const SizedBox(height: 26),
                _paramsSection(),
                const SizedBox(height: 26),
                _routingSection(),
                const SizedBox(height: 26),
                _stripSection(),
              ],
            ),
          ),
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
        LogoPicker(
          key: const Key('upstream-logo-picker'),
          value: _logo,
          onChanged: (logo) {
            setState(() => _logo = logo);
            _changed();
          },
        ),
        const SizedBox(height: 20),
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
          label: 'API Key',
          hint: '已有密钥不会回显；创建、编辑或拷贝时都必须重新输入',
          child: TextFormField(
            key: const Key('upstream-api-key-field'),
            controller: _apiKey,
            obscureText: !_revealKey,
            validator: _required,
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
      ],
    ),
  );

  // ── 推理档（行式映射对：下游档 → 上行值）──

  /// 无档位类上游恒提交空映射；已填行仍留在表单态，切回载档格式即恢复。
  List<EffortEntry> get _efforts {
    if (_offCategory) return const [];
    return [
      for (final row in _effortRows)
        if (row.name.trim().isNotEmpty && row.value.trim().isNotEmpty)
          EffortEntry(name: row.name.trim(), value: row.value.trim()),
    ];
  }

  String get _effortSubtitle {
    if (_offCategory) {
      return '参数转换 · 无档位（思考恒关） · 下游 $_effortIn → 上游 $_effortFormat';
    }
    final count = _efforts.length;
    final base = count == 0 ? '未配置映射（非能力声明）' : '$count 行映射';
    return '$base · 下游 $_effortIn → 上游 $_effortFormat';
  }

  String get _nativeLevelsHint {
    if (!_capLevelsKnown) {
      return '关闭时提交 levels=null；已输入内容保留在表单中，重新开启即可恢复';
    }
    final nonEmpty = _nativeLevels.text
        .split(',')
        .where((item) => item.trim().isNotEmpty)
        .length;
    if (nonEmpty != _nativeLevelValues.length) {
      return '空项与重复档位会在写入时忽略，本次提交 ${_nativeLevelValues.length} 个档位';
    }
    return '逗号分隔，自动去除首尾空白与重复；留空表示已知没有命名档（levels=[]）';
  }

  Widget _triField({
    required Key key,
    required String label,
    required String value,
    required ValueChanged<String> onSelected,
  }) => LabeledField(
    label: label,
    child: StyledDropdownFormField(
      key: key,
      value: _triValue(value),
      options: triStates,
      labelOf: capabilityTriLabel,
      decoration: const InputDecoration(border: OutlineInputBorder()),
      onChanged: (selected) {
        onSelected(_triValue(selected));
        _changed();
      },
    ),
  );

  Widget _nativeCapabilitiesSection() => CollapsibleSection(
    key: const Key('upstream-native-capabilities-section'),
    icon: Icons.verified_outlined,
    title: '原生能力声明',
    subtitle:
        '识图${capabilityTriLabel(_capVision)} · 推理${capabilityTriLabel(_capReasoningSupport)}',
    initiallyExpanded: true,
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Text(
          '声明模型原生具备的识图与推理能力，用于带显式图片或档位请求的成员过滤；与下方推理参数转换独立配置。',
          style: TextStyle(fontSize: 12, color: context.tokens.faint),
        ),
        const SizedBox(height: 18),
        FormRow2(
          _triField(
            key: const Key('upstream-cap-vision'),
            label: '识图能力',
            value: _capVision,
            onSelected: (value) => setState(() => _capVision = value),
          ),
          _triField(
            key: const Key('upstream-cap-reasoning-support'),
            label: '推理能力',
            value: _capReasoningSupport,
            onSelected: (value) => setState(() => _capReasoningSupport = value),
          ),
        ),
        const SizedBox(height: 18),
        LabeledField(
          key: const Key('upstream-cap-levels-known-field'),
          label: '档位列表已明确',
          hint: '明确档位闭集后，下方列表才参与原生档位能力判断',
          child: SizedBox(
            height: 40,
            child: Row(
              children: [
                Transform.translate(
                  offset: const Offset(-4, 0),
                  child: Switch(
                    key: const Key('upstream-cap-levels-known'),
                    value: _capLevelsKnown,
                    materialTapTargetSize: MaterialTapTargetSize.shrinkWrap,
                    onChanged: (value) {
                      setState(() => _capLevelsKnown = value);
                      _changed();
                    },
                  ),
                ),
                const SizedBox(width: 8),
                Text(
                  _capLevelsKnown ? '档位已明确' : '档位未明确',
                  style: const TextStyle(fontSize: 12.5),
                ),
              ],
            ),
          ),
        ),
        const SizedBox(height: 18),
        LabeledField(
          label: '档位列表',
          hint: _nativeLevelsHint,
          child: TextFormField(
            key: const Key('upstream-cap-levels'),
            controller: _nativeLevels,
            enabled: _capLevelsKnown,
            onChanged: (_) => setState(() {}),
            decoration: InputDecoration(
              hintText: '例如 low, medium, high',
              border: const OutlineInputBorder(),
              filled: !_capLevelsKnown,
              fillColor: !_capLevelsKnown ? context.tokens.bg : null,
            ),
          ),
        ),
        const SizedBox(height: 18),
        FormRow2(
          _triField(
            key: const Key('upstream-cap-supports-off'),
            label: '可关闭思考',
            value: _capSupportsOff,
            onSelected: (value) => setState(() => _capSupportsOff = value),
          ),
          _triField(
            key: const Key('upstream-cap-supports-budget'),
            label: '支持预算推理',
            value: _capSupportsBudget,
            onSelected: (value) => setState(() => _capSupportsBudget = value),
          ),
        ),
      ],
    ),
  );

  static const _entryFormats = [
    'openai_chat',
    'openai_responses',
    'anthropic_effort',
    'anthropic_budget',
    'anthropic_adaptive',
    'anthropic_off',
  ];
  static const _upstreamFormats = [
    'openai_chat',
    'openai_responses',
    'anthropic_effort',
    'anthropic_budget',
    'anthropic_adaptive',
    'anthropic_off',
    'gemini_level',
    'gemini_budget',
  ];

  static String _normalizeFormat(String format) => switch (format) {
    'chat_completions' => 'openai_chat',
    'responses' => 'openai_responses',
    'anthropic' => 'anthropic_effort',
    'gemini' => 'gemini_level',
    _ => format,
  };

  static String _entryInit(String format) {
    final normalized = _normalizeFormat(format);
    return _entryFormats.contains(normalized)
        ? normalized
        : _entryFormats.first;
  }

  static String _upstreamInit(String format) {
    final normalized = _normalizeFormat(format);
    return _upstreamFormats.contains(normalized)
        ? normalized
        : _upstreamFormats.first;
  }

  static const _effortOffs = ['', 'between_tools', 'omit'];
  static String _offLabel(String value) => switch (value) {
    'between_tools' => 'between_tools（Sonnet 5.5 顶替 disabled）',
    'omit' => '不写（上游思考恒开，0 档仅靠不声明承担）',
    _ => 'disabled（标准：thinking 改写为 disabled）',
  };

  static const _formatCategories = <String, String>{
    'openai_chat': 'effort',
    'openai_responses': 'effort',
    'anthropic_effort': 'effort',
    'anthropic_adaptive': 'effort',
    'gemini_level': 'effort',
    'anthropic_budget': 'budget',
    'gemini_budget': 'budget',
    'anthropic_off': 'off',
  };

  String get _upstreamFormat => _normalizeFormat(_effortFormat);
  String get _upstreamCategory => _formatCategories[_upstreamFormat] ?? '';
  String get _entryCategory =>
      _formatCategories[_normalizeFormat(_effortIn)] ?? '';

  static const _levelVocabs = <String, List<String>>{
    'openai_chat': ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'],
    'openai_responses': [
      'none',
      'minimal',
      'low',
      'medium',
      'high',
      'xhigh',
      'max',
    ],
    'anthropic_effort': ['none', 'low', 'medium', 'high', 'xhigh', 'max'],
    'anthropic_adaptive': ['none', 'low', 'medium', 'high', 'xhigh', 'max'],
    'gemini_level': ['none', 'LOW', 'HIGH'],
  };

  static List<String> _levelsFor(String format) =>
      _levelVocabs[_normalizeFormat(format)] ?? const [];

  static List<String> _options(List<String> vocab, String current) {
    if (current.isNotEmpty && !vocab.contains(current)) {
      return [...vocab, current];
    }
    return vocab;
  }

  bool get _offCategory => _upstreamCategory == 'off';
  bool get _offRelevant => const {
    'anthropic_effort',
    'anthropic_budget',
    'anthropic_adaptive',
  }.contains(_upstreamFormat);

  void _coerceRows() {
    final inputLevels = _levelsFor(_effortIn);
    final outputLevels = _levelsFor(_effortFormat);
    String pick(List<String> levels, String wanted) {
      if (levels.contains(wanted)) return wanted;
      return levels.length > 1
          ? levels[1]
          : (levels.isNotEmpty ? levels[0] : wanted);
    }

    for (final row in _effortRows) {
      if (_entryCategory == 'budget') {
        if (int.tryParse(row.name.trim()) == null) row.name = '1024';
      } else if (inputLevels.isNotEmpty) {
        row.name = pick(inputLevels, row.name);
      }
      if (_upstreamCategory == 'budget') {
        final value = row.value.trim();
        if (value.toLowerCase() != 'none' && int.tryParse(value) == null) {
          row.value = '4096';
        }
      } else if (outputLevels.isNotEmpty) {
        row.value = pick(outputLevels, row.value);
      }
    }
  }

  _EffortRow _newRow() {
    String firstTier(List<String> levels) =>
        levels.length > 1 ? levels[1] : (levels.isNotEmpty ? levels[0] : '');
    return _makeEffortRow(
      _entryCategory == 'budget' ? '2048' : firstTier(_levelsFor(_effortIn)),
      _upstreamCategory == 'budget'
          ? '4096'
          : firstTier(_levelsFor(_effortFormat)),
    );
  }

  Widget _effortSection() {
    final rows = _effortRows;
    final inputBudget = _entryCategory == 'budget';
    final outputBudget = _upstreamCategory == 'budget';
    final inputVocab = _levelsFor(_effortIn);
    final outputVocab = _levelsFor(_effortFormat);
    final upstreamField = LabeledField(
      key: const ValueKey('upstream-effort-format-field'),
      label: '上游格式',
      hint: '读出的规范档按此形态写回体里发上游（决定上行字段结构）',
      child: StyledDropdownFormField(
        key: const ValueKey('upstream-effort-format'),
        value: _effortFormat,
        decoration: const InputDecoration(border: OutlineInputBorder()),
        options: _upstreamFormats,
        onChanged: (value) {
          setState(() {
            _effortFormat = value ?? _upstreamFormats.first;
            _coerceRows();
          });
          _changed();
        },
      ),
    );
    return CollapsibleSection(
      key: const Key('upstream-effort-section'),
      icon: Icons.psychology_outlined,
      title: '推理参数转换',
      subtitle: _effortSubtitle,
      initiallyExpanded: true,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          LabeledField(
            key: const ValueKey('upstream-effort-enabled-field'),
            label: '转换外部原生推理参数',
            hint: '是否转换外部原生推理字段（不代表模型是否支持推理）；关闭时外部原生推理字段透传，显式选档仍按映射处理',
            child: SizedBox(
              height: 40,
              child: Row(
                children: [
                  Transform.translate(
                    offset: const Offset(-4, 0),
                    child: Switch(
                      key: const ValueKey('upstream-effort-enabled'),
                      value: _effortEnabled,
                      materialTapTargetSize: MaterialTapTargetSize.shrinkWrap,
                      onChanged: (value) {
                        setState(() => _effortEnabled = value);
                        _changed();
                      },
                    ),
                  ),
                  const SizedBox(width: 8),
                  Text(
                    _effortEnabled ? '已开启' : '已关闭',
                    style: const TextStyle(fontSize: 12.5),
                  ),
                ],
              ),
            ),
          ),
          const SizedBox(height: 18),
          FormRow2(
            LabeledField(
              key: const ValueKey('upstream-effort-in-field'),
              label: '下游格式',
              hint: '体里已有的档位字段形态：网关按它读出规范档并剥掉原键',
              child: StyledDropdownFormField(
                key: const ValueKey('upstream-effort-in'),
                value: _effortIn,
                decoration: const InputDecoration(border: OutlineInputBorder()),
                options: _entryFormats,
                onChanged: (value) {
                  setState(() {
                    _effortIn = value ?? _entryFormats.first;
                    _coerceRows();
                  });
                  _changed();
                },
              ),
            ),
            upstreamField,
          ),
          const SizedBox(height: 18),
          if (_offRelevant) ...[
            LabeledField(
              key: const ValueKey('upstream-effort-off-field'),
              label: '关思考落定（none 档怎么写）',
              hint: 'disabled 标准 / between_tools（Sonnet 5.5）/ 不写（上游思考恒开）',
              child: StyledDropdownFormField(
                key: const ValueKey('upstream-effort-off-policy'),
                value: _effortOff,
                decoration: const InputDecoration(border: OutlineInputBorder()),
                options: _effortOffs,
                labelOf: _offLabel,
                onChanged: (value) {
                  setState(() => _effortOff = value ?? '');
                  _changed();
                },
              ),
            ),
            const SizedBox(height: 18),
          ],
          if (_offCategory)
            Text(
              '无档位：剥掉下游档位字段后按关思考形态（thinking disabled）发上游，命中任何档位都关思考',
              style: TextStyle(
                fontSize: 12,
                color: Theme.of(context).hintColor,
              ),
            )
          else
            LabeledField(
              key: const ValueKey('upstream-effort-mode-field'),
              label: '映射表',
              hint: inputBudget
                  ? '下游送预算数时按「不超过左值的最大行」匹配，取右列上行；左值按从小到大排列。右列 none=关思考（按上方落定形态写出）'
                  : '每行=下游档→上行值；none=无思考，两端都可选，写上游时按该格式的关思考形态适配（openai 族原样写 none，anthropic 族按关思考落定，gemini 不落字段）；词表内但未声明的档按就低矫正，词表外的未知值取声明行排除 none 后的中间行（4 行选第 2、3 行选第 2、5 行选第 3）',
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  Row(
                    children: [
                      const SizedBox(width: 28),
                      const SizedBox(width: 8),
                      Expanded(
                        child: Text(
                          inputBudget ? '下游预算上限（tokens）' : '下游档（$_effortIn）',
                          style: TextStyle(
                            fontSize: 12,
                            color: Theme.of(context).hintColor,
                          ),
                        ),
                      ),
                      const SizedBox(width: 24),
                      Expanded(
                        child: Text(
                          outputBudget
                              ? '上行预算（tokens 或 none）'
                              : '上行档（$_effortFormat）',
                          style: TextStyle(
                            fontSize: 12,
                            color: Theme.of(context).hintColor,
                          ),
                        ),
                      ),
                      const SizedBox(width: 48),
                    ],
                  ),
                  const SizedBox(height: 4),
                  for (var index = 0; index < rows.length; index++)
                    Padding(
                      key: rows[index].rowKey,
                      padding: const EdgeInsets.only(bottom: 8),
                      child: Row(
                        children: [
                          SizedBox(
                            width: 28,
                            child: Text(
                              '${index + 1}',
                              textAlign: TextAlign.center,
                              style: TextStyle(
                                fontSize: 12.5,
                                color: Theme.of(context).hintColor,
                              ),
                            ),
                          ),
                          const SizedBox(width: 8),
                          Expanded(
                            child: inputBudget
                                ? TextFormField(
                                    key: rows[index].nameKey,
                                    initialValue: rows[index].name,
                                    keyboardType: TextInputType.number,
                                    decoration: const InputDecoration(
                                      hintText: '阈值（tokens）',
                                    ),
                                    onChanged: (value) {
                                      setState(() => rows[index].name = value);
                                      _changed();
                                    },
                                  )
                                : StyledDropdownFormField(
                                    key: rows[index].nameKey,
                                    value: rows[index].name.isEmpty
                                        ? _options(inputVocab, '').firstOrNull
                                        : rows[index].name,
                                    options: _options(
                                      inputVocab,
                                      rows[index].name,
                                    ),
                                    onChanged: (value) {
                                      setState(
                                        () => rows[index].name = value ?? '',
                                      );
                                      _changed();
                                    },
                                  ),
                          ),
                          const SizedBox(width: 4),
                          const Text('→'),
                          const SizedBox(width: 4),
                          Expanded(
                            child: outputBudget
                                ? TextFormField(
                                    key: rows[index].valueKey,
                                    initialValue: rows[index].value,
                                    decoration: const InputDecoration(
                                      hintText: '数字或 none',
                                    ),
                                    onChanged: (value) {
                                      setState(() => rows[index].value = value);
                                      _changed();
                                    },
                                  )
                                : StyledDropdownFormField(
                                    key: rows[index].valueKey,
                                    value: rows[index].value.isEmpty
                                        ? _options(outputVocab, '').firstOrNull
                                        : rows[index].value,
                                    options: _options(
                                      outputVocab,
                                      rows[index].value,
                                    ),
                                    onChanged: (value) {
                                      setState(
                                        () => rows[index].value = value ?? '',
                                      );
                                      _changed();
                                    },
                                  ),
                          ),
                          IconButton(
                            key: rows[index].deleteKey,
                            tooltip: '删除',
                            icon: const Icon(Icons.remove_circle_outline),
                            onPressed: () {
                              setState(() => _effortRows.removeAt(index));
                              _changed();
                            },
                          ),
                        ],
                      ),
                    ),
                  Align(
                    alignment: Alignment.centerLeft,
                    child: TextButton.icon(
                      key: const ValueKey('upstream-effort-add'),
                      onPressed: () {
                        setState(() => _effortRows.add(_newRow()));
                        _changed();
                      },
                      icon: const Icon(Icons.add, size: 16),
                      label: const Text('添加映射'),
                    ),
                  ),
                ],
              ),
            ),
        ],
      ),
    );
  }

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
    subtitle: '默认参数 · 覆盖参数（JSON）',
    initiallyExpanded: _hasParams,
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        JsonField(
          key: const Key('upstream-defaults-field'),
          label: '默认参数',
          helper: '调用方未提供该键时生效',
          controller: _defaults,
          onValidityChanged: (valid) {
            _defaultsValid = valid;
            if (mounted) setState(() {});
          },
        ),
        const SizedBox(height: 22),
        JsonField(
          key: const Key('upstream-overrides-field'),
          label: '覆盖参数',
          helper: '强制值，优先级最高',
          controller: _overrides,
          onValidityChanged: (valid) {
            _overridesValid = valid;
            if (mounted) setState(() {});
          },
        ),
      ],
    ),
  );

  void _mutateRouting() {
    setState(() {});
    _changed();
  }

  Widget _routingNumberField({
    required Key key,
    required String label,
    required TextEditingController controller,
  }) => LabeledField(
    label: label,
    child: TextFormField(
      key: key,
      controller: controller,
      keyboardType: TextInputType.number,
      decoration: const InputDecoration(border: OutlineInputBorder()),
      validator: _validateNonNegativeInt,
    ),
  );

  Widget _routingSection() => CollapsibleSection(
    key: const Key('upstream-routing-section'),
    icon: Icons.alt_route,
    title: '路由元数据',
    subtitle: '定价 · 配额 · 区域 · 合规与能力标签',
    initiallyExpanded: !(_source?.routing.isEmpty ?? true),
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Text(
          '供成本、配额与规则调度读取；定价使用货币微单位，配额为 0 表示不限制。',
          style: TextStyle(fontSize: 12, color: context.tokens.faint),
        ),
        const SizedBox(height: 16),
        FormSection(
          title: '定价',
          desc: '货币代码需与成本调度一致；每百万 Token 价格和单次请求价格均使用微单位。',
          child: Column(
            children: [
              FormRow2(
                LabeledField(
                  label: '货币代码',
                  hint: '例如 USD、EUR；留空表示未配置价格',
                  child: TextFormField(
                    key: const Key('upstream-pricing-currency-field'),
                    controller: _pricingCurrency,
                    decoration: const InputDecoration(
                      hintText: 'USD',
                      border: OutlineInputBorder(),
                    ),
                  ),
                ),
                _routingNumberField(
                  key: const Key('upstream-pricing-request-field'),
                  label: '单次请求价格（微单位）',
                  controller: _pricingRequest,
                ),
              ),
              const SizedBox(height: 16),
              FormRow2(
                _routingNumberField(
                  key: const Key('upstream-pricing-input-field'),
                  label: '输入 / 百万 Token（微单位）',
                  controller: _pricingInput,
                ),
                _routingNumberField(
                  key: const Key('upstream-pricing-output-field'),
                  label: '输出 / 百万 Token（微单位）',
                  controller: _pricingOutput,
                ),
              ),
              const SizedBox(height: 16),
              _routingNumberField(
                key: const Key('upstream-pricing-cache-read-field'),
                label: '缓存读取 / 百万 Token（微单位）',
                controller: _pricingCacheRead,
              ),
            ],
          ),
        ),
        const SizedBox(height: 22),
        FormSection(
          title: '配额',
          desc: '仅统计本网关观测到的请求与 Token；0 表示对应窗口不限制。',
          child: Column(
            children: [
              FormRow2(
                _routingNumberField(
                  key: const Key('upstream-quota-minute-requests-field'),
                  label: '每分钟请求数',
                  controller: _quotaMinuteRequests,
                ),
                _routingNumberField(
                  key: const Key('upstream-quota-minute-tokens-field'),
                  label: '每分钟 Token 数',
                  controller: _quotaMinuteTokens,
                ),
              ),
              const SizedBox(height: 16),
              FormRow2(
                _routingNumberField(
                  key: const Key('upstream-quota-day-requests-field'),
                  label: '每日请求数（UTC）',
                  controller: _quotaDayRequests,
                ),
                _routingNumberField(
                  key: const Key('upstream-quota-day-tokens-field'),
                  label: '每日 Token 数（UTC）',
                  controller: _quotaDayTokens,
                ),
              ),
            ],
          ),
        ),
        const SizedBox(height: 22),
        FormSection(
          title: '自定义标签',
          desc: '供规则路由的 tags 条件进行精确匹配。',
          child: Column(
            children: [
              for (final row in _routingTagRows)
                Padding(
                  padding: const EdgeInsets.only(bottom: 10),
                  child: Row(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Expanded(
                        child: TextFormField(
                          key: row.keyFieldKey,
                          controller: row.key,
                          decoration: const InputDecoration(
                            labelText: '标签名',
                            hintText: '例如 tier',
                            border: OutlineInputBorder(),
                          ),
                          validator: _validateTagKey,
                        ),
                      ),
                      const SizedBox(width: 10),
                      Expanded(
                        child: TextFormField(
                          key: row.valueFieldKey,
                          controller: row.value,
                          decoration: const InputDecoration(
                            labelText: '标签值',
                            hintText: '例如 gold',
                            border: OutlineInputBorder(),
                          ),
                        ),
                      ),
                      IconButton(
                        key: row.deleteFieldKey,
                        tooltip: '删除标签',
                        onPressed: () {
                          final removed = _routingTagRows.removeAt(
                            _routingTagRows.indexOf(row),
                          );
                          removed.dispose(_changed);
                          _mutateRouting();
                        },
                        icon: const Icon(Icons.remove_circle_outline),
                      ),
                    ],
                  ),
                ),
              Align(
                alignment: Alignment.centerLeft,
                child: TextButton.icon(
                  key: const Key('upstream-routing-tag-add'),
                  onPressed: () {
                    final row = _makeRoutingTagRow();
                    row.addListener(_changed);
                    _routingTagRows.add(row);
                    _mutateRouting();
                  },
                  icon: const Icon(Icons.add, size: 16),
                  label: const Text('添加标签'),
                ),
              ),
            ],
          ),
        ),
        const SizedBox(height: 20),
        FormRow2(
          LabeledField(
            label: '区域',
            child: TextFormField(
              key: const Key('upstream-routing-region-field'),
              controller: _region,
              decoration: const InputDecoration(
                hintText: '例如 cn-east-1',
                border: OutlineInputBorder(),
              ),
            ),
          ),
          LabeledField(
            label: '合规标签',
            hint: '逗号分隔',
            child: TextFormField(
              key: const Key('upstream-routing-compliance-field'),
              controller: _compliance,
              decoration: const InputDecoration(
                hintText: '例如 gdpr, pci',
                border: OutlineInputBorder(),
              ),
            ),
          ),
        ),
        const SizedBox(height: 20),
        LabeledField(
          label: '能力标签',
          hint: '逗号分隔；供 rule_based 的 where.capabilities 匹配',
          child: TextFormField(
            key: const Key('upstream-routing-capabilities-field'),
            controller: _capabilities,
            decoration: const InputDecoration(
              hintText: '例如 tools, vision, json',
              border: OutlineInputBorder(),
            ),
          ),
        ),
      ],
    ),
  );

  Widget _stripSection() => CollapsibleSection(
    key: const Key('upstream-strip-section'),
    icon: Icons.cleaning_services_outlined,
    title: '清除配置',
    subtitle: _stripRows.isEmpty
        ? '按点路径清除上行 JSON 字段'
        : '${_stripRows.length} 条路径',
    initiallyExpanded: _source?.strip.isNotEmpty ?? false,
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Text(
          '每行一条点路径(如 metadata.user_id)。请求体定稿后按路径整键删除,'
          '最后施加、优先级高于默认/覆盖参数;空行忽略。',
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

String _triValue(Object? raw) =>
    raw is String && triStates.contains(raw) ? raw : triUnknown;

/// 纯字符串映射行；稳定行 Key 避免增删或格式切换时复用其他行的编辑态。
class _EffortRow {
  _EffortRow(this.id, [this.name = '', this.value = '']);

  final int id;
  String name;
  String value;

  Key get rowKey => ValueKey('upstream-effort-row-$id');
  Key get nameKey => ValueKey('upstream-effort-name-$id');
  Key get valueKey => ValueKey('upstream-effort-value-$id');
  Key get deleteKey => ValueKey('upstream-effort-del-$id');
}

class _RoutingTagRow {
  _RoutingTagRow(this.id, String key, String value)
    : key = TextEditingController(text: key),
      value = TextEditingController(text: value);

  final int id;
  final TextEditingController key;
  final TextEditingController value;

  Key get keyFieldKey => ValueKey('upstream-routing-tag-key-$id');
  Key get valueFieldKey => ValueKey('upstream-routing-tag-value-$id');
  Key get deleteFieldKey => ValueKey('upstream-routing-tag-del-$id');

  void addListener(VoidCallback listener) {
    key.addListener(listener);
    value.addListener(listener);
  }

  void dispose(VoidCallback listener) {
    key
      ..removeListener(listener)
      ..dispose();
    value
      ..removeListener(listener)
      ..dispose();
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
