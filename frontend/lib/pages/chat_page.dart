import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../api_client.dart';
import '../attachments/image_source.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/feedback.dart';
import '../ui/page_header.dart';
import '../ui/styled_dropdown.dart';

/// 管理台非流式对话。底部选择每次发送的下游与协议，消息及错误以服务端记录为准。
class ChatPage extends StatefulWidget {
  const ChatPage({
    super.key,
    required this.client,
    this.onOpenLog,
    this.active = true,
    this.imageSource,
  });

  final ApiClient client;
  final ValueChanged<LogFilter>? onOpenLog;
  final bool active;
  final ImageSource? imageSource;

  @override
  State<ChatPage> createState() => _ChatPageState();
}

class _ChatPageState extends State<ChatPage> {
  final _input = TextEditingController();
  final _scroll = ScrollController();
  final Map<String, String> _effortByRoute = {};

  List<ChatSession>? _sessions;
  List<Downstream> _downstreams = const [];
  List<Policy> _policies = const [];
  List<ChatMessage>? _messages;
  List<PendingImage> _pending = [];
  String? _selectedId;
  String? _newDownstreamId;
  String? _newProtocol;
  String _effort = '';
  Object? _loadError;
  Object? _messageError;
  bool _loading = false;
  bool _sessionBusy = false;
  bool _sending = false;
  int _messageRevision = 0;

  ChatSession? get _selected {
    final id = _selectedId;
    if (id == null) return null;
    for (final session in _sessions ?? const <ChatSession>[]) {
      if (session.id == id) return session;
    }
    return null;
  }

  List<Downstream> get _enabledDownstreams =>
      _downstreams.where((item) => item.enabled).toList(growable: false);

  ImageSource get _imageSource => widget.imageSource ?? SystemImageSource();

  @override
  void initState() {
    super.initState();
    if (widget.active) _load();
  }

  @override
  void didUpdateWidget(ChatPage oldWidget) {
    super.didUpdateWidget(oldWidget);
    if ((!oldWidget.active && widget.active) ||
        oldWidget.client != widget.client) {
      _load();
    }
  }

  @override
  void dispose() {
    _messageRevision++;
    _input.dispose();
    _scroll.dispose();
    super.dispose();
  }

  Future<void> _load() async {
    if (_loading || _sending || _sessionBusy) return;
    _loading = true;
    _messageRevision++;
    setState(() {
      _loadError = null;
      _messageError = null;
    });
    try {
      final results = await Future.wait<Object>([
        widget.client.listChatSessions(),
        widget.client.listDownstreams(),
        widget.client.listPolicies(),
      ]);
      final sessions = results[0] as List<ChatSession>;
      final downstreams = results[1] as List<Downstream>;
      final summaries = results[2] as List<Policy>;
      final usedPolicyIds = downstreams
          .where((item) => item.enabled)
          .map((item) => item.policyId)
          .toSet();
      final policies = await Future.wait<Policy>([
        for (final summary in summaries)
          usedPolicyIds.contains(summary.id)
              ? widget.client.getPolicy(summary.id)
              : Future.value(summary),
      ]);
      if (!mounted) return;
      final enabled = downstreams.where((item) => item.enabled).toList();
      final selectedExists = sessions.any((item) => item.id == _selectedId);
      final selectedId = selectedExists
          ? _selectedId
          : sessions.isEmpty
          ? null
          : sessions.first.id;
      ChatSession? selectedSession;
      for (final session in sessions) {
        if (session.id == selectedId) {
          selectedSession = session;
          break;
        }
      }
      final sessionDownstreamId = selectedSession?.downstreamId;
      final hasSessionRoute =
          sessionDownstreamId != null && sessionDownstreamId.isNotEmpty;
      final firstDownstream = enabled.isEmpty ? null : enabled.first;
      final newDownstreamExists = enabled.any(
        (item) => item.id == _newDownstreamId,
      );
      final newDownstreamId = hasSessionRoute
          ? sessionDownstreamId
          : newDownstreamExists
          ? _newDownstreamId
          : firstDownstream?.id;
      final supported = _protocolsFor(newDownstreamId, downstreams, policies);
      final sessionProtocol = selectedSession?.protocol ?? '';
      final newProtocol = hasSessionRoute && sessionProtocol.isNotEmpty
          ? sessionProtocol
          : supported.contains(_newProtocol)
          ? _newProtocol
          : supported.isEmpty
          ? null
          : supported.first;
      setState(() {
        _sessions = sessions;
        _downstreams = downstreams;
        _policies = policies;
        _selectedId = selectedId;
        _newDownstreamId = newDownstreamId;
        _newProtocol = newProtocol;
        _messages = selectedId == null ? const [] : null;
        _restoreEffort();
      });
      final selected = _selected;
      if (selected != null) await _loadMessages(selected.id);
    } catch (error) {
      if (mounted) setState(() => _loadError = error);
    } finally {
      if (mounted) setState(() => _loading = false);
      _loading = false;
    }
  }

  List<String> _protocolsFor(
    String? downstreamId, [
    List<Downstream>? downstreams,
    List<Policy>? policies,
  ]) {
    if (downstreamId == null) return const [];
    final allDownstreams = downstreams ?? _downstreams;
    final allPolicies = policies ?? _policies;
    Downstream? downstream;
    for (final item in allDownstreams) {
      if (item.id == downstreamId) {
        downstream = item;
        break;
      }
    }
    if (downstream == null || !downstream.enabled) return const [];
    Policy? policy;
    for (final item in allPolicies) {
      if (item.id == downstream.policyId) {
        policy = item;
        break;
      }
    }
    if (policy == null || !policy.enabled) return const [];
    final supported = <String>{
      for (final binding in policy.upstreams)
        if (binding.enabled && binding.upstream.enabled)
          binding.upstream.protocol,
    };
    return protocols.where(supported.contains).toList(growable: false);
  }

  List<String> get _effortOptions =>
      _effortsFor(_newDownstreamId, _newProtocol);

  String _effortRouteKey(String? downstreamId, String? protocol) =>
      '${downstreamId ?? ''}|${protocol ?? ''}';

  /// 路由切换/加载会话时按“下游|协议”恢复上次显式档或自动（空串）偏好。
  void _restoreEffort() {
    _effort =
        _effortByRoute[_effortRouteKey(_newDownstreamId, _newProtocol)] ?? '';
  }

