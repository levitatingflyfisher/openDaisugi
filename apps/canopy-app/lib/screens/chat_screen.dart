import 'package:flutter/material.dart';

import '../models/canopy_models.dart';
import '../state/canopy_controller.dart';
import '../theme/canopy_theme.dart';

/// Chat tab: direct multimodal + voice conversation with canopy_daemon -> sprig --wire gemini.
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
                  padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 6),
                  child: LayoutBuilder(
                    builder: (context, constraints) {
                      return SizedBox(
                        width: double.infinity,
                        child: Wrap(
                          spacing: 8,
                          runSpacing: 4,
                          alignment: WrapAlignment.spaceBetween,
                          crossAxisAlignment: WrapCrossAlignment.center,
                          children: [
                            ConstrainedBox(
                              constraints:
                                  BoxConstraints(maxWidth: constraints.maxWidth),
                              child: Column(
                                crossAxisAlignment: CrossAxisAlignment.start,
                                mainAxisSize: MainAxisSize.min,
                                children: [
                                  Text(
                                    '${c.config.activeRoom} · ${c.config.activeRepo}',
                                    style: const TextStyle(
                                        fontWeight: FontWeight.w600),
                                    softWrap: true,
                                  ),
                                  Text(
                                    '${c.state?.defaultModel ?? 'gemini-4-neon'} · thinking ${c.config.thinkingLevel}',
                                    style: TextStyle(
                                        color: colors.muted, fontSize: 12),
                                    softWrap: true,
                                  ),
                                ],
                              ),
                            ),
                            Semantics(
                              toggled: c.config.autoTalkBack,
                              label: 'Auto Talk-Back',
                              child: InkWell(
                                borderRadius: BorderRadius.circular(8),
                                onTap: () =>
                                    c.toggleAutoTalkBack(!c.config.autoTalkBack),
                                child: ConstrainedBox(
                                  constraints: BoxConstraints(
                                    minHeight: 48,
                                    maxWidth: constraints.maxWidth,
                                  ),
                                  child: Row(
                                    mainAxisSize: MainAxisSize.min,
                                    children: [
                                      Flexible(
                                        child: Text(
                                          'Talk-Back',
                                          overflow: TextOverflow.ellipsis,
                                          style: TextStyle(
                                            color: c.config.autoTalkBack
                                                ? colors.accent
                                                : colors.muted,
                                            fontWeight: FontWeight.w600,
                                            fontSize: 13,
                                          ),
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
                              ),
                            ),
                          ],
                        ),
                      );
                    },
                  ),
                ),
              ),
              const SliverToBoxAdapter(child: Divider()),
              if (messages.isEmpty)
                SliverToBoxAdapter(
                  child: Padding(
                    padding: const EdgeInsets.all(20),
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          'Start a direct thread with Sprig',
                          style:
                              Theme.of(context).textTheme.titleMedium?.copyWith(
                                    fontWeight: FontWeight.w600,
                                  ),
                        ),
                        const SizedBox(height: 8),
                        Text(
                          'Paste a screenshot from your clipboard, pick a photo, share from another app, or tap Talk to speak directly.',
                          style: TextStyle(color: colors.muted, height: 1.45),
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
            ],
          ),
        ),
        const Divider(),
        // Pending multimodal attachments strip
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
                  padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 6),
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
                          borderRadius: BorderRadius.circular(6),
                          child: Image.memory(
                            bytes,
                            width: 36,
                            height: 36,
                            fit: BoxFit.cover,
                            errorBuilder: (context, error, stack) =>
                                const Icon(Icons.image_outlined, size: 24),
                          ),
                        )
                      else
                        const Icon(Icons.attach_file, size: 20),
                      const SizedBox(width: 8),
                      ConstrainedBox(
                        constraints: const BoxConstraints(maxWidth: 140),
                        child: Text(
                          att.filename,
                          overflow: TextOverflow.ellipsis,
                          style: const TextStyle(fontWeight: FontWeight.w500),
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
        // Centre-low ergonomic composer dock (all targets >= 48dp)
        SafeArea(
          top: false,
          child: Padding(
            padding: const EdgeInsets.fromLTRB(12, 10, 12, 12),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                TextField(
                  key: const Key('chat-prompt-field'),
                  controller: _promptController,
                  onChanged: c.setDraftChatText,
                  minLines: 1,
                  maxLines: 4,
                  textInputAction: TextInputAction.send,
                  onSubmitted: (_) => _send(),
                  decoration: const InputDecoration(
                    hintText: 'Ask Sprig or describe pasted image…',
                  ),
                ),
                const SizedBox(height: 8),
                SingleChildScrollView(
                  scrollDirection: Axis.horizontal,
                  child: Row(
                    children: [
                      OutlinedButton.icon(
                        key: const Key('paste-image-btn'),
                        onPressed: c.sendingChat ? null : c.pasteFromClipboard,
                        icon: const Icon(Icons.content_paste_outlined, size: 18),
                        label: const Text('Paste'),
                      ),
                      const SizedBox(width: 8),
                      OutlinedButton.icon(
                        key: const Key('gallery-pick-btn'),
                        onPressed: c.sendingChat ? null : c.pickImageFromGallery,
                        icon: const Icon(Icons.photo_library_outlined, size: 18),
                        label: const Text('Gallery'),
                      ),
                      const SizedBox(width: 8),
                      OutlinedButton.icon(
                        key: const Key('voice-input-btn'),
                        onPressed:
                            c.sendingChat || c.listeningVoice ? null : _voiceInput,
                        icon: Icon(
                          c.listeningVoice ? Icons.hearing : Icons.mic_none,
                          size: 18,
                        ),
                        label: Text(c.listeningVoice ? 'Listening…' : 'Talk'),
                      ),
                      const SizedBox(width: 8),
                      FilledButton.icon(
                        key: const Key('chat-send-btn'),
                        onPressed: c.sendingChat ? null : _send,
                        icon: c.sendingChat
                            ? const SizedBox(
                                width: 16,
                                height: 16,
                                child: CircularProgressIndicator(strokeWidth: 2),
                              )
                            : const Icon(Icons.send, size: 18),
                        label: const Text('Send'),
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
      padding: const EdgeInsets.fromLTRB(16, 12, 16, 12),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Wrap(
            spacing: 8,
            runSpacing: 4,
            crossAxisAlignment: WrapCrossAlignment.center,
            children: [
              Text(
                isOperator ? 'You' : item.author,
                style: TextStyle(
                  color: isOperator ? colors.ink : colors.accent,
                  fontWeight: FontWeight.w700,
                  fontSize: 13,
                ),
              ),
              if (item.pandoHash.isNotEmpty)
                Text(
                  item.pandoHash,
                  style: TextStyle(
                    color: colors.muted,
                    fontSize: 12,
                    fontFamily: 'monospace',
                  ),
                ),
            ],
          ),
          const SizedBox(height: 6),
          Text(
            item.body,
            style: Theme.of(context).textTheme.bodyLarge?.copyWith(height: 1.45),
          ),
          if (item.attachments.isNotEmpty) ...[
            const SizedBox(height: 10),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: item.attachments.map((att) {
                final bytes = att.decodeBytes();
                return Container(
                  padding: const EdgeInsets.all(8),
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
                            width: 40,
                            height: 40,
                            fit: BoxFit.cover,
                            errorBuilder: (context, error, stack) =>
                                const Icon(Icons.image_outlined),
                          ),
                        )
                      else
                        const Icon(Icons.attachment, size: 20),
                      const SizedBox(width: 8),
                      ConstrainedBox(
                        constraints: const BoxConstraints(maxWidth: 160),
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
            const SizedBox(height: 8),
            Wrap(
              spacing: 12,
              runSpacing: 6,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: [
                if (item.usage != null)
                  Text(
                    '${item.usage!.tier} · ${item.usage!.cachedTokens} cached tok',
                    style: TextStyle(color: colors.muted, fontSize: 12),
                  ),
                TextButton.icon(
                  onPressed: onReadAloud,
                  icon: Icon(
                    speaking ? Icons.stop : Icons.volume_up_outlined,
                    size: 18,
                  ),
                  label: Text(speaking ? 'Stop audio' : 'Read aloud'),
                ),
              ],
            ),
          ],
        ],
      ),
    );
  }
}
