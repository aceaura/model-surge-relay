import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/auto_refresh.dart';
import '../ui/feedback.dart';
import '../ui/log_filter_bar.dart';
import '../ui/page_header.dart';
import '../ui/policy_reason_labels.dart';
import '../ui/segmented_tabs.dart';
import 'request_log_detail.dart';
import 'service_log_tab.dart';

class LogsPage extends StatefulWidget {
  const LogsPage({
    super.key,
    required this.client,
    this.onOpenSettings,
    this.active = true,
    this.seed,
    this.initialFilter = const LogFilter(),
  });

  final ApiClient client;
  final VoidCallback? onOpenSettings;
  final bool active;

  /// Usage and chat navigation can push a new filter without rebuilding the page.
  final ValueNotifier<LogFilter?>? seed;
  final LogFilter initialFilter;

  @override
  State<LogsPage> createState() => _LogsPageState();
}

class _LogsPageState extends State<LogsPage>
    with SingleTickerProviderStateMixin {
  late LogFilter _filter = widget.seed?.value ?? widget.initialFilter;
  late final TabController _tabController;
  int _tabIndex = 0;

  @override
  void initState() {
    super.initState();
    _tabController = TabController(length: 2, vsync: this);
    widget.seed?.addListener(_adoptSeed);
  }

  @override
  void didUpdateWidget(LogsPage oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.seed != widget.seed) {
      oldWidget.seed?.removeListener(_adoptSeed);
      widget.seed?.addListener(_adoptSeed);
      _adoptSeed();
    } else if (oldWidget.initialFilter != widget.initialFilter) {
      setState(() => _filter = widget.initialFilter);
    }
  }

  @override
  void dispose() {
    widget.seed?.removeListener(_adoptSeed);
    _tabController.dispose();
    super.dispose();
  }

  void _adoptSeed() {
    final seed = widget.seed?.value;
    if (seed == null || !mounted) return;
    setState(() {
      _filter = seed;
      _tabIndex = 0;
    });
    _tabController.animateTo(0);
  }

  @override
  Widget build(BuildContext context) {
    return Column(
      children: [
        PageHeader(
          title: '日志',
          trailing: [
            if (_tabIndex == 0) ...[
              LogFilterField(
                field: 'source',
                filter: _filter,
                onChanged: (filter) => setState(() => _filter = filter),
              ),
              const SizedBox(width: 8),
            ],
            SegmentedTabs(
              items: const [
                SegmentedTabItem(label: '请求日志'),
                SegmentedTabItem(label: '服务日志'),
              ],
              selectedIndex: _tabIndex,
              onSelected: (index) {
                _tabController.animateTo(index);
                setState(() => _tabIndex = index);
              },
            ),
          ],
        ),
        Expanded(
          child: Padding(
            padding: const EdgeInsets.fromLTRB(24, 0, 24, 20),
            child: IndexedStack(
              index: _tabIndex,
              children: [
                _RequestLogsTab(
                  client: widget.client,
                  active: widget.active && _tabIndex == 0,
                  filter: _filter,
                  onFilterChanged: (filter) => setState(() => _filter = filter),
                  onOpenSettings: widget.onOpenSettings,
                ),
                ServiceLogTab(
                  client: widget.client,
                  active: widget.active && _tabIndex == 1,
                  onOpenSettings: widget.onOpenSettings,
                ),
              ],
            ),
          ),
        ),
      ],
    );
  }
}

class _RequestLogsTab extends StatefulWidget {
  const _RequestLogsTab({
    required this.client,
    required this.active,
    required this.filter,
    required this.onFilterChanged,
    this.onOpenSettings,
  });

  final ApiClient client;
  final bool active;
  final LogFilter filter;
  final ValueChanged<LogFilter> onFilterChanged;
  final VoidCallback? onOpenSettings;

  @override
  State<_RequestLogsTab> createState() => _RequestLogsTabState();
}

