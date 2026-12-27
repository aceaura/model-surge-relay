import 'dart:typed_data';
import 'dart:ui' as ui;

import 'package:file_picker/file_picker.dart';
import 'package:pasteboard/pasteboard.dart';

const maxPendingImages = 4;
const maxImageBytes = 4 << 20;

class PendingImage {
  const PendingImage({required this.mime, required this.bytes});

  final String mime;
  final Uint8List bytes;
}

abstract class ImageSource {
  Future<List<PendingImage>> pickFiles();
  Future<PendingImage?> readClipboard();
}

class SystemImageSource implements ImageSource {
  static const _mimeByExtension = {
    'png': 'image/png',
    'jpg': 'image/jpeg',
    'jpeg': 'image/jpeg',
    'webp': 'image/webp',
    'gif': 'image/gif',
  };

  @override
  Future<List<PendingImage>> pickFiles() async {
    final result = await FilePicker.platform.pickFiles(
      type: FileType.custom,
      allowedExtensions: const ['png', 'jpg', 'jpeg', 'webp', 'gif'],
      allowMultiple: true,
      withData: true,
    );
    if (result == null) return const [];
    final out = <PendingImage>[];
    for (final file in result.files) {
      final ext = (file.extension ?? '').toLowerCase();
      final mime = _mimeByExtension[ext];
      final bytes = file.bytes;
      if (mime == null || bytes == null) continue;
      out.add(PendingImage(mime: mime, bytes: bytes));
    }
    return out;
  }

  @override
  Future<PendingImage?> readClipboard() async {
    final bytes = await Pasteboard.image;
    return clipboardImageFromBytes(bytes);
  }
}

Future<PendingImage?> clipboardImageFromBytes(Uint8List? raw) async {
  if (raw == null || raw.isEmpty) return null;
  final png = await _toPngBytes(raw);
  if (png == null || png.isEmpty) return null;
  final image = PendingImage(mime: 'image/png', bytes: png);
  return pendingImageError(image) == null ? image : null;
}

Future<Uint8List?> _toPngBytes(Uint8List raw) async {
  if (raw.length >= 8 &&
      raw[0] == 0x89 &&
      raw[1] == 0x50 &&
      raw[2] == 0x4e &&
      raw[3] == 0x47) {
    return raw;
  }
  try {
    final codec = await ui.instantiateImageCodec(raw);
    try {
      final frame = await codec.getNextFrame();
      try {
        final data = await frame.image.toByteData(
          format: ui.ImageByteFormat.png,
        );
        return data?.buffer.asUint8List();
      } finally {
        frame.image.dispose();
      }
    } finally {
      codec.dispose();
    }
  } catch (_) {
    return null;
  }
}

String? pendingImageError(PendingImage image) {
  if (image.bytes.isEmpty || image.bytes.length > maxImageBytes) {
    return '单张图片需为 1 字节到 4 MiB';
  }
  if (!_matchesMagic(image.mime, image.bytes)) {
    return '图片内容与 MIME 不匹配（仅支持 PNG/JPEG/WebP/GIF）';
  }
  return null;
}

bool _matchesMagic(String mime, Uint8List bytes) {
  bool starts(List<int> header) {
    if (bytes.length < header.length) return false;
    for (var i = 0; i < header.length; i++) {
      if (bytes[i] != header[i]) return false;
    }
    return true;
  }

  switch (mime) {
    case 'image/png':
      return starts(const [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);
    case 'image/jpeg':
      return starts(const [0xff, 0xd8, 0xff]);
    case 'image/gif':
      return starts(const [0x47, 0x49, 0x46, 0x38, 0x37, 0x61]) ||
          starts(const [0x47, 0x49, 0x46, 0x38, 0x39, 0x61]);
    case 'image/webp':
      return bytes.length >= 12 &&
          starts(const [0x52, 0x49, 0x46, 0x46]) &&
          bytes[8] == 0x57 &&
          bytes[9] == 0x45 &&
          bytes[10] == 0x42 &&
          bytes[11] == 0x50;
    default:
      return false;
  }
}
