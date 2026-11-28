import 'package:flutter/material.dart';

import '../theme.dart';

/// Relay 页头，兼容可选返回、面包屑和身份图标。
class PageHeader extends StatelessWidget {
  const PageHeader({
    super.key,
    required this.title,
    this.subtitle,
    this.count,
    this.trailing = const [],
    this.leading,
    this.crumb,
    this.onCrumbTap,
    this.avatar,
  });

  final String title;
  final String? subtitle;
  final int? count;
  final List<Widget> trailing;
  final Widget? leading;
  final String? crumb;
  final VoidCallback? onCrumbTap;
  final Widget? avatar;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Padding(
      padding: const EdgeInsets.fromLTRB(24, 20, 24, 14),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.center,
        children: [
          if (leading != null) ...[leading!, const SizedBox(width: 12)],
          if (crumb != null) ...[
            InkWell(
              borderRadius: BorderRadius.circular(6),
              onTap: onCrumbTap,
              child: Padding(
                padding: const EdgeInsets.symmetric(horizontal: 4, vertical: 2),
                child: Text(
                  crumb!,
                  style: TextStyle(fontSize: 13, color: t.faint),
                ),
              ),
            ),
            Icon(Icons.chevron_right, size: 16, color: t.faint),
            const SizedBox(width: 4),
          ],
          if (avatar != null) ...[avatar!, const SizedBox(width: 8)],
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Row(
                  children: [
                    Flexible(
                      child: Text(
                        title,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(
                          fontSize: 18,
                          fontWeight: FontWeight.w700,
                          color: t.ink,
                        ),
                      ),
                    ),
                    if (count != null) ...[
                      const SizedBox(width: 9),
                      Text(
                        '$count 个',
                        style: TextStyle(fontSize: 12.5, color: t.faint),
                      ),
                    ],
                  ],
                ),
                if (subtitle != null) ...[
                  const SizedBox(height: 4),
                  Text(
                    subtitle!,
                    style: TextStyle(fontSize: 12, color: t.faint),
                  ),
                ],
              ],
            ),
          ),
          ...trailing,
        ],
      ),
    );
  }
}
