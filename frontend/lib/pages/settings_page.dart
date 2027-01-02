import 'dart:math';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../api_client.dart';
import '../models.dart';
import '../settings_store.dart';
import '../theme.dart';
import '../ui/collapsible_section.dart';
import '../ui/draft_guard.dart';
import '../ui/feedback.dart';
import '../ui/page_header.dart';
import 'connection_section.dart';

/// 服务端配置与本机连接共用一页；未连接时只展示首启连接表单。
class SettingsPage extends StatefulWidget {
  const SettingsPage({
    super.key,
    required this.initial,
    required this.onSaved,
    this.client,
    this.dismissible = true,
    this.embedded = false,
    this.clientFactory,
    this.draftRegistry,
    this.beforeSave,
  });

  final Settings initial;
  final Future<void> Function(Settings) onSaved;
  final ApiClient? client;
  final bool dismissible;
  final bool embedded;
  final ApiClient Function(Settings settings)? clientFactory;
  final DraftGuardRegistry? draftRegistry;
  final Future<bool> Function()? beforeSave;

  @override
  State<SettingsPage> createState() => _SettingsPageState();
}

class _SettingsPageState extends State<SettingsPage> {
  final _connectionKey = GlobalKey<ConnectionSectionState>();
  final _random = Random.secure();
  final _gatewayKey = TextEditingController();
  final _cooldownThreshold = TextEditingController();
  final _cooldownDuration = TextEditingController();
  final _responseHeaderTimeout = TextEditingController();
  final _streamIdleTimeout = TextEditingController();
  final _logRetentionDays = TextEditingController();
  final _upstreamCheckTimeout = TextEditingController();
  final _clientUrl = TextEditingController();

  AppSettings? _settings;
  LogWriterStats _logWriterStats = const LogWriterStats();
  List<EnvEntry> _env = const [];
  SettingsDerived? _derived;
  bool _captureBodies = false;
  bool _upstreamAutoCheck = true;
  bool _revealGatewayKey = false;
  bool _loading = false;
  bool _saving = false;
  Object? _loadError;
  final _serverErrors = <String, String>{};

  @override
  void initState() {
    super.initState();
    _gatewayKey.addListener(() => _fieldChanged('gateway_key'));
    _cooldownThreshold.addListener(() => _fieldChanged('cooldown_threshold'));
    _cooldownDuration.addListener(
      () => _fieldChanged('cooldown_duration_seconds'),
    );
    _responseHeaderTimeout.addListener(
      () => _fieldChanged('response_header_timeout_seconds'),
    );
    _streamIdleTimeout.addListener(
      () => _fieldChanged('stream_idle_timeout_seconds'),
    );
    _logRetentionDays.addListener(() => _fieldChanged('log_retention_days'));
    _upstreamCheckTimeout.addListener(
      () => _fieldChanged('upstream_check_timeout_seconds'),
    );
    widget.draftRegistry?.register('settings', _confirmLeave);
    if (widget.client != null) _loadSettings();
  }

