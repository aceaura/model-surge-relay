import 'package:flutter/material.dart';

import '../models.dart';
import '../theme.dart';
import 'styled_dropdown.dart';

/// 紧凑工具栏按钮尺寸（高 34，与 FilterSelect 触发器对齐）。
ButtonStyle compactToolbarButtonStyle() => OutlinedButton.styleFrom(
  minimumSize: const Size(0, 34),
  padding: const EdgeInsets.symmetric(horizontal: 10),
  tapTargetSize: MaterialTapTargetSize.shrinkWrap,
  textStyle: const TextStyle(fontSize: 12.5, fontWeight: FontWeight.w600),
);

/// 日志与用量页共用的筛选条。空字符串仅用于下拉中的「全部」选项，
/// 写回 [LogFilter] 时统一规范为 null。
class LogFilterBar extends StatelessWidget {
  const LogFilterBar({
    super.key,
    required this.filter,
    required this.onChanged,
    this.downstreams = const [],
    this.policies = const [],
    this.upstreams = const [],
    this.showStatus = true,
    this.showRetried = true,
    this.compact = false,
    this.fields,
  });

  final LogFilter filter;
  final ValueChanged<LogFilter> onChanged;
  final List<Downstream> downstreams;
  final List<Policy> policies;
  final List<Upstream> upstreams;
  final bool showStatus;
  final bool showRetried;
  final bool compact;

  /// 指定渲染字段子集及顺序；null 时按默认顺序渲染全部启用字段。
  final List<String>? fields;

  static const fieldOrder = [
    'range',
    'source',
    'downstream',
    'policy',
    'upstream',
    'status',
    'retried',
  ];

  static const timeRanges = ['today', '7d', '30d', 'all'];
  static const sources = ['', 'gateway', 'chat'];
  static const statusClasses = [
    '',
    'success',
    'client_error',
    'upstream_error',
    'rejected',
  ];
  static const retryValues = ['', 'true', 'false'];

  static String timeRangeLabel(String value) => switch (value) {
    'today' => '当天',
    '7d' => '近 7 天',
    '30d' => '近 30 天',
    'all' => '全部时间',
    _ => value,
  };

  static String sourceLabel(String value) => switch (value) {
    '' => '全部来源',
    'gateway' => '网关',
    'chat' => '对话',
    _ => value,
  };

  static String statusLabel(String value) => switch (value) {
    '' => '全部状态',
    'success' => '成功',
    'client_error' => '客户端错误',
    'upstream_error' => '上游错误',
    'rejected' => '被拒',
    _ => value,
  };

  static String retryLabel(String value) => switch (value) {
    '' => '是否重试',
    'true' => '仅看重试',
    'false' => '未重试',
    _ => value,
  };

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final order = fields ?? fieldOrder;
    final filters = Wrap(
      spacing: 8,
      runSpacing: 8,
      crossAxisAlignment: WrapCrossAlignment.center,
      children: [
        for (final field in order)
          if (field != 'status' || showStatus)
            if (field != 'retried' || showRetried)
              LogFilterField(
                field: field,
                filter: filter,
                downstreams: downstreams,
                policies: policies,
                upstreams: upstreams,
                onChanged: onChanged,
              ),
      ],
    );
    if (compact) return filters;
    return Container(
      padding: const EdgeInsets.all(12),
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(AppConst.radiusCard),
      ),
      child: filters,
    );
  }
}

/// 单个筛选字段的紧凑工具栏下拉，保留固定 key 便于定位与测试。
class LogFilterField extends StatelessWidget {
  const LogFilterField({
    super.key,
    required this.field,
    required this.filter,
    required this.onChanged,
    this.downstreams = const [],
    this.policies = const [],
    this.upstreams = const [],
  });

  final String field;
  final LogFilter filter;
  final ValueChanged<LogFilter> onChanged;
  final List<Downstream> downstreams;
  final List<Policy> policies;
  final List<Upstream> upstreams;

  static String? _selected(String? value) =>
      value == null || value.isEmpty ? null : value;

  @override
  Widget build(BuildContext context) {
    return switch (field) {
      'range' => StyledDropdown(
        key: const ValueKey('log-filter-range'),
        toolbar: true,
        maxToolbarWidth: 112,
        value: filter.range,
        options: LogFilterBar.timeRanges,
        labelOf: LogFilterBar.timeRangeLabel,
        onChanged: (value) => onChanged(filter.copyWith(range: value ?? '7d')),
      ),
      'source' => StyledDropdown(
        key: const ValueKey('log-filter-source'),
        toolbar: true,
        maxToolbarWidth: 112,
        value: filter.source ?? '',
        options: LogFilterBar.sources,
        labelOf: LogFilterBar.sourceLabel,
        onChanged: (value) =>
            onChanged(filter.copyWith(source: _selected(value))),
      ),
      'downstream' => StyledDropdown(
        key: const ValueKey('log-filter-downstream'),
        toolbar: true,
        maxToolbarWidth: 132,
        value: filter.downstreamId ?? '',
        options: ['', for (final item in downstreams) item.id],
        labelOf: (id) {
          if (id.isEmpty) return '全部下游';
          for (final item in downstreams) {
            if (item.id == id) return item.name.isEmpty ? item.id : item.name;
          }
          return id;
        },
        onChanged: (value) =>
            onChanged(filter.copyWith(downstreamId: _selected(value))),
      ),
      'policy' => StyledDropdown(
        key: const ValueKey('log-filter-policy'),
        toolbar: true,
        maxToolbarWidth: 132,
        value: filter.policyId ?? '',
        options: ['', for (final item in policies) item.id],
        labelOf: (id) {
          if (id.isEmpty) return '全部分组';
          for (final item in policies) {
            if (item.id == id) return item.name.isEmpty ? item.id : item.name;
          }
          return id;
        },
        onChanged: (value) =>
            onChanged(filter.copyWith(policyId: _selected(value))),
      ),
      'upstream' => StyledDropdown(
        key: const ValueKey('log-filter-upstream'),
        toolbar: true,
        maxToolbarWidth: 132,
        value: filter.upstreamId ?? '',
        options: ['', for (final item in upstreams) item.id],
        labelOf: (id) {
          if (id.isEmpty) return '全部上游';
          for (final item in upstreams) {
            if (item.id == id) return item.name.isEmpty ? item.id : item.name;
          }
          return id;
        },
        onChanged: (value) =>
            onChanged(filter.copyWith(upstreamId: _selected(value))),
      ),
      'status' => StyledDropdown(
        key: const ValueKey('log-filter-status'),
        toolbar: true,
        maxToolbarWidth: 124,
        value: filter.statusClass ?? '',
        options: LogFilterBar.statusClasses,
        labelOf: LogFilterBar.statusLabel,
        onChanged: (value) =>
            onChanged(filter.copyWith(statusClass: _selected(value))),
      ),
      'retried' => StyledDropdown(
        key: const ValueKey('log-filter-retried'),
        toolbar: true,
        maxToolbarWidth: 116,
        value: switch (filter.retried) {
          true => 'true',
          false => 'false',
          null => '',
        },
        options: LogFilterBar.retryValues,
        labelOf: LogFilterBar.retryLabel,
        onChanged: (value) => onChanged(
          filter.copyWith(
            retried: switch (value) {
              'true' => true,
              'false' => false,
              _ => null,
            },
          ),
        ),
      ),
      _ => throw ArgumentError('未知筛选字段: $field'),
    };
  }
}
