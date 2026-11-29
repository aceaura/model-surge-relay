import 'dart:convert';

import 'package:file_picker/file_picker.dart';
import 'package:flutter/material.dart';

import '../models.dart';
import '../theme.dart';
import 'upstream_avatar.dart';

const maxLogoBytes = 256 * 1024;

const logoVendorLabels = <String, String>{
  'anthropic': 'Anthropic',
  'openai': 'OpenAI',
  'gemini': 'Gemini',
  'kimi': 'Kimi',
  'kiro': 'Kiro',
  'deepseek': 'DeepSeek',
  'opencode': 'OpenCode',
  'ark': '火山方舟',
  'bailian': '百炼',
};

typedef LogoFilePicker = Future<PlatformFile?> Function();

Future<PlatformFile?> _pickLogoFile() async {
  final result = await FilePicker.platform.pickFiles(
    type: FileType.custom,
    allowedExtensions: const ['png', 'jpg', 'jpeg', 'webp'],
    withData: true,
  );
  if (result == null || result.files.isEmpty) return null;
  return result.files.first;
}

/// 只更新表单草稿中的 Logo；实际持久化由上游保存请求统一完成。
class LogoPicker extends StatefulWidget {
  const LogoPicker({
    super.key,
    required this.value,
    required this.onChanged,
    this.pickFile = _pickLogoFile,
  });

  final Logo value;
  final ValueChanged<Logo> onChanged;
  final LogoFilePicker pickFile;

  @override
  State<LogoPicker> createState() => _LogoPickerState();
}

class _LogoPickerState extends State<LogoPicker> {
  bool _uploading = false;
  String? _error;

  String get _currentLabel => switch (widget.value.kind) {
    'builtin' => logoVendorLabels[widget.value.vendor] ?? '内置厂商 Logo',
    'custom' => '自定义 Logo',
    _ => '默认 Logo',
  };

  void _select(Logo logo) {
    setState(() => _error = null);
    widget.onChanged(logo);
  }

  Future<void> _upload() async {
    if (_uploading) return;
    setState(() {
      _uploading = true;
      _error = null;
    });

    PlatformFile? file;
    try {
      file = await widget.pickFile();
    } catch (_) {
      if (mounted) {
        setState(() {
          _uploading = false;
          _error = '读取 Logo 失败，请重试';
        });
      }
      return;
    }
    if (!mounted) return;
    if (file == null) {
      setState(() => _uploading = false);
      return;
    }

    final extension = _extension(file.name);
    final mime = switch (extension) {
      'png' => 'image/png',
      'jpg' || 'jpeg' => 'image/jpeg',
      'webp' => 'image/webp',
      _ => null,
    };
    if (mime == null) {
      _reject('仅支持 PNG、JPEG 或 WebP 图片');
      return;
    }
    if (file.size > maxLogoBytes) {
      _reject('Logo 解码后不能超过 256 KiB');
      return;
    }
    final bytes = file.bytes;
    if (bytes == null) {
      _reject('无法读取 Logo 文件内容');
      return;
    }
    if (bytes.isEmpty) {
      _reject('Logo 文件不能为空');
      return;
    }
    if (bytes.length > maxLogoBytes) {
      _reject('Logo 解码后不能超过 256 KiB');
      return;
    }

    final logo = Logo(
      kind: 'custom',
      data: base64Encode(bytes),
      mime: mime,
    );
    setState(() => _uploading = false);
    widget.onChanged(logo);
  }

  void _reject(String message) {
    setState(() {
      _uploading = false;
      _error = message;
    });
  }

