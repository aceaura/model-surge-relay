import 'dart:convert';

import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/collapsible_section.dart';
import '../ui/draft_guard.dart';
import '../ui/feedback.dart';
import '../ui/form_page.dart';
import '../ui/styled_dropdown.dart';
import '../ui/upstream_avatar.dart';
import 'policy_rule_editor.dart';

int _costOutputEstimate(int? value) =>
    value == null || value == 0 ? 1024 : value;

String retryConditionLabel(String condition) => switch (condition) {
  'transport' => '传输错误',
  'status_401' => 'HTTP 401',
  'status_403' => 'HTTP 403',
  'status_408' => 'HTTP 408',
  'status_429' => 'HTTP 429',
  'status_5xx' => 'HTTP 5xx',
  _ => condition,
};

/// 分组的内联整页聚合编辑器。
///
/// 表单不单独写成员绑定：底部动作条把 Policy 本体、调度参数和有序成员
/// 一次交给 POST/PUT。启停不在表单中修改，创建默认启用，编辑与拷贝沿用
/// 来源值；卡片开关是已保存分组的启停入口。
class PolicyForm extends StatefulWidget {
  const PolicyForm({
    super.key,
    required this.client,
    required this.upstreams,
    required this.onDone,
    this.editing,
    this.copyFrom,
    this.onDirtyChanged,
    this.onBusyChanged,
  }) : assert(editing == null || copyFrom == null);

  final ApiClient client;
  final List<Upstream> upstreams;
  final ValueChanged<bool> onDone;
  final Policy? editing;
  final Policy? copyFrom;
  final ValueChanged<bool>? onDirtyChanged;
  final ValueChanged<bool>? onBusyChanged;

  @override
  State<PolicyForm> createState() => _PolicyFormState();
}

class _PolicyFormState extends State<PolicyForm> {
  final _formKey = GlobalKey<FormState>();

  Policy? get _source => widget.editing ?? widget.copyFrom;
  bool get _isEdit => widget.editing != null;

  late final TextEditingController _name = TextEditingController(
    text:
        widget.editing?.name ??
        (widget.copyFrom == null ? '' : '${widget.copyFrom!.name}-copy'),
  );
  late final TextEditingController _note = TextEditingController(
    text: _source?.note ?? '',
  );
  late final TextEditingController _maxAttempts = TextEditingController(
    text: '${_source?.config?.maxAttempts ?? 0}',
  );
  late final TextEditingController _adaptiveMinSamples = TextEditingController(
    text: '${_source?.config?.adaptive?.minSamples ?? 3}',
  );
  late final TextEditingController _adaptiveExploreEvery =
      TextEditingController(
        text: '${_source?.config?.adaptive?.exploreEvery ?? 16}',
      );
  late final TextEditingController _adaptiveOutputTokens =
      TextEditingController(
        text: '${_source?.config?.adaptive?.defaultOutputTokens ?? 1024}',
      );
  late final TextEditingController _affinityHeaders = TextEditingController(
    text: _source?.config?.affinity?.headers.join(', ') ?? '',
  );
  late final TextEditingController _affinityBodyPaths = TextEditingController(
    text: _source?.config?.affinity?.bodyPaths.join(', ') ?? '',
  );
  late String _affinityFallback =
      _source?.config?.affinity?.fallback ?? 'failover';
  late final TextEditingController _costCurrency = TextEditingController(
    text: _source?.config?.cost?.currency ?? '',
  );
  late final TextEditingController _costOutputTokens = TextEditingController(
    text: '${_costOutputEstimate(_source?.config?.cost?.defaultOutputTokens)}',
  );
  late final TextEditingController _costCacheReadTokens = TextEditingController(
    text: '${_source?.config?.cost?.defaultCacheReadTokens ?? 0}',
  );
  late RuleConfig _ruleConfig =
      _source?.config?.rule ??
      const RuleConfig(unmatched: 'reject', fallbackOrder: 'failover');
  final _memberSearch = TextEditingController();

  late final bool _enabled = _source?.enabled ?? true;
  late String _mode = _source?.mode ?? 'failover';
  late final Set<String> _retryOn = {
    ...(_source?.config?.retryOn ?? retryConditions),
  };
  late final List<PolicyUpstreamBinding> _bindings = _initialBindings();
  final _weightControllers = <String, TextEditingController>{};

  String _memberQuery = '';
  String? _upstreamsError;
  String? _retryError;
  String? _ruleError;
  bool _dirty = false;
  bool _busy = false;

  bool _isWeightedMode(String mode) =>
      const {'weighted_random', 'weighted_round_robin'}.contains(mode);

  String get _fallbackMode => switch (_mode) {
    'session_affinity' => _affinityFallback,
    'rule_based' =>
      _ruleConfig.unmatched == 'all' ? _ruleConfig.fallbackOrder : '',
    _ => '',
  };

  String get _nestedFallbackMode =>
      _mode == 'rule_based' && _fallbackMode == 'session_affinity'
      ? _affinityFallback
      : '';

  bool get _weighted =>
      _isWeightedMode(_mode) ||
      _isWeightedMode(_fallbackMode) ||
      _isWeightedMode(_nestedFallbackMode);

  bool get _usesAdaptive =>
      _mode == 'adaptive' ||
      _fallbackMode == 'adaptive' ||
      _nestedFallbackMode == 'adaptive';

  bool get _usesAffinity =>
      _mode == 'session_affinity' ||
      (_mode == 'rule_based' && _fallbackMode == 'session_affinity');

  bool get _usesCost =>
      _mode == 'cost_first' ||
      _fallbackMode == 'cost_first' ||
      _nestedFallbackMode == 'cost_first';

  bool get _dragOrder =>
      const {'failover', 'round_robin', 'sticky_failover'}.contains(_mode);

  String get _initialName =>
      widget.editing?.name ??
      (widget.copyFrom == null ? '' : '${widget.copyFrom!.name}-copy');

  List<PolicyUpstreamBinding> _initialBindings() {
    final result = <PolicyUpstreamBinding>[];
    final seen = <String>{};
    for (final binding
        in _source?.upstreams ?? const <PolicyUpstreamBinding>[]) {
      if (!seen.add(binding.upstreamId)) continue;
      final upstream = widget.upstreams
          .where((item) => item.id == binding.upstreamId)
          .firstOrNull;
      result.add(binding.copyWith(upstream: upstream ?? binding.upstream));
    }
    return result;
  }

  @override
  void initState() {
    super.initState();
    for (final controller in [
      _name,
      _note,
      _maxAttempts,
      _adaptiveMinSamples,
      _adaptiveExploreEvery,
      _adaptiveOutputTokens,
      _affinityHeaders,
      _affinityBodyPaths,
      _costCurrency,
      _costOutputTokens,
      _costCacheReadTokens,
    ]) {
      controller.addListener(_changed);
    }
    for (final binding in _bindings) {
      _weightControllers[binding.upstreamId] = TextEditingController(
        text: '${binding.weight}',
      )..addListener(_changed);
    }
  }

