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
/// 自定义上传条内嵌预览，上传按钮在各状态下保持固定尺寸与边框。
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

    final logo = Logo(kind: 'custom', data: base64Encode(bytes), mime: mime);
    setState(() {
      _uploading = false;
      _error = null;
    });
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
    final isCustom = widget.value.kind == 'custom';

    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Text(
          'Logo',
          style: TextStyle(
            fontSize: 13.5,
            fontWeight: FontWeight.w600,
            color: t.ink,
          ),
        ),
        const SizedBox(height: 6),
        DecoratedBox(
          key: const Key('logo-upload-card'),
          decoration: BoxDecoration(
            color: t.surface,
            border: Border.all(
              color: isCustom ? t.primary : t.border,
              width: 1,
            ),
            borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
          ),
          child: Material(
            color: Colors.transparent,
            child: InkWell(
              borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
              onTap: _uploading ? null : _upload,
              child: Padding(
                padding: const EdgeInsets.symmetric(
                  horizontal: 12,
                  vertical: 10,
                ),
                child: Row(
                  children: [
                    SizedBox(
                      key: const Key('logo-upload-preview-slot'),
                      width: 38,
                      height: 38,
                      child: Center(
                        child: isCustom
                            ? UpstreamAvatar(logo: widget.value, size: 38)
                            : Container(
                                width: 38,
                                height: 38,
                                decoration: BoxDecoration(
                                  color: t.primarySoft,
                                  shape: BoxShape.circle,
                                ),
                                child: Icon(
                                  Icons.image_outlined,
                                  size: 19,
                                  color: t.primary,
                                ),
                              ),
                      ),
                    ),
                    const SizedBox(width: 12),
                    Expanded(
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          Row(
                            children: [
                              Text(
                                '自定义 Logo',
                                style: TextStyle(
                                  fontSize: 13,
                                  fontWeight: FontWeight.w600,
                                  color: t.ink,
                                ),
                              ),
                              if (isCustom) ...[
                                const SizedBox(width: 8),
                                Container(
                                  key: const Key('logo-custom-active-badge'),
                                  padding: const EdgeInsets.symmetric(
                                    horizontal: 6,
                                    vertical: 1,
                                  ),
                                  decoration: BoxDecoration(
                                    color: t.primarySoft,
                                    borderRadius: BorderRadius.circular(5),
                                  ),
                                  child: Text(
                                    '当前使用',
                                    style: TextStyle(
                                      fontSize: 11,
                                      fontWeight: FontWeight.w600,
                                      color: t.primaryInk,
                                    ),
                                  ),
                                ),
                              ],
                            ],
                          ),
                          const SizedBox(height: 3),
                          if (_error != null)
                            Text(
                              _error!,
                              key: const Key('logo-upload-error'),
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: TextStyle(fontSize: 12, color: t.danger),
                            )
                          else
                            Text(
                              isCustom
                                  ? '已上传自定义图片，保存上游后生效'
                                  : '支持 PNG、JPEG、WebP，不超过 256 KiB',
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: TextStyle(fontSize: 12, color: t.faint),
                            ),
                        ],
                      ),
                    ),
                    const SizedBox(width: 12),
                    OutlinedButton.icon(
                      key: const Key('logo-upload'),
                      onPressed: _uploading ? null : _upload,
                      style: OutlinedButton.styleFrom(
                        foregroundColor: t.primaryInk,
                        disabledForegroundColor: t.primaryInk,
                        backgroundColor: t.primarySoft,
                        disabledBackgroundColor: t.primarySoft,
                        iconColor: t.primaryInk,
                        disabledIconColor: t.primaryInk,
                        alignment: Alignment.center,
                        fixedSize: const Size(116, 34),
                        minimumSize: const Size(116, 34),
                        maximumSize: const Size(116, 34),
                        padding: EdgeInsets.zero,
                        tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                        side: BorderSide(color: t.primary, width: 1),
                        shape: RoundedRectangleBorder(
                          borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
                        ),
                        textStyle: const TextStyle(
                          fontSize: 12.5,
                          fontWeight: FontWeight.w600,
                          fontFamily: AppConst.fontFamily,
                          fontFamilyFallback: AppConst.fontFallback,
                        ),
                      ),
                      icon: SizedBox(
                        width: 15,
                        height: 15,
                        child: _uploading
                            ? CircularProgressIndicator(
                                strokeWidth: 2,
                                color: t.primaryInk,
                              )
                            : const Icon(Icons.upload_outlined, size: 15),
                      ),
                      label: const Text('上传 Logo'),
                    ),
                  ],
                ),
              ),
            ),
          ),
        ),
        const SizedBox(height: 10),
        GridView.builder(
          key: const Key('logo-vendor-grid'),
          shrinkWrap: true,
          physics: const NeverScrollableScrollPhysics(),
          gridDelegate: const SliverGridDelegateWithFixedCrossAxisCount(
            crossAxisCount: 5,
            mainAxisSpacing: 10,
            crossAxisSpacing: 10,
            mainAxisExtent: 52,
          ),
          itemCount: logoVendors.length + 1,
          itemBuilder: (context, index) {
            final isDefault = index == 0;
            final vendor = isDefault ? null : logoVendors[index - 1];
            final logo = isDefault
                ? const Logo(kind: 'default')
                : Logo(kind: 'builtin', vendor: vendor!);
            final selected = isDefault
                ? widget.value.kind == 'default'
                : widget.value.kind == 'builtin' &&
                      widget.value.vendor == vendor;
            final label = isDefault
                ? '默认'
                : logoVendorLabels[vendor] ?? vendor!;

            return Semantics(
              button: true,
              selected: selected,
              label: isDefault ? '默认 Logo' : label,
              child: AnimatedContainer(
                key: isDefault
                    ? const Key('logo-default')
                    : Key('logo-vendor-$vendor'),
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
                    onTap: _uploading ? null : () => _select(logo),
                    child: Padding(
                      padding: const EdgeInsets.symmetric(horizontal: 10),
                      child: Row(
                        children: [
                          UpstreamAvatar(logo: logo, size: 26),
                          const SizedBox(width: 8),
                          Expanded(
                            child: Text(
                              label,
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
