import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:mst_admin/api_client.dart';
import 'package:mst_admin/pages/protocols_page.dart';
import 'package:mst_admin/pages/settings_page.dart';
import 'package:mst_admin/settings_store.dart';

import 'test_support.dart';

void main() {
  testWidgets('设置页密钥默认遮蔽、眼睛揭示，healthz 探测成功才保存', (tester) async {
    // 先清空树再换树，避免 pumpWidget 复用旧 State。
    await tester.pumpWidget(Container());
    var saved = false;
    Settings? savedSettings;
    ApiClient clientFactory(Settings settings) =>
        fakeClient((_) async => http.Response('{"status":"ok"}', 200));
    await pumpPage(
      tester,
      SettingsPage(
        key: const ValueKey('settings-smoke'),
        initial: Settings.empty,
        onSaved: (settings) async {
          saved = true;
          savedSettings = settings;
        },
        clientFactory: clientFactory,
      ),
    );

    TextField keyField() => tester.widget<TextField>(
      find.byKey(const Key('settings-admin-key-field')),
    );
    expect(keyField().obscureText, isTrue);
    await tester.tap(find.byTooltip('显示管理密钥'));
    await tester.pump();
    expect(keyField().obscureText, isFalse);

    await tester.enterText(
      find.byKey(const Key('settings-base-url-field')),
      'http://127.0.0.1:12348',
    );
    await tester.enterText(
      find.byKey(const Key('settings-admin-key-field')),
      'admin-secret',
    );
    await tester.tap(find.text('测试连接并保存'));
    await tester.pumpAndSettle();

    expect(saved, isTrue);
    expect(savedSettings?.baseUrl, 'http://127.0.0.1:12348');
    expect(savedSettings?.adminKey, 'admin-secret');
    expect(find.textContaining('连接成功'), findsOneWidget);
  });

  testWidgets('协议页展示方向矩阵，展开 Capabilities 后未声明能力灰标', (tester) async {
    await tester.pumpWidget(Container());
    final client = fakeClient(
      (_) async => http.Response(
        '{"protocols":['
        '{"name":"anthropic","inbound":true,"outbound":true,'
        '"caps":{"Thinking":true,"Tools":true,"TopK":false,"Seed":false}},'
        '{"name":"chat_completions","inbound":true,"outbound":true,'
        '"caps":{"Thinking":false,"Tools":true}},'
        '{"name":"responses","inbound":true,"outbound":true,'
        '"caps":{"Thinking":true,"Tools":true}},'
        '{"name":"gemini","inbound":true,"outbound":true,'
        '"caps":{"Thinking":true,"ToolCallSig":true}}'
        ']}',
        200,
      ),
    );
    await pumpPage(
      tester,
      ProtocolsPage(
        key: const ValueKey('protocols-smoke'),
        client: client,
        onOpenSettings: () {},
      ),
    );

    expect(find.byKey(const Key('protocols-direction-matrix')), findsOneWidget);
    final matrixWidth = tester
        .getSize(find.byKey(const Key('protocols-direction-matrix')))
        .width;
    expect(matrixWidth, greaterThan(1400));
    expect(
      tester
          .getSize(
            find.descendant(
              of: find.byKey(const Key('protocols-direction-matrix')),
              matching: find.byType(Table),
            ),
          )
          .width,
      matrixWidth - 2,
    );
    expect(find.text('Gemini GenerateContent'), findsAtLeastNWidgets(1));
    // 4 入 4 出：gemini 也已注册入站，四家入站列全打勾。
    expect(find.byTooltip('未注册入站'), findsNothing);
    expect(find.byTooltip('已注册入站'), findsNWidgets(4));

    // 折叠仅裁剪内容不卸载 child：芯片始终在树中，展开后段高度增大。
    final section = find.byKey(const Key('caps-section-anthropic'));
    final thinkingChip = find.byKey(const Key('cap-anthropic-Thinking'));
    expect(thinkingChip, findsOneWidget);
    final collapsedHeight = tester.getSize(section).height;
    await tester.tap(
      find.descendant(of: section, matching: find.byType(InkWell)).first,
    );
    await tester.pumpAndSettle();

    expect(tester.getSize(section).height, greaterThan(collapsedHeight));
    expect(
      find.descendant(of: section, matching: find.text('推理内容')),
      findsOneWidget,
    );
    expect(find.text('top_k · 未声明'), findsOneWidget);
    expect(find.text('seed · 未声明'), findsOneWidget);
  });
}
