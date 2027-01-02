import 'package:flutter/material.dart';

import '../api_client.dart';
import '../settings_store.dart';
import '../theme.dart';
import '../ui/feedback.dart';

/// 本机连接草稿。只有管理 API 探测成功后才持久化并替换应用客户端。
class ConnectionSection extends StatefulWidget {
  const ConnectionSection({
    super.key,
    required this.initial,
    required this.onSaved,
    this.embedded = true,
    this.clientFactory,
    this.beforeSave,
    this.onChanged,
  });

  final Settings initial;
  final Future<void> Function(Settings) onSaved;
  final bool embedded;
  final ApiClient Function(Settings settings)? clientFactory;
  final Future<bool> Function()? beforeSave;
  final VoidCallback? onChanged;

  @override
  State<ConnectionSection> createState() => ConnectionSectionState();
}

class ConnectionSectionState extends State<ConnectionSection> {
  late final TextEditingController _baseUrl = TextEditingController(
    text: widget.initial.baseUrl,
  );
  late final TextEditingController _adminKey = TextEditingController(
    text: widget.initial.adminKey,
  );

  bool _busy = false;
  bool _revealKey = false;
  bool _dirty = false;
  bool _syncingFromWidget = false;
  late Settings _baseline = widget.initial;
  Object? _error;
  String? _probeResult;

  bool get busy => _busy;
  bool get hasDirtyDraft => _dirty;

  @override
  void initState() {
    super.initState();
    _baseUrl.addListener(_changed);
    _adminKey.addListener(_changed);
  }

  @override
  void didUpdateWidget(ConnectionSection oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.initial != widget.initial && !_dirty) {
      _baseline = widget.initial;
      _syncingFromWidget = true;
      _baseUrl.text = widget.initial.baseUrl;
      _adminKey.text = widget.initial.adminKey;
      _syncingFromWidget = false;
      _updateDirty();
    }
  }

  @override
  void dispose() {
    _baseUrl
      ..removeListener(_changed)
      ..dispose();
    _adminKey
      ..removeListener(_changed)
      ..dispose();
    super.dispose();
  }

  void _changed() {
    if (_syncingFromWidget) return;
    _updateDirty();
    if (mounted) {
      setState(() {
        _error = null;
        _probeResult = null;
      });
    }
    widget.onChanged?.call();
  }

  void _updateDirty() {
    _dirty =
        _draft.baseUrl != _baseline.baseUrl ||
        _draft.adminKey != _baseline.adminKey;
  }

  Settings get _draft =>
      Settings(baseUrl: _baseUrl.text.trim(), adminKey: _adminKey.text.trim());

  /// 由设置页在离开确认通过后调用，不在分区内部重复弹确认框。
  void discardDraft() {
    if (!mounted) return;
    setState(() {
      _baseUrl.text = _baseline.baseUrl;
      _adminKey.text = _baseline.adminKey;
      _dirty = false;
      _error = null;
      _probeResult = null;
    });
    widget.onChanged?.call();
  }

  String? _validateBaseUrl(String value) {
    final uri = Uri.tryParse(value);
    if (uri == null ||
        !(uri.scheme == 'http' || uri.scheme == 'https') ||
        uri.host.isEmpty) {
      return '请输入有效的 http:// 或 https:// 服务地址';
    }
    return null;
  }

  Future<void> _testAndSave() async {
    final draft = _draft;
    final urlError = _validateBaseUrl(draft.baseUrl);
    if (urlError != null || draft.adminKey.isEmpty) {
      setState(
        () => _error = ValidationException(
          'invalid_request',
          urlError ?? '管理密钥不能为空',
          400,
        ),
      );
      return;
    }
    setState(() {
      _busy = true;
      _error = null;
      _probeResult = null;
    });
    widget.onChanged?.call();
    final client =
        widget.clientFactory?.call(draft) ??
        ApiClient(baseUrl: draft.baseUrl, adminKey: draft.adminKey);
    try {
      final policies = await client.listPolicies();
      if (!mounted) return;
      final allowed = await widget.beforeSave?.call() ?? true;
      if (!mounted) return;
      if (!allowed) {
        setState(
          () => _error = const ValidationException(
            'save_cancelled',
            '已取消更换连接；当前配置未修改，连接草稿仍保留',
            400,
          ),
        );
        return;
      }
      await widget.onSaved(draft);
      if (!mounted) return;
      setState(() {
        _baseline = draft;
        _dirty = false;
        _probeResult = '连接成功，已读取 ${policies.length} 个分组；新连接已生效';
      });
      widget.onChanged?.call();
    } catch (error) {
      if (mounted) setState(() => _error = error);
    } finally {
      client.close();
      if (mounted) {
        setState(() => _busy = false);
        widget.onChanged?.call();
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final onboarding = !widget.initial.complete;
    final connected = !_dirty && _baseline.complete;
    final fields = Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        TextField(
          key: const Key('settings-base-url-field'),
          controller: _baseUrl,
          enabled: !_busy,
          decoration: const InputDecoration(
            labelText: '服务地址',
            hintText: 'http://127.0.0.1:12346',
            border: OutlineInputBorder(),
          ),
        ),
        const SizedBox(height: 16),
        TextField(
          key: const Key('settings-admin-key-field'),
          controller: _adminKey,
          enabled: !_busy,
          obscureText: !_revealKey,
          decoration: InputDecoration(
            labelText: '管理密钥',
            border: const OutlineInputBorder(),
            suffixIcon: IconButton(
              tooltip: _revealKey ? '隐藏' : '显示',
              icon: Icon(_revealKey ? Icons.visibility_off : Icons.visibility),
              onPressed: () => setState(() => _revealKey = !_revealKey),
            ),
          ),
        ),
        const SizedBox(height: 22),
        if (connected)
          FilledButton.icon(
            onPressed: null,
            style: FilledButton.styleFrom(
              disabledBackgroundColor: t.success,
              disabledForegroundColor: Colors.white,
            ),
            icon: const Icon(Icons.check_circle_outline, size: 16),
            label: const Text('已连接'),
          )
        else
          BusyButton(
            key: const ValueKey('settings-connect'),
            busy: _busy,
            onPressed: _testAndSave,
            child: const Text('连接'),
          ),
      ],
    );
    final messages = <Widget>[
      if (_probeResult != null)
        Padding(
          padding: const EdgeInsets.only(top: 16),
          child: Text(_probeResult!, style: TextStyle(color: t.success)),
        ),
      if (_error != null)
        Padding(
          padding: const EdgeInsets.only(top: 16),
          child: SelectableText(
            describeError(_error!),
            style: TextStyle(color: t.danger),
          ),
        ),
    ];
    if (widget.embedded) {
      return Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [fields, ...messages],
      );
    }
    return Center(
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 560),
        child: SingleChildScrollView(
          padding: const EdgeInsets.all(24),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              if (onboarding) ...[
                Center(
                  child: ClipRRect(
                    borderRadius: BorderRadius.circular(14),
                    child: Image.asset(
                      'assets/logo.png',
                      width: 56,
                      height: 56,
                    ),
                  ),
                ),
                const SizedBox(height: 12),
                Text(
                  'ModelSurge Relay 配置中心',
                  textAlign: TextAlign.center,
                  style: TextStyle(
                    fontSize: 18,
                    fontWeight: FontWeight.w700,
                    color: t.ink,
                  ),
                ),
                const SizedBox(height: 16),
              ],
              Card(
                child: Padding(
                  padding: const EdgeInsets.all(22),
                  child: fields,
                ),
              ),
              ...messages,
            ],
          ),
        ),
      ),
    );
  }
}
