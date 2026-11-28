import 'package:flutter/material.dart';
import 'package:window_manager/window_manager.dart';

import 'api_client.dart';
import 'models.dart';
import 'pages/downstreams_page.dart';
import 'pages/groups_page.dart';
import 'pages/runtime_page.dart';
import 'pages/settings_page.dart';
import 'pages/upstreams_page.dart';
import 'settings_store.dart';
import 'theme.dart';
import 'ui/draft_guard.dart';
import 'ui/page_entrance.dart';

const kAppVersion = '1.0.0';

Future<void> main() async {
  WidgetsFlutterBinding.ensureInitialized();
  await windowManager.ensureInitialized();
  await windowManager.waitUntilReadyToShow(
    const WindowOptions(
      size: Size(1360, 860),
      minimumSize: Size(1080, 700),
      title: 'ModelSurge Relay 管理端',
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
    title: 'ModelSurge Relay 管理端',
    debugShowCheckedModeBanner: false,
    theme: buildAppTheme(),
    darkTheme: buildAppDarkTheme(),
    home: const AdminShell(),
  );
}

/// 独立 Relay 五页外壳；连接变更后关闭旧 client 并强制重建页面。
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
    setState(() => _page = 'runtime');
  }

  Future<bool> _confirmConnectionChange() async {
    if (!await _draftGuards.confirmLeave('upstreams', '更换连接')) return false;
    if (!await _draftGuards.confirmLeave('groups', '更换连接')) return false;
    return _draftGuards.confirmLeave('downstreams', '更换连接');
  }

  @override
  void dispose() {
    _runtimeSeed.dispose();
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
        dismissible: false,
        clientFactory: widget.clientFactory,
      );
    }

    final client = _client!;
    final contentBg = Theme.of(context).brightness == Brightness.light
        ? Colors.white
        : context.tokens.bg;
    final items = [
      _NavItem('upstreams', Icons.hub_outlined, '上游管理'),
      _NavItem('groups', Icons.layers_outlined, '组管理'),
      _NavItem('downstreams', Icons.public_outlined, '下游管理'),
      _NavItem('runtime', Icons.monitor_heart_outlined, '运行态'),
      _NavItem('settings', Icons.settings_outlined, '连接设置'),
    ];
    final current = items.firstWhere(
      (item) => item.id == _page,
      orElse: () => items.first,
    );
    return Scaffold(
      body: Row(
        children: [
          _sidebar(context.tokens, items, current.id, settings),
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
                        key: ValueKey('groups-${identityHashCode(client)}'),
                        child: GroupsPage(
                          client: client,
                          onOpenSettings: _openSettings,
                          active: current.id == 'groups',
                          draftRegistry: _draftGuards,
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
                        key: ValueKey('runtime-${identityHashCode(client)}'),
                        child: RuntimePage(
                          client: client,
                          onOpenSettings: _openSettings,
                          active: current.id == 'runtime',
                          seed: _runtimeSeed,
                        ),
                      ),
                      KeyedSubtree(
                        key: const ValueKey('settings'),
                        child: SettingsPage(
                          initial: settings,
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

  Widget _sidebar(
    AppTokens t,
    List<_NavItem> items,
    String currentId,
    Settings settings,
  ) => Container(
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
          padding: const EdgeInsets.fromLTRB(10, 2, 10, 22),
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
                      '独立网关 v$kAppVersion',
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(fontSize: 11, color: t.faint),
                    ),
                  ],
                ),
              ),
            ],
          ),
        ),
        _sectionLabel('网关'),
        for (final item in items.take(4))
          _navItem(t, item, currentId == item.id),
        _sectionLabel('系统'),
        _navItem(t, items.last, currentId == items.last.id),
        const Spacer(),
        InkWell(
          borderRadius: BorderRadius.circular(10),
          onTap: _openSettings,
          child: Container(
            width: double.infinity,
            padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 11),
            decoration: BoxDecoration(
              color: t.bg,
              borderRadius: BorderRadius.circular(10),
              border: Border.all(color: t.border),
            ),
            child: Row(
              children: [
                Icon(Icons.dns_outlined, size: 16, color: t.faint),
                const SizedBox(width: 9),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        settings.baseUrl,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(
                          fontSize: 12,
                          fontWeight: FontWeight.w600,
                          color: t.ink,
                        ),
                      ),
                      Text(
                        'key ${mask(settings.adminKey)}',
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(fontSize: 11, color: t.faint),
                      ),
                    ],
                  ),
                ),
              ],
            ),
          ),
        ),
      ],
    ),
  );

  Widget _sectionLabel(String label) => Padding(
    padding: const EdgeInsets.fromLTRB(12, 10, 12, 8),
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
