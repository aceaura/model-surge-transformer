/// Transformer 管理 API 的 JSON 模型。IR / wire / events / aggregate 属于内核
/// 产物，形状随协议演进，这里保留原始 JSON 供页面pretty展示，不做字段级建模。
library;

/// 四个协议名常量；自 2026-12-27 起四个协议均双向（4 入 4 出）。
const protocols = <String>[
  'anthropic',
  'chat_completions',
  'responses',
  'gemini',
];
const inboundProtocols = <String>[
  'anthropic',
  'chat_completions',
  'responses',
  'gemini',
];

String protocolLabel(String protocol) => switch (protocol) {
  'anthropic' => 'Anthropic Messages',
  'chat_completions' => 'OpenAI Chat Completions',
  'responses' => 'OpenAI Responses',
  'gemini' => 'Gemini GenerateContent',
  _ => protocol,
};

/// 矩阵运行的四个子集。
const matrixKinds = <String>['request', 'shape', 'stream', 'clone'];

String matrixKindLabel(String kind) => switch (kind) {
  'request' => '请求矩阵',
  'shape' => '形状矩阵',
  'stream' => '流式矩阵',
  'clone' => '克隆隔离',
  _ => kind,
};

/// 诊断动作类别的中文标签（与内核 codec.Action 对齐）。
String diagnosticActionLabel(String action) => switch (action) {
  'dropped' => '丢弃',
  'rewritten' => '改写',
  'truncated' => '截断',
  'synthesized' => '合成',
  'estimated' => '估算',
  'rejected' => '拒绝',
  'forwarded' => '透传',
  'filled' => '填充',
  _ => action,
};

/// Capabilities 键的中文标签；未知键回退原名，保证新增能力位仍可见。
const capabilityLabels = <String, String>{
  'Thinking': '推理内容',
  'ThinkingSig': '推理签名',
  'ToolCallSig': '工具调用签名',
  'Tools': '工具声明',
  'ToolResultTextOnly': '工具结果仅文本',
  'ToolResultError': '工具结果失败标记',
  'ToolInputObject': '工具参数对象槽',
  'ServerTools': '服务端工具',
  'ToolStrict': '工具 strict 槽',
  'Images': '图片',
  'CacheControl': '缓存断点',
  'TopK': 'top_k',
  'StopSequences': '停止序列',
  'Penalties': '惩罚参数',
  'Seed': 'seed',
  'Candidates': '候选数 n',
  'LogProbs': 'logprobs',
  'LogProbsViaTopN': 'top_logprobs 兼任开关',
  'ImageDetail': '图片 detail',
  'ImageFileRef': '图片文件引用',
  'ImageFilename': '图片文件名',
  'NativeFileRef': '文件引用槽',
  'NonImageMediaURL': '非图片媒体 URL',
  'LogitBias': 'logit_bias',
  'ServiceTier': '服务档位',
  'PromptCacheKey': '缓存路由键',
  'SafetyIdentifier': '滥用检测标识',
  'Moderation': '审核策略',
  'PromptCacheOptions': '缓存断点控制',
  'PromptCacheRetention': '缓存留存策略',
};

String capabilityLabel(String key) => capabilityLabels[key] ?? key;

DateTime? _time(Object? raw) {
  if (raw is! String || raw.isEmpty) return null;
  return DateTime.tryParse(raw);
}

int _int(Object? raw) => raw is num ? raw.toInt() : 0;
String _str(Object? raw) => raw is String ? raw : '';
bool _bool(Object? raw) => raw == true;

Map<String, dynamic> _object(Object? raw) {
  if (raw is! Map) return const {};
  return {
    for (final entry in raw.entries)
      if (entry.key is String) entry.key as String: entry.value,
  };
}

Map<String, dynamic>? _nullableObject(Object? raw) =>
    raw is Map ? _object(raw) : null;

List<Map<String, dynamic>> _maps(Object? raw) {
  if (raw is! List) return const [];
  return [
    for (final value in raw)
      if (value is Map<String, dynamic>) value,
  ];
}

List<String> _strings(Object? raw) {
  if (raw is! List) return const [];
  return [
    for (final value in raw)
      if (value is String) value,
  ];
}

/// 注册表方向矩阵 + 出站能力快照条目。caps 键为内核字段名（PascalCase），
/// 值为 bool；未声明（false）的能力由页面显式灰标。
class ProtocolInfo {
  const ProtocolInfo({
    required this.name,
    required this.inbound,
    required this.outbound,
    this.caps = const {},
  });

  final String name;
  final bool inbound;
  final bool outbound;
  final Map<String, bool> caps;

