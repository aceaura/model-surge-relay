import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_svg/flutter_svg.dart';

import '../models.dart';
import '../theme.dart';

/// 渲染默认、内置厂商或自定义上游 Logo；任何坏图片都回退到 Relay 默认标识。
class UpstreamAvatar extends StatelessWidget {
  const UpstreamAvatar({
    super.key,
    required this.logo,
    this.size = 40,
  });

  final Logo logo;
  final double size;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      width: size,
      height: size,
      decoration: BoxDecoration(
        color: t.surface,
        shape: BoxShape.circle,
        border: Border.all(color: t.border),
      ),
      child: ClipOval(
        child: Padding(
          padding: EdgeInsets.all(size * 0.13),
          child: _image(),
        ),
      ),
    );
  }

  Widget _image() {
    if (logo.kind == 'custom') {
      try {
        final bytes = base64Decode(logo.data);
        return Image.memory(
          bytes,
          key: const Key('upstream-avatar-custom'),
          fit: BoxFit.contain,
          gaplessPlayback: true,
          errorBuilder: (_, _, _) => _defaultImage(),
        );
      } on FormatException {
        return _defaultImage();
      }
    }
    if (logo.kind == 'builtin' && logoVendors.contains(logo.vendor)) {
      final extension = const {'ark', 'kiro'}.contains(logo.vendor)
          ? 'png'
          : 'svg';
      final asset = 'assets/providers/${logo.vendor}.$extension';
      if (extension == 'svg') {
        return SvgPicture.asset(
          asset,
          key: Key('upstream-avatar-builtin-${logo.vendor}'),
          fit: BoxFit.contain,
          errorBuilder: (_, _, _) => _defaultImage(),
        );
      }
      return Image.asset(
        asset,
        key: Key('upstream-avatar-builtin-${logo.vendor}'),
        fit: BoxFit.contain,
        errorBuilder: (_, _, _) => _defaultImage(),
      );
    }
    return _defaultImage();
  }

  Widget _defaultImage() => Image.asset(
    'assets/logo.png',
    key: const Key('upstream-avatar-default'),
    fit: BoxFit.contain,
    errorBuilder: (_, _, _) => const Icon(Icons.dns_outlined),
  );
}
