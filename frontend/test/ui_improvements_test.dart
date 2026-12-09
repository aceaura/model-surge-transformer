import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mst_admin/main.dart';
import 'package:mst_admin/pages/diagnostics_page.dart';
import 'package:mst_admin/pages/dry_run_page.dart';
import 'package:mst_admin/pages/matrix_page.dart';
import 'package:mst_admin/pages/settings_page.dart';
import 'package:mst_admin/settings_store.dart';
import 'package:mst_admin/theme.dart';
import 'package:mst_admin/ui/json_field.dart';

import 'test_support.dart';

void main() {
  testWidgets('JSON body 工具条可格式化并重置到初始样本', (tester) async {
    final controller = TextEditingController(
      text: '{"model":"gpt-5","messages":[]}',
    );
    addTearDown(controller.dispose);
    await pumpPage(
      tester,
      JsonField(
        label: '测试 body',
        helper: '格式化与重置',
        controller: controller,
        showToolbar: true,
        onValidityChanged: (_) {},
      ),
    );

    await tester.tap(find.text('格式化'));
    await tester.pump();
    expect(controller.text, '{\n  "model": "gpt-5",\n  "messages": []\n}');

    await tester.enterText(find.byType(TextField), '{"changed":true}');
    await tester.pump();
    await tester.tap(find.text('重置'));
    await tester.pump();
    expect(controller.text, '{"model":"gpt-5","messages":[]}');
  });

  testWidgets('管理密钥可清空，清空后恢复遮蔽且移除清除按钮', (tester) async {
    await pumpPage(
      tester,
      SettingsPage(
        initial: const Settings(
          baseUrl: 'http://127.0.0.1:12348',
          adminKey: 'admin-secret',
        ),
        onSaved: (_) async {},
      ),
    );

    TextField field() => tester.widget<TextField>(
      find.byKey(const Key('settings-admin-key-field')),
    );
    expect(field().obscureText, isTrue);
    await tester.tap(find.byTooltip('显示管理密钥'));
    await tester.pump();
    expect(field().obscureText, isFalse);

    await tester.tap(find.byKey(const Key('settings-clear-admin-key')));
    await tester.pump();
    expect(field().controller?.text, isEmpty);
    expect(field().obscureText, isTrue);
    expect(find.byKey(const Key('settings-clear-admin-key')), findsNothing);
  });

  testWidgets('矩阵运行前空态可直接运行当前子集', (tester) async {
    final client = fakeClient((request) async {
      if (request.url.path == '/admin/matrix/run') {
        return jsonResponse(matrixResultJson(failed: 0), 200);
      }
      return jsonResponse({'runs': const []}, 200);
    });
    await pumpPage(tester, MatrixPage(client: client, onOpenSettings: () {}));

    expect(find.byKey(const Key('matrix-empty')), findsOneWidget);
    expect(find.text('运行请求矩阵'), findsOneWidget);
    await tester.tap(find.byKey(const Key('matrix-empty-run')));
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('matrix-result')), findsOneWidget);
    expect(find.byKey(const Key('matrix-empty')), findsNothing);
  });

  testWidgets('诊断 Code 使用保留下拉并在应用后发送所选值', (tester) async {
    final requested = <Uri>[];
    final client = fakeClient((request) async {
      requested.add(request.url);
      if (request.url.path == '/admin/diagnostics/events') {
        return jsonResponse({
          'events': [eventJson(code: 'dropped:cache_control')],
        }, 200);
      }
      return jsonResponse({
        'aggregate': [
          aggJson(code: 'dropped:cache_control'),
          aggJson(code: 'rewritten:stop', action: 'rewritten', count: 1),
        ],
      }, 200);
    });
    await pumpPage(
      tester,
      DiagnosticsPage(client: client, onOpenSettings: () {}),
    );

    await tester.tap(find.byKey(const Key('diagnostics-code-filter')));
    await tester.pumpAndSettle();
    expect(find.text('全部 Code'), findsNWidgets(2));
    await tester.tap(find.text('rewritten:stop'));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('diagnostics-apply')));
    await tester.pumpAndSettle();

    expect(
      requested.any(
        (uri) =>
            uri.path == '/admin/diagnostics' &&
            uri.queryParameters['code'] == 'rewritten:stop',
      ),
      isTrue,
    );
  });

  testWidgets('Dry-run 五页签在 1189px 下完整可达且无布局溢出', (tester) async {
    final client = fakeClient((_) async => jsonResponse(dryRunJson(), 200));
    await pumpPage(tester, DryRunPage(client: client, onOpenSettings: () {}));
    await tester.tap(find.byKey(const Key('dry-run-run')));
    await tester.pumpAndSettle();

    tester.view.physicalSize = const Size(1189, 760);
    await tester.pump();
    expect(find.byKey(const Key('dry-run-result')), findsOneWidget);
    for (final label in ['IR', 'Wire', '事件', '诊断', '聚合']) {
      expect(find.text(label), findsOneWidget);
    }
    final tabs = tester.getRect(find.byType(TabBar));
    expect(
      tester.getRect(find.text('聚合')).right,
      lessThanOrEqualTo(tabs.right),
    );
    expect(tester.takeException(), isNull);
  });

  testWidgets('侧栏品牌使用完整两行字标而非省略文本', (tester) async {
    tester.view.physicalSize = const Size(1180, 760);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(
      MaterialApp(
        theme: buildAppTheme(),
        home: AdminShell(
          store: _MemorySettingsStore(),
          clientFactory: (_) => fakeClient(
            (_) async => jsonResponse({
              'protocols': [protocolJson()],
            }, 200),
          ),
        ),
      ),
    );
    await tester.pumpAndSettle();

    final brand = tester.widget<Text>(find.text('ModelSurge\nTransformer'));
    expect(brand.maxLines, 2);
    expect(brand.overflow, isNull);
    expect(find.byTooltip('ModelSurge Transformer'), findsOneWidget);
  });

  test('浅色辅助文字与输入帮助文字达到可读对比度', () {
    final tokens = AppTokens.light;
    final contrast =
        (tokens.surface.computeLuminance() + .05) /
        (tokens.faint.computeLuminance() + .05);
    expect(contrast, greaterThanOrEqualTo(4.5));

    final theme = buildAppTheme();
    expect(theme.inputDecorationTheme.helperStyle?.fontSize, 12);
    expect(theme.inputDecorationTheme.helperStyle?.color, tokens.dim);
  });
}

class _MemorySettingsStore extends SettingsStore {
  @override
  Future<Settings> load() async =>
      const Settings(baseUrl: 'http://mst.test', adminKey: 'admin-secret');

  @override
  Future<void> save(Settings settings) async {}
}
