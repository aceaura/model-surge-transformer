import 'dart:convert';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:mst_admin/api_client.dart';
import 'package:mst_admin/theme.dart';


/// utf8 安全的 JSON 响应：http.Response(String) 默认 latin1，中文 body 会抛
/// Invalid argument 并被 ApiClient 包成 Unreachable，测试必须走 bytes。
http.Response jsonResponse(Object? body, int status) => http.Response.bytes(
      utf8.encode(jsonEncode(body)),
      status,
      headers: {'content-type': 'application/json; charset=utf-8'},
    );

ApiClient fakeClient(
  Future<http.Response> Function(http.Request request) handler,
) => ApiClient(
  baseUrl: 'http://mst.test',
  adminKey: 'admin-secret',
  httpClient: MockClient(handler),
);

Future<void> pumpPage(WidgetTester tester, Widget child) async {
  tester.view.physicalSize = const Size(1500, 1000);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(
    MaterialApp(theme: buildAppTheme(), home: Scaffold(body: child)),
  );
  await tester.pumpAndSettle();
}

Map<String, dynamic> protocolJson({
  String name = 'anthropic',
  bool inbound = true,
  bool outbound = true,
  Map<String, dynamic>? caps,
}) => {
  'name': name,
  'inbound': inbound,
  'outbound': outbound,
  'caps':
      caps ??
      const {
        'Thinking': true,
        'ThinkingSig': true,
        'Tools': true,
        'Images': true,
        'TopK': false,
        'Seed': false,
      },
};

Map<String, dynamic> diagnosticJson({
  String code = 'thinking_sig_dropped',
  String severity = 'loss',
  String stage = 'encode_request',
  String path = 'messages[0].thinking',
  String from = 'anthropic',
  String to = 'chat_completions',
  String action = 'dropped',
  String reason = '目标协议无推理签名槽位',
  int itemCount = 1,
}) => {
  'code': code,
  'severity': severity,
  'stage': stage,
  'path': path,
  'from': from,
  'to': to,
  'action': action,
  'reason': reason,
  'item_count': itemCount,
};

Map<String, dynamic> dryRunJson({
  String id = 'dr1',
  Map<String, dynamic>? ir,
  Map<String, dynamic>? wire,
  List<Map<String, dynamic>>? diagnostics,
  List<dynamic>? events,
  Map<String, dynamic>? aggregate,
}) => {
  'id': id,
  'ir':
      ir ??
      const {
        'model': 'claude-sonnet-4-5',
        'messages': [
          {
            'role': 'user',
            'blocks': [
              {'type': 'text', 'text': '你好'},
            ],
          },
        ],
      },
  'wire':
      wire ??
      const {
        'model': 'gpt-5',
        'messages': [
          {'role': 'user', 'content': '你好'},
        ],
      },
  'diagnostics': diagnostics ?? [diagnosticJson()],
  'events': ?events,
  'aggregate': ?aggregate,
};

Map<String, dynamic> aggJson({
  String code = 'thinking_sig_dropped',
  String severity = 'loss',
  String action = 'dropped',
  String from = 'anthropic',
  String to = 'chat_completions',
  int count = 3,
  int itemCount = 5,
}) => {
  'code': code,
  'severity': severity,
  'action': action,
  'from': from,
  'to': to,
  'count': count,
  'item_count': itemCount,
};

Map<String, dynamic> eventJson({
  int id = 7,
  String source = 'dryrun',
  String code = 'thinking_sig_dropped',
  String severity = 'loss',
  String createdAt = '2026-11-28T08:00:00Z',
}) => {
  'id': id,
  'source': source,
  'code': code,
  'severity': severity,
  'stage': 'encode_request',
  'path': 'messages[0].thinking',
  'from': 'anthropic',
  'to': 'chat_completions',
  'action': 'dropped',
  'reason': '目标协议无推理签名槽位',
  'item_count': 1,
  'created_at': createdAt,
};

Map<String, dynamic> matrixResultJson({
  String kind = 'request',
  int passed = 10,
  int failed = 1,
  int skipped = 2,
  int durationMs = 42,
  List<Map<String, dynamic>>? detail,
}) => {
  'kind': kind,
  'passed': passed,
  'failed': failed,
  'skipped': skipped,
  'detail':
      detail ??
      const [
        {'name': 'anthropic->chat_completions/base', 'ok': true},
        {
          'name': 'anthropic->gemini/tools',
          'ok': false,
          'message': 'wire not json',
        },
      ],
  'duration_ms': durationMs,
};

Map<String, dynamic> matrixRunJson({
  String id = 'mr1',
  String kind = 'request',
  String createdAt = '2026-11-28T08:00:00Z',
}) => {'id': id, ...matrixResultJson(kind: kind), 'created_at': createdAt};

Map<String, dynamic> runtimeJson({
  String version = '0.1.0',
  int uptimeSeconds = 3661,
  int diagnostics = 12,
  int dryRuns = 4,
  int matrixRuns = 2,
  int droppedDiags = 0,
}) => {
  'version': version,
  'uptime_seconds': uptimeSeconds,
  'stats': {
    'diagnostics': diagnostics,
    'dry_runs': dryRuns,
    'matrix_runs': matrixRuns,
  },
  'dropped_diags': droppedDiags,
  'kinds': const ['request', 'shape', 'stream', 'clone'],
};