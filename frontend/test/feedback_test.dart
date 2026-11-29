import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:msr_admin/api_client.dart';
import 'package:msr_admin/theme.dart';
import 'package:msr_admin/ui/confirm_dialog.dart';
import 'package:msr_admin/ui/dialog_band.dart';
import 'package:msr_admin/ui/feedback.dart';
import 'package:msr_admin/ui/json_field.dart';

void main() {
  group('describeError', () {
    test('不可达带地址与排查方向', () {
      const error = UnreachableException(
        'http://relay.test',
        '无法连接服务：http://relay.test',
      );
      expect(describeError(error), contains('http://relay.test'));
      expect(describeError(error), contains('确认服务已启动'));
    });

    test('带 field 的管理错误定位字段', () {
      const error = ValidationException(
        'invalid_request',
        'bad url',
        400,
        field: 'base_url',
      );
      expect(describeError(error), 'base_url：bad url');
    });

    test('仅连接与密钥问题引导设置页', () {
      expect(needsSettings(const UnauthorizedException()), isTrue);
      expect(needsSettings(const UnreachableException('u', 'm')), isTrue);
      expect(
        needsSettings(const ValidationException('not_found', 'x', 404)),
        isFalse,
      );
    });
  });

  testWidgets('BusyButton 进行中禁用自身', (tester) async {
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: BusyButton(
            busy: true,
            onPressed: () {},
            child: const Text('保存'),
          ),
        ),
      ),
    );
    expect(
      tester.widget<FilledButton>(find.byType(FilledButton)).onPressed,
      isNull,
    );
  });

  testWidgets('删除确认使用 Upstream 通栏色带与描边取消按钮', (tester) async {
    var confirmed = false;
    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(
          body: Builder(
            builder: (context) => FilledButton(
              onPressed: () async {
                confirmed = await confirm(
                  context,
                  title: '删除分组？',
                  message: '不可撤销',
                  confirmLabel: '确认删除',
                );
              },
              child: const Text('打开'),
            ),
          ),
        ),
      ),
    );
    await tester.tap(find.text('打开'));
    await tester.pumpAndSettle();
    expect(find.byType(ConfirmDialog), findsOneWidget);
    expect(find.byType(DialogBand), findsOneWidget);
    expect(find.widgetWithText(OutlinedButton, '取消'), findsOneWidget);
    expect(find.widgetWithText(FilledButton, '确认删除'), findsOneWidget);
    await tester.tap(find.text('确认删除'));
    await tester.pumpAndSettle();
    expect(confirmed, isTrue);
  });

  group('headers JSON', () {
    test('空内容解为空对象', () {
      final (value, error) = parseJsonObject('   ');
      expect(value, isEmpty);
      expect(error, isNull);
    });

    test('合法对象解出内容', () {
      final (value, error) = parseJsonObject('{"X-Region":"cn"}');
      expect(value, {'X-Region': 'cn'});
      expect(error, isNull);
    });

    test('数组与语法错误被拒', () {
      expect(parseJsonObject('[1,2]').$2, contains('JSON 对象'));
      expect(parseJsonObject('{oops').$2, contains('JSON 格式错误'));
    });
  });

  test('prettyJson 对 null 与空对象都给空串', () {
    expect(prettyJson(null), '');
    expect(prettyJson(const {}), '');
    expect(prettyJson(const {'a': 1}), contains('"a"'));
  });
}
