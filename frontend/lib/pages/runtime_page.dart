import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/feedback.dart';
import '../ui/page_header.dart';
import '../ui/styled_dropdown.dart';
import '../ui/summary_band.dart';

class RuntimePage extends StatefulWidget {
  const RuntimePage({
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
  State<RuntimePage> createState() => _RuntimePageState();
}

class _RuntimePageState extends State<RuntimePage> {
  List<RuntimeState>? _states;
  Object? _error;
  bool _refreshing = false;
  final _resetting = <String>{};
  String _groupFilter = 'all';
  String _upstreamFilter = 'all';
  String _statusFilter = 'all';

  @override
  void initState() {
    super.initState();
    _adoptSeed(notify: false);
    widget.seed?.addListener(_adoptSeed);
    _load();
  }

  @override
  void didUpdateWidget(RuntimePage oldWidget) {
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
      _groupFilter = 'all';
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
      final states = await widget.client.listRuntime();
      if (!mounted) return;
      // 只替换数据，三个本地过滤器和滚动位置均不动。
      setState(() => _states = states);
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
    if (!confirmed) return;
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
      return (_groupFilter == 'all' || state.groupIds.contains(_groupFilter)) &&
          (_upstreamFilter == 'all' || state.upstreamId == _upstreamFilter) &&
          (_statusFilter == 'all' || _statusOf(state) == _statusFilter);
    }).toList();
  }

  @override
  Widget build(BuildContext context) {
    final states = _states;
    if (states == null && _error == null) {
      return const Center(child: CircularProgressIndicator());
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
    return Column(
      children: [
        PageHeader(
          title: '运行态',
          subtitle: '按 Upstream 查看健康、冷却与累计用量',
          count: visible.length,
          trailing: [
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
        SummaryBand(
          summary: '累计 $requests 次上游请求',
          stats: [
            BandStat('冷却', cooling, tone: BandTone.warn),
            BandStat('禁用', disabled),
            BandStat('无记录', noRecord, tone: BandTone.primary),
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
        Expanded(
          child: Padding(
            padding: const EdgeInsets.fromLTRB(24, 0, 24, 24),
            child: states.isEmpty
                ? _empty('暂无可展示的 Upstream。请先在上游管理中配置端点。')
                : visible.isEmpty
                ? _empty('没有符合当前过滤条件的 Upstream；全量统计不受影响。')
                : Container(
                    decoration: BoxDecoration(
                      color: context.tokens.surface,
                      border: Border.all(color: context.tokens.border),
                      borderRadius: BorderRadius.circular(AppConst.radiusCard),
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
    );
  }

  Widget _filters(List<RuntimeState> states) {
    final groups = <String, String>{};
    final upstreams = <String, String>{};
    for (final state in states) {
      for (var index = 0; index < state.groupIds.length; index++) {
        final id = state.groupIds[index];
        if (id.isEmpty) continue;
        final name = index < state.groupNames.length
            ? state.groupNames[index]
            : '';
        groups[id] = name.isEmpty ? id : name;
      }
      if (_groupFilter == 'all' || state.groupIds.contains(_groupFilter)) {
        upstreams[state.upstreamId] = state.upstreamName;
      }
    }
    String groupLabel(String id) {
      if (id == 'all') return '全部 Group';
      return groups[id] ?? '已移除 Group ($id)';
    }

    String upstreamLabel(String id) {
      if (id == 'all') return '全部 Upstream';
      for (final state in states) {
        if (state.upstreamId == id) return state.upstreamName;
      }
      return '已移除 Upstream ($id)';
    }

    return Padding(
      padding: const EdgeInsets.fromLTRB(24, 0, 24, 14),
      child: Wrap(
        spacing: 10,
        runSpacing: 8,
        crossAxisAlignment: WrapCrossAlignment.center,
        children: [
          StyledDropdown(
            key: const Key('runtime-group-filter'),
            value: _groupFilter,
            options: ['all', ...groups.keys],
            labelOf: groupLabel,
            fitContent: true,
            decoration: const InputDecoration(
              labelText: 'Group',
              border: OutlineInputBorder(),
            ),
            onChanged: (value) => setState(() {
              _groupFilter = value ?? 'all';
              _upstreamFilter = 'all';
            }),
          ),
          StyledDropdown(
            key: const Key('runtime-upstream-filter'),
            value: _upstreamFilter,
            options: ['all', ...upstreams.keys],
            labelOf: upstreamLabel,
            fitContent: true,
            decoration: const InputDecoration(
              labelText: 'Upstream',
              border: OutlineInputBorder(),
            ),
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
            decoration: const InputDecoration(
              labelText: '状态',
              border: OutlineInputBorder(),
            ),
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
      borderRadius: BorderRadius.circular(AppConst.radiusCard),
    ),
    child: Center(
      child: Text(message, style: TextStyle(color: context.tokens.faint)),
    ),
  );

  Widget _table(List<RuntimeState> states) {
    final t = context.tokens;
    return DataTable(
      headingRowColor: WidgetStatePropertyAll(t.bg),
      columnSpacing: 22,
      horizontalMargin: 16,
      columns: const [
        DataColumn(label: Text('Group / Upstream')),
        DataColumn(label: Text('状态')),
        DataColumn(label: Text('冷却截止')),
        DataColumn(label: Text('连续失败'), numeric: true),
        DataColumn(label: Text('输入 tokens'), numeric: true),
        DataColumn(label: Text('输出 tokens'), numeric: true),
        DataColumn(label: Text('缓存读取 tokens'), numeric: true),
        DataColumn(label: Text('请求数'), numeric: true),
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
                        state.groupNames.isEmpty
                            ? '—'
                            : state.groupNames.join('、'),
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
              DataCell(
                Text(
                  state.coolingUntil == null
                      ? '—'
                      : _stamp(state.coolingUntil!),
                ),
              ),
              DataCell(Text('${state.consecutiveFailures}')),
              DataCell(Text('${state.usage.inputTokens}')),
              DataCell(Text('${state.usage.outputTokens}')),
              DataCell(Text('${state.usage.cacheReadTokens}')),
              DataCell(Text('${state.usage.requestCount}')),
              DataCell(
                Text(state.updatedAt == null ? '—' : _stamp(state.updatedAt!)),
              ),
              DataCell(
                _resetting.contains(state.upstreamId)
                    ? const SizedBox(
                        width: 18,
                        height: 18,
                        child: CircularProgressIndicator(strokeWidth: 2),
                      )
                    : TextButton(
                        onPressed: () => _reset(state),
                        child: const Text('重置'),
                      ),
              ),
            ],
          ),
      ],
    );
  }

  Widget _status(RuntimeState state) {
    final t = context.tokens;
    if (!state.enabled) {
      return StatusPill(label: '禁用', color: t.dim, background: t.bg);
    }
    if (state.cooling) {
      return StatusPill(
        label: '冷却中',
        color: t.warn,
        background: t.warn.withValues(alpha: .12),
      );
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
