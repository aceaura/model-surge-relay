import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_timezone/flutter_timezone.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/auto_refresh.dart';
import '../ui/feedback.dart';
import '../ui/log_filter_bar.dart';
import '../ui/policy_reason_labels.dart';
import '../ui/trend_chart.dart';
import 'policy_tuning_card.dart';
import 'upstream_health_tab.dart';

class UsagePage extends StatefulWidget {
  const UsagePage({
    super.key,
    required this.client,
    required this.onOpenSettings,
    required this.onOpenLogs,
    this.active = true,
    this.seed,
    this.timezoneLoader,
    this.onApplyPolicyDraft,
  });

  final ApiClient client;
  final VoidCallback onOpenSettings;
  final ValueChanged<LogFilter> onOpenLogs;
  final bool active;
  final ValueNotifier<RuntimeSeed?>? seed;
  final Future<String> Function()? timezoneLoader;
  final void Function(PolicyDraftSeed seed)? onApplyPolicyDraft;

  @override
  State<UsagePage> createState() => _UsagePageState();
}

class _UsagePageState extends State<UsagePage>
    with SingleTickerProviderStateMixin {
  static const _dimensions = ['downstream', 'upstream', 'policy'];

  late final TabController _tabs;
  late int _tabIndex;
  LogFilter _filter = const LogFilter();
  List<Downstream> _downstreams = const [];
  List<Policy> _policies = const [];
  List<Upstream> _upstreams = const [];
  UsageSummary? _summary;
  UsageTrend? _trend;
  final _breakdowns = <String, List<BreakdownRow>>{};
  Object? _error;
  bool _refreshing = false;
  int _autoRefreshSeconds = 0;
  String _granularity = 'auto';
  int _loadGeneration = 0;
  List<PolicyComparisonRow>? _policyComparison;
  bool _comparisonLoading = false;
  Object? _comparisonError;
  int _comparisonGeneration = 0;

  @override
  void initState() {
    super.initState();
    _tabIndex = widget.seed?.value == null ? 0 : 3;
    _tabs = TabController(length: 4, initialIndex: _tabIndex, vsync: this);
    widget.seed?.addListener(_adoptSeed);
    _load();
  }

  @override
  void didUpdateWidget(UsagePage oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.seed != widget.seed) {
      oldWidget.seed?.removeListener(_adoptSeed);
      widget.seed?.addListener(_adoptSeed);
      _adoptSeed();
    }
    if ((!oldWidget.active && widget.active) ||
        oldWidget.client != widget.client) {
      _load();
    }
  }

  @override
  void dispose() {
    _loadGeneration++;
    _comparisonGeneration++;
    widget.seed?.removeListener(_adoptSeed);
    _tabs.dispose();
    super.dispose();
  }

  void _adoptSeed() {
    if (widget.seed?.value == null || !mounted) return;
    _tabs.animateTo(3);
    _selectTab(3);
  }

  void _openRuntimeTab() {
    _tabs.animateTo(3);
    _selectTab(3);
  }

  void _selectTab(int index) {
    if (_tabIndex == index) return;
    setState(() => _tabIndex = index);
    if (index < _dimensions.length &&
        !_breakdowns.containsKey(_dimensions[index])) {
      _load();
    }
  }

  void _changeFilter(LogFilter filter) {
    if (filter == _filter) return;
    setState(() {
      _filter = filter;
      _breakdowns.clear();
    });
    _load();
  }

  Future<String> _localTimezone() async {
    if (widget.timezoneLoader case final loader?) return loader();
    try {
      return (await FlutterTimezone.getLocalTimezone()).identifier;
    } on MissingPluginException {
      return 'UTC';
    }
  }

  Future<void> _loadComparison() async {
    final generation = ++_comparisonGeneration;
    final filter = _filter;
    setState(() {
      _comparisonLoading = true;
      _comparisonError = null;
    });
    try {
      final rows = await widget.client.usagePolicyComparison(filter);
      if (!mounted || generation != _comparisonGeneration) return;
      setState(() {
        _policyComparison = rows;
        _comparisonLoading = false;
      });
    } catch (error) {
      if (!mounted || generation != _comparisonGeneration) return;
      setState(() {
        _comparisonError = error;
        _comparisonLoading = false;
      });
    }
  }

  Future<void> _load() async {
    _loadComparison();
    // Never drop a newer filter/tab trigger when a previous load is still in flight:
    // _loadGeneration ensures only the newest snapshot commits and clears _refreshing.
    final generation = ++_loadGeneration;
    final filter = _filter;
    final dimension = _tabIndex < _dimensions.length
        ? _dimensions[_tabIndex]
        : null;
    setState(() {
      _refreshing = true;
      _error = null;
    });
    try {
      final timezone = await _localTimezone();
      // Start all requests before awaiting so a refresh updates the page as one snapshot.
      final results = await Future.wait<Object?>([
        widget.client.listDownstreams(),
        widget.client.listPolicies(),
        widget.client.listUpstreams(),
        widget.client.usageSummary(filter),
        widget.client.usageTrend(filter, bucket: _granularity, tz: timezone),
        if (dimension == null)
          Future<UsageBreakdown?>.value()
        else
          widget.client.usageBreakdown(filter, by: dimension),
      ]);
      if (!mounted || generation != _loadGeneration) return;
      final breakdown = results[5] as UsageBreakdown?;
      setState(() {
        _downstreams = results[0] as List<Downstream>;
        _policies = results[1] as List<Policy>;
        _upstreams = results[2] as List<Upstream>;
        _summary = results[3] as UsageSummary;
        _trend = results[4] as UsageTrend;
        if (dimension != null && breakdown != null) {
          final rows = [...breakdown.rows]
            ..sort((left, right) {
              final byOutput = right.outputTokens.compareTo(left.outputTokens);
              if (byOutput != 0) return byOutput;
              return left.name.compareTo(right.name);
            });
          _breakdowns[dimension] = rows;
        }
      });
    } catch (error) {
      if (mounted && generation == _loadGeneration) {
        setState(() => _error = error);
      }
    } finally {
      if (mounted && generation == _loadGeneration) {
        setState(() => _refreshing = false);
      }
    }
  }

  void _openLogs(String dimension, BreakdownRow row) {
    final filter = switch (dimension) {
      'downstream' => _filter.copyWith(downstreamId: row.id),
      'upstream' => _filter.copyWith(upstreamId: row.id),
      'policy' => _filter.copyWith(policyId: row.id),
      _ => _filter,
    };
    widget.onOpenLogs(filter);
  }

  @override
  Widget build(BuildContext context) {
    final summary = _summary;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        _usageHeader(context),
        if (summary == null)
          Expanded(
            child: _error == null
                ? const Center(child: CircularProgressIndicator())
                : ErrorPanel(
                    error: _error!,
                    onRetry: _load,
                    onOpenSettings: widget.onOpenSettings,
                  ),
          )
        else
          Expanded(
            child: SingleChildScrollView(
              padding: const EdgeInsets.fromLTRB(24, 0, 24, 24),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  _UsageSummaryBand(summary: summary),
                  const SizedBox(height: 14),
                  _metricCards(summary),
                  const SizedBox(height: 14),
                  _trendCard(_trend ?? const UsageTrend()),
                  const SizedBox(height: 14),
                  _buildTabs(),
                  const SizedBox(height: 14),
                  if (_tabIndex < _dimensions.length)
                    _breakdownTab(_dimensions[_tabIndex])
                  else
                    UpstreamHealthTab(
                      client: widget.client,
                      onOpenSettings: widget.onOpenSettings,
                      active: widget.active,
                      seed: widget.seed,
                    ),
                  const SizedBox(height: 14),
                  _policyComparisonCard(),
                  const SizedBox(height: 14),
                  PolicyTuningCard(
                    client: widget.client,
                    active: widget.active,
                    onApplyDraft: widget.onApplyPolicyDraft,
                    onOpenRuntime: _openRuntimeTab,
                  ),
                ],
              ),
            ),
          ),
      ],
    );
  }

  String _amountText(String currency, double micros) {
    final amount = (micros / 1e6).toStringAsFixed(4);
    return switch (currency) {
      'USD' => '\$$amount',
      'CNY' => '¥$amount',
      '' => amount,
      _ => '$currency $amount',
    };
  }

  Widget _currencyAmounts(
    List<PolicyCurrencyCost> costs, {
    required double Function(PolicyCurrencyCost) valueOf,
    required String keyPrefix,
  }) {
    if (costs.isEmpty) return const Text('—');
    return Column(
      mainAxisSize: MainAxisSize.min,
      crossAxisAlignment: CrossAxisAlignment.end,
      children: [
        for (var j = 0; j < costs.length; j++)
          Text(
            _amountText(costs[j].currency, valueOf(costs[j])),
            key: Key('$keyPrefix-$j'),
          ),
      ],
    );
  }

  String _ttftText(PolicyComparisonRow row) {
    if (row.ttfbP50Ms == null && row.ttfbP95Ms == null) return '—';
    return '${row.ttfbP50Ms?.round() ?? '—'} / ${row.ttfbP95Ms?.round() ?? '—'} ms';
  }

  Widget _policyComparisonCard() {
    final t = context.tokens;
    final rows = _policyComparison;
    return Container(
      key: const Key('usage-policy-comparison-card'),
      padding: const EdgeInsets.all(20),
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(12),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Row(
            children: [
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      '分组效果横比',
                      style: TextStyle(
                        fontSize: 14,
                        fontWeight: FontWeight.w600,
                        color: t.ink,
                      ),
                    ),
                    const SizedBox(height: 4),
                    Text(
                      '按上游声明价估算（1 主单位 = 1,000,000 micros），非厂商账单；多币种分行展示，绝不混加',
                      style: TextStyle(fontSize: 12, color: t.faint),
                    ),
                  ],
                ),
              ),
              if (_comparisonLoading)
                const SizedBox(
                  width: 16,
                  height: 16,
                  child: CircularProgressIndicator(strokeWidth: 2),
                ),
            ],
          ),
          const SizedBox(height: 12),
          if (_comparisonError != null)
            Padding(
              padding: const EdgeInsets.symmetric(vertical: 12),
              child: Wrap(
                spacing: 12,
                crossAxisAlignment: WrapCrossAlignment.center,
                children: [
                  Text(
                    '横比数据加载失败：${describeError(_comparisonError!)}',
                    style: TextStyle(fontSize: 12, color: t.danger),
                  ),
                  TextButton(
                    key: const Key('usage-policy-comparison-retry'),
                    onPressed: _loadComparison,
                    child: const Text('重试'),
                  ),
                ],
              ),
            )
          else if (rows == null)
            const Padding(
              padding: EdgeInsets.symmetric(vertical: 28),
              child: Center(child: CircularProgressIndicator()),
            )
          else if (rows.isEmpty)
            Padding(
              padding: const EdgeInsets.symmetric(vertical: 24),
              child: Center(
                child: Text(
                  '所选时间范围内暂无分组调用数据',
                  style: TextStyle(fontSize: 12.5, color: t.faint),
                ),
              ),
            )
          else
            SingleChildScrollView(
              scrollDirection: Axis.horizontal,
              child: DataTable(
                headingRowColor: WidgetStatePropertyAll(t.bg),
                headingTextStyle: TextStyle(
                  fontSize: 12,
                  fontWeight: FontWeight.w600,
                  color: t.faint,
                ),
                dataTextStyle: TextStyle(fontSize: 12, color: t.ink),
                headingRowHeight: 40,
                dataRowMinHeight: 52,
                dataRowMaxHeight: 88,
                dividerThickness: 1,
                border: TableBorder(
                  horizontalInside: BorderSide(color: t.border),
                ),
                columnSpacing: 24,
                horizontalMargin: 16,
                columns: const [
                  DataColumn(label: Text('分组')),
                  DataColumn(label: Text('请求数'), numeric: true),
                  DataColumn(label: Text('成功率'), numeric: true),
                  DataColumn(label: Text('重试率'), numeric: true),
                  DataColumn(label: Text('切换率'), numeric: true),
                  DataColumn(label: Text('TTFT P50/P95'), numeric: true),
                  DataColumn(label: Text('估算成本'), numeric: true),
                  DataColumn(label: Text('缓存节省'), numeric: true),
                  DataColumn(label: Text('缓存命中率'), numeric: true),
                ],
                rows: [
                  for (var i = 0; i < rows.length; i++)
                    DataRow(
                      key: ValueKey('policy-comparison-${rows[i].policyId}-$i'),
                      cells: [
                        DataCell(
                          SizedBox(
                            width: 160,
                            child: Column(
                              mainAxisAlignment: MainAxisAlignment.center,
                              crossAxisAlignment: CrossAxisAlignment.start,
                              children: [
                                Text(
                                  rows[i].policyName.isEmpty
                                      ? rows[i].policyId
                                      : rows[i].policyName,
                                  overflow: TextOverflow.ellipsis,
                                ),
                                Text(
                                  policyModeLabelZh(rows[i].mode),
                                  style: TextStyle(
                                    fontSize: 11,
                                    color: t.faint,
                                  ),
                                ),
                              ],
                            ),
                          ),
                        ),
                        DataCell(Text('${rows[i].requests}')),
                        DataCell(Text(_percent(rows[i].successRate))),
                        DataCell(Text(_percent(rows[i].retryRate))),
                        DataCell(Text(_percent(rows[i].switchRate))),
                        DataCell(Text(_ttftText(rows[i]))),
                        DataCell(
                          Tooltip(
                            message:
                                '按声明单价估算（非厂商账单）\n输入 ${rows[i].inputTokens} / 输出 ${rows[i].outputTokens} tokens',
                            child: _currencyAmounts(
                              rows[i].costs,
                              valueOf: (c) => c.estimatedCostMicros,
                              keyPrefix:
                                  'policy-comparison-cost-${rows[i].policyId}',
                            ),
                          ),
                        ),
                        DataCell(
                          Tooltip(
                            message: '按声明单价估算缓存节省（缓存价 0 回退输入价时节省为 0），非厂商账单',
                            child: _currencyAmounts(
                              rows[i].costs,
                              valueOf: (c) => c.estimatedCacheSavingsMicros,
                              keyPrefix:
                                  'policy-comparison-savings-${rows[i].policyId}',
                            ),
                          ),
                        ),
                        DataCell(Text(_percent(rows[i].cacheHitRate))),
                      ],
                    ),
                ],
              ),
            ),
        ],
      ),
    );
  }

  /// Upstream 用量页头形态：单行紧凑描边下拉；窄窗口时标题独占一行居顶，
  /// 筛选器在下紧贴换行，避免标题被多行 Wrap 挤到中间。
  Widget _usageHeader(BuildContext context) {
    final t = context.tokens;
    final filters = [
      if (_error != null && _summary != null)
        Padding(
          padding: const EdgeInsets.symmetric(horizontal: 4),
          child: Text(
            '刷新失败',
            key: const Key('usage-refresh-error'),
            style: TextStyle(fontSize: 12, color: t.danger),
          ),
        ),
      if (_refreshing)
        const Padding(
          padding: EdgeInsets.symmetric(horizontal: 6),
          child: SizedBox(
            width: 16,
            height: 16,
            child: CircularProgressIndicator(strokeWidth: 2),
          ),
        ),
      for (final field in const [
        'source',
        'downstream',
        'policy',
        'upstream',
        'status',
        'retried',
      ])
        LogFilterField(
          field: field,
          filter: _filter,
          onChanged: _changeFilter,
          downstreams: _downstreams,
          policies: _policies,
          upstreams: _upstreams,
        ),
      AutoRefresh(
        seconds: _autoRefreshSeconds,
        active: widget.active,
        onChanged: (seconds) => setState(() => _autoRefreshSeconds = seconds),
        onRefresh: _load,
      ),
      LogFilterField(field: 'range', filter: _filter, onChanged: _changeFilter),
    ];
    final title = Text(
      '用量',
      style: TextStyle(fontSize: 16, fontWeight: FontWeight.w600, color: t.ink),
    );
    return Padding(
      padding: const EdgeInsets.fromLTRB(24, 18, 24, 12),
      child: LayoutBuilder(
        builder: (context, constraints) {
          // 估算筛选器单行宽度：窄窗口拆成「标题行 + 筛选行」两段，宽窗口同行右对齐。
          final twoRows = constraints.maxWidth < 860;
          final wrap = Wrap(
            alignment: twoRows ? WrapAlignment.start : WrapAlignment.end,
            crossAxisAlignment: WrapCrossAlignment.center,
            spacing: 6,
            runSpacing: 6,
            children: filters,
          );
          if (twoRows) {
            return Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              mainAxisSize: MainAxisSize.min,
              children: [
                SizedBox(
                  height: 34,
                  child: Align(alignment: Alignment.centerLeft, child: title),
                ),
                const SizedBox(height: 8),
                wrap,
              ],
            );
          }
          return Row(
            crossAxisAlignment: CrossAxisAlignment.center,
            children: [
              title,
              const SizedBox(width: 12),
              Expanded(child: wrap),
            ],
          );
        },
      ),
    );
  }

  /// Upstream 用量页同款独立 chip 按钮：圆角 8、选中浅主色底+主色描边。
  Widget _chip(String label, bool on, VoidCallback onTap, {Key? key}) {
    final t = context.tokens;
    return InkWell(
      key: key,
      borderRadius: BorderRadius.circular(8),
      onTap: onTap,
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 6),
        decoration: BoxDecoration(
          color: on ? t.primarySoft : Colors.transparent,
          border: Border.all(color: on ? t.primary : t.border),
          borderRadius: BorderRadius.circular(8),
        ),
        child: Text(
          label,
          style: TextStyle(
            fontSize: 12.5,
            fontWeight: on ? FontWeight.w600 : FontWeight.w500,
            color: on ? t.primaryInk : t.dim,
          ),
        ),
      ),
    );
  }

  Widget _trendCard(UsageTrend trend) {
    final t = context.tokens;
    final items = const [('auto', '自动'), ('hour', '按小时'), ('day', '按天')];
    return Container(
      padding: const EdgeInsets.all(20),
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(12),
      ),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Text(
                '使用趋势',
                style: TextStyle(
                  fontSize: 14,
                  fontWeight: FontWeight.w600,
                  color: t.ink,
                ),
              ),
              const Spacer(),
              for (final item in items)
                Padding(
                  padding: const EdgeInsets.only(left: 6),
                  child: _chip(item.$2, _granularity == item.$1, () {
                    if (item.$1 == _granularity) return;
                    setState(() => _granularity = item.$1);
                    _load();
                  }),
                ),
            ],
          ),
          const SizedBox(height: 18),
          TrendChart(points: trend.points, bucket: trend.bucket, height: 220),
          const SizedBox(height: 10),
          Row(
            mainAxisAlignment: MainAxisAlignment.center,
            children: [
              _legend('输入', t.primary),
              _legend('输出', t.success),
              _legend('缓存读取', t.violet),
            ],
          ),
        ],
      ),
    );
  }

  Widget _legend(String label, Color color) {
    return Padding(
      padding: const EdgeInsets.symmetric(horizontal: 10),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          Container(
            width: 8,
            height: 8,
            decoration: BoxDecoration(color: color, shape: BoxShape.circle),
          ),
          const SizedBox(width: 5),
          Text(
            label,
            style: TextStyle(fontSize: 11.5, color: context.tokens.dim),
          ),
        ],
      ),
    );
  }

  Widget _metricCards(UsageSummary summary) =>
      _UsageMetricCards(summary: summary);

  Widget _buildTabs() {
    const labels = ['下游统计', '上游统计', '分组统计', '上游健康'];
    const keys = [
      Key('usage-tab-downstream'),
      Key('usage-tab-upstream'),
      Key('usage-tab-policy'),
      Key('usage-tab-health'),
    ];
    return Wrap(
      spacing: 8,
      runSpacing: 8,
      children: [
        for (var i = 0; i < labels.length; i++)
          _chip(labels[i], _tabIndex == i, () {
            _tabs.animateTo(i);
            _selectTab(i);
          }, key: keys[i]),
      ],
    );
  }

  /// Upstream 自然高度表格卡：无固定 420 空盒，空态只占一小行。
  Widget _breakdownTab(String dimension) {
    final t = context.tokens;
    final rows = _breakdowns[dimension];
    return Container(
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(12),
      ),
      clipBehavior: Clip.antiAlias,
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          _tableHeader(t, const [
            ('名称', 2.2),
            ('请求', 0.8),
            ('成功率', 1.0),
            ('输入', 1.0),
            ('输出', 1.0),
            ('缓存读取', 1.1),
            ('耗时ms', 0.9),
            ('操作', 1.0),
          ]),
          if (rows == null)
            Padding(
              padding: const EdgeInsets.symmetric(vertical: 28),
              child: Center(
                child: SizedBox(
                  width: 20,
                  height: 20,
                  child: CircularProgressIndicator(
                    strokeWidth: 2,
                    color: t.primary,
                  ),
                ),
              ),
            )
          else if (rows.isEmpty)
            _emptyRow(t, '该区间暂无统计数据')
          else
            for (final row in rows) _breakdownRow(t, dimension, row),
        ],
      ),
    );
  }

  Widget _tableHeader(AppTokens t, List<(String, double)> cols) {
    return Container(
      color: t.bg,
      padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 10),
      child: Row(
        children: [
          for (final c in cols)
            Expanded(
              flex: (c.$2 * 10).round(),
              child: Padding(
                padding: const EdgeInsets.symmetric(horizontal: 4),
                child: Text(
                  c.$1,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    fontSize: 12,
                    fontWeight: FontWeight.w600,
                    color: t.faint,
                  ),
                ),
              ),
            ),
        ],
      ),
    );
  }

  Widget _tableRow(AppTokens t, Key key, List<Widget> cells) {
    return Container(
      key: key,
      decoration: BoxDecoration(
        border: Border(top: BorderSide(color: t.border)),
      ),
      padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 10),
      child: Row(children: cells),
    );
  }

  Widget _emptyRow(AppTokens t, String msg) {
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 28),
      child: Center(
        child: Text(msg, style: TextStyle(fontSize: 12.5, color: t.faint)),
      ),
    );
  }

  Widget _cell(
    AppTokens t,
    String text, {
    required double flex,
    Key? key,
    bool mono = false,
  }) {
    return Expanded(
      flex: (flex * 10).round(),
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 4),
        child: Text(
          text,
          key: key,
          maxLines: 1,
          overflow: TextOverflow.ellipsis,
          style: TextStyle(
            fontSize: 12,
            color: t.ink,
            fontFamily: mono ? 'monospace' : null,
          ),
        ),
      ),
    );
  }

  Widget _breakdownRow(AppTokens t, String dimension, BreakdownRow row) {
    return _tableRow(t, ValueKey('usage-row-$dimension-${row.id}'), [
      _cell(
        t,
        row.name.isEmpty ? (row.id.isEmpty ? '—' : row.id) : row.name,
        flex: 2.2,
        mono: true,
      ),
      _cell(t, '${row.requests}', flex: 0.8),
      _cell(t, _percent(row.successRate), flex: 1.0),
      _cell(t, '${row.inputTokens}', flex: 1.0),
      _cell(
        t,
        '${row.outputTokens}',
        flex: 1.0,
        key: ValueKey('usage-output-$dimension-${row.id}'),
      ),
      _cell(t, '${row.cacheReadTokens}', flex: 1.1),
      _cell(t, _number(row.avgDurationMs), flex: 0.9),
      Expanded(
        flex: 10,
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 4),
          child: Align(
            alignment: Alignment.centerLeft,
            child: TextButton(
              key: ValueKey('usage-view-logs-$dimension-${row.id}'),
              style: TextButton.styleFrom(
                padding: const EdgeInsets.symmetric(horizontal: 6),
                minimumSize: const Size(0, 28),
                tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                visualDensity: VisualDensity.compact,
                textStyle: const TextStyle(fontSize: 12),
              ),
              onPressed: row.id.isEmpty
                  ? null
                  : () => _openLogs(dimension, row),
              child: const Text('查看日志'),
            ),
          ),
        ),
      ),
    ]);
  }
}

