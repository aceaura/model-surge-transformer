import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:mst_admin/api_client.dart';

import 'test_support.dart';

void main() {
  test('管理请求统一注入 X-Admin-Key，healthz 无鉴权', () async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      if (request.url.path == '/healthz') {
        return http.Response('{"status":"ok"}', 200);
      }
      return jsonResponse({
          'protocols': [protocolJson()],
        },
        200,
      );
    });

    expect(await client.healthz(), 'ok');
    final protocols = await client.listProtocols();

    expect(protocols.single.name, 'anthropic');
    expect(requests[0].url.path, '/healthz');
    expect(requests[0].headers.containsKey('X-Admin-Key'), isFalse);
    expect(requests[1].headers['X-Admin-Key'], 'admin-secret');
    expect(requests[1].headers['Content-Type'], 'application/json');
  });

  test('401 映射 UnauthorizedException，传输失败映射 UnreachableException', () async {
    final unauthorized = fakeClient((_) async => http.Response('{}', 401));
    expect(unauthorized.listProtocols(), throwsA(isA<UnauthorizedException>()));

    final unreachable = ApiClient(
      baseUrl: 'http://mst.test',
      adminKey: 'k',
      httpClient: MockClient((_) async => throw http.ClientException('offline')),
    );
    expect(
      unreachable.listProtocols(),
      throwsA(isA<UnreachableException>()),
    );
  });

  test('dryrun 200 解码完整结果，可选字段按需提交', () async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      return jsonResponse(
          dryRunJson(
            events: const [
              {'type': 'message_start'},
            ],
            aggregate: const {'role': 'assistant', 'stop_reason': 'end_turn'},
          ),
        
        200,
      );
    });

    final result = await client.dryRun(
      inbound: 'anthropic',
      body: const {'messages': []},
      outbound: 'chat_completions',
      nativeModel: 'gpt-5',
      strict: true,
      defaults: const {'temperature': 0.2},
      overrides: const {'top_p': 0.9},
      upstreamBody: const {'choices': []},
      upstreamSse: 'data: {"type":"message_start"}\n\n',
    );

    final sent = jsonDecode(requests.single.body) as Map<String, dynamic>;
    expect(requests.single.url.path, '/admin/dryrun');
    expect(sent, {
      'inbound': 'anthropic',
      'body': {'messages': []},
      'outbound': 'chat_completions',
      'native_model': 'gpt-5',
      'strict': true,
      'defaults': {'temperature': 0.2},
      'overrides': {'top_p': 0.9},
      'upstream_body': {'choices': []},
      'upstream_sse': 'data: {"type":"message_start"}\n\n',
    });
    expect(result.id, 'dr1');
    expect(result.ir?['model'], 'claude-sonnet-4-5');
    expect(result.wire?['model'], 'gpt-5');
    expect(result.diagnostics.single.code, 'thinking_sig_dropped');
    expect(result.events, hasLength(1));
    expect(result.aggregate?['stop_reason'], 'end_turn');

    await client.dryRun(
      inbound: 'anthropic',
      body: const {'messages': []},
      outbound: 'gemini',
      nativeModel: 'gemini-3-pro',
      strict: false,
    );
    final minimal = jsonDecode(requests.last.body) as Map<String, dynamic>;
    expect(minimal.containsKey('defaults'), isFalse);
    expect(minimal.containsKey('overrides'), isFalse);
    expect(minimal.containsKey('upstream_body'), isFalse);
    expect(minimal.containsKey('upstream_sse'), isFalse);
  });

  test('strict_rejected 400 解码为带诊断列表的 StrictRejectedException', () async {
    final client = fakeClient(
      (_) async => jsonResponse({
          'error': 'strict_rejected',
          'diagnostics': [
            diagnosticJson(),
            diagnosticJson(code: 'tool_strict_dropped', action: 'dropped'),
          ],
        },
        400,
      ),
    );
    expect(
      client.dryRun(
        inbound: 'anthropic',
        body: const {'messages': []},
        outbound: 'gemini',
        nativeModel: 'gemini-3-pro',
        strict: true,
      ),
      throwsA(
        isA<StrictRejectedException>()
            .having((e) => e.diagnostics, 'diagnostics', hasLength(2))
            .having(
              (e) => e.diagnostics.first.code,
              'first code',
              'thinking_sig_dropped',
            ),
      ),
    );
  });

  test('413 超预算与扁平 apperr 形状映射 ValidationException', () async {
    final tooLarge = fakeClient(
      (_) async => jsonResponse({
          'code': 'body_too_large_or_invalid',
          'message': 'http: request body too large',
        },
        413,
      ),
    );
    expect(
      tooLarge.dryRun(
        inbound: 'anthropic',
        body: const {'messages': []},
        outbound: 'chat_completions',
        nativeModel: 'gpt-5',
        strict: false,
      ),
      throwsA(
        isA<ValidationException>()
            .having((e) => e.code, 'code', 'body_too_large_or_invalid')
            .having((e) => e.status, 'status', 413),
      ),
    );

    final bad = fakeClient((_) async => http.Response('oops', 503));
    expect(
      bad.listProtocols(),
      throwsA(
        isA<ValidationException>().having((e) => e.retryable, 'retryable', isTrue),
      ),
    );
  });

  test('诊断聚合与明细按过滤编码查询参数并分页', () async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      if (request.url.path == '/admin/diagnostics') {
        return jsonResponse({
            'aggregate': [aggJson()],
          },
          200,
        );
      }
      return jsonResponse({
          'events': [eventJson()],
        },
        200,
      );
    });

    final aggregate = await client.diagnostics(
      code: 'thinking_sig_dropped',
      from: 'anthropic',
      to: 'chat_completions',
      action: 'dropped',
    );
    final events = await client.diagnosticEvents(
      code: 'thinking_sig_dropped',
      limit: 50,
      offset: 50,
    );

    expect(aggregate.single.count, 3);
    expect(events.single.id, 7);
    expect(requests[0].url.queryParameters, {
      'code': 'thinking_sig_dropped',
      'from': 'anthropic',
      'to': 'chat_completions',
      'action': 'dropped',
    });
    expect(requests[1].url.path, '/admin/diagnostics/events');
    expect(requests[1].url.queryParameters, {
      'code': 'thinking_sig_dropped',
      'limit': '50',
      'offset': '50',
    });
  });

  test('矩阵运行提交 kind，历史与 runtime 解码', () async {
    final requests = <http.Request>[];
    final client = fakeClient((request) async {
      requests.add(request);
      return switch (request.url.path) {
        '/admin/matrix/run' => jsonResponse(matrixResultJson(),
          200,
        ),
        '/admin/matrix/runs' => jsonResponse({
            'runs': [matrixRunJson()],
          },
          200,
        ),
        _ => jsonResponse(runtimeJson(), 200),
      };
    });

    final result = await client.runMatrix('shape');
    final runs = await client.listMatrixRuns();
    final runtime = await client.runtime();

    expect(jsonDecode(requests[0].body), {'kind': 'shape'});
    expect(result.passed, 10);
    expect(result.failed, 1);
    expect(result.skipped, 2);
    expect(result.detail.last.ok, isFalse);
    expect(runs.single.id, 'mr1');
    expect(runs.single.createdAt, isNotNull);
    expect(runtime.version, '0.1.0');
    expect(runtime.stats.dryRuns, 4);
    expect(runtime.kinds, contains('clone'));
  });

  test('集合响应中的 null 列表统一返回空列表', () async {
    final client = fakeClient((request) async {
      final key = switch (request.url.path) {
        '/admin/protocols' => 'protocols',
        '/admin/diagnostics' => 'aggregate',
        '/admin/diagnostics/events' => 'events',
        '/admin/matrix/runs' => 'runs',
        _ => throw StateError('unexpected path'),
      };
      return jsonResponse({key: null}, 200);
    });

    expect(await client.listProtocols(), isEmpty);
    expect(await client.diagnostics(), isEmpty);
    expect(await client.diagnosticEvents(), isEmpty);
    expect(await client.listMatrixRuns(), isEmpty);
  });
}