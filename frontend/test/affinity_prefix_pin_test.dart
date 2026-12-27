import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/dry_run_panel.dart';
import 'package:msr_admin/pages/policy_form.dart';
import 'package:msr_admin/ui/policy_reason_labels.dart';
import 'package:msr_admin/ui/styled_dropdown.dart';

import 'test_support.dart';

Map<String, dynamic> _bindingJson(String upstreamId) => {
  'upstream_id': upstreamId,
  'position': 0,
  'enabled': true,
  'weight': 1,
  'routing': const {},
  'upstream_name': upstreamId,
};

http.Response _jsonOk(Object body) => http.Response(
  jsonEncode(body),
  200,
  headers: const {'content-type': 'application/json; charset=utf-8'},
);

Future<void> _tap(WidgetTester tester, Finder finder) async {
  await tester.ensureVisible(finder);
  await tester.pumpAndSettle();
  await tester.tap(finder);
  await tester.pumpAndSettle();
}

Future<void> _enter(WidgetTester tester, Key key, String value) async {
  final finder = find.byKey(key);
  await tester.ensureVisible(finder);
  await tester.pumpAndSettle();
  await tester.enterText(finder, value);
  await tester.pumpAndSettle();
}

Future<void> _save(WidgetTester tester, {bool edit = true}) async {
  await _tap(tester, find.widgetWithText(FilledButton, edit ? '保存' : '创建'));
}

Future<void> _setPinMode(WidgetTester tester, String mode) async {
  final finder = find.byKey(const Key('policy-affinity-pin-mode'));
  await tester.ensureVisible(finder);
  await tester.pumpAndSettle();
  tester.widget<StyledDropdown>(finder).onChanged(mode);
  await tester.pumpAndSettle();
}

