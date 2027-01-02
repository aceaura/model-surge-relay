import 'dart:async';
import 'dart:math' as math;

import 'package:flutter/foundation.dart' show listEquals;
import 'package:flutter/material.dart';

import '../theme.dart';

/// Relay 自绘下拉：自然宽、上翻、禁用态及 FormField 外部值回同步。
class StyledDropdown extends StatefulWidget {
  const StyledDropdown({
    super.key,
    required this.value,
    required this.options,
    required this.onChanged,
    this.decoration,
    this.labelOf,
    this.tooltipOf,
    this.showValue = true,
    this.dropUp = false,
    this.enabled = true,
    this.fitContent = false,
    this.toolbar = false,
    this.prefixIcon,
    this.maxToolbarWidth = 170.0,
    this.maxFitWidth,
  });

  final String? value;
  final List<String> options;
  final ValueChanged<String?> onChanged;
  final InputDecoration? decoration;
  final String Function(String)? labelOf;
  final String? Function(String)? tooltipOf;
  final bool showValue;
  final bool dropUp;
  final bool enabled;
  final bool fitContent;

  /// 工具栏紧凑触发器（对齐 Upstream _FilterSelect：34 高、12.5 字、可选小图标）。
  final bool toolbar;
  final IconData? prefixIcon;
  final double maxToolbarWidth;

  /// 限制触发器 fitContent 宽度上限（默认 null 仍封顶 420）；
  /// 设置后展开菜单与触发器左右同宽对齐（对齐 Upstream 紧凑筛选），长选项行内省略。
  final double? maxFitWidth;

  @override
  State<StyledDropdown> createState() => _StyledDropdownState();
}

class _StyledDropdownState extends State<StyledDropdown> {
  final LayerLink _link = LayerLink();
  final GlobalKey _triggerKey = GlobalKey();
  OverlayEntry? _entry;
  OverlayEntry? _tooltipEntry;
  Timer? _tooltipTimer;
  bool _overlayRebuildScheduled = false;

  String _label(String option) => widget.labelOf?.call(option) ?? option;
  bool get _open => _entry != null;

