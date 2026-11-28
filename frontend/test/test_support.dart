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

Map<String, dynamic> groupJson({
  String id = 'g1',
  String name = 'public-model',
  String note = 'primary pool',
  bool enabled = true,
}) => {
  'id': id,
  'name': name,
  'note': note,
  'enabled': enabled,
  'created_at': '2026-11-28T08:00:00Z',
  'updated_at': '2026-11-28T09:00:00Z',
};

Map<String, dynamic> memberJson({
  required String id,
  String groupId = 'g1',
  String? name,
  String protocol = 'openai_chat',
  String? baseUrl,
  String? nativeModel,
  bool apiKeyConfigured = true,
  bool enabled = true,
  int position = 0,
  Map<String, dynamic> defaults = const {},
  Map<String, dynamic> overrides = const {},
  List<String> strip = const [],
}) => {
  'id': id,
  'group_id': groupId,
  'name': name ?? id,
  'protocol': protocol,
  'base_url': baseUrl ?? 'https://$id.example.com',
  'api_key_configured': apiKeyConfigured,
  'native_model': nativeModel ?? 'native-$id',
  'headers': const {'X-Region': 'cn'},
  'defaults': defaults,
  'overrides': overrides,
  'strip': strip,
  'enabled': enabled,
  'position': position,
  'created_at': '2026-11-28T08:00:00Z',
  'updated_at': '2026-11-28T09:00:00Z',
};
