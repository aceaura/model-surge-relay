import 'dart:convert';

import 'package:flutter/material.dart';

import '../models.dart';
import '../theme.dart';
import '../ui/form_page.dart';
import '../ui/styled_dropdown.dart';

const _unmatchedOptions = ['reject', 'all'];
const _fallbackOptions = [
  'failover',
  'round_robin',
  'random',
  'weighted_random',
  'weighted_round_robin',
  'least_inflight',
  'adaptive',
  'quota_aware',
  'cost_first',
  'session_affinity',
];
const _conditionSources = ['protocol', 'stream', 'text', 'header', 'body'];
const _conditionOps = [
  'exists',
  'eq',
  'neq',
  'in',
  'contains',
  'prefix',
  'suffix',
  'gt',
  'gte',
  'lt',
  'lte',
  'regex',
];
const _sensitiveHeaders = {
  'authorization',
  'proxy-authorization',
  'cookie',
  'set-cookie',
  'x-api-key',
  'api-key',
  'x-auth-token',
  'x-access-token',
};

String _unmatchedLabel(String value) => switch (value) {
  'reject' => '拒绝未匹配请求',
  'all' => '使用全部候选',
  _ => value,
};

dynamic _conditionInputValue(String text) {
  try {
    return jsonDecode(text);
  } on FormatException {
    return text;
  }
}

String _editableValue(Object? value) {
  if (value == null) return '';
  return value is String ? value : jsonEncode(value);
}

List<String> _commaSeparated(String text) => [
  for (final item in text.split(RegExp(r'[,，]')))
    if (item.trim().isNotEmpty) item.trim(),
];

/// 规则路由的结构化草稿编辑器。控件状态独立于父表单单次重建，规则顺序即保存顺序。
class PolicyRuleEditor extends StatefulWidget {
  const PolicyRuleEditor({
    super.key,
    required this.initialValue,
    required this.onChanged,
    this.enabled = true,
  });

  final RuleConfig initialValue;
  final ValueChanged<RuleConfig> onChanged;
  final bool enabled;

  @override
  State<PolicyRuleEditor> createState() => _PolicyRuleEditorState();
}

class _PolicyRuleEditorState extends State<PolicyRuleEditor> {
  late final List<_RuleDraft> _rules = [
    for (final rule in widget.initialValue.rules) _RuleDraft(rule),
  ];
  late String _unmatched =
      _unmatchedOptions.contains(widget.initialValue.unmatched)
      ? widget.initialValue.unmatched
      : 'reject';
  late String _fallbackOrder =
      _fallbackOptions.contains(widget.initialValue.fallbackOrder)
      ? widget.initialValue.fallbackOrder
      : 'failover';

  RuleConfig get _value => RuleConfig(
    rules: [for (final rule in _rules) rule.value],
    unmatched: _unmatched,
    fallbackOrder: _fallbackOrder,
  );

  void _commit() => widget.onChanged(_value);

  void _mutate(VoidCallback change) {
    setState(change);
    _commit();
  }

  void _textChanged() => _mutate(() {});

  void _addRule() => _mutate(() => _rules.add(_RuleDraft(null)));

  void _removeRule(int index) => _mutate(() {
    _rules.removeAt(index).dispose();
  });

  void _moveRule(int index, int delta) {
    final target = index + delta;
    if (target < 0 || target >= _rules.length) return;
    _mutate(() {
      final rule = _rules.removeAt(index);
      _rules.insert(target, rule);
    });
  }

  String? _validateRuleName(String? value) =>
      value == null || value.trim().isEmpty ? '规则名称不能为空' : null;

  String? _validateConditionKey(_ConditionDraft condition, String? value) {
    final key = (value ?? '').trim();
    if (condition.source == 'header') {
      if (key.isEmpty) return 'Header key 不能为空';
      if (_sensitiveHeaders.contains(key.toLowerCase())) {
        return '该 Header 涉及凭据，不能用于规则';
      }
    } else if (condition.source == 'body' &&
        key.isNotEmpty &&
        !key.startsWith('/')) {
      return 'Body key 必须为空或以 / 开头';
    }
    return null;
  }

