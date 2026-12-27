import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:msr_admin/api_client.dart';
import 'package:msr_admin/theme.dart';

ApiClient fakeClient(
  Future<http.Response> Function(http.Request request) handler,
) => ApiClient(
  baseUrl: 'http://relay.test',
  adminKey: 'admin-secret',
  httpClient: MockClient(handler),
);

Future<void> pumpPage(WidgetTester tester, Widget child) async {
  tester.view.physicalSize = const Size(1500, 1000);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(
    MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: child),
    ),
  );
  await tester.pumpAndSettle();
}

Map<String, dynamic> policyJson({
  String id = 'p1',
  String name = 'pool',
  String note = 'primary pool',
  bool enabled = true,
  String mode = 'failover',
  Map<String, dynamic>? config,
  List<Map<String, dynamic>>? upstreams,
  int upstreamCount = 1,
  int downstreamCount = 0,
}) => {
  'id': id,
  'name': name,
  'note': note,
  'enabled': enabled,
  'mode': mode,
  'config': ?config,
  'upstreams': ?upstreams,
  'upstream_count': upstreamCount,
  'downstream_count': downstreamCount,
  'created_at': '2026-11-28T08:00:00Z',
  'updated_at': '2026-11-28T09:00:00Z',
};

Map<String, dynamic> downstreamJson({
  String id = 'd1',
  String name = 'public-model',
  String note = 'public endpoint',
  bool enabled = true,
  String policyId = 'p1',
  String policyName = 'pool',
  String policyMode = 'failover',
  int upstreamCount = 1,
}) => {
  'id': id,
  'name': name,
  'note': note,
  'enabled': enabled,
  'policy_id': policyId,
  'policy': {
    'name': policyName,
    'mode': policyMode,
    'upstream_count': upstreamCount,
  },
  'created_at': '2026-11-28T08:00:00Z',
  'updated_at': '2026-11-28T09:00:00Z',
};

Map<String, dynamic> upstreamJson({
  required String id,
  String? name,
  String protocol = 'chat_completions',
  String? baseUrl,
  String? nativeModel,
  bool apiKeyConfigured = true,
  bool enabled = true,
  Map<String, dynamic> defaults = const {},
  Map<String, dynamic> overrides = const {},
  List<String> strip = const [],
  bool effortEnabled = false,
  String effortIn = '',
  String effortFormat = '',
  List<Map<String, String>> efforts = const [],
}) => {
  'id': id,
  'name': name ?? id,
  'protocol': protocol,
  'base_url': baseUrl ?? 'https://$id.example.com',
  'api_key_configured': apiKeyConfigured,
  'native_model': nativeModel ?? 'native-$id',
  'headers': const {'X-Region': 'cn'},
  'defaults': defaults,
  'overrides': overrides,
  'strip': strip,
  'effort_enabled': effortEnabled,
  'effort_in': effortIn,
  'effort_format': effortFormat,
  'efforts': efforts,
  'enabled': enabled,
  'created_at': '2026-11-28T08:00:00Z',
  'updated_at': '2026-11-28T09:00:00Z',
};

Map<String, dynamic> policyUpstreamBindingJson({
  required String upstreamId,
  bool enabled = true,
  int position = 0,
  int weight = 1,
  Map<String, dynamic>? upstream,
}) => {
  'upstream_id': upstreamId,
  'enabled': enabled,
  'position': position,
  'weight': weight,
  'upstream': upstream ?? upstreamJson(id: upstreamId),
};
