import 'package:flutter/material.dart';

import '../theme.dart';
import 'feedback.dart';
import 'page_entrance.dart';

class CrumbLevel {
  const CrumbLevel(this.label, {this.onTap});

  final String label;
  final VoidCallback? onTap;
}

/// 内联整页表单骨架。宿主负责给 onCancel 和面包屑接脏草稿守卫。
class FormPage extends StatelessWidget {
  const FormPage({
    super.key,
    required this.breadcrumbs,
    required this.child,
    required this.onCancel,
    required this.onSubmit,
    required this.submitLabel,
    this.submitEnabled = true,
    this.busy = false,
    this.avatar,
  });

  final List<CrumbLevel> breadcrumbs;
  final Widget child;
  final VoidCallback onCancel;
  final VoidCallback? onSubmit;
  final String submitLabel;
  final bool submitEnabled;
  final bool busy;
  final Widget? avatar;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return PageEntrance(
      child: Scaffold(
        backgroundColor: Colors.transparent,
        body: SafeArea(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Padding(
                padding: const EdgeInsets.fromLTRB(20, 16, 24, 10),
                child: Row(
                  children: [
                    _BackButton(onTap: busy ? null : onCancel),
                    const SizedBox(width: 12),
                    Expanded(child: _Breadcrumbs(levels: breadcrumbs)),
                  ],
                ),
              ),
              Expanded(
                child: SingleChildScrollView(
                  padding: const EdgeInsets.fromLTRB(24, 4, 24, 20),
                  child: Container(
                    decoration: BoxDecoration(
                      color: t.surface,
                      border: Border.all(color: t.border),
                      borderRadius: BorderRadius.circular(AppConst.radiusCard),
                    ),
                    padding: const EdgeInsets.fromLTRB(28, 26, 28, 26),
                    child: Column(
                      mainAxisSize: MainAxisSize.min,
                      crossAxisAlignment: CrossAxisAlignment.stretch,
                      children: [
                        if (avatar != null) ...[
                          Center(child: avatar!),
                          const SizedBox(height: 20),
                        ],
                        child,
                      ],
                    ),
                  ),
                ),
              ),
              Padding(
                padding: const EdgeInsets.fromLTRB(24, 0, 24, 14),
                child: Row(
                  children: [
                    const Spacer(),
                    TextButton(
                      onPressed: busy ? null : onCancel,
                      child: const Text('取消'),
                    ),
                    const SizedBox(width: 10),
                    BusyButton(
                      busy: busy,
                      onPressed: submitEnabled ? onSubmit : null,
                      child: Text(submitLabel),
                    ),
                  ],
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

class _BackButton extends StatelessWidget {
  const _BackButton({required this.onTap});

  final VoidCallback? onTap;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return InkWell(
      borderRadius: BorderRadius.circular(10),
      onTap: onTap,
      child: Container(
        width: 34,
        height: 34,
        decoration: BoxDecoration(
          border: Border.all(color: t.border),
          borderRadius: BorderRadius.circular(10),
        ),
        child: Icon(Icons.arrow_back, size: 17, color: t.dim),
      ),
    );
  }
}

class _Breadcrumbs extends StatelessWidget {
  const _Breadcrumbs({required this.levels});

  final List<CrumbLevel> levels;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final children = <Widget>[];
    for (var i = 0; i < levels.length; i++) {
      final level = levels[i];
      if (i > 0) {
        children.add(
          Padding(
            padding: const EdgeInsets.symmetric(horizontal: 8),
            child: Text('/', style: TextStyle(fontSize: 15, color: t.faint)),
          ),
        );
      }
      final tap = level.onTap;
      if (i == levels.length - 1 || tap == null) {
        children.add(
          Flexible(
            child: Text(
              level.label,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(
                fontSize: 16,
                fontWeight: FontWeight.w700,
                color: t.ink,
              ),
            ),
          ),
        );
      } else {
        children.add(_CrumbLink(label: level.label, onTap: tap));
      }
    }
    return Row(children: children);
  }
}

class _CrumbLink extends StatefulWidget {
  const _CrumbLink({required this.label, required this.onTap});

  final String label;
  final VoidCallback onTap;

  @override
  State<_CrumbLink> createState() => _CrumbLinkState();
}

class _CrumbLinkState extends State<_CrumbLink> {
  bool _hover = false;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return MouseRegion(
      cursor: SystemMouseCursors.click,
      onEnter: (_) => setState(() => _hover = true),
      onExit: (_) => setState(() => _hover = false),
      child: GestureDetector(
        onTap: widget.onTap,
        child: Text(
          widget.label,
          overflow: TextOverflow.ellipsis,
          style: TextStyle(
            fontSize: 15,
            color: _hover ? t.primaryInk : t.faint,
            decoration: _hover ? TextDecoration.underline : null,
            decorationColor: t.primaryInk,
          ),
        ),
      ),
    );
  }
}

/// 模型配置页顶部的 Relay 身份标识。与 Upstream 的提供商头像同位，
/// 但使用 Relay 自有品牌，不引入账号或 Provider 语义。
class ModelConfigAvatar extends StatelessWidget {
  const ModelConfigAvatar({super.key, this.size = 56});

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
      alignment: Alignment.center,
      child: ClipRRect(
        borderRadius: BorderRadius.circular(size * 0.16),
        child: Image.asset(
          'assets/logo.png',
          width: size * 0.62,
          height: size * 0.62,
        ),
      ),
    );
  }
}

class LabeledField extends StatelessWidget {
  const LabeledField({
    super.key,
    required this.label,
    required this.child,
    this.hint,
  });

  final String label;
  final Widget child;
  final String? hint;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Padding(
          padding: const EdgeInsets.only(bottom: 6),
          child: Text(
            label,
            style: TextStyle(
              fontSize: 13.5,
              fontWeight: FontWeight.w600,
              color: t.ink,
            ),
          ),
        ),
        child,
        if (hint != null)
          Padding(
            padding: const EdgeInsets.only(top: 6),
            child: Text(hint!, style: TextStyle(fontSize: 12, color: t.faint)),
          ),
      ],
    );
  }
}

class FormRow2 extends StatelessWidget {
  const FormRow2(this.left, this.right, {super.key});

  final Widget left;
  final Widget right;

  @override
  Widget build(BuildContext context) => Row(
    crossAxisAlignment: CrossAxisAlignment.start,
    children: [
      Expanded(child: left),
      const SizedBox(width: 18),
      Expanded(child: right),
    ],
  );
}

class FormSection extends StatelessWidget {
  const FormSection({
    super.key,
    required this.title,
    this.desc,
    this.trailing,
    required this.child,
  });

  final String title;
  final String? desc;
  final Widget? trailing;
  final Widget child;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Row(
          children: [
            Text(
              title,
              style: TextStyle(
                fontSize: 13.5,
                fontWeight: FontWeight.w600,
                color: t.ink,
              ),
            ),
            const Spacer(),
            ?trailing,
          ],
        ),
        if (desc != null) ...[
          const SizedBox(height: 3),
          Text(desc!, style: TextStyle(fontSize: 12, color: t.faint)),
        ],
        const SizedBox(height: 10),
        child,
      ],
    );
  }
}
