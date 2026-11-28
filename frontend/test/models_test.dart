import 'package:flutter_test/flutter_test.dart';
import 'package:msr_admin/models.dart';

void main() {
  test('Group 严格解析独立网关字段并生成写 DTO', () {
    final group = Group.fromJson({
      'id': 'g1',
      'name': 'public-model',
      'note': 'note',
      'enabled': true,
      'created_at': '2026-11-28T08:00:00Z',
      'updated_at': '2026-11-28T09:00:00Z',
    });
    expect(group.id, 'g1');
    expect(group.createdAt, isNotNull);
    expect(group.toWriteJson(), {
      'name': 'public-model',
      'note': 'note',
      'enabled': true,
    });
  });

  test('Member 读 DTO 不持有 api_key，并保留 headers 与参数契约', () {
    final member = Member.fromJson({
      'id': 'm1',
      'group_id': 'g1',
      'name': 'primary',
      'protocol': 'anthropic',
      'base_url': 'https://example.com/v1',
      'api_key': 'must-not-be-retained',
      'api_key_configured': true,
      'native_model': 'claude-sonnet',
      'headers': {'X-Region': 'cn'},
      'defaults': {'temperature': 0.2},
      'overrides': {'stream': true},
      'strip': ['metadata.user_id', 'thinking'],
      'enabled': true,
      'position': 2,
    });
    expect(member.apiKeyConfigured, isTrue);
    expect(member.headers, {'X-Region': 'cn'});
    expect(member.defaults, {'temperature': 0.2});
    expect(member.overrides, {'stream': true});
    expect(member.strip, ['metadata.user_id', 'thinking']);
    expect(member.position, 2);
    expect(member.toString(), isNot(contains('must-not-be-retained')));

    final write = MemberDraft.fromMember(member).toWriteJson();
    expect(write['defaults'], {'temperature': 0.2});
    expect(write['overrides'], {'stream': true});
    expect(write['strip'], ['metadata.user_id', 'thinking']);
    expect(write.containsKey('api_key'), isFalse);
  });

  group('MemberDraft api_key 三态', () {
    MemberDraft existing() => MemberDraft.fromMember(
      Member.fromJson({
        'id': 'm1',
        'group_id': 'g1',
        'name': 'primary',
        'protocol': 'openai_chat',
        'base_url': 'https://example.com',
        'api_key_configured': true,
        'native_model': 'gpt',
        'headers': {},
        'enabled': true,
        'position': 0,
      }),
    );

    test('已有成员未编辑密钥时缺省 api_key', () {
      expect(existing().toWriteJson().containsKey('api_key'), isFalse);
    });

    test('已有成员显式空串表示清除', () {
      final draft = MemberDraft(
        id: 'm1',
        groupId: 'g1',
        name: 'primary',
        protocol: 'openai_chat',
        baseUrl: 'https://example.com',
        nativeModel: 'gpt',
        apiKey: '',
        apiKeyTouched: true,
      );
      expect(draft.toWriteJson()['api_key'], '');
    });

    test('新成员可省略密钥，也可提交填写的密钥', () {
      final empty = MemberDraft.blank();
      expect(empty.toWriteJson().containsKey('api_key'), isFalse);
      final keyed = MemberDraft(
        name: 'new',
        protocol: 'openai_chat',
        baseUrl: 'https://example.com',
        nativeModel: 'gpt',
        apiKey: 'secret',
      );
      expect(keyed.toWriteJson()['api_key'], 'secret');
      expect(keyed.toWriteJson().containsKey('id'), isFalse);
    });
  });

  test('Selection 解析候选与排除原因，缺省列表非 null', () {
    final empty = Selection.fromJson(const {});
    expect(empty.candidates, isEmpty);
    expect(empty.excluded, isEmpty);
    final selection = Selection.fromJson({
      'candidates': [
        {
          'id': 'm1',
          'name': 'a',
          'protocol': 'openai_chat',
          'native_model': 'gpt',
          'position': 0,
        },
      ],
      'excluded': [
        {'member_id': 'm2', 'name': 'b', 'reason': 'cooling'},
      ],
    });
    expect(selection.candidates.single.name, 'a');
    expect(exclusionReasonLabel(selection.excluded.single.reason), '成员冷却中');
  });

  test('RuntimeState 保留 enabled/has_record 与完整三类 tokens', () {
    final state = RuntimeState.fromJson({
      'member_id': 'm1',
      'member_name': 'primary',
      'group_id': 'g1',
      'group_name': 'pool',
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
      'updated_at': '2026-11-28T09:30:00Z',
    });
    expect(state.enabled, isFalse);
    expect(state.hasRecord, isFalse);
    expect(state.coolingUntil, isNotNull);
    expect(state.usage.cacheReadTokens, 13);
    expect(state.usage.requestCount, 14);
  });
}
