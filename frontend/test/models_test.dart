import 'package:flutter_test/flutter_test.dart';
import 'package:mst_admin/models.dart';

import 'test_support.dart';

void main() {
  test('ProtocolInfo 往返保留方向与 bool 能力位', () {
    final json = protocolJson(
      name: 'gemini',
      inbound: false,
      caps: const {'Thinking': true, 'TopK': false, 'Ignored': 'not-bool'},
    );
    final model = ProtocolInfo.fromJson(json);
    expect(model.name, 'gemini');
    expect(model.inbound, isFalse);
    expect(model.outbound, isTrue);
    expect(model.caps, {'Thinking': true, 'TopK': false});

    final round = ProtocolInfo.fromJson(model.toJson());
    expect(round.toJson(), model.toJson());
  });

  test('Diagnostic 往返保留全部字段', () {
    final model = Diagnostic.fromJson(diagnosticJson(itemCount: 4));
    expect(model.isLoss, isTrue);
    expect(model.itemCount, 4);
    expect(model.path, 'messages[0].thinking');

    final round = Diagnostic.fromJson(model.toJson());
    expect(round.toJson(), model.toJson());
    expect(round.reason, model.reason);
  });

  test('DryRunResult 往返保留 IR/wire/events/aggregate 原始 JSON', () {
    final json = dryRunJson(
      events: const [
        {'type': 'message_start'},
        {'type': 'content_block_delta', 'delta': '你好'},
      ],
      aggregate: const {'role': 'assistant', 'stop_reason': 'end_turn'},
    );
    final model = DryRunResult.fromJson(json);
    expect(model.id, 'dr1');
    expect(model.ir?['model'], 'claude-sonnet-4-5');
    expect(model.wire?['model'], 'gpt-5');
    expect(model.diagnostics, hasLength(1));
    expect(model.events, hasLength(2));
    expect(model.aggregate?['stop_reason'], 'end_turn');

    final round = DryRunResult.fromJson(model.toJson());
    expect(round.toJson(), model.toJson());

    final bare = DryRunResult.fromJson({'id': 'dr2'});
    expect(bare.ir, isNull);
    expect(bare.wire, isNull);
    expect(bare.events, isNull);
    expect(bare.aggregate, isNull);
    expect(bare.diagnostics, isEmpty);
    expect(bare.toJson().containsKey('events'), isFalse);
  });

  test('DiagAgg 与 DiagEvent 往返', () {
    final agg = DiagAgg.fromJson(aggJson(count: 9, itemCount: 12));
    expect(agg.count, 9);
    expect(agg.itemCount, 12);
    expect(DiagAgg.fromJson(agg.toJson()).toJson(), agg.toJson());

    final event = DiagEvent.fromJson(eventJson());
    expect(event.id, 7);
    expect(event.source, 'dryrun');
    expect(event.createdAt, isNotNull);
    final round = DiagEvent.fromJson(event.toJson());
    expect(round.toJson(), event.toJson());
    expect(round.createdAt!.toUtc(), event.createdAt!.toUtc());
  });

  test('MatrixRunResult 与 MatrixRunRecord 往返保留三档与明细', () {
    final result = MatrixRunResult.fromJson(matrixResultJson(kind: 'stream'));
    expect(result.kind, 'stream');
    expect(result.passed, 10);
    expect(result.failed, 1);
    expect(result.skipped, 2);
    expect(result.durationMs, 42);
    expect(result.detail.first.ok, isTrue);
    expect(result.detail.last.message, 'wire not json');
    expect(
      MatrixRunResult.fromJson(result.toJson()).toJson(),
      result.toJson(),
    );

    final record = MatrixRunRecord.fromJson(matrixRunJson());
    expect(record.id, 'mr1');
    expect(record.createdAt, isNotNull);
    expect(record.detail, hasLength(2));
    expect(
      MatrixRunRecord.fromJson(record.toJson()).toJson(),
      record.toJson(),
    );
  });

  test('RuntimeInfo 往返保留计数与子集清单', () {
    final model = RuntimeInfo.fromJson(runtimeJson(droppedDiags: 3));
    expect(model.version, '0.1.0');
    expect(model.uptimeSeconds, 3661);
    expect(model.stats.diagnostics, 12);
    expect(model.stats.dryRuns, 4);
    expect(model.stats.matrixRuns, 2);
    expect(model.droppedDiags, 3);
    expect(model.kinds, ['request', 'shape', 'stream', 'clone']);
    expect(RuntimeInfo.fromJson(model.toJson()).toJson(), model.toJson());
  });

  test('协议与矩阵常量覆盖契约', () {
    expect(protocols, ['anthropic', 'chat_completions', 'responses', 'gemini']);
    expect(inboundProtocols, [
      'anthropic',
      'chat_completions',
      'responses',
      'gemini',
    ]);
    expect(matrixKinds, ['request', 'shape', 'stream', 'clone']);
    expect(protocolLabel('chat_completions'), 'OpenAI Chat Completions');
    expect(matrixKindLabel('clone'), '克隆隔离');
    expect(diagnosticActionLabel('dropped'), '丢弃');
    expect(capabilityLabel('ThinkingSig'), '推理签名');
    expect(capabilityLabel('UnknownFutureCap'), 'UnknownFutureCap');
  });

}