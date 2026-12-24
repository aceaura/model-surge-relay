import 'dart:convert';
import 'dart:typed_data';

import 'package:flutter_test/flutter_test.dart';
import 'package:msr_admin/attachments/image_source.dart';

void main() {
  testWidgets('剪贴板 BMP 字节转 PNG，PNG 原样保留，非图片字节返回 null', (tester) async {
    await tester.runAsync(() async {
      final bmp = Uint8List(70);
      ByteData.view(bmp.buffer).setUint16(0, 0x4d42, Endian.little);
      ByteData.view(bmp.buffer).setUint32(2, 70, Endian.little);
      ByteData.view(bmp.buffer).setUint32(10, 54, Endian.little);
      ByteData.view(bmp.buffer).setUint32(14, 40, Endian.little);
      ByteData.view(bmp.buffer).setInt32(18, 2, Endian.little);
      ByteData.view(bmp.buffer).setInt32(22, 2, Endian.little);
      ByteData.view(bmp.buffer).setUint16(26, 1, Endian.little);
      ByteData.view(bmp.buffer).setUint16(28, 24, Endian.little);
      ByteData.view(bmp.buffer).setUint32(34, 16, Endian.little);
      for (var i = 54; i < 70; i++) {
        bmp[i] = 200;
      }
      final converted = await clipboardImageFromBytes(bmp);
      expect(converted, isNotNull);
      expect(converted!.mime, 'image/png');
      expect(converted.bytes.sublist(0, 4), [0x89, 0x50, 0x4e, 0x47]);
      expect(pendingImageError(converted), isNull);

      final png = base64Decode(
        'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=',
      );
      final kept = await clipboardImageFromBytes(png);
      expect(kept?.bytes, png);
      expect(
        await clipboardImageFromBytes(Uint8List.fromList([1, 2, 3, 4])),
        isNull,
      );
      expect(await clipboardImageFromBytes(null), isNull);
    });
  });

  test('图片魔数、MIME 与 4 MiB 上限校验', () {
    expect(
      pendingImageError(
        PendingImage(
          mime: 'image/png',
          bytes: Uint8List.fromList([
            0x89,
            0x50,
            0x4e,
            0x47,
            0x0d,
            0x0a,
            0x1a,
            0x0a,
          ]),
        ),
      ),
      isNull,
    );
    expect(
      pendingImageError(
        PendingImage(
          mime: 'image/jpeg',
          bytes: Uint8List.fromList([
            0x89,
            0x50,
            0x4e,
            0x47,
            0x0d,
            0x0a,
            0x1a,
            0x0a,
          ]),
        ),
      ),
      isNotNull,
    );
    expect(
      pendingImageError(
        PendingImage(
          mime: 'image/webp',
          bytes: Uint8List.fromList([
            0x52,
            0x49,
            0x46,
            0x46,
            1,
            2,
            3,
            4,
            0x57,
            0x45,
            0x42,
            0x50,
          ]),
        ),
      ),
      isNull,
    );
    expect(
      pendingImageError(
        PendingImage(
          mime: 'image/gif',
          bytes: Uint8List.fromList([0x47, 0x49, 0x46, 0x38, 0x39, 0x61]),
        ),
      ),
      isNull,
    );
    expect(
      pendingImageError(
        PendingImage(mime: 'image/png', bytes: Uint8List(maxImageBytes + 1)),
      ),
      isNotNull,
    );
    expect(
      pendingImageError(PendingImage(mime: 'image/png', bytes: Uint8List(0))),
      isNotNull,
    );
  });
}
