import 'dart:convert';

import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/compat_status.dart';
import '../ui/feedback.dart';
import '../ui/styled_dropdown.dart';
import '../ui/summary_band.dart';

String cooldownReasonLabel(String reason) => switch (reason) {
  'rate_limit' => '限流',
  'permission' => '权限拒绝',
  'upstream_5xx' => '上游 5xx',
  'transport' => '传输失败',
  'stream_idle' => '流空闲超时',
  'manual' => '手动冷却',
  _ => '—',
};

String cooldownLevelLabel(int level) => level <= 0 ? '基础档' : '第 $level 档';

class UpstreamHealthTab extends StatefulWidget {
  const UpstreamHealthTab({
    super.key,
    required this.client,
    required this.onOpenSettings,
    this.active = true,
    this.seed,
  });

  final ApiClient client;
  final VoidCallback onOpenSettings;
  final bool active;
  final ValueNotifier<RuntimeSeed?>? seed;

  @override
  State<UpstreamHealthTab> createState() => _UpstreamHealthTabState();
}

class _UpstreamHealthTabState extends State<UpstreamHealthTab> {
  List<RuntimeState>? _states;
  AppSettings? _settings;
  Map<String, Upstream> _upstreamsById = const {};
  Object? _error;
  bool _refreshing = false;
  final _resetting = <String>{};
  final _rechecking = <String>{};
  String _policyFilter = 'all';
  String _upstreamFilter = 'all';
  String _statusFilter = 'all';

  @override
  void initState() {
    super.initState();
    _adoptSeed(notify: false);
    widget.seed?.addListener(_adoptSeed);
    if (widget.active) _load();
  }