class _UsageSummaryBand extends StatelessWidget {
  const _UsageSummaryBand({required this.summary});

  final UsageSummary summary;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      padding: const EdgeInsets.all(20),
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(12),
      ),
      child: Row(
        children: [
          Container(
            width: 40,
            height: 40,
            decoration: BoxDecoration(
              color: t.primarySoft,
              shape: BoxShape.circle,
            ),
            child: Icon(Icons.bolt_outlined, size: 20, color: t.primaryInk),
          ),
          const SizedBox(width: 14),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  '真实消耗 Tokens',
                  style: TextStyle(fontSize: 12.5, color: t.faint),
                ),
                const SizedBox(height: 2),
                Text(
                  '${summary.totalTokens}',
                  key: const Key('usage-summary-total-tokens'),
                  style: TextStyle(
                    fontSize: 26,
                    fontWeight: FontWeight.w700,
                    color: t.ink,
                  ),
                ),
              ],
            ),
          ),
          _HeroMetric(
            label: '总请求数',
            value: '${summary.requests}',
            valueKey: const Key('usage-summary-requests'),
          ),
          const SizedBox(width: 28),
          _HeroMetric(
            label: '成功率',
            value: _percent(summary.successRate),
            valueKey: const Key('usage-summary-success-rate'),
          ),
          const SizedBox(width: 28),
          _HeroMetric(
            label: '重试率',
            value: _percent(summary.retryRate),
            valueKey: const Key('usage-summary-retry-rate'),
            color: t.warnInk,
          ),
        ],
      ),
    );
  }
}

