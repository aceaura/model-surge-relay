import 'package:flutter/material.dart';

import '../api_client.dart';
import '../settings_store.dart';
import '../theme.dart';
import '../ui/draft_guard.dart';
import '../ui/feedback.dart';
import '../ui/page_header.dart';
import '../ui/summary_band.dart';

/// 首启与内嵌设置共用：只有管理 API 探测成功才持久化并替换应用客户端。
class SettingsPage extends StatefulWidget {
  const SettingsPage({
    super.key,
    required this.initial,
    required this.onSaved,
    this.dismissible = true,
    this.embedded = false,
    this.clientFactory,
    this.draftRegistry,
    this.beforeSave,
  });

  final Settings initial;
  final Future<void> Function(Settings) onSaved;
  final bool dismissible;
  final bool embedded;
  final ApiClient Function(Settings settings)? clientFactory;
  final DraftGuardRegistry? draftRegistry;
  final Future<bool> Function()? beforeSave;

  @override
  State<SettingsPage> createState() => _SettingsPageState();
}

class _SettingsPageState extends State<SettingsPage> {
  late final TextEditingController _baseUrl = TextEditingController(
    text: widget.initial.baseUrl,
  );
  late final TextEditingController _adminKey = TextEditingController(
    text: widget.initial.adminKey,
  );

  bool _busy = false;
  bool _revealKey = false;
  bool _dirty = false;
  late Settings _baseline = widget.initial;
  Object? _error;
  String? _probeResult;

  @override
  void initState() {
    super.initState();
    _baseUrl.addListener(_changed);
    _adminKey.addListener(_changed);
    widget.draftRegistry?.register('settings', _confirmLeave);
  }