  @override
  void dispose() {
    for (final controller in [
      _name,
      _note,
      _maxAttempts,
      _adaptiveMinSamples,
      _adaptiveExploreEvery,
      _adaptiveOutputTokens,
      _affinityHeaders,
      _affinityBodyPaths,
      _costCurrency,
      _costOutputTokens,
      _costCacheReadTokens,
    ]) {
      controller
        ..removeListener(_changed)
        ..dispose();
    }
    for (final controller in _weightControllers.values) {
      controller
        ..removeListener(_changed)
        ..dispose();
    }
    _memberSearch.dispose();
    super.dispose();
  }

  bool _sameRetryConditions() {
    final initial = (_source?.config?.retryOn ?? retryConditions).toSet();
    return initial.length == _retryOn.length && initial.containsAll(_retryOn);
  }

  bool _sameBindings() {
    // 与可见草稿使用同一份去重基线，避免异常旧详情导致永久脏状态。
    final initial = _initialBindings();
    if (initial.length != _bindings.length) return false;
    for (var index = 0; index < initial.length; index++) {
      if (initial[index].upstreamId != _bindings[index].upstreamId ||
          initial[index].enabled != _bindings[index].enabled ||
          _weightControllers[_bindings[index].upstreamId]?.text.trim() !=
              '${initial[index].weight}') {
        return false;
      }
    }
    return true;
  }

  String _ruleSnapshot(RuleConfig config) => jsonEncode(
    RuleConfig(
      rules: config.rules,
      unmatched: config.unmatched.isEmpty ? 'reject' : config.unmatched,
      fallbackOrder: config.fallbackOrder.isEmpty
          ? 'failover'
          : config.fallbackOrder,
    ).toJson(),
  );

  bool _computeDirty() =>
      _name.text.trim() != _initialName ||
      _note.text.trim() != (_source?.note ?? '') ||
      _mode != (_source?.mode ?? 'failover') ||
      _maxAttempts.text != '${_source?.config?.maxAttempts ?? 0}' ||
      _adaptiveMinSamples.text !=
          '${_source?.config?.adaptive?.minSamples ?? 3}' ||
      _adaptiveExploreEvery.text !=
          '${_source?.config?.adaptive?.exploreEvery ?? 16}' ||
      _adaptiveOutputTokens.text !=
          '${_source?.config?.adaptive?.defaultOutputTokens ?? 1024}' ||
      _affinityHeaders.text !=
          (_source?.config?.affinity?.headers.join(', ') ?? '') ||
      _affinityBodyPaths.text !=
          (_source?.config?.affinity?.bodyPaths.join(', ') ?? '') ||
      _affinityFallback !=
          (_source?.config?.affinity?.fallback ?? 'failover') ||
      _costCurrency.text.trim() != (_source?.config?.cost?.currency ?? '') ||
      _costOutputTokens.text !=
          '${_costOutputEstimate(_source?.config?.cost?.defaultOutputTokens)}' ||
      _costCacheReadTokens.text !=
          '${_source?.config?.cost?.defaultCacheReadTokens ?? 0}' ||
      _ruleSnapshot(_ruleConfig) !=
          _ruleSnapshot(
            _source?.config?.rule ??
                const RuleConfig(
                  unmatched: 'reject',
                  fallbackOrder: 'failover',
                ),
          ) ||
      !_sameRetryConditions() ||
      !_sameBindings();

  void _changed() {
    final dirty = _computeDirty();
    if (dirty == _dirty) return;
    _dirty = dirty;
    widget.onDirtyChanged?.call(dirty);
    if (mounted) setState(() {});
  }

  void _mutate(VoidCallback change) {
    setState(change);
    _changed();
  }

  void _setBusy(bool value) {
    setState(() => _busy = value);
    widget.onBusyChanged?.call(value);
  }

  String? _required(String? value) =>
      value == null || value.trim().isEmpty ? '分组名称不能为空' : null;

  String? _validateMaxAttempts(String? value) {
    final attempts = int.tryParse((value ?? '').trim());
    if (attempts == null || attempts < 0 || attempts > 32) {
      return '尝试次数必须是 0 至 32 的整数';
    }
    return null;
  }

  String? _validateWeight(String? value) {
    final weight = int.tryParse((value ?? '').trim());
    if (weight == null || weight < 1 || weight > 10000) {
      return '权重必须是 1 至 10000 的整数';
    }
    return null;
  }

  String? _validatePositiveInt(String? value) {
    final number = int.tryParse((value ?? '').trim());
    return number == null || number < 1 ? '必须是大于或等于 1 的整数' : null;
  }

  String? _validateNonNegativeInt(String? value) {
    final number = int.tryParse((value ?? '').trim());
    return number == null || number < 0 ? '必须是大于或等于 0 的整数' : null;
  }

  List<String> _csvValues(TextEditingController controller) => [
    for (final value in controller.text.split(','))
      if (value.trim().isNotEmpty) value.trim(),
  ];

  String? _validateAffinityHeaders(String? value) {
    const sensitive = {
      'authorization',
      'proxy-authorization',
      'cookie',
      'set-cookie',
      'x-api-key',
      'api-key',
      'x-auth-token',
      'x-access-token',
    };
    for (final header in (value ?? '').split(',')) {
      if (sensitive.contains(header.trim().toLowerCase())) {
        return '不能使用认证或 Cookie 请求头作为会话键';
      }
    }
    return null;
  }

  String? _validateAffinityBodyPaths(String? value) {
    for (final path in (value ?? '').split(',')) {
      final trimmed = path.trim();
      if (trimmed.isNotEmpty && !trimmed.startsWith('/')) {
        return 'Body 路径必须是以 / 开头的 JSON Pointer';
      }
    }
    return null;
  }

  Future<void> _cancel() async {
    if (_busy) return;
    if (_dirty && !await confirmDiscard(context, action: '取消编辑')) return;
    if (mounted) widget.onDone(false);
  }