  String? _validateConditionValue(_ConditionDraft condition, String? value) {
    if (!const {'gt', 'gte', 'lt', 'lte'}.contains(condition.op)) return null;
    final parsed = _conditionInputValue(value ?? '');
    return parsed is num ? null : '数值比较必须使用数值';
  }

  String? _validateTagKey(_RuleDraft rule, _TagDraft tag, String? value) {
    final key = (value ?? '').trim();
    if (key.isEmpty) return '标签 key 不能为空';
    final duplicate = rule.tags.any(
      (other) => !identical(other, tag) && other.key.text.trim() == key,
    );
    return duplicate ? '标签 key 不能重复' : null;
  }

  @override
  void dispose() {
    for (final rule in _rules) {
      rule.dispose();
    }
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        FormRow2(
          LabeledField(
            label: '未匹配请求',
            hint: '没有任何规则命中时的处理方式',
            child: StyledDropdownFormField(
              key: const Key('policy-rule-unmatched-field'),
              value: _unmatched,
              options: _unmatchedOptions,
              labelOf: _unmatchedLabel,
              enabled: widget.enabled,
              decoration: const InputDecoration(border: OutlineInputBorder()),
              onChanged: (value) {
                if (value == null) return;
                _mutate(() => _unmatched = value);
              },
            ),
          ),
          LabeledField(
            label: '后备调度模式',
            hint: '仅“使用全部候选”时生效；不能递归使用规则路由',
            child: StyledDropdownFormField(
              key: const Key('policy-rule-fallback-field'),
              value: _fallbackOrder,
              options: _fallbackOptions,
              labelOf: policyModeLabel,
              tooltipOf: policyModeDescription,
              enabled: widget.enabled && _unmatched == 'all',
              decoration: const InputDecoration(border: OutlineInputBorder()),
              onChanged: (value) {
                if (value == null) return;
                _mutate(() => _fallbackOrder = value);
              },
            ),
          ),
        ),
        const SizedBox(height: 22),
        Divider(height: 1, color: t.border),
        const SizedBox(height: 18),
        FormSection(
          title: '匹配规则',
          desc: '从上到下计算，首条命中即停止；同一规则内的条件须全部满足。',
          trailing: TextButton.icon(
            key: const Key('policy-rule-add'),
            onPressed: widget.enabled ? _addRule : null,
            icon: const Icon(Icons.add, size: 17),
            label: const Text('添加规则'),
          ),
          child: _rules.isEmpty
              ? Container(
                  key: const Key('policy-rule-empty'),
                  padding: const EdgeInsets.symmetric(
                    horizontal: 14,
                    vertical: 16,
                  ),
                  decoration: BoxDecoration(
                    color: t.bg,
                    border: Border.all(color: t.border),
                    borderRadius: BorderRadius.circular(10),
                  ),
                  child: Text(
                    '暂无规则。请添加规则；未命中时按上方设置处理。',
                    textAlign: TextAlign.center,
                    style: TextStyle(fontSize: 12.5, color: t.faint),
                  ),
                )
              : Column(
                  children: [
                    for (var index = 0; index < _rules.length; index++) ...[
                      if (index > 0) const SizedBox(height: 10),
                      _ruleEditor(index),
                    ],
                  ],
                ),
        ),
      ],
    );
  }

  Widget _ruleEditor(int index) {
    final rule = _rules[index];
    final t = context.tokens;
    return Container(
      key: ValueKey(rule),
      padding: const EdgeInsets.fromLTRB(12, 8, 8, 12),
      decoration: BoxDecoration(
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(10),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Row(
            children: [
              Text(
                '规则 ${index + 1}',
                style: TextStyle(
                  fontSize: 13,
                  fontWeight: FontWeight.w700,
                  color: t.ink,
                ),
              ),
              const SizedBox(width: 8),
              Text('首条命中', style: TextStyle(fontSize: 11.5, color: t.faint)),
              const Spacer(),
              IconButton(
                key: Key('policy-rule-up-$index'),
                tooltip: '上移规则',
                visualDensity: VisualDensity.compact,
                onPressed: widget.enabled && index > 0
                    ? () => _moveRule(index, -1)
                    : null,
                icon: const Icon(Icons.arrow_upward, size: 18),
              ),
              IconButton(
                key: Key('policy-rule-down-$index'),
                tooltip: '下移规则',
                visualDensity: VisualDensity.compact,
                onPressed: widget.enabled && index < _rules.length - 1
                    ? () => _moveRule(index, 1)
                    : null,
                icon: const Icon(Icons.arrow_downward, size: 18),
              ),
              IconButton(
                key: Key('policy-rule-remove-$index'),
                tooltip: '删除规则',
                visualDensity: VisualDensity.compact,
                onPressed: widget.enabled ? () => _removeRule(index) : null,
                icon: const Icon(Icons.delete_outline, size: 18),
              ),
            ],
          ),
          LabeledField(
            label: '规则名称',
            child: TextFormField(
              key: Key('policy-rule-name-$index'),
              controller: rule.name,
              enabled: widget.enabled,
              decoration: const InputDecoration(
                hintText: '例如 中国区工具请求',
                border: OutlineInputBorder(),
              ),
              validator: _validateRuleName,
              onChanged: (_) => _textChanged(),
            ),
          ),
          const SizedBox(height: 14),
          Divider(height: 1, color: t.border),
          const SizedBox(height: 10),
          FormSection(
            title: '请求条件',
            desc: rule.conditions.isEmpty ? '无条件时，所有请求都会命中此规则。' : null,
            trailing: TextButton(
              key: Key('policy-rule-condition-add-$index'),
              onPressed: widget.enabled
                  ? () => _mutate(rule.addCondition)
                  : null,
              child: const Text('添加条件'),
            ),
            child: Column(
              children: [
                for (
                  var conditionIndex = 0;
                  conditionIndex < rule.conditions.length;
                  conditionIndex++
                ) ...[
                  if (conditionIndex > 0) const SizedBox(height: 8),
                  _conditionEditor(index, conditionIndex),
                ],
              ],
            ),
          ),
          const SizedBox(height: 14),
          Divider(height: 1, color: t.border),
          const SizedBox(height: 10),
          _whereEditor(index, rule),
        ],
      ),
    );
  }

  Widget _conditionEditor(int ruleIndex, int conditionIndex) {
    final condition = _rules[ruleIndex].conditions[conditionIndex];
    final t = context.tokens;
    final hasKey = condition.source == 'header' || condition.source == 'body';
    return Container(
      key: ValueKey(condition),
      padding: const EdgeInsets.fromLTRB(10, 6, 6, 10),
      decoration: BoxDecoration(
        color: t.bg,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(8),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Row(
            children: [
              Text(
                '条件 ${conditionIndex + 1}',
                style: TextStyle(fontSize: 12, color: t.dim),
              ),
              const Spacer(),
              IconButton(
                key: Key(
                  'policy-rule-condition-remove-$ruleIndex-$conditionIndex',
                ),
                tooltip: '删除条件',
                visualDensity: VisualDensity.compact,
                onPressed: widget.enabled
                    ? () => _mutate(
                        () => _rules[ruleIndex].removeCondition(conditionIndex),
                      )
                    : null,
                icon: const Icon(Icons.close, size: 17),
              ),
            ],
          ),
          FormRow2(
            LabeledField(
              label: '来源',
              child: StyledDropdownFormField(
                key: Key(
                  'policy-rule-condition-source-$ruleIndex-$conditionIndex',
                ),
                value: condition.source,
                options: _conditionSources,
                enabled: widget.enabled,
                decoration: const InputDecoration(border: OutlineInputBorder()),
                onChanged: (value) {
                  if (value == null) return;
                  _mutate(() => condition.source = value);
                },
              ),
            ),
            LabeledField(
              label: '操作符',
              child: StyledDropdownFormField(
                key: Key('policy-rule-condition-op-$ruleIndex-$conditionIndex'),
                value: condition.op,
                options: _conditionOps,
                enabled: widget.enabled,
                decoration: const InputDecoration(border: OutlineInputBorder()),
                onChanged: (value) {
                  if (value == null) return;
                  _mutate(() => condition.op = value);
                },
              ),
            ),
          ),
          if (hasKey) ...[
            const SizedBox(height: 10),
            LabeledField(
              label: condition.source == 'header'
                  ? 'Header key'
                  : 'Body JSON Pointer',
              hint: condition.source == 'body' ? '空字符串表示整个请求 Body' : null,
              child: TextFormField(
                key: Key(
                  'policy-rule-condition-key-$ruleIndex-$conditionIndex',
                ),
                controller: condition.key,
                enabled: widget.enabled,
                decoration: InputDecoration(
                  hintText: condition.source == 'header'
                      ? '例如 x-region'
                      : '例如 /user/region',
                  border: const OutlineInputBorder(),
                ),
                validator: (value) => _validateConditionKey(condition, value),
                onChanged: (_) => _textChanged(),
              ),
            ),
          ],
          if (condition.op != 'exists') ...[
            const SizedBox(height: 10),
            LabeledField(
              label: '匹配值',
              hint: '支持字面字符串或 JSON 值，例如 cn、5、true、["a","b"]',
              child: TextFormField(
                key: Key(
                  'policy-rule-condition-value-$ruleIndex-$conditionIndex',
                ),
                controller: condition.valueText,
                enabled: widget.enabled,
                decoration: const InputDecoration(border: OutlineInputBorder()),
                validator: (value) => _validateConditionValue(condition, value),
                onChanged: (_) => _textChanged(),
              ),
            ),
          ],
        ],
      ),
    );
  }

  Widget _whereEditor(int index, _RuleDraft rule) => FormSection(
    title: '元数据过滤',
    desc: '按上游元数据进一步筛选候选；留空表示不限制。',
    trailing: TextButton(
      key: Key('policy-rule-where-tag-add-$index'),
      onPressed: widget.enabled ? () => _mutate(rule.addTag) : null,
      child: const Text('添加标签'),
    ),
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        FormRow2(
          _listField(
            key: Key('policy-rule-where-regions-$index'),
            label: '区域',
            hint: '逗号分隔，例如 cn, us',
            controller: rule.regions,
          ),
          _listField(
            key: Key('policy-rule-where-compliance-$index'),
            label: '合规',
            hint: '逗号分隔',
            controller: rule.compliance,
          ),
        ),
        const SizedBox(height: 10),
        _listField(
          key: Key('policy-rule-where-capabilities-$index'),
          label: '能力',
          hint: '逗号分隔，例如 tools, vision',
          controller: rule.capabilities,
        ),
        if (rule.tags.isNotEmpty) ...[
          const SizedBox(height: 12),
          for (var tagIndex = 0; tagIndex < rule.tags.length; tagIndex++) ...[
            if (tagIndex > 0) const SizedBox(height: 8),
            _tagEditor(index, tagIndex),
          ],
        ],
      ],
    ),
  );

  Widget _listField({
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
      enabled: widget.enabled,
      decoration: const InputDecoration(border: OutlineInputBorder()),
      onChanged: (_) => _textChanged(),
    ),
  );

  Widget _tagEditor(int ruleIndex, int tagIndex) {
    final rule = _rules[ruleIndex];
    final tag = rule.tags[tagIndex];
    return Row(
      key: ValueKey(tag),
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Expanded(
          child: FormRow2(
            LabeledField(
              label: '标签 key',
              child: TextFormField(
                key: Key('policy-rule-where-tag-key-$ruleIndex-$tagIndex'),
                controller: tag.key,
                enabled: widget.enabled,
                decoration: const InputDecoration(border: OutlineInputBorder()),
                validator: (value) => _validateTagKey(rule, tag, value),
                onChanged: (_) => _textChanged(),
              ),
            ),
            LabeledField(
              label: '标签 value',
              child: TextFormField(
                key: Key('policy-rule-where-tag-value-$ruleIndex-$tagIndex'),
                controller: tag.value,
                enabled: widget.enabled,
                decoration: const InputDecoration(border: OutlineInputBorder()),
                onChanged: (_) => _textChanged(),
              ),
            ),
          ),
        ),
        IconButton(
          key: Key('policy-rule-where-tag-remove-$ruleIndex-$tagIndex'),
          tooltip: '删除标签',
          visualDensity: VisualDensity.compact,
          onPressed: widget.enabled
              ? () => _mutate(() => rule.removeTag(tagIndex))
              : null,
          icon: const Icon(Icons.close, size: 17),
        ),
      ],
    );
  }
}

