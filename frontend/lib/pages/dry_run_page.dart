import 'dart:convert';

import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/collapsible_section.dart';
import '../ui/draft_guard.dart';
import '../ui/feedback.dart';
import '../ui/json_field.dart';
import '../ui/page_header.dart';
import '../ui/styled_dropdown.dart';
import '../ui/summary_band.dart';

/// 转换 dry-run：入站 body → IR → 目标 wire body，可选模拟上游响应产出
/// events/aggregate。全程只调用管理 API，不发起任何上游连接。
class DryRunPage extends StatefulWidget {
  const DryRunPage({
    super.key,
    required this.client,
    required this.onOpenSettings,
    this.active = true,
    this.draftRegistry,
  });

  final ApiClient client;
  final VoidCallback onOpenSettings;
  final bool active;
  final DraftGuardRegistry? draftRegistry;

  @override
  State<DryRunPage> createState() => _DryRunPageState();
}

class _DryRunPageState extends State<DryRunPage> {
  static const _sampleBody =
      '{"model":"claude-sonnet-4-5","max_tokens":256,'
      '"messages":[{"role":"user","content":"你好"}]}';

  String _inbound = inboundProtocols.first;
  String _outbound = 'chat_completions';
  bool _strict = false;
  final _nativeModel = TextEditingController();
  final _body = TextEditingController(text: _sampleBody);
  final _defaults = TextEditingController();
  final _overrides = TextEditingController();
  final _upstreamBody = TextEditingController();
  final _upstreamSse = TextEditingController();
  bool _bodyValid = true;
  bool _defaultsValid = true;
  bool _overridesValid = true;
  bool _upstreamBodyValid = true;

  bool _busy = false;
  DryRunResult? _result;
  Object? _error;
  late String _baseline = _inputsKey;

  String get _inputsKey => [
    _inbound,
    _outbound,
    _strict,
    _nativeModel.text,
    _body.text,
    _defaults.text,
    _overrides.text,
    _upstreamBody.text,
    _upstreamSse.text,
  ].join('|');

  bool get _dirty => _inputsKey != _baseline;

  @override
  void initState() {
    super.initState();
    widget.draftRegistry?.register('dryrun', _confirmLeave);
  }

