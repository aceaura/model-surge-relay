import 'dart:async';

import 'package:flutter/material.dart';

import 'styled_dropdown.dart';

/// 只在 interval > 0 且 active 时持有计时器；停用、失活和 dispose 均立即取消。
/// 上一次刷新尚未结束时跳过并发 tick。
class AutoRefreshController extends ChangeNotifier {
  factory AutoRefreshController({
    required FutureOr<void> Function() onRefresh,
    void Function(Object error, StackTrace stackTrace)? onError,
    Duration interval = Duration.zero,
    bool active = false,
  }) =>
      AutoRefreshController._(onRefresh, onError, interval, active)
        .._syncTimer();

  AutoRefreshController._(
    this.onRefresh,
    this.onError,
    this._interval,
    this._active,
  );

  final FutureOr<void> Function() onRefresh;
  final void Function(Object error, StackTrace stackTrace)? onError;

  Timer? _timer;
  Duration _interval;
  bool _active;
  bool _refreshing = false;
  bool _disposed = false;

  Duration get interval => _interval;
  bool get active => _active;
  bool get enabled => _interval > Duration.zero;
  bool get isRefreshing => _refreshing;
  bool get isTimerActive => _timer?.isActive ?? false;

  void setInterval(Duration value) => update(interval: value);

  void setActive(bool value) => update(active: value);

  void update({Duration? interval, bool? active}) {
    final nextInterval = interval ?? _interval;
    final nextActive = active ?? _active;
    if (nextInterval == _interval && nextActive == _active) return;
    _interval = nextInterval;
    _active = nextActive;
    _syncTimer();
    if (!_disposed) notifyListeners();
  }

  void _syncTimer() {
    _timer?.cancel();
    _timer = null;
    if (_disposed || !_active || _interval <= Duration.zero) return;
    _timer = Timer.periodic(_interval, (_) => _tick());
  }

  Future<void> _tick() async {
    if (_disposed || !_active || !enabled || _refreshing) return;
    _refreshing = true;
    notifyListeners();
    try {
      await onRefresh();
    } catch (error, stackTrace) {
      onError?.call(error, stackTrace);
    } finally {
      _refreshing = false;
      if (!_disposed) notifyListeners();
    }
  }

  @override
  void dispose() {
    _disposed = true;
    _timer?.cancel();
    _timer = null;
    super.dispose();
  }
}

/// 关 / 5 / 10 / 30 / 60 秒自动刷新选择器。
class AutoRefresh extends StatefulWidget {
  const AutoRefresh({
    super.key,
    required this.seconds,
    required this.active,
    required this.onChanged,
    required this.onRefresh,
  });

  final int seconds;
  final bool active;
  final ValueChanged<int> onChanged;
  final FutureOr<void> Function() onRefresh;

  static const intervals = [0, 5, 10, 30, 60];

  @override
  State<AutoRefresh> createState() => _AutoRefreshState();
}

class _AutoRefreshState extends State<AutoRefresh> {
  late final AutoRefreshController _controller;

  @override
  void initState() {
    super.initState();
    _controller = AutoRefreshController(
      interval: Duration(seconds: widget.seconds),
      active: widget.active,
      onRefresh: () => widget.onRefresh(),
    );
  }

  @override
  void didUpdateWidget(AutoRefresh oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.seconds != widget.seconds ||
        oldWidget.active != widget.active) {
      _controller.update(
        interval: Duration(seconds: widget.seconds),
        active: widget.active,
      );
    }
  }

  @override
  void dispose() {
    _controller.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return StyledDropdown(
      key: const ValueKey('auto-refresh-interval'),
      value: '${widget.seconds}',
      options: [for (final seconds in AutoRefresh.intervals) '$seconds'],
      labelOf: (value) => value == '0' ? '关' : '$value 秒',
      toolbar: true,
      prefixIcon: Icons.refresh_rounded,
      maxToolbarWidth: 104.0,
      onChanged: (value) {
        final seconds = int.tryParse(value ?? '') ?? 0;
        _controller.setInterval(Duration(seconds: seconds));
        widget.onChanged(seconds);
      },
    );
  }
}
