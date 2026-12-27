import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/api_client.dart';
import 'package:msr_admin/attachments/image_source.dart';
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/chat_page.dart';
import 'package:msr_admin/ui/styled_dropdown.dart';

import 'test_support.dart';

final Uint8List _redPngBytes = base64Decode(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4z8DwHwAFAAH/iZk9HQAAAABJRU5ErkJggg==',
);
final Uint8List _bluePngBytes = base64Decode(
  'iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAYAAABytg0kAAAAEUlEQVR4nGNgYPj/HxWjCQAA/yIP8U55HOwAAAAASUVORK5CYII=',
);

PendingImage _pngImage(Uint8List bytes) =>
    PendingImage(mime: 'image/png', bytes: bytes);

Map<String, dynamic> _upstreamWithCaps({
  required String id,
  String? name,
  String protocol = 'chat_completions',
  String vision = 'supported',
  bool effortEnabled = true,
  String effortFormat = '',
  String effortOff = '',
  List<Map<String, String>> efforts = const [
    {'name': 'low', 'value': 'low'},
    {'name': 'high', 'value': 'high'},
  ],
  bool levelsKnown = true,
  List<String>? levels,
  String supportsOff = 'supported',
}) {
  final json = upstreamJson(
    id: id,
    name: name,
    protocol: protocol,
    effortEnabled: effortEnabled,
    effortFormat: effortFormat,
    efforts: efforts,
  );
  json['effort_off'] = effortOff;
  json['capabilities'] = {
    'vision': vision,
    'reasoning': {
      'support': 'supported',
      'levels_known': levelsKnown,
      'levels': levelsKnown ? (levels ?? const ['low', 'high']) : null,
      'supports_off': supportsOff,
      'supports_budget': 'unknown',
    },
  };
  return json;
}

class _FakeImageSource implements ImageSource {
  List<PendingImage> filesToReturn = [];
  PendingImage? clipboardImage;
  int pickCalls = 0;
  int clipboardCalls = 0;

  @override
  Future<List<PendingImage>> pickFiles() async {
    pickCalls++;
    return List<PendingImage>.from(filesToReturn);
  }

  @override
  Future<PendingImage?> readClipboard() async {
    clipboardCalls++;
    return clipboardImage;
  }
}

Map<String, dynamic> _session({
  String id = 's1',
  String title = '新对话',
  String downstreamId = 'd1',
  String protocol = 'chat_completions',
}) => {
  'id': id,
  'title': title,
  'downstream_id': downstreamId,
  'protocol': protocol,
  'created_at': '2026-11-28T08:00:00Z',
  'updated_at': '2026-11-28T09:00:00Z',
};

Map<String, dynamic> _message({
  required int id,
  String sessionId = 's1',
  required String role,
  required String content,
  String? requestId,
  Map<String, dynamic>? meta,
  List<Map<String, dynamic>>? attachments,
}) => {
  'id': id,
  'session_id': sessionId,
  'role': role,
  'content': content,
  'request_id': ?requestId,
  'meta': ?meta,
  'attachments': ?attachments,
  'created_at': '2026-11-28T09:00:00Z',
};

class _Server {
  _Server({
    bool empty = false,
    this.noSupportedProtocols = false,
    this.policy1Upstreams,
  }) : sessions = empty ? [] : [_session()],
       messages = empty
           ? []
           : [
               _message(id: 1, role: 'user', content: '你好'),
               _message(
                 id: 2,
                 role: 'assistant',
                 content: '可以使用下面的代码：\n```dart\nprint(42)\n```',
                 requestId: 'req-42',
                 meta: {
                   'upstream_name': 'Alpha',
                   'duration_ms': 842,
                   'input_tokens': 12,
                   'output_tokens': 34,
                   'cache_read_tokens': 5,
                 },
               ),
             ];

  List<Map<String, dynamic>> sessions;
  List<Map<String, dynamic>> messages;
  final bool noSupportedProtocols;
  final List<Map<String, dynamic>>? policy1Upstreams;
  final requests = <http.Request>[];
  Completer<void>? sendGate;
  bool failSendAsMessage = false;
  bool failSendHttp = false;
  int _nextSession = 2;
  int _nextMessage = 3;

  ApiClient client() => fakeClient(handle);