void main() {
  test('AffinityConfig 默认省略新键、非默认往返与 pin 三态', () {
    const defaults = AffinityConfig();
    expect(defaults.toJson(), const {
      'headers': <String>[],
      'body_paths': <String>[],
      'fallback': 'failover',
    });
    final fromEmpty = AffinityConfig.fromJson(const {});
    expect(fromEmpty.toJson(), defaults.toJson());
    expect(fromEmpty.minPrefixChars, 4000);
    expect(fromEmpty.maxPrefixChars, 32768);
    expect(fromEmpty.idleTtlSeconds, 3600);
    expect(fromEmpty.scopeByDownstream, isTrue);
    expect(fromEmpty.pinEnabled, isNull);

    const full = AffinityConfig(
      headers: ['x-conv'],
      bodyPaths: ['/metadata/conv'],
      fallback: 'round_robin',
      autoPrefixHash: true,
      minPrefixChars: 200,
      maxPrefixChars: 9000,
      scopeByDownstream: false,
      idleTtlSeconds: 600,
      pinEnabled: false,
    );
    final encoded = full.toJson();
    expect(encoded['auto_prefix_hash'], isTrue);
    expect(encoded['min_prefix_chars'], 200);
    expect(encoded['max_prefix_chars'], 9000);
    expect(encoded['scope_by_downstream'], isFalse);
    expect(encoded['idle_ttl_seconds'], 600);
    expect(encoded['pin_enabled'], isFalse);
    final roundTrip = AffinityConfig.fromJson(encoded);
    expect(roundTrip.toJson(), encoded);
    expect(roundTrip.pinEnabled, isFalse);

    expect(
      const AffinityConfig(pinEnabled: true).toJson()['pin_enabled'],
      isTrue,
    );
    expect(
      AffinityConfig.fromJson(const {'pin_enabled': true}).pinEnabled,
      isTrue,
    );
    expect(
      AffinityConfig.fromJson(const {'min_prefix_chars': 0}).minPrefixChars,
      4000,
    );

    expect(affinityKeySourceLabelZh('explicit'), '显式会话键');
    expect(affinityKeySourceLabelZh('default'), '默认会话字段');
    expect(affinityKeySourceLabelZh('prefix_hash'), 'Prompt 前缀哈希');
    expect(affinityKeySourceLabelZh('none'), '无会话键');
    expect(affinityKeySourceLabelZh(null), '无会话键');

    final sel = Selection.fromJson(const {
      'affinity_key_source': 'prefix_hash',
      'affinity_pin_enabled': true,
      'affinity_pin_hit': true,
      'affinity_key_hash': '0123456789ab',
    });
    expect(sel.affinityKeySource, 'prefix_hash');
    expect(sel.affinityPinEnabled, isTrue);
    expect(sel.affinityPinHit, isTrue);
    expect(sel.affinityKeyHash, '0123456789ab');
    final plainSel = Selection.fromJson(const {});
    expect(plainSel.affinityKeySource, isNull);
    expect(plainSel.affinityPinEnabled, isFalse);
  });

  testWidgets('session_affinity 默认保存省略新键；开启前缀与 pin 后写入完整 affinity', (
    tester,
  ) async {
    final writes = <Map<String, dynamic>>[];
    final dirtyStates = <bool>[];
    final editing = Policy.fromJson(
      policyJson(
        id: 'p1',
        name: '亲和策略',
        mode: 'session_affinity',
        config: const {
          'max_attempts': 3,
          'retry_on': ['transport', 'status_5xx'],
          'retry_backoff_ms': 0,
          'affinity': {
            'headers': <String>[],
            'body_paths': <String>[],
            'fallback': 'failover',
          },
        },
        upstreams: [_bindingJson('u1')],
      ),
    );
    final client = fakeClient((request) async {
      if (request.method == 'PUT') {
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        writes.add(body);
        return _jsonOk(
          policyJson(
            id: 'p1',
            name: body['name'] as String,
            mode: body['mode'] as String,
            config: body['config'] as Map<String, dynamic>,
            upstreams: [_bindingJson('u1')],
          ),
        );
      }
      return _jsonOk(const {});
    });
    await pumpPage(
      tester,
      PolicyForm(
        client: client,
        upstreams: [Upstream.fromJson(upstreamJson(id: 'u1', name: '上游A'))],
        editing: editing,
        onDone: (_) {},
        onDirtyChanged: dirtyStates.add,
      ),
    );

    expect(dirtyStates, isEmpty);
    await _save(tester);
    expect(writes, hasLength(1));
    expect(
      (writes.single['config'] as Map<String, dynamic>)['affinity'],
      const {
        'headers': <dynamic>[],
        'body_paths': <dynamic>[],
        'fallback': 'failover',
      },
    );

    await _tap(
      tester,
      find.byKey(const Key('policy-affinity-auto-prefix-hash')),
    );
    expect(dirtyStates, contains(true));
    await _enter(
      tester,
      const Key('policy-affinity-min-prefix-chars-field'),
      '128',
    );
    await _enter(
      tester,
      const Key('policy-affinity-max-prefix-chars-field'),
      '2048',
    );
    await _enter(tester, const Key('policy-affinity-idle-ttl-field'), '600');
    await _tap(
      tester,
      find.byKey(const Key('policy-affinity-scope-downstream')),
    );
    await _setPinMode(tester, 'disabled');

    await _save(tester);
    expect(writes, hasLength(2));
    final affinity =
        (writes.last['config'] as Map<String, dynamic>)['affinity']
            as Map<String, dynamic>;
    expect(affinity, {
      'headers': <dynamic>[],
      'body_paths': <dynamic>[],
      'fallback': 'failover',
      'auto_prefix_hash': true,
      'min_prefix_chars': 128,
      'max_prefix_chars': 2048,
      'scope_by_downstream': false,
      'idle_ttl_seconds': 600,
      'pin_enabled': false,
    });
  });

  testWidgets('pin_enabled 三态下拉映射正确', (tester) async {
    final writes = <Map<String, dynamic>>[];
    final editing = Policy.fromJson(
      policyJson(
        id: 'p1',
        name: 'pin 三态',
        mode: 'session_affinity',
        config: const {
          'max_attempts': 2,
          'retry_on': ['transport', 'status_5xx'],
          'retry_backoff_ms': 0,
        },
        upstreams: [_bindingJson('u1')],
      ),
    );
    final client = fakeClient((request) async {
      if (request.method == 'PUT') {
        writes.add(jsonDecode(request.body) as Map<String, dynamic>);
      }
      return _jsonOk(policyJson());
    });
    await pumpPage(
      tester,
      PolicyForm(
        client: client,
        upstreams: [Upstream.fromJson(upstreamJson(id: 'u1'))],
        editing: editing,
        onDone: (_) {},
      ),
    );

    await _setPinMode(tester, 'enabled');
    await _save(tester);
    await _setPinMode(tester, 'auto');
    await _save(tester);
    await _setPinMode(tester, 'disabled');
    await _save(tester);

    expect(writes, hasLength(3));
    Map<String, dynamic> affAt(int i) =>
        (writes[i]['config'] as Map<String, dynamic>)['affinity']
            as Map<String, dynamic>;
    expect(affAt(0)['pin_enabled'], isTrue);
    expect(affAt(1).containsKey('pin_enabled'), isFalse);
    expect(affAt(2)['pin_enabled'], isFalse);
  });

  testWidgets('前缀与 TTL 越界被预检拦截并展示横幅，修正后恢复保存', (tester) async {
    final writes = <Map<String, dynamic>>[];
    final editing = Policy.fromJson(
      policyJson(
        id: 'p1',
        name: '前缀越界测试',
        mode: 'session_affinity',
        config: const {
          'max_attempts': 2,
          'retry_on': ['transport', 'status_5xx'],
          'retry_backoff_ms': 0,
        },
        upstreams: [_bindingJson('u1')],
      ),
    );
    final client = fakeClient((request) async {
      if (request.method == 'PUT') {
        writes.add(jsonDecode(request.body) as Map<String, dynamic>);
      }
      return _jsonOk(policyJson());
    });
    await pumpPage(
      tester,
      PolicyForm(
        client: client,
        upstreams: [Upstream.fromJson(upstreamJson(id: 'u1', name: '上游A'))],
        editing: editing,
        onDone: (_) {},
      ),
    );

    await _enter(
      tester,
      const Key('policy-affinity-min-prefix-chars-field'),
      '10',
    );
    await _save(tester);
    expect(writes, isEmpty);
    expect(
      find.byKey(const Key('policy-affinity-extra-error')),
      findsOneWidget,
    );
    expect(find.textContaining('前缀最小字符数须为 64–262144'), findsOneWidget);

    await _enter(
      tester,
      const Key('policy-affinity-min-prefix-chars-field'),
      '5000',
    );
    await _enter(
      tester,
      const Key('policy-affinity-max-prefix-chars-field'),
      '4000',
    );
    await _save(tester);
    expect(writes, isEmpty);
    expect(find.text('前缀最小字符数不能大于最大字符数'), findsOneWidget);

    await _enter(
      tester,
      const Key('policy-affinity-min-prefix-chars-field'),
      '4000',
    );
    await _enter(
      tester,
      const Key('policy-affinity-max-prefix-chars-field'),
      '32768',
    );
    await _enter(tester, const Key('policy-affinity-idle-ttl-field'), '5');
    await _save(tester);
    expect(writes, isEmpty);
    expect(find.textContaining('Pin 空闲过期秒数须为 60–86400'), findsOneWidget);

    await _enter(tester, const Key('policy-affinity-idle-ttl-field'), '3600');
    await _save(tester);
    expect(writes, hasLength(1));
    expect(find.byKey(const Key('policy-affinity-extra-error')), findsNothing);
    final affinity =
        (writes.single['config'] as Map<String, dynamic>)['affinity']
            as Map<String, dynamic>;
    expect(affinity['min_prefix_chars'], isNull);
    expect(affinity['idle_ttl_seconds'], isNull);
  });

  testWidgets('应用会话模板重置新增亲和字段为模板默认值', (tester) async {
    final editing = Policy.fromJson(
      policyJson(
        id: 'p1',
        name: '模板同步',
        mode: 'session_affinity',
        config: const {
          'max_attempts': 2,
          'affinity': {
            'headers': <String>[],
            'body_paths': <String>[],
            'fallback': 'failover',
            'auto_prefix_hash': true,
            'min_prefix_chars': 222,
            'pin_enabled': false,
          },
        },
        upstreams: [_bindingJson('u1')],
      ),
    );
    await pumpPage(
      tester,
      PolicyForm(
        client: fakeClient((_) async => http.Response('{}', 200)),
        upstreams: [Upstream.fromJson(upstreamJson(id: 'u1'))],
        editing: editing,
        onDone: (_) {},
      ),
    );

    final minFinder = find.byKey(
      const Key('policy-affinity-min-prefix-chars-field'),
    );
    await tester.ensureVisible(minFinder);
    await tester.pumpAndSettle();
    expect(tester.widget<TextFormField>(minFinder).controller!.text, '222');

    await tester.ensureVisible(find.byKey(const Key('policy-template-field')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('policy-template-field')));
    await tester.pumpAndSettle();
    await tester.tap(find.textContaining('会话缓存亲和（').last);
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('policy-template-apply')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('policy-template-confirm-apply')));
    await tester.pumpAndSettle();

    await tester.ensureVisible(minFinder);
    await tester.pumpAndSettle();
    expect(tester.widget<TextFormField>(minFinder).controller!.text, '4000');
    expect(
      tester
          .widget<SwitchListTile>(
            find.byKey(const Key('policy-affinity-auto-prefix-hash')),
          )
          .value,
      isFalse,
    );
    expect(
      tester
          .widget<StyledDropdown>(
            find.byKey(const Key('policy-affinity-pin-mode')),
          )
          .value,
      'auto',
    );
  });

  testWidgets('回滚 _applyFreshPolicy 同步前缀/pin 字段且恢复干净态', (tester) async {
    final initial = Policy.fromJson(
      policyJson(
        id: 'p1',
        name: '回滚前',
        mode: 'session_affinity',
        config: const {'max_attempts': 2},
        upstreams: [_bindingJson('u1')],
      ),
    );
    final freshJson = policyJson(
      id: 'p1',
      name: '回滚后',
      mode: 'session_affinity',
      config: const {
        'max_attempts': 2,
        'affinity': {
          'headers': ['x-session'],
          'body_paths': <String>[],
          'fallback': 'round_robin',
          'auto_prefix_hash': true,
          'min_prefix_chars': 512,
          'max_prefix_chars': 4096,
          'scope_by_downstream': false,
          'idle_ttl_seconds': 900,
          'pin_enabled': true,
        },
      },
      upstreams: [_bindingJson('u1')],
    );
    final rolledBack = <int>[];
    final client = fakeClient((request) async {
      final path = request.url.path;
      if (request.method == 'GET' && path == '/admin/policies/p1/revisions') {
        return _jsonOk({
          'revisions': [
            {
              'id': 'r1',
              'policy_id': 'p1',
              'revision': 2,
              'summary': <String>[],
              'snapshot': freshJson,
            },
          ],
        });
      }
      if (request.method == 'POST' &&
          path == '/admin/policies/p1/revisions/2/rollback') {
        rolledBack.add(2);
        return _jsonOk(freshJson);
      }
      if (request.method == 'GET' && path == '/admin/policies/p1') {
        return _jsonOk(freshJson);
      }
      return _jsonOk(const {});
    });
    await pumpPage(
      tester,
      PolicyForm(
        client: client,
        upstreams: [Upstream.fromJson(upstreamJson(id: 'u1'))],
        editing: initial,
        onDone: (_) {},
      ),
    );

    await _tap(tester, find.byKey(const Key('policy-revisions-button')));
    await _tap(tester, find.byKey(const Key('policy-rollback-2')));
    await _tap(tester, find.text('确认回滚').last);
    expect(rolledBack, [2]);

    expect(
      tester
          .widget<TextFormField>(
            find.byKey(const Key('policy-affinity-min-prefix-chars-field')),
          )
          .controller!
          .text,
      '512',
    );
    expect(
      tester
          .widget<TextFormField>(
            find.byKey(const Key('policy-affinity-idle-ttl-field')),
          )
          .controller!
          .text,
      '900',
    );
    expect(
      tester
          .widget<SwitchListTile>(
            find.byKey(const Key('policy-affinity-auto-prefix-hash')),
          )
          .value,
      isTrue,
    );
    expect(
      tester
          .widget<SwitchListTile>(
            find.byKey(const Key('policy-affinity-scope-downstream')),
          )
          .value,
      isFalse,
    );
    expect(
      tester
          .widget<StyledDropdown>(
            find.byKey(const Key('policy-affinity-pin-mode')),
          )
          .value,
      'enabled',
    );

    // 回滚后立即保存应成功（无残留脏校验错误，参数已合法）。
    await _save(tester);
  });

  testWidgets('dry-run 结果展示亲和来源与 pin 命中中文摘要', (tester) async {
    final pinned = Selection.fromJson(const {
      'policy_id': 'p1',
      'policy_name': '亲和',
      'mode': 'session_affinity',
      'effective_order': 'session_affinity',
      'max_attempts': 3,
      'session_key_found': true,
      'affinity_key_source': 'prefix_hash',
      'affinity_pin_enabled': true,
      'affinity_pin_hit': true,
      'affinity_key_hash': 'abcdef123456',
    });
    await pumpPage(
      tester,
      SingleChildScrollView(child: SelectionResultView(selection: pinned)),
    );
    expect(find.byKey(const Key('dry-run-affinity-summary')), findsOneWidget);
    expect(find.textContaining('Prompt 前缀哈希'), findsOneWidget);
    expect(find.textContaining('固定命中 pin'), findsOneWidget);
    expect(find.textContaining('abcdef123456'), findsOneWidget);

    final explicit = Selection.fromJson(const {
      'mode': 'session_affinity',
      'affinity_key_source': 'explicit',
      'affinity_pin_enabled': true,
      'affinity_pin_hit': false,
      'affinity_key_hash': '111122223333',
    });
    await pumpPage(
      tester,
      SingleChildScrollView(child: SelectionResultView(selection: explicit)),
    );
    expect(find.textContaining('显式会话键'), findsOneWidget);
    expect(find.textContaining('开启 pin，未命中（按哈希分配）'), findsOneWidget);

    final none = Selection.fromJson(const {
      'mode': 'session_affinity',
      'affinity_key_source': 'none',
      'affinity_pin_enabled': false,
      'affinity_pin_hit': false,
    });
    await pumpPage(
      tester,
      SingleChildScrollView(child: SelectionResultView(selection: none)),
    );
    expect(find.textContaining('无会话键'), findsOneWidget);
    expect(find.textContaining('未开启 pin'), findsOneWidget);

    final nonAffinity = Selection.fromJson(const {
      'mode': 'round_robin',
      'session_key_found': false,
    });
    await pumpPage(
      tester,
      SingleChildScrollView(child: SelectionResultView(selection: nonAffinity)),
    );
    expect(find.byKey(const Key('dry-run-affinity-summary')), findsNothing);
  });
}
