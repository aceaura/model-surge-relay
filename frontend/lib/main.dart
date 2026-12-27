import 'package:flutter/material.dart';
import 'package:window_manager/window_manager.dart';

import 'api_client.dart';
import 'models.dart';
import 'pages/chat_page.dart';
import 'pages/downstreams_page.dart';
import 'pages/logs_page.dart';
import 'pages/policies_page.dart';
import 'pages/request_log_detail.dart';
import 'pages/request_logs_browser.dart';
import 'pages/settings_page.dart';
import 'pages/usage_page.dart';
import 'pages/upstreams_page.dart';
import 'settings_store.dart';
import 'theme.dart';
import 'ui/draft_guard.dart';
import 'ui/feedback.dart';
import 'ui/page_entrance.dart';

const kAppVersion = '1.0.0';

Future<void> main() async {
  WidgetsFlutterBinding.ensureInitialized();
  await windowManager.ensureInitialized();
  await windowManager.waitUntilReadyToShow(
    const WindowOptions(
      size: Size(1180, 760),
      minimumSize: Size(900, 600),
      title: 'ModelSurge Relay 配置中心',
      titleBarStyle: TitleBarStyle.normal,
    ),
    () async {
      await windowManager.show();
      await windowManager.focus();
    },
  );
  runApp(const AdminApp());
}

class AdminApp extends StatelessWidget {
  const AdminApp({super.key});

  @override
  Widget build(BuildContext context) => MaterialApp(
    title: 'ModelSurge Relay 配置中心',
    debugShowCheckedModeBanner: false,
    theme: buildAppTheme(),
    darkTheme: buildAppDarkTheme(),
    home: const AdminShell(),
  );
}

/// 独立 Relay 管理外壳：管理区三页、系统区两页；连接变更后关闭旧 client 并强制重建页面。
class AdminShell extends StatefulWidget {
  const AdminShell({super.key, this.store, this.clientFactory});

  final SettingsStore? store;
  final ApiClient Function(Settings settings)? clientFactory;

  @override
  State<AdminShell> createState() => _AdminShellState();
}

class _AdminShellState extends State<AdminShell> {
  late final SettingsStore _store = widget.store ?? SettingsStore();
  Settings? _settings;
  ApiClient? _client;
  String _page = 'upstreams';
  final DraftGuardRegistry _draftGuards = DraftGuardRegistry();
  final ValueNotifier<RuntimeSeed?> _runtimeSeed = ValueNotifier(null);
  final ValueNotifier<PolicyDraftSeed?> _policyDraftSeed = ValueNotifier(null);

  @override
  void initState() {
    super.initState();
    _restore();
  }

  Future<void> _restore() async {
    final settings = await _store.load();
    if (!mounted) return;
    setState(() {
      _settings = settings;
      _client = settings.complete ? _clientFor(settings) : null;
    });
  }

  ApiClient _clientFor(Settings settings) =>
      widget.clientFactory?.call(settings) ??
      ApiClient(baseUrl: settings.baseUrl, adminKey: settings.adminKey);

  Future<void> _apply(Settings settings) async {
    await _store.save(settings);
    if (!mounted) return;
    setState(() {
      _client?.close();
      _runtimeSeed.value = null;
      _policyDraftSeed.value = null;
      _settings = settings;
      _client = _clientFor(settings);
    });
  }

  void _openSettings() {
    _onNav('settings');
  }

  Future<void> _onNav(String id) async {
    if (id == _page) return;
    if (!await _draftGuards.confirmLeave(_page, '切换页面')) return;
    if (!mounted) return;
    setState(() => _page = id);
  }

  Future<void> _openRuntime(RuntimeSeed seed) async {
    if (!await _draftGuards.confirmLeave(_page, '查看上游运行态')) return;
    if (!mounted) return;
    _runtimeSeed.value = seed;
    setState(() => _page = 'usage');
  }

