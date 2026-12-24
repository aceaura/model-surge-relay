import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/feedback.dart';
import '../ui/styled_dropdown.dart';

/// Process logs are polled incrementally only while this tab and its page are active.
class ServiceLogTab extends StatefulWidget {
  const ServiceLogTab({
    super.key,
    required this.client,
    this.active = true,
    this.onOpenSettings,
  });

  final ApiClient client;
  final bool active;
  final VoidCallback? onOpenSettings;

  @override
  State<ServiceLogTab> createState() => ServiceLogTabState();
}

class ServiceLogTabState extends State<ServiceLogTab> {
  static const _pollInterval = Duration(milliseconds: 1500);
  static const _entryCap = 2000;

  final _scrollController = ScrollController();
  final _knownSources = <String>{};
  Timer? _timer;
  List<ServiceLogEntry> _entries = const [];
  int _since = 0;
  int _generation = 0;
  String _level = '';
  String _source = '';
  bool _follow = true;
  bool _loading = false;
  bool _clearing = false;
  Object? _error;

  List<ServiceLogEntry> get entries => List.unmodifiable(_entries);
  bool get isPolling => _timer?.isActive ?? false;

  @override
  void initState() {
    super.initState();
    if (widget.active) _startPolling();
  }

  @override
  void didUpdateWidget(ServiceLogTab oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.active == widget.active) return;
    if (widget.active) {
      _startPolling();
    } else {
      _stopPolling();
    }
  }

  @override
  void dispose() {
    _stopPolling();
    _scrollController.dispose();
    super.dispose();
  }

  void _startPolling() {
    _stopPolling();
    _timer = Timer.periodic(_pollInterval, (_) => _poll());
    _poll();
  }

  void _stopPolling() {
    _timer?.cancel();
    _timer = null;
  }

  Future<void> _poll() async {
    if (!widget.active || _loading || _clearing) return;
    final generation = _generation;
    setState(() => _error = null);
    _loading = true;
    try {
      final batch = await widget.client.listServiceLogs(
        since: _since,
        limit: 500,
        level: _level.isEmpty ? null : _level,
        source: _source.isEmpty ? null : _source,
      );
      if (!mounted || !widget.active || generation != _generation) return;
      _knownSources.addAll(
        batch.entries
            .map((entry) => entry.source)
            .where((source) => source.isNotEmpty),
      );
      final merged = <int, ServiceLogEntry>{
        if (!batch.reset)
          for (final entry in _entries) entry.seq: entry,
        for (final entry in batch.entries) entry.seq: entry,
      };
      final entries = merged.values.toList()
        ..sort((left, right) => left.seq.compareTo(right.seq));
      if (entries.length > _entryCap) {
        entries.removeRange(0, entries.length - _entryCap);
      }
      setState(() {
        _entries = entries;
        _since = batch.next;
      });
      if (_follow) _scrollToBottom();
    } catch (error) {
      if (mounted && generation == _generation) {
        setState(() => _error = error);
      }
    } finally {
      _loading = false;
    }
  }

  void _scrollToBottom() {
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted || !_follow || !_scrollController.hasClients) return;
      _scrollController.jumpTo(_scrollController.position.maxScrollExtent);
    });
  }

  void _changeFilters({String? level, String? source}) {
    _generation++;
    setState(() {
      _level = level ?? _level;
      _source = source ?? _source;
      _entries = const [];
      _since = 0;
      _error = null;
    });
    _poll();
  }

  Future<void> _clear() async {
    if (_clearing) return;
    setState(() => _clearing = true);
    try {
      await widget.client.clearServiceLogs();
      if (!mounted) return;
      _generation++;
      setState(() {
        _entries = const [];
        _since = 0;
        _error = null;
      });
      showInfo(context, '服务日志已清空');
    } catch (error) {
      if (mounted) showError(context, error);
    } finally {
      if (mounted) setState(() => _clearing = false);
    }
  }

  void _setFollow(bool value) {
    setState(() => _follow = value);
    if (value) _scrollToBottom();
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    if (_entries.isEmpty && _error != null && !_loading) {
      return Column(
        children: [
          _toolbar(),
          Expanded(
            child: ErrorPanel(
              error: _error!,
              onRetry: _poll,
              onOpenSettings: widget.onOpenSettings,
            ),
          ),
        ],
      );
    }
    return Column(
      children: [
        _toolbar(),
        if (_error != null)
          Padding(
            padding: const EdgeInsets.fromLTRB(0, 8, 0, 0),
            child: Row(
              children: [
                Expanded(
                  child: Text(
                    describeError(_error!),
                    style: TextStyle(color: t.danger, fontSize: 12),
                  ),
                ),
                TextButton(onPressed: _poll, child: const Text('重试')),
              ],
            ),
          ),
        const SizedBox(height: 10),
        Expanded(
          child: _entries.isEmpty
              ? Center(
                  child: _loading
                      ? const CircularProgressIndicator()
                      : Text(
                          '暂无服务日志',
                          style: TextStyle(fontSize: 13, color: t.faint),
                        ),
                )
              : Container(
                  decoration: BoxDecoration(
                    color: t.surface,
                    border: Border.all(color: t.border),
                    borderRadius: BorderRadius.circular(12),
                  ),
                  clipBehavior: Clip.antiAlias,
                  child: Column(
                    children: [
                      Container(
                        color: t.bg,
                        padding: const EdgeInsets.symmetric(
                          horizontal: 16,
                          vertical: 8,
                        ),
                        child: Row(
                          children: [
                            const SizedBox(width: 88, child: Text('时间')),
                            const SizedBox(width: 12),
                            const SizedBox(width: 52, child: Text('级别')),
                            const SizedBox(width: 12),
                            const SizedBox(width: 68, child: Text('来源')),
                            const SizedBox(width: 12),
                            const Expanded(child: Text('内容')),
                          ],
                        ),
                      ),
                      Divider(color: t.border, height: 1),
                      Expanded(
                        child: ListView.separated(
                          key: const Key('service-log-list'),
                          controller: _scrollController,
                          padding: const EdgeInsets.symmetric(vertical: 6),
                          itemCount: _entries.length,
                          separatorBuilder: (_, _) => Divider(
                            color: t.border,
                            height: 1,
                            indent: 16,
                            endIndent: 16,
                          ),
                          itemBuilder: (context, index) =>
                              _ServiceLogRow(entry: _entries[index]),
                        ),
                      ),
                    ],
                  ),
                ),
        ),
      ],
    );
  }

  Widget _toolbar() {
    final sources = _knownSources.toList()..sort();
    InputDecoration decoration() => InputDecoration(
      isDense: true,
      contentPadding: const EdgeInsets.symmetric(horizontal: 10, vertical: 7),
      border: OutlineInputBorder(borderRadius: BorderRadius.circular(8)),
    );
    return Wrap(
      spacing: 8,
      runSpacing: 8,
      crossAxisAlignment: WrapCrossAlignment.center,
      children: [
        StyledDropdown(
          key: const Key('service-source-filter'),
          value: _source,
          options: ['', ...sources],
          labelOf: (value) => value.isEmpty ? '全部来源' : value,
          fitContent: true,
          decoration: decoration(),
          onChanged: (value) => _changeFilters(source: value ?? ''),
        ),
        StyledDropdown(
          key: const Key('service-level-filter'),
          value: _level,
          options: const ['', 'DEBUG', 'INFO', 'WARN', 'ERROR'],
          labelOf: (value) => value.isEmpty ? '全部级别' : value,
          fitContent: true,
          decoration: decoration(),
          onChanged: (value) => _changeFilters(level: value ?? ''),
        ),
        OutlinedButton.icon(
          key: const Key('service-log-follow'),
          onPressed: () => _setFollow(!_follow),
          style: OutlinedButton.styleFrom(
            foregroundColor: _follow ? context.tokens.primaryInk : null,
          ),
          icon: Icon(
            _follow ? Icons.vertical_align_bottom : Icons.pause,
            size: 15,
          ),
          label: const Text('跟随'),
        ),
        OutlinedButton.icon(
          key: const Key('clear-service-logs'),
          onPressed: _clearing ? null : _clear,
          icon: _clearing
              ? const SizedBox(
                  width: 15,
                  height: 15,
                  child: CircularProgressIndicator(strokeWidth: 2),
                )
              : const Icon(Icons.delete_sweep_outlined, size: 15),
          label: const Text('清空'),
        ),
        Text(
          '${_entries.length} / 2000',
          style: TextStyle(color: context.tokens.faint, fontSize: 11.5),
        ),
      ],
    );
  }
}

