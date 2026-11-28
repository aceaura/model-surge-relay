/// JSON object 编辑控件；空内容按空对象处理，适用于 Upstream.headers。
library;

import 'dart:convert';

import 'package:flutter/material.dart';

import '../theme.dart';

(Map<String, dynamic>?, String?) parseJsonObject(String raw) {
  final text = raw.trim();
  if (text.isEmpty) return (<String, dynamic>{}, null);
  try {
    final decoded = jsonDecode(text);
    if (decoded is! Map<String, dynamic>) {
      return (null, '必须是 JSON 对象，例如 {"X-Region":"cn"}');
    }
    return (decoded, null);
  } on FormatException catch (e) {
    return (null, 'JSON 格式错误：${e.message}');
  }
}

String prettyJson(Map<String, dynamic>? value) => value == null || value.isEmpty
    ? ''
    : const JsonEncoder.withIndent('  ').convert(value);

class JsonField extends StatefulWidget {
  const JsonField({
    super.key,
    required this.label,
    required this.helper,
    required this.controller,
    required this.onValidityChanged,
    this.minLines = 3,
    this.maxLines = 6,
  });

  final String label;
  final String helper;
  final TextEditingController controller;
  final ValueChanged<bool> onValidityChanged;
  final int minLines;
  final int maxLines;

  @override
  State<JsonField> createState() => _JsonFieldState();
}

class _JsonFieldState extends State<JsonField> {
  String? _error;

  @override
  void initState() {
    super.initState();
    widget.controller.addListener(_validate);
    _validate();
  }

  @override
  void didUpdateWidget(JsonField oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.controller != widget.controller) {
      oldWidget.controller.removeListener(_validate);
      widget.controller.addListener(_validate);
      _validate();
    }
  }

  @override
  void dispose() {
    widget.controller.removeListener(_validate);
    super.dispose();
  }

  void _validate() {
    final (_, error) = parseJsonObject(widget.controller.text);
    if (error != _error) {
      setState(() => _error = error);
      widget.onValidityChanged(error == null);
    }
  }

  @override
  Widget build(BuildContext context) => TextField(
    controller: widget.controller,
    minLines: widget.minLines,
    maxLines: widget.maxLines,
    style: const TextStyle(fontFamily: AppConst.fontMono, fontSize: 12.5),
    decoration: InputDecoration(
      labelText: widget.label,
      helperText: widget.helper,
      errorText: _error,
      border: const OutlineInputBorder(),
      alignLabelWithHint: true,
    ),
  );
}