  Future<http.Response> handle(http.Request request) async {
    requests.add(request);
    if (request.method == 'GET' && request.url.path == '/admin/chat/sessions') {
      return _ok({'sessions': sessions});
    }
    if (request.method == 'GET' && request.url.path == '/admin/downstreams') {
      return _ok({
        'downstreams': [
          downstreamJson(id: 'd1', name: 'public-model'),
          downstreamJson(
            id: 'd2',
            name: 'responses-model',
            policyId: 'p2',
            policyName: 'Responses pool',
          ),
          downstreamJson(id: 'd3', name: 'disabled-model', enabled: false),
        ],
      });
    }
    final fullPolicies = [
      policyJson(
        id: 'p1',
        upstreams:
            policy1Upstreams ??
            [
              policyUpstreamBindingJson(
                upstreamId: 'u1',
                enabled: !noSupportedProtocols,
                upstream: _upstreamWithCaps(
                  id: 'u1',
                  name: 'Alpha',
                  protocol: 'chat_completions',
                  effortFormat: 'openai_chat',
                ),
              ),
              policyUpstreamBindingJson(
                upstreamId: 'u2',
                enabled: !noSupportedProtocols,
                upstream: _upstreamWithCaps(
                  id: 'u2',
                  name: 'Claude',
                  protocol: 'anthropic',
                  effortFormat: 'anthropic_effort',
                ),
              ),
            ],
      ),
      policyJson(
        id: 'p2',
        name: 'Responses pool',
        upstreams: [
          policyUpstreamBindingJson(
            upstreamId: 'u3',
            upstream: upstreamJson(id: 'u3', protocol: 'responses'),
          ),
        ],
      ),
    ];
    if (request.method == 'GET' && request.url.path == '/admin/policies') {
      return _ok({
        'policies': [
          for (final policy in fullPolicies) {...policy}..remove('upstreams'),
        ],
      });
    }
    if (request.method == 'GET' &&
        request.url.pathSegments.length == 3 &&
        request.url.pathSegments[0] == 'admin' &&
        request.url.pathSegments[1] == 'policies') {
      final id = request.url.pathSegments[2];
      for (final policy in fullPolicies) {
        if (policy['id'] == id) return _ok(policy);
      }
      return http.Response('{}', 404);
    }
    if (request.method == 'POST' &&
        request.url.path == '/admin/chat/sessions') {
      final session = _session(
        id: 's${_nextSession++}',
        downstreamId: '',
        protocol: '',
      );
      sessions = [session, ...sessions];
      return _ok({'session': session}, status: 201);
    }
    if (request.url.pathSegments.length == 4 &&
        request.url.pathSegments[0] == 'admin' &&
        request.url.pathSegments[1] == 'chat' &&
        request.url.pathSegments[2] == 'sessions') {
      final id = request.url.pathSegments[3];
      if (request.method == 'PATCH') {
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        sessions = [
          for (final session in sessions)
            if (session['id'] == id)
              {...session, 'title': body['title']}
            else
              session,
        ];
        return _ok(const {});
      }
      if (request.method == 'DELETE') {
        sessions = sessions.where((session) => session['id'] != id).toList();
        return http.Response('', 204);
      }
    }
    if (request.url.pathSegments.length == 5 &&
        request.url.pathSegments[0] == 'admin' &&
        request.url.pathSegments[1] == 'chat' &&
        request.url.pathSegments[2] == 'sessions' &&
        request.url.pathSegments[4] == 'messages') {
      final sessionId = request.url.pathSegments[3];
      if (request.method == 'GET') {
        return _ok({
          'messages': messages
              .where((message) => message['session_id'] == sessionId)
              .toList(),
        });
      }
      if (request.method == 'DELETE') {
        messages = messages
            .where((message) => message['session_id'] != sessionId)
            .toList();
        return http.Response('', 204);
      }
      if (request.method == 'POST') {
        if (sendGate != null) await sendGate!.future;
        if (failSendHttp) {
          return http.Response(
            jsonEncode({
              'error': {
                'code': 'upstream_error',
                'message': 'network rejected',
              },
            }),
            503,
          );
        }
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        final content = body['content'] as String;
        final rawAttachments = body['attachments'];
        final attachments = <Map<String, dynamic>>[
          if (rawAttachments is List)
            for (final item in rawAttachments)
              if (item is Map) Map<String, dynamic>.from(item),
        ];
        final user = _message(
          id: _nextMessage++,
          sessionId: sessionId,
          role: 'user',
          content: content,
          attachments: attachments.isEmpty ? null : attachments,
        );
        final replyContent = attachments.isEmpty || content.trim().isNotEmpty
            ? '收到：$content'
            : '收到图片';
        final result = failSendAsMessage
            ? _message(
                id: _nextMessage++,
                sessionId: sessionId,
                role: 'error',
                content: '对话请求失败: upstream unavailable',
                requestId: 'req-failed',
                meta: {'duration_ms': 19},
              )
            : _message(
                id: _nextMessage++,
                sessionId: sessionId,
                role: 'assistant',
                content: replyContent,
                requestId: 'req-new',
                meta: {
                  'upstream_name': 'Alpha',
                  'duration_ms': 21,
                  'input_tokens': 3,
                  'output_tokens': 4,
                },
              );
        messages = [...messages, user, result];
        return _ok({
          'messages': [user, result],
        });
      }
    }
    return http.Response('{"error":{"message":"not found"}}', 404);
  }

  http.Response _ok(Object body, {int status = 200}) => http.Response.bytes(
    utf8.encode(jsonEncode(body)),
    status,
    headers: const {'content-type': 'application/json; charset=utf-8'},
  );

  List<http.Request> get sends => requests
      .where(
        (request) =>
            request.method == 'POST' && request.url.path.endsWith('/messages'),
      )
      .toList();
}

Future<void> _pump(
  WidgetTester tester,
  _Server server, {
  ValueChanged<LogFilter>? onOpenLog,
  ImageSource? imageSource,
}) => pumpPage(
  tester,
  ChatPage(
    client: server.client(),
    onOpenLog: onOpenLog,
    imageSource: imageSource,
  ),
);

/// 固定帧推进，覆盖异步接口、图片帧与路由动画，不依赖持续动画收敛。
Future<void> _advance(WidgetTester tester) async {
  for (var i = 0; i < 10; i++) {
    await tester.pump(const Duration(milliseconds: 50));
  }
}

/// 耗尽 TopToast 的 2.4s 计时器与 220ms 退场动画，避免测试结束残留 Timer。
Future<void> _drainToasts(WidgetTester tester) async {
  await tester.pump(const Duration(milliseconds: 2500));
  await tester.pump(const Duration(milliseconds: 300));
  await tester.pump();
}

Future<void> _pickEffort(WidgetTester tester, String label) async {
  await tester.tap(find.byKey(const Key('chat-effort-picker')));
  await _advance(tester);
  await tester.tap(find.text(label).last);
  await _advance(tester);
}

Future<void> _pressCtrlV(WidgetTester tester) async {
  await tester.sendKeyDownEvent(LogicalKeyboardKey.controlLeft);
  await tester.sendKeyDownEvent(LogicalKeyboardKey.keyV);
  await tester.sendKeyUpEvent(LogicalKeyboardKey.keyV);
  await tester.sendKeyUpEvent(LogicalKeyboardKey.controlLeft);
  await _advance(tester);
}

