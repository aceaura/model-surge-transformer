/// Transformer 管理面的唯一 HTTP 出口；不记录请求头、密钥或请求体。
library;

import 'dart:convert';

import 'package:http/http.dart' as http;

import 'models.dart';

sealed class ApiException implements Exception {
  const ApiException(this.message);
  final String message;
  @override
  String toString() => message;
}

class UnreachableException extends ApiException {
  const UnreachableException(this.baseUrl, super.message);
  final String baseUrl;
}

class UnauthorizedException extends ApiException {
  const UnauthorizedException() : super('管理密钥无效');
}

class ValidationException extends ApiException {
  const ValidationException(
    this.code,
    super.message,
    this.status, {
    this.field,
    this.retryable = false,
  });

  final String code;
  final int status;
  final String? field;
  final bool retryable;
}

/// dry-run 的 Strict 拒绝（400 {error:"strict_rejected",diagnostics:[...]}）。
/// 携带内核诊断列表，页面据此展示错误带而非空结果。
class StrictRejectedException extends ApiException {
  const StrictRejectedException(this.diagnostics)
    : super('Strict 模式拒绝：目标协议无法无损表达该请求');
  final List<Diagnostic> diagnostics;
}

class ApiClient {
  ApiClient({
    required this.baseUrl,
    required this.adminKey,
    http.Client? httpClient,
  }) : _http = httpClient ?? http.Client();

  final String baseUrl;
  final String adminKey;
  final http.Client _http;

  static const _timeout = Duration(seconds: 15);

  /// 矩阵同步运行受服务端 MST_MATRIX_TIMEOUT（默认 120s）预算约束，
  /// 客户端超时留出余量，避免把仍在执行的运行误判为不可达。
  static const _matrixTimeout = Duration(seconds: 150);

  Map<String, String> get _headers => {
    'X-Admin-Key': adminKey,
    'Content-Type': 'application/json',
  };

  Uri _uri(String path, [Map<String, String> query = const {}]) {
    final root = baseUrl.endsWith('/')
        ? baseUrl.substring(0, baseUrl.length - 1)
        : baseUrl;
    final uri = Uri.parse('$root$path');
    return query.isEmpty ? uri : uri.replace(queryParameters: query);
  }

  Future<Map<String, dynamic>> _send(
    String method,
    String path, {
    Map<String, dynamic>? body,
    Map<String, String> query = const {},
    Duration timeout = _timeout,
    bool authenticated = true,
  }) async {
    final request = http.Request(method, _uri(path, query));
    request.headers.addAll(
      authenticated ? _headers : const {'Content-Type': 'application/json'},
    );
    if (body != null) request.body = jsonEncode(body);

    http.Response response;
    try {
      final streamed = await _http.send(request).timeout(timeout);
      response = await http.Response.fromStream(streamed);
    } catch (_) {
      throw UnreachableException(baseUrl, '无法连接服务：$baseUrl');
    }

    if (response.statusCode == 401) throw const UnauthorizedException();
    if (response.statusCode == 204) return const {};
    if (response.statusCode >= 200 && response.statusCode < 300) {
      if (response.body.isEmpty) return const {};
      return jsonDecode(response.body) as Map<String, dynamic>;
    }
    throw _errorOf(response);
  }

  /// 管理面错误形状为扁平 {code,message,request_id}；dry-run 的 Strict 拒绝
  /// 是特例 {error:"strict_rejected",diagnostics:[...]}。
  ApiException _errorOf(http.Response response) {
    try {
      final decoded = jsonDecode(response.body) as Map<String, dynamic>;
      if (decoded['error'] == 'strict_rejected') {
        return StrictRejectedException(
          (decoded['diagnostics'] as List<dynamic>? ?? const [])
              .whereType<Map<String, dynamic>>()
              .map(Diagnostic.fromJson)
              .toList(),
        );
      }
      return ValidationException(
        decoded['code'] as String? ?? 'unknown',
        decoded['message'] as String? ?? '请求失败',
        response.statusCode,
        retryable: response.statusCode >= 500,
      );
    } catch (_) {
      return ValidationException(
        'unknown',
        '请求失败（HTTP ${response.statusCode}）',
        response.statusCode,
        retryable: response.statusCode >= 500,
      );
    }
  }

