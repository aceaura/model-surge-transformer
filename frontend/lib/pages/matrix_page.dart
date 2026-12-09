import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/feedback.dart';
import '../ui/page_header.dart';
import '../ui/styled_dropdown.dart';
import '../ui/summary_band.dart';

/// 矩阵运行页：kind 选择 + 同步运行 + 进度指示 + 三档结果与逐行明细 + 历史。
class MatrixPage extends StatefulWidget {
  const MatrixPage({
    super.key,
    required this.client,
    required this.onOpenSettings,
    this.active = true,
  });

  final ApiClient client;
  final VoidCallback onOpenSettings;
  final bool active;

  @override
  State<MatrixPage> createState() => _MatrixPageState();
}

class _MatrixPageState extends State<MatrixPage> {
  String _kind = matrixKinds.first;
  bool _running = false;
  MatrixRunResult? _result;
  MatrixRunRecord? _selected;
  List<MatrixRunRecord>? _runs;
  Object? _error;

  @override
  void initState() {
    super.initState();
    _loadRuns();
  }

  @override
  void didUpdateWidget(MatrixPage oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (!oldWidget.active && widget.active) _loadRuns();
  }

  Future<void> _loadRuns() async {
    try {
      final runs = await widget.client.listMatrixRuns();
      if (!mounted) return;
      setState(() => _runs = runs);
    } catch (error) {
      if (mounted) showError(context, error);
    }
  }

  Future<void> _run() async {
    if (_running) return;
    setState(() {
      _running = true;
      _error = null;
    });
    try {
      final result = await widget.client.runMatrix(_kind);
      if (!mounted) return;
      setState(() {
        _result = result;
        _selected = null;
      });
      await _loadRuns();
      if (mounted) {
        showInfo(
          context,
          '${matrixKindLabel(result.kind)}完成：'
          '通过 ${result.passed} / 失败 ${result.failed} / 跳过 ${result.skipped}',
        );
      }
    } catch (error) {
      if (!mounted) return;
      setState(() => _error = error);
      showError(context, error);
    } finally {
      if (mounted) setState(() => _running = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Column(
      children: [
        PageHeader(
          title: '矩阵运行',
          subtitle: '同步执行内核测试矩阵子集；运行结果持久化，可回看历史',
          trailing: [
            OutlinedButton.icon(
              onPressed: _running ? null : _loadRuns,
              icon: const Icon(Icons.refresh, size: 17),
              label: const Text('刷新历史'),
            ),
          ],
        ),
        Padding(
          padding: const EdgeInsets.fromLTRB(24, 0, 24, 12),
          child: Container(
            padding: const EdgeInsets.all(16),
            decoration: BoxDecoration(
              color: t.surface,
              border: Border.all(color: t.border),
              borderRadius: BorderRadius.circular(AppConst.radiusCard),
            ),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              mainAxisSize: MainAxisSize.min,
              children: [
                Row(
                  children: [
                    SizedBox(
                      width: 260,
                      child: StyledDropdown(
                        key: const Key('matrix-kind-field'),
                        value: _kind,
                        options: matrixKinds,
                        labelOf: matrixKindLabel,
                        decoration: const InputDecoration(
                          labelText: '矩阵子集',
                          border: OutlineInputBorder(),
                        ),
                        enabled: !_running,
                        onChanged: (value) =>
                            setState(() => _kind = value ?? _kind),
                      ),
                    ),
                    const SizedBox(width: 12),
                    BusyButton(
                      key: const Key('matrix-run'),
                      busy: _running,
                      onPressed: _run,
                      child: const Text('运行矩阵'),
                    ),
                    const SizedBox(width: 12),
                    if (_running)
                      Expanded(
                        child: Text(
                          '正在执行${matrixKindLabel(_kind)}，最长受服务端超时预算约束…',
                          style: TextStyle(fontSize: 12, color: t.faint),
                        ),
                      ),
                  ],
                ),
                if (_running) ...[
                  const SizedBox(height: 12),
                  const LinearProgressIndicator(key: Key('matrix-progress')),
                ],
              ],
            ),
          ),
        ),
        if (_error != null)
          Padding(
            padding: const EdgeInsets.fromLTRB(24, 0, 24, 12),
            child: Row(
              children: [
                Expanded(
                  child: Text(
                    describeError(_error!),
                    style: TextStyle(color: t.danger),
                  ),
                ),
                TextButton(
                  onPressed: _running ? null : _run,
                  child: const Text('重试'),
                ),
                if (needsSettings(_error!))
                  TextButton(
                    onPressed: widget.onOpenSettings,
                    child: const Text('打开设置'),
                  ),
              ],
            ),
          ),
        Expanded(
          child: Padding(
            padding: const EdgeInsets.fromLTRB(24, 0, 24, 24),
            child: Row(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Expanded(child: _resultPane()),
                const SizedBox(width: 16),
                SizedBox(width: 320, child: _historyPane()),
              ],
            ),
          ),
        ),
      ],
    );
  }

