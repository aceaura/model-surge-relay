import 'package:flutter/material.dart';

import '../theme.dart';

String reasonLabel(String reason) => switch (reason) {
  'policy_disabled' => '分组已停用',
  'binding_disabled' => '成员已停用',
  'disabled' => '上游已停用',
  'protocol_mismatch' => '协议不支持',
  'cooling' => '冷却中',
  'already_tried' => '本请求已尝试',
  'quota_exhausted' => '配额耗尽',
  'rule_unmatched' => '规则未命中',
  'upstream_metadata_mismatch' => '元数据不符',
  'vision_unsupported' => '识图能力不符',
  'effort_unsupported' => '推理档不符',
  'capability_unknown' => '能力未声明',
  _ => reason.isEmpty ? '未知原因' : reason,
};

enum ReasonTone { neutral, warning, danger, violet }

ReasonTone reasonTone(String reason) => switch (reason) {
  'policy_disabled' || 'binding_disabled' || 'disabled' => ReasonTone.danger,
  'cooling' || 'quota_exhausted' => ReasonTone.warning,
  'vision_unsupported' || 'effort_unsupported' => ReasonTone.warning,
  'protocol_mismatch' || 'upstream_metadata_mismatch' => ReasonTone.violet,
  _ => ReasonTone.neutral,
};

class ReasonChip extends StatelessWidget {
  const ReasonChip({super.key, required this.reason, this.coolingUntil});

  final String reason;
  final DateTime? coolingUntil;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final (background, foreground) = switch (reasonTone(reason)) {
      ReasonTone.danger => (t.dangerSoft, t.dangerInk),
      ReasonTone.warning => (t.warnSoft, t.warnInk),
      ReasonTone.violet => (t.violet.withValues(alpha: .10), t.violet),
      ReasonTone.neutral => (t.bg, t.dim),
    };
    final chip = Container(
      padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 3),
      decoration: BoxDecoration(
        color: background,
        borderRadius: BorderRadius.circular(7),
      ),
      child: Text(
        reasonLabel(reason),
        style: TextStyle(
          fontSize: 11.5,
          fontWeight: FontWeight.w600,
          color: foreground,
        ),
      ),
    );
    if (reason != 'cooling' || coolingUntil == null) return chip;
    return Tooltip(
      message: '冷却截止：${coolingUntil!.toLocal().toIso8601String()}',
      child: chip,
    );
  }
}