  @override
  void didUpdateWidget(DryRunPage oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.draftRegistry != widget.draftRegistry) {
      oldWidget.draftRegistry?.unregister('dryrun', _confirmLeave);
      widget.draftRegistry?.register('dryrun', _confirmLeave);
    }
  }

  @override
  void dispose() {
    widget.draftRegistry?.unregister('dryrun', _confirmLeave);
    _nativeModel.dispose();
    _body.dispose();
    _defaults.dispose();
    _overrides.dispose();
    _upstreamBody.dispose();
    _upstreamSse.dispose();
    super.dispose();
  }

  Future<bool> _confirmLeave(String action) async {
    if (_busy) return false;
    if (_dirty && !await confirmDiscard(context, action: action)) return false;
    if (!mounted) return false;
    setState(() {
      _inbound = inboundProtocols.first;
      _outbound = 'chat_completions';
      _strict = false;
      _nativeModel.clear();
      _body.text = _sampleBody;
      _defaults.clear();
      _overrides.clear();
      _upstreamBody.clear();
      _upstreamSse.clear();
      _result = null;
      _error = null;
      _baseline = _inputsKey;
    });
    return true;
  }

  Future<void> _run() async {
    if (_busy) return;
    final (body, bodyError) = parseJsonObject(_body.text);
    final (defaults, defaultsError) = parseJsonObject(_defaults.text);
    final (overrides, overridesError) = parseJsonObject(_overrides.text);
    final (upstreamBody, upstreamBodyError) = parseJsonObject(
      _upstreamBody.text,
    );
    String? inputError;
    if (!_bodyValid || bodyError != null || body == null || body.isEmpty) {
      inputError = '入站请求 body 必须是非空 JSON 对象';
    } else if (!_defaultsValid || defaultsError != null) {
      inputError = 'defaults 必须是合法 JSON 对象';
    } else if (!_overridesValid || overridesError != null) {
      inputError = 'overrides 必须是合法 JSON 对象';
    } else if (!_upstreamBodyValid || upstreamBodyError != null) {
      inputError = 'upstream_body 必须是合法 JSON 对象';
    }
    if (inputError != null) {
      setState(() {
        _error = ValidationException('invalid_input', inputError!, 400);
        _result = null;
      });
      return;
    }
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      final result = await widget.client.dryRun(
        inbound: _inbound,
        body: body!,
        outbound: _outbound,
        nativeModel: _nativeModel.text.trim(),
        strict: _strict,
        defaults: defaults,
        overrides: overrides,
        upstreamBody: upstreamBody,
        upstreamSse: _upstreamSse.text.trim(),
      );
      if (!mounted) return;
      setState(() {
        _result = result;
        _baseline = _inputsKey;
      });
    } catch (error) {
      if (!mounted) return;
      setState(() {
        _error = error;
        _result = null;
      });
      // 413 超预算与 401 密钥失效额外走顶部 toast，页内错误带保留细节。
      if (error is UnauthorizedException ||
          (error is ValidationException && error.status == 413)) {
        showError(context, error);
      }
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    return Column(
      children: [
        const PageHeader(
          title: 'Dry-run 预览',
          subtitle: '只做转换预览：不发起任何上游连接，结果不会转发给真实客户端',
        ),
        Expanded(
          child: Padding(
            padding: const EdgeInsets.fromLTRB(24, 0, 24, 24),
            child: Row(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                SizedBox(
                  width: 430,
                  child: SingleChildScrollView(child: _inputCard()),
                ),
                const SizedBox(width: 16),
                Expanded(child: _resultPane()),
              ],
            ),
          ),
        ),
      ],
    );
  }

  Widget _inputCard() {
    final t = context.tokens;
    return Container(
      padding: const EdgeInsets.all(20),
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(AppConst.radiusCard),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        mainAxisSize: MainAxisSize.min,
        children: [
          StyledDropdown(
            key: const Key('dry-run-inbound-field'),
            value: _inbound,
            options: inboundProtocols,
            labelOf: protocolLabel,
            decoration: const InputDecoration(
              labelText: '入站协议',
              border: OutlineInputBorder(),
            ),
            enabled: !_busy,
            onChanged: (value) => setState(() {
              _inbound = value ?? _inbound;
            }),
          ),
          const SizedBox(height: 14),
          JsonField(
            key: const Key('dry-run-body-field'),
            label: '入站请求 body JSON',
            helper: '必填；按入站协议解码为原始 IR',
            controller: _body,
            minLines: 6,
            maxLines: 10,
            showToolbar: true,
            onValidityChanged: (valid) {
              _bodyValid = valid;
              if (mounted) setState(() {});
            },
          ),
          const SizedBox(height: 14),
          StyledDropdown(
            key: const Key('dry-run-outbound-field'),
            value: _outbound,
            options: protocols,
            labelOf: protocolLabel,
            decoration: const InputDecoration(
              labelText: '出站协议',
              border: OutlineInputBorder(),
            ),
            enabled: !_busy,
            onChanged: (value) => setState(() {
              _outbound = value ?? _outbound;
            }),
          ),
          const SizedBox(height: 14),
          TextField(
            key: const Key('dry-run-native-model-field'),
            controller: _nativeModel,
            enabled: !_busy,
            decoration: const InputDecoration(
              labelText: '目标 native model',
              hintText: '例如 gpt-5 / claude-sonnet-4-5 / gemini-3-pro',
              border: OutlineInputBorder(),
            ),
          ),
          const SizedBox(height: 10),
          Row(
            children: [
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      'Strict 模式',
                      style: TextStyle(
                        fontSize: 13,
                        fontWeight: FontWeight.w600,
                        color: t.ink,
                      ),
                    ),
                    Text(
                      '语义丢失即拒绝；关闭时按 Compatibility 降级并诊断',
                      style: TextStyle(fontSize: 11.5, color: t.faint),
                    ),
                  ],
                ),
              ),
              Switch(
                key: const Key('dry-run-strict-switch'),
                value: _strict,
                onChanged: _busy
                    ? null
                    : (value) => setState(() => _strict = value),
              ),
            ],
          ),
          const SizedBox(height: 12),
          CollapsibleSection(
            icon: Icons.tune_outlined,
            title: 'Wire 参数层（可选）',
            subtitle: 'defaults 补缺 → overrides 覆盖；保留键会被拒绝',
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              mainAxisSize: MainAxisSize.min,
              children: [
                JsonField(
                  key: const Key('dry-run-defaults-field'),
                  label: 'defaults JSON',
                  helper: '仅补缺失键，不覆盖已有值',
                  controller: _defaults,
                  minLines: 2,
                  maxLines: 4,
                  onValidityChanged: (valid) {
                    _defaultsValid = valid;
                    if (mounted) setState(() {});
                  },
                ),
                const SizedBox(height: 12),
                JsonField(
                  key: const Key('dry-run-overrides-field'),
                  label: 'overrides JSON',
                  helper: '强制覆盖；model/stream 等保留键会被拒绝',
                  controller: _overrides,
                  minLines: 2,
                  maxLines: 4,
                  onValidityChanged: (valid) {
                    _overridesValid = valid;
                    if (mounted) setState(() {});
                  },
                ),
              ],
            ),
          ),
          const SizedBox(height: 12),
          CollapsibleSection(
            icon: Icons.cloud_download_outlined,
            title: '上游响应模拟（可选）',
            subtitle: '提供后额外产出 IR Event 序列与聚合响应；仍不拨号上游',
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              mainAxisSize: MainAxisSize.min,
              children: [
                JsonField(
                  key: const Key('dry-run-upstream-body-field'),
                  label: 'upstream_body JSON',
                  helper: '出站协议的非流式响应体',
                  controller: _upstreamBody,
                  minLines: 2,
                  maxLines: 5,
                  onValidityChanged: (valid) {
                    _upstreamBodyValid = valid;
                    if (mounted) setState(() {});
                  },
                ),
                const SizedBox(height: 12),
                TextField(
                  key: const Key('dry-run-upstream-sse-field'),
                  controller: _upstreamSse,
                  enabled: !_busy,
                  minLines: 3,
                  maxLines: 8,
                  style: const TextStyle(
                    fontFamily: AppConst.fontMono,
                    fontSize: 12.5,
                  ),
                  decoration: const InputDecoration(
                    labelText: 'upstream_sse（原始 SSE 文本）',
                    helperText: '优先于 upstream_body；按出站协议流式解码',
                    border: OutlineInputBorder(),
                    alignLabelWithHint: true,
                  ),
                ),
              ],
            ),
          ),
          const SizedBox(height: 16),
          BusyButton(
            key: const Key('dry-run-run'),
            busy: _busy,
            onPressed: _run,
            child: const Text('运行预览'),
          ),
        ],
      ),
    );
  }

  Widget _resultPane() {
    final t = context.tokens;
    if (_busy) {
      return const Center(child: CircularProgressIndicator());
    }
    final error = _error;
    if (error != null) {
      return SingleChildScrollView(child: _errorBand(error));
    }
    final result = _result;
    if (result == null) {
      return Container(
        decoration: BoxDecoration(
          color: t.surface,
          border: Border.all(color: t.border),
          borderRadius: BorderRadius.circular(AppConst.radiusCard),
        ),
        child: Center(
          child: Padding(
            padding: const EdgeInsets.all(24),
            child: Text(
              '在左侧填写请求并运行预览。\n结果按 IR / Wire / 事件 / 诊断 / 聚合五个页签展示。',
              textAlign: TextAlign.center,
              style: TextStyle(fontSize: 13, color: t.dim, height: 1.7),
            ),
          ),
        ),
      );
    }
    return Container(
      key: const Key('dry-run-result'),
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(AppConst.radiusCard),
      ),
      clipBehavior: Clip.antiAlias,
      child: DefaultTabController(
        key: ValueKey('dry-run-tabs-${result.id}'),
        length: 5,
        child: Column(
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(14, 10, 14, 0),
              child: Row(
                children: [
                  Expanded(
                    child: Text(
                      '预览 ${result.id} · ${protocolLabel(_inbound)} → ${protocolLabel(_outbound)}',
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(fontSize: 12, color: t.faint),
                    ),
                  ),
                  StatusPill(
                    label: '诊断 ${result.diagnostics.length}',
                    color: result.diagnostics.any((d) => d.isLoss)
                        ? t.warn
                        : t.dim,
                    background: result.diagnostics.any((d) => d.isLoss)
                        ? t.warn.withValues(alpha: .12)
                        : t.bg,
                  ),
                ],
              ),
            ),
            TabBar(
              isScrollable: true,
              tabAlignment: TabAlignment.start,
              labelPadding: const EdgeInsets.symmetric(horizontal: 16),
              dividerColor: Colors.transparent,
              labelColor: t.primaryInk,
              unselectedLabelColor: t.dim,
              indicatorColor: t.primary,
              labelStyle: const TextStyle(
                fontSize: 12.5,
                fontWeight: FontWeight.w600,
              ),
              tabs: const [
                Tab(text: 'IR'),
                Tab(text: 'Wire'),
                Tab(text: '事件'),
                Tab(text: '诊断'),
                Tab(text: '聚合'),
              ],
            ),
            Expanded(
              child: TabBarView(
                children: [
                  _jsonView(result.ir, '没有 IR 产物'),
                  _jsonView(result.wire, '没有 wire body 产物'),
                  _eventsView(result.events),
                  _diagnosticsView(result.diagnostics),
                  _jsonView(result.aggregate, '未提供上游响应，无聚合结果'),
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }

  Widget _errorBand(Object error) {
    final t = context.tokens;
    final strict = error is StrictRejectedException ? error : null;
    return Container(
      key: const Key('dry-run-error'),
      padding: const EdgeInsets.all(18),
      decoration: BoxDecoration(
        color: t.dangerSoft,
        border: Border.all(color: t.danger.withValues(alpha: .35)),
        borderRadius: BorderRadius.circular(AppConst.radiusCard),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        mainAxisSize: MainAxisSize.min,
        children: [
          Row(
            children: [
              Icon(Icons.error_outline, size: 19, color: t.danger),
              const SizedBox(width: 8),
              Expanded(
                child: Text(
                  strict != null ? 'Strict 模式拒绝' : '预览失败',
                  style: TextStyle(
                    fontSize: 14,
                    fontWeight: FontWeight.w700,
                    color: t.dangerInk,
                  ),
                ),
              ),
              TextButton(
                key: const Key('dry-run-retry'),
                onPressed: _busy ? null : _run,
                child: const Text('重试'),
              ),
              if (needsSettings(error))
                TextButton(
                  onPressed: widget.onOpenSettings,
                  child: const Text('打开设置'),
                ),
            ],
          ),
          const SizedBox(height: 8),
          SelectableText(
            describeError(error),
            style: TextStyle(fontSize: 12.5, color: t.danger),
          ),
          if (strict != null) ...[
            const SizedBox(height: 12),
            Text(
              '拒绝诊断（${strict.diagnostics.length}）',
              style: TextStyle(
                fontSize: 12.5,
                fontWeight: FontWeight.w600,
                color: t.dangerInk,
              ),
            ),
            const SizedBox(height: 8),
            _diagnosticsList(strict.diagnostics),
          ],
        ],
      ),
    );
  }

  Widget _jsonView(Object? value, String emptyMessage) {
    final t = context.tokens;
    if (value == null || (value is Map && value.isEmpty)) {
      return Center(
        child: Text(
          emptyMessage,
          style: TextStyle(fontSize: 12.5, color: t.dim),
        ),
      );
    }
    return SingleChildScrollView(
      padding: const EdgeInsets.all(16),
      child: SelectableText(
        const JsonEncoder.withIndent('  ').convert(value),
        style: TextStyle(
          fontFamily: AppConst.fontMono,
          fontSize: 12,
          height: 1.55,
          color: t.ink,
        ),
      ),
    );
  }

  Widget _eventsView(List<dynamic>? events) {
    final t = context.tokens;
    if (events == null || events.isEmpty) {
      return Center(
        child: Text(
          '未提供上游响应，无 IR Event 序列',
          style: TextStyle(fontSize: 12.5, color: t.dim),
        ),
      );
    }
    return ListView.separated(
      padding: const EdgeInsets.all(16),
      itemCount: events.length,
      separatorBuilder: (_, _) => const Divider(height: 20),
      itemBuilder: (context, index) => Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            'Event ${index + 1}',
            style: TextStyle(
              fontSize: 11.5,
              fontWeight: FontWeight.w600,
              color: t.faint,
            ),
          ),
          const SizedBox(height: 4),
          SelectableText(
            const JsonEncoder.withIndent('  ').convert(events[index]),
            style: TextStyle(
              fontFamily: AppConst.fontMono,
              fontSize: 12,
              height: 1.55,
              color: t.ink,
            ),
          ),
        ],
      ),
    );
  }

  Widget _diagnosticsView(List<Diagnostic> diagnostics) {
    final t = context.tokens;
    if (diagnostics.isEmpty) {
      return Center(
        child: Text(
          '本次预览没有有损诊断',
          style: TextStyle(fontSize: 12.5, color: t.dim),
        ),
      );
    }
    return SingleChildScrollView(
      padding: const EdgeInsets.all(16),
      child: _diagnosticsList(diagnostics),
    );
  }

  Widget _diagnosticsList(List<Diagnostic> diagnostics) {
    final t = context.tokens;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      mainAxisSize: MainAxisSize.min,
      children: [
        for (final diagnostic in diagnostics)
          Padding(
            padding: const EdgeInsets.only(bottom: 8),
            child: Container(
              padding: const EdgeInsets.all(12),
              decoration: BoxDecoration(
                color: t.surface,
                border: Border.all(color: t.border),
                borderRadius: BorderRadius.circular(10),
              ),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Wrap(
                    spacing: 8,
                    runSpacing: 4,
                    crossAxisAlignment: WrapCrossAlignment.center,
                    children: [
                      StatusPill(
                        label: diagnostic.isLoss ? 'loss' : 'info',
                        color: diagnostic.isLoss ? t.danger : t.primaryInk,
                        background: diagnostic.isLoss
                            ? t.dangerSoft
                            : t.primarySoft,
                      ),
                      Text(
                        diagnostic.code,
                        style: TextStyle(
                          fontSize: 12.5,
                          fontWeight: FontWeight.w600,
                          fontFamily: AppConst.fontMono,
                          color: t.ink,
                        ),
                      ),
                      Text(
                        diagnosticActionLabel(diagnostic.action),
                        style: TextStyle(fontSize: 11.5, color: t.dim),
                      ),
                      if (diagnostic.itemCount > 0)
                        Text(
                          '× ${diagnostic.itemCount}',
                          style: TextStyle(fontSize: 11.5, color: t.faint),
                        ),
                    ],
                  ),
                  const SizedBox(height: 5),
                  Text(
                    [
                      if (diagnostic.stage.isNotEmpty) diagnostic.stage,
                      if (diagnostic.path.isNotEmpty) diagnostic.path,
                      if (diagnostic.from.isNotEmpty ||
                          diagnostic.to.isNotEmpty)
                        '${diagnostic.from} → ${diagnostic.to}',
                    ].join(' · '),
                    style: TextStyle(fontSize: 11.5, color: t.faint),
                  ),
                  if (diagnostic.reason.isNotEmpty) ...[
                    const SizedBox(height: 3),
                    Text(
                      diagnostic.reason,
                      style: TextStyle(fontSize: 12, color: t.dim),
                    ),
                  ],
                ],
              ),
            ),
          ),
      ],
    );
  }
}
