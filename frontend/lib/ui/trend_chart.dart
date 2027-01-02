import 'dart:math' as math;

import 'package:flutter/material.dart';

import '../models.dart';
import '../theme.dart';

class TrendChart extends StatefulWidget {
  const TrendChart({
    super.key,
    required this.points,
    this.bucket = 'hour',
    this.height = 220,
  });

  final List<TrendPoint> points;
  final String bucket;
  final double height;

  @override
  State<TrendChart> createState() => _TrendChartState();
}

class _TrendChartState extends State<TrendChart> {
  Offset? _hover;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    if (widget.points.isEmpty) {
      return SizedBox(
        height: widget.height,
        child: Center(
          child: Text(
            '暂无趋势数据',
            style: TextStyle(fontSize: 12.5, color: t.faint),
          ),
        ),
      );
    }
    return LayoutBuilder(
      builder: (context, constraints) {
        final width = constraints.maxWidth.isFinite
            ? constraints.maxWidth
            : 720.0;
        final size = Size(width, widget.height);
        final hover = _hover;
        final selected = hover == null
            ? null
            : TrendChartPainter(
                points: widget.points,
                bucket: widget.bucket,
                inputColor: t.primary,
                outputColor: t.success,
                cacheColor: t.violet,
                gridColor: t.border,
                textColor: t.faint,
              ).pointIndexAt(hover, size);
        final point = selected == null ? null : widget.points[selected];
        const tooltipWidth = 196.0;
        final tooltipLeft = hover == null
            ? 0.0
            : (hover.dx + 16 + tooltipWidth <= width
                      ? hover.dx + 16
                      : hover.dx - tooltipWidth - 16)
                  .clamp(0.0, (width - tooltipWidth).clamp(0.0, width))
                  .toDouble();
        final tooltipTop = hover == null
            ? 0.0
            : (hover.dy - 70)
                  .clamp(0.0, (widget.height - 150).clamp(0.0, widget.height))
                  .toDouble();
        return MouseRegion(
          cursor: SystemMouseCursors.precise,
          onHover: (event) => setState(() => _hover = event.localPosition),
          onExit: (_) => setState(() => _hover = null),
          child: Semantics(
            label: '用量趋势图',
            child: SizedBox(
              height: widget.height,
              width: width,
              child: Stack(
                children: [
                  Positioned.fill(
                    child: CustomPaint(
                      painter: TrendChartPainter(
                        points: widget.points,
                        bucket: widget.bucket,
                        hoveredIndex: selected,
                        inputColor: t.primary,
                        outputColor: t.success,
                        cacheColor: t.violet,
                        gridColor: t.border,
                        textColor: t.faint,
                      ),
                    ),
                  ),
                  if (point != null)
                    Positioned(
                      left: tooltipLeft,
                      top: tooltipTop,
                      child: IgnorePointer(child: _TrendTooltip(point: point)),
                    ),
                ],
              ),
            ),
          ),
        );
      },
    );
  }
}

class TrendChartPainter extends CustomPainter {
  const TrendChartPainter({
    required this.points,
    required this.inputColor,
    required this.outputColor,
    required this.cacheColor,
    required this.gridColor,
    required this.textColor,
    this.bucket = 'hour',
    this.hoveredIndex,
  });

  final List<TrendPoint> points;
  final String bucket;
  final int? hoveredIndex;
  final Color inputColor;
  final Color outputColor;
  final Color cacheColor;
  final Color gridColor;
  final Color textColor;

  static Rect plotRect(Size size) => Rect.fromLTRB(
    46,
    8,
    (size.width - 8).clamp(46.0, size.width),
    (size.height - 26).clamp(8.0, size.height),
  );

  int? pointIndexAt(Offset position, Size size) {
    if (points.isEmpty) return null;
    final plot = plotRect(size);
    if (plot.width <= 0 || !plot.contains(position)) return null;
    if (points.length == 1) return 0;
    return ((position.dx - plot.left) / plot.width * (points.length - 1))
        .round()
        .clamp(0, points.length - 1);
  }

  double get _axisMaximum {
    var maxData = 0.0;
    for (final point in points) {
      for (final value in [
        point.inputTokens,
        point.outputTokens,
        point.cacheReadTokens,
      ]) {
        if (value > maxData) maxData = value.toDouble();
      }
    }
    // 空桶或极小数据固定 0..4 整数刻度，避免 0/1 四舍五入成重复的 1/1/1/0。
    if (maxData <= 4) return 4;
    final rawStep = maxData / 4;
    final exp = (math.log(rawStep) / math.ln10).floor();
    final base = math.pow(10, exp).toDouble();
    final f = rawStep / base;
    final mult = f <= 1
        ? 1.0
        : f <= 2
        ? 2.0
        : f <= 5
        ? 5.0
        : 10.0;
    return mult * base * 4;
  }

  String _axisTickText(double value) {
    if (value >= 10000) return '${(value / 1000).round()}k';
    if (value >= 1000) {
      final k = value / 1000;
      return '${k == k.roundToDouble() ? k.toStringAsFixed(0) : k.toStringAsFixed(1)}k';
    }
    return value.round().toString();
  }

  Offset _point(Rect plot, int index, int value, double maximum) => Offset(
    plot.left +
        plot.width * (points.length == 1 ? .5 : index / (points.length - 1)),
    plot.bottom - plot.height * value / maximum,
  );

