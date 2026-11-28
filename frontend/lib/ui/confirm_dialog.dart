import 'package:flutter/material.dart';

import '../theme.dart';
import 'dialog_band.dart';

enum ConfirmSeverity { danger, warning }

/// Upstream 同款确认弹窗：通栏色带、白底正文、描边取消与实色确认。
class ConfirmDialog extends StatelessWidget {
  const ConfirmDialog({
    super.key,
    required this.title,
    required this.message,
    this.confirmLabel = '删除',
    this.cancelLabel = '取消',
    this.severity = ConfirmSeverity.danger,
    this.showCloseButton = false,
  });

  final String title;
  final String message;
  final String confirmLabel;
  final String cancelLabel;
  final ConfirmSeverity severity;
  final bool showCloseButton;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final isDanger = severity == ConfirmSeverity.danger;
    return AlertDialog(
      clipBehavior: Clip.antiAlias,
      titlePadding: EdgeInsets.zero,
      contentPadding: const EdgeInsets.fromLTRB(22, 16, 22, 4),
      actionsPadding: const EdgeInsets.fromLTRB(22, 14, 22, 17),
      title: DialogBand(
        title: title,
        icon: isDanger ? Icons.warning_amber_rounded : Icons.error_outline,
        background: isDanger ? t.dangerSoft : t.warnSoft,
        foreground: isDanger ? t.dangerInk : t.warnInk,
        onClose: showCloseButton ? () => Navigator.of(context).pop() : null,
      ),
      content: Text(message),
      actions: [
        OutlinedButton(
          onPressed: () => Navigator.of(context).pop(false),
          child: Text(cancelLabel),
        ),
        FilledButton(
          style: FilledButton.styleFrom(
            backgroundColor: isDanger ? t.danger : t.warn,
            foregroundColor: Colors.white,
          ),
          onPressed: () => Navigator.of(context).pop(true),
          child: Text(confirmLabel),
        ),
      ],
    );
  }
}