class _RuleDraft {
  _RuleDraft(RuleDefinition? initial)
    : name = TextEditingController(text: initial?.name ?? ''),
      conditions = [
        for (final condition in initial?.when ?? const <RuleCondition>[])
          _ConditionDraft(condition),
      ],
      regions = TextEditingController(
        text: initial?.where.regions.join(', ') ?? '',
      ),
      compliance = TextEditingController(
        text: initial?.where.compliance.join(', ') ?? '',
      ),
      capabilities = TextEditingController(
        text: initial?.where.capabilities.join(', ') ?? '',
      ),
      tags = [
        for (final entry
            in initial?.where.tags.entries ??
                const <MapEntry<String, dynamic>>[])
          _TagDraft(entry),
      ];

  final TextEditingController name;
  final List<_ConditionDraft> conditions;
  final TextEditingController regions;
  final TextEditingController compliance;
  final TextEditingController capabilities;
  final List<_TagDraft> tags;

  RuleDefinition get value => RuleDefinition(
    name: name.text.trim(),
    when: [for (final condition in conditions) condition.value],
    where: RuleWhere(
      regions: _commaSeparated(regions.text),
      compliance: _commaSeparated(compliance.text),
      capabilities: _commaSeparated(capabilities.text),
      tags: {
        for (final tag in tags)
          if (tag.key.text.trim().isNotEmpty)
            tag.key.text.trim(): tag.value.text,
      },
    ),
  );