  String _extension(String name) {
    final normalized = name.toLowerCase();
    final dot = normalized.lastIndexOf('.');
    return dot < 0 ? '' : normalized.substring(dot + 1);
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Row(
          children: [
            UpstreamAvatar(
              key: const Key('logo-picker-preview'),
              logo: widget.value,
              size: 48,
            ),
            const SizedBox(width: 12),
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    _currentLabel,
                    style: TextStyle(
                      fontSize: 13.5,
                      fontWeight: FontWeight.w600,
                      color: t.ink,
                    ),
                  ),
                  const SizedBox(height: 3),
                  Text(
                    '当前预览 · 保存上游后生效',
                    style: TextStyle(fontSize: 12, color: t.faint),
                  ),
                ],
              ),
            ),
          ],
        ),
        const SizedBox(height: 12),
        Wrap(
          spacing: 10,
          runSpacing: 8,
          children: [
            OutlinedButton.icon(
              key: const Key('logo-upload'),
              onPressed: _uploading ? null : _upload,
              icon: _uploading
                  ? const SizedBox(
                      width: 15,
                      height: 15,
                      child: CircularProgressIndicator(strokeWidth: 2),
                    )
                  : const Icon(Icons.upload_outlined, size: 17),
              label: Text(_uploading ? '正在读取' : '上传 Logo'),
            ),
            OutlinedButton.icon(
              key: const Key('logo-default'),
              onPressed: _uploading
                  ? null
                  : () => _select(const Logo(kind: 'default')),
              style: OutlinedButton.styleFrom(
                side: BorderSide(
                  color: widget.value.kind == 'default' ? t.primary : t.border,
                  width: widget.value.kind == 'default' ? 1.8 : 1,
                ),
              ),
              icon: const Icon(Icons.image_outlined, size: 17),
              label: const Text('使用默认 Logo'),
            ),
          ],
        ),
        if (_error != null)
          Padding(
            padding: const EdgeInsets.only(top: 8),
            child: Text(
              _error!,
              key: const Key('logo-upload-error'),
              style: TextStyle(fontSize: 12, color: t.danger),
            ),
          ),
        const SizedBox(height: 16),
        GridView.builder(
          key: const Key('logo-vendor-grid'),
          shrinkWrap: true,
          physics: const NeverScrollableScrollPhysics(),
          gridDelegate: const SliverGridDelegateWithFixedCrossAxisCount(
            crossAxisCount: 3,
            mainAxisSpacing: 10,
            crossAxisSpacing: 10,
            mainAxisExtent: 64,
          ),
          itemCount: logoVendors.length,
          itemBuilder: (context, index) {
            final vendor = logoVendors[index];
            final selected =
                widget.value.kind == 'builtin' &&
                widget.value.vendor == vendor;
            return Semantics(
              button: true,
              selected: selected,
              label: logoVendorLabels[vendor],
              child: AnimatedContainer(
                key: Key('logo-vendor-$vendor'),
                duration: const Duration(milliseconds: 120),
                decoration: BoxDecoration(
                  color: selected ? t.primarySoft : t.surface,
                  border: Border.all(
                    color: selected ? t.primary : t.border,
                    width: selected ? 2 : 1,
                  ),
                  borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
                ),
                child: Material(
                  color: Colors.transparent,
                  child: InkWell(
                    borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
                    onTap: _uploading
                        ? null
                        : () => _select(
                            Logo(kind: 'builtin', vendor: vendor),
                          ),
                    child: Padding(
                      padding: const EdgeInsets.symmetric(horizontal: 10),
                      child: Row(
                        children: [
                          UpstreamAvatar(
                            logo: Logo(kind: 'builtin', vendor: vendor),
                            size: 32,
                          ),
                          const SizedBox(width: 8),
                          Expanded(
                            child: Text(
                              logoVendorLabels[vendor] ?? vendor,
                              overflow: TextOverflow.ellipsis,
                              style: TextStyle(
                                fontSize: 12.5,
                                fontWeight: selected
                                    ? FontWeight.w600
                                    : FontWeight.w400,
                                color: selected ? t.primaryInk : t.ink,
                              ),
                            ),
                          ),
                        ],
                      ),
                    ),
                  ),
                ),
              ),
            );
          },
        ),
      ],
    );
  }
}
