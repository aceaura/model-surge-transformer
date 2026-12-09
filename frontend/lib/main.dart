import 'package:flutter/material.dart';
import 'package:window_manager/window_manager.dart';

import 'api_client.dart';
import 'pages/diagnostics_page.dart';
import 'pages/dry_run_page.dart';
import 'pages/matrix_page.dart';
import 'pages/protocols_page.dart';
import 'pages/runtime_page.dart';
import 'pages/settings_page.dart';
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
      size: Size(1180, 760),
      minimumSize: Size(900, 600),
      title: 'ModelSurge Transformer 管理端',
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
    title: 'ModelSurge Transformer 管理端',
    debugShowCheckedModeBanner: false,
    theme: buildAppTheme(),
    darkTheme: buildAppDarkTheme(),
    home: const AdminShell(),
  );
}

/// Transformer 管理外壳：管理区四页、系统区两页；连接变更后关闭旧 client
/// 并强制重建页面（镜像 relay 的 KeyedSubtree + identityHashCode 形态）。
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
  String _page = 'protocols';
  final DraftGuardRegistry _draftGuards = DraftGuardRegistry();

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

  Future<bool> _confirmConnectionChange() =>
      _draftGuards.confirmLeave('dryrun', '更换连接');

  @override
  void dispose() {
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
      _NavItem('protocols', Icons.hub_outlined, '协议矩阵'),
      _NavItem('dryrun', Icons.science_outlined, 'Dry-run 预览'),
      _NavItem('diagnostics', Icons.report_gmailerrorred_outlined, '诊断'),
      _NavItem('matrix', Icons.grid_on_outlined, '矩阵运行'),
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
                        key: ValueKey('protocols-${identityHashCode(client)}'),
                        child: ProtocolsPage(
                          client: client,
                          onOpenSettings: _openSettings,
                          active: current.id == 'protocols',
                        ),
                      ),
                      KeyedSubtree(
                        key: ValueKey('dryrun-${identityHashCode(client)}'),
                        child: DryRunPage(
                          client: client,
                          onOpenSettings: _openSettings,
                          active: current.id == 'dryrun',
                          draftRegistry: _draftGuards,
                        ),
                      ),
                      KeyedSubtree(
                        key: ValueKey(
                          'diagnostics-${identityHashCode(client)}',
                        ),
                        child: DiagnosticsPage(
                          client: client,
                          onOpenSettings: _openSettings,
                          active: current.id == 'diagnostics',
                        ),
                      ),
                      KeyedSubtree(
                        key: ValueKey('matrix-${identityHashCode(client)}'),
                        child: MatrixPage(
                          client: client,
                          onOpenSettings: _openSettings,
                          active: current.id == 'matrix',
                        ),
                      ),
                      KeyedSubtree(
                        key: ValueKey('runtime-${identityHashCode(client)}'),
                        child: RuntimePage(
                          client: client,
                          onOpenSettings: _openSettings,
                          active: current.id == 'runtime',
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
                        Tooltip(
                          message: 'ModelSurge Transformer',
                          child: Text(
                            'ModelSurge\nTransformer',
                            maxLines: 2,
                            style: TextStyle(
                              fontSize: 14.5,
                              height: 1.12,
                              fontWeight: FontWeight.w700,
                              color: t.ink,
                            ),
                          ),
                        ),
                        const SizedBox(height: 3),
                        Text(
                          '协议转换服务 v$kAppVersion',
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(fontSize: 11.5, color: t.dim),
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
                  for (final item in items.take(4))
                    _navItem(t, item, currentId == item.id),
                  const SizedBox(height: 10),
                  _sectionLabel('系统'),
                  for (final item in items.skip(4))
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
