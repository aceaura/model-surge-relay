import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/feedback.dart';
import '../ui/page_header.dart';
import '../ui/summary_band.dart';

class RuntimePage extends StatefulWidget {
  const RuntimePage({
    super.key,
    required this.client,
    required this.onOpenSettings,
  });

  final ApiClient client;
  final VoidCallback onOpenSettings;

  @override
  State<RuntimePage> createState() => _RuntimePageState();
}

class _RuntimePageState extends State<RuntimePage> {
  List<RuntimeState>? _states;
  Object? _error;
  bool _refreshing = false;
  final _resetting = <String>{};

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    setState(() {
      _refreshing = true;
      _error = null;
    });
    try {
      final states = await widget.client.listRuntime();
      if (!mounted) return;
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
      title: '重置 ${state.memberName} 的健康状态？',
      message:
          '将清除冷却与连续失败计数，使 Member 立即重新参与路由；'
          '累计 tokens 与请求数会保留。',
      confirmLabel: '重置健康状态',
    );
    if (!confirmed) return;
    setState(() => _resetting.add(state.memberId));
    try {
      await widget.client.resetRuntime(state.memberId);
      await _load();
      if (mounted) showInfo(context, '${state.memberName} 的健康状态已重置，用量已保留');
    } catch (error) {
      if (mounted) showError(context, error);
    } finally {
      if (mounted) setState(() => _resetting.remove(state.memberId));
    }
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
    final cooling = states
        .where((state) => state.enabled && state.cooling)
        .length;
    final disabled = states.where((state) => !state.enabled).length;
    final noRecord = states.where((state) => !state.hasRecord).length;
    final requests = states.fold<int>(
      0,
      (sum, state) => sum + state.usage.requestCount,
    );
    return Column(
      children: [
        PageHeader(
          title: '运行态',
          subtitle: '按 Member 查看健康、冷却与累计用量',
          count: states.length,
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
          description: '重置仅恢复健康，不清除用量',
        ),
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
                ? _empty()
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
                        child: _table(states),
                      ),
                    ),
                  ),
          ),
        ),
      ],
    );
  }

  Widget _empty() => Container(
    decoration: BoxDecoration(
      color: context.tokens.surface,
      border: Border.all(color: context.tokens.border),
      borderRadius: BorderRadius.circular(AppConst.radiusCard),
    ),
    child: Center(
      child: Text(
        '暂无可展示的 Member。请先在模型组中配置上游。',
        style: TextStyle(color: context.tokens.faint),
      ),
    ),
  );

  Widget _table(List<RuntimeState> states) {
    final t = context.tokens;
    return DataTable(
      headingRowColor: WidgetStatePropertyAll(t.bg),
      columnSpacing: 22,
      horizontalMargin: 16,
      columns: const [
        DataColumn(label: Text('Group / Member')),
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
                        state.groupName,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(fontSize: 11, color: t.faint),
                      ),
                      Text(
                        state.memberName,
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
                _resetting.contains(state.memberId)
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