class _ServiceLogRow extends StatelessWidget {
  const _ServiceLogRow({required this.entry});

  final ServiceLogEntry entry;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final (levelColor, levelBackground) = switch (entry.level.toUpperCase()) {
      'ERROR' => (t.dangerInk, t.dangerSoft),
      'WARN' || 'WARNING' => (t.warnInk, t.warnSoft),
      'DEBUG' => (t.faint, t.bg),
      _ => (t.dim, t.bg),
    };
    return Padding(
      padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 5),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          SizedBox(
            width: 88,
            child: Text(
              _time(entry.time),
              style: TextStyle(
                color: t.faint,
                fontFamily: AppConst.fontMono,
                fontSize: 11.5,
              ),
            ),
          ),
          const SizedBox(width: 12),
          Container(
            width: 52,
            alignment: Alignment.center,
            padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 2),
            decoration: BoxDecoration(
              color: levelBackground,
              borderRadius: BorderRadius.circular(6),
            ),
            child: Text(
              entry.level.toUpperCase(),
              style: TextStyle(
                color: levelColor,
                fontSize: 10.5,
                fontWeight: FontWeight.w600,
                fontFamily: AppConst.fontMono,
              ),
            ),
          ),
          const SizedBox(width: 12),
          SizedBox(
            width: 68,
            child: Text(
              entry.source.isEmpty ? '—' : entry.source,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(
                color: t.dim,
                fontSize: 11.5,
                fontFamily: AppConst.fontMono,
              ),
            ),
          ),
          const SizedBox(width: 12),
          Expanded(
            child: SelectableText(
              entry.attrs.isEmpty
                  ? entry.message
                  : '${entry.message}  ${jsonEncode(entry.attrs)}',
              style: TextStyle(color: t.ink, fontSize: 12.5, height: 1.45),
            ),
          ),
        ],
      ),
    );
  }

  static String _time(DateTime? value) {
    if (value == null) return '—';
    final local = value.toLocal();
    String two(int number) => number.toString().padLeft(2, '0');
    String three(int number) => number.toString().padLeft(3, '0');
    return '${two(local.hour)}:${two(local.minute)}:${two(local.second)}.${three(local.millisecond)}';
  }
}
