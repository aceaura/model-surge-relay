import 'dart:math' as math;

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../theme.dart';
import 'icon_tag.dart';

class BandStat {
  const BandStat(this.label, this.count, {this.colorKey});

  final String label;
  final int count;
  final String? colorKey;
}

/// 页面摘要、可点击统计和可选多关键字标签搜索。
///
/// 不传 onSearch 时保留 Relay 原有的单排摘要带；传入后搜索框与摘要同卡，
/// 空白或回车落词，多个关键字由页面按交集解释。
class SummaryBand extends StatefulWidget {
  const SummaryBand({
    super.key,
    required this.summary,
    this.stats = const [],
    this.description,
    this.trailing,
    this.searchHint,
    this.onSearch,
    this.controller,
    this.clickableStats = false,
  });

  final String summary;
  final List<BandStat> stats;
  final String? description;
  final Widget? trailing;
  final String? searchHint;
  final ValueChanged<String>? onSearch;
  final TextEditingController? controller;
  final bool clickableStats;

  @override
  State<SummaryBand> createState() => _SummaryBandState();
}

class _SummaryBandState extends State<SummaryBand> {
  final List<String> _keywords = [];
  final TextEditingController _input = TextEditingController();
  late final FocusNode _focus = FocusNode(onKeyEvent: _onKey);

  @override
  void initState() {
    super.initState();
    _focus.addListener(_focusChanged);
    _keywords.addAll(_split(widget.controller?.text ?? ''));
    widget.controller?.addListener(_onExternal);
  }

  void _focusChanged() {
    if (mounted) setState(() {});
  }

  KeyEventResult _onKey(FocusNode node, KeyEvent event) {
    if (event is KeyDownEvent &&
        event.logicalKey == LogicalKeyboardKey.backspace &&
        _input.text.isEmpty &&
        _keywords.isNotEmpty) {
      _removeKeyword(_keywords.length - 1);
      return KeyEventResult.handled;
    }
    return KeyEventResult.ignored;
  }