  Future<void> _submit() async {
    if (_busy || !(_formKey.currentState?.validate() ?? false)) return;
    final upstreamsError = _enabled && _bindings.isEmpty
        ? '启用分组至少需要一个上游模型'
        : null;
    final attempts = int.parse(_maxAttempts.text.trim());
    final retryError = attempts != 1 && _retryOn.isEmpty
        ? '全部候选或多次尝试至少需要选择一个切换条件'
        : null;
    if (upstreamsError != null || retryError != null) {
      setState(() {
        _upstreamsError = upstreamsError;
        _retryError = retryError;
      });
      return;
    }
    if (_upstreamsError != null || _retryError != null) {
      setState(() {
        _upstreamsError = null;
        _retryError = null;
      });
    }

    if (_mode == 'rule_based') {
      final names = _ruleConfig.rules.map((rule) => rule.name.trim()).toList();
      final ruleError = names.toSet().length != names.length
          ? '规则名称不能重复'
          : _ruleConfig.rules.length > 64
          ? '规则最多支持 64 条'
          : _ruleConfig.rules.any((rule) => rule.when.length > 32)
          ? '每条规则最多支持 32 个条件'
          : null;
      if (ruleError != null) {
        setState(() => _ruleError = ruleError);
        return;
      }
    }
    if (_ruleError != null) setState(() => _ruleError = null);

    final draft = PolicyDraft(
      id: widget.editing?.id ?? '',
      name: _name.text.trim(),
      note: _note.text.trim(),
      enabled: _enabled,
      mode: _mode,
      config: StrategyConfig(
        maxAttempts: attempts,
        retryOn: [
          for (final condition in retryConditions)
            if (_retryOn.contains(condition)) condition,
        ],
        adaptive: _usesAdaptive
            ? AdaptiveConfig(
                minSamples: int.parse(_adaptiveMinSamples.text.trim()),
                exploreEvery: int.parse(_adaptiveExploreEvery.text.trim()),
                defaultOutputTokens: int.parse(
                  _adaptiveOutputTokens.text.trim(),
                ),
              )
            : null,
        affinity: _usesAffinity
            ? AffinityConfig(
                headers: _csvValues(_affinityHeaders),
                bodyPaths: _csvValues(_affinityBodyPaths),
                fallback: _affinityFallback,
              )
            : null,
        cost: _usesCost
            ? CostConfig(
                currency: _costCurrency.text.trim(),
                defaultOutputTokens: int.parse(_costOutputTokens.text.trim()),
                defaultCacheReadTokens: int.parse(
                  _costCacheReadTokens.text.trim(),
                ),
              )
            : null,
        rule: _mode == 'rule_based' ? _ruleConfig : null,
      ),
      upstreams: [
        for (final binding in _bindings)
          binding.copyWith(
            weight:
                int.tryParse(
                  _weightControllers[binding.upstreamId]?.text.trim() ?? '',
                ) ??
                binding.weight,
          ),
      ],
    );

    _setBusy(true);
    try {
      if (_isEdit) {
        await widget.client.updatePolicy(draft);
      } else {
        await widget.client.createPolicy(draft);
      }
      if (!mounted) return;
      widget.onDone(true);
    } catch (error) {
      // 不重建表单、不回填旧服务端数据，控制器、顺序与 config 草稿全部保留。
      if (mounted) showError(context, error);
    } finally {
      if (mounted) _setBusy(false);
    }
  }

  void _setSelected(Upstream upstream, bool selected) {
    final index = _bindings.indexWhere(
      (binding) => binding.upstreamId == upstream.id,
    );
    if (selected) {
      if (index >= 0) return; // 复选目录与初始化都保证同一分组内不重复。
      _weightControllers.putIfAbsent(
        upstream.id,
        () => TextEditingController(text: '1')..addListener(_changed),
      );
      _mutate(() {
        _upstreamsError = null;
        _bindings.add(
          PolicyUpstreamBinding(
            upstreamId: upstream.id,
            upstream: upstream,
            position: _bindings.length,
          ),
        );
      });
    } else if (index >= 0) {
      _mutate(() => _bindings.removeAt(index));
    }
  }

  void _move(int index, int delta) {
    final target = index + delta;
    if (target < 0 || target >= _bindings.length) return;
    _mutate(() {
      final binding = _bindings.removeAt(index);
      _bindings.insert(target, binding);
    });
  }

  void _reorder(int oldIndex, int newIndex) {
    if (newIndex == oldIndex || newIndex < 0 || newIndex >= _bindings.length) {
      return;
    }
    _mutate(() {
      final binding = _bindings.removeAt(oldIndex);
      _bindings.insert(newIndex, binding);
    });
  }

  List<Upstream> get _visibleUpstreams {
    final keywords = _memberQuery
        .toLowerCase()
        .split(RegExp(r'\s+'))
        .where((keyword) => keyword.isNotEmpty)
        .toList();
    return widget.upstreams.where((upstream) {
      final fields = [
        upstream.name.toLowerCase(),
        upstream.nativeModel.toLowerCase(),
        upstream.baseUrl.toLowerCase(),
        upstream.protocol.toLowerCase(),
        protocolLabel(upstream.protocol).toLowerCase(),
      ];
      return keywords.every(
        (keyword) => fields.any((field) => field.contains(keyword)),
      );
    }).toList();
  }

