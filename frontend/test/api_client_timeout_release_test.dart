import 'dart:async';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:msr_admin/api_client.dart';

/// 一个只收不答的裸 socket 服务端，用来观测客户端是否真的断链。
///
/// 不能用 HttpServer.connectionsInfo()：服务端在响应未关闭前会 pause 解析订阅，
/// 客户端断链不会反映到计数上，测出来的是服务端假象而不是客户端泄漏。
class _SilentEndpoint {
  _SilentEndpoint(this.server);

  final ServerSocket server;
  final List<Socket> _sockets = [];
  bool clientClosed = false;

  static Future<_SilentEndpoint> start({String? partialResponse}) async {
    final server = await ServerSocket.bind(InternetAddress.loopbackIPv4, 0);
    final endpoint = _SilentEndpoint(server);
    server.listen((socket) {
      endpoint._sockets.add(socket);
      socket.listen(
        (_) {},
        onDone: () => endpoint.clientClosed = true,
        onError: (Object _) => endpoint.clientClosed = true,
        cancelOnError: true,
      );
      unawaited(socket.done.then<void>(
        (_) => endpoint.clientClosed = true,
        onError: (Object _) => endpoint.clientClosed = true,
      ));
      if (partialResponse != null) {
        socket.write(partialResponse);
        unawaited(socket.flush());
      }
    });
    return endpoint;
  }

  int get port => server.port;

  Future<bool> waitForClientClose() async {
    for (var i = 0; i < 40; i++) {
      if (clientClosed) return true;
      await Future<void>.delayed(const Duration(milliseconds: 50));
    }
    return clientClosed;
  }

  Future<void> dispose() async {
    for (final socket in _sockets) {
      socket.destroy();
    }
    await server.close();
  }
}

void main() {
  test('请求超时后客户端断链不留下挂起的 socket', () async {
    final endpoint = await _SilentEndpoint.start();
    addTearDown(endpoint.dispose);
    final client = ApiClient(
      baseUrl: 'http://127.0.0.1:${endpoint.port}',
      adminKey: 'k',
    );

    await expectLater(
      client.sendChatMessage(
        's1',
        'hi',
        downstreamId: 'd1',
        protocol: 'chat_completions',
        timeout: const Duration(milliseconds: 200),
      ),
      throwsA(isA<UnreachableException>()),
    );

    expect(
      await endpoint.waitForClientClose(),
      isTrue,
      reason: '超时后必须中止在途请求并释放连接，否则轮询会不断堆积挂起 socket',
    );
  }, timeout: const Timeout(Duration(seconds: 20)));

  test('响应头已到但 body 停住时超时同样断链', () async {
    final endpoint = await _SilentEndpoint.start(
      partialResponse: 'HTTP/1.1 200 OK\r\n'
          'Content-Type: application/json\r\n'
          'Transfer-Encoding: chunked\r\n'
          '\r\n'
          '5\r\n{"a":\r\n',
    );
    addTearDown(endpoint.dispose);
    final client = ApiClient(
      baseUrl: 'http://127.0.0.1:${endpoint.port}',
      adminKey: 'k',
    );

    await expectLater(
      client.sendChatMessage(
        's1',
        'hi',
        downstreamId: 'd1',
        protocol: 'chat_completions',
        timeout: const Duration(milliseconds: 300),
      ),
      throwsA(isA<UnreachableException>()),
    );

    expect(
      await endpoint.waitForClientClose(),
      isTrue,
      reason: 'body 流在途超时必须取消订阅并断链，不能把连接留到服务端最终作答',
    );
  }, timeout: const Timeout(Duration(seconds: 20)));
}