StyledDropdown _effortDropdown(WidgetTester tester) =>
    tester.widget<StyledDropdown>(find.byKey(const Key('chat-effort-picker')));

bool _sendEnabled(WidgetTester tester) =>
    tester.widget<FilledButton>(find.byKey(const Key('chat-send'))).onPressed !=
    null;

void main() {
  testWidgets('无会话显示精确空状态，会话栏宽 250px', (tester) async {
    final server = _Server(empty: true);
    await _pump(tester, server);

    expect(find.text('暂无对话，开一个新会话试试'), findsOneWidget);
    expect(find.byKey(const Key('chat-empty-new-session')), findsOneWidget);
    expect(
      tester.getSize(find.byKey(const Key('chat-session-sidebar'))).width,
      250,
    );
    expect(find.byKey(const Key('chat-input')), findsOneWidget);
    expect(
      tester.widget<TextField>(find.byKey(const Key('chat-input'))).enabled,
      isFalse,
    );
  });

  testWidgets('无可用协议隐藏空白选项框，下游打开时保留主题聚焦边框', (tester) async {
    final server = _Server(empty: true, noSupportedProtocols: true);
    await _pump(tester, server);
    await tester.tap(find.byKey(const Key('chat-empty-new-session')));
    await tester.pumpAndSettle();

    final downstream = find.byKey(const Key('chat-downstream-picker'));
    expect(downstream, findsOneWidget);
    expect(find.byKey(const Key('chat-protocol-picker')), findsNothing);
    expect(find.byKey(const Key('chat-effort-picker')), findsNothing);
    final decoration = tester.widget<StyledDropdown>(downstream).decoration;
    expect(decoration?.enabledBorder, isNull);
    expect(decoration?.focusedBorder, isNull);
    expect(decoration?.disabledBorder, isNull);

    await tester.tap(downstream);
    await tester.pumpAndSettle();
    final decorator = tester.widget<InputDecorator>(
      find.descendant(of: downstream, matching: find.byType(InputDecorator)),
    );
    expect(decorator.isFocused, isTrue);
  });

  testWidgets('分组列表仅含摘要时从详情接口加载协议与档位下拉', (tester) async {
    final server = _Server(empty: true);
    await _pump(tester, server);
    await tester.tap(find.byKey(const Key('chat-empty-new-session')));
    await tester.pumpAndSettle();

    final paths = server.requests.map((r) => r.url.path).toList();
    expect(paths, contains('/admin/policies/p1'));
    expect(paths, contains('/admin/policies/p2'));
    expect(find.byKey(const Key('chat-protocol-picker')), findsOneWidget);
    final effort = tester.widget<StyledDropdown>(
      find.byKey(const Key('chat-effort-picker')),
    );
    expect(effort.value, '');
    expect(effort.labelOf!(''), '自动（不指定）');
  });

  testWidgets('新对话直接创建，底部协议与推理档随发送生效且可继续切换', (tester) async {
    final server = _Server(empty: true);
    await _pump(tester, server);
    await tester.tap(find.byKey(const Key('chat-empty-new-session')));
    await tester.pumpAndSettle();

    expect(find.text('新建会话'), findsNothing);
    expect(find.byKey(const Key('chat-session-s2')), findsOneWidget);
    expect(find.text('向当前模型提问，支持 Ctrl+V 粘贴截图'), findsOneWidget);
    final downstreamPicker = tester.widget<StyledDropdown>(
      find.byKey(const Key('chat-downstream-picker')),
    );
    expect(downstreamPicker.options, ['d1', 'd2']);
    expect(downstreamPicker.options, isNot(contains('d3')));
    expect(downstreamPicker.value, 'd1');
    expect(downstreamPicker.enabled, isTrue);
    expect(
      tester
          .widget<StyledDropdown>(find.byKey(const Key('chat-protocol-picker')))
          .options,
      ['chat_completions', 'anthropic'],
    );

    await tester.tap(find.byKey(const Key('chat-protocol-picker')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Anthropic Messages').last);
    await tester.pumpAndSettle();
    final effortPicker = find.byKey(const Key('chat-effort-picker'));
    expect(tester.widget<StyledDropdown>(effortPicker).options, [
      '',
      'high',
      'low',
    ]);
    expect(tester.widget<StyledDropdown>(effortPicker).value, '');
    expect(find.text('自动（不指定）'), findsOneWidget);
    await tester.tap(effortPicker);
    await tester.pumpAndSettle();
    await tester.tap(find.text('high').last);
    await tester.pumpAndSettle();
    await tester.enterText(find.byKey(const Key('chat-input')), 'hello route');
    await tester.pump();
    await tester.tap(find.byKey(const Key('chat-send')));
    await tester.pumpAndSettle();

    final create = server.requests.lastWhere(
      (request) =>
          request.method == 'POST' &&
          request.url.path == '/admin/chat/sessions',
    );
    expect(create.body, isEmpty);
    expect(jsonDecode(server.sends.single.body), {
      'content': 'hello route',
      'downstream_id': 'd1',
      'protocol': 'anthropic',
      'effort': 'high',
    });
    expect(find.text('public-model'), findsOneWidget);
    expect(find.text('Anthropic Messages'), findsOneWidget);
    expect(
      tester
          .widget<StyledDropdown>(find.byKey(const Key('chat-protocol-picker')))
          .enabled,
      isTrue,
    );
  });

  testWidgets('会话重命名、清除消息与删除均调用管理接口', (tester) async {
    final server = _Server();
    await _pump(tester, server);
    expect(find.text('print(42)'), findsOneWidget);

    await tester.tap(find.byKey(const Key('chat-session-menu-s1')));
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const Key('chat-rename-field')),
      '路由验证会话',
    );
    await tester.tap(find.byKey(const Key('chat-rename-save')));
    await tester.pumpAndSettle();
    expect(find.text('路由验证会话'), findsWidgets);
    final rename = server.requests.lastWhere(
      (request) => request.method == 'PATCH',
    );
    expect(rename.url.path, '/admin/chat/sessions/s1');
    expect(jsonDecode(rename.body), {'title': '路由验证会话'});

    await tester.tap(find.byKey(const Key('chat-clear-messages')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('确认清除'));
    await tester.pumpAndSettle();
    expect(server.messages, isEmpty);
    expect(find.text('向当前模型提问，支持 Ctrl+V 粘贴截图'), findsOneWidget);

    await tester.tap(find.byKey(const Key('chat-session-delete-s1')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('确认删除'));
    await tester.pumpAndSettle();
    expect(server.sessions, isEmpty);
    expect(find.text('暂无对话，开一个新会话试试'), findsOneWidget);
  });

  testWidgets('Enter 发送，Shift+Enter 只换行', (tester) async {
    final server = _Server();
    await _pump(tester, server);
    final input = find.byKey(const Key('chat-input'));

    await tester.enterText(input, 'first');
    await tester.sendKeyEvent(LogicalKeyboardKey.enter);
    await tester.pumpAndSettle();
    expect(server.sends, hasLength(1));
    expect(jsonDecode(server.sends.single.body), {
      'content': 'first',
      'downstream_id': 'd1',
      'protocol': 'chat_completions',
    });
    expect(find.text('收到：first'), findsOneWidget);

    await tester.enterText(input, 'line1');
    await tester.sendKeyDownEvent(LogicalKeyboardKey.shiftLeft);
    await tester.sendKeyEvent(LogicalKeyboardKey.enter);
    await tester.sendKeyUpEvent(LogicalKeyboardKey.shiftLeft);
    await tester.pump();
    expect(server.sends, hasLength(1));
    expect(tester.widget<TextField>(input).controller!.text, 'line1\n');

    await tester.sendKeyEvent(LogicalKeyboardKey.enter);
    await tester.pumpAndSettle();
    expect(server.sends, hasLength(2));
    expect(jsonDecode(server.sends.last.body), {
      'content': 'line1\n',
      'downstream_id': 'd1',
      'protocol': 'chat_completions',
    });
  });

  testWidgets('请求中显示思考中气泡并禁用发送，完成后显示助手回复', (tester) async {
    final server = _Server()..sendGate = Completer<void>();
    await _pump(tester, server);
    await tester.enterText(find.byKey(const Key('chat-input')), 'wait for it');
    await tester.pump();
    expect(
      tester.widget<FilledButton>(find.byKey(const Key('chat-send'))).onPressed,
      isNotNull,
    );
    await tester.pump();
    await tester.tap(find.byKey(const Key('chat-send')));
    await tester.pump();
    expect(server.sends, hasLength(1));

    expect(find.text('思考中…'), findsOneWidget);
    expect(find.byKey(const Key('chat-thinking')), findsOneWidget);
    expect(
      tester.widget<FilledButton>(find.byKey(const Key('chat-send'))).onPressed,
      isNull,
    );
    expect(
      find.descendant(
        of: find.byKey(const Key('chat-message-list')),
        matching: find.text('wait for it'),
      ),
      findsOneWidget,
    );

    server.sendGate!.complete();
    await tester.pumpAndSettle();
    expect(find.text('思考中…'), findsNothing);
    expect(find.text('收到：wait for it'), findsOneWidget);
    expect(
      tester.widget<TextField>(find.byKey(const Key('chat-input'))).enabled,
      isTrue,
    );
  });

  testWidgets('服务端错误消息保留用户消息并回填输入', (tester) async {
    final server = _Server()..failSendAsMessage = true;
    await _pump(tester, server);
    await tester.enterText(find.byKey(const Key('chat-input')), 'retry me');
    await tester.pump();
    await tester.tap(find.byKey(const Key('chat-send')));
    await tester.pumpAndSettle();

    expect(
      find.descendant(
        of: find.byKey(const Key('chat-message-list')),
        matching: find.text('retry me'),
      ),
      findsOneWidget,
    );
    expect(find.text('对话请求失败: upstream unavailable'), findsOneWidget);
    expect(
      tester
          .widget<TextField>(find.byKey(const Key('chat-input')))
          .controller!
          .text,
      'retry me',
    );
  });

  testWidgets('HTTP 失败保留乐观用户消息、显示错误并回填原始输入', (tester) async {
    final server = _Server()..failSendHttp = true;
    await _pump(tester, server);
    await tester.enterText(find.byKey(const Key('chat-input')), 'keep this');
    await tester.pump();
    await tester.tap(find.byKey(const Key('chat-send')));
    await tester.pumpAndSettle();

    expect(find.textContaining('network rejected'), findsOneWidget);
    expect(
      find.descendant(
        of: find.byKey(const Key('chat-message-list')),
        matching: find.text('keep this'),
      ),
      findsOneWidget,
    );
    expect(
      tester
          .widget<TextField>(find.byKey(const Key('chat-input')))
          .controller!
          .text,
      'keep this',
    );
  });

  testWidgets('代码块独立复制，助手元数据与查看日志回调完整', (tester) async {
    final server = _Server();
    final clipboard = <MethodCall>[];
    tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(
      SystemChannels.platform,
      (call) async {
        if (call.method == 'Clipboard.setData') clipboard.add(call);
        return null;
      },
    );
    addTearDown(
      () => tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(
        SystemChannels.platform,
        null,
      ),
    );
    LogFilter? opened;
    await _pump(tester, server, onOpenLog: (filter) => opened = filter);

    expect(find.byKey(const Key('chat-code-2-1')), findsOneWidget);
    expect(find.text('dart'), findsOneWidget);
    expect(find.textContaining('上游 Alpha'), findsOneWidget);
    expect(find.textContaining('耗时 842 ms'), findsOneWidget);
    expect(find.textContaining('tokens 输入 12 / 输出 34'), findsOneWidget);
    expect(find.textContaining('缓存读取 5'), findsOneWidget);

    await tester.tap(find.byKey(const Key('chat-copy-code')));
    await tester.pumpAndSettle();
    expect(clipboard, hasLength(1));
    expect(clipboard.single.arguments, {'text': 'print(42)'});
    expect(find.text('代码已复制'), findsOneWidget);

    await tester.tap(find.byKey(const Key('chat-view-log-2')));
    expect(opened?.requestId, 'req-42');
  });

  testWidgets('成功发送后默认标题使用首条消息前 24 个字符', (tester) async {
    final server = _Server();
    await _pump(tester, server);
    const content = '一二三四五六七八九十一二三四五六七八九十一二三四五六额外字符';
    await tester.enterText(find.byKey(const Key('chat-input')), content);
    await tester.pump();
    await tester.tap(find.byKey(const Key('chat-send')));
    await tester.pumpAndSettle();

    expect(find.text('一二三四五六七八九十一二三四五六七八九十一二三四'), findsWidgets);
    expect(
      find.descendant(
        of: find.byKey(const Key('chat-session-s1')),
        matching: find.text('新对话'),
      ),
      findsNothing,
    );
  });

  testWidgets('默认自动档不发送 effort，显式选择与切回自动按选择发送', (tester) async {
    final server = _Server();
    await _pump(tester, server);

    expect(_effortDropdown(tester).value, '');
    expect(_effortDropdown(tester).options, ['', 'high', 'low']);
    expect(find.text('自动（不指定）'), findsOneWidget);

    await tester.enterText(find.byKey(const Key('chat-input')), 'auto one');
    await tester.pump();
    await tester.tap(find.byKey(const Key('chat-send')));
    await _advance(tester);
    expect(server.sends, hasLength(1));
    expect(jsonDecode(server.sends[0].body), {
      'content': 'auto one',
      'downstream_id': 'd1',
      'protocol': 'chat_completions',
    });

    await _pickEffort(tester, 'low');
    expect(_effortDropdown(tester).value, 'low');
    await tester.enterText(find.byKey(const Key('chat-input')), 'low one');
    await tester.pump();
    await tester.tap(find.byKey(const Key('chat-send')));
    await _advance(tester);
    expect(server.sends, hasLength(2));
    expect(jsonDecode(server.sends[1].body), {
      'content': 'low one',
      'downstream_id': 'd1',
      'protocol': 'chat_completions',
      'effort': 'low',
    });

    await _pickEffort(tester, '自动（不指定）');
    expect(_effortDropdown(tester).value, '');
    await tester.enterText(find.byKey(const Key('chat-input')), 'auto two');
    await tester.pump();
    await tester.tap(find.byKey(const Key('chat-send')));
    await _advance(tester);
    expect(server.sends, hasLength(3));
    expect(jsonDecode(server.sends[2].body), {
      'content': 'auto two',
      'downstream_id': 'd1',
      'protocol': 'chat_completions',
    });
  });

  testWidgets('推理档按下游与协议记忆显式档或自动偏好', (tester) async {
    final server = _Server();
    await _pump(tester, server);

    expect(_effortDropdown(tester).value, '');
    await _pickEffort(tester, 'high');
    expect(_effortDropdown(tester).value, 'high');

    Future<void> switchProtocol(String label) async {
      await tester.tap(find.byKey(const Key('chat-protocol-picker')));
      await _advance(tester);
      await tester.tap(find.text(label).last);
      await _advance(tester);
    }

    await switchProtocol('Anthropic Messages');
    expect(_effortDropdown(tester).value, '');

    await _pickEffort(tester, 'low');
    expect(_effortDropdown(tester).value, 'low');

    await switchProtocol('OpenAI Chat Completions');
    expect(_effortDropdown(tester).value, 'high');
    await switchProtocol('Anthropic Messages');
    expect(_effortDropdown(tester).value, 'low');

    // 显式记忆回“自动”（值 ''）也要被存下并在切回时恢复。
    await _pickEffort(tester, '自动（不指定）');
    expect(_effortDropdown(tester).value, '');
    await switchProtocol('OpenAI Chat Completions');
    expect(_effortDropdown(tester).value, 'high');
    await switchProtocol('Anthropic Messages');
    expect(_effortDropdown(tester).value, '');

    await tester.tap(find.byKey(const Key('chat-downstream-picker')));
    await _advance(tester);
    await tester.tap(find.text('responses-model').last);
    await _advance(tester);
    expect(_effortDropdown(tester).options, ['']);
    expect(_effortDropdown(tester).value, '');

    await tester.tap(find.byKey(const Key('chat-downstream-picker')));
    await _advance(tester);
    await tester.tap(find.text('public-model').last);
    await _advance(tester);
    expect(_effortDropdown(tester).value, 'high');
  });

  testWidgets('显式档与图片组合冲突保留原档并禁用发送，移除图片后恢复', (tester) async {
    final server = _Server(
      policy1Upstreams: [
        policyUpstreamBindingJson(
          upstreamId: 'ua',
          upstream: _upstreamWithCaps(
            id: 'ua',
            name: 'TextOnly',
            vision: 'unsupported',
            efforts: const [
              {'name': 'low', 'value': 'low'},
            ],
            levelsKnown: false,
          ),
        ),
        policyUpstreamBindingJson(
          upstreamId: 'ub',
          upstream: _upstreamWithCaps(
            id: 'ub',
            name: 'VisionHigh',
            vision: 'supported',
            efforts: const [
              {'name': 'high', 'value': 'high'},
            ],
            levelsKnown: true,
            levels: const ['medium'],
          ),
        ),
      ],
    );
    final imageSource = _FakeImageSource()
      ..filesToReturn = [_pngImage(_redPngBytes)];
    await _pump(tester, server, imageSource: imageSource);

    expect(_effortDropdown(tester).options, ['', 'high', 'low', 'medium']);
    await _pickEffort(tester, 'low');
    expect(_effortDropdown(tester).value, 'low');
    expect(find.byKey(const Key('chat-effort-conflict')), findsNothing);

    await tester.enterText(find.byKey(const Key('chat-input')), '看看图');
    await tester.pump();
    expect(_sendEnabled(tester), isTrue);

    await tester.tap(find.byKey(const Key('chat-attach-image')));
    await _advance(tester);
    expect(find.byKey(const Key('chat-pending-image-0')), findsOneWidget);
    expect(_effortDropdown(tester).value, 'low');
    expect(_effortDropdown(tester).options, ['', 'high', 'medium']);
    expect(find.byKey(const Key('chat-effort-conflict')), findsOneWidget);
    expect(find.text('当前图片/历史与所选推理档不兼容，未发送；请调整档位'), findsOneWidget);
    expect(_sendEnabled(tester), isFalse);

    await tester.tap(find.byKey(const Key('chat-input')));
    await tester.sendKeyEvent(LogicalKeyboardKey.enter);
    await _advance(tester);
    expect(server.sends, isEmpty);

    await tester.tap(find.byKey(const Key('chat-remove-pending-0')));
    await _advance(tester);
    expect(find.byKey(const Key('chat-pending-image-0')), findsNothing);
    expect(find.byKey(const Key('chat-effort-conflict')), findsNothing);
    expect(_effortDropdown(tester).value, 'low');
    expect(_sendEnabled(tester), isTrue);

    await tester.tap(find.byKey(const Key('chat-attach-image')));
    await _advance(tester);
    expect(find.byKey(const Key('chat-effort-conflict')), findsOneWidget);
    await _pickEffort(tester, 'high');
    expect(_effortDropdown(tester).value, 'high');
    expect(find.byKey(const Key('chat-effort-conflict')), findsNothing);
    expect(_sendEnabled(tester), isTrue);

    await tester.tap(find.byKey(const Key('chat-send')));
    await _advance(tester);
    expect(server.sends, hasLength(1));
    expect(jsonDecode(server.sends.single.body), {
      'content': '看看图',
      'downstream_id': 'd1',
      'protocol': 'chat_completions',
      'effort': 'high',
      'attachments': [
        {'mime': 'image/png', 'data': base64Encode(_redPngBytes)},
      ],
    });
    expect(find.text('收到：看看图'), findsOneWidget);
  });

  testWidgets('none 档位需 supportsOff 且 effort_off 非 omit 才不冲突', (tester) async {
    final server = _Server(
      policy1Upstreams: [
        policyUpstreamBindingJson(
          upstreamId: 'u-off',
          upstream: _upstreamWithCaps(
            id: 'u-off',
            name: 'OffModel',
            vision: 'supported',
            efforts: const [
              {'name': 'none', 'value': 'none'},
              {'name': 'low', 'value': 'low'},
            ],
            levelsKnown: true,
            levels: const ['none', 'low'],
            supportsOff: 'supported',
            effortOff: 'omit',
          ),
        ),
      ],
    );
    await _pump(tester, server);

    await _pickEffort(tester, 'none');
    expect(_effortDropdown(tester).value, 'none');
    expect(find.byKey(const Key('chat-effort-conflict')), findsOneWidget);
    expect(_sendEnabled(tester), isFalse);

    await tester.enterText(find.byKey(const Key('chat-input')), 'off check');
    await tester.pump();
    expect(_sendEnabled(tester), isFalse);

    await _pickEffort(tester, 'low');
    expect(find.byKey(const Key('chat-effort-conflict')), findsNothing);
    expect(_sendEnabled(tester), isTrue);
  });

  testWidgets('回形针选图预检与上限提示、移除与原图预览', (tester) async {
    final badBytes = PendingImage(
      mime: 'image/png',
      bytes: Uint8List.fromList(const [1, 2, 3, 4, 5, 6, 7, 8]),
    );
    final imageSource = _FakeImageSource()
      ..filesToReturn = [
        _pngImage(_redPngBytes),
        badBytes,
        _pngImage(_bluePngBytes),
      ];
    await _pump(tester, _Server(), imageSource: imageSource);

    await tester.tap(find.byKey(const Key('chat-attach-image')));
    await _advance(tester);
    expect(imageSource.pickCalls, 1);
    expect(find.byKey(const Key('chat-pending-image-0')), findsOneWidget);
    expect(find.byKey(const Key('chat-pending-image-1')), findsOneWidget);
    expect(find.byKey(const Key('chat-pending-image-2')), findsNothing);
    expect(find.textContaining('MIME'), findsOneWidget);

    await tester.tap(find.byKey(const Key('chat-pending-image-0')));
    await _advance(tester);
    final preview = find.byKey(const Key('chat-image-preview'));
    expect(preview, findsOneWidget);
    expect(
      find.descendant(of: preview, matching: find.byType(InteractiveViewer)),
      findsOneWidget,
    );
    expect(
      find.descendant(of: preview, matching: find.byType(Image)),
      findsOneWidget,
    );

    await tester.tap(find.byKey(const Key('chat-image-preview-close')));
    await _advance(tester);
    expect(preview, findsNothing);

    imageSource.filesToReturn = [
      for (var i = 0; i < 4; i++) _pngImage(_bluePngBytes),
    ];
    await tester.tap(find.byKey(const Key('chat-attach-image')));
    await _advance(tester);
    expect(imageSource.pickCalls, 2);
    expect(find.byKey(const Key('chat-pending-image-3')), findsOneWidget);
    expect(find.byKey(const Key('chat-pending-image-4')), findsNothing);
    expect(find.textContaining('最多只能添加 4 张'), findsOneWidget);

    await tester.tap(find.byKey(const Key('chat-remove-pending-0')));
    await _advance(tester);
    expect(find.byKey(const Key('chat-pending-image-2')), findsOneWidget);
    expect(find.byKey(const Key('chat-pending-image-3')), findsNothing);

    await _drainToasts(tester);
  });

  testWidgets('Ctrl+V 优先粘贴剪贴板图片，无图时插入文本到光标处', (tester) async {
    final imageSource = _FakeImageSource()
      ..clipboardImage = _pngImage(_redPngBytes);
    var textReads = 0;
    tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(
      SystemChannels.platform,
      (call) async {
        if (call.method == 'Clipboard.getData') {
          textReads++;
          return {'text': '剪贴文本'};
        }
        return null;
      },
    );
    addTearDown(
      () => tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(
        SystemChannels.platform,
        null,
      ),
    );

    await _pump(tester, _Server(), imageSource: imageSource);
    final input = find.byKey(const Key('chat-input'));
    await tester.enterText(input, '前后');
    final controller = tester.widget<TextField>(input).controller!;
    controller.selection = const TextSelection.collapsed(offset: 1);
    await tester.pump();

    await _pressCtrlV(tester);
    expect(imageSource.clipboardCalls, 1);
    expect(textReads, 0);
    expect(find.byKey(const Key('chat-pending-image-0')), findsOneWidget);
    expect(controller.text, '前后');

    imageSource.clipboardImage = null;
    controller.selection = const TextSelection.collapsed(offset: 1);
    await tester.pump();
    await _pressCtrlV(tester);
    expect(imageSource.clipboardCalls, 2);
    expect(textReads, 1);
    expect(controller.text, '前剪贴文本后');
    expect(find.byKey(const Key('chat-pending-image-0')), findsOneWidget);
    expect(find.byKey(const Key('chat-pending-image-1')), findsNothing);
  });

  testWidgets('纯图消息可发送且不带 effort，默认标题为图片对话并渲染历史附件', (tester) async {
    final server = _Server();
    final imageSource = _FakeImageSource()
      ..filesToReturn = [_pngImage(_redPngBytes)];
    await _pump(tester, server, imageSource: imageSource);

    await tester.tap(find.byKey(const Key('chat-attach-image')));
    await _advance(tester);
    expect(_effortDropdown(tester).value, '');
    expect(_sendEnabled(tester), isTrue);

    await tester.tap(find.byKey(const Key('chat-send')));
    await _advance(tester);
    expect(server.sends, hasLength(1));
    final body = jsonDecode(server.sends.single.body) as Map<String, dynamic>;
    expect(body['content'], '');
    expect(body['downstream_id'], 'd1');
    expect(body['protocol'], 'chat_completions');
    expect(body.containsKey('effort'), isFalse);
    expect(body['attachments'], [
      {'mime': 'image/png', 'data': base64Encode(_redPngBytes)},
    ]);
    expect(find.text('收到图片'), findsOneWidget);
    expect(
      find.descendant(
        of: find.byKey(const Key('chat-session-s1')),
        matching: find.text('图片对话'),
      ),
      findsOneWidget,
    );
    expect(find.byKey(const Key('chat-pending-image-0')), findsNothing);
    expect(find.byKey(const Key('chat-message-image-3-0')), findsOneWidget);
  });

  testWidgets('服务端返回 error 消息时恢复本次文本与待发图片并保留历史附件', (tester) async {
    final server = _Server()..failSendAsMessage = true;
    final imageSource = _FakeImageSource()
      ..filesToReturn = [_pngImage(_redPngBytes)];
    await _pump(tester, server, imageSource: imageSource);

    await tester.enterText(find.byKey(const Key('chat-input')), '带图重试');
    await tester.tap(find.byKey(const Key('chat-attach-image')));
    await _advance(tester);
    await tester.tap(find.byKey(const Key('chat-send')));
    await _advance(tester);

    expect(server.sends, hasLength(1));
    expect(find.text('对话请求失败: upstream unavailable'), findsOneWidget);
    expect(
      tester
          .widget<TextField>(find.byKey(const Key('chat-input')))
          .controller!
          .text,
      '带图重试',
    );
    expect(find.byKey(const Key('chat-pending-image-0')), findsOneWidget);
    expect(find.byKey(const Key('chat-message-image-3-0')), findsOneWidget);
  });

  testWidgets('HTTP 失败保留带附件乐观用户消息并恢复文本与待发图片', (tester) async {
    final server = _Server()..failSendHttp = true;
    final imageSource = _FakeImageSource()
      ..filesToReturn = [_pngImage(_redPngBytes)];
    await _pump(tester, server, imageSource: imageSource);

    await tester.enterText(find.byKey(const Key('chat-input')), '网络失败也保留');
    await tester.tap(find.byKey(const Key('chat-attach-image')));
    await _advance(tester);
    await tester.tap(find.byKey(const Key('chat-send')));
    await _advance(tester);

    expect(server.sends, hasLength(1));
    expect(find.textContaining('network rejected'), findsOneWidget);
    expect(
      find.descendant(
        of: find.byKey(const Key('chat-message-list')),
        matching: find.text('网络失败也保留'),
      ),
      findsOneWidget,
    );
    expect(
      tester
          .widget<TextField>(find.byKey(const Key('chat-input')))
          .controller!
          .text,
      '网络失败也保留',
    );
    expect(find.byKey(const Key('chat-pending-image-0')), findsOneWidget);
    expect(
      find.descendant(
        of: find.byKey(const Key('chat-message-list')),
        matching: find.byType(Image),
      ),
      findsOneWidget,
    );

    server.failSendHttp = false;
    await tester.tap(find.byKey(const Key('chat-send')));
    await _advance(tester);
    expect(server.sends, hasLength(2));
    expect(jsonDecode(server.sends.last.body), {
      'content': '网络失败也保留',
      'downstream_id': 'd1',
      'protocol': 'chat_completions',
      'attachments': [
        {'mime': 'image/png', 'data': base64Encode(_redPngBytes)},
      ],
    });
    expect(find.text('收到：网络失败也保留'), findsOneWidget);
  });

  testWidgets('历史附件缩略图、原图预览、坏 base64 容错与历史图片过滤档位', (tester) async {
    final server = _Server(
      policy1Upstreams: [
        policyUpstreamBindingJson(
          upstreamId: 'u1',
          upstream: _upstreamWithCaps(
            id: 'u1',
            name: 'Alpha',
            vision: 'supported',
          ),
        ),
        policyUpstreamBindingJson(
          upstreamId: 'u4',
          upstream: _upstreamWithCaps(
            id: 'u4',
            name: 'VisionUnknown',
            vision: 'unknown',
            efforts: const [
              {'name': 'turbo', 'value': 'turbo'},
            ],
            levelsKnown: false,
          ),
        ),
      ],
    );
    server.messages = [
      _message(
        id: 1,
        role: 'user',
        content: '历史带图',
        attachments: [
          {'mime': 'image/png', 'data': base64Encode(_redPngBytes)},
          {'mime': 'image/png', 'data': 'not-valid-base64!!!'},
        ],
      ),
      _message(
        id: 2,
        role: 'assistant',
        content: '看到了',
        meta: {
          'upstream_name': 'Alpha',
          'duration_ms': 50,
          'effective_effort': 'high',
          'effort_adjusted': true,
        },
      ),
    ];
    await _pump(tester, server);

    expect(find.byKey(const Key('chat-message-image-1-0')), findsOneWidget);
    expect(find.byKey(const Key('chat-message-image-1-1')), findsOneWidget);
    expect(
      find.descendant(
        of: find.byKey(const Key('chat-message-image-1-1')),
        matching: find.byType(Icon),
      ),
      findsOneWidget,
    );
    expect(tester.takeException(), isNull);
    expect(find.textContaining('推理档 high（已调整）'), findsOneWidget);
    expect(_effortDropdown(tester).options, ['', 'high', 'low']);

    await tester.tap(find.byKey(const Key('chat-message-image-1-0')));
    await _advance(tester);
    expect(find.byKey(const Key('chat-image-preview')), findsOneWidget);
    expect(find.byKey(const Key('chat-image-preview-image')), findsOneWidget);

    await tester.tap(find.byKey(const Key('chat-image-preview-close')));
    await _advance(tester);
    expect(find.byKey(const Key('chat-image-preview')), findsNothing);
  });

  testWidgets('输入卡对齐 Upstream 排版：内框圆角、附件钮在发送钮左、窄窗折行不溢出', (tester) async {
    await _pump(tester, _Server());
    await _advance(tester);

    final cardFinder = find.byKey(const Key('chat-input-card'));
    final inputFinder = find.byKey(const Key('chat-input'));
    final attachFinder = find.byKey(const Key('chat-attach-image'));
    final sendFinder = find.byKey(const Key('chat-send'));
    final protocolFinder = find.byKey(const Key('chat-protocol-picker'));

    final cardRect = tester.getRect(cardFinder);
    final inputRect = tester.getRect(inputFinder);
    expect(
      cardRect.contains(inputRect.topLeft) &&
          cardRect.contains(inputRect.bottomRight),
      isTrue,
    );
    expect(inputRect.bottom <= tester.getTopLeft(attachFinder).dy, isTrue);

    final decorator = tester.widget<InputDecorator>(
      find.descendant(of: inputFinder, matching: find.byType(InputDecorator)),
    );
    expect(decorator.decoration.enabledBorder, isA<OutlineInputBorder>());

    expect(
      (tester.getTopLeft(protocolFinder).dy -
                  tester
                      .getTopLeft(
                        find.byKey(const Key('chat-downstream-picker')),
                      )
                      .dy)
              .abs() <
          1,
      isTrue,
      reason: '常规宽度下三个下拉胶囊同一行',
    );

    final attachLeft = tester.getTopLeft(attachFinder).dx;
    expect(
      attachLeft > tester.getTopRight(protocolFinder).dx,
      isTrue,
      reason: '附件钮位于下拉胶囊右侧',
    );
    expect(
      tester.getTopRight(attachFinder).dx <= tester.getTopLeft(sendFinder).dx,
      isTrue,
    );
    expect(
      (tester.getCenter(attachFinder).dy - tester.getCenter(sendFinder).dy)
          .abs(),
      lessThan(8),
    );

    for (final width in [1000.0, 880.0]) {
      tester.view.physicalSize = Size(width, 900);
      await _advance(tester);
      expect(tester.takeException(), isNull, reason: '窄窗宽度 $width 不应溢出');
      final narrowCard = tester.getRect(cardFinder);
      expect(tester.getRect(sendFinder).right <= narrowCard.right, isTrue);
      expect(tester.getRect(attachFinder).right <= narrowCard.right, isTrue);
    }
  });
}