  @override
  Widget build(BuildContext context) {
    final title = _isEdit
        ? '编辑 ${widget.editing!.name}'
        : widget.copyFrom != null
        ? '拷贝 ${widget.copyFrom!.name}'
        : '新建分组';
    return FormPage(
      breadcrumbs: [
        CrumbLevel('分组', onTap: _cancel),
        CrumbLevel(title),
      ],
      avatar: const ModelConfigAvatar(),
      onCancel: _cancel,
      onSubmit: _submit,
      submitEnabled: true,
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
                _basicSection(),
                const SizedBox(height: 26),
                _upstreamsSection(),
                const SizedBox(height: 26),
                _strategySection(),
                const SizedBox(height: 26),
                _capabilitiesSection(),
              ],
            ),
          ),
        ),
      ),
    );
  }

  Widget _basicSection() => CollapsibleSection(
    key: const Key('policy-basic-section'),
    icon: Icons.alt_route,
    title: '基本信息',
    subtitle: '分组名称与备注 · 启停由列表卡片控制',
    initiallyExpanded: true,
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        LabeledField(
          label: '分组名称',
          hint: '供下游出口模型引用的内部编排名称',
          child: TextFormField(
            key: const Key('policy-name-field'),
            controller: _name,
            enabled: !_busy,
            decoration: const InputDecoration(
              hintText: '例如 主模型池 / 低成本池',
              border: OutlineInputBorder(),
            ),
            validator: _required,
          ),
        ),
        const SizedBox(height: 20),
        LabeledField(
          label: '备注（可空）',
          child: TextFormField(
            key: const Key('policy-note-field'),
            controller: _note,
            enabled: !_busy,
            minLines: 2,
            maxLines: 4,
            decoration: const InputDecoration(
              hintText: '记录用途、负责人或切换注意事项',
              border: OutlineInputBorder(),
              alignLabelWithHint: true,
            ),
          ),
        ),
      ],
    ),
  );

  Widget _strategySection() => CollapsibleSection(
    key: const Key('policy-strategy-section'),
    icon: Icons.route_outlined,
    title: '调度策略',
    subtitle: '${policyModeLabel(_mode)} · 尝试上限与切换条件',
    initiallyExpanded: true,
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        FormRow2(
          LabeledField(
            label: '调度模式',
            hint: switch (_mode) {
              'failover' => '严格按成员顺序尝试，前一个失败后切换到下一个',
              'round_robin' => '每个新客户端请求轮换起点，请求内重试不再次推进游标',
              'sticky_failover' => '失败切换；上游完整成功后保持为后续首选，恢复后不自动回切',
              _ => '选择候选排序算法；成员数组顺序仍作为稳定的编排顺序保存',
            },
            child: StyledDropdownFormField(
              key: const Key('policy-mode-field'),
              value: _mode,
              options: selectionOrders,
              labelOf: policyModeLabel,
              tooltipOf: policyModeDescription,
              enabled: !_busy,
              decoration: const InputDecoration(border: OutlineInputBorder()),
              onChanged: (value) {
                if (value == null) return;
                _mutate(() => _mode = value);
              },
            ),
          ),
          LabeledField(
            label: '最大尝试次数',
            hint: '整次客户端请求的全局限额（0–32）；0 = 全部有效候选',
            child: TextFormField(
              key: const Key('policy-max-attempts-field'),
              controller: _maxAttempts,
              enabled: !_busy,
              keyboardType: TextInputType.number,
              decoration: const InputDecoration(border: OutlineInputBorder()),
              validator: _validateMaxAttempts,
            ),
          ),
        ),
        const SizedBox(height: 20),
        LabeledField(
          label: '允许切换的条件',
          hint: '默认全选；0 或多次尝试至少选择一项，单次尝试可以为空。未命中的响应按原生状态与 body 返回',
          child: LayoutBuilder(
            builder: (context, constraints) {
              final columns = constraints.maxWidth >= 520
                  ? 3
                  : constraints.maxWidth >= 320
                  ? 2
                  : 1;
              final width =
                  (constraints.maxWidth - 12 * (columns - 1)) / columns;
              return Wrap(
                spacing: 12,
                children: [
                  for (final condition in retryConditions)
                    SizedBox(
                      width: width,
                      child: CheckboxListTile(
                        key: Key('policy-retry-$condition'),
                        value: _retryOn.contains(condition),
                        enabled: !_busy,
                        dense: true,
                        visualDensity: const VisualDensity(vertical: -2),
                        contentPadding: EdgeInsets.zero,
                        controlAffinity: ListTileControlAffinity.leading,
                        title: Text(retryConditionLabel(condition)),
                        onChanged: (selected) {
                          _mutate(() {
                            if (selected ?? false) {
                              _retryOn.add(condition);
                            } else {
                              _retryOn.remove(condition);
                            }
                            _retryError = null;
                          });
                        },
                      ),
                    ),
                ],
              );
            },
          ),
        ),
        if (_retryError != null)
          Padding(
            padding: const EdgeInsets.only(top: 8),
            child: Text(
              _retryError!,
              style: TextStyle(fontSize: 12, color: context.tokens.danger),
            ),
          ),
        ...?_modeSpecificConfiguration(),
        if (_mode == 'rule_based' && _ruleError != null)
          Padding(
            padding: const EdgeInsets.only(top: 8),
            child: Text(
              _ruleError!,
              style: TextStyle(fontSize: 12, color: context.tokens.danger),
            ),
          ),
        const SizedBox(height: 20),
        _memberOrderSection(),
      ],
    ),
  );

  Widget _memberOrderSection() => FormSection(
    key: const Key('policy-member-order-section'),
    title: '拖拽顺序',
    desc: _dragOrder
        ? '${_bindings.length} 个已选成员 · 拖动排序图标，或使用上下按钮'
        : '${_bindings.length} 个已选成员 · 使用上下按钮调整顺序',
    child: _bindings.isEmpty
        ? Container(
            padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 18),
            decoration: BoxDecoration(
              color: context.tokens.bg,
              borderRadius: BorderRadius.circular(10),
              border: Border.all(color: context.tokens.border),
            ),
            child: Text(
              widget.upstreams.isEmpty ? '还没有上游，请先到上游页创建。' : '尚未选择上游。',
              textAlign: TextAlign.center,
              style: TextStyle(fontSize: 12.5, color: context.tokens.faint),
            ),
          )
        : _selectedMembers(),
  );

  List<Widget>? _modeSpecificConfiguration() {
    final sections = <Widget>[
      if (_weighted)
        _modeInfo(
          _isWeightedMode(_mode) ? '成员权重' : '后备成员权重',
          '在下方成员顺序列表逐行设置权重，范围 1–10000；权重只影响当前分组。',
        ),
      if (_mode == 'quota_aware')
        FormSection(
          title: '上游配额',
          desc: '每分钟和每日限额按上游分别设置，0 表示不限制；已耗尽的成员会被排除。',
          child: _memberMetadataSummary(),
        ),
      if (_mode == 'rule_based')
        FormSection(
          title: '规则与未匹配行为',
          desc: '按顺序使用第一条命中规则；规则可筛选上游区域、合规、能力和标签。',
          child: PolicyRuleEditor(
            key: const Key('policy-rule-editor'),
            initialValue: _ruleConfig,
            enabled: !_busy,
            onChanged: (value) {
              _mutate(() {
                _ruleConfig = value;
                _ruleError = null;
              });
            },
          ),
        ),
      if (_usesAffinity) _affinityConfiguration(),
      if (_usesAdaptive) _adaptiveConfiguration(),
      if (_usesCost) _costConfiguration(),
    ];
    if (sections.isEmpty) return null;
    return [
      for (final section in sections) ...[const SizedBox(height: 20), section],
    ];
  }

  Widget _adaptiveConfiguration() => FormSection(
    title: _mode == 'adaptive' ? '自适应参数' : '后备自适应参数',
    desc: '冷启动采样后按预计完成时间排序，并保留周期探索。',
    child: Column(
      children: [
        FormRow2(
          _positiveIntField(
            key: const Key('policy-adaptive-min-samples-field'),
            label: '最少性能样本数',
            controller: _adaptiveMinSamples,
          ),
          _positiveIntField(
            key: const Key('policy-adaptive-explore-every-field'),
            label: '每隔多少次请求探索',
            controller: _adaptiveExploreEvery,
          ),
        ),
        const SizedBox(height: 16),
        _positiveIntField(
          key: const Key('policy-adaptive-output-tokens-field'),
          label: '默认输出 Token 估算',
          controller: _adaptiveOutputTokens,
        ),
      ],
    ),
  );

  Widget _costConfiguration() => FormSection(
    title: _mode == 'cost_first' ? '成本估算' : '后备成本估算',
    desc: '货币代码需与上游定价一致；缓存读取部分按缓存价计算，不重复计普通输入价。',
    child: Column(
      children: [
        FormRow2(
          LabeledField(
            label: '货币代码',
            hint: '留空则接受任意已配置货币',
            child: TextFormField(
              key: const Key('policy-cost-currency-field'),
              controller: _costCurrency,
              enabled: !_busy,
              decoration: const InputDecoration(
                hintText: '例如 USD',
                border: OutlineInputBorder(),
              ),
            ),
          ),
          _positiveIntField(
            key: const Key('policy-cost-output-tokens-field'),
            label: '默认输出 Token 估算',
            controller: _costOutputTokens,
          ),
        ),
        const SizedBox(height: 16),
        _nonNegativeIntField(
          key: const Key('policy-cost-cache-read-tokens-field'),
          label: '默认缓存读取 Token 估算',
          hint: '预计命中的输入 Token 数；0 表示不估算缓存读取，超过输入估算时按输入量封顶',
          controller: _costCacheReadTokens,
        ),
        const SizedBox(height: 14),
        _memberMetadataSummary(),
      ],
    ),
  );

  Widget _affinityConfiguration() => FormSection(
    title: _mode == 'session_affinity' ? '会话键与后备调度' : '后备会话键与调度',
    desc: '按顺序从 Header、Body JSON Pointer 提取会话键；找不到时使用后备模式。',
    child: Column(
      children: [
        FormRow2(
          LabeledField(
            label: '会话 Header',
            hint: '逗号分隔；禁止认证与 Cookie 请求头',
            child: TextFormField(
              key: const Key('policy-affinity-headers-field'),
              controller: _affinityHeaders,
              enabled: !_busy,
              decoration: const InputDecoration(
                hintText: '例如 x-session-id, x-tenant-id',
                border: OutlineInputBorder(),
              ),
              validator: _validateAffinityHeaders,
            ),
          ),
          LabeledField(
            label: 'Body 路径',
            hint: '逗号分隔的 JSON Pointer',
            child: TextFormField(
              key: const Key('policy-affinity-body-paths-field'),
              controller: _affinityBodyPaths,
              enabled: !_busy,
              decoration: const InputDecoration(
                hintText: '例如 /metadata/session, /user/id',
                border: OutlineInputBorder(),
              ),
              validator: _validateAffinityBodyPaths,
            ),
          ),
        ),
        const SizedBox(height: 16),
        LabeledField(
          label: '缺少会话键时的后备模式',
          child: StyledDropdown(
            key: const Key('policy-affinity-fallback-field'),
            value: _affinityFallback,
            options: const [
              'failover',
              'round_robin',
              'random',
              'weighted_random',
              'weighted_round_robin',
              'least_inflight',
              'adaptive',
              'quota_aware',
              'cost_first',
            ],
            labelOf: policyModeLabel,
            tooltipOf: policyModeDescription,
            enabled: !_busy,
            decoration: const InputDecoration(border: OutlineInputBorder()),
            onChanged: (value) {
              if (value == null) return;
              _mutate(() => _affinityFallback = value);
            },
          ),
        ),
      ],
    ),
  );

  Widget _positiveIntField({
    required Key key,
    required String label,
    required TextEditingController controller,
  }) => LabeledField(
    label: label,
    child: TextFormField(
      key: key,
      controller: controller,
      enabled: !_busy,
      keyboardType: TextInputType.number,
      decoration: const InputDecoration(border: OutlineInputBorder()),
      validator: _validatePositiveInt,
    ),
  );

  Widget _nonNegativeIntField({
    required Key key,
    required String label,
    required String hint,
    required TextEditingController controller,
  }) => LabeledField(
    label: label,
    hint: hint,
    child: TextFormField(
      key: key,
      controller: controller,
      enabled: !_busy,
      keyboardType: TextInputType.number,
      decoration: const InputDecoration(border: OutlineInputBorder()),
      validator: _validateNonNegativeInt,
    ),
  );

  Widget _modeInfo(String title, String description) => FormSection(
    title: title,
    desc: description,
    child: const SizedBox.shrink(),
  );

  Widget _memberMetadataSummary() {
    if (_bindings.isEmpty) {
      return Text(
        '尚未选择上游模型；保存启用分组前请先选择成员。',
        style: TextStyle(fontSize: 12, color: context.tokens.faint),
      );
    }
    return Column(
      children: [
        for (final binding in _bindings)
          Container(
            margin: const EdgeInsets.only(bottom: 6),
            padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 9),
            decoration: BoxDecoration(
              color: context.tokens.bg,
              borderRadius: BorderRadius.circular(8),
            ),
            child: Row(
              children: [
                Expanded(
                  child: Text(
                    binding.upstream.name,
                    overflow: TextOverflow.ellipsis,
                    style: const TextStyle(fontSize: 12.5),
                  ),
                ),
                const SizedBox(width: 12),
                Flexible(
                  flex: 2,
                  child: Text(
                    _mode == 'quota_aware'
                        ? _quotaSummary(binding.upstream)
                        : _pricingSummary(binding.upstream),
                    textAlign: TextAlign.right,
                    style: TextStyle(
                      fontSize: 11.5,
                      color: context.tokens.faint,
                    ),
                  ),
                ),
              ],
            ),
          ),
        Align(
          alignment: Alignment.centerLeft,
          child: Text(
            '修改位置：上游管理 → 编辑上游 → 路由元数据',
            style: TextStyle(fontSize: 11.5, color: context.tokens.faint),
          ),
        ),
      ],
    );
  }

  String _quotaSummary(Upstream upstream) {
    final quota = upstream.routing.quota;
    return '${quota.requestsPerMinute} 请求/分 · ${quota.tokensPerMinute} Token/分\n'
        '${quota.requestsPerDay} 请求/日 · ${quota.tokensPerDay} Token/日';
  }

  String _pricingSummary(Upstream upstream) {
    final pricing = upstream.routing.pricing;
    if (pricing.isEmpty) return '未配置价格';
    return '${pricing.currency} · 输入 ${pricing.inputMicrosPerMillion} · 输出 '
        '${pricing.outputMicrosPerMillion} · 缓存 ${pricing.cacheReadMicrosPerMillion} '
        '微单位/百万 Token\n单次请求 ${pricing.requestMicros} 微单位';
  }

  Widget _capabilitiesSection() {
    final members = [for (final binding in _bindings) binding.upstream];
    return CollapsibleSection(
      key: const Key('policy-capabilities-section'),
      icon: Icons.hub_outlined,
      title: '成员原生能力概览',
      subtitle: '${members.length} 个已选成员 · 按协议汇总识图与推理档',
      initiallyExpanded: false,
      child: _CapabilitiesContent(members: members),
    );
  }

  Widget _upstreamsSection() => CollapsibleSection(
    key: const Key('policy-upstreams-section'),
    icon: Icons.dns_outlined,
    title: '上游模型',
    subtitle: '${_bindings.length} 个已选成员 · 只管理上游目录与数量',
    initiallyExpanded: true,
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        LabeledField(
          label: '上游目录',
          hint: '勾选零个或多个上游；同一上游在同一分组中只会出现一次',
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              TextField(
                key: const Key('policy-upstream-search-field'),
                controller: _memberSearch,
                enabled: !_busy,
                onChanged: (value) => setState(() => _memberQuery = value),
                decoration: const InputDecoration(
                  hintText: '搜索名称、真实模型、协议或地址',
                  prefixIcon: Icon(Icons.search, size: 18),
                  border: OutlineInputBorder(),
                ),
              ),
              const SizedBox(height: 10),
              _upstreamCatalog(),
            ],
          ),
        ),
        if (_upstreamsError != null)
          Padding(
            padding: const EdgeInsets.only(top: 8),
            child: Text(
              _upstreamsError!,
              style: TextStyle(fontSize: 12, color: context.tokens.danger),
            ),
          ),
      ],
    ),
  );

  Widget _selectedMembers() {
    if (!_dragOrder) {
      return Column(
        children: [
          for (var index = 0; index < _bindings.length; index++) ...[
            if (index > 0) const SizedBox(height: 8),
            _memberRow(index),
          ],
        ],
      );
    }
    return ReorderableListView.builder(
      shrinkWrap: true,
      physics: const NeverScrollableScrollPhysics(),
      buildDefaultDragHandles: false,
      itemCount: _bindings.length,
      onReorderItem: _reorder,
      itemBuilder: (context, index) => KeyedSubtree(
        key: Key('policy-member-reorder-${_bindings[index].upstreamId}'),
        child: Padding(
          padding: EdgeInsets.only(
            bottom: index + 1 == _bindings.length ? 0 : 8,
          ),
          child: _memberRow(index, draggable: true),
        ),
      ),
    );
  }

  Widget _upstreamCatalog() {
    final visible = _visibleUpstreams;
    if (widget.upstreams.isEmpty) {
      return Text(
        '上游目录为空。分组可以保存为禁用状态，启用前必须先创建并选择上游。',
        style: TextStyle(fontSize: 12, color: context.tokens.faint),
      );
    }
    if (visible.isEmpty) {
      return Text('没有匹配的上游。', style: TextStyle(color: context.tokens.faint));
    }
    return Material(
      color: context.tokens.bg,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(10),
        side: BorderSide(color: context.tokens.border),
      ),
      clipBehavior: Clip.antiAlias,
      child: ConstrainedBox(
        key: const Key('policy-upstream-catalog-list'),
        constraints: const BoxConstraints(maxHeight: 240),
        child: GridView.builder(
          shrinkWrap: true,
          padding: const EdgeInsets.all(8),
          gridDelegate: const SliverGridDelegateWithFixedCrossAxisCount(
            crossAxisCount: 3,
            crossAxisSpacing: 8,
            mainAxisSpacing: 8,
            mainAxisExtent: 104,
          ),
          itemCount: visible.length,
          itemBuilder: (context, index) {
            final upstream = visible[index];
            final selected = _bindings.any(
              (binding) => binding.upstreamId == upstream.id,
            );
            return _upstreamCatalogTile(upstream, selected);
          },
        ),
      ),
    );
  }

  Widget _upstreamCatalogTile(Upstream upstream, bool selected) {
    final t = context.tokens;
    return Material(
      color: selected ? t.primarySoft : t.surface,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(9),
        side: BorderSide(color: selected ? t.primary : t.border),
      ),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        key: Key('policy-upstream-card-${upstream.id}'),
        onTap: _busy ? null : () => _setSelected(upstream, !selected),
        child: Padding(
          padding: const EdgeInsets.all(10),
          child: Column(
            mainAxisAlignment: MainAxisAlignment.center,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Row(
                children: [
                  SizedBox(
                    width: 18,
                    height: 24,
                    child: IgnorePointer(
                      child: Checkbox(
                        key: Key('policy-upstream-option-${upstream.id}'),
                        value: selected,
                        onChanged: _busy
                            ? null
                            : (value) => _setSelected(upstream, value ?? false),
                        activeColor: t.primary,
                        visualDensity: const VisualDensity(
                          horizontal: -4,
                          vertical: -4,
                        ),
                        materialTapTargetSize: MaterialTapTargetSize.shrinkWrap,
                        shape: RoundedRectangleBorder(
                          borderRadius: BorderRadius.circular(4),
                        ),
                      ),
                    ),
                  ),
                  const SizedBox(width: 4),
                  UpstreamAvatar(logo: upstream.logo, size: 24),
                  const SizedBox(width: 6),
                  Expanded(
                    child: Text(
                      upstream.name,
                      key: Key('policy-upstream-name-${upstream.id}'),
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        fontSize: 12.5,
                        fontWeight: FontWeight.w600,
                        color: t.ink,
                      ),
                    ),
                  ),
                  if (!upstream.enabled)
                    Tooltip(
                      message: '上游全局已禁用',
                      child: Icon(
                        Icons.pause_circle_outline,
                        size: 15,
                        color: t.faint,
                      ),
                    ),
                ],
              ),
              const SizedBox(height: 5),
              Text(
                protocolLabel(upstream.protocol),
                overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 10.5, color: t.primaryInk),
              ),
              const SizedBox(height: 2),
              Text(
                upstream.nativeModel,
                key: Key('policy-upstream-native-${upstream.id}'),
                overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 11.5, color: t.faint),
              ),
              const SizedBox(height: 2),
              Tooltip(
                message: upstream.baseUrl,
                child: Text(
                  upstream.baseUrl,
                  key: Key('policy-upstream-url-${upstream.id}'),
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 10.5, color: t.faint),
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }

  Widget _memberRow(int index, {bool draggable = false}) {
    final binding = _bindings[index];
    final upstream = binding.upstream;
    final t = context.tokens;
    final row = Container(
      key: Key('policy-member-${binding.upstreamId}'),
      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
      decoration: BoxDecoration(
        color: t.surface,
        borderRadius: BorderRadius.circular(12),
        border: Border.all(color: t.border),
      ),
      child: Row(
        children: [
          if (draggable)
            Padding(
              padding: const EdgeInsets.only(right: 4),
              child: Icon(
                Icons.drag_indicator,
                key: Key('policy-member-drag-icon-${binding.upstreamId}'),
                size: 19,
                color: t.faint,
              ),
            ),
          SizedBox(
            width: 26,
            child: Text(
              '${index + 1}',
              textAlign: TextAlign.center,
              style: TextStyle(fontSize: 12.5, color: t.faint),
            ),
          ),
          const SizedBox(width: 8),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  upstream.name,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    fontSize: 13.5,
                    fontWeight: FontWeight.w600,
                    color: t.ink,
                  ),
                ),
                const SizedBox(height: 3),
                Text(
                  '${protocolLabel(upstream.protocol)} · ${upstream.nativeModel}${upstream.enabled ? '' : ' · 上游全局已禁用'}',
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 11.5, color: t.faint),
                ),
              ],
            ),
          ),
          if (_weighted) ...[
            const SizedBox(width: 8),
            SizedBox(
              width: 92,
              child: TextFormField(
                key: Key('policy-member-weight-${binding.upstreamId}'),
                controller: _weightControllers[binding.upstreamId],
                enabled: !_busy,
                keyboardType: TextInputType.number,
                decoration: const InputDecoration(
                  labelText: '权重',
                  border: OutlineInputBorder(),
                  isDense: true,
                ),
                validator: _validateWeight,
                onChanged: (value) {
                  final weight = int.tryParse(value.trim());
                  if (weight != null && weight >= 1 && weight <= 10000) {
                    _bindings[index] = binding.copyWith(weight: weight);
                  }
                },
              ),
            ),
          ],
          const SizedBox(width: 6),
          Switch(
            key: Key('policy-member-toggle-${binding.upstreamId}'),
            value: binding.enabled,
            onChanged: _busy
                ? null
                : (_) => _mutate(
                    () => _bindings[index] = binding.copyWith(
                      enabled: !binding.enabled,
                    ),
                  ),
          ),
          IconButton(
            key: Key('policy-member-up-${binding.upstreamId}'),
            tooltip: '上移 ${upstream.name}',
            visualDensity: VisualDensity.compact,
            splashRadius: 18,
            onPressed: _busy || index == 0 ? null : () => _move(index, -1),
            icon: const Icon(Icons.arrow_upward, size: 18),
          ),
          IconButton(
            key: Key('policy-member-down-${binding.upstreamId}'),
            tooltip: '下移 ${upstream.name}',
            visualDensity: VisualDensity.compact,
            splashRadius: 18,
            onPressed: _busy || index == _bindings.length - 1
                ? null
                : () => _move(index, 1),
            icon: const Icon(Icons.arrow_downward, size: 18),
          ),
          IconButton(
            key: Key('policy-member-remove-${binding.upstreamId}'),
            tooltip: '移除 ${upstream.name}',
            visualDensity: VisualDensity.compact,
            splashRadius: 18,
            onPressed: _busy
                ? null
                : () => _mutate(() => _bindings.removeAt(index)),
            icon: Icon(Icons.remove_circle_outline, size: 18, color: t.danger),
          ),
        ],
      ),
    );
    if (!draggable) return row;
    return ReorderableDragStartListener(
      key: Key('policy-member-drag-${binding.upstreamId}'),
      index: index,
      child: MouseRegion(cursor: SystemMouseCursors.grab, child: row),
    );
  }
}

