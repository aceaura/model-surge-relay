import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/collapsible_section.dart';
import '../ui/draft_guard.dart';
import '../ui/feedback.dart';
import '../ui/form_page.dart';
import '../ui/styled_dropdown.dart';

String policyModeLabel(String mode) => switch (mode) {
  'failover' => '故障转移',
  'round_robin' => '轮询',
  'custom' => '自定义',
  _ => mode.isEmpty ? '未知模式' : mode,
};

String selectionOrderLabel(String order) => switch (order) {
  'failover' => '故障转移',
  'round_robin' => '轮询',
  _ => order.isEmpty ? '未知顺序' : order,
};

/// 下游出口的内联创建/编辑表单。名称、备注、启停与唯一 policy_id 作为
/// 一个 DownstreamDraft 一次提交；拷贝创建沿用配置但使用新的公开名称。
class DownstreamForm extends StatefulWidget {
  const DownstreamForm({
    super.key,
    required this.client,
    required this.policies,
    required this.onDone,
    this.editing,
    this.copyFrom,
    this.onDirtyChanged,
    this.onBusyChanged,
  });

  final ApiClient client;
  final List<Policy> policies;

  /// true=保存成功（宿主刷新列表），false=取消编辑。
  final ValueChanged<bool> onDone;
  final Downstream? editing;
  final Downstream? copyFrom;
  final ValueChanged<bool>? onDirtyChanged;
  final ValueChanged<bool>? onBusyChanged;

  @override
  State<DownstreamForm> createState() => _DownstreamFormState();
}

class _DownstreamFormState extends State<DownstreamForm> {
  final _formKey = GlobalKey<FormState>();

  Downstream? get _source => widget.editing ?? widget.copyFrom;
  bool get _isEdit => widget.editing != null;

  String get _initialName =>
      widget.editing?.name ??
      (widget.copyFrom == null ? '' : '${widget.copyFrom!.name}-copy');

  late final TextEditingController _name = TextEditingController(
    text: _initialName,
  );
  late final TextEditingController _note = TextEditingController(
    text: _source?.note ?? '',
  );
  late String _policyId = _source?.policyId ?? '';
  late final bool _enabled = _source?.enabled ?? true;

  bool _dirty = false;
  bool _busy = false;

  @override
  void initState() {
    super.initState();
    _name.addListener(_changed);
    _note.addListener(_changed);
  }

  @override
  void dispose() {
    _name
      ..removeListener(_changed)
      ..dispose();
    _note
      ..removeListener(_changed)
      ..dispose();
    super.dispose();
  }

  bool _computeDirty() =>
      _name.text.trim() != _initialName ||
      _note.text.trim() != (_source?.note ?? '') ||
      _policyId != (_source?.policyId ?? '');