  bool get _hasContextImages =>
      _pending.isNotEmpty ||
      (_messages ?? const <ChatMessage>[]).any(
        (message) => message.role != 'error' && message.attachments.isNotEmpty,
      );

  List<Upstream> _candidateUpstreams(String? downstreamId, String? protocol) {
    if (downstreamId == null || protocol == null) return const [];
    Downstream? downstream;
    for (final item in _downstreams) {
      if (item.id == downstreamId) {
        downstream = item;
        break;
      }
    }
    if (downstream == null || !downstream.enabled) return const [];
    Policy? policy;
    for (final item in _policies) {
      if (item.id == downstream.policyId) {
        policy = item;
        break;
      }
    }
    if (policy == null || !policy.enabled) return const [];
    return [
      for (final binding in policy.upstreams)
        if (binding.enabled &&
            binding.upstream.enabled &&
            binding.upstream.protocol == protocol)
          binding.upstream,
    ];
  }

  /// 显式档候选取可承接成员的档名并集（含已知原生 levels），不再做交集或 effort_enabled 过滤。
  List<String> _effortsFor(String? downstreamId, String? protocol) {
    final hasImages = _hasContextImages;
    final names = <String>{};
    for (final upstream in _candidateUpstreams(downstreamId, protocol)) {
      if (hasImages && upstream.capabilities.vision != triSupported) continue;
      for (final entry in upstream.efforts) {
        if (entry.name.isNotEmpty) names.add(entry.name);
      }
      final reasoning = upstream.capabilities.reasoning;
      if (reasoning.levelsKnown) {
        for (final level in reasoning.levels ?? const <String>[]) {
          if (level.isNotEmpty) names.add(level);
        }
      }
    }
    return names.toList()..sort();
  }

  bool _memberSupportsExplicitEffort(Upstream upstream, String name) {
    String? mappedValue;
    var inEfforts = false;
    for (final entry in upstream.efforts) {
      if (entry.name == name) {
        inEfforts = true;
        mappedValue = entry.value;
        break;
      }
    }
    final reasoning = upstream.capabilities.reasoning;
    final inLevels =
        reasoning.levelsKnown &&
        (reasoning.levels ?? const <String>[]).contains(name);
    if (!inEfforts && !inLevels) return false;
    final isOff =
        name.toLowerCase() == 'none' ||
        mappedValue?.trim().toLowerCase() == 'none';
    if (isOff) {
      return reasoning.supportsOff == triSupported &&
          upstream.effortOff != 'omit' &&
          upstream.effortFormat != 'gemini_level' &&
          upstream.effortFormat != 'gemini_budget';
    }
    return upstream.effortFormat != 'anthropic_off';
  }

  bool _isExplicitEffortCompatible(String name) {
    if (name.isEmpty) return true;
    final hasImages = _hasContextImages;
    for (final upstream in _candidateUpstreams(
      _newDownstreamId,
      _newProtocol,
    )) {
      if (hasImages && upstream.capabilities.vision != triSupported) continue;
      if (_memberSupportsExplicitEffort(upstream, name)) return true;
    }
    return false;
  }

  bool get _effortConflict =>
      _effort.isNotEmpty &&
      _newProtocol != null &&
      _newProtocol!.isNotEmpty &&
      !_isExplicitEffortCompatible(_effort);

  Future<void> _loadMessages(String sessionId) async {
    final revision = ++_messageRevision;
    setState(() {
      _messages = null;
      _messageError = null;
    });
    try {
      final messages = await widget.client.listChatMessages(sessionId);
      if (!mounted ||
          revision != _messageRevision ||
          _selectedId != sessionId) {
        return;
      }
      setState(() => _messages = messages);
      _scrollToEnd();
    } catch (error) {
      if (mounted && revision == _messageRevision && _selectedId == sessionId) {
        setState(() => _messageError = error);
      }
    }
  }

  void _selectSession(ChatSession session) {
    if (_sending || _sessionBusy || session.id == _selectedId) return;
    setState(() {
      _selectedId = session.id;
      _syncRouteSelection(session);
    });
    _loadMessages(session.id);
  }

  void _syncRouteSelection(ChatSession session) {
    final downstreamId = session.downstreamId;
    if (downstreamId != null && downstreamId.isNotEmpty) {
      _newDownstreamId = downstreamId;
      _newProtocol = session.protocol;
      _restoreEffort();
      return;
    }
    final enabled = _enabledDownstreams;
    if (!enabled.any((item) => item.id == _newDownstreamId)) {
      _newDownstreamId = enabled.isEmpty ? null : enabled.first.id;
    }
    final supported = _protocolsFor(_newDownstreamId);
    if (!supported.contains(_newProtocol)) {
      _newProtocol = supported.isEmpty ? null : supported.first;
    }
    _restoreEffort();
  }

  Future<void> _newSession() async {
    if (_sessionBusy || _sending) return;
    setState(() => _sessionBusy = true);
    try {
      final session = await widget.client.createChatSession();
      if (!mounted) return;
      _messageRevision++;
      setState(() {
        _sessions = [session, ...?_sessions];
        _selectedId = session.id;
        _messages = const [];
        _messageError = null;
        _syncRouteSelection(session);
      });
    } catch (error) {
      if (mounted) showError(context, error);
    } finally {
      if (mounted) setState(() => _sessionBusy = false);
    }
  }

  Future<void> _renameSession(ChatSession session) async {
    if (_sessionBusy || _sending) return;
    final title = await showDialog<String>(
      context: context,
      builder: (_) => _RenameSessionDialog(initialTitle: session.title),
    );
    if (title == null || title == session.title || !mounted) return;
    setState(() => _sessionBusy = true);
    try {
      await widget.client.renameChatSession(session.id, title);
      if (!mounted) return;
      setState(() {
        _sessions = [
          for (final item in _sessions ?? const <ChatSession>[])
            if (item.id == session.id)
              ChatSession(
                id: item.id,
                title: title,
                downstreamId: item.downstreamId,
                protocol: item.protocol,
                createdAt: item.createdAt,
                updatedAt: DateTime.now(),
              )
            else
              item,
        ];
      });
    } catch (error) {
      if (mounted) showError(context, error);
    } finally {
      if (mounted) setState(() => _sessionBusy = false);
    }
  }