  factory ProtocolInfo.fromJson(Map<String, dynamic> json) => ProtocolInfo(
    name: _str(json['name']),
    inbound: _bool(json['inbound']),
    outbound: _bool(json['outbound']),
    caps: {
      for (final entry in _object(json['caps']).entries)
        if (entry.value is bool) entry.key: entry.value as bool,
    },
  );

  Map<String, dynamic> toJson() => {
    'name': name,
    'inbound': inbound,
    'outbound': outbound,
    'caps': caps,
  };
}

/// 结构化有损诊断（内核 codec.Diagnostic 的管理面投影）。
class Diagnostic {
  const Diagnostic({
    required this.code,
    required this.severity,
    required this.stage,
    this.path = '',
    this.from = '',
    this.to = '',
    this.action = '',
    this.reason = '',
    this.itemCount = 0,
  });

  final String code;
  final String severity;
  final String stage;
  final String path;
  final String from;
  final String to;
  final String action;
  final String reason;
  final int itemCount;

  bool get isLoss => severity == 'loss';

  factory Diagnostic.fromJson(Map<String, dynamic> json) => Diagnostic(
    code: _str(json['code']),
    severity: _str(json['severity']),
    stage: _str(json['stage']),
    path: _str(json['path']),
    from: _str(json['from']),
    to: _str(json['to']),
    action: _str(json['action']),
    reason: _str(json['reason']),
    itemCount: _int(json['item_count']),
  );

  Map<String, dynamic> toJson() => {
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
}

/// POST /admin/dryrun 的 200 响应。ir/wire/aggregate 保留原始 JSON 对象，
/// events 保留原始 JSON 数组；未提供上游响应时 events/aggregate 为 null。
class DryRunResult {
  const DryRunResult({
    required this.id,
    this.ir,
    this.wire,
    this.diagnostics = const [],
    this.events,
    this.aggregate,
  });

  final String id;
  final Map<String, dynamic>? ir;
  final Map<String, dynamic>? wire;
  final List<Diagnostic> diagnostics;
  final List<dynamic>? events;
  final Map<String, dynamic>? aggregate;

  factory DryRunResult.fromJson(Map<String, dynamic> json) => DryRunResult(
    id: _str(json['id']),
    ir: _nullableObject(json['ir']),
    wire: _nullableObject(json['wire']),
    diagnostics: _maps(json['diagnostics']).map(Diagnostic.fromJson).toList(),
    events: json['events'] is List ? json['events'] as List<dynamic> : null,
    aggregate: _nullableObject(json['aggregate']),
  );

  Map<String, dynamic> toJson() => {
    'id': id,
    'ir': ?ir,
    'wire': ?wire,
    'diagnostics': [for (final d in diagnostics) d.toJson()],
    'events': ?events,
    'aggregate': ?aggregate,
  };
}

/// GET /admin/diagnostics 的聚合行。
class DiagAgg {
  const DiagAgg({
    required this.code,
    required this.severity,
    required this.action,
    required this.from,
    required this.to,
    required this.count,
    this.itemCount = 0,
  });

  final String code;
  final String severity;
  final String action;
  final String from;
  final String to;
  final int count;
  final int itemCount;

  factory DiagAgg.fromJson(Map<String, dynamic> json) => DiagAgg(
    code: _str(json['code']),
    severity: _str(json['severity']),
    action: _str(json['action']),
    from: _str(json['from']),
    to: _str(json['to']),
    count: _int(json['count']),
    itemCount: _int(json['item_count']),
  );

  Map<String, dynamic> toJson() => {
    'code': code,
    'severity': severity,
    'action': action,
    'from': from,
    'to': to,
    'count': count,
    'item_count': itemCount,
  };
}

/// GET /admin/diagnostics/events 的明细行。
class DiagEvent {
  const DiagEvent({
    required this.id,
    required this.source,
    required this.code,
    required this.severity,
    required this.stage,
    this.path = '',
    this.from = '',
    this.to = '',
    this.action = '',
    this.reason = '',
    this.itemCount = 0,
    this.createdAt,
  });

  final int id;
  final String source;
  final String code;
  final String severity;
  final String stage;
  final String path;
  final String from;
  final String to;
  final String action;
  final String reason;
  final int itemCount;
  final DateTime? createdAt;

  factory DiagEvent.fromJson(Map<String, dynamic> json) => DiagEvent(
    id: _int(json['id']),
    source: _str(json['source']),
    code: _str(json['code']),
    severity: _str(json['severity']),
    stage: _str(json['stage']),
    path: _str(json['path']),
    from: _str(json['from']),
    to: _str(json['to']),
    action: _str(json['action']),
    reason: _str(json['reason']),
    itemCount: _int(json['item_count']),
    createdAt: _time(json['created_at']),
  );