class _CapabilitiesContent extends StatelessWidget {
  const _CapabilitiesContent({required this.members});

  static const explanation =
      '混合组可保存；带显式图片或档位的请求只调度到满足条件的成员，未指定需求仍按分组策略选择。';

  final List<Upstream> members;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final grouped = <String, List<Upstream>>{};
    for (final member in members) {
      grouped.putIfAbsent(member.protocol, () => []).add(member);
    }
    final orderedProtocols = [
      for (final protocol in protocols)
        if (grouped.containsKey(protocol)) protocol,
      ...grouped.keys
          .where((protocol) => !protocols.contains(protocol))
          .toList()
        ..sort(),
    ];

    return Column(
      key: const Key('policy-capabilities-overview'),
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        if (members.isEmpty)
          Text(
            '尚未选择成员；勾选上游后按协议汇总识图与推理档。',
            style: TextStyle(fontSize: 12, color: t.faint),
          )
        else
          ConstrainedBox(
            constraints: const BoxConstraints(maxHeight: 180),
            child: SingleChildScrollView(
              child: LayoutBuilder(
                builder: (context, constraints) {
                  final twoColumns =
                      constraints.maxWidth.isFinite &&
                      constraints.maxWidth >= 680;
                  final width = twoColumns
                      ? (constraints.maxWidth - 8) / 2
                      : constraints.maxWidth;
                  return Wrap(
                    spacing: 8,
                    runSpacing: 8,
                    children: [
                      for (final protocol in orderedProtocols)
                        SizedBox(
                          width: width.isFinite && width > 0 ? width : null,
                          child: _protocolBox(
                            context,
                            protocol,
                            grouped[protocol]!,
                          ),
                        ),
                    ],
                  );
                },
              ),
            ),
          ),
        const SizedBox(height: 8),
        Text(
          explanation,
          key: const Key('policy-capabilities-note'),
          style: TextStyle(fontSize: 11.5, height: 1.4, color: t.dim),
        ),
      ],
    );
  }

  Widget _protocolBox(
    BuildContext context,
    String protocol,
    List<Upstream> protocolMembers,
  ) {
    final t = context.tokens;
    final summary = _ProtocolCapabilitySummary.of(protocol, protocolMembers);
    return Container(
      key: Key('policy-cap-protocol-$protocol'),
      padding: const EdgeInsets.all(10),
      decoration: BoxDecoration(
        color: t.bg,
        borderRadius: BorderRadius.circular(8),
        border: Border.all(color: t.border),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Expanded(
                child: Text(
                  protocolLabel(protocol),
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    fontSize: 12,
                    fontWeight: FontWeight.w600,
                    color: t.ink,
                  ),
                ),
              ),
              if (summary.mixed) ...[
                const SizedBox(width: 4),
                _tag('mixed', t.warn, t.warn.withValues(alpha: .12)),
              ],
              if (summary.unknown) ...[
                const SizedBox(width: 4),
                _tag('unknown', t.faint, t.surface),
              ],
            ],
          ),
          const SizedBox(height: 6),
          Text(
            'common 识图：${summary.visionLabel}（${summary.visionCommon}）· 支持 '
            '${summary.visionSupported}/${summary.count}',
            key: Key('policy-cap-vision-$protocol'),
            style: TextStyle(fontSize: 11.5, color: t.ink),
          ),
          const SizedBox(height: 2),
          Text(
            '原生档位：${summary.levelsText}',
            style: TextStyle(fontSize: 11.5, color: t.dim),
          ),
          const SizedBox(height: 2),
          Text(
            '映射档名：${summary.effortNamesText}',
            style: TextStyle(fontSize: 11.5, color: t.dim),
          ),
          const SizedBox(height: 2),
          Text(
            '关闭思考：${_shortTri(summary.offCommon)} · '
            '预算推理：${_shortTri(summary.budgetCommon)}',
            style: TextStyle(fontSize: 11.5, color: t.dim),
          ),
          const SizedBox(height: 2),
          Text(
            'profiles：${summary.profiles.length} 种成员能力组合（去重，不取并集）',
            key: Key('policy-cap-profiles-$protocol'),
            style: TextStyle(fontSize: 11, color: t.faint),
          ),
          if (summary.profiles.isNotEmpty) ...[
            const SizedBox(height: 2),
            Text(
              summary.profilePreview,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(fontSize: 10.5, color: t.faint),
            ),
          ],
        ],
      ),
    );
  }

  Widget _tag(String label, Color foreground, Color background) => Container(
    padding: const EdgeInsets.symmetric(horizontal: 5, vertical: 1),
    decoration: BoxDecoration(
      color: background,
      borderRadius: BorderRadius.circular(4),
    ),
    child: Text(
      label,
      style: TextStyle(
        fontSize: 10,
        fontWeight: FontWeight.w600,
        color: foreground,
      ),
    ),
  );
}