  Future<void> _deleteSession(ChatSession session) async {
    if (_sessionBusy || _sending) return;
    final confirmed = await confirm(
      context,
      title: '删除会话 ${session.title}？',
      message: '会话及全部消息将被永久删除。',
      confirmLabel: '确认删除',
    );
    if (!confirmed || !mounted) return;
    setState(() => _sessionBusy = true);
    try {
      await widget.client.deleteChatSession(session.id);
      if (!mounted) return;
      final remaining = [
        for (final item in _sessions ?? const <ChatSession>[])
          if (item.id != session.id) item,
      ];
      final deletedSelected = _selectedId == session.id;
      _messageRevision++;
      setState(() {
        _sessions = remaining;
        if (deletedSelected) {
          _selectedId = remaining.isEmpty ? null : remaining.first.id;
          _messages = remaining.isEmpty ? const [] : null;
          _messageError = null;
        }
      });
      if (deletedSelected && _selectedId != null) {
        await _loadMessages(_selectedId!);
      }
    } catch (error) {
      if (mounted) showError(context, error);
    } finally {
      if (mounted) setState(() => _sessionBusy = false);
    }
  }

  Future<void> _clearMessages() async {
    final session = _selected;
    if (session == null || _sessionBusy || _sending) return;
    final confirmed = await confirm(
      context,
      title: '清除当前消息？',
      message: '保留会话标题、下游与协议，仅删除全部消息。',
      confirmLabel: '确认清除',
    );
    if (!confirmed || !mounted) return;
    setState(() => _sessionBusy = true);
    try {
      await widget.client.clearChatMessages(session.id);
      if (!mounted || _selectedId != session.id) return;
      setState(() {
        _messages = const [];
        _messageError = null;
      });
    } catch (error) {
      if (mounted) showError(context, error);
    } finally {
      if (mounted) setState(() => _sessionBusy = false);
    }
  }

  KeyEventResult _onInputKey(FocusNode node, KeyEvent event) {
    if (event is! KeyDownEvent) return KeyEventResult.ignored;
    if (event.logicalKey == LogicalKeyboardKey.keyV &&
        HardwareKeyboard.instance.isControlPressed) {
      _pasteFromClipboard();
      return KeyEventResult.handled;
    }
    if (event.logicalKey != LogicalKeyboardKey.enter &&
        event.logicalKey != LogicalKeyboardKey.numpadEnter) {
      return KeyEventResult.ignored;
    }
    if (HardwareKeyboard.instance.isShiftPressed) {
      _insertTextAtCursor('\n');
      return KeyEventResult.handled;
    }
    if (_canSend) {
      _send();
      return KeyEventResult.handled;
    }
    return KeyEventResult.ignored;
  }

  void _insertTextAtCursor(String text) {
    final value = _input.value;
    final selection = value.selection;
    final start = selection.isValid ? selection.start : value.text.length;
    final end = selection.isValid ? selection.end : value.text.length;
    _input.value = TextEditingValue(
      text: value.text.replaceRange(start, end, text),
      selection: TextSelection.collapsed(offset: start + text.length),
    );
    setState(() {});
  }

  Future<void> _pasteFromClipboard() async {
    PendingImage? image;
    try {
      image = await _imageSource.readClipboard();
    } catch (_) {
      image = null;
    }
    if (!mounted) return;
    if (image != null) {
      _addPending([image]);
      return;
    }
    try {
      final data = await Clipboard.getData(Clipboard.kTextPlain);
      if (!mounted) return;
      final text = data?.text;
      if (text != null && text.isNotEmpty) _insertTextAtCursor(text);
    } catch (error) {
      if (mounted) showError(context, error);
    }
  }

  Future<void> _pickImages() async {
    try {
      final images = await _imageSource.pickFiles();
      if (!mounted || images.isEmpty) return;
      _addPending(images);
    } catch (error) {
      if (mounted) showError(context, error);
    }
  }

  void _addPending(Iterable<PendingImage> images) {
    final accepted = <PendingImage>[];
    final errors = <String>[];
    var overLimit = 0;
    var index = 0;
    for (final image in images) {
      index++;
      final reason = pendingImageError(image);
      if (reason != null) {
        errors.add('第 $index 张图片已忽略：$reason');
        continue;
      }
      if (_pending.length + accepted.length >= maxPendingImages) {
        overLimit++;
        continue;
      }
      accepted.add(image);
    }
    if (overLimit > 0) {
      errors.add('最多只能添加 $maxPendingImages 张图片，超出的 $overLimit 张已忽略');
    }
    if (accepted.isNotEmpty) {
      setState(() => _pending = [..._pending, ...accepted]);
    }
    if (errors.isNotEmpty && mounted) {
      showError(context, errors.join('\n'));
    }
  }

  void _removePending(int index) {
    if (index < 0 || index >= _pending.length) return;
    setState(() {
      _pending = [
        for (var i = 0; i < _pending.length; i++)
          if (i != index) _pending[i],
      ];
    });
  }

  bool get _canSend =>
      !_sending &&
      !_sessionBusy &&
      _messages != null &&
      _selected != null &&
      _newDownstreamId != null &&
      _newDownstreamId!.isNotEmpty &&
      _newProtocol != null &&
      _newProtocol!.isNotEmpty &&
      (_input.text.trim().isNotEmpty || _pending.isNotEmpty) &&
      !_effortConflict;

  void _restoreDraft(String content, List<PendingImage> pending) {
    if (_input.text.isEmpty) {
      _input.value = TextEditingValue(
        text: content,
        selection: TextSelection.collapsed(offset: content.length),
      );
    }
    if (_pending.isEmpty && pending.isNotEmpty) {
      _pending = List<PendingImage>.from(pending);
    }
  }