  @override
  void didUpdateWidget(SettingsPage oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.draftRegistry != widget.draftRegistry) {
      oldWidget.draftRegistry?.unregister('settings', _confirmLeave);
      widget.draftRegistry?.register('settings', _confirmLeave);
    }
    if (oldWidget.initial != widget.initial) {
      _baseline = widget.initial;
      _updateDirty();
    }
  }

  @override
  void dispose() {
    widget.draftRegistry?.unregister('settings', _confirmLeave);
    _baseUrl
      ..removeListener(_changed)
      ..dispose();
    _adminKey
      ..removeListener(_changed)
      ..dispose();
    super.dispose();
  }

  void _changed() {
    _updateDirty();
    if (mounted) setState(() {});
  }

  void _updateDirty() {
    _dirty =
        _draft.baseUrl != _baseline.baseUrl ||
        _draft.adminKey != _baseline.adminKey;
  }

  Future<bool> _confirmLeave(String action) async {
    if (_busy) return false;
    if (_dirty && !await confirmDiscard(context, action: action)) return false;
    if (!mounted) return false;
    setState(() {
      _baseUrl.text = _baseline.baseUrl;
      _adminKey.text = _baseline.adminKey;
      _dirty = false;
      _error = null;
      _probeResult = null;
    });
    return true;
  }

  Settings get _draft =>
      Settings(baseUrl: _baseUrl.text.trim(), adminKey: _adminKey.text.trim());

  Future<void> _testAndSave() async {
    final draft = _draft;
    final uri = Uri.tryParse(draft.baseUrl);
    if (!draft.complete ||
        uri == null ||
        !(uri.scheme == 'http' || uri.scheme == 'https') ||
        uri.host.isEmpty) {
      setState(
        () => _error = const ValidationException(
          'invalid_request',
          '请输入合法的服务地址与完整管理密钥',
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
      _baseline = draft;
      _dirty = false;
      setState(() => _probeResult = '连接成功，已读取 ${policies.length} 个策略；新连接已生效');
    } catch (error) {
      if (mounted) setState(() => _error = error);
    } finally {
      client.close();
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final body = _body(context);
    if (widget.embedded) return body;
    return Scaffold(
      appBar: AppBar(
        title: const Text('ModelSurge Relay · 连接设置'),
        automaticallyImplyLeading: widget.dismissible,
      ),
      body: SafeArea(child: body),
    );
  }

  Widget _body(BuildContext context) {
    final onboarding = !widget.initial.complete;
    final t = context.tokens;
    return Column(
      children: [
        if (widget.embedded)
          const PageHeader(
            title: '连接设置',
            subtitle: '连接只指向本 Relay 服务；管理密钥仅保存在本机',
          ),
        if (widget.embedded)
          SummaryBand(
            summary: widget.initial.complete ? '已有本机连接' : '等待首次连接',
            description: '保存前会验证地址与管理密钥，失败不会覆盖当前配置',
          ),
        Expanded(
          child: Center(
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 620),
              child: SingleChildScrollView(
                padding: const EdgeInsets.fromLTRB(24, 8, 24, 24),
                child: Container(
                  padding: const EdgeInsets.all(24),
                  decoration: BoxDecoration(
                    color: t.surface,
                    border: Border.all(color: t.border),
                    borderRadius: BorderRadius.circular(AppConst.radiusCard),
                  ),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.stretch,
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      if (onboarding)
                        Padding(
                          padding: const EdgeInsets.only(bottom: 18),
                          child: Text(
                            '首次使用 ModelSurge Relay，请先连接独立网关的管理面。',
                            style: TextStyle(fontSize: 12.5, color: t.dim),
                          ),
                        ),
                      TextField(
                        key: const Key('settings-base-url-field'),
                        controller: _baseUrl,
                        decoration: const InputDecoration(
                          labelText: '服务地址',
                          hintText: 'http://127.0.0.1:12346',
                          helperText: 'Relay 服务根地址，不需要追加 /admin',
                          border: OutlineInputBorder(),
                        ),
                      ),
                      const SizedBox(height: 16),
                      TextField(
                        key: const Key('settings-admin-key-field'),
                        controller: _adminKey,
                        obscureText: !_revealKey,
                        decoration: InputDecoration(
                          labelText: '管理密钥',
                          helperText: '对应 MSR_ADMIN_KEY，不是客户端网关密钥',
                          border: const OutlineInputBorder(),
                          suffixIcon: IconButton(
                            tooltip: _revealKey ? '隐藏管理密钥' : '显示管理密钥',
                            icon: Icon(
                              _revealKey
                                  ? Icons.visibility_off
                                  : Icons.visibility,
                            ),
                            onPressed: () =>
                                setState(() => _revealKey = !_revealKey),
                          ),
                        ),
                      ),
                      const SizedBox(height: 22),
                      if (_dirty)
                        Padding(
                          padding: const EdgeInsets.only(bottom: 10),
                          child: Text(
                            '连接草稿有未保存改动',
                            style: TextStyle(fontSize: 12, color: t.warn),
                          ),
                        ),
                      BusyButton(
                        busy: _busy,
                        onPressed: _testAndSave,
                        child: const Text('测试连接并保存'),
                      ),
                      if (_probeResult != null)
                        Padding(
                          padding: const EdgeInsets.only(top: 16),
                          child: Text(
                            _probeResult!,
                            style: TextStyle(color: t.success),
                          ),
                        ),
                      if (_error != null) _errorCard(_error!),
                    ],
                  ),
                ),
              ),
            ),
          ),
        ),
      ],
    );
  }

  Widget _errorCard(Object error) {
    final t = context.tokens;
    return Container(
      margin: const EdgeInsets.only(top: 16),
      padding: const EdgeInsets.all(14),
      decoration: BoxDecoration(
        color: t.dangerSoft,
        borderRadius: BorderRadius.circular(10),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        mainAxisSize: MainAxisSize.min,
        children: [
          Text(
            '连接失败',
            style: TextStyle(fontWeight: FontWeight.w700, color: t.danger),
          ),
          const SizedBox(height: 6),
          SelectableText(
            describeError(error),
            style: TextStyle(fontSize: 12.5, color: t.danger),
          ),
          const SizedBox(height: 8),
          Align(
            alignment: Alignment.centerLeft,
            child: OutlinedButton.icon(
              onPressed: _busy ? null : _testAndSave,
              icon: const Icon(Icons.refresh, size: 16),
              label: const Text('重试'),
            ),
          ),
        ],
      ),
    );
  }
}