  @override
  void didUpdateWidget(SummaryBand oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.controller != widget.controller) {
      oldWidget.controller?.removeListener(_onExternal);
      _adoptExternal(widget.controller?.text);
      widget.controller?.addListener(_onExternal);
    }
  }

  @override
  void dispose() {
    widget.controller?.removeListener(_onExternal);
    _focus
      ..removeListener(_focusChanged)
      ..dispose();
    _input.dispose();
    super.dispose();
  }

  static List<String> _split(String text) =>
      text.split(RegExp(r'\s+')).where((token) => token.isNotEmpty).toList();

  void _onExternal() => _adoptExternal(widget.controller?.text);

  void _adoptExternal(String? text) {
    final tokens = _split(text ?? '');
    final same =
        tokens.length == _keywords.length &&
        List.generate(
          tokens.length,
          (index) =>
              tokens[index].toLowerCase() == _keywords[index].toLowerCase(),
        ).every((hit) => hit);
    if (same) return;
    setState(() {
      _keywords
        ..clear()
        ..addAll(tokens);
      _input.clear();
    });
  }

  void _notify() {
    final value = _keywords.join(' ');
    final controller = widget.controller;
    if (controller != null && controller.text != value) {
      controller.value = TextEditingValue(
        text: value,
        selection: TextSelection.collapsed(offset: value.length),
      );
    }
    widget.onSearch?.call(value);
  }

  void _commitInput() {
    final tokens = _split(_input.text);
    if (tokens.isEmpty) return;
    var added = false;
    setState(() {
      for (final token in tokens) {
        if (!_keywords.any(
          (item) => item.toLowerCase() == token.toLowerCase(),
        )) {
          _keywords.add(token);
          added = true;
        }
      }
      _input.clear();
    });
    if (added) _notify();
  }

  void _removeKeyword(int index) {
    setState(() => _keywords.removeAt(index));
    _notify();
  }

  void _toggleKeyword(String label) {
    final index = _keywords.indexWhere(
      (keyword) => keyword.toLowerCase() == label.toLowerCase(),
    );
    setState(() {
      if (index >= 0) {
        _keywords.removeAt(index);
      } else {
        _keywords.add(label);
      }
    });
    _notify();
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      margin: const EdgeInsets.fromLTRB(24, 2, 24, 12),
      padding: const EdgeInsets.fromLTRB(14, 12, 14, 12),
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(AppConst.radiusCard),
      ),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          Row(
            children: [
              Container(
                padding: const EdgeInsets.symmetric(
                  horizontal: 10,
                  vertical: 4,
                ),
                decoration: BoxDecoration(
                  color: t.primarySoft,
                  borderRadius: BorderRadius.circular(8),
                ),
                child: Text(
                  widget.summary,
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
                    for (final stat in widget.stats) _stat(stat),
                    if (widget.description != null)
                      Padding(
                        padding: const EdgeInsets.only(left: 4),
                        child: Text(
                          widget.description!,
                          style: TextStyle(fontSize: 12, color: t.faint),
                        ),
                      ),
                  ],
                ),
              ),
              if (widget.trailing != null) ...[
                const SizedBox(width: 10),
                widget.trailing!,
              ],
            ],
          ),
          if (widget.onSearch != null) ...[
            const SizedBox(height: 10),
            _searchBox(t),
          ],
        ],
      ),
    );
  }

  Widget _stat(BandStat stat) {
    final dark = Theme.of(context).brightness == Brightness.dark;
    final (background, foreground) = iconPaletteColors(
      stat.colorKey ?? stat.label,
      dark: dark,
    );
    final active = _keywords.any(
      (keyword) => keyword.toLowerCase() == stat.label.toLowerCase(),
    );
    final chip = Container(
      padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 2),
      decoration: BoxDecoration(
        color: background,
        borderRadius: BorderRadius.circular(7),
        border: Border.all(color: active ? foreground : Colors.transparent),
      ),
      child: Text(
        '${stat.label}: ${stat.count}',
        style: TextStyle(
          fontSize: 11.5,
          fontWeight: FontWeight.w500,
          color: foreground,
        ),
      ),
    );
    if (!widget.clickableStats || widget.onSearch == null) return chip;
    return MouseRegion(
      cursor: SystemMouseCursors.click,
      child: GestureDetector(
        onTap: () => _toggleKeyword(stat.label),
        child: Tooltip(
          message: active ? '点击移出搜索关键字' : '点击加入搜索关键字',
          child: chip,
        ),
      ),
    );
  }

  Widget _searchBox(AppTokens t) {
    final focused = _focus.hasFocus;
    return GestureDetector(
      onTap: _focus.requestFocus,
      child: Container(
        constraints: const BoxConstraints(minHeight: 34),
        padding: const EdgeInsets.symmetric(horizontal: 4, vertical: 3),
        decoration: BoxDecoration(
          color: t.bg,
          borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
          border: Border.all(
            color: focused ? t.primary : Colors.transparent,
            width: focused ? 1.5 : 1,
          ),
        ),
        child: Row(
          children: [
            Padding(
              padding: const EdgeInsets.symmetric(horizontal: 6),
              child: Icon(Icons.search, size: 17, color: t.faint),
            ),
            Expanded(
              child: Wrap(
                spacing: 6,
                runSpacing: 4,
                crossAxisAlignment: WrapCrossAlignment.center,
                children: [
                  for (var index = 0; index < _keywords.length; index++)
                    _keywordChip(index),
                  SizedBox(
                    width: _inputWidth(),
                    height: 24,
                    child: TextField(
                      key: const Key('summary-search-field'),
                      controller: _input,
                      focusNode: _focus,
                      onChanged: (value) {
                        if (RegExp(r'\s').hasMatch(value)) {
                          _commitInput();
                        } else {
                          setState(() {});
                        }
                      },
                      onSubmitted: (_) {
                        _commitInput();
                        _focus.requestFocus();
                      },
                      style: const TextStyle(fontSize: 13),
                      decoration: InputDecoration(
                        isDense: true,
                        filled: false,
                        border: InputBorder.none,
                        enabledBorder: InputBorder.none,
                        focusedBorder: InputBorder.none,
                        errorBorder: InputBorder.none,
                        disabledBorder: InputBorder.none,
                        contentPadding: EdgeInsets.zero,
                        hintText: _keywords.isEmpty ? widget.searchHint : null,
                        hintStyle: TextStyle(fontSize: 12.5, color: t.faint),
                      ),
                    ),
                  ),
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }

  double _inputWidth() {
    final painter = TextPainter(
      text: TextSpan(text: _input.text, style: const TextStyle(fontSize: 13)),
      textDirection: TextDirection.ltr,
      textScaler: MediaQuery.textScalerOf(context),
    )..layout();
    final width = math.max(
      _keywords.isEmpty ? 320.0 : 160.0,
      painter.width + 24,
    );
    painter.dispose();
    return width;
  }

  Widget _keywordChip(int index) {
    final keyword = _keywords[index];
    final dark = Theme.of(context).brightness == Brightness.dark;
    final (background, foreground) = iconPaletteColors(keyword, dark: dark);
    return MouseRegion(
      cursor: SystemMouseCursors.click,
      child: GestureDetector(
        onTap: () => _removeKeyword(index),
        child: Tooltip(
          message: '点击移出关键字',
          child: Container(
            padding: const EdgeInsets.fromLTRB(8, 3, 9, 2),
            decoration: BoxDecoration(
              color: background,
              borderRadius: BorderRadius.circular(7),
            ),
            child: Stack(
              clipBehavior: Clip.none,
              children: [
                Text(
                  keyword,
                  style: TextStyle(
                    fontSize: 11.5,
                    fontWeight: FontWeight.w500,
                    color: foreground,
                  ),
                ),
                Positioned(
                  top: -4,
                  right: -7,
                  child: Icon(Icons.close, size: 9, color: foreground),
                ),
              ],
            ),
          ),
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
