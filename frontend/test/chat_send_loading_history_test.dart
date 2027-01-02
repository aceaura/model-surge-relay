import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/pages/chat_page.dart';

import 'test_support.dart';

http.Response _ok(Object body) => http.Response.bytes(
      utf8.encode(jsonEncode(body)),
      200,
      headers: const {'content-type': 'application/json; charset=utf-8'},
    );

Map<String, dynamic> _msg(String sid, int id, String role, String content) => {
      'id': id,
      'session_id': sid,
      'role': role,
      'content': content,
      'created_at': '2026-11-28T09:00:00Z',
      'attachments': <dynamic>[],
    };

Map<String, dynamic> _session(String id, String title) => {
      'id': id,
      'title': title,
      'downstream_id': 'd1',
      'protocol': 'chat_completions',
      'created_at': '2026-11-28T08:00:00Z',
      'updated_at': '2026-11-28T09:00:00Z',
    };

void main() {
  testWidgets('切会话后历史加载完成前禁止发送且完成后发送不丢历史', (tester) async {
    final gateB = Completer<void>();
    var postCount = 0;
    final client = fakeClient((request) async {
      final p = request.url.path;
      if (request.method == 'GET' && p == '/admin/chat/sessions') {
        return _ok({'sessions': [_session('s1', '会话一'), _session('s2', '会话二')]});
      }
      if (request.method == 'GET' && p == '/admin/downstreams') {
        return _ok({'downstreams': [downstreamJson(id: 'd1', name: 'public-model')]});
      }
      if (request.method == 'GET' && p == '/admin/policies') {
        return _ok({'policies': [policyJson(id: 'p1')..remove('upstreams')]});
      }
      if (request.method == 'GET' && p.startsWith('/admin/policies/')) {
        return _ok(policyJson(id: 'p1', upstreams: const []));
      }
      if (request.method == 'GET' && p == '/admin/chat/sessions/s1/messages') {
        return _ok({'messages': [_msg('s1', 1, 'user', 'A的问题'), _msg('s1', 2, 'assistant', 'A的回答')]});
      }
      if (request.method == 'GET' && p == '/admin/chat/sessions/s2/messages') {
        await gateB.future;
        return _ok({'messages': [_msg('s2', 11, 'user', 'B的历史问题'), _msg('s2', 12, 'assistant', 'B的历史回答')]});
      }
      if (request.method == 'POST' && p.endsWith('/messages')) {
        postCount++;
        final sid = p.split('/')[4];
        return _ok({'messages': [_msg(sid, 98, 'user', '新消息'), _msg(sid, 99, 'assistant', '新回答')]});
      }
      return _ok(const {});
    });

    await pumpPage(tester, ChatPage(client: client, onOpenLog: (_) {}));
    for (var i = 0; i < 20; i++) {
      await tester.pump(const Duration(milliseconds: 50));
    }
    expect(find.text('A的问题', findRichText: true), findsOneWidget);

    await tester.tap(find.text('会话二').first);
    for (var i = 0; i < 5; i++) {
      await tester.pump(const Duration(milliseconds: 50));
    }
    await tester.enterText(find.byKey(const Key('chat-input')), '新消息');
    await tester.pump();

    final btn = tester.widget<FilledButton>(find.byKey(const Key('chat-send')));
    expect(btn.onPressed, isNull, reason: '切到 B 后历史未加载完成时发送按钮必须禁用');

    gateB.complete();
    for (var i = 0; i < 20; i++) {
      await tester.pump(const Duration(milliseconds: 50));
    }

    final btnAfter = tester.widget<FilledButton>(find.byKey(const Key('chat-send')));
    expect(btnAfter.onPressed, isNotNull);
    await tester.tap(find.byKey(const Key('chat-send')));
    for (var i = 0; i < 20; i++) {
      await tester.pump(const Duration(milliseconds: 50));
    }
    expect(postCount, 1);
    expect(find.text('B的历史问题', findRichText: true), findsOneWidget);
    expect(find.text('B的历史回答', findRichText: true), findsOneWidget);
    expect(tester.takeException(), isNull);
  });
}