  Future<void> _send() async {
    final session = _selected;
    final content = _input.text;
    final downstreamId = _newDownstreamId;
    final protocol = _newProtocol;
    final effort = _effort;
    final pendingSnapshot = List<PendingImage>.from(_pending);
    if (session == null ||
        (content.trim().isEmpty && pendingSnapshot.isEmpty) ||
        downstreamId == null ||
        downstreamId.isEmpty ||
        protocol == null ||
        protocol.isEmpty ||
        _sending ||
        _sessionBusy ||
        _messages == null ||
        _effortConflict) {
      return;
    }
    final attachments = [
      for (final image in pendingSnapshot)
        ChatAttachment(mime: image.mime, data: base64Encode(image.bytes)),
    ];
    // History is known non-null; invalidate any in-flight _loadMessages response
    // so it cannot overwrite the optimistic + server-returned message list.
    final previous = List<ChatMessage>.from(_messages!);
    ++_messageRevision;
    final optimistic = ChatMessage(
      id: -DateTime.now().microsecondsSinceEpoch,
      sessionId: session.id,
      role: 'user',
      content: content,
      attachments: attachments,
      createdAt: DateTime.now(),
    );
    setState(() {
      _sending = true;
      _messageError = null;
      _input.clear();
      _pending = [];
      _messages = [...previous, optimistic];
    });
    _scrollToEnd();
    try {
      final result = await widget.client.sendChatMessage(
        session.id,
        content,
        downstreamId: downstreamId,
        protocol: protocol,
        effort: effort,
        attachments: attachments,
      );
      if (!mounted || _selectedId != session.id) return;
      final failed = result.any((message) => message.role == 'error');
      setState(() {
        _messages = [...previous, ...result];
        if (failed) _restoreDraft(content, pendingSnapshot);
        _sessions = [
          for (final item in _sessions ?? const <ChatSession>[])
            if (item.id == session.id)
              ChatSession(
                id: item.id,
                title: session.title == '新对话'
                    ? _autoTitle(content, hasImages: attachments.isNotEmpty)
                    : item.title,
                downstreamId: downstreamId,
                protocol: protocol,
                createdAt: item.createdAt,
                updatedAt: DateTime.now(),
              )
            else
              item,
        ];
      });
    } catch (error) {
      if (!mounted || _selectedId != session.id) return;
      setState(() {
        _messages = [
          ...previous,
          optimistic,
          ChatMessage(
            id: optimistic.id - 1,
            sessionId: session.id,
            role: 'error',
            content: '对话请求失败：${describeError(error)}',
            createdAt: DateTime.now(),
          ),
        ];
        _restoreDraft(content, pendingSnapshot);
      });
    } finally {
      if (mounted) setState(() => _sending = false);
      _scrollToEnd();
    }
  }

  String _autoTitle(String content, {bool hasImages = false}) {
    final trimmed = content.trim();
    if (trimmed.isEmpty) return hasImages ? '图片对话' : '';
    return String.fromCharCodes(trimmed.runes.take(24));
  }

