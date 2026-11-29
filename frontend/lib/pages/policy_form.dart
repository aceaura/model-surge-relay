import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/collapsible_section.dart';
import '../ui/draft_guard.dart';
import '../ui/feedback.dart';
import '../ui/form_page.dart';
import '../ui/json_field.dart';
import '../ui/styled_dropdown.dart';

String policyModeLabel(String mode) => switch (mode) {
  'failover' => '故障转移',
  'round_robin' => '轮询',
  'custom' => '自定义',
  _ => mode,
};

String retryConditionLabel(String condition) => switch (condition) {
  'transport' => '传输错误',
  'status_401' => 'HTTP 401',
  'status_403' => 'HTTP 403',
  'status_408' => 'HTTP 408',
  'status_429' => 'HTTP 429',
  'status_5xx' => 'HTTP 5xx',
  _ => condition,
};

/// 策略的内联整页聚合编辑器。
///
/// 表单不单独写成员绑定：底部动作条把 Policy 本体、调度参数和有序成员
/// 一次交给 POST/PUT。启停不在表单中修改，创建默认启用，编辑与拷贝沿用
/// 来源值；卡片开关是已保存策略的启停入口。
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
    text: '${_source?.custom?.maxAttempts ?? 3}',
  );
  late final TextEditingController _adaptive = TextEditingController(
    text: prettyJson(_source?.custom?.adaptive?.toJson()),
  );
  late final TextEditingController _affinity = TextEditingController(
    text: prettyJson(_source?.custom?.affinity?.toJson()),
  );
  late final TextEditingController _cost = TextEditingController(
    text: prettyJson(_source?.custom?.cost?.toJson()),
  );
  late final TextEditingController _rule = TextEditingController(
    text: prettyJson(_source?.custom?.rule?.toJson()),
  );
  final _memberSearch = TextEditingController();

  late final bool _enabled = _source?.enabled ?? true;
  late String _mode = _source?.mode ?? 'failover';
  late String _customOrder = selectionOrders.contains(_source?.custom?.order)
      ? _source!.custom!.order
      : 'failover';
  late final Set<String> _retryOn = {
    ...(_source?.custom?.retryOn ?? retryConditions),
  };
  late final List<PolicyUpstreamBinding> _bindings = _initialBindings();
  final _weightControllers = <String, TextEditingController>{};
  final _advancedValid = <String, bool>{
    'adaptive': true,
    'affinity': true,
    'cost': true,
    'rule': true,
  };

  String _memberQuery = '';
  String? _upstreamsError;
  String? _retryError;
  bool _dirty = false;
  bool _busy = false;

  bool get _weighted =>
      _mode == 'custom' &&
      const {'weighted_random', 'weighted_round_robin'}.contains(_customOrder);

  String? get _advancedName => switch (_customOrder) {
    'adaptive' => 'adaptive',
    'session_affinity' => 'affinity',
    'cost_first' => 'cost',
    'rule_based' => 'rule',
    _ => null,
  };

  bool get _currentAdvancedValid =>
      _mode != 'custom' ||
      _advancedName == null ||
      _advancedValid[_advancedName] == true;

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
      _adaptive,
      _affinity,
      _cost,
      _rule,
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
      _adaptive,
      _affinity,
      _cost,
      _rule,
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
    final initial = (_source?.custom?.retryOn ?? retryConditions).toSet();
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

  bool _computeDirty() =>
      _name.text.trim() != _initialName ||
      _note.text.trim() != (_source?.note ?? '') ||
      _mode != (_source?.mode ?? 'failover') ||
      _customOrder != (_source?.custom?.order ?? 'failover') ||
      _maxAttempts.text != '${_source?.custom?.maxAttempts ?? 3}' ||
      _adaptive.text != prettyJson(_source?.custom?.adaptive?.toJson()) ||
      _affinity.text != prettyJson(_source?.custom?.affinity?.toJson()) ||
      _cost.text != prettyJson(_source?.custom?.cost?.toJson()) ||
      _rule.text != prettyJson(_source?.custom?.rule?.toJson()) ||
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
      value == null || value.trim().isEmpty ? '策略名称不能为空' : null;

  String? _validateMaxAttempts(String? value) {
    final attempts = int.tryParse((value ?? '').trim());
    if (attempts == null || attempts < 1 || attempts > 32) {
      return '尝试次数必须是 1 至 32 的整数';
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

  Future<void> _cancel() async {
    if (_busy) return;
    if (_dirty && !await confirmDiscard(context, action: '取消编辑')) return;
    if (mounted) widget.onDone(false);
  }

  Future<void> _submit() async {
    if (_busy || !(_formKey.currentState?.validate() ?? false)) return;
    final upstreamsError = _enabled && _bindings.isEmpty
        ? '启用策略至少需要一个上游成员'
        : null;
    final retryError =
        _mode == 'custom' &&
            (int.tryParse(_maxAttempts.text.trim()) ?? 0) > 1 &&
            _retryOn.isEmpty
        ? '多次尝试至少需要选择一个切换条件'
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

    if (!_currentAdvancedValid) return;
    Map<String, dynamic>? advancedJson;
    if (_mode == 'custom' && _advancedName != null) {
      final controller = switch (_advancedName!) {
        'adaptive' => _adaptive,
        'affinity' => _affinity,
        'cost' => _cost,
        _ => _rule,
      };
      if (controller.text.trim().isNotEmpty) {
        final (parsed, error) = parseJsonObject(controller.text);
        if (error != null) return;
        advancedJson = parsed;
      }
    }

    final draft = PolicyDraft(
      id: widget.editing?.id ?? '',
      name: _name.text.trim(),
      note: _note.text.trim(),
      enabled: _enabled,
      mode: _mode,
      custom: _mode == 'custom'
          ? CustomStrategy(
              order: _customOrder,
              maxAttempts: int.parse(_maxAttempts.text.trim()),
              retryOn: [
                for (final condition in retryConditions)
                  if (_retryOn.contains(condition)) condition,
              ],
              adaptive: _customOrder == 'adaptive' && advancedJson != null
                  ? AdaptiveConfig.fromJson(advancedJson)
                  : null,
              affinity:
                  _customOrder == 'session_affinity' && advancedJson != null
                  ? AffinityConfig.fromJson(advancedJson)
                  : null,
              cost: _customOrder == 'cost_first' && advancedJson != null
                  ? CostConfig.fromJson(advancedJson)
                  : null,
              rule: _customOrder == 'rule_based' && advancedJson != null
                  ? RuleConfig.fromJson(advancedJson)
                  : null,
            )
          : null,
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
      // 不重建表单、不回填旧服务端数据，控制器、顺序与 custom 草稿全部保留。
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
      if (index >= 0) return; // 复选目录与初始化都保证同一策略内不重复。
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
        : '新建策略';
    return FormPage(
      breadcrumbs: [
        CrumbLevel('策略', onTap: _cancel),
        CrumbLevel(title),
      ],
      avatar: const ModelConfigAvatar(),
      onCancel: _cancel,
      onSubmit: _submit,
      submitEnabled: _currentAdvancedValid,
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
                _strategySection(),
                const SizedBox(height: 26),
                _upstreamsSection(),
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
    subtitle: '策略名称与备注 · 启停由列表卡片控制',
    initiallyExpanded: true,
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        LabeledField(
          label: '策略名称',
          hint: '供下游出口模型引用的内部编排名称',
          child: TextFormField(
            key: const Key('policy-name-field'),
            controller: _name,
            autofocus: true,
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
    subtitle: _mode == 'custom'
        ? '自定义 · 顺序、尝试上限与切换条件'
        : '${policyModeLabel(_mode)} · 使用默认切换条件与全部可用成员',
    initiallyExpanded: true,
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        LabeledField(
          label: '调度模式',
          hint: switch (_mode) {
            'failover' => '严格按成员顺序尝试，前一个失败后切换到下一个',
            'round_robin' => '每个新客户端请求轮换起点，请求内重试不再次推进游标',
            _ => '结构化组合顺序、全局尝试上限与允许切换的错误',
          },
          child: StyledDropdownFormField(
            key: const Key('policy-mode-field'),
            value: _mode,
            options: policyModes,
            labelOf: policyModeLabel,
            enabled: !_busy,
            decoration: const InputDecoration(border: OutlineInputBorder()),
            onChanged: (value) {
              if (value == null) return;
              _mutate(() => _mode = value);
            },
          ),
        ),
        if (_mode == 'custom') ...[
          const SizedBox(height: 20),
          FormRow2(
            LabeledField(
              label: '成员顺序',
              child: StyledDropdownFormField(
                key: const Key('policy-custom-order-field'),
                value: _customOrder,
                options: selectionOrders,
                labelOf: selectionOrderLabel,
                enabled: !_busy,
                decoration: const InputDecoration(border: OutlineInputBorder()),
                onChanged: (value) {
                  if (value == null) return;
                  _mutate(() => _customOrder = value);
                },
              ),
            ),
            LabeledField(
              label: '最大尝试次数',
              hint: '整次客户端请求的全局限额（1–32）',
              child: TextFormField(
                key: const Key('policy-custom-max-attempts-field'),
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
            hint: '未命中的上游响应按原生状态与 body 返回，不再尝试其他成员',
            child: LayoutBuilder(
              builder: (context, constraints) {
                final width = constraints.maxWidth >= 520
                    ? (constraints.maxWidth - 12) / 2
                    : constraints.maxWidth;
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
                          contentPadding: EdgeInsets.zero,
                          controlAffinity: ListTileControlAffinity.leading,
                          title: Text(retryConditionLabel(condition)),
                          subtitle: Text(condition),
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
          if (_customOrder == 'adaptive') ...[
            const SizedBox(height: 20),
            _advancedEditor(
              name: 'adaptive',
              controller: _adaptive,
              label: 'adaptive JSON（可选）',
              helper: '缺省值：min_samples=3、explore_every=16、default_output_tokens=1024',
            ),
          ],
          if (_customOrder == 'session_affinity') ...[
            const SizedBox(height: 20),
            _advancedEditor(
              name: 'affinity',
              controller: _affinity,
              label: 'affinity JSON（可选）',
              helper: '配置 headers、body_paths 与 fallback；fallback 缺省为 failover',
            ),
          ],
          if (_customOrder == 'cost_first') ...[
            const SizedBox(height: 20),
            _advancedEditor(
              name: 'cost',
              controller: _cost,
              label: 'cost JSON（可选）',
              helper: '配置 currency 与 default_output_tokens，用于候选成本估算',
            ),
          ],
          if (_customOrder == 'rule_based') ...[
            const SizedBox(height: 20),
            _advancedEditor(
              name: 'rule',
              controller: _rule,
              label: 'rule JSON（可选）',
              helper: '配置 rules、unmatched（reject/all）与 fallback_order；规则条件与过滤条件保持后端 JSON 结构',
            ),
          ],
        ],
      ],
    ),
  );

  Widget _advancedEditor({
    required String name,
    required TextEditingController controller,
    required String label,
    required String helper,
  }) => LabeledField(
    label: '高级调度配置',
    hint: '只随当前 order 提交；切换到其他顺序会保留草稿但不会发送此配置',
    child: JsonField(
      key: Key('policy-custom-$name-field'),
      label: label,
      helper: helper,
      controller: controller,
      minLines: 4,
      maxLines: 10,
      onValidityChanged: (valid) {
        _advancedValid[name] = valid;
        if (mounted) setState(() {});
      },
    ),
  );

  Widget _upstreamsSection() => CollapsibleSection(
    key: const Key('policy-upstreams-section'),
    icon: Icons.dns_outlined,
    title: '上游成员',
    subtitle: '${_bindings.length} 个已选成员 · 数组顺序即故障转移顺序',
    initiallyExpanded: true,
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        LabeledField(
          label: '上游目录',
          hint: '勾选零个或多个上游；同一上游在同一策略中只会出现一次',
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
        const SizedBox(height: 22),
        Text(
          '已选成员（按顺序执行）',
          style: TextStyle(
            fontSize: 13.5,
            fontWeight: FontWeight.w600,
            color: context.tokens.ink,
          ),
        ),
        const SizedBox(height: 4),
        Text(
          '使用上下按钮排序；成员启停只影响当前策略，不修改上游全局状态。',
          style: TextStyle(fontSize: 12, color: context.tokens.faint),
        ),
        const SizedBox(height: 10),
        if (_bindings.isEmpty)
          Container(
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
        else
          for (var index = 0; index < _bindings.length; index++) ...[
            if (index > 0) const SizedBox(height: 8),
            _memberRow(index),
          ],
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

  Widget _upstreamCatalog() {
    final visible = _visibleUpstreams;
    if (widget.upstreams.isEmpty) {
      return Text(
        '上游目录为空。策略可以保存为禁用状态，启用前必须先创建并选择上游。',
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
      child: SizedBox(
        height: 240,
        child: ListView.separated(
          padding: const EdgeInsets.symmetric(vertical: 4),
          itemCount: visible.length,
          separatorBuilder: (_, _) => Divider(
            height: 1,
            indent: 12,
            endIndent: 12,
            color: context.tokens.border,
          ),
          itemBuilder: (context, index) {
            final upstream = visible[index];
            final selected = _bindings.any(
              (binding) => binding.upstreamId == upstream.id,
            );
            return CheckboxListTile(
              key: Key('policy-upstream-option-${upstream.id}'),
              value: selected,
              enabled: !_busy,
              controlAffinity: ListTileControlAffinity.leading,
              title: Text(
                upstream.name,
                overflow: TextOverflow.ellipsis,
                style: const TextStyle(
                  fontSize: 13.5,
                  fontWeight: FontWeight.w600,
                ),
              ),
              subtitle: Text(
                '${protocolLabel(upstream.protocol)} · ${upstream.nativeModel}\n${upstream.baseUrl}',
                maxLines: 2,
                overflow: TextOverflow.ellipsis,
                style: const TextStyle(fontSize: 11.5),
              ),
              secondary: upstream.enabled
                  ? null
                  : Tooltip(
                      message: '上游全局已禁用',
                      child: Icon(
                        Icons.pause_circle_outline,
                        color: context.tokens.faint,
                      ),
                    ),
              onChanged: (value) => _setSelected(upstream, value ?? false),
            );
          },
        ),
      ),
    );
  }

  Widget _memberRow(int index) {
    final binding = _bindings[index];
    final upstream = binding.upstream;
    final t = context.tokens;
    return Container(
      key: Key('policy-member-${binding.upstreamId}'),
      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
      decoration: BoxDecoration(
        color: t.surface,
        borderRadius: BorderRadius.circular(12),
        border: Border.all(color: t.border),
      ),
      child: Row(
        children: [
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
  }
}
