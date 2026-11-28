import 'package:flutter_test/flutter_test.dart';
import 'package:msr_admin/models.dart';

import 'test_support.dart';

void main() {
  test('Group 与 Downstream 分开解析，公开名只属于下游', () {
    final group = Group.fromJson(groupJson());
    final downstream = Downstream.fromJson(downstreamJson());
    expect(group.toWriteJson(), {
      'name': 'pool',
      'note': 'primary pool',
      'enabled': true,
    });
    expect(downstream.toWriteJson(), {
      'name': 'public-model',
      'note': 'public endpoint',
      'enabled': true,
    });
  });

  test('Upstream 读 DTO 不持有 api_key，也无 group_id/position', () {
    final upstream = Upstream.fromJson({
      ...upstreamJson(id: 'u1'),
      'api_key': 'must-not-be-retained',
      'group_id': 'legacy',
      'position': 9,
    });
    expect(upstream.apiKeyConfigured, isTrue);
    expect(upstream.defaults, isEmpty);
    expect(upstream.toString(), isNot(contains('must-not-be-retained')));
    final write = UpstreamDraft.fromUpstream(upstream).toWriteJson();
    expect(write.containsKey('api_key'), isFalse);
    expect(write.containsKey('group_id'), isFalse);
    expect(write.containsKey('position'), isFalse);
  });

  test('UpstreamDraft api_key 三态与完整参数写契约', () {
    final existing = UpstreamDraft.fromUpstream(
      Upstream.fromJson(upstreamJson(id: 'u1')),
    );
    expect(existing.toWriteJson().containsKey('api_key'), isFalse);
    final cleared = UpstreamDraft(
      id: 'u1',
      name: 'primary',
      protocol: 'openai_chat',
      baseUrl: 'https://example.com',
      nativeModel: 'gpt',
      apiKey: '',
      apiKeyTouched: true,
      defaults: const {'temperature': 0.2},
      overrides: const {'max_tokens': 4096},
      strip: const ['metadata.user_id'],
    ).toWriteJson();
    expect(cleared['api_key'], '');
    expect(cleared['defaults'], {'temperature': 0.2});
    expect(cleared['overrides'], {'max_tokens': 4096});
    expect(cleared['strip'], ['metadata.user_id']);
  });

  test('两类 N:N 绑定只提交目标 ID 与绑定启停', () {
    final upstream = GroupUpstreamBinding.fromJson(
      groupUpstreamBindingJson(upstreamId: 'u1'),
    );
    final group = DownstreamGroupBinding.fromJson(
      downstreamGroupBindingJson(groupId: 'g1'),
    );
    expect(upstream.toWriteJson(), {'upstream_id': 'u1', 'enabled': true});
    expect(group.toWriteJson(), {'group_id': 'g1', 'enabled': true});
  });

  test('Selection 解析三级顺序与排除原因，缺省列表非 null', () {
    expect(Selection.fromJson(const {}).candidates, isEmpty);
    final selection = Selection.fromJson({
      'candidates': [
        {
          'id': 'u1',
          'name': 'a',
          'protocol': 'openai_chat',
          'native_model': 'gpt',
          'position': 2,
          'group_id': 'g1',
          'group_name': 'pool',
          'group_position': 1,
          'upstream_position': 2,
        },
      ],
      'excluded': [
        {
          'upstream_id': 'u2',
          'name': 'b',
          'group_id': 'g1',
          'group_name': 'pool',
          'reason': 'binding_disabled',
        },
      ],
    });
    expect(selection.candidates.single.groupName, 'pool');
    expect(selection.excluded.single.groupName, 'pool');
    expect(exclusionReasonLabel(selection.excluded.single.reason), '绑定已禁用');
  });

  test('RuntimeState 保存多组位置与完整用量', () {
    final state = RuntimeState.fromJson({
      'upstream_id': 'u1',
      'upstream_name': 'primary',
      'group_ids': ['g1', 'g2'],
      'group_names': ['pool-a', 'pool-b'],
      'enabled': false,
      'has_record': false,
      'cooling': true,
      'cooling_until': '2026-11-28T10:00:00Z',
      'consecutive_failures': 3,
      'usage': {
        'input_tokens': 11,
        'output_tokens': 12,
        'cache_read_tokens': 13,
        'request_count': 14,
      },
    });
    expect(state.groupIds, ['g1', 'g2']);
    expect(state.groupNames, ['pool-a', 'pool-b']);
    expect(state.usage.cacheReadTokens, 13);
    expect(state.usage.requestCount, 14);
  });
}
