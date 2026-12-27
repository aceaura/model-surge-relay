import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/confirm_dialog.dart';
import '../ui/feedback.dart';
import '../ui/page_header.dart';
import '../ui/styled_dropdown.dart';

class LogsPage extends StatefulWidget {
  const LogsPage({
    super.key,
    required this.client,
    this.onOpenSettings,
    this.active = true,
  });

  final ApiClient client;
  final VoidCallback? onOpenSettings;

  /// 当前是否停留在本页：离开页签时停轮询，避免后台空转。
  final bool active;

  @override
  State<LogsPage> createState() => _LogsPageState();
}

class _LogsPageState extends State<LogsPage> {
  static const _pollInterval = Duration(milliseconds: 1500);
  static const _entryCap = 2000;
  static const _levelOptions = ['all', 'info', 'warn', 'error'];
  static const _levelLabels = {
    'all': '全部级别',
    'info': 'info',
    'warn': 'warn',
    'error': 'error',
  };
  static const _sourceSeed = [
    'proxy',
    'resolve',
    'policy',
    'chat',
    'http',
    'server',
    'misc',
  ];
  static const double _colTime = 64.0;
  static const double _colLevel = 52.0;
  static const double _colSource = 68.0;
  static const double _colGap = 12.0;

  static final _quotedModelRe = RegExp(r'(?:^|\s)model="((?:[^"\\]|\\.)*)"');
  static final _bareModelRe = RegExp(r'(?:^|\s)model=([^\s"]+)');
  static final _quotedUpstreamRe = RegExp(
    r'(?:^|\s)upstream="((?:[^"\\]|\\.)*)"',
  );
  static final _bareUpstreamRe = RegExp(r'(?:^|\s)upstream=([^\s"]+)');

  final List<ServiceLogEntry> _entries = [];
  final ScrollController _scroll = ScrollController();
  Timer? _timer;
  int _since = 0;
  bool _polling = false;
  int _pollGeneration = 0;

  String _level = 'all';
  String _modelFilter = 'all';
  String _upstreamFilter = 'all';
  String _sourceFilter = 'all';

  List<String> _knownModels = [];
  List<String> _knownUpstreams = [];

  bool _follow = true;
  bool _autoPaused = false;
  bool _loading = true;
  Object? _error;
  bool _clearing = false;

  @override
  void initState() {
    super.initState();
    _scroll.addListener(_onUserScroll);
    _loadFilterChoices();
    _reload();
  }