  @override
  void didUpdateWidget(SettingsPage oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.draftRegistry != widget.draftRegistry) {
      oldWidget.draftRegistry?.unregister('settings', _confirmLeave);
      widget.draftRegistry?.register('settings', _confirmLeave);
    }
    if (oldWidget.initial.baseUrl != widget.initial.baseUrl &&
        _derived != null) {
      _clientUrl.text = _gatewayUrl;
    }
    if (oldWidget.client != widget.client) {
      if (widget.client == null) {
        setState(() {
          _settings = null;
          _derived = null;
          _logWriterStats = const LogWriterStats();
          _env = const [];
          _loadError = null;
        });
      } else if (!_configDirty && !_saving) {
        _loadSettings();
      }
    }
  }

  @override
  void dispose() {
    widget.draftRegistry?.unregister('settings', _confirmLeave);
    _gatewayKey.dispose();
    _cooldownThreshold.dispose();
    _cooldownDuration.dispose();
    _responseHeaderTimeout.dispose();
    _streamIdleTimeout.dispose();
    _logRetentionDays.dispose();
    _upstreamCheckTimeout.dispose();
    _clientUrl.dispose();
    super.dispose();
  }

  void _fieldChanged(String field) {
    if (!mounted) return;
    setState(() => _serverErrors.remove(field));
  }

  Future<void> _loadSettings() async {
    final client = widget.client;
    if (client == null || _loading || _saving) return;
    _loading = true;
    setState(() => _loadError = null);
    try {
      final response = await client.getSettings();
      if (!mounted || widget.client != client || _configDirty) return;
      setState(() {
        _env = response.env;
        _derived = response.derived;
        _logWriterStats = response.logWriter;
        _clientUrl.text = _gatewayUrl;
        _adoptSettings(response.settings);
      });
    } catch (error) {
      if (mounted) setState(() => _loadError = error);
    } finally {
      _loading = false;
      if (mounted) setState(() {});
    }
  }

  void _adoptSettings(AppSettings settings) {
    _settings = settings;
    _gatewayKey.text = settings.gatewayKey;
    _cooldownThreshold.text = '${settings.cooldownThreshold}';
    _cooldownDuration.text = '${settings.cooldownDurationSeconds}';
    _responseHeaderTimeout.text = '${settings.responseHeaderTimeoutSeconds}';
    _streamIdleTimeout.text = '${settings.streamIdleTimeoutSeconds}';
    _logRetentionDays.text = '${settings.logRetentionDays}';
    _captureBodies = settings.captureBodies;
    _upstreamAutoCheck = settings.upstreamAutoCheck;
    _upstreamCheckTimeout.text = '${settings.upstreamCheckTimeoutSeconds}';
    _serverErrors.clear();
  }

  bool get _configDirty {
    final settings = _settings;
    if (settings == null) return false;
    return _gatewayKey.text != settings.gatewayKey ||
        _cooldownThreshold.text != '${settings.cooldownThreshold}' ||
        _cooldownDuration.text != '${settings.cooldownDurationSeconds}' ||
        _responseHeaderTimeout.text !=
            '${settings.responseHeaderTimeoutSeconds}' ||
        _streamIdleTimeout.text != '${settings.streamIdleTimeoutSeconds}' ||
        _logRetentionDays.text != '${settings.logRetentionDays}' ||
        _captureBodies != settings.captureBodies ||
        _upstreamAutoCheck != settings.upstreamAutoCheck ||
        _upstreamCheckTimeout.text != '${settings.upstreamCheckTimeoutSeconds}';
  }

  Map<String, String> get _validationErrors {
    final errors = <String, String>{};
    final key = _gatewayKey.text;
    if (key.isEmpty) {
      errors['gateway_key'] = '网关密钥不能为空';
    } else if (RegExp(r'\s').hasMatch(key)) {
      errors['gateway_key'] = '网关密钥不能包含空白字符';
    } else if (key == widget.initial.adminKey) {
      errors['gateway_key'] = '网关密钥不能与管理密钥相同';
    }
    _validateInteger(
      errors,
      'cooldown_threshold',
      _cooldownThreshold.text,
      1,
      100,
    );
    _validateInteger(
      errors,
      'cooldown_duration_seconds',
      _cooldownDuration.text,
      1,
      3600,
    );
    _validateInteger(
      errors,
      'response_header_timeout_seconds',
      _responseHeaderTimeout.text,
      1,
      600,
    );
    _validateInteger(
      errors,
      'stream_idle_timeout_seconds',
      _streamIdleTimeout.text,
      5,
      3600,
    );
    _validateInteger(
      errors,
      'log_retention_days',
      _logRetentionDays.text,
      1,
      90,
    );
    _validateInteger(
      errors,
      'upstream_check_timeout_seconds',
      _upstreamCheckTimeout.text,
      1,
      60,
    );
    return errors;
  }

  void _validateInteger(
    Map<String, String> errors,
    String field,
    String value,
    int min,
    int max,
  ) {
    final number = int.tryParse(value);
    if (!RegExp(r'^\d+$').hasMatch(value) ||
        number == null ||
        number < min ||
        number > max) {
      errors[field] = '请输入 $min–$max 的整数';
    }
  }

  String? _errorFor(String field) =>
      _validationErrors[field] ?? _serverErrors[field];

  bool get _canApply => !_saving && _configDirty && _validationErrors.isEmpty;

  Future<void> _applySettings() async {
    final client = widget.client;
    final settings = _settings;
    if (client == null || settings == null || !_canApply) return;
    setState(() {
      _saving = true;
      _serverErrors.clear();
    });
    try {
      final saved = await client.updateSettings(
        settings.copyWith(
          gatewayKey: _gatewayKey.text,
          cooldownThreshold: int.parse(_cooldownThreshold.text),
          cooldownDurationSeconds: int.parse(_cooldownDuration.text),
          responseHeaderTimeoutSeconds: int.parse(_responseHeaderTimeout.text),
          streamIdleTimeoutSeconds: int.parse(_streamIdleTimeout.text),
          logRetentionDays: int.parse(_logRetentionDays.text),
          captureBodies: _captureBodies,
          upstreamAutoCheck: _upstreamAutoCheck,
          upstreamCheckTimeoutSeconds: int.parse(_upstreamCheckTimeout.text),
        ),
      );
      if (!mounted) return;
      setState(() => _adoptSettings(saved));
      showInfo(context, '已应用，对新请求与后续调度生效');
    } catch (error) {
      if (!mounted) return;
      setState(() {
        if (error is ValidationException && error.field != null) {
          _serverErrors[error.field!] = error.message;
        }
      });
      showError(context, error);
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  void _discardConfig() {
    final settings = _settings;
    if (settings == null || _saving) return;
    setState(() => _adoptSettings(settings));
  }

  Future<bool> _confirmLeave(String action) async {
    final connection = _connectionKey.currentState;
    if (_saving || _loading || (connection?.busy ?? false)) return false;
    final dirty = _configDirty || (connection?.hasDirtyDraft ?? false);
    if (!dirty) return true;
    if (!await confirmDiscard(context, action: action)) return false;
    if (!mounted) return false;
    _discardConfig();
    connection?.discardDraft();
    return true;
  }

  Future<bool> _beforeConnectionSave() async {
    if (_saving || _loading) return false;
    if (_configDirty) {
      if (!await confirmDiscard(context, action: '更换连接')) return false;
      if (!mounted) return false;
      _discardConfig();
    }
    return await widget.beforeSave?.call() ?? true;
  }

  Future<void> _copy(String value, String label) async {
    await Clipboard.setData(ClipboardData(text: value));
    if (mounted) showInfo(context, '$label已复制');
  }

  void _generateGatewayKey() {
    final bytes = List<int>.generate(24, (_) => _random.nextInt(256));
    final hex = bytes
        .map((byte) => byte.toRadixString(16).padLeft(2, '0'))
        .join();
    setState(() => _gatewayKey.text = 'sk-$hex');
  }

  String _listenUrl(String listen, {String path = ''}) {
    if (listen.startsWith('http://') || listen.startsWith('https://')) {
      final uri = Uri.tryParse(listen);
      if (uri != null) return uri.replace(path: path).toString();
    }
    final base = Uri.tryParse(widget.initial.baseUrl);
    final separator = listen.lastIndexOf(':');
    final port = separator < 0
        ? null
        : int.tryParse(listen.substring(separator + 1));
    if (base == null || !base.hasAuthority || port == null) {
      return listen.isEmpty ? '—' : listen;
    }
    return Uri(
      scheme: base.scheme == 'https' ? 'https' : 'http',
      host: base.host,
      port: port,
      path: path,
    ).toString();
  }

  String get _gatewayUrl =>
      _listenUrl(_derived?.gatewayListen ?? '', path: '/v1');

  String get _adminUrl =>
      _listenUrl(_derived?.adminListen ?? '', path: '/admin');

  @override
  Widget build(BuildContext context) {
    if (widget.client == null) {
      final body = _connectionForm(embedded: widget.embedded);
      if (widget.embedded) return body;
      return Scaffold(body: body);
    }
    final body = _settingsBody();
    if (widget.embedded) return body;
    return Scaffold(
      appBar: AppBar(
        title: const Text('ModelSurge Relay · 设置'),
        automaticallyImplyLeading: widget.dismissible,
      ),
      body: SafeArea(child: body),
    );
  }

  Widget _settingsBody() {
    return Column(
      children: [
        if (widget.embedded) const PageHeader(title: '设置'),
        Expanded(child: _settingsContent()),
      ],
    );
  }

  Widget _settingsContent() {
    if (_settings == null && _loading) {
      return const Center(child: CircularProgressIndicator());
    }
    if (_loadError != null && _settings == null) {
      return ErrorPanel(error: _loadError!, onRetry: _loadSettings);
    }
    if (_settings == null || _derived == null) {
      return const Center(child: CircularProgressIndicator());
    }
    return SingleChildScrollView(
      padding: const EdgeInsets.fromLTRB(24, 0, 24, 24),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          CollapsibleSection(
            key: const Key('settings-section-gateway'),
            icon: Icons.key_outlined,
            title: '网关',
            subtitle: '客户端鉴权密钥与接入地址',
            child: _gatewaySection(),
          ),
          const SizedBox(height: 14),
          CollapsibleSection(
            key: const Key('settings-section-health'),
            icon: Icons.monitor_heart_outlined,
            title: '健康与超时',
            subtitle: '失败冷却阈值、冷却时长、响应头与流空闲超时',
            child: _healthSection(),
          ),
          const SizedBox(height: 14),
          CollapsibleSection(
            key: const Key('settings-section-logs'),
            icon: Icons.article_outlined,
            title: '日志',
            subtitle: '请求内容采集与保留策略',
            child: _logsSection(),
          ),
          const SizedBox(height: 14),
          _logWriterCard(),
          const SizedBox(height: 14),
          CollapsibleSection(
            key: const Key('settings-section-connection'),
            icon: Icons.link_outlined,
            title: '连接',
            subtitle: '本机保存的管理面服务地址与管理密钥',
            child: _connectionForm(),
          ),
          const SizedBox(height: 14),
          CollapsibleSection(
            key: const Key('settings-section-environment'),
            icon: Icons.terminal_outlined,
            title: '环境变量',
            subtitle: '基础设施配置只读；密码类变量不返回值',
            child: _environmentSection(),
          ),
          const SizedBox(height: 18),
          _applyBar(),
        ],
      ),
    );
  }

  Widget _connectionForm({bool embedded = true}) => ConnectionSection(
    key: _connectionKey,
    initial: widget.initial,
    embedded: embedded,
    onSaved: widget.onSaved,
    clientFactory: widget.clientFactory,
    beforeSave: _beforeConnectionSave,
    onChanged: () {
      if (mounted) setState(() {});
    },
  );

  String _formatTime(DateTime? value) {
    if (value == null) return '—';
    final local = value.toLocal();
    String two(int number) => number.toString().padLeft(2, '0');
    return '${local.year}-${two(local.month)}-${two(local.day)} '
        '${two(local.hour)}:${two(local.minute)}:${two(local.second)}';
  }

  Widget _gatewaySection() {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        TextField(
          key: const Key('settings-gateway-key-field'),
          controller: _gatewayKey,
          enabled: !_saving,
          obscureText: !_revealGatewayKey,
          decoration: InputDecoration(
            labelText: '网关密钥',
            helperText: '客户端使用此密钥访问网关；不能为空或包含空白',
            errorText: _errorFor('gateway_key'),
            suffixIconConstraints: const BoxConstraints(minWidth: 88),
            suffixIcon: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                IconButton(
                  tooltip: _revealGatewayKey ? '隐藏网关密钥' : '显示网关密钥',
                  icon: Icon(
                    _revealGatewayKey ? Icons.visibility_off : Icons.visibility,
                  ),
                  onPressed: _saving
                      ? null
                      : () => setState(
                          () => _revealGatewayKey = !_revealGatewayKey,
                        ),
                ),
                IconButton(
                  key: const Key('settings-copy-gateway-key'),
                  tooltip: '复制网关密钥',
                  icon: const Icon(Icons.copy_outlined, size: 19),
                  onPressed: () => _copy(_gatewayKey.text, '网关密钥'),
                ),
              ],
            ),
          ),
        ),
        const SizedBox(height: 12),
        Align(
          alignment: Alignment.centerLeft,
          child: OutlinedButton.icon(
            key: const Key('settings-generate-gateway-key'),
            onPressed: _saving ? null : _generateGatewayKey,
            icon: const Icon(Icons.auto_awesome_outlined, size: 17),
            label: const Text('生成新密钥'),
          ),
        ),
        const SizedBox(height: 18),
        KeyedSubtree(
          key: const Key('settings-summary-gateway'),
          child: TextField(
            key: const Key('settings-client-url-field'),
            controller: _clientUrl,
            readOnly: true,
            decoration: InputDecoration(
              labelText: '客户端接入地址',
              helperText: '由服务端监听地址派生，不能在界面修改',
              suffixIcon: IconButton(
                tooltip: '复制客户端接入地址',
                icon: const Icon(Icons.copy_outlined, size: 19),
                onPressed: () => _copy(_gatewayUrl, '客户端接入地址'),
              ),
            ),
          ),
        ),
      ],
    );
  }

  Widget _healthSection() {
    return LayoutBuilder(
      builder: (context, constraints) {
        final wide = constraints.maxWidth >= 650;
        final fields = [
          _numberField(
            key: const Key('settings-cooldown-threshold-field'),
            controller: _cooldownThreshold,
            label: '冷却阈值',
            helper: '连续失败 1–100 次后进入冷却',
            field: 'cooldown_threshold',
          ),
          _numberField(
            key: const Key('settings-cooldown-duration-field'),
            controller: _cooldownDuration,
            label: '冷却时长（秒）',
            helper: '范围 1–3600 秒',
            field: 'cooldown_duration_seconds',
          ),
          _numberField(
            key: const Key('settings-response-timeout-field'),
            controller: _responseHeaderTimeout,
            label: '响应头超时（秒）',
            helper: '范围 1–600 秒',
            field: 'response_header_timeout_seconds',
          ),
          _numberField(
            key: const Key('settings-stream-idle-timeout-field'),
            controller: _streamIdleTimeout,
            label: '流空闲超时（秒）',
            helper: 'SSE 流式响应超过该时长无数据判定为流空闲超时；范围 5–3600，默认 120',
            field: 'stream_idle_timeout_seconds',
          ),
          _numberField(
            key: const Key('settings-upstream-check-timeout-field'),
            controller: _upstreamCheckTimeout,
            label: '兼容性检查超时（秒）',
            helper: '范围 1–60 秒，默认 15',
            field: 'upstream_check_timeout_seconds',
          ),
        ];
        final grid = !wide
            ? Column(
                children: [
                  for (final field in fields)
                    Padding(
                      padding: const EdgeInsets.only(bottom: 16),
                      child: field,
                    ),
                ],
              )
            : Wrap(
                spacing: 16,
                runSpacing: 16,
                children: [
                  for (final field in fields)
                    SizedBox(
                      width: (constraints.maxWidth - 16) / 2,
                      child: field,
                    ),
                ],
              );
        return Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            grid,
            const SizedBox(height: 4),
            SwitchListTile(
              key: const Key('settings-upstream-auto-check-switch'),
              value: _upstreamAutoCheck,
              onChanged: _saving
                  ? null
                  : (value) => setState(() => _upstreamAutoCheck = value),
              contentPadding: EdgeInsets.zero,
              title: const Text('保存上游后自动检查协议兼容性'),
              subtitle: const Text('新建或保存上游后后台自动检查原生协议与能力，默认开启'),
            ),
          ],
        );
      },
    );
  }

  Widget _numberField({
    required Key key,
    required TextEditingController controller,
    required String label,
    required String helper,
    required String field,
  }) {
    return TextField(
      key: key,
      controller: controller,
      enabled: !_saving,
      keyboardType: TextInputType.number,
      decoration: InputDecoration(
        labelText: label,
        helperText: helper,
        helperMaxLines: 2,
        errorText: _errorFor(field),
      ),
    );
  }

  Widget _logWriterCard() {
    final t = context.tokens;
    final stats = _logWriterStats;
    final metrics = <(String, String, Color)>[
      ('当前排队', '${stats.queued}', t.ink),
      ('累计写入', '${stats.written}', t.ink),
      ('已丢弃', '${stats.dropped}', stats.dropped > 0 ? t.warnInk : t.ink),
      (
        '失败批次',
        '${stats.failedBatches}',
        stats.failedBatches > 0 ? t.danger : t.ink,
      ),
    ];
    return Card(
      key: const Key('settings-log-writer-card'),
      margin: EdgeInsets.zero,
      elevation: 0,
      color: t.surface,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(AppConst.radiusCard),
        side: BorderSide(color: t.border),
      ),
      child: Padding(
        padding: const EdgeInsets.fromLTRB(20, 16, 20, 16),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Row(
              children: [
                Icon(Icons.sync_alt_outlined, size: 18, color: t.primaryInk),
                const SizedBox(width: 8),
                Text(
                  '请求日志写入器',
                  style: TextStyle(
                    color: t.ink,
                    fontSize: 15,
                    fontWeight: FontWeight.w700,
                  ),
                ),
              ],
            ),
            if (stats.dropped > 0) ...[
              const SizedBox(height: 12),
              Container(
                key: const Key('settings-log-writer-dropped-warning'),
                padding: const EdgeInsets.symmetric(
                  horizontal: 12,
                  vertical: 9,
                ),
                decoration: BoxDecoration(
                  color: t.warnSoft,
                  borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
                ),
                child: Row(
                  children: [
                    Icon(
                      Icons.warning_amber_rounded,
                      size: 18,
                      color: t.warnInk,
                    ),
                    const SizedBox(width: 8),
                    Expanded(
                      child: Text(
                        '日志队列已满或写入阻塞，已丢弃 ${stats.dropped} 条请求日志',
                        style: TextStyle(
                          color: t.warnInk,
                          fontSize: 12.5,
                          fontWeight: FontWeight.w600,
                        ),
                      ),
                    ),
                  ],
                ),
              ),
            ],
            if (stats.failedBatches > 0) ...[
              const SizedBox(height: 8),
              Container(
                key: const Key('settings-log-writer-failed-warning'),
                padding: const EdgeInsets.symmetric(
                  horizontal: 12,
                  vertical: 9,
                ),
                decoration: BoxDecoration(
                  color: t.dangerSoft,
                  borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
                ),
                child: Row(
                  children: [
                    Icon(Icons.error_outline, size: 18, color: t.danger),
                    const SizedBox(width: 8),
                    Expanded(
                      child: Text(
                        '有 ${stats.failedBatches} 个日志批次落库失败',
                        style: TextStyle(
                          color: t.danger,
                          fontSize: 12.5,
                          fontWeight: FontWeight.w600,
                        ),
                      ),
                    ),
                  ],
                ),
              ),
            ],
            const SizedBox(height: 14),
            LayoutBuilder(
              builder: (context, constraints) {
                final wide = constraints.maxWidth >= 560;
                final width = wide
                    ? (constraints.maxWidth - 36) / 4
                    : (constraints.maxWidth - 12) / 2;
                return Wrap(
                  spacing: 12,
                  runSpacing: 12,
                  children: [
                    for (final (label, value, color) in metrics)
                      SizedBox(
                        width: width,
                        child: Column(
                          crossAxisAlignment: CrossAxisAlignment.start,
                          children: [
                            Text(
                              label,
                              style: TextStyle(color: t.dim, fontSize: 12),
                            ),
                            const SizedBox(height: 4),
                            Text(
                              value,
                              style: TextStyle(
                                color: color,
                                fontSize: 20,
                                fontWeight: FontWeight.w700,
                              ),
                            ),
                          ],
                        ),
                      ),
                  ],
                );
              },
            ),
            const SizedBox(height: 14),
            Text(
              '多实例部署时系统设置变更约 3 秒内自动同步到各实例；PG 连接池上下限由环境变量 MSR_PG_MAX_CONNS / MSR_PG_MIN_CONNS 控制。',
              style: TextStyle(color: t.faint, fontSize: 11.5, height: 1.45),
            ),
          ],
        ),
      ),
    );
  }

  Widget _logsSection() {
    return Column(
      children: [
        _numberField(
          key: const Key('settings-log-retention-field'),
          controller: _logRetentionDays,
          label: '日志保留天数',
          helper: '范围 1–90 天，过期日志由后台任务清理',
          field: 'log_retention_days',
        ),
        const SizedBox(height: 8),
        SwitchListTile(
          key: const Key('settings-capture-bodies-switch'),
          value: _captureBodies,
          onChanged: _saving
              ? null
              : (value) => setState(() => _captureBodies = value),
          contentPadding: EdgeInsets.zero,
          title: const Text('记录请求与响应内容'),
          subtitle: const Text('默认关闭；开启前会脱敏并限制采集大小'),
        ),
      ],
    );
  }

  Widget _applyBar() {
    final t = context.tokens;
    final invalid = _validationErrors.isNotEmpty;
    return Column(
      key: const Key('settings-apply-bar'),
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Divider(color: t.border, height: 1),
        const SizedBox(height: 18),
        Wrap(
          spacing: 12,
          runSpacing: 10,
          crossAxisAlignment: WrapCrossAlignment.center,
          alignment: WrapAlignment.spaceBetween,
          children: [
            if (_configDirty)
              Row(
                mainAxisSize: MainAxisSize.min,
                children: [
                  Icon(
                    invalid ? Icons.error_outline : Icons.edit_note_outlined,
                    size: 18,
                    color: invalid ? t.danger : t.warn,
                  ),
                  const SizedBox(width: 7),
                  Text(
                    invalid ? '有未保存的修改，请先修正标红字段' : '有未保存的修改',
                    style: TextStyle(
                      fontSize: 12.5,
                      color: invalid ? t.danger : t.warnInk,
                    ),
                  ),
                ],
              )
            else
              Text(
                '最后更新 ${_formatTime(_settings?.updatedAt)}',
                key: const Key('settings-summary-updated'),
                style: TextStyle(fontSize: 12, color: t.faint),
              ),
            Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                if (_configDirty)
                  OutlinedButton(
                    key: const Key('settings-discard-button'),
                    onPressed: _saving ? null : _discardConfig,
                    child: const Text('放弃修改'),
                  ),
                if (_configDirty) const SizedBox(width: 10),
                FilledButton(
                  key: const Key('settings-apply-button'),
                  onPressed: _canApply ? _applySettings : null,
                  child: _saving
                      ? const SizedBox(
                          width: 16,
                          height: 16,
                          child: CircularProgressIndicator(strokeWidth: 2),
                        )
                      : const Text('应用配置'),
                ),
              ],
            ),
          ],
        ),
      ],
    );
  }

  Widget _environmentSection() {
    final t = context.tokens;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Container(
          padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
          decoration: BoxDecoration(
            color: t.warnSoft,
            borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
          ),
          child: Row(
            children: [
              Icon(Icons.info_outline, size: 17, color: t.warnInk),
              const SizedBox(width: 8),
              Expanded(
                child: Text(
                  '环境变量只读，修改需重启；密码类变量仅显示设置状态。',
                  style: TextStyle(fontSize: 12.5, color: t.warnInk),
                ),
              ),
            ],
          ),
        ),
        const SizedBox(height: 16),
        TextFormField(
          key: const Key('settings-summary-admin'),
          initialValue: _adminUrl,
          readOnly: true,
          decoration: const InputDecoration(
            labelText: '管理地址',
            helperText: '由服务端管理监听地址派生',
          ),
        ),
        const SizedBox(height: 14),
        TextFormField(
          key: const Key('settings-summary-redis'),
          initialValue: _derived!.redisEnabled
              ? '已启用 · 缓存 ${_derived!.redisCacheTtlSeconds} 秒'
              : '未启用',
          readOnly: true,
          decoration: const InputDecoration(
            labelText: 'Redis 状态',
            helperText: '运行期缓存由服务端环境变量控制',
          ),
        ),
        const SizedBox(height: 14),
        if (_env.isEmpty)
          Text('暂无环境变量', style: TextStyle(color: t.faint))
        else
          for (final entry in _env)
            Padding(
              padding: const EdgeInsets.only(bottom: 14),
              child: TextFormField(
                key: Key('settings-env-${entry.name}'),
                initialValue: entry.secret
                    ? (entry.isSet ? '已设置' : '未设置')
                    : (entry.value?.isNotEmpty ?? false ? entry.value! : '未设置'),
                readOnly: true,
                decoration: InputDecoration(
                  labelText: entry.name,
                  helperText: entry.secret ? '敏感值不会从服务端返回' : '修改需重启',
                ),
              ),
            ),
      ],
    );
  }
}
