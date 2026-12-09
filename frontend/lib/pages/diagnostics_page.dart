import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/feedback.dart';
import '../ui/page_header.dart';
import '../ui/styled_dropdown.dart';
import '../ui/summary_band.dart';

/// 诊断页：按稳定 Code 的聚合带 + 过滤行 + 事件明细（offset 分页）。
class DiagnosticsPage extends StatefulWidget {
  const DiagnosticsPage({
    super.key,
    required this.client,
    required this.onOpenSettings,
    this.active = true,
  });

  final ApiClient client;
  final VoidCallback onOpenSettings;
  final bool active;

  @override
  State<DiagnosticsPage> createState() => _DiagnosticsPageState();
}

class _DiagnosticsPageState extends State<DiagnosticsPage> {
  static const _pageSize = 50;
  static const _actions = <String>[
    'dropped',
    'rewritten',
    'truncated',
    'synthesized',
    'estimated',
    'rejected',
    'forwarded',
    'filled',
  ];

  String _code = '';
  String _from = '';
  String _to = '';
  String _action = '';
  final _knownCodes = <String>{};

  List<DiagAgg>? _aggregate;
  List<DiagEvent>? _events;
  int _offset = 0;
  bool _busy = false;
  Object? _error;

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void didUpdateWidget(DiagnosticsPage oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (!oldWidget.active && widget.active) _load();
  }

  Future<void> _load({int offset = 0}) async {
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      final code = _code;
      final results = await Future.wait([
        widget.client.diagnostics(
          code: code,
          from: _from,
          to: _to,
          action: _action,
        ),
        widget.client.diagnosticEvents(
          code: code,
          from: _from,
          to: _to,
          action: _action,
          limit: _pageSize,
          offset: offset,
        ),
      ]);
      if (!mounted) return;
      setState(() {
        final aggregate = results[0] as List<DiagAgg>;
        final events = results[1] as List<DiagEvent>;
        _knownCodes
          ..addAll(aggregate.map((row) => row.code))
          ..addAll(events.map((event) => event.code));
        _aggregate = aggregate;
        _events = events;
        _offset = offset;
      });
    } catch (error) {
      if (mounted) setState(() => _error = error);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final aggregate = _aggregate;
    final events = _events;
    if (aggregate == null && _error == null) {
      return const Center(child: CircularProgressIndicator());
    }
    if (aggregate == null || events == null) {
      return ErrorPanel(
        error: _error!,
        onRetry: _load,
        onOpenSettings: widget.onOpenSettings,
      );
    }
    final total = aggregate.fold<int>(0, (sum, row) => sum + row.count);
    return Column(
      children: [
        PageHeader(
          title: '诊断',
          trailing: [
            if (_busy)
              const Padding(
                padding: EdgeInsets.only(right: 10),
                child: SizedBox(
                  width: 18,
                  height: 18,
                  child: CircularProgressIndicator(strokeWidth: 2),
                ),
              ),
            OutlinedButton.icon(
              onPressed: _busy ? null : () => _load(offset: _offset),
              icon: const Icon(Icons.refresh, size: 17),
              label: const Text('刷新'),
            ),
          ],
        ),
        SummaryBand(
          summary: '累计 $total 条诊断',
          stats: [
            for (final row in aggregate.take(8))
              BandStat(
                row.code,
                row.count,
                tone: row.severity == 'loss' ? BandTone.warn : BandTone.primary,
              ),
          ],
          description: '聚合按稳定 Code 计数；明细可用下方过滤检索',
        ),
        _filters(),
        if (_error != null)
          Padding(
            padding: const EdgeInsets.fromLTRB(24, 0, 24, 12),
            child: Row(
              children: [
                Expanded(
                  child: Text(
                    describeError(_error!),
                    style: TextStyle(color: context.tokens.danger),
                  ),
                ),
                TextButton(
                  onPressed: () => _load(offset: _offset),
                  child: const Text('重试'),
                ),
              ],
            ),
          ),
        Expanded(
          child: Padding(
            padding: const EdgeInsets.fromLTRB(24, 0, 24, 12),
            child: events.isEmpty
                ? _empty('没有符合当前过滤条件的诊断事件。')
                : Container(
                    key: const Key('diagnostics-events-list'),
                    decoration: BoxDecoration(
                      color: context.tokens.surface,
                      border: Border.all(color: context.tokens.border),
                      borderRadius: BorderRadius.circular(AppConst.radiusCard),
                    ),
                    clipBehavior: Clip.antiAlias,
                    child: ListView.separated(
                      padding: const EdgeInsets.all(14),
                      itemCount: events.length,
                      separatorBuilder: (_, _) => const Divider(height: 18),
                      itemBuilder: (context, index) => _eventRow(events[index]),
                    ),
                  ),
          ),
        ),
        _pagination(events.length),
      ],
    );
  }

