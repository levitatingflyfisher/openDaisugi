import 'package:flutter/material.dart';

import '../models/canopy_models.dart';
import '../state/canopy_controller.dart';
import '../theme/canopy_theme.dart';

/// Chat tab: calm direct multimodal + voice thread with Sprig.
class ChatScreen extends StatefulWidget {
  const ChatScreen({super.key, required this.controller});

  final CanopyController controller;

  @override
  State<ChatScreen> createState() => _ChatScreenState();
}

class _ChatScreenState extends State<ChatScreen> {
  late final TextEditingController _promptController;

  @override
  void initState() {
    super.initState();
    _promptController =
        TextEditingController(text: widget.controller.draftChatText);
    widget.controller.addListener(_syncDraft);
  }

  void _syncDraft() {
    final draft = widget.controller.draftChatText;
    if (draft != _promptController.text && !widget.controller.sendingChat) {
      _promptController.value = TextEditingValue(
        text: draft,
        selection: TextSelection.collapsed(offset: draft.length),
      );
    }
  }

  @override
  void dispose() {
    widget.controller.removeListener(_syncDraft);
    _promptController.dispose();
    super.dispose();
  }

  Future<void> _send() async {
    final text = _promptController.text;
    await widget.controller.sendChatMessage(text);
    if (mounted && widget.controller.draftChatText.isEmpty) {
      _promptController.clear();
    }
  }

  Future<void> _voiceInput() async {
    final captured = await widget.controller.captureVoicePrompt();
    if (mounted && captured != null && captured.isNotEmpty) {
      _promptController.text = captured;
      _promptController.selection =
          TextSelection.collapsed(offset: captured.length);
    }
  }