String _shortTri(String value) => switch (value) {
  triSupported => '支持',
  triUnsupported => '不支持',
  'mixed' => 'mixed',
  _ => 'unknown',
};

String _commonTri(Iterable<String> values) {
  final set = values.toSet();
  if (set.isEmpty) return triUnknown;
  if (set.length == 1) return set.first;
  if (set.contains(triUnknown)) return triUnknown;
  return 'mixed';
}

List<String> _sortedUnique(Iterable<String> values) {
  final result = {
    for (final value in values)
      if (value.trim().isNotEmpty) value.trim(),
  }.toList();
  result.sort();
  return result;
}

List<String> _intersectSorted(Iterable<List<String>> sets) {
  final list = sets.toList();
  if (list.isEmpty) return const [];
  var common = _sortedUnique(list.first).toSet();
  for (final values in list.skip(1)) {
    common = common.intersection(values.toSet());
  }
  return common.toList()..sort();
}

class _ProtocolCapabilitySummary {
  _ProtocolCapabilitySummary({
    required this.count,
    required this.visionCommon,
    required this.visionLabel,
    required this.visionSupported,
    required this.mixed,
    required this.unknown,
    required this.levelsText,
    required this.effortNamesText,
    required this.offCommon,
    required this.budgetCommon,
    required this.profiles,
    required this.profilePreview,
  });