  @override
  void didUpdateWidget(StyledDropdown oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.value != widget.value ||
        !listEquals(oldWidget.options, widget.options)) {
      _hideTooltip();
      // OverlayEntry 属于独立子树，不能在父级 build 阶段同步 markNeedsBuild；
      // 合并去重到 post-frame 回调里刷新，避免菜单打开跨 setState 触发框架断言。
      if (_entry != null && !_overlayRebuildScheduled) {
        _overlayRebuildScheduled = true;
        WidgetsBinding.instance.addPostFrameCallback((_) {
          _overlayRebuildScheduled = false;
          if (mounted && _entry != null) _entry!.markNeedsBuild();
        });
      }
    }
    if (oldWidget.enabled && !widget.enabled && _open) _close();
  }

  void _toggle() => _open ? _close() : _show();

  double _maxOptionTextWidth() {
    var width = 0.0;
    for (final option in widget.options) {
      final painter = TextPainter(
        text: TextSpan(
          text: _label(option),
          style: const TextStyle(
            fontSize: 13,
            fontWeight: FontWeight.w600,
            fontFamily: AppConst.fontFamily,
            fontFamilyFallback: AppConst.fontFallback,
          ),
        ),
        maxLines: 1,
        textDirection: TextDirection.ltr,
        textScaler: MediaQuery.textScalerOf(context),
      )..layout();
      width = math.max(width, painter.width);
      painter.dispose();
    }
    return width;
  }

  double _fitWidth(TextStyle triggerStyle) {
    final merged = DefaultTextStyle.of(context).style.merge(triggerStyle);
    final scaler = MediaQuery.textScalerOf(context);
    var width = 0.0;
    for (final option in widget.options) {
      final painter = TextPainter(
        text: TextSpan(text: _label(option), style: merged),
        maxLines: 1,
        textDirection: TextDirection.ltr,
        textScaler: scaler,
      )..layout();
      width = math.max(width, painter.width);
      painter.dispose();
    }
    return math.min(width + 54, widget.maxFitWidth ?? 420.0);
  }

  void _show() {
    if (!widget.enabled || _open) return;
    final renderObject = _triggerKey.currentContext?.findRenderObject();
    if (renderObject is! RenderBox) return;
    final t = context.tokens;
    final dark = Theme.of(context).brightness == Brightness.dark;
    final fullMenuHeight = math.min(360.0, widget.options.length * 38.0 + 12.0);
    final triggerTop = renderObject.localToGlobal(Offset.zero).dy;
    final screenHeight = MediaQuery.sizeOf(context).height;
    final below = screenHeight - (triggerTop + renderObject.size.height + 6.0);
    final above = triggerTop;
    final openUp = widget.dropUp || (below < fullMenuHeight && above > below);
    final available = math.max(0.0, (openUp ? above - 6.0 : below - 6.0));
    final menuHeight = math.min(fullMenuHeight, available);
    final dy = openUp ? -(menuHeight + 6.0) : renderObject.size.height + 6.0;
    final menuWidth = widget.maxFitWidth != null
        ? renderObject.size.width
        : math.max(
            renderObject.size.width,
            math.min(_maxOptionTextWidth() + 58, 420.0),
          );
    _entry = OverlayEntry(
      builder: (_) => Stack(
        children: [
          Positioned.fill(
            child: GestureDetector(
              onTap: _close,
              behavior: HitTestBehavior.translucent,
              child: const SizedBox.expand(),
            ),
          ),
          CompositedTransformFollower(
            link: _link,
            showWhenUnlinked: false,
            offset: Offset(0, dy),
            child: Align(
              alignment: Alignment.topLeft,
              child: Container(
                width: menuWidth,
                constraints: BoxConstraints(maxHeight: menuHeight),
                decoration: BoxDecoration(
                  borderRadius: BorderRadius.circular(12),
                  border: Border.all(
                    color: dark ? t.border : const Color(0xFFE3E7EE),
                  ),
                  boxShadow: [
                    BoxShadow(
                      color: dark
                          ? Colors.black54
                          : const Color.fromRGBO(20, 30, 60, .16),
                      blurRadius: 24,
                      offset: const Offset(0, 6),
                    ),
                  ],
                ),
                child: Material(
                  color: t.surface,
                  borderRadius: BorderRadius.circular(12),
                  clipBehavior: Clip.antiAlias,
                  child: Padding(
                    padding: const EdgeInsets.all(6),
                    child: SingleChildScrollView(
                      child: Column(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          for (final option in widget.options) _item(t, option),
                        ],
                      ),
                    ),
                  ),
                ),
              ),
            ),
          ),
        ],
      ),
    );
    Overlay.of(context).insert(_entry!);
    setState(() {});
  }

  Widget _item(AppTokens t, String option) {
    final selected = option == widget.value;
    final tooltip = widget.tooltipOf?.call(option);
    final item = InkResponse(
      borderRadius: BorderRadius.circular(8),
      highlightShape: BoxShape.rectangle,
      hoverColor: t.primarySoft,
      splashColor: Colors.transparent,
      highlightColor: Colors.transparent,
      onTap: () {
        _close();
        widget.onChanged(option);
      },
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: 10),
        decoration: selected
            ? BoxDecoration(
                color: t.primarySoft,
                borderRadius: BorderRadius.circular(8),
              )
            : null,
        child: Row(
          children: [
            Expanded(
              child: Text(
                _label(option),
                overflow: TextOverflow.ellipsis,
                style: TextStyle(
                  fontSize: 13,
                  color: selected ? t.primaryInk : t.ink,
                  fontWeight: selected ? FontWeight.w600 : null,
                  fontFamily: AppConst.fontFamily,
                  fontFamilyFallback: AppConst.fontFallback,
                ),
              ),
            ),
            if (selected) Icon(Icons.check, size: 15, color: t.primary),
          ],
        ),
      ),
    );
    return SizedBox(
      height: 38,
      child: Padding(
        padding: const EdgeInsets.symmetric(vertical: 2),
        child: tooltip == null || tooltip.isEmpty
            ? item
            : Builder(
                builder: (itemContext) => MouseRegion(
                  onEnter: (_) => _scheduleTooltip(itemContext, option),
                  onExit: (_) => _hideTooltip(),
                  child: item,
                ),
              ),
      ),
    );
  }

  void _scheduleTooltip(BuildContext itemContext, String option) {
    _hideTooltip();
    _tooltipTimer = Timer(const Duration(milliseconds: 250), () {
      if (!mounted || !_open || !itemContext.mounted) return;
      final renderObject = itemContext.findRenderObject();
      if (renderObject is! RenderBox || !renderObject.attached) return;
      final message = widget.tooltipOf?.call(option);
      if (message == null || message.isEmpty) return;
      final anchor =
          renderObject.localToGlobal(Offset.zero) & renderObject.size;
      final t = context.tokens;
      _tooltipEntry = OverlayEntry(
        builder: (_) => Positioned.fill(
          child: IgnorePointer(
            child: CustomSingleChildLayout(
              delegate: _DropdownTooltipLayoutDelegate(anchor),
              child: Material(
                color: t.ink,
                borderRadius: BorderRadius.circular(8),
                elevation: 6,
                child: Padding(
                  padding: const EdgeInsets.symmetric(
                    horizontal: 12,
                    vertical: 10,
                  ),
                  child: Text(
                    message,
                    style: TextStyle(
                      fontSize: 12.5,
                      height: 1.45,
                      color: t.surface,
                      fontFamily: AppConst.fontFamily,
                      fontFamilyFallback: AppConst.fontFallback,
                    ),
                  ),
                ),
              ),
            ),
          ),
        ),
      );
      Overlay.of(context).insert(_tooltipEntry!);
    });
  }

  void _hideTooltip() {
    _tooltipTimer?.cancel();
    _tooltipTimer = null;
    _tooltipEntry?.remove();
    _tooltipEntry = null;
  }

  void _close() {
    _hideTooltip();
    if (_entry == null) return;
    _entry!.remove();
    _entry = null;
    if (mounted) setState(() {});
  }

  @override
  void dispose() {
    _hideTooltip();
    _entry?.remove();
    _entry = null;
    super.dispose();
  }

  Widget _buildToolbarTrigger(BuildContext context, AppTokens t) {
    const labelStyle = TextStyle(
      fontSize: 12.5,
      fontWeight: FontWeight.w600,
      fontFamily: AppConst.fontFamily,
      fontFamilyFallback: AppConst.fontFallback,
    );
    var maxText = 0.0;
    final scaler = MediaQuery.textScalerOf(context);
    for (final option in widget.options) {
      final painter = TextPainter(
        text: TextSpan(text: _label(option), style: labelStyle),
        maxLines: 1,
        textDirection: TextDirection.ltr,
        textScaler: scaler,
      )..layout();
      maxText = math.max(maxText, painter.width);
      painter.dispose();
    }
    final iconW = widget.prefixIcon != null ? 20.0 : 0.0;
    final double width = (maxText + iconW + 36.0)
        .clamp(52.0, widget.maxToolbarWidth)
        .toDouble();
    final current = widget.value;
    return CompositedTransformTarget(
      link: _link,
      child: MouseRegion(
        cursor: widget.enabled
            ? SystemMouseCursors.click
            : SystemMouseCursors.basic,
        child: GestureDetector(
          key: _triggerKey,
          behavior: HitTestBehavior.opaque,
          onTap: widget.enabled ? _toggle : null,
          child: Container(
            width: width,
            height: 34,
            padding: const EdgeInsets.symmetric(horizontal: 8),
            decoration: BoxDecoration(
              color: t.surface,
              border: Border.all(color: _open ? t.primary : t.border),
              borderRadius: BorderRadius.circular(8),
            ),
            child: Row(
              children: [
                if (widget.prefixIcon != null) ...[
                  Icon(widget.prefixIcon, size: 14, color: t.dim),
                  const SizedBox(width: 6),
                ],
                Expanded(
                  child: Text(
                    current == null ? '' : _label(current),
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                      fontSize: 12.5,
                      color: widget.enabled ? t.ink : t.faint,
                    ),
                  ),
                ),
                Icon(Icons.expand_more, size: 16, color: t.faint),
              ],
            ),
          ),
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    if (widget.toolbar) return _buildToolbarTrigger(context, t);
    final decoration = widget.decoration ?? const InputDecoration();
    final showContent = widget.showValue || _open;
    final current = widget.value;
    final triggerStyle = TextStyle(
      fontSize: 13,
      color: widget.enabled ? t.ink : t.faint,
      fontFamily: AppConst.fontFamily,
      fontFamilyFallback: AppConst.fontFallback,
    );
    final trigger = CompositedTransformTarget(
      link: _link,
      child: MouseRegion(
        cursor: widget.enabled
            ? SystemMouseCursors.click
            : SystemMouseCursors.basic,
        child: GestureDetector(
          key: _triggerKey,
          behavior: HitTestBehavior.opaque,
          onTap: widget.enabled ? _toggle : null,
          child: InputDecorator(
            decoration: decoration.copyWith(enabled: widget.enabled),
            isEmpty: !widget.showValue,
            isFocused: _open,
            child: SizedBox(
              height: 24,
              child: Row(
                children: [
                  Expanded(
                    child: !showContent
                        ? const SizedBox.shrink()
                        : Text(
                            current == null ? '' : _label(current),
                            overflow: TextOverflow.ellipsis,
                            style: triggerStyle,
                          ),
                  ),
                  Icon(
                    Icons.expand_more_rounded,
                    size: 18,
                    color: widget.enabled ? t.dim : t.faint,
                  ),
                ],
              ),
            ),
          ),
        ),
      ),
    );
    if (widget.fitContent) {
      return SizedBox(width: _fitWidth(triggerStyle), child: trigger);
    }
    return trigger;
  }
}

class _DropdownTooltipLayoutDelegate extends SingleChildLayoutDelegate {
  const _DropdownTooltipLayoutDelegate(this.anchor);

  final Rect anchor;

  @override
  BoxConstraints getConstraintsForChild(BoxConstraints constraints) =>
      BoxConstraints(
        maxWidth: math.min(320.0, math.max(0.0, constraints.maxWidth - 16)),
        maxHeight: math.max(0.0, constraints.maxHeight - 16),
      );

  @override
  Offset getPositionForChild(Size size, Size childSize) {
    const margin = 8.0;
    final maxLeft = math.max(margin, size.width - childSize.width - margin);
    final maxTop = math.max(margin, size.height - childSize.height - margin);
    var left = anchor.right + margin;
    if (left + childSize.width > size.width - margin) {
      left = anchor.left - childSize.width - margin;
    }
    return Offset(
      left.clamp(margin, maxLeft),
      anchor.top.clamp(margin, maxTop),
    );
  }

  @override
  bool shouldRelayout(_DropdownTooltipLayoutDelegate oldDelegate) =>
      anchor != oldDelegate.anchor;
}

class StyledDropdownFormField extends FormField<String> {
  StyledDropdownFormField({
    super.key,
    required String? value,
    required List<String> options,
    required ValueChanged<String?> onChanged,
    InputDecoration decoration = const InputDecoration(),
    String Function(String)? labelOf,
    String? Function(String)? tooltipOf,
    bool enabled = true,
    super.validator,
  }) : super(
         initialValue: value,
         builder: (field) => StyledDropdown(
           value: field.value,
           options: options,
           labelOf: labelOf,
           tooltipOf: tooltipOf,
           showValue: field.value != null,
           enabled: enabled,
           decoration: decoration.copyWith(
             errorText: field.errorText,
             enabled: enabled,
           ),
           onChanged: (value) {
             field.didChange(value);
             onChanged(value);
           },
         ),
       );

  @override
  FormFieldState<String> createState() => _StyledDropdownFormFieldState();
}

class _StyledDropdownFormFieldState extends FormFieldState<String> {
  @override
  void didUpdateWidget(StyledDropdownFormField oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (widget.initialValue != oldWidget.initialValue) {
      setValue(widget.initialValue);
    }
  }
}