  @override
  Widget build(BuildContext context) {
    final c = widget.controller;
    final colors = context.canopy;
    final messages = c.chatItems;

    return Column(
      children: [
        Expanded(
          child: CustomScrollView(
            slivers: [
              SliverToBoxAdapter(
                child: Padding(
                  padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 4),
                  child: Wrap(
                    spacing: 8,
                    runSpacing: 4,
                    alignment: WrapAlignment.spaceBetween,
                    crossAxisAlignment: WrapCrossAlignment.center,
                    children: [
                      Text(
                        '${c.config.activeRoom} · ${c.config.activeRepo}',
                        style: const TextStyle(fontWeight: FontWeight.w600),
                      ),
                      Semantics(
                        toggled: c.config.autoTalkBack,
                        label: 'Auto Talk-Back',
                        child: Row(
                          mainAxisSize: MainAxisSize.min,
                          children: [
                            Text(
                              'Voice',
                              style: TextStyle(
                                color: c.config.autoTalkBack
                                    ? colors.accent
                                    : colors.muted,
                                fontWeight: FontWeight.w600,
                                fontSize: 13,
                              ),
                            ),
                            Switch(
                              key: const Key('auto-talk-back-switch'),
                              value: c.config.autoTalkBack,
                              onChanged: c.toggleAutoTalkBack,
                            ),
                          ],
                        ),
                      ),
                    ],
                  ),
                ),
              ),
              const SliverToBoxAdapter(child: Divider()),
              if (messages.isEmpty)
                SliverToBoxAdapter(
                  child: Padding(
                    padding: const EdgeInsets.fromLTRB(20, 28, 20, 20),
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          'Ask Sprig',
                          style:
                              Theme.of(context).textTheme.titleMedium?.copyWith(
                                    fontWeight: FontWeight.w600,
                                  ),
                        ),
                        const SizedBox(height: 6),
                        Text(
                          'Type, speak, or attach an image.',
                          style: TextStyle(color: colors.muted),
                        ),
                      ],
                    ),
                  ),
                )
              else
                SliverList.separated(
                  itemCount: messages.length,
                  separatorBuilder: (context, index) => const Divider(),
                  itemBuilder: (context, index) {
                    final msg = messages[index];
                    return _ChatMessageRow(
                      item: msg,
                      speaking: c.speakingItemId == msg.id,
                      onReadAloud: () => c.toggleReadAloud(msg),
                    );
                  },
                ),
              if (c.sendingChat)
                SliverToBoxAdapter(
                  child: Padding(
                    padding: const EdgeInsets.fromLTRB(16, 12, 16, 12),
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          'You · Sending…',
                          key: const Key('chat-sending-indicator'),
                          style: TextStyle(
                            color: colors.accent,
                            fontWeight: FontWeight.w700,
                            fontSize: 13,
                          ),
                        ),
                        if (c.sendingPrompt.isNotEmpty) ...[
                          const SizedBox(height: 4),
                          Text(
                            c.sendingPrompt,
                            style: Theme.of(context)
                                .textTheme
                                .bodyLarge
                                ?.copyWith(height: 1.45, color: colors.muted),
                          ),
                        ],
                      ],
                    ),
                  ),
                ),
            ],
          ),
        ),
        const Divider(),
        if (c.errorMessage != null)
          Container(
            key: const Key('chat-error-banner'),
            width: double.infinity,
            color: colors.p0.withValues(alpha: 0.12),
            padding: const EdgeInsets.fromLTRB(16, 8, 8, 8),
            child: Row(
              children: [
                Expanded(
                  child: Text(
                    c.errorMessage!,
                    style: TextStyle(
                      color: colors.p0,
                      fontSize: 13,
                      fontWeight: FontWeight.w600,
                    ),
                  ),
                ),
                IconButton(
                  tooltip: 'Dismiss error',
                  constraints: const BoxConstraints(minWidth: 48, minHeight: 48),
                  icon: Icon(Icons.close, size: 18, color: colors.p0),
                  onPressed: c.clearError,
                ),
              ],
            ),
          ),
        if (c.pendingAttachments.isNotEmpty)
          Container(
            width: double.infinity,
            color: colors.surfaceTint,
            padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 8),
            child: Wrap(
              spacing: 10,
              runSpacing: 8,
              children: c.pendingAttachments.map((att) {
                final bytes = att.decodeBytes();
                return Container(
                  padding: const EdgeInsets.only(left: 10, right: 2),
                  decoration: BoxDecoration(
                    color: colors.paper,
                    border: Border.all(color: colors.hairline),
                    borderRadius: BorderRadius.circular(10),
                  ),
                  child: Row(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      if (att.isImage && bytes != null)
                        ClipRRect(
                          borderRadius: BorderRadius.circular(4),
                          child: Image.memory(
                            bytes,
                            width: 32,
                            height: 32,
                            fit: BoxFit.cover,
                            errorBuilder: (context, error, stack) =>
                                const Icon(Icons.image_outlined, size: 20),
                          ),
                        )
                      else
                        const Icon(Icons.attach_file, size: 18),
                      const SizedBox(width: 8),
                      ConstrainedBox(
                        constraints: const BoxConstraints(maxWidth: 130),
                        child: Text(
                          att.filename,
                          overflow: TextOverflow.ellipsis,
                          style: const TextStyle(fontSize: 13),
                        ),
                      ),
                      IconButton(
                        tooltip: 'Remove attachment',
                        constraints: const BoxConstraints(
                          minWidth: 48,
                          minHeight: 48,
                        ),
                        icon: const Icon(Icons.close, size: 18),
                        onPressed: () => c.removePendingAttachment(att.id),
                      ),
                    ],
                  ),
                );
              }).toList(),
            ),
          ),
        // Ergonomic thumb composer: quiet attachment icons + prominent 56dp Talk button beside Send
        SafeArea(
          top: false,
          child: Padding(
            padding: const EdgeInsets.fromLTRB(12, 10, 12, 12),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                if (c.listeningVoice)
                  Padding(
                    padding: const EdgeInsets.only(bottom: 8),
                    child: Container(
                      key: const Key('chat-voice-listening-bar'),
                      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
                      decoration: BoxDecoration(
                        color: colors.p0.withValues(alpha: 0.12),
                        borderRadius: BorderRadius.circular(10),
                        border: Border.all(color: colors.p0.withValues(alpha: 0.4)),
                      ),
                      child: Row(
                        children: [
                          Icon(Icons.graphic_eq, size: 18, color: colors.p0),
                          const SizedBox(width: 8),
                          Expanded(
                            child: Text(
                              'Listening... tap red stop button when done',
                              style: TextStyle(
                                color: colors.p0,
                                fontSize: 13,
                                fontWeight: FontWeight.w600,
                              ),
                            ),
                          ),
                        ],
                      ),
                    ),
                  ),
                TextField(
                  key: const Key('chat-prompt-field'),
                  controller: _promptController,
                  onChanged: c.setDraftChatText,
                  minLines: 1,
                  maxLines: 4,
                  textInputAction: TextInputAction.send,
                  onSubmitted: (_) => _send(),
                  decoration: const InputDecoration(
                    hintText: 'Message Sprig…',
                  ),
                ),
                const SizedBox(height: 8),
                SizedBox(
                  width: double.infinity,
                  child: Wrap(
                    spacing: 8,
                    runSpacing: 8,
                    alignment: WrapAlignment.spaceBetween,
                    crossAxisAlignment: WrapCrossAlignment.center,
                    children: [
                      Row(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          IconButton(
                            key: const Key('paste-image-btn'),
                            tooltip: 'Paste',
                            constraints: const BoxConstraints(minWidth: 48, minHeight: 48),
                            onPressed: c.sendingChat ? null : c.pasteFromClipboard,
                            icon: const Icon(Icons.content_paste_outlined),
                          ),
                          IconButton(
                            key: const Key('gallery-pick-btn'),
                            tooltip: 'Gallery',
                            constraints: const BoxConstraints(minWidth: 48, minHeight: 48),
                            onPressed: c.sendingChat ? null : c.pickImageFromGallery,
                            icon: const Icon(Icons.photo_library_outlined),
                          ),
                        ],
                      ),
                      Row(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          AnimatedScale(
                            scale: c.listeningVoice
                                ? 1.0 + (c.driveVoiceLevel * 0.14)
                                : 1.0,
                            duration: const Duration(milliseconds: 90),
                            child: Tooltip(
                              message: c.listeningVoice ? 'Tap to stop recording' : 'Talk',
                              child: Semantics(
                                button: true,
                                label: c.listeningVoice ? 'Stop recording' : 'Talk',
                                child: Material(
                                  color: c.listeningVoice
                                      ? colors.p0
                                      : (c.sendingChat
                                          ? colors.surfaceTint
                                          : colors.accent),
                                  shape: const CircleBorder(),
                                  elevation: c.listeningVoice ? 4 : 2,
                                  child: InkWell(
                                    key: const Key('voice-input-btn'),
                                    customBorder: const CircleBorder(),
                                    onTap: c.sendingChat ? null : _voiceInput,
                                    child: SizedBox(
                                      width: 56,
                                      height: 56,
                                      child: Center(
                                        child: Icon(
                                          c.listeningVoice
                                              ? Icons.stop_rounded
                                              : Icons.mic_rounded,
                                          size: 28,
                                          color: c.listeningVoice
                                              ? Colors.white
                                              : (c.sendingChat
                                                  ? colors.muted
                                                  : colors.onAccent),
                                        ),
                                      ),
                                    ),
                                  ),
                                ),
                              ),
                            ),
                          ),
                          const SizedBox(width: 10),
                          FilledButton(
                            key: const Key('chat-send-btn'),
                            style: FilledButton.styleFrom(
                              minimumSize: const Size(64, 48),
                              padding: const EdgeInsets.symmetric(horizontal: 16),
                            ),
                            onPressed: c.sendingChat ? null : _send,
                            child: c.sendingChat
                                ? const SizedBox(
                                    width: 18,
                                    height: 18,
                                    child: CircularProgressIndicator(strokeWidth: 2),
                                  )
                                : const Text('Send'),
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
}

class _ChatMessageRow extends StatelessWidget {
  const _ChatMessageRow({
    required this.item,
    required this.speaking,
    required this.onReadAloud,
  });

  final StreamItem item;
  final bool speaking;
  final VoidCallback onReadAloud;

  @override
  Widget build(BuildContext context) {
    final colors = context.canopy;
    final isOperator = item.author == 'operator';

    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 12, 16, 10),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            isOperator ? 'You' : item.author,
            style: TextStyle(
              color: isOperator ? colors.ink : colors.accent,
              fontWeight: FontWeight.w700,
              fontSize: 13,
            ),
          ),
          const SizedBox(height: 4),
          Text(
            item.body,
            style: Theme.of(context).textTheme.bodyLarge?.copyWith(height: 1.45),
          ),
          if (item.attachments.isNotEmpty) ...[
            const SizedBox(height: 8),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: item.attachments.map((att) {
                final bytes = att.decodeBytes();
                return Container(
                  padding: const EdgeInsets.all(6),
                  decoration: BoxDecoration(
                    color: colors.surfaceTint,
                    borderRadius: BorderRadius.circular(8),
                  ),
                  child: Row(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      if (att.isImage && bytes != null)
                        ClipRRect(
                          borderRadius: BorderRadius.circular(4),
                          child: Image.memory(
                            bytes,
                            width: 36,
                            height: 36,
                            fit: BoxFit.cover,
                            errorBuilder: (context, error, stack) =>
                                const Icon(Icons.image_outlined),
                          ),
                        )
                      else
                        const Icon(Icons.attachment, size: 18),
                      const SizedBox(width: 8),
                      ConstrainedBox(
                        constraints: const BoxConstraints(maxWidth: 150),
                        child: Text(
                          att.filename,
                          overflow: TextOverflow.ellipsis,
                          style: const TextStyle(fontSize: 13),
                        ),
                      ),
                    ],
                  ),
                );
              }).toList(),
            ),
          ],
          if (!isOperator) ...[
            const SizedBox(height: 4),
            TextButton(
              onPressed: onReadAloud,
              style: TextButton.styleFrom(
                foregroundColor: colors.muted,
                padding: EdgeInsets.zero,
              ),
              child: Text(speaking ? 'Stop' : 'Listen'),
            ),
          ],
        ],
      ),
    );
  }
}