  Future<void> _openLogs(LogFilter filter) async {
    final client = _client;
    if (client == null || !mounted) return;
    final requestId = filter.requestId?.trim() ?? '';
    if (requestId.isNotEmpty) {
      // 与 RequestLogsBrowser._openDetail 完全一致的右贴详情抽屉样式
      await showDialog<void>(
        context: context,
        barrierColor: Colors.black26,
        builder: (dialogContext) => Align(
          alignment: Alignment.centerRight,
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 560),
            child: SizedBox(
              width: MediaQuery.sizeOf(dialogContext).width,
              height: double.infinity,
              child: Material(
                elevation: 16,
                child: RequestLogDetailDrawer(
                  client: client,
                  requestId: requestId,
                  onClose: () => Navigator.of(dialogContext).pop(),
                ),
              ),
            ),
          ),
        ),
      );
      return;
    }

    await showDialog<void>(
      context: context,
      builder: (dialogContext) {
        final size = MediaQuery.sizeOf(dialogContext);
        final dialogWidth = size.width * 0.92 > 1280
            ? 1280.0
            : size.width * 0.92;
        final dialogHeight = size.height * 0.88;
        final tokens = context.tokens;
        return Dialog(
          clipBehavior: Clip.antiAlias,
          insetPadding: const EdgeInsets.all(24),
          shape: RoundedRectangleBorder(
            borderRadius: BorderRadius.circular(12),
          ),
          child: SizedBox(
            width: dialogWidth,
            height: dialogHeight,
            child: Column(
              children: [
                Padding(
                  padding: const EdgeInsets.fromLTRB(20, 14, 12, 12),
                  child: Row(
                    children: [
                      Text(
                        '请求日志',
                        style: TextStyle(
                          fontSize: 16,
                          fontWeight: FontWeight.w600,
                          color: tokens.ink,
                        ),
                      ),
                      const SizedBox(width: 8),
                      Text(
                        '不切换当前页面，关闭后回到原视图',
                        style: TextStyle(fontSize: 12, color: tokens.faint),
                      ),
                      const Spacer(),
                      IconButton(
                        key: const Key('request-logs-dialog-close'),
                        tooltip: '关闭',
                        onPressed: () => Navigator.of(dialogContext).pop(),
                        icon: const Icon(Icons.close, size: 18),
                      ),
                    ],
                  ),
                ),
                const Divider(height: 1),
                Expanded(
                  child: Padding(
                    padding: const EdgeInsets.fromLTRB(20, 12, 20, 16),
                    child: RequestLogsBrowser(
                      client: client,
                      active: true,
                      initialFilter: filter,
                      onOpenSettings: () {
                        Navigator.of(dialogContext).pop();
                        _openSettings();
                      },
                    ),
                  ),
                ),
              ],
            ),
          ),
        );
      },
    );
  }

  Future<void> _openPolicyDraftSeed(PolicyDraftSeed seed) async {
    final client = _client;
    if (client == null) return;
    try {
      final detail = await client.getPolicy(seed.policyId);
      if (!mounted) return;
      if (seed.baseUpdatedAt != null &&
          detail.updatedAt != null &&
          !detail.updatedAt!.isAtSameMomentAs(seed.baseUpdatedAt!)) {
        showError(
          context,
          '分组「${detail.name}」在建议生成后已被修改，为避免覆盖新改动未填入草稿，请刷新建议后重试',
        );
        return;
      }
    } catch (error) {
      if (mounted) showError(context, error);
      return;
    }
    if (!await _draftGuards.confirmLeave(_page, '填入分组调参草稿')) return;
    if (!mounted) return;
    setState(() => _page = 'policies');
    _policyDraftSeed.value = seed;
  }

  Future<bool> _confirmConnectionChange() async {
    if (!await _draftGuards.confirmLeave('upstreams', '更换连接')) return false;
    if (!await _draftGuards.confirmLeave('policies', '更换连接')) return false;
    return _draftGuards.confirmLeave('downstreams', '更换连接');
  }

  @override
  void dispose() {
    _runtimeSeed.dispose();
    _policyDraftSeed.dispose();
    _client?.close();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final settings = _settings;
    if (settings == null) {
      return const Scaffold(body: Center(child: CircularProgressIndicator()));
    }
    if (!settings.complete || _client == null) {
      return SettingsPage(
        initial: settings,
        onSaved: _apply,
        clientFactory: widget.clientFactory,
      );
    }

    final client = _client!;
    final contentBg = Theme.of(context).brightness == Brightness.light
        ? Colors.white
        : context.tokens.bg;
    final items = [
      _NavItem('upstreams', Icons.arrow_circle_up_outlined, '上游'),
      _NavItem('policies', Icons.alt_route, '分组'),
      _NavItem('downstreams', Icons.arrow_circle_down_outlined, '下游'),
      _NavItem('chat', Icons.chat_bubble_outline, '对话'),
      _NavItem('usage', Icons.insights_outlined, '用量'),
      _NavItem('logs', Icons.receipt_long_outlined, '日志'),
      _NavItem('settings', Icons.settings_outlined, '设置'),
    ];
    final current = items.firstWhere(
      (item) => item.id == _page,
      orElse: () => items.first,
    );
    return Scaffold(
      body: Row(
        children: [
          _sidebar(context.tokens, items, current.id),
          Expanded(
            child: Container(
              color: contentBg,
              child: SafeArea(
                child: PageEntrance(
                  trigger: current.id,
                  child: IndexedStack(
                    index: items.indexOf(current),
                    children: [
                      KeyedSubtree(
                        key: ValueKey('upstreams-${identityHashCode(client)}'),
                        child: UpstreamsPage(
                          client: client,
                          onOpenSettings: _openSettings,
                          onOpenRuntime: _openRuntime,
                          active: current.id == 'upstreams',
                          draftRegistry: _draftGuards,
                        ),
                      ),
                      KeyedSubtree(
                        key: ValueKey('policies-${identityHashCode(client)}'),
                        child: PoliciesPage(
                          client: client,
                          onOpenSettings: _openSettings,
                          active: current.id == 'policies',
                          draftRegistry: _draftGuards,
                          draftSeed: _policyDraftSeed,
                        ),
                      ),
                      KeyedSubtree(
                        key: ValueKey(
                          'downstreams-${identityHashCode(client)}',
                        ),
                        child: DownstreamsPage(
                          client: client,
                          onOpenSettings: _openSettings,
                          active: current.id == 'downstreams',
                          draftRegistry: _draftGuards,
                        ),
                      ),
                      KeyedSubtree(
                        key: ValueKey('chat-${identityHashCode(client)}'),
                        child: ChatPage(
                          client: client,
                          active: current.id == 'chat',
                          onOpenLog: _openLogs,
                        ),
                      ),
                      KeyedSubtree(
                        key: ValueKey('usage-${identityHashCode(client)}'),
                        child: UsagePage(
                          client: client,
                          onOpenSettings: _openSettings,
                          onOpenLogs: _openLogs,
                          active: current.id == 'usage',
                          seed: _runtimeSeed,
                          onApplyPolicyDraft: _openPolicyDraftSeed,
                        ),
                      ),
                      KeyedSubtree(
                        key: ValueKey('logs-${identityHashCode(client)}'),
                        child: LogsPage(
                          client: client,
                          onOpenSettings: _openSettings,
                          active: current.id == 'logs',
                        ),
                      ),
                      KeyedSubtree(
                        key: const ValueKey('settings'),
                        child: SettingsPage(
                          initial: settings,
                          client: client,
                          onSaved: _apply,
                          embedded: true,
                          clientFactory: widget.clientFactory,
                          draftRegistry: _draftGuards,
                          beforeSave: _confirmConnectionChange,
                        ),
                      ),
                    ],
                  ),
                ),
              ),
            ),
          ),
        ],
      ),
    );
  }

  Widget _sidebar(AppTokens t, List<_NavItem> items, String currentId) =>
      Container(
        width: 236,
        decoration: BoxDecoration(
          color: t.surface,
          border: Border(right: BorderSide(color: t.border)),
        ),
        padding: const EdgeInsets.fromLTRB(14, 20, 14, 14),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(10, 2, 10, 16),
              child: Row(
                children: [
                  ClipRRect(
                    borderRadius: BorderRadius.circular(10),
                    child: Image.asset(
                      'assets/logo.png',
                      width: 36,
                      height: 36,
                      fit: BoxFit.cover,
                    ),
                  ),
                  const SizedBox(width: 11),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          'ModelSurge Relay',
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(
                            fontSize: 15,
                            fontWeight: FontWeight.w700,
                            color: t.ink,
                          ),
                        ),
                        Text(
                          'Relay 配置中心 v$kAppVersion',
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(fontSize: 11, color: t.faint),
                        ),
                      ],
                    ),
                  ),
                ],
              ),
            ),
            Expanded(
              child: ListView(
                padding: EdgeInsets.zero,
                children: [
                  _sectionLabel('管理'),
                  for (final item in items.take(3))
                    _navItem(t, item, currentId == item.id),
                  const SizedBox(height: 10),
                  _sectionLabel('系统'),
                  for (final item in items.skip(3))
                    _navItem(t, item, currentId == item.id),
                ],
              ),
            ),
          ],
        ),
      );

  Widget _sectionLabel(String label) => Padding(
    padding: const EdgeInsets.fromLTRB(12, 14, 12, 8),
    child: Row(
      children: [
        Container(
          width: 3,
          height: 13,
          decoration: BoxDecoration(
            color: context.tokens.primary,
            borderRadius: BorderRadius.circular(2),
          ),
        ),
        const SizedBox(width: 7),
        Text(
          label,
          style: TextStyle(
            fontSize: 12.5,
            fontWeight: FontWeight.w700,
            letterSpacing: 1.5,
            color: context.tokens.ink,
          ),
        ),
        const SizedBox(width: 10),
        Expanded(child: Container(height: 1, color: context.tokens.border)),
      ],
    ),
  );

  Widget _navItem(AppTokens t, _NavItem item, bool selected) => Padding(
    padding: const EdgeInsets.symmetric(vertical: 1),
    child: InkWell(
      borderRadius: BorderRadius.circular(10),
      onTap: () => _onNav(item.id),
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
        decoration: BoxDecoration(
          color: selected ? t.primarySoft : Colors.transparent,
          borderRadius: BorderRadius.circular(10),
        ),
        child: Row(
          children: [
            Icon(item.icon, size: 17, color: selected ? t.primaryInk : t.faint),
            const SizedBox(width: 11),
            Text(
              item.label,
              style: TextStyle(
                fontSize: 13.5,
                fontWeight: selected ? FontWeight.w600 : FontWeight.w500,
                color: selected ? t.primaryInk : t.dim,
              ),
            ),
          ],
        ),
      ),
    ),
  );
}

class _NavItem {
  const _NavItem(this.id, this.icon, this.label);
  final String id;
  final IconData icon;
  final String label;
}
