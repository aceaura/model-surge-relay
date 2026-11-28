import 'package:flutter/material.dart';

/// 弹窗通栏色带头：图标与左对齐标题，配色随严重程度变化。
class DialogBand extends StatelessWidget {
  const DialogBand({
    super.key,
    required this.title,
    required this.icon,
    required this.background,
    required this.foreground,
    this.onClose,
  });

  final String title;
  final IconData icon;
  final Color background;
  final Color foreground;
  final VoidCallback? onClose;

  @override
  Widget build(BuildContext context) {
    return Container(
      color: background,
      padding: const EdgeInsets.symmetric(horizontal: 22, vertical: 15),
      child: Row(
        children: [
          Icon(icon, size: 19, color: foreground),
          const SizedBox(width: 9),
          Expanded(
            child: Text(
              title,
              style: TextStyle(
                fontSize: 16,
                fontWeight: FontWeight.w700,
                color: foreground,
              ),
            ),
          ),
          if (onClose != null)
            IconButton(
              key: const ValueKey('dialog-close'),
              tooltip: '关闭',
              onPressed: onClose,
              icon: Icon(Icons.close_rounded, size: 18, color: foreground),
              splashRadius: 16,
              visualDensity: VisualDensity.compact,
              padding: EdgeInsets.zero,
              constraints: const BoxConstraints(minWidth: 28, minHeight: 28),
            ),
        ],
      ),
    );
  }
}
