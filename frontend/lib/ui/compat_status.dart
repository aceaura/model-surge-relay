import 'package:flutter/material.dart';

import '../models.dart';
import '../theme.dart';
import 'summary_band.dart';

String compatOverallLabel(String? status) => switch (status) {
  'compatible' => '已兼容',
  'partial' => '部分兼容',
  'incompatible' => '协议不兼容',
  'failed' => '网络不可达',
  'busy' => '排队超时',
  _ => '未检查',
};

Widget compatStatusPill(BuildContext context, String? status, {Key? key}) {
  final t = context.tokens;
  final (Color color, Color background) = switch (status) {
    'compatible' => (t.success, t.successSoft),
    'partial' || 'busy' => (t.warnInk, t.warnSoft),
    'incompatible' => (t.dangerInk, t.dangerSoft),
    'failed' => (t.danger, t.dangerSoft),
    _ => (t.dim, t.bg),
  };
  return KeyedSubtree(
    key: key,
    child: StatusPill(
      label: compatOverallLabel(status),
      color: color,
      background: background,
    ),
  );
}

String formatCompatTime(DateTime? value) {
  if (value == null) return '—';
  final local = value.toLocal();
  String two(int number) => number.toString().padLeft(2, '0');
  return '${local.year}-${two(local.month)}-${two(local.day)} '
      '${two(local.hour)}:${two(local.minute)}:${two(local.second)}';
}

String compatItemLabel(String name) => switch (name) {
  'protocol_endpoint' => '协议端点',
  'auth' => '密钥认证',
  'model' => '模型可用性',
  'response_schema' => '原生响应结构',
  'vision' => '视觉能力实测',
  'reasoning' => '推理能力实测',
  _ => name,
};

class UpstreamCompatReportPanel extends StatelessWidget {
  const UpstreamCompatReportPanel({
    super.key,
    required this.report,
    this.onApplyCapabilities,
    this.capabilityDiffText,
  });

  final UpstreamCompatibilityReport report;
  final VoidCallback? onApplyCapabilities;
  final String? capabilityDiffText;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      key: const Key('upstream-compat-report-panel'),
      padding: const EdgeInsets.all(14),
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(10),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Wrap(
            spacing: 10,
            runSpacing: 8,
            crossAxisAlignment: WrapCrossAlignment.center,
            children: [
              compatStatusPill(
                context,
                report.overallStatus,
                key: const Key('compat-overall-badge'),
              ),
              Text(
                '协议 ${protocolLabel(report.protocol)}',
                key: const Key('compat-report-protocol'),
                style: TextStyle(fontSize: 12, color: t.ink),
              ),
              Text(
                '耗时 ${report.durationMs} ms',
                key: const Key('compat-report-duration'),
                style: TextStyle(fontSize: 12, color: t.dim),
              ),
              Text(
                '检查时间 ${formatCompatTime(report.checkedAt)}',
                key: const Key('compat-report-checked-at'),
                style: TextStyle(fontSize: 12, color: t.dim),
              ),
            ],
          ),
          const SizedBox(height: 8),
          Text(
            report.endpoint,
            key: const Key('compat-report-endpoint'),
            style: TextStyle(fontSize: 12, color: t.faint),
          ),
          if (report.summary.isNotEmpty) ...[
            const SizedBox(height: 6),
            Text(report.summary, style: TextStyle(fontSize: 12, color: t.dim)),
          ],
          const SizedBox(height: 10),
          for (final item in report.items) _itemRow(context, item),
          if (onApplyCapabilities != null) ...[
            const SizedBox(height: 12),
            Text(
              capabilityDiffText ?? '实测能力与当前声明不一致',
              key: const Key('compat-capability-diff-hint'),
              style: TextStyle(fontSize: 12.5, color: t.warnInk),
            ),
            const SizedBox(height: 8),
            Align(
              alignment: Alignment.centerLeft,
              child: OutlinedButton.icon(
                key: const Key('upstream-apply-compat-capabilities'),
                onPressed: onApplyCapabilities,
                icon: const Icon(Icons.playlist_add_check, size: 17),
                label: const Text('应用实测能力到草稿'),
              ),
            ),
          ],
        ],
      ),
    );
  }

  Widget _itemRow(BuildContext context, UpstreamCompatibilityItem item) {
    final t = context.tokens;
    final (IconData icon, Color color) = switch (item.status) {
      'pass' => (Icons.check_circle, t.success),
      'fail' => (Icons.cancel, t.danger),
      'warn' => (Icons.warning_amber_rounded, t.warnInk),
      _ => (Icons.remove_circle_outline, t.faint),
    };
    return Padding(
      key: Key('compat-item-${item.name}'),
      padding: const EdgeInsets.symmetric(vertical: 4),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Padding(
            padding: const EdgeInsets.only(top: 1),
            child: Icon(icon, size: 16, color: color),
          ),
          const SizedBox(width: 8),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  '${compatItemLabel(item.name)}（${item.name}）· ${item.status}'
                  '${item.httpStatus > 0 ? ' · HTTP ${item.httpStatus}' : ' · HTTP —'}'
                  ' · ${item.latencyMs} ms',
                  style: TextStyle(
                    fontSize: 12,
                    fontWeight: FontWeight.w500,
                    color: t.ink,
                  ),
                ),
                if (item.detail.isNotEmpty)
                  Text(
                    item.detail,
                    style: TextStyle(
                      fontSize: 11.5,
                      color: t.faint,
                      height: 1.35,
                    ),
                  ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}
