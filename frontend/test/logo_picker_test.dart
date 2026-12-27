import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';

import 'package:file_picker/file_picker.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:msr_admin/models.dart';
import 'package:msr_admin/ui/logo_picker.dart';
import 'package:msr_admin/ui/upstream_avatar.dart';

import 'test_support.dart';

class _PickerHost extends StatefulWidget {
  const _PickerHost({
    required this.initial,
    required this.onChanged,
    this.pickFile,
  });

  final Logo initial;
  final ValueChanged<Logo> onChanged;
  final LogoFilePicker? pickFile;

  @override
  State<_PickerHost> createState() => _PickerHostState();
}

class _PickerHostState extends State<_PickerHost> {
  late Logo value = widget.initial;

  @override
  Widget build(BuildContext context) => LogoPicker(
    value: value,
    pickFile: widget.pickFile ?? () async => null,
    onChanged: (logo) {
      setState(() => value = logo);
      widget.onChanged(logo);
    },
  );
}

Future<void> _pumpPicker(
  WidgetTester tester, {
  Logo initial = const Logo(),
  ValueChanged<Logo>? onChanged,
  LogoFilePicker? pickFile,
}) => pumpPage(
  tester,
  _PickerHost(
    initial: initial,
    onChanged: onChanged ?? (_) {},
    pickFile: pickFile,
  ),
);

