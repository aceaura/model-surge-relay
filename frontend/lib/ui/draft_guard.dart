import 'package:flutter/material.dart';

/// 可复用的脏草稿确认。只有确认放弃后才返回 true。
Future<bool> confirmDiscard(
  BuildContext context, {
  String action = '离开',
}) async {
  final confirmed = await showDialog<bool>(
    context: context,
    builder: (dialogContext) => AlertDialog(
      title: const Text('有未保存改动'),
      content: Text('$action将放弃当前未保存改动，是否继续？'),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(dialogContext).pop(false),
          child: const Text('继续编辑'),
        ),
        FilledButton(
          onPressed: () => Navigator.of(dialogContext).pop(true),
          child: const Text('放弃并离开'),
        ),
      ],
    ),
  );
  return confirmed ?? false;
}

/// 主壳按页面 id 调用对应守卫。IndexedStack 的 Offstage 页面不会自动响应
/// Navigator.pop，因此离开确认必须由主壳显式发起。
typedef DraftLeaveGuard = Future<bool> Function(String action);

class DraftGuardRegistry {
  final Map<String, DraftLeaveGuard> _guards = {};

  void register(String pageId, DraftLeaveGuard guard) {
    _guards[pageId] = guard;
  }

  void unregister(String pageId, DraftLeaveGuard guard) {
    if (_guards[pageId] == guard) _guards.remove(pageId);
  }

  Future<bool> confirmLeave(String pageId, String action) =>
      _guards[pageId]?.call(action) ?? Future.value(true);
}