  Widget _filters() {
    return Padding(
      padding: const EdgeInsets.fromLTRB(24, 0, 24, 14),
      child: Wrap(
        spacing: 10,
        runSpacing: 8,
        crossAxisAlignment: WrapCrossAlignment.center,
        children: [
          SizedBox(
            width: 280,
            child: StyledDropdown(
              key: const Key('diagnostics-code-filter'),
              value: _code,
              options: [
                '',
                ...({..._knownCodes, if (_code.isNotEmpty) _code}.toList()
                  ..sort()),
              ],
              labelOf: (value) => value.isEmpty ? '全部 Code' : value,
              tooltipOf: (value) => value.isEmpty ? null : value,
              decoration: const InputDecoration(
                labelText: 'Code',
                border: OutlineInputBorder(),
              ),
              onChanged: (value) => setState(() => _code = value ?? ''),
            ),
          ),
          StyledDropdown(
            key: const Key('diagnostics-from-filter'),
            value: _from,
            options: const ['', ...protocols],
            labelOf: (value) => value.isEmpty ? '全部来源' : protocolLabel(value),
            fitContent: true,
            decoration: const InputDecoration(
              labelText: 'From',
              border: OutlineInputBorder(),
            ),
            onChanged: (value) => setState(() => _from = value ?? ''),
          ),
          StyledDropdown(
            key: const Key('diagnostics-to-filter'),
            value: _to,
            options: const ['', ...protocols],
            labelOf: (value) => value.isEmpty ? '全部目标' : protocolLabel(value),
            fitContent: true,
            decoration: const InputDecoration(
              labelText: 'To',
              border: OutlineInputBorder(),
            ),
            onChanged: (value) => setState(() => _to = value ?? ''),
          ),
          StyledDropdown(
            key: const Key('diagnostics-action-filter'),
            value: _action,
            options: const ['', ..._actions],
            labelOf: (value) =>
                value.isEmpty ? '全部动作' : diagnosticActionLabel(value),
            fitContent: true,
            decoration: const InputDecoration(
              labelText: 'Action',
              border: OutlineInputBorder(),
            ),
            onChanged: (value) => setState(() => _action = value ?? ''),
          ),
          FilledButton(
            key: const Key('diagnostics-apply'),
            onPressed: _busy ? null : () => _load(),
            child: const Text('应用过滤'),
          ),
        ],
      ),
    );
  }

  Widget _eventRow(DiagEvent event) {
    final t = context.tokens;
    final loss = event.severity == 'loss';
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Wrap(
          spacing: 8,
          runSpacing: 4,
          crossAxisAlignment: WrapCrossAlignment.center,
          children: [
            StatusPill(
              label: event.severity,
              color: loss ? t.danger : t.primaryInk,
              background: loss ? t.dangerSoft : t.primarySoft,
            ),
            Text(
              event.code,
              style: TextStyle(
                fontSize: 12.5,
                fontWeight: FontWeight.w600,
                fontFamily: AppConst.fontMono,
                color: t.ink,
              ),
            ),
            StatusPill(label: event.source, color: t.dim, background: t.bg),
            Text(
              diagnosticActionLabel(event.action),
              style: TextStyle(fontSize: 11.5, color: t.dim),
            ),
            if (event.itemCount > 0)
              Text(
                '× ${event.itemCount}',
                style: TextStyle(fontSize: 11.5, color: t.faint),
              ),
            Text(
              '#${event.id}',
              style: TextStyle(fontSize: 11, color: t.faint),
            ),
          ],
        ),
        const SizedBox(height: 4),
        Text(
          [
            if (event.stage.isNotEmpty) event.stage,
            if (event.path.isNotEmpty) event.path,
            if (event.from.isNotEmpty || event.to.isNotEmpty)
              '${event.from} → ${event.to}',
            if (event.createdAt != null) _stamp(event.createdAt!),
          ].join(' · '),
          style: TextStyle(fontSize: 11.5, color: t.faint),
        ),
        if (event.reason.isNotEmpty) ...[
          const SizedBox(height: 3),
          Text(event.reason, style: TextStyle(fontSize: 12, color: t.dim)),
        ],
      ],
    );
  }

  Widget _pagination(int count) {
    final t = context.tokens;
    final from = count == 0 ? 0 : _offset + 1;
    final to = _offset + count;
    return Padding(
      padding: const EdgeInsets.fromLTRB(24, 0, 24, 16),
      child: Row(
        children: [
          Text(
            '第 $from–$to 条（每页 $_pageSize）',
            style: TextStyle(fontSize: 12, color: t.faint),
          ),
          const Spacer(),
          OutlinedButton.icon(
            key: const Key('diagnostics-prev'),
            onPressed: _busy || _offset == 0
                ? null
                : () => _load(offset: _offset - _pageSize),
            icon: const Icon(Icons.chevron_left, size: 17),
            label: const Text('上一页'),
          ),
          const SizedBox(width: 8),
          OutlinedButton.icon(
            key: const Key('diagnostics-next'),
            onPressed: _busy || count < _pageSize
                ? null
                : () => _load(offset: _offset + _pageSize),
            icon: const Icon(Icons.chevron_right, size: 17),
            label: const Text('下一页'),
          ),
        ],
      ),
    );
  }

  Widget _empty(String message) => Container(
    decoration: BoxDecoration(
      color: context.tokens.surface,
      border: Border.all(color: context.tokens.border),
      borderRadius: BorderRadius.circular(AppConst.radiusCard),
    ),
    child: Center(
      child: Padding(
        padding: const EdgeInsets.all(24),
        child: Text(
          message,
          textAlign: TextAlign.center,
          style: TextStyle(
            fontSize: 13,
            height: 1.5,
            color: context.tokens.dim,
          ),
        ),
      ),
    ),
  );

  static String _stamp(DateTime value) {
    final local = value.toLocal();
    String two(int number) => number.toString().padLeft(2, '0');
    return '${local.year}-${two(local.month)}-${two(local.day)} '
        '${two(local.hour)}:${two(local.minute)}:${two(local.second)}';
  }
}
