import 'package:flutter/material.dart';

/// 页面切换时仅重播透明度动画，不重建子树。
///
/// 与 IndexedStack 配合时，各常驻页的搜索词、滚动位置和草稿均由页面自身
/// State 保留；动画不会成为状态所有权边界。
class PageEntrance extends StatefulWidget {
  const PageEntrance({super.key, required this.child, this.trigger});

  final Widget child;
  final Object? trigger;

  @override
  State<PageEntrance> createState() => _PageEntranceState();
}

class _PageEntranceState extends State<PageEntrance>
    with SingleTickerProviderStateMixin {
  late final AnimationController _controller = AnimationController(
    vsync: this,
    duration: const Duration(milliseconds: 500),
  );
  late final Animation<double> _opacity = CurvedAnimation(
    parent: _controller,
    curve: Curves.easeOut,
  );

  @override
  void initState() {
    super.initState();
    _controller.forward();
  }

  @override
  void didUpdateWidget(PageEntrance oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.trigger != widget.trigger) {
      _controller.forward(from: 0);
    }
  }

  @override
  void dispose() {
    _controller.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) =>
      FadeTransition(opacity: _opacity, child: widget.child);
}
