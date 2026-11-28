import 'package:flutter/material.dart';

import '../theme.dart';

/// 静止白底细描边，悬停时以 Upstream 同款主色提亮描边和底色。
class HoverCard extends StatefulWidget {
  const HoverCard({super.key, required this.child});

  final Widget child;

  @override
  State<HoverCard> createState() => _HoverCardState();
}

class _HoverCardState extends State<HoverCard> {
  bool _hover = false;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final dark = Theme.of(context).brightness == Brightness.dark;
    final base = dark ? t.bg : Colors.white;
    return MouseRegion(
      onEnter: (_) => setState(() => _hover = true),
      onExit: (_) => setState(() => _hover = false),
      child: AnimatedContainer(
        duration: const Duration(milliseconds: 130),
        curve: Curves.easeOut,
        decoration: BoxDecoration(
          color: _hover
              ? Color.alphaBlend(t.primarySoft.withValues(alpha: .5), base)
              : base,
          borderRadius: BorderRadius.circular(AppConst.radiusCard),
          border: Border.all(
            color: _hover ? t.primary.withValues(alpha: .45) : t.border,
          ),
        ),
        child: widget.child,
      ),
    );
  }
}