  Map<String, dynamic> toJson() => {
    'id': id,
    'source': source,
    'code': code,
    'severity': severity,
    'stage': stage,
    'path': path,
    'from': from,
    'to': to,
    'action': action,
    'reason': reason,
    'item_count': itemCount,
    'created_at': ?createdAt?.toUtc().toIso8601String(),
  };
}

/// 矩阵运行明细中的单条检查。
class MatrixCheck {
  const MatrixCheck({required this.name, required this.ok, this.message = ''});

  final String name;
  final bool ok;
  final String message;

  factory MatrixCheck.fromJson(Map<String, dynamic> json) => MatrixCheck(
    name: _str(json['name']),
    ok: _bool(json['ok']),
    message: _str(json['message']),
  );

  Map<String, dynamic> toJson() => {
    'name': name,
    'ok': ok,
    if (message.isNotEmpty) 'message': message,
  };
}

/// POST /admin/matrix/run 的同步运行结果。
class MatrixRunResult {
  const MatrixRunResult({
    required this.kind,
    required this.passed,
    required this.failed,
    required this.skipped,
    this.detail = const [],
    this.durationMs = 0,
  });

  final String kind;
  final int passed;
  final int failed;
  final int skipped;
  final List<MatrixCheck> detail;
  final int durationMs;

  factory MatrixRunResult.fromJson(Map<String, dynamic> json) =>
      MatrixRunResult(
        kind: _str(json['kind']),
        passed: _int(json['passed']),
        failed: _int(json['failed']),
        skipped: _int(json['skipped']),
        detail: _maps(json['detail']).map(MatrixCheck.fromJson).toList(),
        durationMs: _int(json['duration_ms']),
      );

  Map<String, dynamic> toJson() => {
    'kind': kind,
    'passed': passed,
    'failed': failed,
    'skipped': skipped,
    'detail': [for (final check in detail) check.toJson()],
    'duration_ms': durationMs,
  };
}

/// GET /admin/matrix/runs 的历史运行记录。
class MatrixRunRecord {
  const MatrixRunRecord({
    required this.id,
    required this.kind,
    required this.passed,
    required this.failed,
    required this.skipped,
    this.detail = const [],
    this.durationMs = 0,
    this.createdAt,
  });

  final String id;
  final String kind;
  final int passed;
  final int failed;
  final int skipped;
  final List<MatrixCheck> detail;
  final int durationMs;
  final DateTime? createdAt;

  factory MatrixRunRecord.fromJson(Map<String, dynamic> json) =>
      MatrixRunRecord(
        id: _str(json['id']),
        kind: _str(json['kind']),
        passed: _int(json['passed']),
        failed: _int(json['failed']),
        skipped: _int(json['skipped']),
        detail: _maps(json['detail']).map(MatrixCheck.fromJson).toList(),
        durationMs: _int(json['duration_ms']),
        createdAt: _time(json['created_at']),
      );

  Map<String, dynamic> toJson() => {
    'id': id,
    'kind': kind,
    'passed': passed,
    'failed': failed,
    'skipped': skipped,
    'detail': [for (final check in detail) check.toJson()],
    'duration_ms': durationMs,
    'created_at': ?createdAt?.toUtc().toIso8601String(),
  };
}

/// runtime 的累计计数。
class RuntimeStats {
  const RuntimeStats({
    this.diagnostics = 0,
    this.dryRuns = 0,
    this.matrixRuns = 0,
  });

  final int diagnostics;
  final int dryRuns;
  final int matrixRuns;

  factory RuntimeStats.fromJson(Map<String, dynamic> json) => RuntimeStats(
    diagnostics: _int(json['diagnostics']),
    dryRuns: _int(json['dry_runs']),
    matrixRuns: _int(json['matrix_runs']),
  );

  Map<String, dynamic> toJson() => {
    'diagnostics': diagnostics,
    'dry_runs': dryRuns,
    'matrix_runs': matrixRuns,
  };
}

/// GET /admin/runtime 的服务运行态。
class RuntimeInfo {
  const RuntimeInfo({
    required this.version,
    required this.uptimeSeconds,
    this.stats = const RuntimeStats(),
    this.droppedDiags = 0,
    this.kinds = const [],
  });

  final String version;
  final int uptimeSeconds;
  final RuntimeStats stats;
  final int droppedDiags;
  final List<String> kinds;

  factory RuntimeInfo.fromJson(Map<String, dynamic> json) => RuntimeInfo(
    version: _str(json['version']),
    uptimeSeconds: _int(json['uptime_seconds']),
    stats: RuntimeStats.fromJson(_object(json['stats'])),
    droppedDiags: _int(json['dropped_diags']),
    kinds: _strings(json['kinds']),
  );

  Map<String, dynamic> toJson() => {
    'version': version,
    'uptime_seconds': uptimeSeconds,
    'stats': stats.toJson(),
    'dropped_diags': droppedDiags,
    'kinds': kinds,
  };
}