  @override
  void paint(Canvas canvas, Size size) {
    if (size.isEmpty || points.isEmpty) return;
    final plot = plotRect(size);
    if (plot.width <= 0 || plot.height <= 0) return;
    final maximum = _axisMaximum;
    final grid = Paint()
      ..color = gridColor
      ..strokeWidth = 1;
    for (var line = 0; line <= 4; line++) {
      final y = plot.bottom - plot.height * line / 4;
      canvas.drawLine(Offset(plot.left, y), Offset(plot.right, y), grid);
      final label = _axisTickText(maximum * line / 4);
      final painter = TextPainter(
        text: TextSpan(
          text: label,
          style: TextStyle(fontSize: 10, color: textColor),
        ),
        textDirection: TextDirection.ltr,
        maxLines: 1,
      )..layout();
      painter.paint(
        canvas,
        Offset(plot.left - 8 - painter.width, y - painter.height / 2),
      );
      painter.dispose();
    }

    final series = [
      (inputColor, (TrendPoint point) => point.inputTokens),
      (outputColor, (TrendPoint point) => point.outputTokens),
      (cacheColor, (TrendPoint point) => point.cacheReadTokens),
    ];
    for (final entry in series) {
      final line = Paint()
        ..color = entry.$1
        ..strokeWidth = 1.6
        ..style = PaintingStyle.stroke;
      final path = Path();
      for (var index = 0; index < points.length; index++) {
        final point = _point(plot, index, entry.$2(points[index]), maximum);
        if (index == 0) {
          path.moveTo(point.dx, point.dy);
        } else {
          path.lineTo(point.dx, point.dy);
        }
      }
      canvas.drawPath(path, line);
      final dot = Paint()..color = entry.$1;
      for (var index = 0; index < points.length; index++) {
        canvas.drawCircle(
          _point(plot, index, entry.$2(points[index]), maximum),
          2,
          dot,
        );
      }
    }

    final selected = hoveredIndex;
    if (selected != null && selected >= 0 && selected < points.length) {
      final x = _point(plot, selected, 0, maximum).dx;
      canvas.drawLine(
        Offset(x, plot.top),
        Offset(x, plot.bottom),
        Paint()
          ..color = textColor.withValues(alpha: .5)
          ..strokeWidth = 1,
      );
      for (final entry in series) {
        final point = _point(
          plot,
          selected,
          entry.$2(points[selected]),
          maximum,
        );
        canvas.drawCircle(point, 4, Paint()..color = entry.$1);
        canvas.drawCircle(
          point,
          4,
          Paint()
            ..color = gridColor
            ..style = PaintingStyle.stroke
            ..strokeWidth = 1.5,
        );
      }
    }

    final labelEvery = (points.length / 8).ceil().clamp(1, points.length);
    double lastLabelRight = double.negativeInfinity;
    for (var index = 0; index < points.length; index += labelEvery) {
      final time = points[index].time?.toLocal();
      final label = time == null
          ? '—'
          : bucket == 'day'
          ? '${_two(time.month)}/${_two(time.day)}'
          : '${_two(time.month)}/${_two(time.day)} ${_two(time.hour)}:00';
      final painter = TextPainter(
        text: TextSpan(
          text: label,
          style: TextStyle(fontSize: 10, color: textColor),
        ),
        textDirection: TextDirection.ltr,
        maxLines: 1,
      )..layout();
      final x = _point(plot, index, 0, maximum).dx;
      final maxLeft = math.max(plot.left - 16, plot.right - painter.width);
      final left = (x - painter.width / 2).clamp(plot.left - 16, maxLeft);
      // 与前一个标签保持最小间距，重叠则跳过当前标签，避免挤成一团花字。
      if (left >= lastLabelRight + 10 || index == 0) {
        painter.paint(canvas, Offset(left, plot.bottom + 8));
        lastLabelRight = left + painter.width;
      }
      painter.dispose();
    }
  }

  @override
  bool shouldRepaint(TrendChartPainter oldDelegate) =>
      oldDelegate.points != points ||
      oldDelegate.bucket != bucket ||
      oldDelegate.hoveredIndex != hoveredIndex ||
      oldDelegate.inputColor != inputColor ||
      oldDelegate.outputColor != outputColor ||
      oldDelegate.cacheColor != cacheColor ||
      oldDelegate.gridColor != gridColor ||
      oldDelegate.textColor != textColor;
}

class _TrendTooltip extends StatelessWidget {
  const _TrendTooltip({required this.point});

  final TrendPoint point;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final time = point.time?.toLocal();
    final title = time == null
        ? '时间未知'
        : '${time.year}-${_two(time.month)}-${_two(time.day)} '
              '${_two(time.hour)}:${_two(time.minute)}';
    return Container(
      key: const Key('usage-trend-tooltip'),
      width: 196,
      padding: const EdgeInsets.all(12),
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(12),
        boxShadow: const [
          BoxShadow(
            color: Colors.black12,
            blurRadius: 16,
            offset: Offset(0, 4),
          ),
        ],
      ),
      child: DefaultTextStyle(
        style: TextStyle(fontSize: 11.5, height: 1.6, color: t.ink),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          mainAxisSize: MainAxisSize.min,
          children: [
            Text(title, style: const TextStyle(fontWeight: FontWeight.w600)),
            const SizedBox(height: 5),
            Text('请求 ${point.requests} · 错误 ${point.errors}'),
            Text(
              '输入 ${point.inputTokens} · 输出 ${point.outputTokens}',
              style: TextStyle(color: t.primaryInk),
            ),
            Text(
              '缓存读取 ${point.cacheReadTokens}',
              style: TextStyle(color: t.violet),
            ),
          ],
        ),
      ),
    );
  }
}

String _two(int value) => value.toString().padLeft(2, '0');
