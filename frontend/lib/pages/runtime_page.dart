import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/feedback.dart';
import '../ui/hover_card.dart';
import '../ui/page_header.dart';
import '../ui/summary_band.dart';

/// 服务运行态：版本 / uptime / 累计计数 / 诊断丢弃计数 / 矩阵子集清单。
class RuntimePage extends StatefulWidget {
  const RuntimePage({
    super.key,
    required this.client,
    required this.onOpenSettings,
    this.active = true,
  });

  final ApiClient client;
  final VoidCallback onOpenSettings;
  final bool active;

  @override
  State<RuntimePage> createState() => _RuntimePageState();
}

class _RuntimePageState extends State<RuntimePage> {
  RuntimeInfo? _info;
  Object? _error;
  bool _refreshing = false;

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void didUpdateWidget(RuntimePage oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (!oldWidget.active && widget.active) _load();
  }

  Future<void> _load() async {
    setState(() {
      _refreshing = true;
      _error = null;
    });
    try {
      final info = await widget.client.runtime();
      if (!mounted) return;
      setState(() => _info = info);
    } catch (error) {
      if (mounted) setState(() => _error = error);
    } finally {
      if (mounted) setState(() => _refreshing = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final info = _info;
    if (info == null && _error == null) {
      return const Center(child: CircularProgressIndicator());
    }
    if (info == null) {
      return ErrorPanel(
        error: _error!,
        onRetry: _load,
        onOpenSettings: widget.onOpenSettings,
      );
    }
    final t = context.tokens;
    return Column(
      children: [
        PageHeader(
          title: '运行态',
          trailing: [
            if (_refreshing)
              const Padding(
                padding: EdgeInsets.only(right: 10),
                child: SizedBox(
                  width: 18,
                  height: 18,
                  child: CircularProgressIndicator(strokeWidth: 2),
                ),
              ),
            OutlinedButton.icon(
              onPressed: _refreshing ? null : _load,
              icon: const Icon(Icons.refresh, size: 17),
              label: const Text('刷新'),
            ),
          ],
        ),
        SummaryBand(
          summary: '服务版本 ${info.version}',
          stats: [
            BandStat('诊断', info.stats.diagnostics, tone: BandTone.primary),
            BandStat('dry-run', info.stats.dryRuns, tone: BandTone.success),
            BandStat('矩阵运行', info.stats.matrixRuns, tone: BandTone.violet),
          ],
          description: '计数来自 store 累计；诊断写入失败可见于丢弃计数',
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
                TextButton(onPressed: _load, child: const Text('重试')),
              ],
            ),
          ),
        Expanded(
          child: SingleChildScrollView(
            padding: const EdgeInsets.fromLTRB(24, 0, 24, 24),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                Wrap(
                  spacing: 14,
                  runSpacing: 14,
                  children: [
                    _card(
                      key: const Key('runtime-version-card'),
                      icon: Icons.verified_outlined,
                      label: '版本',
                      value: info.version,
                      caption: '内核与服务壳同版本发布',
                    ),
                    _card(
                      key: const Key('runtime-uptime-card'),
                      icon: Icons.timer_outlined,
                      label: '已运行',
                      value: _uptime(info.uptimeSeconds),
                      caption: '${info.uptimeSeconds} 秒',
                    ),
                    _card(
                      key: const Key('runtime-diagnostics-card'),
                      icon: Icons.report_gmailerrorred_outlined,
                      label: '诊断事件',
                      value: '${info.stats.diagnostics}',
                      caption: 'dry-run 与矩阵运行产生的有损诊断',
                    ),
                    _card(
                      key: const Key('runtime-dry-runs-card'),
                      icon: Icons.science_outlined,
                      label: 'dry-run 次数',
                      value: '${info.stats.dryRuns}',
                      caption: '转换预览累计提交',
                    ),
                    _card(
                      key: const Key('runtime-matrix-runs-card'),
                      icon: Icons.grid_on_outlined,
                      label: '矩阵运行次数',
                      value: '${info.stats.matrixRuns}',
                      caption: '含 request / shape / stream / clone',
                    ),
                    _card(
                      key: const Key('runtime-dropped-card'),
                      icon: Icons.warning_amber_outlined,
                      label: '丢弃诊断',
                      value: '${info.droppedDiags}',
                      caption: info.droppedDiags > 0
                          ? '有界队列溢出或写入失败，计数非零需关注'
                          : '诊断写入链路健康',
                      tone: info.droppedDiags > 0 ? t.warn : null,
                    ),
                  ],
                ),
                const SizedBox(height: 18),
                Container(
                  padding: const EdgeInsets.all(18),
                  decoration: BoxDecoration(
                    color: t.surface,
                    border: Border.all(color: t.border),
                    borderRadius: BorderRadius.circular(AppConst.radiusCard),
                  ),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        '可用矩阵子集',
                        style: TextStyle(
                          fontSize: 13,
                          fontWeight: FontWeight.w600,
                          color: t.ink,
                        ),
                      ),
                      const SizedBox(height: 10),
                      Wrap(
                        spacing: 8,
                        runSpacing: 8,
                        children: [
                          for (final kind in info.kinds)
                            StatusPill(
                              label: matrixKindLabel(kind),
                              color: t.primaryInk,
                              background: t.primarySoft,
                            ),
                        ],
                      ),
                    ],
                  ),
                ),
              ],
            ),
          ),
        ),
      ],
    );
  }

  Widget _card({
    required Key key,
    required IconData icon,
    required String label,
    required String value,
    required String caption,
    Color? tone,
  }) {
    final t = context.tokens;
    final color = tone ?? t.primaryInk;
    return SizedBox(
      width: 250,
      child: HoverCard(
        key: key,
        child: Padding(
          padding: const EdgeInsets.all(18),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Row(
                children: [
                  Icon(icon, size: 17, color: color),
                  const SizedBox(width: 8),
                  Text(
                    label,
                    style: TextStyle(fontSize: 12.5, color: t.dim),
                  ),
                ],
              ),
              const SizedBox(height: 10),
              Text(
                value,
                style: TextStyle(
                  fontSize: 22,
                  fontWeight: FontWeight.w700,
                  color: tone ?? t.ink,
                ),
              ),
              const SizedBox(height: 6),
              Text(
                caption,
                style: TextStyle(fontSize: 11.5, color: t.faint, height: 1.5),
              ),
            ],
          ),
        ),
      ),
    );
  }

  static String _uptime(int seconds) {
    final days = seconds ~/ 86400;
    final hours = seconds % 86400 ~/ 3600;
    final minutes = seconds % 3600 ~/ 60;
    final secs = seconds % 60;
    if (days > 0) return '$days 天 $hours 小时';
    if (hours > 0) return '$hours 小时 $minutes 分';
    if (minutes > 0) return '$minutes 分 $secs 秒';
    return '$secs 秒';
  }
}