  void _scrollToEnd() {
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted ||
          !_scroll.hasClients ||
          !_scroll.position.hasContentDimensions) {
        return;
      }
      _scroll.animateTo(
        _scroll.position.maxScrollExtent,
        duration: const Duration(milliseconds: 180),
        curve: Curves.easeOut,
      );
    });
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    if (_sessions == null && _loadError != null) {
      return ErrorPanel(error: _loadError!, onRetry: _load);
    }
    if (_sessions == null) {
      return const Center(child: CircularProgressIndicator());
    }
    return Row(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        SizedBox(
          key: const Key('chat-session-sidebar'),
          width: 250,
          child: _sidebar(),
        ),
        VerticalDivider(width: 1, thickness: 1, color: t.border),
        Expanded(
          child: Column(
            children: [
              PageHeader(
                title: _selected?.title ?? '对话',
                trailing: [
                  OutlinedButton.icon(
                    key: const Key('chat-clear-messages'),
                    onPressed:
                        _selected == null ||
                            _sending ||
                            _sessionBusy ||
                            (_messages?.isEmpty ?? true)
                        ? null
                        : _clearMessages,
                    icon: const Icon(Icons.delete_sweep_outlined, size: 15),
                    label: const Text('清除'),
                  ),
                ],
              ),
              Divider(height: 1, color: t.border),
              Expanded(child: _conversation()),
              _inputCard(),
            ],
          ),
        ),
      ],
    );
  }

  Widget _sidebar() {
    final t = context.tokens;
    final sessions = _sessions ?? const <ChatSession>[];
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Padding(
          padding: const EdgeInsets.fromLTRB(18, 18, 18, 10),
          child: Row(
            children: [
              Text(
                '对话',
                style: TextStyle(
                  fontSize: 15,
                  fontWeight: FontWeight.w600,
                  color: t.ink,
                ),
              ),
              const Spacer(),
              Text(
                '${sessions.length} 个',
                style: TextStyle(fontSize: 12, color: t.faint),
              ),
            ],
          ),
        ),
        Padding(
          padding: const EdgeInsets.fromLTRB(14, 0, 14, 10),
          child: OutlinedButton.icon(
            key: const Key('chat-new-session'),
            onPressed: _sessionBusy || _sending ? null : _newSession,
            icon: const Icon(Icons.add_rounded, size: 15),
            label: const Text('新对话'),
          ),
        ),
        Expanded(
          child: ListView(
            padding: const EdgeInsets.fromLTRB(14, 0, 14, 14),
            children: [
              for (final session in sessions)
                _SessionRow(
                  session: session,
                  selected: session.id == _selectedId,
                  enabled: !_sending && !_sessionBusy,
                  onSelect: () => _selectSession(session),
                  onRename: () => _renameSession(session),
                  onDelete: () => _deleteSession(session),
                ),
            ],
          ),
        ),
      ],
    );
  }

  Widget _conversation() {
    final t = context.tokens;
    final session = _selected;
    if (session == null) {
      return Center(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(Icons.chat_bubble_outline_rounded, size: 42, color: t.faint),
            const SizedBox(height: 12),
            Text(
              '暂无对话，开一个新会话试试',
              style: TextStyle(fontSize: 13, color: t.faint),
            ),
            const SizedBox(height: 16),
            FilledButton(
              key: const Key('chat-empty-new-session'),
              onPressed: _sessionBusy || _sending ? null : _newSession,
              child: const Text('新对话'),
            ),
          ],
        ),
      );
    }
    if (_messageError != null) {
      return ErrorPanel(
        error: _messageError!,
        onRetry: () => _loadMessages(session.id),
      );
    }
    final messages = _messages;
    if (messages == null) {
      return const Center(child: CircularProgressIndicator());
    }
    if (messages.isEmpty && !_sending) {
      return Center(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(Icons.forum_outlined, size: 40, color: t.faint),
            const SizedBox(height: 12),
            Text(
              '向当前模型提问，支持 Ctrl+V 粘贴截图',
              style: TextStyle(fontSize: 13, color: t.faint),
            ),
          ],
        ),
      );
    }
    return ListView(
      key: const Key('chat-message-list'),
      controller: _scroll,
      padding: const EdgeInsets.fromLTRB(24, 20, 24, 12),
      children: [
        for (final message in messages)
          _MessageBubble(
            key: ValueKey('chat-message-${message.id}'),
            message: message,
            onCopy: () => showInfo(context, '代码已复制'),
            onOpenLog: widget.onOpenLog,
          ),
        if (_sending) const _ThinkingBubble(),
      ],
    );
  }

  String _downstreamLabel(String? id) {
    for (final downstream in _downstreams) {
      if (downstream.id == id) return downstream.name;
    }
    return id ?? '未绑定下游';
  }

  Widget _pendingThumb(int index) {
    final t = context.tokens;
    final image = _pending[index];
    return SizedBox(
      width: 62,
      height: 62,
      child: Stack(
        clipBehavior: Clip.none,
        children: [
          InkWell(
            key: Key('chat-pending-image-$index'),
            borderRadius: BorderRadius.circular(8),
            onTap: () => _openImagePreview(context, image.bytes),
            child: Container(
              width: 56,
              height: 56,
              decoration: BoxDecoration(
                border: Border.all(color: t.border),
                borderRadius: BorderRadius.circular(8),
              ),
              child: ClipRRect(
                borderRadius: BorderRadius.circular(7),
                child: Image.memory(
                  image.bytes,
                  width: 56,
                  height: 56,
                  fit: BoxFit.cover,
                  errorBuilder: (_, _, _) => const SizedBox(
                    width: 56,
                    height: 56,
                    child: Center(
                      child: Icon(Icons.broken_image_outlined, size: 20),
                    ),
                  ),
                ),
              ),
            ),
          ),
          Positioned(
            top: -4,
            right: 0,
            child: GestureDetector(
              key: Key('chat-remove-pending-$index'),
              onTap: _sending ? null : () => _removePending(index),
              child: Container(
                width: 18,
                height: 18,
                decoration: BoxDecoration(
                  color: t.ink,
                  shape: BoxShape.circle,
                  border: Border.all(color: t.surface, width: 1.5),
                ),
                child: Icon(Icons.close, size: 11, color: t.surface),
              ),
            ),
          ),
        ],
      ),
    );
  }

  Widget _inputCard() {
    final t = context.tokens;
    final session = _selected;
    final downstreamId = _newDownstreamId;
    var protocolOptions = _protocolsFor(downstreamId);
    final protocol = _newProtocol;
    final effortOptions = ['', ..._effortOptions];
    if (protocol != null && !protocolOptions.contains(protocol)) {
      protocolOptions = [...protocolOptions, protocol];
    }
    final selectorsEnabled = !_sending && !_sessionBusy && !_loading;
    final capsuleBorder = OutlineInputBorder(
      borderRadius: BorderRadius.circular(16),
      borderSide: BorderSide.none,
    );
    return Padding(
      padding: const EdgeInsets.fromLTRB(20, 4, 20, 16),
      child: Container(
        key: const Key('chat-input-card'),
        padding: const EdgeInsets.all(12),
        decoration: BoxDecoration(
          color: t.surface,
          border: Border.all(color: t.border),
          borderRadius: BorderRadius.circular(14),
        ),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            if (_pending.isNotEmpty) ...[
              SizedBox(
                height: 66,
                child: ListView(
                  scrollDirection: Axis.horizontal,
                  padding: const EdgeInsets.only(top: 6),
                  children: [
                    for (var i = 0; i < _pending.length; i++)
                      Padding(
                        padding: const EdgeInsets.only(right: 10),
                        child: _pendingThumb(i),
                      ),
                  ],
                ),
              ),
              const SizedBox(height: 6),
              Row(
                children: [
                  Icon(Icons.info_outline_rounded, size: 12, color: t.faint),
                  const SizedBox(width: 4),
                  Text(
                    '图片需模型支持视觉输入，最多 $maxPendingImages 张（支持 Ctrl+V 粘贴）',
                    style: TextStyle(fontSize: 11, color: t.faint),
                  ),
                ],
              ),
            ],
            Focus(
              onKeyEvent: _onInputKey,
              child: TextField(
                key: const Key('chat-input'),
                controller: _input,
                enabled: session != null && !_sessionBusy,
                minLines: 1,
                maxLines: 5,
                keyboardType: TextInputType.multiline,
                textInputAction: TextInputAction.newline,
                decoration: InputDecoration(
                  border: InputBorder.none,
                  isCollapsed: true,
                  hintText: _sending
                      ? '正在思考，请稍候…'
                      : '输入消息… Enter 发送，Shift+Enter 换行',
                ),
                onChanged: (_) => setState(() {}),
              ),
            ),
            if (_effortConflict) ...[
              const SizedBox(height: 8),
              Row(
                key: const Key('chat-effort-conflict'),
                children: [
                  Icon(Icons.warning_amber_rounded, size: 16, color: t.danger),
                  const SizedBox(width: 6),
                  Expanded(
                    child: Text(
                      '当前图片/历史与所选推理档不兼容，未发送；请调整档位',
                      style: TextStyle(fontSize: 12, color: t.dangerInk),
                    ),
                  ),
                ],
              ),
            ],
            const SizedBox(height: 8),
            Row(
              crossAxisAlignment: CrossAxisAlignment.center,
              children: [
                Expanded(
                  child: Wrap(
                    spacing: 8,
                    runSpacing: 8,
                    children: [
                      SizedBox(
                        width: 200,
                        child: StyledDropdown(
                          key: const Key('chat-downstream-picker'),
                          value: downstreamId,
                          options: [
                            for (final downstream in _enabledDownstreams)
                              downstream.id,
                          ],
                          labelOf: _downstreamLabel,
                          showValue: downstreamId != null,
                          enabled: selectorsEnabled,
                          dropUp: true,
                          decoration: InputDecoration(
                            isDense: true,
                            filled: true,
                            fillColor: t.bg,
                            contentPadding: const EdgeInsets.symmetric(
                              horizontal: 12,
                              vertical: 8,
                            ),
                            border: capsuleBorder,
                          ),
                          onChanged: (value) {
                            if (value == null) return;
                            final supported = _protocolsFor(value);
                            setState(() {
                              _newDownstreamId = value;
                              _newProtocol = supported.isEmpty
                                  ? null
                                  : supported.first;
                              _restoreEffort();
                            });
                          },
                        ),
                      ),
                      if (protocolOptions.isNotEmpty) ...[
                        SizedBox(
                          width: 156,
                          child: StyledDropdown(
                            key: const Key('chat-effort-picker'),
                            value: _effort,
                            options: effortOptions,
                            labelOf: (value) =>
                                value.isEmpty ? '自动（不指定）' : value,
                            enabled: selectorsEnabled,
                            dropUp: true,
                            decoration: InputDecoration(
                              isDense: true,
                              filled: true,
                              fillColor: t.bg,
                              contentPadding: const EdgeInsets.symmetric(
                                horizontal: 12,
                                vertical: 8,
                              ),
                              border: capsuleBorder,
                            ),
                            onChanged: (value) {
                              final next = value ?? '';
                              setState(() {
                                _effort = next;
                                _effortByRoute[_effortRouteKey(
                                      _newDownstreamId,
                                      _newProtocol,
                                    )] =
                                    next;
                              });
                            },
                          ),
                        ),
                        SizedBox(
                          width: 168,
                          child: StyledDropdown(
                            key: const Key('chat-protocol-picker'),
                            value: protocol,
                            options: protocolOptions,
                            labelOf: protocolLabel,
                            enabled: selectorsEnabled,
                            dropUp: true,
                            decoration: InputDecoration(
                              isDense: true,
                              filled: true,
                              fillColor: t.bg,
                              contentPadding: const EdgeInsets.symmetric(
                                horizontal: 12,
                                vertical: 8,
                              ),
                              border: capsuleBorder,
                            ),
                            onChanged: (value) => setState(() {
                              _newProtocol = value;
                              _restoreEffort();
                            }),
                          ),
                        ),
                      ],
                    ],
                  ),
                ),
                const SizedBox(width: 8),
                IconButton(
                  key: const Key('chat-attach-image'),
                  tooltip: '添加图片（也可 Ctrl+V 粘贴截图）',
                  onPressed: _sending || _sessionBusy ? null : _pickImages,
                  icon: Icon(Icons.attach_file_rounded, size: 18, color: t.dim),
                  splashRadius: 17,
                  visualDensity: VisualDensity.compact,
                ),
                const SizedBox(width: 4),
                FilledButton(
                  key: const Key('chat-send'),
                  onPressed: _canSend ? _send : null,
                  style: FilledButton.styleFrom(
                    minimumSize: const Size(34, 34),
                    padding: EdgeInsets.zero,
                    tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                    shape: const CircleBorder(),
                  ),
                  child: _sending
                      ? const SizedBox(
                          width: 15,
                          height: 15,
                          child: CircularProgressIndicator(strokeWidth: 2),
                        )
                      : const Icon(Icons.send_rounded, size: 16),
                ),
              ],
            ),
          ],
        ),
      ),
    );
  }
}