class _RequestLogsTabState extends State<_RequestLogsTab> {
  final _requestIdController = TextEditingController();
  List<RequestLogSummary>? _logs;
  List<Downstream> _downstreams = const [];
  List<Policy> _policies = const [];
  List<Upstream> _upstreams = const [];
  String? _nextCursor;
  Object? _error;
  Object? _optionsError;
  bool _loading = false;
  bool _loadingMore = false;
  bool _clearing = false;
  int _generation = 0;
  int _autoRefreshSeconds = 0;

  @override
  void initState() {
    super.initState();
    _requestIdController.text = widget.filter.requestId ?? '';
    if (widget.active) {
      _load();
      _loadOptions();
    }
  }

  @override
  void didUpdateWidget(_RequestLogsTab oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.filter != widget.filter) {
      final requestId = widget.filter.requestId ?? '';
      if (_requestIdController.text != requestId) {
        _requestIdController.value = TextEditingValue(
          text: requestId,
          selection: TextSelection.collapsed(offset: requestId.length),
        );
      }
      if (widget.active) _load();
    }
    if (!oldWidget.active && widget.active) {
      _load();
      _loadOptions();
    }
  }

  @override
  void dispose() {
    _requestIdController.dispose();
    super.dispose();
  }

  Future<void> _loadOptions() async {
    final downstreamsFuture = widget.client.listDownstreams();
    final policiesFuture = widget.client.listPolicies();
    final upstreamsFuture = widget.client.listUpstreams();
    try {
      final downstreams = await downstreamsFuture;
      final policies = await policiesFuture;
      final upstreams = await upstreamsFuture;
      if (!mounted) return;
      setState(() {
        _downstreams = downstreams;
        _policies = policies;
        _upstreams = upstreams;
        _optionsError = null;
      });
    } catch (error) {
      if (mounted) setState(() => _optionsError = error);
    }
  }

  Future<void> _load({bool loadMore = false}) async {
    if (loadMore) {
      if (_loading || _loadingMore || _nextCursor == null) return;
    }
    final generation = loadMore ? _generation : ++_generation;
    setState(() {
      if (loadMore) {
        _loadingMore = true;
      } else {
        _loading = true;
        _loadingMore = false;
      }
      _error = null;
    });
    try {
      final page = await widget.client.listRequestLogs(
        widget.filter,
        cursor: loadMore ? _nextCursor : null,
        limit: 50,
      );
      if (!mounted || generation != _generation) return;
      setState(() {
        _logs = loadMore ? [...?_logs, ...page.items] : page.items;
        _nextCursor = page.nextCursor;
      });
    } catch (error) {
      if (mounted && generation == _generation) {
        setState(() => _error = error);
      }
    } finally {
      if (mounted && generation == _generation) {
        setState(() {
          _loading = false;
          _loadingMore = false;
        });
      }
    }
  }

  Future<void> _clear() async {
    if (_clearing) return;
    final confirmed = await confirm(
      context,
      title: '清空全部请求日志？',
      message: '将永久删除全部请求日志及其路由尝试记录，不影响服务日志。此操作无法撤销。',
      confirmLabel: '确认清空',
    );
    if (!confirmed || !mounted) return;
    setState(() => _clearing = true);
    try {
      await widget.client.clearRequestLogs();
      if (!mounted) return;
      await _load();
      if (mounted) showInfo(context, '请求日志已清空');
    } catch (error) {
      if (mounted) showError(context, error);
    } finally {
      if (mounted) setState(() => _clearing = false);
    }
  }

  void _lookupRequestId() {
    final value = _requestIdController.text.trim();
    final next = widget.filter.copyWith(
      requestId: value.isEmpty ? null : value,
    );
    if (next == widget.filter) {
      _load();
    } else {
      widget.onFilterChanged(next);
    }
  }

  Future<void> _openDetail(RequestLogSummary log) async {
    await showDialog<void>(
      context: context,
      barrierColor: Colors.black26,
      builder: (dialogContext) => Align(
        alignment: Alignment.centerRight,
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 560),
          child: SizedBox(
            width: MediaQuery.sizeOf(dialogContext).width,
            height: double.infinity,
            child: Material(
              elevation: 16,
              child: RequestLogDetailDrawer(
                client: widget.client,
                requestId: log.id,
                onClose: () => Navigator.of(dialogContext).pop(),
              ),
            ),
          ),
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final logs = _logs;
    return Column(
      children: [
        Align(
          alignment: Alignment.centerLeft,
          child: Wrap(
            spacing: 8,
            runSpacing: 8,
            crossAxisAlignment: WrapCrossAlignment.center,
            children: [
              LogFilterField(
                field: 'range',
                filter: widget.filter,
                onChanged: widget.onFilterChanged,
              ),
              LogFilterField(
                field: 'downstream',
                filter: widget.filter,
                onChanged: widget.onFilterChanged,
                downstreams: _downstreams,
              ),
              LogFilterField(
                field: 'policy',
                filter: widget.filter,
                onChanged: widget.onFilterChanged,
                policies: _policies,
              ),
              LogFilterField(
                field: 'upstream',
                filter: widget.filter,
                onChanged: widget.onFilterChanged,
                upstreams: _upstreams,
              ),
              LogFilterField(
                field: 'status',
                filter: widget.filter,
                onChanged: widget.onFilterChanged,
              ),
              LogFilterField(
                field: 'retried',
                filter: widget.filter,
                onChanged: widget.onFilterChanged,
              ),
              SizedBox(
                width: 220,
                child: TextField(
                  key: const Key('request-id-search'),
                  controller: _requestIdController,
                  onSubmitted: (_) => _lookupRequestId(),
                  decoration: InputDecoration(
                    hintText: 'request_id 精确查找',
                    isDense: true,
                    constraints: const BoxConstraints(
                      minHeight: 34,
                      maxHeight: 34,
                    ),
                    contentPadding: const EdgeInsets.symmetric(
                      horizontal: 10,
                      vertical: 0,
                    ),
                    border: OutlineInputBorder(
                      borderRadius: BorderRadius.circular(8),
                    ),
                    prefixIcon: const Icon(Icons.search, size: 16),
                    prefixIconConstraints: const BoxConstraints(
                      minWidth: 30,
                      minHeight: 34,
                    ),
                    suffixIcon: IconButton(
                      key: const Key('request-id-search-submit'),
                      tooltip: '查找',
                      onPressed: _lookupRequestId,
                      visualDensity: VisualDensity.compact,
                      padding: EdgeInsets.zero,
                      constraints: const BoxConstraints(
                        minWidth: 30,
                        minHeight: 34,
                      ),
                      icon: const Icon(Icons.arrow_forward, size: 15),
                    ),
                  ),
                ),
              ),
              AutoRefresh(
                seconds: _autoRefreshSeconds,
                active: widget.active,
                onChanged: (seconds) =>
                    setState(() => _autoRefreshSeconds = seconds),
                onRefresh: _load,
              ),
              OutlinedButton.icon(
                key: const Key('refresh-request-logs'),
                onPressed: _loading ? null : () => _load(),
                style: compactToolbarButtonStyle(),
                icon: const Icon(Icons.refresh, size: 14),
                label: const Text('刷新'),
              ),
              OutlinedButton.icon(
                key: const Key('clear-request-logs'),
                onPressed: _clearing ? null : _clear,
                style: compactToolbarButtonStyle(),
                icon: _clearing
                    ? const SizedBox(
                        width: 14,
                        height: 14,
                        child: CircularProgressIndicator(strokeWidth: 2),
                      )
                    : const Icon(Icons.delete_sweep_outlined, size: 14),
                label: const Text('清空'),
              ),
              if (_loading && logs != null)
                const SizedBox(
                  width: 17,
                  height: 17,
                  child: CircularProgressIndicator(strokeWidth: 2),
                ),
            ],
          ),
        ),
        if (_optionsError != null)
          Align(
            alignment: Alignment.centerLeft,
            child: TextButton.icon(
              onPressed: _loadOptions,
              icon: const Icon(Icons.warning_amber_rounded, size: 15),
              label: Text('筛选选项加载失败：${describeError(_optionsError!)}'),
            ),
          ),
        if (_error != null && logs != null)
          Padding(
            padding: const EdgeInsets.only(top: 8),
            child: Row(
              children: [
                Expanded(
                  child: Text(
                    describeError(_error!),
                    style: TextStyle(color: t.danger, fontSize: 12),
                  ),
                ),
                TextButton(onPressed: () => _load(), child: const Text('重试')),
              ],
            ),
          ),
        const SizedBox(height: 10),
        Expanded(
          child: logs == null && _error != null
              ? ErrorPanel(
                  error: _error!,
                  onRetry: () => _load(),
                  onOpenSettings: widget.onOpenSettings,
                )
              : logs == null
              ? const Center(child: CircularProgressIndicator())
              : logs.isEmpty
              ? _empty()
              : Container(
                  decoration: BoxDecoration(
                    color: t.surface,
                    border: Border.all(color: t.border),
                    borderRadius: BorderRadius.circular(12),
                  ),
                  clipBehavior: Clip.antiAlias,
                  child: Column(
                    children: [
                      Expanded(
                        child: SingleChildScrollView(
                          child: SingleChildScrollView(
                            scrollDirection: Axis.horizontal,
                            child: _table(logs),
                          ),
                        ),
                      ),
                      if (_nextCursor != null)
                        Container(
                          width: double.infinity,
                          padding: const EdgeInsets.all(10),
                          decoration: BoxDecoration(
                            border: Border(top: BorderSide(color: t.border)),
                          ),
                          child: Center(
                            child: OutlinedButton.icon(
                              key: const Key('load-more-request-logs'),
                              onPressed: _loadingMore
                                  ? null
                                  : () => _load(loadMore: true),
                              icon: _loadingMore
                                  ? const SizedBox(
                                      width: 15,
                                      height: 15,
                                      child: CircularProgressIndicator(
                                        strokeWidth: 2,
                                      ),
                                    )
                                  : const Icon(Icons.expand_more, size: 15),
                              label: Text(_loadingMore ? '加载中…' : '加载更多'),
                            ),
                          ),
                        ),
                    ],
                  ),
                ),
        ),
      ],
    );
  }

  Widget _empty() {
    final t = context.tokens;
    return Center(
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          Text('该区间暂无请求', style: TextStyle(fontSize: 13, color: t.faint)),
          if (widget.filter.requestId?.isNotEmpty ?? false) ...[
            const SizedBox(height: 6),
            Text(
              '请核对完整 request_id 或调整其他筛选条件',
              style: TextStyle(color: t.faint, fontSize: 12),
            ),
          ],
        ],
      ),
    );
  }

  Widget _table(List<RequestLogSummary> logs) {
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
      dataRowMinHeight: 42,
      dataRowMaxHeight: 48,
      dividerThickness: 1,
      border: TableBorder(horizontalInside: BorderSide(color: t.border)),
      columnSpacing: 20,
      horizontalMargin: 16,
      columns: const [
        DataColumn(label: Text('时间')),
        DataColumn(label: Text('来源')),
        DataColumn(label: Text('下游')),
        DataColumn(label: Text('分组')),
        DataColumn(label: Text('最终上游')),
        DataColumn(label: Text('尝试'), numeric: true),
        DataColumn(label: Text('状态')),
        DataColumn(label: Text('首字节'), numeric: true),
        DataColumn(label: Text('总耗时'), numeric: true),
        DataColumn(label: Text('输入 / 输出 tokens'), numeric: true),
      ],
      rows: [
        for (final log in logs)
          DataRow(
            key: ValueKey('request-log-row-${log.id}'),
            cells: [
              _cell(log, Text(_stamp(log.createdAt))),
              _cell(log, Text(_sourceLabel(log.source))),
              _cell(log, _nameCell(log.downstreamName, log.downstreamId)),
              _cell(log, _nameCell(log.policyName, log.policyId)),
              _cell(log, _nameCell(log.upstreamName, log.upstreamId)),
              _cell(log, Text('${log.attempts}')),
              _cell(log, _status(log)),
              _cell(log, Text(log.ttfbMs == null ? '—' : '${log.ttfbMs} ms')),
              _cell(log, Text('${log.durationMs} ms')),
              _cell(
                log,
                Tooltip(
                  message: '缓存读取 ${log.cacheReadTokens} tokens',
                  child: Text('${log.inputTokens} / ${log.outputTokens}'),
                ),
              ),
            ],
          ),
      ],
    );
  }

  DataCell _cell(RequestLogSummary log, Widget child) =>
      DataCell(child, onTap: () => _openDetail(log));

  Widget _nameCell(String? name, String? id) {
    final label = name?.isNotEmpty == true ? name! : id;
    return ConstrainedBox(
      constraints: const BoxConstraints(maxWidth: 180),
      child: Text(
        label?.isNotEmpty == true ? label! : '—',
        overflow: TextOverflow.ellipsis,
      ),
    );
  }

  Widget _status(RequestLogSummary log) {
    final t = context.tokens;
    final errorColor = Theme.of(context).colorScheme.error;
    final passthrough =
        isClientPassthroughStatus(log.status, log.statusClass) ||
        log.statusClass == 'client_error';
    final clientLabel = clientErrorSemanticLabelZh(
      log.status,
      errorCode: log.errorCode,
    );
    final (label, color) = switch (log.statusClass) {
      'success' => (statusClassLabelZh('success'), t.success),
      'client_error' => (clientLabel, t.warnInk),
      'rejected' => (statusClassLabelZh('rejected'), t.warnInk),
      'canceled' => (statusClassLabelZh('canceled'), t.dim),
      'upstream_error' => (statusClassLabelZh('upstream_error'), errorColor),
      _ when log.statusClass.isNotEmpty => (log.statusClass, errorColor),
      _ when log.status >= 200 && log.status < 300 => ('成功', t.success),
      _
          when log.status >= 400 &&
              log.status < 500 &&
              log.status != 401 &&
              log.status != 403 &&
              log.status != 429 =>
        (clientLabel, t.warnInk),
      _ when log.status >= 400 && log.status < 500 => (
        statusClassLabelZh('rejected'),
        t.warnInk,
      ),
      _ => (statusClassLabelZh('upstream_error'), errorColor),
    };
    final errorMessage = log.errorMessage?.trim() ?? '';
    final tooltipMessage = passthrough
        ? (errorMessage.isEmpty
              ? clientErrorExplanationZh(log.status, errorCode: log.errorCode)
              : '${clientErrorExplanationZh(log.status, errorCode: log.errorCode)}\n上游返回信息：$errorMessage')
        : (log.errorMessage ?? log.errorCode ?? 'HTTP ${log.status}');
    return Tooltip(
      message: tooltipMessage,
      child: Text(
        log.statusClass == 'upstream_error'
            ? '$label (${log.status})'
            : '$label ${log.status}',
        style: TextStyle(
          color: color,
          fontSize: 12,
          fontWeight: FontWeight.w500,
        ),
      ),
    );
  }
}

String _stamp(DateTime? value) {
  if (value == null) return '—';
  final local = value.toLocal();
  String two(int number) => number.toString().padLeft(2, '0');
  return '${local.month}-${two(local.day)} ${two(local.hour)}:${two(local.minute)}:${two(local.second)}';
}

String _sourceLabel(String source) => switch (source) {
  'gateway' => '网关',
  'chat' => '对话',
  _ => source.isEmpty ? '—' : source,
};