class _HeroMetric extends StatelessWidget {
  const _HeroMetric({
    required this.label,
    required this.value,
    required this.valueKey,
    this.color,
  });

  final String label;
  final String value;
  final Key valueKey;
  final Color? color;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.end,
      children: [
        Text(label, style: TextStyle(fontSize: 11.5, color: t.faint)),
        const SizedBox(height: 2),
        Text(
          value,
          key: valueKey,
          style: TextStyle(
            fontSize: 16,
            fontWeight: FontWeight.w600,
            color: color ?? t.ink,
          ),
        ),
      ],
    );
  }
}

class _UsageMetricCards extends StatelessWidget {
  const _UsageMetricCards({required this.summary});

  final UsageSummary summary;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final cards = [
      _MetricCard(
        label: '输入',
        icon: Icons.arrow_downward,
        color: t.primary,
        value: '${summary.inputTokens}',
        valueKey: const Key('usage-summary-input-tokens'),
      ),
      _MetricCard(
        label: '输出',
        icon: Icons.arrow_upward,
        color: t.success,
        value: '${summary.outputTokens}',
        valueKey: const Key('usage-summary-output-tokens'),
      ),
      _MetricCard(
        label: '缓存命中',
        icon: Icons.flash_on_outlined,
        color: t.violet,
        value: '${summary.cacheReadTokens}',
        valueKey: const Key('usage-summary-cache-read-tokens'),
      ),
      _MetricCard(
        label: '缓存命中率',
        icon: Icons.percent,
        color: t.violet,
        value: _percent(summary.cacheHitRate),
        valueKey: const Key('usage-summary-cache-hit-rate'),
        progress: summary.cacheHitRate,
      ),
      _MetricCard(
        label: '首字节耗时',
        icon: Icons.schedule_outlined,
        color: t.dim,
        value: _milliseconds(summary.avgTtfbMs),
        valueKey: const Key('usage-summary-avg-ttfb'),
      ),
    ];
    return Row(
      children: [
        for (var index = 0; index < cards.length; index++) ...[
          if (index > 0) const SizedBox(width: 14),
          Expanded(child: cards[index]),
        ],
      ],
    );
  }
}