  Widget _resultPane() {
    final t = context.tokens;
    final result = _result;
    final selected = _selected;
    final String kind;
    final int passed, failed, skipped, durationMs;
    final List<MatrixCheck> detail;
    if (result != null) {
      kind = result.kind;
      passed = result.passed;
      failed = result.failed;
      skipped = result.skipped;
      durationMs = result.durationMs;
      detail = result.detail;
    } else if (selected != null) {
      kind = selected.kind;
      passed = selected.passed;
      failed = selected.failed;
      skipped = selected.skipped;
      durationMs = selected.durationMs;
      detail = selected.detail;
    } else {
      return Container(
        key: const Key('matrix-empty'),
        decoration: BoxDecoration(
          color: t.surface,
          border: Border.all(color: t.border),
          borderRadius: BorderRadius.circular(AppConst.radiusCard),
        ),
        child: Center(
          child: SingleChildScrollView(
            padding: const EdgeInsets.all(28),
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 460),
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  Container(
                    width: 54,
                    height: 54,
                    decoration: BoxDecoration(
                      color: t.primarySoft,
                      borderRadius: BorderRadius.circular(16),
                    ),
                    child: Icon(
                      Icons.grid_on_outlined,
                      size: 27,
                      color: t.primaryInk,
                    ),
                  ),
                  const SizedBox(height: 16),
                  Text(
                    '从一次矩阵运行开始',
                    style: TextStyle(
                      fontSize: 15,
                      fontWeight: FontWeight.w700,
                      color: t.ink,
                    ),
                  ),
                  const SizedBox(height: 8),
                  Text(
                    '运行当前子集，或从右侧历史记录回看。\n结果会按通过、失败、跳过逐行展示在这里。',
                    textAlign: TextAlign.center,
                    style: TextStyle(fontSize: 12.5, height: 1.6, color: t.dim),
                  ),
                  const SizedBox(height: 16),
                  Wrap(
                    alignment: WrapAlignment.center,
                    spacing: 7,
                    runSpacing: 7,
                    children: [
                      for (final kind in matrixKinds)
                        StatusPill(
                          label: matrixKindLabel(kind),
                          color: kind == _kind ? t.primaryInk : t.dim,
                          background: kind == _kind ? t.primarySoft : t.bg,
                        ),
                    ],
                  ),
                  const SizedBox(height: 18),
                  FilledButton.icon(
                    key: const Key('matrix-empty-run'),
                    onPressed: _running ? null : _run,
                    icon: const Icon(Icons.play_arrow_outlined, size: 18),
                    label: Text('运行${matrixKindLabel(_kind)}'),
                  ),
                ],
              ),
            ),
          ),
        ),
      );
    }
    return Container(
      key: const Key('matrix-result'),
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(AppConst.radiusCard),
      ),
      clipBehavior: Clip.antiAlias,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 14, 16, 10),
            child: Wrap(
              spacing: 8,
              runSpacing: 6,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: [
                Text(
                  matrixKindLabel(kind),
                  style: TextStyle(
                    fontSize: 13.5,
                    fontWeight: FontWeight.w600,
                    color: t.ink,
                  ),
                ),
                StatusPill(
                  label: '通过 $passed',
                  color: t.success,
                  background: t.successSoft,
                ),
                StatusPill(
                  label: '失败 $failed',
                  color: failed > 0 ? t.danger : t.dim,
                  background: failed > 0 ? t.dangerSoft : t.bg,
                ),
                StatusPill(
                  label: '跳过 $skipped',
                  color: t.warn,
                  background: t.warn.withValues(alpha: .12),
                ),
                Text(
                  '$durationMs ms',
                  style: TextStyle(fontSize: 11.5, color: t.faint),
                ),
              ],
            ),
          ),
          const Divider(height: 1),
          Expanded(
            child: detail.isEmpty
                ? Center(
                    child: Text(
                      '没有明细条目',
                      style: TextStyle(fontSize: 12.5, color: t.faint),
                    ),
                  )
                : ListView.separated(
                    padding: const EdgeInsets.all(14),
                    itemCount: detail.length,
                    separatorBuilder: (_, _) => const Divider(height: 14),
                    itemBuilder: (context, index) => _checkRow(detail[index]),
                  ),
          ),
        ],
      ),
    );
  }

  Widget _checkRow(MatrixCheck check) {
    final t = context.tokens;
    return Row(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Icon(
          check.ok ? Icons.check_circle : Icons.cancel,
          size: 17,
          color: check.ok ? t.success : t.danger,
        ),
        const SizedBox(width: 9),
        Expanded(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(
                check.name,
                style: TextStyle(
                  fontSize: 12.5,
                  fontWeight: FontWeight.w500,
                  fontFamily: AppConst.fontMono,
                  color: t.ink,
                ),
              ),
              if (check.message.isNotEmpty) ...[
                const SizedBox(height: 2),
                Text(
                  check.message,
                  style: TextStyle(
                    fontSize: 11.5,
                    color: check.ok ? t.faint : t.danger,
                  ),
                ),
              ],
            ],
          ),
        ),
      ],
    );
  }

  Widget _historyPane() {
    final t = context.tokens;
    final runs = _runs;
    return Container(
      key: const Key('matrix-history'),
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(AppConst.radiusCard),
      ),
      clipBehavior: Clip.antiAlias,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 14, 16, 10),
            child: Text(
              '历史运行${runs == null ? '' : ' · ${runs.length}'}',
              style: TextStyle(
                fontSize: 13,
                fontWeight: FontWeight.w600,
                color: t.ink,
              ),
            ),
          ),
          const Divider(height: 1),
          Expanded(
            child: runs == null
                ? const Center(child: CircularProgressIndicator())
                : runs.isEmpty
                ? Center(
                    child: Text(
                      '还没有运行记录',
                      style: TextStyle(fontSize: 13, color: t.dim),
                    ),
                  )
                : ListView.separated(
                    padding: const EdgeInsets.all(10),
                    itemCount: runs.length,
                    separatorBuilder: (_, _) => const SizedBox(height: 6),
                    itemBuilder: (context, index) {
                      final run = runs[index];
                      final selected = _selected?.id == run.id;
                      return InkWell(
                        borderRadius: BorderRadius.circular(10),
                        onTap: () => setState(() {
                          _selected = run;
                          _result = null;
                        }),
                        child: Container(
                          padding: const EdgeInsets.all(10),
                          decoration: BoxDecoration(
                            color: selected ? t.primarySoft : t.bg,
                            borderRadius: BorderRadius.circular(10),
                            border: Border.all(
                              color: selected ? t.primary : t.border,
                            ),
                          ),
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.start,
                            children: [
                              Row(
                                children: [
                                  Expanded(
                                    child: Text(
                                      matrixKindLabel(run.kind),
                                      style: TextStyle(
                                        fontSize: 12.5,
                                        fontWeight: FontWeight.w600,
                                        color: selected ? t.primaryInk : t.ink,
                                      ),
                                    ),
                                  ),
                                  Text(
                                    '${run.durationMs} ms',
                                    style: TextStyle(
                                      fontSize: 11,
                                      color: t.faint,
                                    ),
                                  ),
                                ],
                              ),
                              const SizedBox(height: 4),
                              Text(
                                '通过 ${run.passed} · 失败 ${run.failed} · 跳过 ${run.skipped}',
                                style: TextStyle(
                                  fontSize: 11.5,
                                  color: run.failed > 0 ? t.danger : t.dim,
                                ),
                              ),
                              if (run.createdAt != null) ...[
                                const SizedBox(height: 2),
                                Text(
                                  _stamp(run.createdAt!),
                                  style: TextStyle(
                                    fontSize: 11,
                                    color: t.faint,
                                  ),
                                ),
                              ],
                            ],
                          ),
                        ),
                      );
                    },
                  ),
          ),
        ],
      ),
    );
  }

  static String _stamp(DateTime value) {
    final local = value.toLocal();
    String two(int number) => number.toString().padLeft(2, '0');
    return '${local.year}-${two(local.month)}-${two(local.day)} '
        '${two(local.hour)}:${two(local.minute)}:${two(local.second)}';
  }
}