  void addCondition() => conditions.add(_ConditionDraft(null));

  void removeCondition(int index) => conditions.removeAt(index).dispose();

  void addTag() => tags.add(_TagDraft(null));

  void removeTag(int index) => tags.removeAt(index).dispose();

  void dispose() {
    name.dispose();
    for (final condition in conditions) {
      condition.dispose();
    }
    regions.dispose();
    compliance.dispose();
    capabilities.dispose();
    for (final tag in tags) {
      tag.dispose();
    }
  }
}

class _ConditionDraft {
  _ConditionDraft(RuleCondition? initial)
    : source = _conditionSources.contains(initial?.source)
          ? initial!.source
          : 'protocol',
      op = _conditionOps.contains(initial?.op) ? initial!.op : 'eq',
      key = TextEditingController(text: initial?.key ?? ''),
      valueText = TextEditingController(
        text: initial == null ? '' : _initialConditionValue(initial),
      );

  String source;
  String op;
  final TextEditingController key;
  final TextEditingController valueText;

  static String _initialConditionValue(RuleCondition condition) {
    if (condition.op == 'exists') return '';
    if (condition.op == 'in' &&
        (condition.values.isNotEmpty || condition.value == null)) {
      return jsonEncode(condition.values);
    }
    return _editableValue(condition.value);
  }

  RuleCondition get value {
    final parsed = _conditionInputValue(valueText.text);
    final listValue = op == 'in' && parsed is List;
    return RuleCondition(
      source: source,
      key: source == 'header' || source == 'body' ? key.text.trim() : '',
      op: op,
      value: op == 'exists' || listValue ? null : parsed,
      values: listValue ? List<dynamic>.from(parsed) : const [],
    );
  }

  void dispose() {
    key.dispose();
    valueText.dispose();
  }
}

class _TagDraft {
  _TagDraft(MapEntry<String, dynamic>? initial)
    : key = TextEditingController(text: initial?.key ?? ''),
      value = TextEditingController(text: _editableValue(initial?.value));

  final TextEditingController key;
  final TextEditingController value;

  void dispose() {
    key.dispose();
    value.dispose();
  }
}
