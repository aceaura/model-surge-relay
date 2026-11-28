import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:msr_admin/models.dart';

void main() {
  test('Member.fromJson 忽略误传的 api_key 明文', () {
    final member = Member.fromJson({
      'id': 'm1',
      'group_id': 'g1',
      'name': 'pool',
      'protocol': 'anthropic',
      'base_url': 'https://example.com',
      'api_key_configured': true,
      'api_key': 'sk-should-be-ignored',
      'native_model': 'claude',
      'headers': {},
      'enabled': true,
      'position': 0,
    });
    expect(member.toString(), isNot(contains('sk-should-be-ignored')));
  });

  test('api_client.dart 不含任何日志调用', () {
    final source = File('lib/api_client.dart').readAsStringSync();
    for (final banned in ['print(', 'debugPrint(', 'stdout.', 'log(']) {
      expect(
        source,
        isNot(contains(banned)),
        reason: '管理密钥位于请求头，client 不得输出：$banned',
      );
    }
  });
}
