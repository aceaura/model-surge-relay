import 'dart:convert';

import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/collapsible_section.dart';
import '../ui/draft_guard.dart';
import '../ui/feedback.dart';
import '../ui/form_page.dart';
import '../ui/json_field.dart';
import '../ui/policy_reason_labels.dart';
import '../ui/styled_dropdown.dart';
import '../ui/summary_band.dart';
import '../ui/upstream_avatar.dart';
import 'dry_run_panel.dart';
import 'policy_rule_editor.dart';
import 'policy_templates.dart';

int _costOutputEstimate(int? value) =>
    value == null || value == 0 ? 1024 : value;

String retryConditionLabel(String condition) => switch (condition) {
  'transport' => '传输错误',
  'status_401' => 'HTTP 401',
  'status_403' => 'HTTP 403',
  'status_408' => 'HTTP 408',
  'status_429' => 'HTTP 429',
  'status_5xx' => 'HTTP 5xx',
  'status_402' => 'HTTP 402（欠费）',
  'status_409' => 'HTTP 409（冲突）',
  'status_404' => 'HTTP 404（未找到）',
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
    this.onRolledBack,
    this.initialUpstreams,
  }) : assert(editing == null || copyFrom == null),
       assert(initialUpstreams == null || editing != null);

  final ApiClient client;
  final List<Upstream> upstreams;
  final ValueChanged<bool> onDone;
  final Policy? editing;
  final Policy? copyFrom;
  final List<PolicyUpstreamBinding>? initialUpstreams;
  final ValueChanged<bool>? onDirtyChanged;
  final ValueChanged<bool>? onBusyChanged;
  final void Function(Policy fresh, int revision)? onRolledBack;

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
  static const _retryPolicyCategories = [
    'rate_limit',
    'auth',
    'server_error',
    'transport',
    'timeout',
  ];

  late final TextEditingController _retryBackoff = TextEditingController(
    text: '${_source?.config?.retryBackoffMs ?? 0}',
  );
  late final TextEditingController _retryStatusRanges = TextEditingController(
    text: _source?.config?.retryStatusRanges ?? '',
  );
  late final TextEditingController _billingCooldown = TextEditingController(
    text: '${_source?.config?.retryPolicy?.billingCooldownSeconds ?? 1800}',
  );
  late final TextEditingController _rateLimitCooldown = TextEditingController(
    text: '${_source?.config?.retryPolicy?.rateLimitCooldownSeconds ?? 0}',
  );
  late bool _allowSecondPass =
      _source?.config?.retryPolicy?.allowSecondPass ?? true;
  late bool _retryPolicyEnabled = _source?.config?.retryPolicy != null;
  late bool _respectRetryAfter =
      _source?.config?.retryPolicy?.respectRetryAfter ?? true;
  late bool _exponentialBackoff = _source?.config?.retryPolicy?.backoff != null;
  late final TextEditingController _maxRetryWait = TextEditingController(
    text: '${_source?.config?.retryPolicy?.maxWaitMs ?? 5000}',
  );
  late final Map<String, TextEditingController> _conditionLimitControllers = {
    for (final category in _retryPolicyCategories)
      category: TextEditingController(
        text:
            _source?.config?.retryPolicy?.perConditionMaxRetries[category] ==
                null
            ? ''
            : '${_source!.config!.retryPolicy!.perConditionMaxRetries[category]}',
      ),
  };
  late final TextEditingController _backoffInitialMs = TextEditingController(
    text: '${_source?.config?.retryPolicy?.backoff?.initialMs ?? 200}',
  );
  late final TextEditingController _backoffMaxMs = TextEditingController(
    text: '${_source?.config?.retryPolicy?.backoff?.maxMs ?? 5000}',
  );
  late final TextEditingController _backoffMultiplier = TextEditingController(
    text: '${_source?.config?.retryPolicy?.backoff?.multiplier ?? 2}',
  );
  late final TextEditingController _backoffJitterRatio = TextEditingController(
    text: '${_source?.config?.retryPolicy?.backoff?.jitterRatio ?? 0}',
  );
  late final TextEditingController _adaptiveHalfLife = TextEditingController(
    text: '${_source?.config?.adaptive?.halfLifeSeconds ?? 300}',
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
  late final TextEditingController _adaptivePerformanceMargin =
      TextEditingController(
        text: '${_source?.config?.adaptive?.performanceMargin ?? 0}',
      );
  late final TextEditingController _affinityHeaders = TextEditingController(
    text: _source?.config?.affinity?.headers.join(', ') ?? '',
  );
  late final TextEditingController _affinityBodyPaths = TextEditingController(
    text: _source?.config?.affinity?.bodyPaths.join(', ') ?? '',
  );
  late String _affinityFallback =
      _source?.config?.affinity?.fallback ?? 'failover';
  late final TextEditingController _affinityMinPrefixChars =
      TextEditingController(
        text: '${_source?.config?.affinity?.minPrefixChars ?? 4000}',
      );
  late final TextEditingController _affinityMaxPrefixChars =
      TextEditingController(
        text: '${_source?.config?.affinity?.maxPrefixChars ?? 32768}',
      );
  late final TextEditingController _affinityIdleTtlSeconds =
      TextEditingController(
        text: '${_source?.config?.affinity?.idleTtlSeconds ?? 3600}',
      );
  late bool _affinityAutoPrefixHash =
      _source?.config?.affinity?.autoPrefixHash ?? false;
  late bool _affinityScopeByDownstream =
      _source?.config?.affinity?.scopeByDownstream ?? true;
  late String _affinityPinMode = _pinModeFromValue(
    _source?.config?.affinity?.pinEnabled,
  );
  String? _affinityExtraError;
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
  final _dryRunHeaders = TextEditingController();
  final _dryRunBody = TextEditingController(
    text: const JsonEncoder.withIndent('  ').convert({
      'messages': [
        {'role': 'user', 'content': 'hi'},
      ],
      'max_tokens': 64,
    }),
  );
  String _dryRunProtocol = protocols.first;
  bool _dryRunBusy = false;
  // 试算请求快照的代次：草稿字段或试算输入任一改动即自增，
  // 在途响应返回时代次不符就丢弃，避免旧草稿的结论冒充当前草稿。
  int _dryRunRevision = 0;
  String? _dryRunError;
  Selection? _draftSelection;
  PolicyDryRunCompare? _draftCompare;
  final _replayPolicyId = TextEditingController();
  final _replayDownstreamId = TextEditingController();
  final _replaySinceHours = TextEditingController(text: '24');
  final _replayLimit = TextEditingController(text: '50');
  bool _replayBusy = false;
  String? _replayError;
  PolicyReplayResult? _replayResult;

  late final bool _enabled = _source?.enabled ?? true;
  late String _mode = _source?.mode ?? 'failover';
  late final Set<String> _retryOn = {
    ...(_source?.config?.retryOn ?? retryConditions),
  };
  late final List<PolicyUpstreamBinding> _bindings = _seedBindings();
  final _weightControllers = <String, TextEditingController>{};

  String _memberQuery = '';
  String? _upstreamsError;
  String? _retryError;
  String? _retryPolicyError;
  String? _ruleError;
  bool _dirty = false;
  bool _busy = false;
  static const _templatePlaceholder = '__choose_template__';
  String? _selectedTemplateId;
  String? _appliedTemplateId;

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

  static String _pinModeFromValue(bool? value) =>
      value == null ? 'auto' : (value ? 'enabled' : 'disabled');

  static bool? _pinValueFromMode(String mode) => switch (mode) {
    'enabled' => true,
    'disabled' => false,
    _ => null,
  };

  bool get _usesCost =>
      _mode == 'cost_first' ||
      _fallbackMode == 'cost_first' ||
      _nestedFallbackMode == 'cost_first';

  bool get _dragOrder =>
      const {'failover', 'round_robin', 'sticky_failover'}.contains(_mode);

  String get _initialName =>
      widget.editing?.name ??
      (widget.copyFrom == null ? '' : '${widget.copyFrom!.name}-copy');

  List<PolicyUpstreamBinding> _buildBindings(
    List<PolicyUpstreamBinding> source,
  ) {
    final result = <PolicyUpstreamBinding>[];
    final seen = <String>{};
    for (final binding in source) {
      if (!seen.add(binding.upstreamId)) continue;
      final upstream = widget.upstreams
          .where((item) => item.id == binding.upstreamId)
          .firstOrNull;
      result.add(binding.copyWith(upstream: upstream ?? binding.upstream));
    }
    return result;
  }

  List<PolicyUpstreamBinding> _seedBindings() => _buildBindings(
    widget.initialUpstreams ??
        _source?.upstreams ??
        const <PolicyUpstreamBinding>[],
  );

  List<PolicyUpstreamBinding> _initialBindings() =>
      _buildBindings(_source?.upstreams ?? const <PolicyUpstreamBinding>[]);

  @override
  void initState() {
    super.initState();
    for (final controller in [
      _name,
      _note,
      _maxAttempts,
      _retryBackoff,
      _maxRetryWait,
      _retryStatusRanges,
      _billingCooldown,
      _rateLimitCooldown,
      _backoffInitialMs,
      _backoffMaxMs,
      _backoffMultiplier,
      _backoffJitterRatio,
      ..._conditionLimitControllers.values,
      _adaptiveHalfLife,
      _adaptiveMinSamples,
      _adaptiveExploreEvery,
      _adaptiveOutputTokens,
      _adaptivePerformanceMargin,
      _affinityHeaders,
      _affinityBodyPaths,
      _affinityMinPrefixChars,
      _affinityMaxPrefixChars,
      _affinityIdleTtlSeconds,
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
    _dryRunBody.addListener(_dryRunInputChanged);
    _dryRunHeaders.addListener(_dryRunInputChanged);
    if (widget.initialUpstreams != null) {
      _dirty = _computeDirty();
      widget.onDirtyChanged?.call(_dirty);
    }
  }

  @override
  void dispose() {
    for (final controller in [
      _name,
      _note,
      _maxAttempts,
      _retryBackoff,
      _maxRetryWait,
      _retryStatusRanges,
      _billingCooldown,
      _rateLimitCooldown,
      _backoffInitialMs,
      _backoffMaxMs,
      _backoffMultiplier,
      _backoffJitterRatio,
      ..._conditionLimitControllers.values,
      _adaptiveHalfLife,
      _adaptiveMinSamples,
      _adaptiveExploreEvery,
      _adaptiveOutputTokens,
      _adaptivePerformanceMargin,
      _affinityHeaders,
      _affinityBodyPaths,
      _affinityMinPrefixChars,
      _affinityMaxPrefixChars,
      _affinityIdleTtlSeconds,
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
    _dryRunHeaders.dispose();
    _dryRunBody.dispose();
    _replayPolicyId.dispose();
    _replayDownstreamId.dispose();
    _replaySinceHours.dispose();
    _replayLimit.dispose();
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
      timezone: config.timezone.isEmpty ? 'Local' : config.timezone,
      continueOnEmpty: config.continueOnEmpty,
    ).toJson(),
  );

  String _retryPolicySnapshot(RetryPolicyConfig? rp) {
    if (rp == null) return '';
    final backoff = rp.backoff;
    final normalized = RetryPolicyConfig(
      perConditionMaxRetries: {
        for (final category in _retryPolicyCategories)
          if (rp.perConditionMaxRetries[category] != null)
            category: rp.perConditionMaxRetries[category]!,
      },
      backoff: backoff == null
          ? null
          : RetryBackoffConfig(
              initialMs: backoff.initialMs,
              maxMs: backoff.maxMs == 0 ? 5000 : backoff.maxMs,
              multiplier: backoff.multiplier == 0 ? 2 : backoff.multiplier,
              jitterRatio: backoff.jitterRatio,
            ),
      respectRetryAfter: rp.respectRetryAfter ?? true,
      maxWaitMs: rp.maxWaitMs == 0 ? 5000 : rp.maxWaitMs,
      billingCooldownSeconds:
          (rp.billingCooldownSeconds == null ||
              rp.billingCooldownSeconds == 1800)
          ? null
          : rp.billingCooldownSeconds,
      rateLimitCooldownSeconds:
          (rp.rateLimitCooldownSeconds == null ||
              rp.rateLimitCooldownSeconds == 0)
          ? null
          : rp.rateLimitCooldownSeconds,
      allowSecondPass: (rp.allowSecondPass ?? true) ? null : false,
    );
    return jsonEncode(normalized.toJson());
  }

  RetryPolicyConfig? _currentRetryPolicyConfig() {
    if (!_retryPolicyEnabled) return null;
    final limits = <String, int>{};
    for (final category in _retryPolicyCategories) {
      final raw = _conditionLimitControllers[category]!.text.trim();
      if (raw.isNotEmpty) {
        limits[category] = int.tryParse(raw) ?? -1;
      }
    }
    return RetryPolicyConfig(
      perConditionMaxRetries: limits,
      backoff: _exponentialBackoff
          ? RetryBackoffConfig(
              initialMs: int.tryParse(_backoffInitialMs.text.trim()) ?? -1,
              maxMs: int.tryParse(_backoffMaxMs.text.trim()) ?? 0,
              multiplier: double.tryParse(_backoffMultiplier.text.trim()) ?? 0,
              jitterRatio:
                  double.tryParse(_backoffJitterRatio.text.trim()) ?? -1,
            )
          : null,
      respectRetryAfter: _respectRetryAfter,
      maxWaitMs: int.tryParse(_maxRetryWait.text.trim()) ?? 0,
      billingCooldownSeconds: _optionalIntOverride(_billingCooldown.text, 1800),
      rateLimitCooldownSeconds: _optionalIntOverride(
        _rateLimitCooldown.text,
        0,
      ),
      allowSecondPass: _allowSecondPass ? null : false,
    );
  }

  int? _optionalIntOverride(String raw, int defaultValue) {
    final value = int.tryParse(raw.trim());
    if (value == null || value == defaultValue) return null;
    return value;
  }

  bool _computeDirty() =>
      _name.text.trim() != _initialName ||
      _note.text.trim() != (_source?.note ?? '') ||
      _mode != (_source?.mode ?? 'failover') ||
      _maxAttempts.text != '${_source?.config?.maxAttempts ?? 0}' ||
      _retryBackoff.text != '${_source?.config?.retryBackoffMs ?? 0}' ||
      _retryStatusRanges.text.trim() !=
          (_source?.config?.retryStatusRanges ?? '').trim() ||
      _adaptiveHalfLife.text !=
          '${_source?.config?.adaptive?.halfLifeSeconds ?? 300}' ||
      _adaptiveMinSamples.text !=
          '${_source?.config?.adaptive?.minSamples ?? 3}' ||
      _adaptiveExploreEvery.text !=
          '${_source?.config?.adaptive?.exploreEvery ?? 16}' ||
      _adaptiveOutputTokens.text !=
          '${_source?.config?.adaptive?.defaultOutputTokens ?? 1024}' ||
      _adaptivePerformanceMargin.text !=
          '${_source?.config?.adaptive?.performanceMargin ?? 0}' ||
      _affinityHeaders.text !=
          (_source?.config?.affinity?.headers.join(', ') ?? '') ||
      _affinityBodyPaths.text !=
          (_source?.config?.affinity?.bodyPaths.join(', ') ?? '') ||
      _affinityFallback !=
          (_source?.config?.affinity?.fallback ?? 'failover') ||
      _affinityMinPrefixChars.text !=
          '${_source?.config?.affinity?.minPrefixChars ?? 4000}' ||
      _affinityMaxPrefixChars.text !=
          '${_source?.config?.affinity?.maxPrefixChars ?? 32768}' ||
      _affinityIdleTtlSeconds.text !=
          '${_source?.config?.affinity?.idleTtlSeconds ?? 3600}' ||
      _affinityAutoPrefixHash !=
          (_source?.config?.affinity?.autoPrefixHash ?? false) ||
      _affinityScopeByDownstream !=
          (_source?.config?.affinity?.scopeByDownstream ?? true) ||
      _affinityPinMode !=
          _pinModeFromValue(_source?.config?.affinity?.pinEnabled) ||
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
      !_sameBindings() ||
      _retryPolicySnapshot(_currentRetryPolicyConfig()) !=
          _retryPolicySnapshot(_source?.config?.retryPolicy);

  void _changed() {
    _dryRunRevision++;
    final dirty = _computeDirty();
    if (dirty == _dirty) return;
    _dirty = dirty;
    widget.onDirtyChanged?.call(dirty);
    if (mounted) setState(() {});
  }

  void _dryRunInputChanged() {
    _dryRunRevision++;
  }

  void _mutate(VoidCallback change) {
    setState(change);
    _changed();
  }

  void _setBusy(bool value) {
    setState(() => _busy = value);
    widget.onBusyChanged?.call(value);
  }

  Future<void> _applySelectedTemplate() async {
    final template = policyTemplateById(_selectedTemplateId);
    if (template == null || _busy) return;
    if (_computeDirty() || _bindings.isNotEmpty) {
      final confirmed = await showDialog<bool>(
        context: context,
        builder: (dialogContext) => AlertDialog(
          title: Text('应用「${template.name}」模板'),
          content: const Text(
            '将覆盖当前表单中的调度模式、最大尝试次数、切换退避、切换条件及对应子参数'
            '（亲和会话头/路径、自适应参数等）。\n\n'
            '不会改动分组名称、备注、已选上游成员及其顺序，也不会自动保存。',
          ),
          actions: [
            TextButton(
              key: const Key('policy-template-confirm-cancel'),
              onPressed: () => Navigator.of(dialogContext).pop(false),
              child: const Text('取消'),
            ),
            FilledButton(
              key: const Key('policy-template-confirm-apply'),
              onPressed: () => Navigator.of(dialogContext).pop(true),
              child: const Text('应用模板'),
            ),
          ],
        ),
      );
      if (confirmed != true || !mounted) return;
    }

    _mutate(() {
      _mode = template.mode;
      _maxAttempts.text = '${template.resolveMaxAttempts(_bindings.length)}';
      _retryBackoff.text = '${template.retryBackoffMs}';
      _retryOn
        ..clear()
        ..addAll(template.retryOn);
      _retryError = null;
      _ruleError = null;
      if (template.adaptive != null) {
        final adaptive = template.adaptive!;
        _adaptiveMinSamples.text = '${adaptive.minSamples}';
        _adaptiveExploreEvery.text = '${adaptive.exploreEvery}';
        _adaptiveOutputTokens.text = '${adaptive.defaultOutputTokens}';
        _adaptiveHalfLife.text = '${adaptive.halfLifeSeconds}';
        _adaptivePerformanceMargin.text = '${adaptive.performanceMargin}';
      }
      if (template.affinity != null) {
        final affinity = template.affinity!;
        _affinityHeaders.text = affinity.headers.join(', ');
        _affinityBodyPaths.text = affinity.bodyPaths.join(', ');
        _affinityFallback = affinity.fallback;
        _affinityMinPrefixChars.text = '${affinity.minPrefixChars}';
        _affinityMaxPrefixChars.text = '${affinity.maxPrefixChars}';
        _affinityIdleTtlSeconds.text = '${affinity.idleTtlSeconds}';
        _affinityAutoPrefixHash = affinity.autoPrefixHash;
        _affinityScopeByDownstream = affinity.scopeByDownstream;
        _affinityPinMode = _pinModeFromValue(affinity.pinEnabled);
        _affinityExtraError = null;
      }
      if (template.useCostDefaults) {
        _costOutputTokens.text = '1024';
        _costCacheReadTokens.text = '0';
      }
      _appliedTemplateId = template.id;
    });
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

  String? _validateRetryBackoff(String? value) {
    final number = int.tryParse((value ?? '').trim());
    if (number == null || number < 0 || number > 10000) {
      return '切换退避须为 0–10000 毫秒的整数';
    }
    return null;
  }

  String? _validateHalfLife(String? value) {
    final number = int.tryParse((value ?? '').trim());
    if (number == null || number < 1 || number > 86400) {
      return '半衰期须为 1–86400 秒的整数';
    }
    return null;
  }

  String? _validatePerformanceMargin(String? value) {
    final number = int.tryParse((value ?? '').trim());
    if (number == null || number < 0 || number > 50) {
      return '近优打散幅度须为 0–50 的整数';
    }
    return null;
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

  String? _validateAffinityExtra() {
    final minChars = int.tryParse(_affinityMinPrefixChars.text.trim());
    if (minChars == null || minChars < 64 || minChars > 262144) {
      return '前缀最小字符数须为 64–262144 的整数（默认 4000）';
    }
    final maxChars = int.tryParse(_affinityMaxPrefixChars.text.trim());
    if (maxChars == null || maxChars < 64 || maxChars > 1048576) {
      return '前缀最大字符数须为 64–1048576 的整数（默认 32768）';
    }
    if (minChars > maxChars) {
      return '前缀最小字符数不能大于最大字符数';
    }
    final idleTtl = int.tryParse(_affinityIdleTtlSeconds.text.trim());
    if (idleTtl == null || idleTtl < 60 || idleTtl > 86400) {
      return 'Pin 空闲过期秒数须为 60–86400 的整数（默认 3600）';
    }
    return null;
  }

  Future<void> _submit() async {
    if (_busy) return;
    if (_hasMixedProtocols) {
      final protocols = _sortedMemberProtocols.map(protocolLabel).join('、');
      setState(() {
        _upstreamsError =
            '协议混用：当前成员涉及 $protocols，仅支持同协议上游转发，请移除异协议成员收敛为单一协议后再保存';
      });
      return;
    }
    final retryPolicyError = _retryPolicyEnabled
        ? _validateRetryPolicyDraft()
        : null;
    final affinityExtraError = _usesAffinity ? _validateAffinityExtra() : null;
    setState(() {
      _retryPolicyError = retryPolicyError;
      _affinityExtraError = affinityExtraError;
    });
    if (!(_formKey.currentState?.validate() ?? false) ||
        retryPolicyError != null ||
        affinityExtraError != null) {
      return;
    }
    final upstreamsError = _enabled && _bindings.isEmpty
        ? '启用分组至少需要一个上游模型'
        : null;
    final attempts = int.parse(_maxAttempts.text.trim());
    final retryError =
        attempts != 1 &&
            _retryOn.isEmpty &&
            _retryStatusRanges.text.trim().isEmpty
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

    final draft = _buildDraft();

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

  PolicyDraft _buildDraft({bool forDryRun = false}) {
    final rawName = _name.text.trim();
    return PolicyDraft(
      id: widget.editing?.id ?? '',
      name: rawName.isEmpty && forDryRun ? '草稿' : rawName,
      note: _note.text.trim(),
      enabled: _enabled,
      mode: _mode,
      config: StrategyConfig(
        maxAttempts: int.tryParse(_maxAttempts.text.trim()) ?? 0,
        retryOn: [
          for (final condition in retryConditions)
            if (_retryOn.contains(condition)) condition,
        ],
        retryStatusRanges: _retryStatusRanges.text.trim(),
        retryBackoffMs: int.tryParse(_retryBackoff.text.trim()) ?? 0,
        retryPolicy: _currentRetryPolicyConfig(),
        adaptive: _usesAdaptive
            ? AdaptiveConfig(
                minSamples: int.tryParse(_adaptiveMinSamples.text.trim()) ?? 3,
                exploreEvery:
                    int.tryParse(_adaptiveExploreEvery.text.trim()) ?? 16,
                defaultOutputTokens:
                    int.tryParse(_adaptiveOutputTokens.text.trim()) ?? 1024,
                halfLifeSeconds:
                    int.tryParse(_adaptiveHalfLife.text.trim()) ?? 300,
                performanceMargin:
                    int.tryParse(_adaptivePerformanceMargin.text.trim()) ?? 0,
              )
            : null,
        affinity: _usesAffinity
            ? AffinityConfig(
                headers: _csvValues(_affinityHeaders),
                bodyPaths: _csvValues(_affinityBodyPaths),
                fallback: _affinityFallback,
                autoPrefixHash: _affinityAutoPrefixHash,
                minPrefixChars:
                    int.tryParse(_affinityMinPrefixChars.text.trim()) ?? 4000,
                maxPrefixChars:
                    int.tryParse(_affinityMaxPrefixChars.text.trim()) ?? 32768,
                scopeByDownstream: _affinityScopeByDownstream,
                idleTtlSeconds:
                    int.tryParse(_affinityIdleTtlSeconds.text.trim()) ?? 3600,
                pinEnabled: _pinValueFromMode(_affinityPinMode),
              )
            : null,
        cost: _usesCost
            ? CostConfig(
                currency: _costCurrency.text.trim(),
                defaultOutputTokens:
                    int.tryParse(_costOutputTokens.text.trim()) ?? 1024,
                defaultCacheReadTokens:
                    int.tryParse(_costCacheReadTokens.text.trim()) ?? 0,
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
  }

  Set<String> get _memberProtocols {
    final protocols = <String>{};
    for (final binding in _bindings) {
      if (binding.upstream.protocol.isNotEmpty) {
        protocols.add(binding.upstream.protocol);
      }
    }
    return protocols;
  }

  bool get _hasMixedProtocols => _memberProtocols.length > 1;

  String? get _lockedMemberProtocol =>
      _memberProtocols.length == 1 ? _memberProtocols.first : null;

  List<String> get _sortedMemberProtocols => _memberProtocols.toList()..sort();

  void _setSelected(Upstream upstream, bool selected) {
    final index = _bindings.indexWhere(
      (binding) => binding.upstreamId == upstream.id,
    );
    if (selected) {
      final locked = _lockedMemberProtocol;
      if (locked != null && upstream.protocol != locked) return;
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
      _removeBindingAt(index);
    }
  }

  void _removeBindingAt(int index) {
    if (index < 0 || index >= _bindings.length) return;
    final id = _bindings[index].upstreamId;
    _mutate(() => _bindings.removeAt(index));
    final removed = _weightControllers.remove(id);
    if (removed != null) {
      removed.removeListener(_changed);
      // Dispose after the next frame once the removed row's field has unmounted.
      WidgetsBinding.instance.addPostFrameCallback((_) => removed.dispose());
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
                if (_hasMixedProtocols) ...[
                  _protocolMixedBanner(),
                  const SizedBox(height: 14),
                ],
                if (widget.initialUpstreams != null) ...[
                  _prefillAdviceBanner(),
                  const SizedBox(height: 14),
                ],
                _templateSection(),
                const SizedBox(height: 20),
                if (_isEdit && widget.editing!.id.isNotEmpty) ...[
                  Align(
                    alignment: Alignment.centerRight,
                    child: OutlinedButton.icon(
                      key: const Key('policy-revisions-button'),
                      onPressed: _busy ? null : _openRevisions,
                      icon: const Icon(Icons.history, size: 17),
                      label: const Text('版本历史'),
                    ),
                  ),
                  const SizedBox(height: 14),
                ],
                _basicSection(),
                const SizedBox(height: 26),
                _upstreamsSection(),
                const SizedBox(height: 26),
                _strategySection(),
                const SizedBox(height: 26),
                _capabilitiesSection(),
                const SizedBox(height: 26),
                _draftDryRunSection(),
              ],
            ),
          ),
        ),
      ),
    );
  }

  Widget _prefillAdviceBanner() {
    final t = context.tokens;
    return Container(
      key: const Key('policy-prefill-advice-banner'),
      padding: const EdgeInsets.all(14),
      decoration: BoxDecoration(
        color: t.primarySoft,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(AppConst.radiusCard),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            '已填入用量页调参建议草稿（尚未保存）',
            style: TextStyle(
              fontSize: 13.5,
              fontWeight: FontWeight.w700,
              color: t.primaryInk,
            ),
          ),
          const SizedBox(height: 6),
          Text(
            '下方成员顺序/权重已按建议预填，其余配置沿用当前已保存分组。建议先点击下方「改前 / 改后对比」核对选路变化（只读试算、不写游标），确认后再手动点「保存」生成新版本（可在「版本历史」回滚）；本页绝不会自动保存。',
            style: TextStyle(fontSize: 12.5, color: t.ink, height: 1.45),
          ),
        ],
      ),
    );
  }

  Widget _templateSection() {
    final t = context.tokens;
    final template = policyTemplateById(_selectedTemplateId);
    final applied = policyTemplateById(_appliedTemplateId);
    return Container(
      key: const Key('policy-template-section'),
      padding: const EdgeInsets.all(16),
      decoration: BoxDecoration(
        color: t.primarySoft.withValues(alpha: .35),
        border: Border.all(color: t.primary.withValues(alpha: .25)),
        borderRadius: BorderRadius.circular(AppConst.radiusCard),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Row(
            children: [
              Icon(Icons.auto_awesome_outlined, size: 18, color: t.primaryInk),
              const SizedBox(width: 8),
              Text(
                '场景模板',
                style: TextStyle(
                  fontSize: 14,
                  fontWeight: FontWeight.w600,
                  color: t.ink,
                ),
              ),
              const Spacer(),
              if (applied != null)
                Text(
                  '已填入「${applied.name}」（未自动保存）',
                  key: const Key('policy-template-applied-badge'),
                  style: TextStyle(fontSize: 12, color: t.primaryInk),
                ),
            ],
          ),
          const SizedBox(height: 12),
          Row(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Expanded(
                child: LabeledField(
                  label: '选择场景',
                  child: StyledDropdown(
                    key: const Key('policy-template-field'),
                    value: _selectedTemplateId ?? _templatePlaceholder,
                    options: [
                      _templatePlaceholder,
                      for (final item in policyTemplates) item.id,
                    ],
                    labelOf: (id) {
                      if (id == _templatePlaceholder) return '选择场景模板…';
                      final item = policyTemplateById(id);
                      return item == null
                          ? id
                          : '${item.name}（${item.scenario}）';
                    },
                    enabled: !_busy,
                    decoration: const InputDecoration(
                      border: OutlineInputBorder(),
                    ),
                    onChanged: (value) {
                      if (_busy) return;
                      setState(() {
                        _selectedTemplateId = value == _templatePlaceholder
                            ? null
                            : value;
                      });
                    },
                  ),
                ),
              ),
              const SizedBox(width: 12),
              Padding(
                padding: const EdgeInsets.only(top: 24),
                child: FilledButton.tonalIcon(
                  key: const Key('policy-template-apply'),
                  onPressed: template == null || _busy
                      ? null
                      : _applySelectedTemplate,
                  icon: const Icon(Icons.playlist_add_check, size: 18),
                  label: const Text('应用模板'),
                ),
              ),
            ],
          ),
          const SizedBox(height: 8),
          Text(
            '只把模板参数填入下方本地草稿，不会自动保存；不改动分组名称、备注与已选上游成员及顺序。',
            style: TextStyle(fontSize: 12, color: t.dim),
          ),
          if (template != null) ...[
            const SizedBox(height: 8),
            Text(
              template.description,
              key: const Key('policy-template-description'),
              style: TextStyle(fontSize: 12.5, color: t.ink, height: 1.45),
            ),
            const SizedBox(height: 4),
            Text(
              template.retrySummary,
              key: const Key('policy-template-retry-summary'),
              style: TextStyle(fontSize: 12, color: t.dim, height: 1.4),
            ),
            const SizedBox(height: 4),
            Text(
              template.memberAdvice,
              style: TextStyle(fontSize: 12, color: t.faint, height: 1.4),
            ),
          ],
        ],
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
        if (_mode == 'failover' || _mode == 'sticky_failover') ...[
          const SizedBox(height: 8),
          Text(
            '恢复回切：failover 严格按成员顺序选首个健康上游，排前上游冷却恢复后自动回切；sticky_failover 保持切换后的成功上游为首选，原主上游恢复后不自动回切（需自动回切请选 failover 并将主上游排第一）。',
            key: const Key('policy-failover-recovery-hint'),
            style: TextStyle(fontSize: 12, color: context.tokens.dim),
          ),
        ],
        const SizedBox(height: 16),
        LabeledField(
          label: '切换退避基数（毫秒，0 为立即切换）',
          hint: '切换下一上游前按已完成尝试次数线性退避，0 表示立即切换；范围 0–10000',
          child: TextFormField(
            key: const Key('policy-retry-backoff-field'),
            controller: _retryBackoff,
            enabled: !_busy,
            keyboardType: TextInputType.number,
            decoration: const InputDecoration(
              hintText: '0',
              border: OutlineInputBorder(),
            ),
            validator: _validateRetryBackoff,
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
        const SizedBox(height: 12),
        LabeledField(
          label: '额外重试状态码区间（可选）',
          hint: '与上方勾选叠加，支持单码和区间（100–599），如 402, 409, 500-503, 529',
          child: TextFormField(
            key: const Key('policy-retry-status-ranges-field'),
            controller: _retryStatusRanges,
            enabled: !_busy,
            decoration: const InputDecoration(
              hintText: '例如 402, 409, 500-503',
              border: OutlineInputBorder(),
            ),
            validator: _validateStatusRanges,
          ),
        ),
        const SizedBox(height: 16),
        _retryPolicyConfiguration(),
        const SizedBox(height: 4),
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
        const SizedBox(height: 14),
        Text(
          '主策略与后备排序共用同一份子配置（自适应/成本/亲和）；最少在途按本实例在途请求数统计，多实例间计数相互独立。',
          style: Theme.of(
            context,
          ).textTheme.bodySmall?.copyWith(color: context.tokens.faint),
        ),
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

  String? _validateRetryMaxWait(String? value) {
    final number = int.tryParse((value ?? '').trim());
    if (number == null || number < 1 || number > 60000) {
      return '单次最大等待须为 1–60000 毫秒的整数';
    }
    return null;
  }

  String? _validateConditionLimit(String? value) {
    final text = (value ?? '').trim();
    if (text.isEmpty) return null;
    final number = int.tryParse(text);
    if (number == null || number < 0 || number > 32) {
      return '留空表示不限；或填 0–32 的整数';
    }
    return null;
  }

  String? _validateBackoffInitial(String? value) {
    final number = int.tryParse((value ?? '').trim());
    if (number == null || number < 0 || number > 10000) {
      return '初始退避须为 0–10000 毫秒的整数';
    }
    return null;
  }

  String? _validateBackoffMax(String? value) {
    final number = int.tryParse((value ?? '').trim());
    if (number == null || number < 1 || number > 60000) {
      return '退避上限须为 1–60000 毫秒的整数';
    }
    return null;
  }

  String? _validateBackoffMultiplier(String? value) {
    final number = double.tryParse((value ?? '').trim());
    if (number == null ||
        number.isNaN ||
        number.isInfinite ||
        number < 1 ||
        number > 10) {
      return '退避倍率须为 1–10 的数字';
    }
    return null;
  }

  String? _validateBackoffJitter(String? value) {
    final number = double.tryParse((value ?? '').trim());
    if (number == null ||
        number.isNaN ||
        number.isInfinite ||
        number < 0 ||
        number > 1) {
      return '抖动比例须为 0–1 的数字';
    }
    return null;
  }

  String? _validateStatusRanges(String? raw) {
    final text = (raw ?? '').trim();
    if (text.isEmpty) return null;
    final parts = text.split(RegExp(r'[,;\s]+')).where((p) => p.isNotEmpty);
    for (final part in parts) {
      final seg = part.split('-');
      if (seg.length > 2) return '状态码区间格式无效：$part';
      final a = int.tryParse(seg[0].trim());
      final b = seg.length == 2 ? int.tryParse(seg[1].trim()) : a;
      if (a == null || b == null || a < 100 || a > 599 || b < a || b > 599) {
        return '状态码须为 100–599 的有效区间：$part';
      }
    }
    return null;
  }

  String? _validateBillingCooldownText(String? raw) {
    final v = int.tryParse((raw ?? '').trim());
    if (v == null || (v != 0 && (v < 60 || v > 86400))) {
      return '欠费长冷却须为 0（关闭）或 60–86400 秒';
    }
    return null;
  }

  String? _validateRateLimitCooldownText(String? raw) {
    final v = int.tryParse((raw ?? '').trim());
    if (v == null || v < 0 || v > 86400) {
      return '429 最小冷却须为 0–86400 的整数秒数';
    }
    return null;
  }

  String? _validateRetryPolicyDraft() {
    if (!_retryPolicyEnabled) return null;
    final errors = <String?>[
      _validateRetryMaxWait(_maxRetryWait.text),
      _validateBillingCooldownText(_billingCooldown.text),
      _validateRateLimitCooldownText(_rateLimitCooldown.text),
      for (final c in _conditionLimitControllers.values)
        _validateConditionLimit(c.text),
      if (_exponentialBackoff) ...[
        _validateBackoffInitial(_backoffInitialMs.text),
        _validateBackoffMax(_backoffMaxMs.text),
        _validateBackoffMultiplier(_backoffMultiplier.text),
        _validateBackoffJitter(_backoffJitterRatio.text),
      ],
    ];
    for (final error in errors) {
      if (error != null) return error;
    }
    return null;
  }

  Widget _retryPolicyConfiguration() {
    const conditionHints = {
      'rate_limit': 'HTTP 429；须勾选 status_429 才会切换',
      'auth': 'HTTP 401/403；零退避立即切换',
      'server_error': 'HTTP 500–599；须勾选 status_5xx',
      'transport': '连接失败/超时传输错误；须勾选 transport',
      'timeout': 'HTTP 408；须勾选 status_408',
    };
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        CollapsibleSection(
          key: const Key('policy-retry-policy-section'),
          icon: Icons.tune_outlined,
          title: '细粒度重试与退避（高级）',
          subtitle: _retryPolicyEnabled
              ? 'retry_policy 已启用'
              : '默认沿用上方切换退避与切换条件',
          initiallyExpanded: false,
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              SwitchListTile(
                key: const Key('policy-retry-policy-enabled'),
                contentPadding: EdgeInsets.zero,
                title: const Text('启用 retry_policy 细粒度重试策略'),
                subtitle: const Text(
                  '按错误类别限制切换次数、指数退避与 Retry-After 等待上限；未启用时网关行为与旧版完全一致。',
                ),
                value: _retryPolicyEnabled,
                onChanged: _busy
                    ? null
                    : (value) => _mutate(() {
                        _retryPolicyEnabled = value;
                        _retryPolicyError = null;
                      }),
              ),
              if (_retryPolicyEnabled) ...[
                const SizedBox(height: 8),
                Text(
                  '按错误类别限制切换次数（留空不限；0 表示该类错误绝不切换）',
                  style: TextStyle(
                    fontSize: 13,
                    fontWeight: FontWeight.w600,
                    color: context.tokens.ink,
                  ),
                ),
                const SizedBox(height: 4),
                Text(
                  '只收紧上方「允许切换的条件」：类别未勾选对应 retry_on 时即使填了上限也不会重试；最大尝试次数与候选数上限不变。',
                  style: TextStyle(fontSize: 12, color: context.tokens.faint),
                ),
                const SizedBox(height: 12),
                Wrap(
                  spacing: 12,
                  runSpacing: 12,
                  children: [
                    for (final category in _retryPolicyCategories)
                      SizedBox(
                        width: 300,
                        child: LabeledField(
                          label: retryConditionCategoryLabel(category),
                          hint: conditionHints[category],
                          child: TextFormField(
                            key: Key('policy-retry-limit-$category'),
                            controller: _conditionLimitControllers[category],
                            enabled: !_busy,
                            keyboardType: TextInputType.number,
                            decoration: const InputDecoration(
                              hintText: '不限',
                              border: OutlineInputBorder(),
                            ),
                            validator: _validateConditionLimit,
                          ),
                        ),
                      ),
                  ],
                ),
                const SizedBox(height: 12),
                SwitchListTile(
                  key: const Key('policy-respect-retry-after'),
                  contentPadding: EdgeInsets.zero,
                  title: const Text('尊重上游 Retry-After 提示'),
                  subtitle: const Text(
                    '提示等待不超过单次最大等待时按提示退避，超过时先立即切换首个上游；连续限流失败会自动施加最小退避防连环风暴；401/403 始终零退避。',
                  ),
                  value: _respectRetryAfter,
                  onChanged: _busy
                      ? null
                      : (value) => _mutate(() => _respectRetryAfter = value),
                ),
                LabeledField(
                  label: '单次最大等待（毫秒）',
                  hint: '1–60000，默认 5000；所有单次退避等待的硬上限，客户端取消会立即中断等待',
                  child: TextFormField(
                    key: const Key('policy-retry-max-wait-field'),
                    controller: _maxRetryWait,
                    enabled: !_busy,
                    keyboardType: TextInputType.number,
                    decoration: const InputDecoration(
                      border: OutlineInputBorder(),
                    ),
                    validator: _validateRetryMaxWait,
                  ),
                ),
                const SizedBox(height: 8),
                SwitchListTile(
                  key: const Key('policy-allow-second-pass'),
                  contentPadding: EdgeInsets.zero,
                  title: const Text('允许非永久故障二轮重试已试过的上游'),
                  subtitle: const Text(
                    '需「最大尝试次数」大于 0 时生效：候选全试过后若次数仍有预算，429/408/5xx/传输错误允许再试；401/402/403 和欠费绝不重复（0 次上限保持单圈）。',
                  ),
                  value: _allowSecondPass,
                  onChanged: _busy
                      ? null
                      : (value) => _mutate(() => _allowSecondPass = value),
                ),
                const SizedBox(height: 8),
                Wrap(
                  spacing: 12,
                  runSpacing: 12,
                  children: [
                    SizedBox(
                      width: 300,
                      child: LabeledField(
                        label: '欠费/402 长冷却（秒）',
                        hint: '默认 1800（30分钟），0 为关闭；自动到期恢复，无需手工启用',
                        child: TextFormField(
                          key: const Key('policy-billing-cooldown-field'),
                          controller: _billingCooldown,
                          enabled: !_busy,
                          keyboardType: TextInputType.number,
                          decoration: const InputDecoration(
                            border: OutlineInputBorder(),
                          ),
                          validator: _validateBillingCooldownText,
                        ),
                      ),
                    ),
                    SizedBox(
                      width: 300,
                      child: LabeledField(
                        label: '429 最小冷却（秒）',
                        hint: '默认 0 沿用限流阶梯；对返回 429 表示欠费的上游可设长冷却',
                        child: TextFormField(
                          key: const Key('policy-rate-limit-cooldown-field'),
                          controller: _rateLimitCooldown,
                          enabled: !_busy,
                          keyboardType: TextInputType.number,
                          decoration: const InputDecoration(
                            border: OutlineInputBorder(),
                          ),
                          validator: _validateRateLimitCooldownText,
                        ),
                      ),
                    ),
                  ],
                ),
                const SizedBox(height: 8),
                SwitchListTile(
                  key: const Key('policy-exponential-backoff'),
                  contentPadding: EdgeInsets.zero,
                  title: const Text('使用指数退避（替代上方线性切换退避）'),
                  subtitle: const Text('关闭时沿用上方「切换退避基数」线性退避，并受单次最大等待封顶'),
                  value: _exponentialBackoff,
                  onChanged: _busy
                      ? null
                      : (value) => _mutate(() => _exponentialBackoff = value),
                ),
                if (_exponentialBackoff) ...[
                  const SizedBox(height: 8),
                  Wrap(
                    spacing: 12,
                    runSpacing: 12,
                    children: [
                      SizedBox(
                        width: 300,
                        child: LabeledField(
                          label: '初始退避 initial_ms',
                          hint: '0–10000 毫秒，首次重试前退避基数',
                          child: TextFormField(
                            key: const Key('policy-backoff-initial-field'),
                            controller: _backoffInitialMs,
                            enabled: !_busy,
                            keyboardType: TextInputType.number,
                            decoration: const InputDecoration(
                              border: OutlineInputBorder(),
                            ),
                            validator: _validateBackoffInitial,
                          ),
                        ),
                      ),
                      SizedBox(
                        width: 300,
                        child: LabeledField(
                          label: '退避上限 max_ms',
                          hint: '1–60000 毫秒，默认 5000',
                          child: TextFormField(
                            key: const Key('policy-backoff-max-field'),
                            controller: _backoffMaxMs,
                            enabled: !_busy,
                            keyboardType: TextInputType.number,
                            decoration: const InputDecoration(
                              border: OutlineInputBorder(),
                            ),
                            validator: _validateBackoffMax,
                          ),
                        ),
                      ),
                      SizedBox(
                        width: 300,
                        child: LabeledField(
                          label: '退避倍率 multiplier',
                          hint: '1–10，默认 2',
                          child: TextFormField(
                            key: const Key('policy-backoff-multiplier-field'),
                            controller: _backoffMultiplier,
                            enabled: !_busy,
                            keyboardType: TextInputType.number,
                            decoration: const InputDecoration(
                              border: OutlineInputBorder(),
                            ),
                            validator: _validateBackoffMultiplier,
                          ),
                        ),
                      ),
                      SizedBox(
                        width: 300,
                        child: LabeledField(
                          label: '向下抖动比例 jitter_ratio',
                          hint: '0–1；0.2 表示在 80%–100% 基数间随机',
                          child: TextFormField(
                            key: const Key('policy-backoff-jitter-field'),
                            controller: _backoffJitterRatio,
                            enabled: !_busy,
                            keyboardType: TextInputType.number,
                            decoration: const InputDecoration(
                              border: OutlineInputBorder(),
                            ),
                            validator: _validateBackoffJitter,
                          ),
                        ),
                      ),
                    ],
                  ),
                ],
              ],
            ],
          ),
        ),
        if (_retryPolicyError != null)
          Padding(
            padding: const EdgeInsets.only(top: 8),
            child: Text(
              _retryPolicyError!,
              key: const Key('policy-retry-policy-error'),
              style: TextStyle(fontSize: 12, color: context.tokens.danger),
            ),
          ),
      ],
    );
  }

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
        FormRow2(
          _positiveIntField(
            key: const Key('policy-adaptive-output-tokens-field'),
            label: '默认输出 Token 估算',
            controller: _adaptiveOutputTokens,
          ),
          LabeledField(
            label: '成功率半衰期（秒）',
            hint: '范围 1–86400 秒，默认 300',
            child: TextFormField(
              key: const Key('policy-adaptive-half-life-field'),
              controller: _adaptiveHalfLife,
              enabled: !_busy,
              keyboardType: TextInputType.number,
              decoration: const InputDecoration(border: OutlineInputBorder()),
              validator: _validateHalfLife,
            ),
          ),
        ),
        const SizedBox(height: 16),
        FormRow2(
          LabeledField(
            label: '近优候选打散幅度（%）',
            hint: '0–50，默认 0 只选当前最优；大于 0 时在性能差距不超过该百分比的候选间按游标轮询',
            child: TextFormField(
              key: const Key('policy-adaptive-performance-margin-field'),
              controller: _adaptivePerformanceMargin,
              enabled: !_busy,
              keyboardType: TextInputType.number,
              decoration: const InputDecoration(border: OutlineInputBorder()),
              validator: _validatePerformanceMargin,
            ),
          ),
          const SizedBox.shrink(),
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
    desc:
        '按顺序从显式 Header、显式 Body 路径提取会话键，其次尝试内置默认会话字段；仍无会话键时，开启前缀哈希则按稳定 Prompt 前缀派生，否则使用后备模式。'
        '鉴权/敏感请求头不可作为会话键；前缀哈希与 pin 绝不存储 prompt 原文。',
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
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
        const SizedBox(height: 8),
        SwitchListTile(
          key: const Key('policy-affinity-auto-prefix-hash'),
          contentPadding: EdgeInsets.zero,
          title: const Text('启用 Prompt 前缀哈希会话（auto_prefix_hash）'),
          subtitle: const Text(
            '无显式/默认会话键时，提取 system/instructions、tools 与前 16 条非末尾消息的稳定文本做加盐 SHA-256 派生会话键，提升厂商前缀缓存命中。',
          ),
          value: _affinityAutoPrefixHash,
          onChanged: _busy
              ? null
              : (value) => _mutate(() {
                  _affinityAutoPrefixHash = value;
                  _affinityExtraError = null;
                }),
        ),
        SwitchListTile(
          key: const Key('policy-affinity-scope-downstream'),
          contentPadding: EdgeInsets.zero,
          title: const Text('按下游隔离 Pin（scope_by_downstream）'),
          subtitle: const Text('默认开启；关闭后同一策略下不同下游共享同一 Pin 记录。'),
          value: _affinityScopeByDownstream,
          onChanged: _busy
              ? null
              : (value) => _mutate(() {
                  _affinityScopeByDownstream = value;
                  _affinityExtraError = null;
                }),
        ),
        const SizedBox(height: 8),
        FormRow2(
          LabeledField(
            label: '前缀最小字符数',
            hint: '64–262144，默认 4000',
            child: TextFormField(
              key: const Key('policy-affinity-min-prefix-chars-field'),
              controller: _affinityMinPrefixChars,
              enabled: !_busy,
              keyboardType: TextInputType.number,
              decoration: const InputDecoration(border: OutlineInputBorder()),
            ),
          ),
          LabeledField(
            label: '前缀最大字符数',
            hint: '64–1048576，默认 32768',
            child: TextFormField(
              key: const Key('policy-affinity-max-prefix-chars-field'),
              controller: _affinityMaxPrefixChars,
              enabled: !_busy,
              keyboardType: TextInputType.number,
              decoration: const InputDecoration(border: OutlineInputBorder()),
            ),
          ),
        ),
        const SizedBox(height: 16),
        FormRow2(
          LabeledField(
            label: 'Pin 空闲过期秒数',
            hint: '60–86400，默认 3600；仅成功续期',
            child: TextFormField(
              key: const Key('policy-affinity-idle-ttl-field'),
              controller: _affinityIdleTtlSeconds,
              enabled: !_busy,
              keyboardType: TextInputType.number,
              decoration: const InputDecoration(border: OutlineInputBorder()),
            ),
          ),
          LabeledField(
            label: '会话 Pin 模式（pin_enabled）',
            hint: 'Pin 只提首位；冷却/能力不符自动顺延且不覆盖他人 Pin',
            child: StyledDropdown(
              key: const Key('policy-affinity-pin-mode'),
              value: _affinityPinMode,
              options: const ['auto', 'enabled', 'disabled'],
              labelOf: (mode) => switch (mode) {
                'enabled' => '始终开启 Pin',
                'disabled' => '关闭 Pin（仅哈希排序）',
                _ => '自动（随前缀哈希开关）',
              },
              enabled: !_busy,
              decoration: const InputDecoration(border: OutlineInputBorder()),
              onChanged: (value) {
                if (value == null) return;
                _mutate(() => _affinityPinMode = value);
              },
            ),
          ),
        ),
        if (_affinityExtraError != null)
          Padding(
            padding: const EdgeInsets.only(top: 8),
            child: Text(
              _affinityExtraError!,
              key: const Key('policy-affinity-extra-error'),
              style: TextStyle(fontSize: 12, color: context.tokens.danger),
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

  Future<Map<String, dynamic>?> _dryRunRequestBody() async {
    final (bodyMap, bodyError) = parseJsonObject(_dryRunBody.text);
    if (bodyError != null || bodyMap == null) {
      setState(() => _dryRunError = '请求体 JSON 格式不正确：必须是 JSON 对象');
      return null;
    }
    final (headersMap, headersError) = parseJsonObject(_dryRunHeaders.text);
    if (headersError != null || headersMap == null) {
      setState(() => _dryRunError = 'Headers JSON 格式不正确：必须是 JSON 对象');
      return null;
    }
    final policyJson = _buildDraft(forDryRun: true).toWriteJson();
    return <String, dynamic>{
      'policy': policyJson,
      'protocol': _dryRunProtocol,
      if (_dryRunBody.text.trim().isNotEmpty) 'body': bodyMap,
      if (_dryRunHeaders.text.trim().isNotEmpty) 'headers': headersMap,
    };
  }

  Future<void> _runDraftDryRun() async {
    if (_dryRunBusy) return;
    final body = await _dryRunRequestBody();
    if (body == null || !mounted) return;
    final policyId = widget.editing?.id;
    if (policyId != null && policyId.isNotEmpty) body['policy_id'] = policyId;
    final revision = _dryRunRevision;
    setState(() {
      _dryRunBusy = true;
      _dryRunError = null;
    });
    try {
      final selection = await widget.client.dryRunPolicyDraft(body);
      if (!mounted) return;
      if (revision != _dryRunRevision) {
        setState(() {
          _draftSelection = null;
          _draftCompare = null;
          _dryRunError = '草稿在试算期间已修改，结果已丢弃，请重新试算';
        });
        return;
      }
      setState(() {
        _draftSelection = selection;
        _draftCompare = null;
      });
    } catch (error) {
      if (!mounted) return;
      setState(() {
        _dryRunError = error is ValidationException
            ? error.message
            : describeError(error);
      });
    } finally {
      if (mounted) setState(() => _dryRunBusy = false);
    }
  }

  Future<void> _runDraftCompare() async {
    final policyId = widget.editing?.id;
    if (_dryRunBusy || policyId == null || policyId.isEmpty) return;
    final body = await _dryRunRequestBody();
    if (body == null || !mounted) return;
    body['policy_id'] = policyId;
    final revision = _dryRunRevision;
    setState(() {
      _dryRunBusy = true;
      _dryRunError = null;
    });
    try {
      final compare = await widget.client.dryRunPolicyCompare(body);
      if (!mounted) return;
      if (revision != _dryRunRevision) {
        setState(() {
          _draftSelection = null;
          _draftCompare = null;
          _dryRunError = '草稿在对比期间已修改，结果已丢弃，请重新对比';
        });
        return;
      }
      setState(() {
        _draftCompare = compare;
        _draftSelection = null;
      });
    } catch (error) {
      if (!mounted) return;
      setState(() {
        _dryRunError = error is ValidationException
            ? error.message
            : describeError(error);
      });
    } finally {
      if (mounted) setState(() => _dryRunBusy = false);
    }
  }

  Future<void> _runDraftReplay() async {
    if (_replayBusy) return;
    final pid = _replayPolicyId.text.trim().isNotEmpty
        ? _replayPolicyId.text.trim()
        : (widget.editing?.id ?? '');
    final dsid = _replayDownstreamId.text.trim();
    if (pid.isEmpty && dsid.isEmpty) {
      setState(() => _replayError = '请填写历史分组 ID 或历史下游 ID 以筛选回放样本');
      return;
    }
    final since = int.tryParse(_replaySinceHours.text.trim());
    if (since == null || since < 1 || since > 720) {
      setState(() => _replayError = '回溯时长须为 1–720 的整数');
      return;
    }
    final limit = int.tryParse(_replayLimit.text.trim());
    if (limit == null || limit < 1 || limit > 100) {
      setState(() => _replayError = '样本上限须为 1–100 的整数');
      return;
    }
    final body = <String, dynamic>{
      'policy': _buildDraft(forDryRun: true).toWriteJson(),
      if (pid.isNotEmpty) 'policy_id': pid,
      if (dsid.isNotEmpty) 'downstream_id': dsid,
      'since_hours': since,
      'limit': limit,
    };
    setState(() {
      _replayBusy = true;
      _replayError = null;
    });
    try {
      final result = await widget.client.dryRunPolicyReplay(body);
      if (!mounted) return;
      setState(() {
        _replayResult = result;
      });
    } catch (error) {
      if (!mounted) return;
      setState(() {
        _replayError = error is ValidationException
            ? error.message
            : describeError(error);
      });
    } finally {
      if (mounted) setState(() => _replayBusy = false);
    }
  }

  Widget _replayControls() {
    final t = context.tokens;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Row(
          children: [
            Icon(Icons.history, size: 17, color: t.primaryInk),
            const SizedBox(width: 6),
            Text(
              '离线历史回放（只读）',
              style: TextStyle(
                fontSize: 13.5,
                fontWeight: FontWeight.w700,
                color: t.ink,
              ),
            ),
          ],
        ),
        const SizedBox(height: 6),
        Text(
          '用 request_logs 中的脱敏历史请求重放当前草稿：不占游标、不访问真实上游。名称和成员取当前草稿，历史时刻规则按样本时间求值，正文/请求头近似口径见结果说明。',
          style: TextStyle(fontSize: 12, height: 1.45, color: t.ink),
        ),
        const SizedBox(height: 12),
        FormRow2(
          LabeledField(
            label: '历史分组 ID（留空用当前分组）',
            hint: '新建分组时可手填已有分组 ID 取样',
            child: TextField(
              key: const Key('policy-replay-policy-id-field'),
              controller: _replayPolicyId,
              enabled: !_replayBusy,
              decoration: const InputDecoration(
                hintText: '留空取当前分组 ID',
                border: OutlineInputBorder(),
              ),
            ),
          ),
          LabeledField(
            label: '历史下游 ID（可选）',
            child: TextField(
              key: const Key('policy-replay-downstream-id-field'),
              controller: _replayDownstreamId,
              enabled: !_replayBusy,
              decoration: const InputDecoration(
                hintText: '填写后按下游进一步过滤',
                border: OutlineInputBorder(),
              ),
            ),
          ),
        ),
        const SizedBox(height: 14),
        FormRow2(
          LabeledField(
            label: '回溯时长（小时）',
            hint: '1–720，默认 24',
            child: TextField(
              key: const Key('policy-replay-since-hours-field'),
              controller: _replaySinceHours,
              enabled: !_replayBusy,
              keyboardType: TextInputType.number,
              decoration: const InputDecoration(border: OutlineInputBorder()),
            ),
          ),
          LabeledField(
            label: '样本上限',
            hint: '1–100，默认 50',
            child: TextField(
              key: const Key('policy-replay-limit-field'),
              controller: _replayLimit,
              enabled: !_replayBusy,
              keyboardType: TextInputType.number,
              decoration: const InputDecoration(border: OutlineInputBorder()),
            ),
          ),
        ),
        const SizedBox(height: 14),
        Align(
          alignment: Alignment.centerLeft,
          child: OutlinedButton.icon(
            key: const Key('policy-replay-run'),
            onPressed: _replayBusy ? null : _runDraftReplay,
            icon: const Icon(Icons.history, size: 17),
            label: const Text('运行离线历史回放'),
          ),
        ),
        if (_replayBusy)
          const Padding(
            padding: EdgeInsets.only(top: 12),
            child: LinearProgressIndicator(),
          ),
        if (_replayError != null) ...[
          const SizedBox(height: 10),
          Text(
            _replayError!,
            key: const Key('policy-replay-error-text'),
            style: TextStyle(fontSize: 12.5, color: t.danger),
          ),
        ],
        if (_replayResult != null) ...[
          const SizedBox(height: 14),
          PolicyReplayResultView(replay: _replayResult!),
        ],
      ],
    );
  }

  Widget _draftDryRunSection() {
    final t = context.tokens;
    return CollapsibleSection(
      key: const Key('policy-draft-dry-run-section'),
      icon: Icons.science_outlined,
      title: '草稿试算与改前对比',
      subtitle: '只读试算当前表单草稿，不写游标、不访问真实上游',
      initiallyExpanded: widget.initialUpstreams != null,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          LabeledField(
            label: '入口协议',
            child: StyledDropdown(
              key: const Key('policy-dry-run-protocol-field'),
              value: _dryRunProtocol,
              options: protocols,
              labelOf: protocolLabelZh,
              enabled: !_dryRunBusy,
              decoration: const InputDecoration(border: OutlineInputBorder()),
              onChanged: (value) {
                if (value == null) return;
                setState(() {
                  _dryRunProtocol = value;
                  _dryRunRevision++;
                });
              },
            ),
          ),
          const SizedBox(height: 14),
          JsonField(
            key: const Key('policy-dry-run-body-field'),
            label: '请求体 JSON（可选）',
            helper: '默认带 max_tokens: 64 与 messages，三个入口协议通用',
            controller: _dryRunBody,
            minLines: 3,
            maxLines: 8,
            onValidityChanged: (_) {},
          ),
          const SizedBox(height: 14),
          LabeledField(
            label: 'Headers JSON（可选）',
            child: TextField(
              key: const Key('policy-dry-run-headers-field'),
              controller: _dryRunHeaders,
              enabled: !_dryRunBusy,
              minLines: 1,
              maxLines: 4,
              decoration: const InputDecoration(
                hintText: '{"x-session-id":"demo-session"}',
                border: OutlineInputBorder(),
              ),
            ),
          ),
          const SizedBox(height: 14),
          Wrap(
            spacing: 10,
            runSpacing: 8,
            children: [
              OutlinedButton.icon(
                key: const Key('policy-dry-run-run'),
                onPressed: _dryRunBusy ? null : _runDraftDryRun,
                icon: const Icon(Icons.science_outlined, size: 17),
                label: const Text('试算草稿'),
              ),
              if (_isEdit && (widget.editing?.id.isNotEmpty ?? false))
                FilledButton.icon(
                  key: const Key('policy-dry-run-compare'),
                  onPressed: _dryRunBusy ? null : _runDraftCompare,
                  icon: const Icon(Icons.compare_arrows, size: 17),
                  label: const Text('改前 / 改后对比'),
                ),
            ],
          ),
          if (_dryRunBusy)
            const Padding(
              padding: EdgeInsets.only(top: 14),
              child: LinearProgressIndicator(),
            ),
          if (_dryRunError != null) ...[
            const SizedBox(height: 12),
            Text(
              _dryRunError!,
              style: TextStyle(fontSize: 12.5, color: t.danger),
            ),
          ],
          if (_draftSelection != null) ...[
            const SizedBox(height: 16),
            Container(
              padding: const EdgeInsets.all(12),
              decoration: BoxDecoration(
                color: t.bg,
                borderRadius: BorderRadius.circular(10),
                border: Border.all(color: t.border),
              ),
              child: SelectionResultView(selection: _draftSelection!),
            ),
          ],
          if (_draftCompare != null) ...[
            const SizedBox(height: 16),
            PolicyDryRunCompareView(compare: _draftCompare!),
          ],
          const Divider(height: 30),
          _replayControls(),
        ],
      ),
    );
  }

  Future<void> _openRevisions() async {
    final editing = widget.editing;
    if (editing == null || editing.id.isEmpty) return;
    final result = await showDialog<(Policy, int)>(
      context: context,
      builder: (_) => _PolicyRevisionsDialog(
        client: widget.client,
        policy: editing,
        upstreams: widget.upstreams,
        hasUnsavedChanges: _dirty,
      ),
    );
    if (result == null || !mounted) return;
    final (fresh, revision) = result;
    _applyFreshPolicy(fresh);
    widget.onRolledBack?.call(fresh, revision);
    if (!mounted) return;
    showInfo(context, '已回滚到版本 v$revision');
  }

  void _applyFreshPolicy(Policy fresh) {
    final source = fresh;
    _name.text = source.name;
    _note.text = source.note;
    final config = source.config;
    _maxAttempts.text = '${config?.maxAttempts ?? 0}';
    _retryBackoff.text = '${config?.retryBackoffMs ?? 0}';
    _adaptiveHalfLife.text = '${config?.adaptive?.halfLifeSeconds ?? 300}';
    _adaptiveMinSamples.text = '${config?.adaptive?.minSamples ?? 3}';
    _adaptiveExploreEvery.text = '${config?.adaptive?.exploreEvery ?? 16}';
    _adaptiveOutputTokens.text =
        '${config?.adaptive?.defaultOutputTokens ?? 1024}';
    _adaptivePerformanceMargin.text =
        '${config?.adaptive?.performanceMargin ?? 0}';
    _affinityHeaders.text = config?.affinity?.headers.join(', ') ?? '';
    _affinityBodyPaths.text = config?.affinity?.bodyPaths.join(', ') ?? '';
    _affinityMinPrefixChars.text =
        '${config?.affinity?.minPrefixChars ?? 4000}';
    _affinityMaxPrefixChars.text =
        '${config?.affinity?.maxPrefixChars ?? 32768}';
    _affinityIdleTtlSeconds.text =
        '${config?.affinity?.idleTtlSeconds ?? 3600}';
    _costCurrency.text = config?.cost?.currency ?? '';
    _costOutputTokens.text =
        '${_costOutputEstimate(config?.cost?.defaultOutputTokens)}';
    _costCacheReadTokens.text = '${config?.cost?.defaultCacheReadTokens ?? 0}';
    final retryPolicy = config?.retryPolicy;
    _retryStatusRanges.text = config?.retryStatusRanges ?? '';
    _maxRetryWait.text = '${retryPolicy?.maxWaitMs ?? 5000}';
    _billingCooldown.text = '${retryPolicy?.billingCooldownSeconds ?? 1800}';
    _rateLimitCooldown.text = '${retryPolicy?.rateLimitCooldownSeconds ?? 0}';
    _allowSecondPass = retryPolicy?.allowSecondPass ?? true;
    for (final category in _retryPolicyCategories) {
      final limit = retryPolicy?.perConditionMaxRetries[category];
      _conditionLimitControllers[category]!.text = limit == null
          ? ''
          : '$limit';
    }
    _backoffInitialMs.text = '${retryPolicy?.backoff?.initialMs ?? 200}';
    _backoffMaxMs.text = '${retryPolicy?.backoff?.maxMs ?? 5000}';
    _backoffMultiplier.text = '${retryPolicy?.backoff?.multiplier ?? 2}';
    _backoffJitterRatio.text = '${retryPolicy?.backoff?.jitterRatio ?? 0}';
    setState(() {
      _mode = source.mode;
      _retryPolicyEnabled = retryPolicy != null;
      _respectRetryAfter = retryPolicy?.respectRetryAfter ?? true;
      _exponentialBackoff = retryPolicy?.backoff != null;
      _retryPolicyError = null;
      _affinityExtraError = null;
      _affinityFallback = config?.affinity?.fallback ?? 'failover';
      _affinityAutoPrefixHash = config?.affinity?.autoPrefixHash ?? false;
      _affinityScopeByDownstream = config?.affinity?.scopeByDownstream ?? true;
      _affinityPinMode = _pinModeFromValue(config?.affinity?.pinEnabled);
      _retryOn
        ..clear()
        ..addAll(config?.retryOn ?? retryConditions);
      _ruleConfig =
          config?.rule ??
          const RuleConfig(unmatched: 'reject', fallbackOrder: 'failover');
      _bindings.clear();
      for (final controller in _weightControllers.values) {
        controller.removeListener(_changed);
        controller.dispose();
      }
      _weightControllers.clear();
      for (final binding in _initialBindingsFor(source)) {
        _bindings.add(binding);
        _weightControllers[binding.upstreamId] = TextEditingController(
          text: '${binding.weight}',
        )..addListener(_changed);
      }
      _dirty = false;
      _ruleError = null;
      _retryError = null;
      _upstreamsError = null;
    });
    widget.onDirtyChanged?.call(false);
  }

  List<PolicyUpstreamBinding> _initialBindingsFor(Policy policy) {
    final result = <PolicyUpstreamBinding>[];
    final seen = <String>{};
    for (final binding in policy.upstreams) {
      if (!seen.add(binding.upstreamId)) continue;
      final upstream = widget.upstreams
          .where((item) => item.id == binding.upstreamId)
          .firstOrNull;
      result.add(binding.copyWith(upstream: upstream ?? binding.upstream));
    }
    return result;
  }

  Widget _protocolMixedBanner() {
    final t = context.tokens;
    final protocols = _sortedMemberProtocols.map(protocolLabel).join('、');
    return Container(
      key: const Key('policy-protocol-mixed-banner'),
      padding: const EdgeInsets.all(14),
      decoration: BoxDecoration(
        color: t.dangerSoft,
        border: Border.all(color: t.danger),
        borderRadius: BorderRadius.circular(10),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Icon(Icons.warning_amber_rounded, size: 18, color: t.dangerInk),
              const SizedBox(width: 8),
              Text(
                '协议混用警告',
                style: TextStyle(
                  fontSize: 13.5,
                  fontWeight: FontWeight.w700,
                  color: t.dangerInk,
                ),
              ),
            ],
          ),
          const SizedBox(height: 6),
          Text(
            '当前分组包含不同协议的上游：$protocols。Relay 仅支持同类型协议转发，请移除异协议成员（或调整成员上游协议）收敛为单一协议后再保存。',
            style: TextStyle(fontSize: 12.5, color: t.dangerInk, height: 1.45),
          ),
        ],
      ),
    );
  }

  Widget _upstreamsSection() => CollapsibleSection(
    key: const Key('policy-upstreams-section'),
    icon: Icons.arrow_circle_up_outlined,
    title: '上游模型',
    subtitle: '${_bindings.length} 个已选成员 · 只管理上游目录与数量',
    initiallyExpanded: true,
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        if (_lockedMemberProtocol != null)
          Padding(
            padding: const EdgeInsets.only(bottom: 10),
            child: Row(
              key: const Key('policy-protocol-lock-hint'),
              children: [
                Icon(
                  Icons.lock_outline,
                  size: 15,
                  color: context.tokens.primaryInk,
                ),
                const SizedBox(width: 6),
                Expanded(
                  child: Text(
                    '当前分组已锁定协议：${protocolLabel(_lockedMemberProtocol!)}，异协议上游不可勾选',
                    style: TextStyle(
                      fontSize: 12,
                      color: context.tokens.primaryInk,
                    ),
                  ),
                ),
              ],
            ),
          ),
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
    final lockedProtocol = _lockedMemberProtocol;
    final lockedOut =
        lockedProtocol != null && upstream.protocol != lockedProtocol;
    return Material(
      color: selected
          ? t.primarySoft
          : lockedOut
          ? t.bg
          : t.surface,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(9),
        side: BorderSide(color: selected ? t.primary : t.border),
      ),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        key: Key('policy-upstream-card-${upstream.id}'),
        onTap: (_busy || lockedOut)
            ? null
            : () => _setSelected(upstream, !selected),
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
                        onChanged: (_busy || lockedOut)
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
                        color: lockedOut ? t.faint : t.ink,
                      ),
                    ),
                  ),
                  if (lockedOut)
                    Tooltip(
                      message:
                          '当前分组已锁定为 ${protocolLabel(lockedProtocol)}，不能混入 ${protocolLabel(upstream.protocol)}',
                      child: Icon(
                        Icons.lock_outline,
                        key: Key('policy-upstream-locked-${upstream.id}'),
                        size: 14,
                        color: t.faint,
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
                : () => _removeBindingAt(index),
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

String _formatRevisionTime(DateTime? value) {
  if (value == null) return '—';
  final local = value.toLocal();
  String pad(int v) => v.toString().padLeft(2, '0');
  return '${local.year.toString().padLeft(4, '0')}-${pad(local.month)}-'
      '${pad(local.day)} ${pad(local.hour)}:${pad(local.minute)}:${pad(local.second)}';
}

class _PolicyRevisionsDialog extends StatefulWidget {
  const _PolicyRevisionsDialog({
    required this.client,
    required this.policy,
    required this.upstreams,
    this.hasUnsavedChanges = false,
  });

  final ApiClient client;
  final Policy policy;
  final List<Upstream> upstreams;
  final bool hasUnsavedChanges;

  @override
  State<_PolicyRevisionsDialog> createState() => _PolicyRevisionsDialogState();
}

class _PolicyRevisionsDialogState extends State<_PolicyRevisionsDialog> {
  bool _loading = true;
  Object? _error;
  List<PolicyRevision> _revisions = const [];
  final Set<int> _expanded = {};
  int? _rollbackBusy;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      final revisions = await widget.client.listPolicyRevisions(
        widget.policy.id,
      );
      if (!mounted) return;
      setState(() {
        _revisions = revisions;
        _loading = false;
      });
    } catch (error) {
      if (!mounted) return;
      setState(() {
        _error = error;
        _loading = false;
      });
    }
  }

  String _upstreamLabel(String upstreamId, Map<String, dynamic> item) {
    final declared = item['upstream_name'];
    if (declared is String && declared.isNotEmpty) return declared;
    for (final upstream in widget.upstreams) {
      if (upstream.id == upstreamId) return upstream.name;
    }
    return upstreamId.length > 8
        ? '${upstreamId.substring(0, 8)}…'
        : upstreamId;
  }

  Future<void> _rollback(PolicyRevision revision) async {
    if (_rollbackBusy != null) return;
    final ok = await confirm(
      context,
      title: '回滚到历史版本',
      message:
          '确定将分组回滚到 v${revision.revision}？回滚本身会生成一个新版本记录。'
          '${widget.hasUnsavedChanges ? '当前表单存在未保存的本地修改，确认回滚会将其覆盖丢弃。' : ''}',
      confirmLabel: '确认回滚',
    );
    if (!ok || !mounted) return;
    setState(() => _rollbackBusy = revision.revision);
    try {
      await widget.client.rollbackPolicy(widget.policy.id, revision.revision);
      final fresh = await widget.client.getPolicy(widget.policy.id);
      if (!mounted) return;
      Navigator.of(context).pop((fresh, revision.revision));
    } catch (error) {
      if (!mounted) return;
      setState(() => _rollbackBusy = null);
      showError(context, error);
    }
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return AlertDialog(
      title: const Text('版本历史'),
      content: SizedBox(
        width: 640,
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxHeight: 480),
          child: _buildBody(context, t),
        ),
      ),
      actions: [
        TextButton(
          onPressed: _rollbackBusy != null
              ? null
              : () => Navigator.of(context).pop(),
          child: const Text('关闭'),
        ),
      ],
    );
  }

  Widget _buildBody(BuildContext context, AppTokens t) {
    if (_loading) {
      return const SizedBox(
        height: 160,
        child: Center(child: CircularProgressIndicator()),
      );
    }
    if (_error != null) {
      return Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(describeError(_error!), style: TextStyle(color: t.danger)),
          const SizedBox(height: 10),
          TextButton(onPressed: _load, child: const Text('重试')),
        ],
      );
    }
    if (_revisions.isEmpty) {
      return SizedBox(
        height: 100,
        child: Center(
          child: Text('暂无版本历史记录', style: TextStyle(color: t.faint)),
        ),
      );
    }
    return ListView.separated(
      shrinkWrap: true,
      itemCount: _revisions.length,
      separatorBuilder: (_, _) => const SizedBox(height: 8),
      itemBuilder: (context, index) {
        final item = _revisions[index];
        final expanded = _expanded.contains(item.revision);
        final upstreams = item.upstreams;
        return Container(
          key: Key('policy-revision-item-${item.revision}'),
          padding: const EdgeInsets.all(12),
          decoration: BoxDecoration(
            color: t.bg,
            borderRadius: BorderRadius.circular(10),
            border: Border.all(color: t.border),
          ),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Wrap(
                spacing: 10,
                runSpacing: 6,
                crossAxisAlignment: WrapCrossAlignment.center,
                children: [
                  Text(
                    'v${item.revision}',
                    style: TextStyle(
                      fontSize: 14,
                      fontWeight: FontWeight.w700,
                      color: t.ink,
                    ),
                  ),
                  Text(
                    _formatRevisionTime(item.createdAt),
                    style: TextStyle(fontSize: 12, color: t.faint),
                  ),
                ],
              ),
              if (item.summary.isNotEmpty) ...[
                const SizedBox(height: 6),
                for (final line in item.summary)
                  Padding(
                    padding: const EdgeInsets.only(top: 2),
                    child: Text(
                      line,
                      style: TextStyle(
                        fontSize: 12.5,
                        color: t.ink,
                        height: 1.35,
                      ),
                    ),
                  ),
              ],
              const SizedBox(height: 6),
              Text(
                '模式：${policyModeLabelZh(item.mode)} · 成员数：${item.upstreamCount} 个',
                style: TextStyle(fontSize: 12, color: t.dim),
              ),
              if (expanded) ...[
                const SizedBox(height: 6),
                if (upstreams.isEmpty)
                  Text(
                    '快照无上游成员',
                    style: TextStyle(fontSize: 12, color: t.faint),
                  )
                else
                  Wrap(
                    spacing: 6,
                    runSpacing: 4,
                    children: [
                      for (final entry in upstreams)
                        StatusPill(
                          label:
                              '${_upstreamLabel('${entry['upstream_id'] ?? ''}', entry)}${entry['enabled'] == false ? '（已停用）' : ''}',
                          color: t.primaryInk,
                          background: t.primarySoft,
                        ),
                    ],
                  ),
              ],
              const SizedBox(height: 6),
              Wrap(
                spacing: 8,
                runSpacing: 4,
                children: [
                  TextButton(
                    key: Key('policy-snapshot-${item.revision}'),
                    onPressed: () => setState(() {
                      if (!_expanded.add(item.revision)) {
                        _expanded.remove(item.revision);
                      }
                    }),
                    child: Text(expanded ? '收起快照' : '查看快照'),
                  ),
                  OutlinedButton(
                    key: Key('policy-rollback-${item.revision}'),
                    onPressed: _rollbackBusy != null
                        ? null
                        : () => _rollback(item),
                    child: _rollbackBusy == item.revision
                        ? const SizedBox(
                            width: 14,
                            height: 14,
                            child: CircularProgressIndicator(strokeWidth: 2),
                          )
                        : const Text('回滚到此版本'),
                  ),
                ],
              ),
            ],
          ),
        );
      },
    );
  }
}

class _CapabilitiesContent extends StatelessWidget {
  const _CapabilitiesContent({required this.members});

  static const explanation = '混合组可保存；带显式图片或档位的请求只调度到满足条件的成员，未指定需求仍按分组策略选择。';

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