void main() {
  double tileBorderWidth(WidgetTester tester, Key key) {
    final decoration =
        tester.widget<AnimatedContainer>(find.byKey(key)).decoration
            as BoxDecoration;
    return (decoration.border! as Border).top.width;
  }

  testWidgets('LogoPicker 采用 5 列网格含默认格并统一高亮选择', (tester) async {
    Logo? selected;
    await _pumpPicker(tester, onChanged: (logo) => selected = logo);

    expect(logoVendors, hasLength(9));
    for (final vendor in logoVendors) {
      expect(find.byKey(Key('logo-vendor-$vendor')), findsOneWidget);
    }
    expect(find.byKey(const Key('logo-default')), findsOneWidget);
    expect(find.byKey(const Key('logo-picker-preview')), findsNothing);
    expect(find.text('使用默认 Logo'), findsNothing);
    expect(find.text('当前预览 · 保存上游后生效'), findsNothing);

    final grid = tester.widget<GridView>(
      find.byKey(const Key('logo-vendor-grid')),
    );
    final delegate =
        grid.gridDelegate as SliverGridDelegateWithFixedCrossAxisCount;
    expect(delegate.crossAxisCount, 5);
    expect(delegate.mainAxisExtent, 52);
    expect(tileBorderWidth(tester, const Key('logo-default')), 2);

    await tester.tap(find.byKey(const Key('logo-vendor-openai')));
    await tester.pumpAndSettle();
    expect(selected, const Logo(kind: 'builtin', vendor: 'openai'));
    expect(
      tester.widget<LogoPicker>(find.byType(LogoPicker)).value,
      const Logo(kind: 'builtin', vendor: 'openai'),
    );
    expect(tileBorderWidth(tester, const Key('logo-vendor-openai')), 2);
    expect(tileBorderWidth(tester, const Key('logo-default')), 1);

    await tester.tap(find.byKey(const Key('logo-default')));
    await tester.pumpAndSettle();
    expect(selected?.kind, 'default');
    expect(
      tester.widget<LogoPicker>(find.byType(LogoPicker)).value.kind,
      'default',
    );
    expect(tileBorderWidth(tester, const Key('logo-default')), 2);
  });

  testWidgets('上传 callback 生成 raw base64 自定义 Logo 并即时预览且按钮不变', (tester) async {
    final bytes = base64Decode(
      'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=',
    );
    var picks = 0;
    Logo? selected;
    await _pumpPicker(
      tester,
      onChanged: (logo) => selected = logo,
      pickFile: () async {
        picks++;
        return PlatformFile(
          name: 'provider.PNG',
          size: bytes.length,
          bytes: bytes,
        );
      },
    );

    final buttonFinder = find.byKey(const Key('logo-upload'));
    final sizeBefore = tester.getSize(buttonFinder);
    final sideBefore = tester
        .widget<OutlinedButton>(buttonFinder)
        .style!
        .side!
        .resolve({})!;
    expect(sizeBefore, const Size(116, 34));
    expect(sideBefore.width, 1);

    await tester.tap(buttonFinder);
    await tester.pumpAndSettle();

    expect(picks, 1);
    expect(selected?.kind, 'custom');
    expect(selected?.mime, 'image/png');
    expect(selected?.data, base64Encode(bytes));
    expect(selected?.data.startsWith('data:'), isFalse);
    expect(tester.widget<LogoPicker>(find.byType(LogoPicker)).value, selected);

    expect(tester.getSize(buttonFinder), sizeBefore);
    final sideAfter = tester
        .widget<OutlinedButton>(buttonFinder)
        .style!
        .side!
        .resolve({WidgetState.disabled})!;
    expect(sideAfter.width, sideBefore.width);
    expect(sideAfter.color, sideBefore.color);
    expect(
      find.descendant(of: buttonFinder, matching: find.text('上传 Logo')),
      findsOneWidget,
    );
    expect(find.text('自定义 Logo · 更换'), findsNothing);
    expect(find.text('正在读取'), findsNothing);
    expect(find.byKey(const Key('logo-custom-active-badge')), findsOneWidget);
    expect(find.byKey(const Key('upstream-avatar-custom')), findsOneWidget);
    expect(tileBorderWidth(tester, const Key('logo-default')), 1);
    for (final vendor in logoVendors) {
      expect(tileBorderWidth(tester, Key('logo-vendor-$vendor')), 1);
    }
    expect(find.byKey(const Key('logo-upload-error')), findsNothing);
  });

  testWidgets('文件读取中与非法文件报错时按钮尺寸边框均保持不变', (tester) async {
    final completer = Completer<PlatformFile?>();
    var calls = 0;
    final badFile = PlatformFile(
      name: 'bad.gif',
      size: 4,
      bytes: Uint8List.fromList(const [1, 2, 3, 4]),
    );
    await _pumpPicker(
      tester,
      pickFile: () {
        calls++;
        return completer.future;
      },
    );

    final buttonFinder = find.byKey(const Key('logo-upload'));
    final sizeBefore = tester.getSize(buttonFinder);
    final cardSizeBefore = tester.getSize(find.byKey(const Key('logo-upload-card')));
    final sideBefore = tester
        .widget<OutlinedButton>(buttonFinder)
        .style!
        .side!
        .resolve({})!;

    await tester.tap(buttonFinder);
    await tester.pump(const Duration(milliseconds: 120));

    expect(calls, 1);
    expect(tester.widget<OutlinedButton>(buttonFinder).onPressed, isNull);
    expect(tester.getSize(buttonFinder), sizeBefore);
    expect(tester.getSize(find.byKey(const Key('logo-upload-card'))), cardSizeBefore);
    final loadingSide = tester
        .widget<OutlinedButton>(buttonFinder)
        .style!
        .side!
        .resolve({WidgetState.disabled})!;
    expect(loadingSide.width, sideBefore.width);
    expect(loadingSide.color, sideBefore.color);
    expect(
      find.descendant(of: buttonFinder, matching: find.text('上传 Logo')),
      findsOneWidget,
    );
    expect(find.text('正在读取'), findsNothing);

    completer.complete(badFile);
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('logo-upload-error')), findsOneWidget);
    expect(tester.getSize(buttonFinder), sizeBefore);
    expect(tester.getSize(find.byKey(const Key('logo-upload-card'))), cardSizeBefore);
    final errorSide = tester
        .widget<OutlinedButton>(buttonFinder)
        .style!
        .side!
        .resolve({})!;
    expect(errorSide.width, sideBefore.width);
    expect(errorSide.color, sideBefore.color);
  });

  testWidgets('上传拒绝非法类型与超过 256 KiB 的文件且保留原选择', (tester) async {
    final invalidType = PlatformFile(
      name: 'provider.gif',
      size: 4,
      bytes: Uint8List.fromList(const [1, 2, 3, 4]),
    );
    final oversizedBytes = Uint8List(maxLogoBytes + 1);
    final oversized = PlatformFile(
      name: 'provider.png',
      size: oversizedBytes.length,
      bytes: oversizedBytes,
    );
    final files = [invalidType, oversized];
    var picks = 0;
    Logo? selected;
    await _pumpPicker(
      tester,
      onChanged: (logo) => selected = logo,
      pickFile: () async => files[picks++],
    );

    final sizeBefore = tester.getSize(find.byKey(const Key('logo-upload')));
    await tester.tap(find.byKey(const Key('logo-upload')));
    await tester.pumpAndSettle();
    expect(find.text('仅支持 PNG、JPEG 或 WebP 图片'), findsOneWidget);
    expect(tester.getSize(find.byKey(const Key('logo-upload'))), sizeBefore);
    expect(selected, isNull);
    expect(picks, 1);

    await tester.tap(find.byKey(const Key('logo-upload')));
    await tester.pumpAndSettle();
    expect(find.text('Logo 解码后不能超过 256 KiB'), findsOneWidget);
    expect(tester.getSize(find.byKey(const Key('logo-upload'))), sizeBefore);
    expect(selected, isNull);
    expect(picks, 2);
    expect(
      tester.widget<LogoPicker>(find.byType(LogoPicker)).value.kind,
      'default',
    );
    expect(tileBorderWidth(tester, const Key('logo-default')), 2);
  });

  testWidgets('UpstreamAvatar 区分默认、SVG/PNG 内置及坏自定义图片回退', (tester) async {
    await pumpPage(
      tester,
      const Column(
        children: [
          UpstreamAvatar(logo: Logo()),
          UpstreamAvatar(
            logo: Logo(kind: 'builtin', vendor: 'openai'),
          ),
          UpstreamAvatar(
            logo: Logo(kind: 'builtin', vendor: 'ark'),
          ),
          UpstreamAvatar(
            logo: Logo(kind: 'custom', data: 'not-base64'),
          ),
        ],
      ),
    );

    expect(find.byKey(const Key('upstream-avatar-default')), findsNWidgets(2));
    expect(
      find.byKey(const Key('upstream-avatar-builtin-openai')),
      findsOneWidget,
    );
    expect(
      find.byKey(const Key('upstream-avatar-builtin-ark')),
      findsOneWidget,
    );
    expect(tester.takeException(), isNull);
  });
}