/// 会话行：双行标题与时间，右侧行内重命名/删除。
/// 动作悬停显现；选中行常显，保证不悬停也找得到入口。
class _SessionRow extends StatefulWidget {
  const _SessionRow({
    required this.session,
    required this.selected,
    required this.enabled,
    required this.onSelect,
    required this.onRename,
    required this.onDelete,
  });

  final ChatSession session;
  final bool selected;
  final bool enabled;
  final VoidCallback onSelect;
  final VoidCallback onRename;
  final VoidCallback onDelete;

  @override
  State<_SessionRow> createState() => _SessionRowState();
}

class _SessionRowState extends State<_SessionRow> {
  bool _hovered = false;

  Widget _action({
    required Key key,
    required IconData icon,
    required String tooltip,
    required VoidCallback onPressed,
  }) {
    final t = context.tokens;
    return IconButton(
      key: key,
      tooltip: tooltip,
      icon: Icon(icon, size: 15, color: t.faint),
      splashRadius: 15,
      visualDensity: VisualDensity.compact,
      padding: EdgeInsets.zero,
      constraints: const BoxConstraints(minWidth: 26, minHeight: 26),
      onPressed: widget.enabled ? onPressed : null,
    );
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final session = widget.session;
    final timestamp = session.updatedAt ?? session.createdAt;
    final updatedAt = timestamp?.toLocal();
    final time = updatedAt == null
        ? '时间未知'
        : '${updatedAt.month}月${updatedAt.day}日 '
              '${updatedAt.hour.toString().padLeft(2, '0')}:'
              '${updatedAt.minute.toString().padLeft(2, '0')}';
    final showActions = _hovered || widget.selected;
    return Container(
      margin: const EdgeInsets.only(bottom: 6),
      decoration: BoxDecoration(
        color: widget.selected ? t.primarySoft : Colors.transparent,
        border: Border.all(color: widget.selected ? t.primary : t.border),
        borderRadius: BorderRadius.circular(10),
      ),
      child: MouseRegion(
        onEnter: (_) => setState(() => _hovered = true),
        onExit: (_) => setState(() => _hovered = false),
        child: InkWell(
          key: Key('chat-session-${session.id}'),
          borderRadius: BorderRadius.circular(10),
          onTap: widget.enabled ? widget.onSelect : null,
          child: Padding(
            padding: const EdgeInsets.fromLTRB(12, 9, 8, 9),
            child: Row(
              children: [
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        session.title.isEmpty ? '新对话' : session.title,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(
                          fontSize: 13,
                          fontWeight: FontWeight.w600,
                          color: widget.selected ? t.primaryInk : t.ink,
                        ),
                      ),
                      const SizedBox(height: 3),
                      Text(
                        time,
                        style: TextStyle(fontSize: 11, color: t.faint),
                      ),
                    ],
                  ),
                ),
                Opacity(
                  opacity: showActions ? 1 : 0,
                  child: IgnorePointer(
                    ignoring: !showActions,
                    child: Row(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        _action(
                          key: Key('chat-session-menu-${session.id}'),
                          icon: Icons.edit_outlined,
                          tooltip: '重命名',
                          onPressed: widget.onRename,
                        ),
                        _action(
                          key: Key('chat-session-delete-${session.id}'),
                          icon: Icons.delete_outline,
                          tooltip: '删除会话',
                          onPressed: widget.onDelete,
                        ),
                      ],
                    ),
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

class _RenameSessionDialog extends StatefulWidget {
  const _RenameSessionDialog({required this.initialTitle});

  final String initialTitle;

  @override
  State<_RenameSessionDialog> createState() => _RenameSessionDialogState();
}

class _RenameSessionDialogState extends State<_RenameSessionDialog> {
  late final _controller = TextEditingController(text: widget.initialTitle);

  @override
  void dispose() {
    _controller.dispose();
    super.dispose();
  }

  void _submit() {
    final value = _controller.text.trim();
    if (value.isNotEmpty && value.runes.length <= 40) {
      Navigator.of(context).pop(value);
    }
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    title: const Text('重命名会话'),
    content: TextField(
      key: const Key('chat-rename-field'),
      controller: _controller,
      autofocus: true,
      maxLines: 1,
      decoration: const InputDecoration(
        labelText: '会话标题',
        hintText: '不超过 40 个字符',
      ),
      onSubmitted: (_) => _submit(),
    ),
    actions: [
      OutlinedButton(
        onPressed: () => Navigator.of(context).pop(),
        child: const Text('取消'),
      ),
      FilledButton(
        key: const Key('chat-rename-save'),
        onPressed: _submit,
        child: const Text('保存'),
      ),
    ],
  );
}

class _ThinkingBubble extends StatelessWidget {
  const _ThinkingBubble();

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Align(
      alignment: Alignment.centerLeft,
      child: Container(
        key: const Key('chat-thinking'),
        margin: const EdgeInsets.only(bottom: 14),
        padding: const EdgeInsets.fromLTRB(14, 12, 14, 12),
        decoration: BoxDecoration(
          color: t.surface,
          border: Border.all(color: t.border),
          borderRadius: const BorderRadius.only(
            topLeft: Radius.circular(12),
            topRight: Radius.circular(12),
            bottomLeft: Radius.circular(4),
            bottomRight: Radius.circular(12),
          ),
        ),
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            SizedBox(
              width: 13,
              height: 13,
              child: CircularProgressIndicator(
                strokeWidth: 2,
                color: t.primary,
              ),
            ),
            const SizedBox(width: 9),
            Text('思考中…', style: TextStyle(fontSize: 12, color: t.faint)),
          ],
        ),
      ),
    );
  }
}

class _MessageBubble extends StatelessWidget {
  const _MessageBubble({
    super.key,
    required this.message,
    required this.onCopy,
    required this.onOpenLog,
  });

  final ChatMessage message;
  final VoidCallback onCopy;
  final ValueChanged<LogFilter>? onOpenLog;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final isUser = message.role == 'user';
    final isError = message.role == 'error';
    final background = isUser
        ? t.primarySoft
        : isError
        ? t.dangerSoft
        : t.surface;
    final border = isUser
        ? Colors.transparent
        : isError
        ? t.danger.withValues(alpha: .35)
        : t.border;
    return Align(
      alignment: isUser ? Alignment.centerRight : Alignment.centerLeft,
      child: Container(
        margin: const EdgeInsets.only(bottom: 14),
        constraints: const BoxConstraints(maxWidth: 620),
        padding: const EdgeInsets.fromLTRB(14, 10, 14, 10),
        decoration: BoxDecoration(
          color: background,
          border: Border.all(color: border),
          borderRadius: BorderRadius.only(
            topLeft: const Radius.circular(12),
            topRight: const Radius.circular(12),
            bottomLeft: Radius.circular(isUser ? 12 : 4),
            bottomRight: Radius.circular(isUser ? 4 : 12),
          ),
        ),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          mainAxisSize: MainAxisSize.min,
          children: [
            _MessageContent(
              message: message,
              onCopy: onCopy,
              color: isUser
                  ? t.primaryInk
                  : isError
                  ? t.dangerInk
                  : t.ink,
            ),
            if (!isUser &&
                (message.upstreamName != null ||
                    message.durationMs != null ||
                    _effectiveEffortLabel != null))
              Padding(
                padding: const EdgeInsets.only(top: 10),
                child: Wrap(
                  spacing: 7,
                  runSpacing: 5,
                  crossAxisAlignment: WrapCrossAlignment.center,
                  children: [
                    Text(
                      _metadata,
                      style: TextStyle(fontSize: 10.5, color: t.faint),
                    ),
                    if (message.requestId?.isNotEmpty ?? false)
                      InkWell(
                        key: Key('chat-view-log-${message.id}'),
                        borderRadius: BorderRadius.circular(5),
                        onTap: onOpenLog == null
                            ? null
                            : () => onOpenLog!(
                                LogFilter(requestId: message.requestId),
                              ),
                        child: Padding(
                          padding: const EdgeInsets.symmetric(
                            horizontal: 3,
                            vertical: 2,
                          ),
                          child: Text(
                            '查看日志',
                            style: TextStyle(
                              fontSize: 10.5,
                              fontWeight: FontWeight.w600,
                              color: onOpenLog == null ? t.faint : t.primaryInk,
                            ),
                          ),
                        ),
                      ),
                  ],
                ),
              ),
          ],
        ),
      ),
    );
  }