  @override
  void didUpdateWidget(LogsPage oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.active != widget.active) {
      _syncTimer();
      if (widget.active) _loadFilterChoices();
    }
  }

  @override
  void dispose() {
    _timer?.cancel();
    _scroll.removeListener(_onUserScroll);
    _scroll.dispose();
    super.dispose();
  }

  void _syncTimer() {
    if (widget.active && _timer == null && _error == null) {
      _timer = Timer.periodic(_pollInterval, (_) => _poll());
    } else if (!widget.active && _timer != null) {
      _timer?.cancel();
      _timer = null;
    }
  }

  Future<void> _reload() async {
    final gen = ++_pollGeneration;
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      final batch = await widget.client.listServiceLogs(
        since: 0,
        limit: _entryCap,
      );
      if (!mounted || gen != _pollGeneration) return;
      setState(() {
        _replaceEntries(batch.entries);
        _since = batch.next;
        _loading = false;
        _error = null;
      });
      _followToEnd();
      _syncTimer();
    } catch (e) {
      if (!mounted || gen != _pollGeneration) return;
      setState(() {
        _error = e;
        _loading = false;
      });
    }
  }

  Future<void> _poll() async {
    if (_polling || _loading) return;
    _polling = true;
    try {
      final gen = _pollGeneration;
      final cursor = _since;
      final batch = await widget.client.listServiceLogs(
        since: cursor,
        limit: _entryCap,
      );
      if (!mounted || gen != _pollGeneration) return;
      final hasNewEntries =
          batch.entries.isNotEmpty &&
          batch.entries.any(
            (e) => !_entries.any((existing) => existing.seq == e.seq),
          );
      if (!batch.reset && !hasNewEntries && _error == null) {
        _since = batch.next;
        return;
      }
      setState(() {
        if (batch.reset) {
          _replaceEntries(batch.entries);
        } else {
          final merged = <int, ServiceLogEntry>{
            for (final e in _entries) e.seq: e,
          };
          for (final e in batch.entries) {
            merged[e.seq] = e;
          }
          final keys = merged.keys.toList()..sort();
          final start = keys.length > _entryCap ? keys.length - _entryCap : 0;
          _entries
            ..clear()
            ..addAll([for (final k in keys.sublist(start)) merged[k]!]);
        }
        _since = batch.next;
      });
      _followToEnd();
    } catch (_) {
      // 轮询失败静默保留现有列表，下一轮自动重试。
    } finally {
      _polling = false;
    }
  }

  void _replaceEntries(List<ServiceLogEntry> items) {
    final map = <int, ServiceLogEntry>{for (final e in items) e.seq: e};
    final keys = map.keys.toList()..sort();
    final start = keys.length > _entryCap ? keys.length - _entryCap : 0;
    _entries
      ..clear()
      ..addAll([for (final k in keys.sublist(start)) map[k]!]);
  }

  Future<void> _loadFilterChoices() async {
    Future<void> loadUpstreams() async {
      try {
        final list = await widget.client.listUpstreams();
        if (!mounted) return;
        setState(() {
          _knownUpstreams = [
            for (final u in list)
              if (u.name.isNotEmpty) u.name,
          ];
        });
      } catch (_) {}
    }

    Future<void> loadDownstreams() async {
      try {
        final list = await widget.client.listDownstreams();
        if (!mounted) return;
        setState(() {
          _knownModels = [
            for (final d in list)
              if (d.name.isNotEmpty) d.name,
          ];
        });
      } catch (_) {}
    }

    await Future.wait([loadUpstreams(), loadDownstreams()]);
  }

  List<String> _choices(
    List<String> seed,
    String? Function(ServiceLogEntry) extract,
  ) {
    final set = <String>{};
    for (final s in seed) {
      if (s.isNotEmpty && s != 'all') set.add(s);
    }
    for (final e in _entries) {
      final v = extract(e);
      if (v != null && v.isNotEmpty && v != 'all') set.add(v);
    }
    return set.toList();
  }

  String _unquoteGroup(String inner) {
    try {
      final decoded = jsonDecode('"$inner"');
      return decoded is String ? decoded : inner;
    } catch (_) {
      return inner;
    }
  }

  String? _modelOf(ServiceLogEntry e) {
    String? v;
    final m = _quotedModelRe.firstMatch(e.message);
    if (m != null) {
      v = _unquoteGroup(m.group(1)!);
    } else {
      final b = _bareModelRe.firstMatch(e.message);
      if (b != null) v = b.group(1);
    }
    if (v == null || v.isEmpty || v == '-') return null;
    return v;
  }

  String? _upstreamOf(ServiceLogEntry e) {
    String? v;
    final m = _quotedUpstreamRe.firstMatch(e.message);
    if (m != null) {
      v = _unquoteGroup(m.group(1)!);
    } else {
      final b = _bareUpstreamRe.firstMatch(e.message);
      if (b != null) v = b.group(1);
    }
    if (v == null || v.isEmpty || v == '-') return null;
    return v;
  }

  List<ServiceLogEntry> get _filtered => _entries.where((e) {
    if (_level != 'all' && e.level != _level) return false;
    if (_sourceFilter != 'all' && e.source != _sourceFilter) return false;
    if (_modelFilter != 'all' && _modelOf(e) != _modelFilter) return false;
    if (_upstreamFilter != 'all' && _upstreamOf(e) != _upstreamFilter) {
      return false;
    }
    return true;
  }).toList();

  void _followToEnd() {
    if (!_follow) return;
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted || !_scroll.hasClients) return;
      _scroll.jumpTo(_scroll.position.maxScrollExtent);
    });
  }

  void _onUserScroll() {
    if (!_scroll.hasClients) return;
    final p = _scroll.position;
    final atEnd = p.pixels >= p.maxScrollExtent - 40;
    if (_follow && !atEnd) {
      setState(() {
        _follow = false;
        _autoPaused = true;
      });
    } else if (!_follow && _autoPaused && atEnd) {
      setState(() {
        _follow = true;
        _autoPaused = false;
      });
    }
  }

  Future<void> _clear() async {
    if (_clearing) return;
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => const ConfirmDialog(
        title: '清空日志',
        message: '将清空服务端缓冲中本次运行的日志，界面上已展示的内容一并消失。',
        confirmLabel: '清空',
        severity: ConfirmSeverity.warning,
      ),
    );
    if (ok != true) return;
    if (!mounted) return;
    setState(() => _clearing = true);
    try {
      await widget.client.clearServiceLogs();
      if (!mounted) return;
      setState(() {
        _pollGeneration++;
        _entries.clear();
        _since = 0;
      });
    } catch (e) {
      if (mounted) showError(context, e);
    } finally {
      if (mounted) setState(() => _clearing = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Column(
      children: [
        PageHeader(
          title: '日志',
          count: _filtered.length,
          expandedTrailing: true,
          trailingSpacing: 8,
          trailingRunSpacing: 8,
          trailing: [
            StyledDropdown(
              key: const ValueKey('logs-source-filter'),
              value: _sourceFilter,
              options: [
                'all',
                ..._choices(_sourceSeed.toList(), (e) => e.source),
              ],
              labelOf: (o) => o == 'all' ? '全部来源' : o,
              onChanged: (v) => setState(() => _sourceFilter = v ?? 'all'),
              fitContent: true,
              maxFitWidth: 124,
            ),
            StyledDropdown(
              key: const ValueKey('logs-upstream-filter'),
              value: _upstreamFilter,
              options: ['all', ..._choices(_knownUpstreams, _upstreamOf)],
              labelOf: (o) => o == 'all' ? '全部上游' : o,
              onChanged: (v) => setState(() => _upstreamFilter = v ?? 'all'),
              fitContent: true,
              maxFitWidth: 124,
            ),
            StyledDropdown(
              key: const ValueKey('logs-model-filter'),
              value: _modelFilter,
              options: ['all', ..._choices(_knownModels, _modelOf)],
              labelOf: (o) => o == 'all' ? '全部模型' : o,
              onChanged: (v) => setState(() => _modelFilter = v ?? 'all'),
              fitContent: true,
              maxFitWidth: 124,
            ),
            StyledDropdown(
              key: const ValueKey('logs-level-filter'),
              value: _level,
              options: _levelOptions,
              labelOf: (o) => _levelLabels[o] ?? o,
              onChanged: (v) => setState(() => _level = v ?? 'all'),
              fitContent: true,
              maxFitWidth: 124,
            ),
            Tooltip(
              message: _follow ? '自动跟随：开（点击释放）' : '自动跟随：关（点击激活）',
              child: OutlinedButton(
                key: const Key('logs-follow-button'),
                style: OutlinedButton.styleFrom(
                  foregroundColor: _follow ? t.primaryInk : null,
                ),
                onPressed: () {
                  setState(() {
                    _follow = !_follow;
                    _autoPaused = false;
                  });
                  if (_follow) _followToEnd();
                },
                child: Row(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Icon(
                      _follow
                          ? Icons.vertical_align_bottom_rounded
                          : Icons.pause_circle_outline_rounded,
                      size: 15,
                    ),
                    const SizedBox(width: 6),
                    const Text('跟随'),
                  ],
                ),
              ),
            ),
            OutlinedButton(
              key: const Key('logs-clear-button'),
              onPressed: _clear,
              child: const Row(
                mainAxisSize: MainAxisSize.min,
                children: [
                  Icon(Icons.delete_sweep_outlined, size: 15),
                  SizedBox(width: 6),
                  Text('清空'),
                ],
              ),
            ),
          ],
        ),
        Expanded(
          child: Padding(
            padding: const EdgeInsets.fromLTRB(24, 0, 24, 20),
            child: _body(t),
          ),
        ),
      ],
    );
  }

  Widget _body(AppTokens t) {
    if (_loading) {
      return const Center(child: CircularProgressIndicator());
    }
    if (_error != null) {
      return ErrorPanel(
        error: _error!,
        onRetry: _reload,
        onOpenSettings: widget.onOpenSettings,
      );
    }
    final rows = _filtered;
    if (rows.isEmpty) {
      return Center(
        child: Text(
          _entries.isEmpty ? '暂无日志条目，服务产生事件后会自动出现' : '当前筛选条件下暂无日志',
          style: TextStyle(fontSize: 13, color: t.faint),
        ),
      );
    }
    return Card(
      clipBehavior: Clip.antiAlias,
      child: Column(
        children: [
          _columnHead(t),
          const Divider(height: 1),
          Expanded(
            child: ListView.separated(
              key: const Key('service-log-list'),
              controller: _scroll,
              padding: const EdgeInsets.symmetric(vertical: 6),
              itemCount: rows.length,
              separatorBuilder: (_, _) =>
                  const Divider(height: 1, indent: 16, endIndent: 16),
              itemBuilder: (_, i) => _row(t, rows[i]),
            ),
          ),
        ],
      ),
    );
  }

  Widget _columnHead(AppTokens t) {
    const head = TextStyle(fontSize: 11, fontWeight: FontWeight.w600);
    return Container(
      padding: const EdgeInsets.fromLTRB(16, 8, 16, 8),
      color: t.bg,
      child: const Row(
        children: [
          SizedBox(
            width: _colTime,
            child: Text('时间', style: head),
          ),
          SizedBox(width: _colGap),
          SizedBox(
            width: _colLevel,
            child: Text('级别', style: head),
          ),
          SizedBox(width: _colGap),
          SizedBox(
            width: _colSource,
            child: Text('来源', style: head),
          ),
          SizedBox(width: _colGap),
          Text('内容', style: head),
        ],
      ),
    );
  }

  Widget _row(AppTokens t, ServiceLogEntry e) {
    final time = e.time == null ? '--:--:--' : _formatTime(e.time!.toLocal());
    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 5, 16, 5),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          SizedBox(
            width: _colTime,
            child: Text(
              time,
              style: TextStyle(
                fontSize: 11.5,
                color: t.faint,
                fontFamily: AppConst.fontMono,
              ),
            ),
          ),
          const SizedBox(width: _colGap),
          SizedBox(
            width: _colLevel,
            child: Align(
              alignment: Alignment.centerLeft,
              child: _levelChip(t, e.level),
            ),
          ),
          const SizedBox(width: _colGap),
          SizedBox(
            width: _colSource,
            child: Text(
              e.source,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(
                fontSize: 11.5,
                color: t.dim,
                fontFamily: AppConst.fontMono,
              ),
            ),
          ),
          const SizedBox(width: _colGap),
          Expanded(
            child: SelectableText(
              e.message,
              style: TextStyle(fontSize: 12.5, color: t.ink, height: 1.45),
            ),
          ),
        ],
      ),
    );
  }

  static String _formatTime(DateTime at) {
    String p2(int v) => v.toString().padLeft(2, '0');
    return '${p2(at.hour)}:${p2(at.minute)}:${p2(at.second)}';
  }

  Widget _levelChip(AppTokens t, String level) {
    final (bg, fg) = switch (level) {
      'warn' => (t.warn.withValues(alpha: .14), t.warn),
      'error' => (t.dangerSoft, t.danger),
      _ => (t.bg, t.dim),
    };
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 2),
      decoration: BoxDecoration(
        color: bg,
        borderRadius: BorderRadius.circular(6),
      ),
      child: Text(
        level,
        style: TextStyle(
          fontSize: 10.5,
          fontWeight: FontWeight.w600,
          color: fg,
          fontFamily: AppConst.fontMono,
        ),
      ),
    );
  }
}