  factory _ProtocolCapabilitySummary.of(
    String protocol,
    List<Upstream> members,
  ) {
    final visions = [for (final member in members) member.capabilities.vision];
    final visionCommon = _commonTri(visions);
    final visionSet = visions.toSet();
    final visionLabel = switch (visionCommon) {
      triSupported => '全支持',
      triUnsupported => '无支持',
      'mixed' => '部分支持',
      _ => '未知',
    };

    final allLevelsKnown = members.every(
      (member) => member.capabilities.reasoning.levelsKnown,
    );
    final commonLevels = allLevelsKnown
        ? _intersectSorted([
            for (final member in members)
              member.capabilities.reasoning.levels ?? const <String>[],
          ])
        : const <String>[];
    final levelsText = !allLevelsKnown
        ? '未全员明确（levels_known=false）'
        : commonLevels.isEmpty
        ? '[]（无共同原生档）'
        : '[${commonLevels.join(', ')}]';

    final allEffortsClosed = members.every(
      (member) => member.efforts.isNotEmpty,
    );
    final commonEffortNames = allEffortsClosed
        ? _intersectSorted([
            for (final member in members)
              [for (final entry in member.efforts) entry.name],
          ])
        : const <String>[];
    final effortNamesText = !allEffortsClosed
        ? '非全员映射闭集'
        : commonEffortNames.isEmpty
        ? '[]（无共同映射档名）'
        : '[${commonEffortNames.join(', ')}]';

    final offCommon = _commonTri([
      for (final member in members) member.capabilities.reasoning.supportsOff,
    ]);
    final budgetCommon = _commonTri([
      for (final member in members)
        member.capabilities.reasoning.supportsBudget,
    ]);

    // profiles 由真实成员元组去重排序得到，绝不做 vision × effort 笛卡尔积，
    // 也不写入上游 ID、名称、native_model、URL 或密钥。
    final profileLabels = <String, String>{};
    for (final member in members) {
      final cap = member.capabilities;
      final reasoning = cap.reasoning;
      final levels = reasoning.levelsKnown
          ? _sortedUnique(reasoning.levels ?? const <String>[])
          : <String>[];
      final effortNames = member.efforts.isNotEmpty
          ? _sortedUnique([for (final entry in member.efforts) entry.name])
          : <String>[];
      final tuple = <String, dynamic>{
        'effort_names': effortNames,
        'effort_names_known': member.efforts.isNotEmpty,
        'levels': levels,
        'levels_known': reasoning.levelsKnown,
        'supports_budget': reasoning.supportsBudget,
        'supports_off': reasoning.supportsOff,
        'vision': cap.vision,
      };
      final key = jsonEncode(tuple);
      final levelsLabel = reasoning.levelsKnown
          ? (levels.isEmpty ? '[]' : '[${levels.join('/')}]')
          : '未知档位';
      profileLabels.putIfAbsent(
        key,
        () =>
            'vision=${cap.vision}, levels=$levelsLabel, '
            'off=${reasoning.supportsOff}, budget=${reasoning.supportsBudget}',
      );
    }
    final sortedKeys = profileLabels.keys.toList()..sort();
    final profiles = [for (final key in sortedKeys) profileLabels[key]!];

    final hasUnknown =
        visionSet.contains(triUnknown) ||
        offCommon == triUnknown ||
        budgetCommon == triUnknown ||
        !allLevelsKnown;
    final hasMixed =
        visionSet.length > 1 ||
        offCommon == 'mixed' ||
        budgetCommon == 'mixed' ||
        profiles.length > 1;

    return _ProtocolCapabilitySummary(
      count: members.length,
      visionCommon: visionCommon,
      visionLabel: visionLabel,
      visionSupported: visions.where((value) => value == triSupported).length,
      mixed: hasMixed,
      unknown: hasUnknown,
      levelsText: levelsText,
      effortNamesText: effortNamesText,
      offCommon: offCommon,
      budgetCommon: budgetCommon,
      profiles: profiles,
      profilePreview: profiles.length <= 2
          ? profiles.join('；')
          : '${profiles.take(2).join('；')}；… 另 ${profiles.length - 2} 种组合',
    );
  }

  final int count;
  final String visionCommon;
  final String visionLabel;
  final int visionSupported;
  final bool mixed;
  final bool unknown;
  final String levelsText;
  final String effortNamesText;
  final String offCommon;
  final String budgetCommon;
  final List<String> profiles;
  final String profilePreview;
}
