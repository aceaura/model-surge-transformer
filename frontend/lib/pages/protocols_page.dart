import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/collapsible_section.dart';
import '../ui/feedback.dart';
import '../ui/page_header.dart';
import '../ui/summary_band.dart';

/// 注册表方向矩阵 + 每协议出站 Capabilities 快照。
/// 未声明（false）的能力显式灰标，避免把「装不下」误读成「没查到」。
class ProtocolsPage extends StatefulWidget {
  const ProtocolsPage({
    super.key,
    required this.client,
    required this.onOpenSettings,
    this.active = true,
  });

  final ApiClient client;
  final VoidCallback onOpenSettings;
  final bool active;

  @override
  State<ProtocolsPage> createState() => _ProtocolsPageState();
}

class _ProtocolsPageState extends State<ProtocolsPage> {
  List<ProtocolInfo>? _protocols;
  Object? _error;
  bool _refreshing = false;

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void didUpdateWidget(ProtocolsPage oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (!oldWidget.active && widget.active) _load();
  }

  Future<void> _load() async {
    setState(() {
      _refreshing = true;
      _error = null;
    });
    try {
      final protocols = await widget.client.listProtocols();
      if (!mounted) return;
      setState(() => _protocols = protocols);
    } catch (error) {
      if (mounted) setState(() => _error = error);
    } finally {
      if (mounted) setState(() => _refreshing = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final protocols = _protocols;
    if (protocols == null && _error == null) {
      return const Center(child: CircularProgressIndicator());
    }
    if (protocols == null) {
      return ErrorPanel(
        error: _error!,
        onRetry: _load,
        onOpenSettings: widget.onOpenSettings,
      );
    }
    final inboundCount = protocols.where((p) => p.inbound).length;
    final outboundCount = protocols.where((p) => p.outbound).length;
    return Column(
      children: [
        PageHeader(
          title: '协议矩阵',
          count: protocols.length,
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
          summary: '注册表 ${protocols.length} 个协议',
          stats: [
            BandStat('入站', inboundCount, tone: BandTone.primary),
            BandStat('出站', outboundCount, tone: BandTone.success),
          ],
          description: '方向与能力来自内核注册表枚举（4 入 4 出全双向）',
        ),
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
                TextButton(onPressed: _load, child: const Text('重试')),
              ],
            ),
          ),
        Expanded(
          child: ListView(
            padding: const EdgeInsets.fromLTRB(24, 0, 24, 24),
            children: [
              _directionMatrix(protocols),
              const SizedBox(height: 14),
              for (final protocol in protocols) ...[
                _capsSection(protocol),
                const SizedBox(height: 12),
              ],
            ],
          ),
        ),
      ],
    );
  }

  Widget _directionMatrix(List<ProtocolInfo> protocols) {
    final t = context.tokens;
    Widget header(String label, [TextAlign align = TextAlign.left]) => Padding(
      padding: const EdgeInsets.symmetric(horizontal: 20, vertical: 12),
      child: Text(
        label,
        textAlign: align,
        style: TextStyle(
          fontSize: 12,
          fontWeight: FontWeight.w600,
          color: t.dim,
        ),
      ),
    );
    return Container(
      key: const Key('protocols-direction-matrix'),
      width: double.infinity,
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(AppConst.radiusCard),
      ),
      clipBehavior: Clip.antiAlias,
      child: Table(
        columnWidths: const {
          0: FlexColumnWidth(2.4),
          1: FlexColumnWidth(),
          2: FlexColumnWidth(),
        },
        border: TableBorder(horizontalInside: BorderSide(color: t.border)),
        defaultVerticalAlignment: TableCellVerticalAlignment.middle,
        children: [
          TableRow(
            decoration: BoxDecoration(color: t.bg),
            children: [
              header('协议'),
              header('入站', TextAlign.center),
              header('出站', TextAlign.center),
            ],
          ),
          for (final protocol in protocols)
            TableRow(
              children: [
                Padding(
                  padding: const EdgeInsets.symmetric(
                    horizontal: 20,
                    vertical: 13,
                  ),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        protocolLabel(protocol.name),
                        style: TextStyle(
                          fontSize: 12.5,
                          fontWeight: FontWeight.w600,
                          color: t.ink,
                        ),
                      ),
                      const SizedBox(height: 2),
                      Text(
                        protocol.name,
                        style: TextStyle(
                          fontSize: 11.5,
                          fontFamily: AppConst.fontMono,
                          color: t.dim,
                        ),
                      ),
                    ],
                  ),
                ),
                Center(child: _directionMark(protocol.inbound, '入站')),
                Center(child: _directionMark(protocol.outbound, '出站')),
              ],
            ),
        ],
      ),
    );
  }

  Widget _directionMark(bool registered, String direction) {
    final t = context.tokens;
    if (registered) {
      return Tooltip(
        message: '已注册$direction',
        child: Icon(Icons.check_circle, size: 18, color: t.success),
      );
    }
    return Tooltip(
      message: '未注册$direction',
      child: Icon(Icons.remove_circle_outline, size: 18, color: t.faint),
    );
  }

  Widget _capsSection(ProtocolInfo protocol) {
    final keys = protocol.caps.keys.toList()..sort();
    final declared = protocol.caps.values.where((value) => value).length;
    return CollapsibleSection(
      key: Key('caps-section-${protocol.name}'),
      icon: Icons.tune_outlined,
      title: protocolLabel(protocol.name),
      subtitle: protocol.outbound
          ? '出站能力快照 · 已声明 $declared / ${keys.length}'
          : '未注册出站，无能力快照',
      child: protocol.outbound
          ? Wrap(
              spacing: 8,
              runSpacing: 8,
              children: [
                for (final key in keys)
                  _capChip(protocol.name, key, protocol.caps[key] ?? false),
              ],
            )
          : Text(
              '该协议仅作入站解码，不产出目标 wire body。',
              style: TextStyle(fontSize: 12, color: context.tokens.dim),
            ),
    );
  }

  Widget _capChip(String protocol, String key, bool declared) {
    final t = context.tokens;
    final label = capabilityLabel(key);
    return Container(
      key: Key('cap-$protocol-$key'),
      padding: const EdgeInsets.symmetric(horizontal: 9, vertical: 4),
      decoration: BoxDecoration(
        color: declared ? t.successSoft : t.bg,
        borderRadius: BorderRadius.circular(7),
        border: Border.all(color: declared ? t.success : t.border),
      ),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          Icon(
            declared ? Icons.check : Icons.remove,
            size: 13,
            color: declared ? t.success : t.faint,
          ),
          const SizedBox(width: 5),
          Text(
            declared ? label : '$label · 未声明',
            style: TextStyle(
              fontSize: 11.5,
              fontWeight: FontWeight.w500,
              color: declared ? t.success : t.faint,
            ),
          ),
        ],
      ),
    );
  }
}