  String? get _effectiveEffortLabel {
    final raw = message.meta['effective_effort'];
    if (raw is! String || raw.trim().isEmpty) return null;
    final adjusted = message.meta['effort_adjusted'] == true;
    return adjusted ? '$raw（已调整）' : raw;
  }

  String get _metadata {
    final input = message.inputTokens ?? 0;
    final output = message.outputTokens ?? 0;
    final cache = message.cacheReadTokens ?? 0;
    final effective = _effectiveEffortLabel;
    return [
      if (message.upstreamName?.isNotEmpty ?? false)
        '上游 ${message.upstreamName}',
      if (message.durationMs != null) '耗时 ${message.durationMs} ms',
      'tokens 输入 $input / 输出 $output',
      if (cache > 0) '缓存读取 $cache',
      if (effective != null) '推理档 $effective',
    ].join(' · ');
  }
}

Uint8List? _decodeAttachmentBytes(ChatAttachment attachment) {
  var data = attachment.data.trim();
  if (data.startsWith('data:')) {
    final comma = data.indexOf(',');
    if (comma >= 0) data = data.substring(comma + 1);
  }
  if (data.isEmpty) return null;
  try {
    final bytes = base64Decode(data);
    return bytes.isEmpty ? null : bytes;
  } catch (_) {
    return null;
  }
}

