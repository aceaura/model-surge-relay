import 'package:flutter/material.dart';

import '../theme.dart';

enum BandTone { primary, success, warn, danger, neutral }

class BandStat {
  const BandStat(this.label, this.count, {this.tone = BandTone.neutral});
  final String label;
  final int count;
  final BandTone tone;
}

/// 白卡摘要带，承载页面级概览而非额外导航。
class SummaryBand extends StatelessWidget {
  const SummaryBand({
    super.key,
    required this.summary,
    this.stats = const [],
    this.description,
    this.trailing,
  });

  final String summary;
  final List<BandStat> stats;
  final String? description;
  final Widget? trailing;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      margin: const EdgeInsets.fromLTRB(24, 0, 24, 16),
      padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 13),
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(AppConst.radiusCard),
      ),
      child: Row(
        children: [
          Container(
            padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 5),
            decoration: BoxDecoration(
              color: t.primarySoft,
              borderRadius: BorderRadius.circular(8),
            ),
            child: Text(
              summary,
              style: TextStyle(
                fontSize: 12.5,
                fontWeight: FontWeight.w600,
                color: t.primaryInk,
              ),
            ),
          ),
          const SizedBox(width: 12),
          Expanded(
            child: Wrap(
              spacing: 8,
              runSpacing: 6,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: [
                for (final stat in stats) _stat(context, stat),
                if (description != null)
                  Padding(
                    padding: const EdgeInsets.only(left: 4),
                    child: Text(
                      description!,
                      style: TextStyle(fontSize: 12, color: t.faint),
                    ),
                  ),
              ],
            ),
          ),
          if (trailing != null) ...[const SizedBox(width: 10), trailing!],
        ],
      ),
    );
  }

  Widget _stat(BuildContext context, BandStat stat) {
    final t = context.tokens;
    final (bg, fg) = switch (stat.tone) {
      BandTone.primary => (t.primarySoft, t.primaryInk),
      BandTone.success => (t.successSoft, t.success),
      BandTone.warn => (t.warn.withValues(alpha: .12), t.warn),
      BandTone.danger => (t.dangerSoft, t.danger),
      BandTone.neutral => (t.bg, t.dim),
    };
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 9, vertical: 3),
      decoration: BoxDecoration(
        color: bg,
        borderRadius: BorderRadius.circular(7),
      ),
      child: Text(
        '${stat.label}: ${stat.count}',
        style: TextStyle(
          fontSize: 11.5,
          fontWeight: FontWeight.w500,
          color: fg,
        ),
      ),
    );
  }
}

class StatusPill extends StatelessWidget {
  const StatusPill({
    super.key,
    required this.label,
    required this.color,
    required this.background,
  });

  final String label;
  final Color color;
  final Color background;

  @override
  Widget build(BuildContext context) => Container(
    padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 3),
    decoration: BoxDecoration(
      color: background,
      borderRadius: BorderRadius.circular(7),
    ),
    child: Text(
      label,
      style: TextStyle(
        fontSize: 11.5,
        fontWeight: FontWeight.w600,
        color: color,
      ),
    ),
  );
}