  /// /healthz 无鉴权存活探测，设置页连接测试用。
  Future<String> healthz() async {
    final body = await _send('GET', '/healthz', authenticated: false);
    return body['status'] as String? ?? '';
  }

  Future<List<ProtocolInfo>> listProtocols() async {
    final body = await _send('GET', '/admin/protocols');
    return (body['protocols'] as List<dynamic>? ?? const [])
        .whereType<Map<String, dynamic>>()
        .map(ProtocolInfo.fromJson)
        .toList();
  }

  /// 转换预览：全程不发起上游 HTTP。upstreamBody/upstreamSSE 可选，
  /// 提供时服务端额外产出 events 与 aggregate。
  Future<DryRunResult> dryRun({
    required String inbound,
    required Map<String, dynamic> body,
    required String outbound,
    required String nativeModel,
    required bool strict,
    Map<String, dynamic>? defaults,
    Map<String, dynamic>? overrides,
    Map<String, dynamic>? upstreamBody,
    String? upstreamSse,
  }) async {
    final response = await _send(
      'POST',
      '/admin/dryrun',
      body: {
        'inbound': inbound,
        'body': body,
        'outbound': outbound,
        'native_model': nativeModel,
        'strict': strict,
        if (defaults != null && defaults.isNotEmpty) 'defaults': defaults,
        if (overrides != null && overrides.isNotEmpty) 'overrides': overrides,
        if (upstreamBody != null && upstreamBody.isNotEmpty)
          'upstream_body': upstreamBody,
        if (upstreamSse != null && upstreamSse.isNotEmpty)
          'upstream_sse': upstreamSse,
      },
    );
    return DryRunResult.fromJson(response);
  }

  Map<String, String> _filterQuery({
    String code = '',
    String from = '',
    String to = '',
    String action = '',
    DateTime? since,
    int? limit,
    int? offset,
  }) => {
    if (code.isNotEmpty) 'code': code,
    if (from.isNotEmpty) 'from': from,
    if (to.isNotEmpty) 'to': to,
    if (action.isNotEmpty) 'action': action,
    if (since != null) 'since': since.toUtc().toIso8601String(),
    if (limit != null) 'limit': '$limit',
    if (offset != null) 'offset': '$offset',
  };

  Future<List<DiagAgg>> diagnostics({
    String code = '',
    String from = '',
    String to = '',
    String action = '',
    DateTime? since,
    int? limit,
    int? offset,
  }) async {
    final body = await _send(
      'GET',
      '/admin/diagnostics',
      query: _filterQuery(
        code: code,
        from: from,
        to: to,
        action: action,
        since: since,
        limit: limit,
        offset: offset,
      ),
    );
    return (body['aggregate'] as List<dynamic>? ?? const [])
        .whereType<Map<String, dynamic>>()
        .map(DiagAgg.fromJson)
        .toList();
  }

  Future<List<DiagEvent>> diagnosticEvents({
    String code = '',
    String from = '',
    String to = '',
    String action = '',
    DateTime? since,
    int? limit,
    int? offset,
  }) async {
    final body = await _send(
      'GET',
      '/admin/diagnostics/events',
      query: _filterQuery(
        code: code,
        from: from,
        to: to,
        action: action,
        since: since,
        limit: limit,
        offset: offset,
      ),
    );
    return (body['events'] as List<dynamic>? ?? const [])
        .whereType<Map<String, dynamic>>()
        .map(DiagEvent.fromJson)
        .toList();
  }

  Future<MatrixRunResult> runMatrix(String kind) async {
    final body = await _send(
      'POST',
      '/admin/matrix/run',
      body: {'kind': kind},
      timeout: _matrixTimeout,
    );
    return MatrixRunResult.fromJson(body);
  }

  Future<List<MatrixRunRecord>> listMatrixRuns() async {
    final body = await _send('GET', '/admin/matrix/runs');
    return (body['runs'] as List<dynamic>? ?? const [])
        .whereType<Map<String, dynamic>>()
        .map(MatrixRunRecord.fromJson)
        .toList();
  }

  Future<RuntimeInfo> runtime() async {
    final body = await _send('GET', '/admin/runtime');
    return RuntimeInfo.fromJson(body);
  }

  void close() => _http.close();
}