/// JSON object 编辑控件；空内容按空对象处理，适用于 Upstream.headers。
library;

import 'dart:convert';

import 'package:flutter/material.dart';

import '../theme.dart';

(Map<String, dynamic>?, String?) parseJsonObject(String raw) {
  final text = raw.trim();
  if (text.isEmpty) return (<String, dynamic>{}, null);
  try {
    final decoded = jsonDecode(text);
    if (decoded is! Map<String, dynamic>) {
      return (null, '必须是 JSON 对象，例如 {"X-Region":"cn"}');
    }
    return (decoded, null);
  } on FormatException catch (e) {
    return (null, 'JSON 格式错误：${e.message}');
  }
}

String prettyJson(Map<String, dynamic>? value) => value == null || value.isEmpty
    ? ''
    : const JsonEncoder.withIndent('  ').convert(value);

class JsonField extends StatefulWidget {
  const JsonField({
    super.key,
    required this.label,
    required this.helper,
    required this.controller,
    required this.onValidityChanged,
    this.minLines = 3,
    this.maxLines = 6,
    this.showToolbar = false,
  });

  final String label;
  final String helper;
  final TextEditingController controller;
  final ValueChanged<bool> onValidityChanged;
  final int minLines;
  final int maxLines;
  final bool showToolbar;

  @override
  State<JsonField> createState() => _JsonFieldState();
}

class _JsonFieldState extends State<JsonField> {
  String? _error;
  late String _resetText = widget.controller.text;

  @override
  void initState() {
    super.initState();
    widget.controller.addListener(_validate);
    _validate();
  }

  @override
  void didUpdateWidget(JsonField oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.controller != widget.controller) {
      oldWidget.controller.removeListener(_validate);
      widget.controller.addListener(_validate);
      _resetText = widget.controller.text;
      _validate();
    }
  }

  @override
  void dispose() {
    widget.controller.removeListener(_validate);
    super.dispose();
  }

  void _validate() {
    final (_, error) = parseJsonObject(widget.controller.text);
    final changed = error != _error;
    setState(() => _error = error);
    if (changed) widget.onValidityChanged(error == null);
  }

  void _replaceText(String text) {
    widget.controller.value = TextEditingValue(
      text: text,
      selection: TextSelection.collapsed(offset: text.length),
    );
  }

  void _format() {
    final (value, error) = parseJsonObject(widget.controller.text);
    if (error != null || value == null) return;
    _replaceText(prettyJson(value));
  }

  Widget _toolbar() {
    final t = context.tokens;
    final hasText = widget.controller.text.trim().isNotEmpty;
    final changed = widget.controller.text != _resetText;
    final style = TextButton.styleFrom(
      minimumSize: const Size(0, 32),
      padding: const EdgeInsets.symmetric(horizontal: 9),
      tapTargetSize: MaterialTapTargetSize.shrinkWrap,
      textStyle: const TextStyle(fontSize: 12, fontWeight: FontWeight.w600),
    );
    return Row(
      children: [
        Icon(Icons.data_object, size: 17, color: t.primaryInk),
        const SizedBox(width: 7),
        Expanded(
          child: Text(
            widget.label,
            style: TextStyle(
              fontSize: 12.5,
              fontWeight: FontWeight.w600,
              color: t.dim,
            ),
          ),
        ),
        TextButton.icon(
          key: ValueKey('json-field-format-${widget.label}'),
          style: style,
          onPressed: hasText && _error == null ? _format : null,
          icon: const Icon(Icons.auto_fix_high_outlined, size: 15),
          label: const Text('格式化'),
        ),
        const SizedBox(width: 2),
        TextButton.icon(
          key: ValueKey('json-field-reset-${widget.label}'),
          style: style,
          onPressed: changed ? () => _replaceText(_resetText) : null,
          icon: const Icon(Icons.restart_alt_outlined, size: 16),
          label: const Text('重置'),
        ),
      ],
    );
  }

  @override
  Widget build(BuildContext context) {
    final field = TextField(
      controller: widget.controller,
      minLines: widget.minLines,
      maxLines: widget.maxLines,
      style: const TextStyle(fontFamily: AppConst.fontMono, fontSize: 12.5),
      decoration: InputDecoration(
        labelText: widget.showToolbar ? null : widget.label,
        helperText: widget.helper,
        errorText: _error,
        border: const OutlineInputBorder(),
        alignLabelWithHint: true,
      ),
    );
    if (!widget.showToolbar) return field;
    return Column(
      mainAxisSize: MainAxisSize.min,
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [_toolbar(), const SizedBox(height: 7), field],
    );
  }
}
