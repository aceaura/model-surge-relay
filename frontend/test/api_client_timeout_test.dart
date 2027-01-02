import 'dart:async';
import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/api_client.dart';

class _HangingBodyClient extends http.BaseClient {
  final controller = StreamController<List<int>>();

  @override
  Future<http.StreamedResponse> send(http.BaseRequest request) async {
    return http.StreamedResponse(controller.stream, 200, headers: {'content-type': 'application/json'});
  }
}

class _SlowHeaderClient extends http.BaseClient {
  @override
  Future<http.StreamedResponse> send(http.BaseRequest request) async {
    await Future<void>.delayed(const Duration(seconds: 16));
    final bytes = utf8.encode('{"messages": []}');
    return http.StreamedResponse(Stream<List<int>>.value(bytes), 200, contentLength: bytes.length);
  }
}

void main() {
  test('响应头已到但 body 流永不结束时整体请求仍受超时约束并给出超时提示', () async {
    final slow = _HangingBodyClient();
    addTearDown(slow.controller.close);
    final client = ApiClient(baseUrl: 'http://relay.test', adminKey: 'k', httpClient: slow);
    await expectLater(
      client
          .sendChatMessage('s1', 'hi', downstreamId: 'd1', protocol: 'chat_completions', timeout: const Duration(milliseconds: 150))
          .timeout(const Duration(seconds: 2)),
      throwsA(isA<UnreachableException>().having((e) => e.message, 'message', contains('服务端可能仍在处理'))),
    );
  }, timeout: const Timeout(Duration(seconds: 10)));

  test('对话请求默认超时覆盖后端生成窗口不在 15s 误报不可达', () async {
    final client = ApiClient(baseUrl: 'http://relay.test', adminKey: 'k', httpClient: _SlowHeaderClient());
    final messages = await client.sendChatMessage('s1', 'hi', downstreamId: 'd1', protocol: 'chat_completions');
    expect(messages, isEmpty);
  }, timeout: const Timeout(Duration(seconds: 25)));
}