void _openImagePreview(BuildContext context, Uint8List bytes) {
  showDialog<void>(
    context: context,
    builder: (dialogContext) => Dialog(
      key: const Key('chat-image-preview'),
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 760, maxHeight: 680),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Align(
              alignment: Alignment.centerRight,
              child: IconButton(
                key: const Key('chat-image-preview-close'),
                tooltip: '关闭预览',
                onPressed: () => Navigator.of(dialogContext).pop(),
                icon: const Icon(Icons.close_rounded),
              ),
            ),
            Flexible(
              child: InteractiveViewer(
                child: Image.memory(
                  bytes,
                  key: const Key('chat-image-preview-image'),
                  fit: BoxFit.contain,
                  errorBuilder: (_, _, _) => const Padding(
                    padding: EdgeInsets.all(32),
                    child: Center(child: Text('图片数据无法预览')),
                  ),
                ),
              ),
            ),
            const SizedBox(height: 8),
          ],
        ),
      ),
    ),
  );
}

class _HistoryAttachmentThumb extends StatelessWidget {
  const _HistoryAttachmentThumb({super.key, required this.attachment});

  final ChatAttachment attachment;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final bytes = _decodeAttachmentBytes(attachment);
    return InkWell(
      borderRadius: BorderRadius.circular(8),
      onTap: bytes == null ? null : () => _openImagePreview(context, bytes),
      child: ClipRRect(
        borderRadius: BorderRadius.circular(8),
        child: Container(
          width: 108,
          height: 84,
          color: t.bg,
          alignment: Alignment.center,
          child: bytes == null
              ? Icon(Icons.broken_image_outlined, color: t.faint, size: 24)
              : Image.memory(
                  bytes,
                  width: 108,
                  height: 84,
                  fit: BoxFit.cover,
                  errorBuilder: (_, _, _) => Icon(
                    Icons.broken_image_outlined,
                    color: t.faint,
                    size: 24,
                  ),
                ),
        ),
      ),
    );
  }
}

class _MessageContent extends StatelessWidget {
  const _MessageContent({
    required this.message,
    required this.onCopy,
    required this.color,
  });

  final ChatMessage message;
  final VoidCallback onCopy;
  final Color color;

  @override
  Widget build(BuildContext context) {
    final parts = _parseFencedContent(message.content);
    final attachments = message.role == 'error'
        ? const <ChatAttachment>[]
        : message.attachments;
    final hasTextOrCode = parts.any(
      (part) => part.code != null || part.text.trim().isNotEmpty,
    );
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      mainAxisSize: MainAxisSize.min,
      children: [
        if (attachments.isNotEmpty) ...[
          Wrap(
            spacing: 8,
            runSpacing: 8,
            children: [
              for (var index = 0; index < attachments.length; index++)
                _HistoryAttachmentThumb(
                  key: Key('chat-message-image-${message.id}-$index'),
                  attachment: attachments[index],
                ),
            ],
          ),
          if (hasTextOrCode) const SizedBox(height: 8),
        ],
        for (var index = 0; index < parts.length; index++)
          if (parts[index].code != null)
            _CodeBlock(
              key: Key('chat-code-${message.id}-$index'),
              code: parts[index].code!,
              language: parts[index].language,
              onCopy: onCopy,
            )
          else if (parts[index].text.trim().isNotEmpty)
            SelectableText(
              parts[index].text.trim(),
              style: TextStyle(fontSize: 13.5, height: 1.6, color: color),
            ),
      ],
    );
  }
}

class _CodeBlock extends StatelessWidget {
  const _CodeBlock({
    super.key,
    required this.code,
    required this.language,
    required this.onCopy,
  });

  final String code;
  final String language;
  final VoidCallback onCopy;

  Future<void> _copy() async {
    await Clipboard.setData(ClipboardData(text: code));
    onCopy();
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      width: double.infinity,
      margin: const EdgeInsets.only(top: 8),
      decoration: BoxDecoration(
        color: t.bg,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(10),
      ),
      clipBehavior: Clip.antiAlias,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        mainAxisSize: MainAxisSize.min,
        children: [
          Container(
            padding: const EdgeInsets.fromLTRB(12, 4, 6, 4),
            decoration: BoxDecoration(
              border: Border(bottom: BorderSide(color: t.border)),
            ),
            child: Row(
              children: [
                Expanded(
                  child: Text(
                    language.isEmpty ? 'code' : language,
                    style: TextStyle(fontSize: 11, color: t.faint),
                  ),
                ),
                IconButton(
                  key: const Key('chat-copy-code'),
                  tooltip: '复制代码',
                  onPressed: _copy,
                  icon: Icon(Icons.copy_all_rounded, size: 13, color: t.faint),
                  splashRadius: 13,
                  visualDensity: VisualDensity.compact,
                  padding: EdgeInsets.zero,
                  constraints: const BoxConstraints(
                    minWidth: 22,
                    minHeight: 22,
                  ),
                ),
              ],
            ),
          ),
          Padding(
            padding: const EdgeInsets.fromLTRB(12, 8, 12, 10),
            child: SelectableText(
              code,
              style: TextStyle(
                fontFamily: AppConst.fontMono,
                fontSize: 12.5,
                height: 1.55,
                color: t.ink,
              ),
            ),
          ),
        ],
      ),
    );
  }
}

class _ContentPart {
  const _ContentPart({this.text = '', this.code, this.language = ''});

  final String text;
  final String? code;
  final String language;
}

List<_ContentPart> _parseFencedContent(String content) {
  final fence = RegExp(r'```([^\n`]*)\r?\n([\s\S]*?)```');
  final parts = <_ContentPart>[];
  var offset = 0;
  for (final match in fence.allMatches(content)) {
    if (match.start > offset) {
      parts.add(_ContentPart(text: content.substring(offset, match.start)));
    }
    var code = match.group(2) ?? '';
    if (code.endsWith('\n')) code = code.substring(0, code.length - 1);
    parts.add(
      _ContentPart(code: code, language: (match.group(1) ?? '').trim()),
    );
    offset = match.end;
  }
  if (offset < content.length) {
    parts.add(_ContentPart(text: content.substring(offset)));
  }
  if (parts.isEmpty) parts.add(_ContentPart(text: content));
  return parts;
}
