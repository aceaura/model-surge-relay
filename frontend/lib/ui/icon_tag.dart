import 'package:flutter/material.dart';

import '../theme.dart';

const _lightIconPalette = [
  (Color(0xFFDDF2E4), Color(0xFF15803D)),
  (Color(0xFFE0ECFD), Color(0xFF2E49D6)),
  (Color(0xFFF0E9FD), Color(0xFF6D4BD8)),
  (Color(0xFFFCF0DC), Color(0xFFB37209)),
  (Color(0xFFFBE7E7), Color(0xFFC03535)),
  (Color(0xFFDFF2F0), Color(0xFF0F766E)),
];

const _darkIconPalette = [
  (Color(0xFF173627), Color(0xFF9BE7C2)),
  (Color(0xFF1B2A4A), Color(0xFF9DB4F5)),
  (Color(0xFF2A2145), Color(0xFFC4B0F5)),
  (Color(0xFF3A2E17), Color(0xFFE8C078)),
  (Color(0xFF3D2020), Color(0xFFE8A0A0)),
  (Color(0xFF14322F), Color(0xFF7ED6CC)),
];

/// 与 ICON/头像同源的柔和色板：同一 key 在任何控件颜色一致（对齐 Upstream/Proxy）。
(Color, Color) iconPaletteColors(String key, {required bool dark}) {
  final palette = dark ? _darkIconPalette : _lightIconPalette;
  var hash = 0;
  for (final unit in key.codeUnits) {
    hash = (hash * 33 + unit) & 0x7fffffff;
  }
  hash = (hash * 2654435761) & 0x7fffffff;
  return palette[hash % palette.length];
}

/// 与品牌 ICON 主色一致的小标签（primarySoft 底 + primaryInk 字）。
class IconTag extends StatelessWidget {
  const IconTag({super.key, required this.label});

  final String label;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 2),
      decoration: BoxDecoration(
        color: t.primarySoft,
        borderRadius: BorderRadius.circular(7),
      ),
      child: Text(
        label,
        style: TextStyle(
          fontSize: 11.5,
          fontWeight: FontWeight.w500,
          color: t.primaryInk,
        ),
      ),
    );
  }
}