  @override
  void didUpdateWidget(UpstreamHealthTab oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.seed != widget.seed) {
      oldWidget.seed?.removeListener(_adoptSeed);
      widget.seed?.addListener(_adoptSeed);
      _adoptSeed();
    }
    if (!oldWidget.active && widget.active) _load();
  }

  @override
  void dispose() {
    widget.seed?.removeListener(_adoptSeed);
    super.dispose();
  }

  void _adoptSeed({bool notify = true}) {
    final seed = widget.seed?.value;
    if (seed == null) return;
    void apply() {
      _policyFilter = 'all';
      _upstreamFilter = seed.upstreamId;
      _statusFilter = 'all';
    }

    if (notify && mounted) {
      setState(apply);
    } else {
      apply();
    }
  }

  Future<void> _load() async {
    setState(() {
      _refreshing = true;
      _error = null;
    });
    try {
      final results = await Future.wait([
        widget.client.listRuntime(),
        widget.client.getSettings(),
        widget.client.listUpstreams().catchError((Object _) => <Upstream>[]),
      ]);
      if (!mounted) return;
      final states = results[0] as List<RuntimeState>;
      final settings = (results[1] as SettingsResponse).settings;
      final upstreams = results[2] as List<Upstream>;
      // 只替换数据，三个本地过滤器和滚动位置均不动。
      setState(() {
        _states = states;
        _settings = settings;
        _upstreamsById = {for (final u in upstreams) u.id: u};
      });
    } catch (error) {
      if (mounted) setState(() => _error = error);
    } finally {
      if (mounted) setState(() => _refreshing = false);
    }
  }

  Future<void> _reset(RuntimeState state) async {
    final confirmed = await confirm(
      context,
      title: '重置 ${state.upstreamName} 的健康状态？',
      message: '将清除冷却与连续失败计数，使 Upstream 立即重新参与路由；累计 tokens 与请求数会保留。',
      confirmLabel: '重置健康状态',
    );
    if (!confirmed || !mounted) return;
    setState(() => _resetting.add(state.upstreamId));
    try {
      await widget.client.resetRuntime(state.upstreamId);
      await _load();
      if (mounted) {
        showInfo(context, '${state.upstreamName} 的健康状态已重置，用量已保留');
      }
    } catch (error) {
      if (mounted) showError(context, error);
    } finally {
      if (mounted) setState(() => _resetting.remove(state.upstreamId));
    }
  }

  String _statusOf(RuntimeState state) {
    if (!state.enabled) return 'disabled';
    if (state.cooling) return 'cooling';
    if (!state.hasRecord) return 'no_record';
    return 'normal';
  }

  List<RuntimeState> get _visible {
    return (_states ?? const <RuntimeState>[]).where((state) {
      return (_policyFilter == 'all' ||
              state.policyIds.contains(_policyFilter)) &&
          (_upstreamFilter == 'all' || state.upstreamId == _upstreamFilter) &&
          (_statusFilter == 'all' || _statusOf(state) == _statusFilter);
    }).toList();
  }

  @override
  Widget build(BuildContext context) {
    final states = _states;
    if (states == null && _error == null) {
      return widget.active
          ? const Center(child: CircularProgressIndicator())
          : const SizedBox.shrink();
    }
    if (states == null) {
      return ErrorPanel(
        error: _error!,
        onRetry: _load,
        onOpenSettings: widget.onOpenSettings,
      );
    }
    // 统计始终基于全量响应，不能随本地过滤缩水。
    final cooling = states
        .where((state) => state.enabled && state.cooling)
        .length;
    final disabled = states.where((state) => !state.enabled).length;
    final noRecord = states.where((state) => !state.hasRecord).length;
    final requests = states.fold<int>(
      0,
      (sum, state) => sum + state.usage.requestCount,
    );
    final visible = _visible;
    return SingleChildScrollView(
      key: const Key('upstream-health-scroll'),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          _cooldownSettings(states.length),
          SummaryBand(
            summary: '累计 $requests 次上游请求',
            stats: [
              BandStat('冷却', cooling),
              BandStat('禁用', disabled),
              BandStat('无记录', noRecord),
            ],
            description: '统计基于全量数据；重置仅恢复健康，不清除用量',
          ),
          _filters(states),
          if (_error != null)
            Padding(
              padding: const EdgeInsets.fromLTRB(24, 0, 24, 12),
              child: Row(
                children: [
                  Expanded(
                    child: Text(
                      describeError(_error!),
                      style: TextStyle(color: context.tokens.danger),
                    ),
                  ),
                  TextButton(onPressed: _load, child: const Text('重试')),
                ],
              ),
            ),
          SizedBox(
            height: 360,
            child: Padding(
              padding: const EdgeInsets.fromLTRB(24, 0, 24, 24),
              child: states.isEmpty
                  ? _empty('暂无可展示的 Upstream。请先在上游页配置端点。')
                  : visible.isEmpty
                  ? _empty('没有符合当前过滤条件的 Upstream；全量统计不受影响。')
                  : Container(
                      decoration: BoxDecoration(
                        color: context.tokens.surface,
                        border: Border.all(color: context.tokens.border),
                        borderRadius: BorderRadius.circular(12),
                      ),
                      clipBehavior: Clip.antiAlias,
                      child: SingleChildScrollView(
                        child: SingleChildScrollView(
                          scrollDirection: Axis.horizontal,
                          child: _table(visible),
                        ),
                      ),
                    ),
            ),
          ),
        ],
      ),
    );
  }

  Widget _cooldownSettings(int count) {
    final t = context.tokens;
    final threshold = _settings?.cooldownThreshold;
    final duration = _settings?.cooldownDurationSeconds;
    return Padding(
      padding: const EdgeInsets.fromLTRB(24, 4, 24, 12),
      child: Row(
        children: [
          Expanded(
            child: Wrap(
              spacing: 18,
              runSpacing: 6,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: [
                Text(
                  '冷却阈值：${threshold?.toString() ?? '—'} 次连续失败',
                  key: const Key('upstream-health-cooldown-threshold'),
                  style: TextStyle(fontSize: 12.5, color: t.dim),
                ),
                Text(
                  '冷却时长：${duration?.toString() ?? '—'} 秒',
                  key: const Key('upstream-health-cooldown-duration'),
                  style: TextStyle(fontSize: 12.5, color: t.dim),
                ),
                Text(
                  '$count 个 Upstream',
                  style: TextStyle(fontSize: 12, color: t.faint),
                ),
                Text(
                  '同因连续失败升档（封顶 15 分钟），成功或更换 API Key 自动清零',
                  key: const Key('upstream-health-ladder-note'),
                  style: TextStyle(fontSize: 12, color: t.dim),
                ),
              ],
            ),
          ),
          if (_refreshing)
            const Padding(
              padding: EdgeInsets.only(right: 10),
              child: SizedBox(
                width: 18,
                height: 18,
                child: CircularProgressIndicator(strokeWidth: 2),
              ),
            ),
          OutlinedButton.icon(
            onPressed: _refreshing ? null : _load,
            icon: const Icon(Icons.refresh, size: 17),
            label: const Text('刷新'),
          ),
        ],
      ),
    );
  }

  Widget _filters(List<RuntimeState> states) {
    final policies = <String, String>{};
    final upstreams = <String, String>{};
    for (final state in states) {
      for (var index = 0; index < state.policyIds.length; index++) {
        final id = state.policyIds[index];
        if (id.isEmpty) continue;
        final name = index < state.policyNames.length
            ? state.policyNames[index]
            : '';
        policies[id] = name.isEmpty ? id : name;
      }
      if (_policyFilter == 'all' || state.policyIds.contains(_policyFilter)) {
        upstreams[state.upstreamId] = state.upstreamName;
      }
    }
    String policyLabel(String id) {
      if (id == 'all') return '全部分组';
      return policies[id] ?? '已移除分组 ($id)';
    }

    String upstreamLabel(String id) {
      if (id == 'all') return '全部 Upstream';
      for (final state in states) {
        if (state.upstreamId == id) return state.upstreamName;
      }
      return '已移除 Upstream ($id)';
    }

    InputDecoration decoration() => InputDecoration(
      isDense: true,
      contentPadding: const EdgeInsets.symmetric(horizontal: 10, vertical: 7),
      border: OutlineInputBorder(borderRadius: BorderRadius.circular(8)),
    );
    return Padding(
      padding: const EdgeInsets.fromLTRB(24, 0, 24, 14),
      child: Wrap(
        spacing: 8,
        runSpacing: 8,
        crossAxisAlignment: WrapCrossAlignment.center,
        children: [
          StyledDropdown(
            key: const Key('runtime-policy-filter'),
            value: _policyFilter,
            options: ['all', ...policies.keys],
            labelOf: policyLabel,
            fitContent: true,
            decoration: decoration(),
            onChanged: (value) => setState(() {
              _policyFilter = value ?? 'all';
              _upstreamFilter = 'all';
            }),
          ),
          StyledDropdown(
            key: const Key('runtime-upstream-filter'),
            value: _upstreamFilter,
            options: ['all', ...upstreams.keys],
            labelOf: upstreamLabel,
            fitContent: true,
            decoration: decoration(),
            onChanged: (value) =>
                setState(() => _upstreamFilter = value ?? 'all'),
          ),
          StyledDropdown(
            key: const Key('runtime-status-filter'),
            value: _statusFilter,
            options: const [
              'all',
              'normal',
              'cooling',
              'disabled',
              'no_record',
            ],
            labelOf: (value) => switch (value) {
              'normal' => '正常',
              'cooling' => '冷却中',
              'disabled' => '禁用',
              'no_record' => '无记录',
              _ => '全部状态',
            },
            fitContent: true,
            decoration: decoration(),
            onChanged: (value) =>
                setState(() => _statusFilter = value ?? 'all'),
          ),
        ],
      ),
    );
  }

  Widget _empty(String message) => Container(
    decoration: BoxDecoration(
      color: context.tokens.surface,
      border: Border.all(color: context.tokens.border),
      borderRadius: BorderRadius.circular(12),
    ),
    child: Center(
      child: Text(message, style: TextStyle(color: context.tokens.faint)),
    ),
  );

  Widget _table(List<RuntimeState> states) {
    final t = context.tokens;
    return DataTable(
      headingRowColor: WidgetStatePropertyAll(t.bg),
      headingTextStyle: TextStyle(
        fontSize: 12,
        fontWeight: FontWeight.w600,
        color: t.faint,
      ),
      dataTextStyle: TextStyle(fontSize: 12, color: t.ink),
      headingRowHeight: 40,
      dataRowMinHeight: 46,
      dataRowMaxHeight: 54,
      dividerThickness: 1,
      border: TableBorder(horizontalInside: BorderSide(color: t.border)),
      columnSpacing: 22,
      horizontalMargin: 16,
      columns: const [
        DataColumn(label: Text('分组 / Upstream')),
        DataColumn(label: Text('状态')),
        DataColumn(label: Text('协议兼容性')),
        DataColumn(label: Text('冷却截止')),
        DataColumn(label: Text('连续失败'), numeric: true),
        DataColumn(label: Text('档位 / 原因')),
        DataColumn(label: Text('输入 tokens'), numeric: true),
        DataColumn(label: Text('输出 tokens'), numeric: true),
        DataColumn(label: Text('缓存读取 tokens'), numeric: true),
        DataColumn(label: Text('请求数'), numeric: true),
        DataColumn(label: Text('在途请求'), numeric: true),
        DataColumn(label: Text('TTFT (ms)'), numeric: true),
        DataColumn(label: Text('吞吐 (tokens/s)'), numeric: true),
        DataColumn(label: Text('窗口用量')),
        DataColumn(label: Text('更新时间')),
        DataColumn(label: Text('操作')),
      ],
      rows: [
        for (final state in states)
          DataRow(
            cells: [
              DataCell(
                SizedBox(
                  width: 170,
                  child: Column(
                    mainAxisAlignment: MainAxisAlignment.center,
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        state.policyNames.isEmpty
                            ? '—'
                            : state.policyNames.join('、'),
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(fontSize: 11, color: t.faint),
                      ),
                      Text(
                        state.upstreamName,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(
                          fontSize: 12.5,
                          fontWeight: FontWeight.w600,
                          color: t.ink,
                        ),
                      ),
                    ],
                  ),
                ),
              ),
              DataCell(_status(state)),
              DataCell(_compatCell(state)),
              DataCell(
                Text(
                  state.coolingUntil == null
                      ? '—'
                      : _stamp(state.coolingUntil!),
                ),
              ),
              DataCell(Text('${state.consecutiveFailures}')),
              DataCell(
                SizedBox(
                  width: 104,
                  child: Column(
                    mainAxisAlignment: MainAxisAlignment.center,
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        cooldownLevelLabel(state.cooldownLevel),
                        key: Key('runtime-cooldown-level-${state.upstreamId}'),
                        style: TextStyle(
                          fontSize: 12,
                          fontWeight: FontWeight.w600,
                          color: state.cooldownLevel > 0 ? t.warnInk : t.ink,
                        ),
                      ),
                      Text(
                        cooldownReasonLabel(state.cooldownReason),
                        key: Key('runtime-cooldown-reason-${state.upstreamId}'),
                        style: TextStyle(fontSize: 11, color: t.dim),
                      ),
                    ],
                  ),
                ),
              ),
              DataCell(Text('${state.usage.inputTokens}')),
              DataCell(Text('${state.usage.outputTokens}')),
              DataCell(Text('${state.usage.cacheReadTokens}')),
              DataCell(Text('${state.usage.requestCount}')),
              DataCell(
                Text(
                  state.inflight?.toString() ?? '—',
                  key: Key('runtime-inflight-${state.upstreamId}'),
                ),
              ),
              DataCell(
                Text(
                  state.ttftMs?.toString() ?? '—',
                  key: Key('runtime-ttft-${state.upstreamId}'),
                ),
              ),
              DataCell(
                Text(
                  state.throughputTps?.toString() ?? '—',
                  key: Key('runtime-throughput-${state.upstreamId}'),
                ),
              ),
              DataCell(
                Text(
                  state.windowUsage == null || state.windowUsage!.isEmpty
                      ? '—'
                      : jsonEncode(state.windowUsage),
                  key: Key('runtime-window-${state.upstreamId}'),
                ),
              ),
              DataCell(
                Text(state.updatedAt == null ? '—' : _stamp(state.updatedAt!)),
              ),
              DataCell(
                Row(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    if (_resetting.contains(state.upstreamId))
                      const SizedBox(
                        width: 18,
                        height: 18,
                        child: CircularProgressIndicator(strokeWidth: 2),
                      )
                    else
                      TextButton(
                        onPressed: () => _reset(state),
                        child: const Text('重置'),
                      ),
                    TextButton(
                      key: Key('health-recheck-${state.upstreamId}'),
                      onPressed: _rechecking.contains(state.upstreamId)
                          ? null
                          : () => _recheck(state.upstreamId),
                      child: Text(
                        _rechecking.contains(state.upstreamId)
                            ? '检查中…'
                            : '重新检查',
                      ),
                    ),
                  ],
                ),
              ),
            ],
          ),
      ],
    );
  }

  Widget _compatCell(RuntimeState state) {
    final report = _upstreamsById[state.upstreamId]?.compatibilityReport;
    return Column(
      mainAxisAlignment: MainAxisAlignment.center,
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        compatStatusPill(
          context,
          report?.overallStatus,
          key: Key('health-compat-badge-${state.upstreamId}'),
        ),
        Text(
          report == null ? '—' : formatCompatTime(report.checkedAt),
          key: Key('health-compat-time-${state.upstreamId}'),
          style: TextStyle(fontSize: 10.5, color: context.tokens.faint),
        ),
      ],
    );
  }

  Future<void> _recheck(String upstreamId) async {
    if (_rechecking.contains(upstreamId)) return;
    setState(() => _rechecking.add(upstreamId));
    try {
      await widget.client.checkUpstreamCompatibility(upstreamId);
      final upstreams = await widget.client.listUpstreams();
      if (!mounted) return;
      setState(() {
        _upstreamsById = {for (final u in upstreams) u.id: u};
      });
    } catch (error) {
      if (mounted) showError(context, error);
    } finally {
      if (mounted) setState(() => _rechecking.remove(upstreamId));
    }
  }

  Widget _status(RuntimeState state) {
    final t = context.tokens;
    if (!state.enabled) {
      return StatusPill(label: '禁用', color: t.dim, background: t.bg);
    }
    if (state.cooling) {
      return StatusPill(label: '冷却中', color: t.warnInk, background: t.warnSoft);
    }
    if (!state.hasRecord) {
      return StatusPill(
        label: '无记录',
        color: t.primaryInk,
        background: t.primarySoft,
      );
    }
    return StatusPill(label: '正常', color: t.success, background: t.successSoft);
  }

  static String _stamp(DateTime value) {
    final local = value.toLocal();
    String two(int number) => number.toString().padLeft(2, '0');
    return '${local.year}-${two(local.month)}-${two(local.day)} '
        '${two(local.hour)}:${two(local.minute)}:${two(local.second)}';
  }
}
