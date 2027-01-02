import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:msr_admin/theme.dart';
import 'package:msr_admin/ui/compat_status.dart';

void main() {
  test('compatOverallLabel maps local busy slot timeout distinctly', () {
    expect(compatOverallLabel('busy'), '排队超时');
    expect(compatOverallLabel('failed'), '网络不可达');
  });

  testWidgets('compatStatusPill renders busy label without error', (tester) async {
    await tester.pumpWidget(MaterialApp(theme: buildAppTheme(), home: const Scaffold(body: _BusyPillHost())));
    expect(find.text('排队超时'), findsOneWidget);
    expect(tester.takeException(), isNull);
  });
}

class _BusyPillHost extends StatelessWidget {
  const _BusyPillHost();

  @override
  Widget build(BuildContext context) => compatStatusPill(context, 'busy');
}
