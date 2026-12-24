import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:msr_admin/models.dart';
import 'package:msr_admin/ui/log_filter_bar.dart';
import 'package:msr_admin/ui/styled_dropdown.dart';

import 'test_support.dart';

void main() {
  testWidgets('共享筛选条展示七类筛选并写回规范值', (tester) async {
    var filter = const LogFilter();
    final downstreams = [Downstream.fromJson(downstreamJson())];
    final policies = [Policy.fromJson(policyJson())];
    final upstreams = [Upstream.fromJson(upstreamJson(id: 'u1'))];
    await pumpPage(
      tester,
      StatefulBuilder(
        builder: (context, setState) => LogFilterBar(
          filter: filter,
          downstreams: downstreams,
          policies: policies,
          upstreams: upstreams,
          onChanged: (value) => setState(() => filter = value),
        ),
      ),
    );

    expect(find.byType(StyledDropdown), findsNWidgets(7));
    expect(find.text('近 7 天'), findsOneWidget);
    expect(find.text('全部来源'), findsOneWidget);
    expect(
      tester
          .widget<StyledDropdown>(
            find.byKey(const ValueKey('log-filter-downstream')),
          )
          .labelOf!('d1'),
      'public-model',
    );
    expect(
      tester
          .widget<StyledDropdown>(
            find.byKey(const ValueKey('log-filter-policy')),
          )
          .labelOf!('p1'),
      'pool',
    );
    expect(
      tester
          .widget<StyledDropdown>(
            find.byKey(const ValueKey('log-filter-upstream')),
          )
          .labelOf!('u1'),
      'u1',
    );

    tester
        .widget<StyledDropdown>(find.byKey(const ValueKey('log-filter-source')))
        .onChanged('chat');
    await tester.pump();
    expect(filter.source, 'chat');

    tester
        .widget<StyledDropdown>(
          find.byKey(const ValueKey('log-filter-retried')),
        )
        .onChanged('true');
    await tester.pump();
    expect(filter.retried, isTrue);

    tester
        .widget<StyledDropdown>(find.byKey(const ValueKey('log-filter-source')))
        .onChanged('');
    await tester.pump();
    expect(filter.source, isNull);
    expect(filter.retried, isTrue);
    expect(LogFilterBar.statusLabel('client_error'), '客户端错误');
  });

  testWidgets('用量模式可隐藏状态与重试筛选', (tester) async {
    await pumpPage(
      tester,
      LogFilterBar(
        filter: const LogFilter(range: 'all'),
        showStatus: false,
        showRetried: false,
        onChanged: (_) {},
      ),
    );

    expect(find.byType(StyledDropdown), findsNWidgets(5));
    expect(find.byKey(const ValueKey('log-filter-status')), findsNothing);
    expect(find.byKey(const ValueKey('log-filter-retried')), findsNothing);
    expect(find.text('全部时间'), findsOneWidget);
  });
}
