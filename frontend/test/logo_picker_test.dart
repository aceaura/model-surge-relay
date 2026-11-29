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
  testWidgets('LogoPicker 展示九家厂商并支持默认与内置选择', (tester) async {
    Logo? selected;
    await _pumpPicker(tester, onChanged: (logo) => selected = logo);

    expect(logoVendors, hasLength(9));
    for (final vendor in logoVendors) {
      expect(find.byKey(Key('logo-vendor-$vendor')), findsOneWidget);
    }
    expect(
      tester
          .widget<UpstreamAvatar>(find.byKey(const Key('logo-picker-preview')))
          .logo
          .kind,
      'default',
    );

    await tester.tap(find.byKey(const Key('logo-vendor-openai')));
    await tester.pumpAndSettle();
    expect(selected, const Logo(kind: 'builtin', vendor: 'openai'));
    expect(
      tester
          .widget<UpstreamAvatar>(find.byKey(const Key('logo-picker-preview')))
          .logo,
      const Logo(kind: 'builtin', vendor: 'openai'),
    );
    final decoration =
        tester
                .widget<AnimatedContainer>(
                  find.byKey(const Key('logo-vendor-openai')),
                )
                .decoration
            as BoxDecoration;
    expect((decoration.border! as Border).top.width, 2);

    await tester.tap(find.byKey(const Key('logo-default')));
    await tester.pumpAndSettle();
    expect(selected?.kind, 'default');
    expect(
      tester
          .widget<UpstreamAvatar>(find.byKey(const Key('logo-picker-preview')))
          .logo
          .kind,
      'default',
    );
  });

  testWidgets('上传 callback 生成 raw base64 自定义 Logo 并即时预览', (tester) async {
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

    await tester.tap(find.byKey(const Key('logo-upload')));
    await tester.pumpAndSettle();

    expect(picks, 1);
    expect(selected?.kind, 'custom');
    expect(selected?.mime, 'image/png');
    expect(selected?.data, base64Encode(bytes));
    expect(selected?.data.startsWith('data:'), isFalse);
    final preview = tester.widget<Image>(
      find.descendant(
        of: find.byKey(const Key('logo-picker-preview')),
        matching: find.byKey(const Key('upstream-avatar-custom')),
      ),
    );
    expect(preview.image, isA<MemoryImage>());
    expect(find.byKey(const Key('logo-upload-error')), findsNothing);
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

    await tester.tap(find.byKey(const Key('logo-upload')));
    await tester.pumpAndSettle();
    expect(find.text('仅支持 PNG、JPEG 或 WebP 图片'), findsOneWidget);
    expect(selected, isNull);
    expect(picks, 1);

    await tester.tap(find.byKey(const Key('logo-upload')));
    await tester.pumpAndSettle();
    expect(find.text('Logo 解码后不能超过 256 KiB'), findsOneWidget);
    expect(selected, isNull);
    expect(picks, 2);
    expect(
      tester
          .widget<UpstreamAvatar>(find.byKey(const Key('logo-picker-preview')))
          .logo
          .kind,
      'default',
    );
  });

  testWidgets('UpstreamAvatar 区分默认、SVG/PNG 内置及坏自定义图片回退', (
    tester,
  ) async {
    await pumpPage(
      tester,
      const Column(
        children: [
          UpstreamAvatar(logo: Logo()),
          UpstreamAvatar(logo: Logo(kind: 'builtin', vendor: 'openai')),
          UpstreamAvatar(logo: Logo(kind: 'builtin', vendor: 'ark')),
          UpstreamAvatar(logo: Logo(kind: 'custom', data: 'not-base64')),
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