class _MetricCard extends StatelessWidget {
  const _MetricCard({
    required this.label,
    required this.icon,
    required this.color,
    required this.value,
    required this.valueKey,
    this.progress,
  });

  final String label;
  final IconData icon;
  final Color color;
  final String value;
  final Key valueKey;
  final double? progress;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      padding: const EdgeInsets.all(16),
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(12),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          SizedBox(
            height: 18,
            child: Row(
              children: [
                Icon(icon, size: 14, color: color),
                const SizedBox(width: 6),
                Expanded(
                  child: Text(
                    label,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 12, color: t.faint),
                  ),
                ),
                if (progress != null) ...[
                  const SizedBox(width: 4),
                  Text(
                    value,
                    key: valueKey,
                    style: TextStyle(
                      fontSize: 12.5,
                      fontWeight: FontWeight.w600,
                      color: t.success,
                    ),
                  ),
                ],
              ],
            ),
          ),
          const SizedBox(height: 8),
          SizedBox(
            height: 26,
            child: progress == null
                ? Align(
                    alignment: Alignment.centerLeft,
                    child: Text(
                      value,
                      key: valueKey,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        fontSize: 18,
                        fontWeight: FontWeight.w600,
                        color: t.ink,
                      ),
                    ),
                  )
                : Align(
                    alignment: Alignment.center,
                    child: ClipRRect(
                      borderRadius: BorderRadius.circular(3),
                      child: LinearProgressIndicator(
                        value: progress!.clamp(0, 1),
                        minHeight: 6,
                        backgroundColor: t.border,
                        valueColor: AlwaysStoppedAnimation(t.violet),
                      ),
                    ),
                  ),
          ),
        ],
      ),
    );
  }
}

String _percent(double? value) =>
    value == null ? '—' : '${(value * 100).toStringAsFixed(1)}%';

String _number(double? value) {
  if (value == null) return '—';
  return value == value.roundToDouble()
      ? value.toStringAsFixed(0)
      : value.toStringAsFixed(1);
}

String _milliseconds(double? value) {
  final formatted = _number(value);
  return formatted == '—' ? formatted : '$formatted ms';
}