  void _changed() {
    final dirty = _computeDirty();
    if (dirty == _dirty) return;
    _dirty = dirty;
    widget.onDirtyChanged?.call(dirty);
    if (mounted) setState(() {});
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

  String? _validateName(String? value) {
    final name = value?.trim() ?? '';
    if (name.isEmpty) return '公开模型名不能为空';
    if (!RegExp(r'^[A-Za-z0-9._-]+$').hasMatch(name)) {
      return '名称包含不支持的字符';
    }
    return null;
  }

  Future<void> _submit() async {
    if (_busy || !(_formKey.currentState?.validate() ?? false)) return;
    final draft = DownstreamDraft(
      id: widget.editing?.id ?? '',
      name: _name.text.trim(),
      note: _note.text.trim(),
      enabled: _enabled,
      policyId: _policyId,
    );

    _setBusy(true);
    try {
      if (_isEdit) {
        await widget.client.updateDownstream(draft);
      } else {
        await widget.client.createDownstream(draft);
      }
      if (!mounted) return;
      widget.onDone(true);
    } catch (error) {
      // 不关闭表单、不回填服务端旧值，名称/备注/策略选择均可直接修正重试。
      if (mounted) showError(context, error);
    } finally {
      if (mounted) _setBusy(false);
    }
  }

  Policy? get _selectedPolicy {
    for (final policy in widget.policies) {
      if (policy.id == _policyId) return policy;
    }
    return null;
  }

  String get _policySubtitle {
    final policy = _selectedPolicy;
    if (policy == null) return '必选 · 每个公开模型只引用一个策略';
    return '${policy.name} · ${policyModeLabel(policy.mode)} · ${policy.upstreamCount} 个上游成员';
  }

  @override
  Widget build(BuildContext context) {
    final title = _isEdit
        ? '编辑 ${widget.editing!.name}'
        : widget.copyFrom != null
        ? '拷贝 ${widget.copyFrom!.name}'
        : '新建下游';
    return FormPage(
      breadcrumbs: [
        CrumbLevel('下游', onTap: _cancel),
        CrumbLevel(title),
      ],
      avatar: const ModelConfigAvatar(),
      onCancel: _cancel,
      onSubmit: _submit,
      submitEnabled: widget.policies.isNotEmpty,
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
                _policySection(),
              ],
            ),
          ),
        ),
      ),
    );
  }

  Widget _basicSection() => CollapsibleSection(
    key: const Key('downstream-basic-section'),
    icon: Icons.public_outlined,
    title: '基本信息',
    subtitle: _name.text.trim().isEmpty ? '公开模型名与备注' : _name.text.trim(),
    initiallyExpanded: true,
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        LabeledField(
          label: '公开模型名',
          hint: '客户端通过此名称调用；仅允许字母、数字、点、下划线和连字符',
          child: TextFormField(
            key: const Key('downstream-name-field'),
            controller: _name,
            autofocus: true,
            decoration: const InputDecoration(
              hintText: '例如 gpt-4o-pool',
              border: OutlineInputBorder(),
            ),
            onChanged: (_) => setState(() {}),
            validator: _validateName,
          ),
        ),
        if (_isEdit)
          Padding(
            padding: const EdgeInsets.only(top: 8),
            child: Text(
              '改名会影响仍在使用旧公开模型名的客户端。',
              style: TextStyle(
                fontSize: 12,
                color: Theme.of(context).colorScheme.error,
              ),
            ),
          ),
        const SizedBox(height: 20),
        LabeledField(
          label: '备注（可空）',
          child: TextFormField(
            key: const Key('downstream-note-field'),
            controller: _note,
            minLines: 2,
            maxLines: 4,
            decoration: const InputDecoration(
              hintText: '记录此出口模型的用途',
              border: OutlineInputBorder(),
              alignLabelWithHint: true,
            ),
          ),
        ),
      ],
    ),
  );

  Widget _policySection() => CollapsibleSection(
    key: const Key('downstream-policy-section'),
    icon: Icons.alt_route,
    title: '出口策略',
    subtitle: _policySubtitle,
    initiallyExpanded: true,
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        LabeledField(
          label: '唯一策略',
          hint: '客户端请求只会通过此策略解析上游，不支持多策略排序或绑定级启停',
          child: StyledDropdownFormField(
            key: const Key('downstream-policy-field'),
            value: _policyId.isEmpty ? null : _policyId,
            options: [for (final policy in widget.policies) policy.id],
            labelOf: (id) {
              for (final policy in widget.policies) {
                if (policy.id == id) return policy.name;
              }
              return id;
            },
            decoration: const InputDecoration(
              hintText: '请选择策略',
              border: OutlineInputBorder(),
            ),
            enabled: widget.policies.isNotEmpty && !_busy,
            onChanged: (value) {
              setState(() => _policyId = value ?? '');
              _changed();
            },
            validator: (value) =>
                value == null || value.isEmpty ? '请选择策略' : null,
          ),
        ),
        const SizedBox(height: 18),
        _policySummary(),
      ],
    ),
  );

  Widget _policySummary() {
    final t = context.tokens;
    final policy = _selectedPolicy;
    if (policy == null) {
      return Container(
        padding: const EdgeInsets.all(14),
        decoration: BoxDecoration(
          color: t.bg,
          border: Border.all(color: t.border),
          borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
        ),
        child: Text(
          widget.policies.isEmpty
              ? '暂无策略。请先在「策略」页创建策略，再配置下游。'
              : '选择策略后，在此查看调度模式、成员数量和备注。',
          style: TextStyle(fontSize: 12.5, color: t.faint),
        ),
      );
    }
    final details = [
      '模式 ${policyModeLabel(policy.mode)}',
      '${policy.upstreamCount} 个上游成员',
      policy.enabled ? '策略已启用' : '策略已禁用',
      if (policy.mode == 'custom' && policy.custom != null)
        '最多 ${policy.custom!.maxAttempts} 次尝试',
    ];
    return Container(
      key: const Key('downstream-policy-summary'),
      padding: const EdgeInsets.all(14),
      decoration: BoxDecoration(
        color: t.primarySoft.withValues(alpha: .45),
        border: Border.all(color: t.primary.withValues(alpha: .25)),
        borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Icon(Icons.alt_route, size: 18, color: t.primaryInk),
              const SizedBox(width: 8),
              Expanded(
                child: Text(
                  policy.name,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    fontSize: 13.5,
                    fontWeight: FontWeight.w600,
                    color: t.ink,
                  ),
                ),
              ),
            ],
          ),
          const SizedBox(height: 7),
          Text(
            details.join(' · '),
            style: TextStyle(fontSize: 12, color: t.dim),
          ),
          if (policy.note.isNotEmpty) ...[
            const SizedBox(height: 4),
            Text(policy.note, style: TextStyle(fontSize: 12, color: t.faint)),
          ],
        ],
      ),
    );
  }
}
