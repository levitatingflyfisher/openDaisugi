import 'package:flutter/material.dart';

import '../state/canopy_controller.dart';

/// Sleek, zero-clutter 1-Tap Road-Trip Drive Mode:
///   - Entire center surface is a giant tap-anywhere target (talk / send / instant barge-in).
///   - Big high-contrast typography for effortless stoplight glances (zero night glare).
///   - Streams Chatterbox 500M sentence-by-sentence over Bluetooth/car speakers and
///     auto-rearms listening via Parakeet TDT + Wispr cleanup when hands-free loop is on.
class DriveModeScreen extends StatefulWidget {
  const DriveModeScreen({super.key, required this.controller});

  final CanopyController controller;

  @override
  State<DriveModeScreen> createState() => _DriveModeScreenState();
}

class _DriveModeScreenState extends State<DriveModeScreen> {
  static const _bg = Color(0xFF111513);
  static const _surface = Color(0xFF1A201D);
  static const _ink = Color(0xFFF5F1E8);
  static const _muted = Color(0xFFA8B0AA);
  static const _listenAccent = Color(0xFFD96B43);
  static const _speakAccent = Color(0xFF5FA387);
  static const _thinkAccent = Color(0xFFD8A85B);
  static const _idleAccent = Color(0xFF6B7872);

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (mounted) {
        widget.controller.enterDriveMode();
      }
    });
  }

  @override
  void dispose() {
    widget.controller.exitDriveMode();
    super.dispose();
  }

  Color _accentFor(DrivePhase phase) => switch (phase) {
        DrivePhase.listening => _listenAccent,
        DrivePhase.speaking => _speakAccent,
        DrivePhase.transcribing || DrivePhase.thinking => _thinkAccent,
        DrivePhase.error => _listenAccent,
        DrivePhase.idle => _idleAccent,
      };

  IconData _iconFor(DrivePhase phase) => switch (phase) {
        DrivePhase.listening => Icons.mic,
        DrivePhase.speaking => Icons.graphic_eq,
        DrivePhase.transcribing || DrivePhase.thinking => Icons.hourglass_top,
        DrivePhase.error => Icons.refresh,
        DrivePhase.idle => Icons.mic_none,
      };

  String _headlineFor(DrivePhase phase) => switch (phase) {
        DrivePhase.listening => 'Listening…',
        DrivePhase.transcribing => 'Polishing…',
        DrivePhase.thinking => 'Thinking…',
        DrivePhase.speaking => 'Speaking',
        DrivePhase.error => 'Tap to retry',
        DrivePhase.idle => 'Tap anywhere to talk',
      };

  String _hintFor(DrivePhase phase, CanopyController c) => switch (phase) {
        DrivePhase.listening => 'Pause to send, or tap anywhere',
        DrivePhase.transcribing => 'Refining your words',
        DrivePhase.thinking => c.activeSession != null
            ? 'Waiting for ${c.activeSession!.title}'
            : 'Waiting for Steward reply',
        DrivePhase.speaking => 'Tap anywhere to interrupt',
        DrivePhase.error => 'Stopped on error. Tap anywhere to try again.',
        DrivePhase.idle => 'Hands-free road-trip voice',
      };

  @override
  Widget build(BuildContext context) {
    return ListenableBuilder(
      listenable: widget.controller,
      builder: (context, _) {
        final c = widget.controller;
        final phase = c.drivePhase;
        final accent = _accentFor(phase);
        final pulseScale = phase == DrivePhase.listening
            ? 1.0 + (c.driveVoiceLevel * 0.24)
            : 1.0;

        return Scaffold(
          backgroundColor: _bg,
          body: SafeArea(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                // Minimal top bar: title + quiet exit
                Padding(
                  padding: const EdgeInsets.fromLTRB(20, 12, 12, 8),
                  child: Row(
                    children: [
                      Expanded(
                        child: Column(
                          crossAxisAlignment: CrossAxisAlignment.start,
                          children: [
                            const Text(
                              'Drive Mode',
                              style: TextStyle(
                                color: _ink,
                                fontSize: 18,
                                fontWeight: FontWeight.w700,
                                letterSpacing: -0.2,
                              ),
                            ),
                            Text(
                              c.driveSubtitle,
                              key: const Key('drive-target-subtitle'),
                              style: const TextStyle(
                                color: _muted,
                                fontSize: 13,
                              ),
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                            ),
                          ],
                        ),
                      ),
                      TextButton(
                        key: const Key('drive-exit-btn'),
                        onPressed: () => Navigator.of(context).maybePop(),
                        style: TextButton.styleFrom(
                          foregroundColor: _ink,
                          minimumSize: const Size(76, 56),
                          padding: const EdgeInsets.symmetric(
                            horizontal: 16,
                            vertical: 12,
                          ),
                        ),
                        child: const Text(
                          'Exit',
                          style: TextStyle(fontSize: 16, fontWeight: FontWeight.w600),
                        ),
                      ),
                    ],
                  ),
                ),
                const Divider(color: Color(0xFF252D29), height: 1),

                // Giant tap-anywhere center surface
                Expanded(
                  child: Semantics(
                    button: true,
                    label: '${_headlineFor(phase)}. ${_hintFor(phase, c)}',
                    child: InkWell(
                      key: const Key('drive-tap-surface'),
                      onTap: c.tapDriveSurface,
                      splashColor: accent.withValues(alpha: 0.18),
                      highlightColor: accent.withValues(alpha: 0.08),
                      child: SingleChildScrollView(
                        padding: const EdgeInsets.symmetric(
                          horizontal: 24,
                          vertical: 28,
                        ),
                        child: Column(
                          mainAxisAlignment: MainAxisAlignment.center,
                          children: [
                            const SizedBox(height: 16),
                            AnimatedScale(
                              scale: pulseScale,
                              duration: const Duration(milliseconds: 90),
                              child: Container(
                                width: 128,
                                height: 128,
                                decoration: BoxDecoration(
                                  shape: BoxShape.circle,
                                  color: accent.withValues(alpha: 0.16),
                                  border: Border.all(
                                    color: accent,
                                    width: 3,
                                  ),
                                ),
                                child: Icon(
                                  _iconFor(phase),
                                  color: _ink,
                                  size: 48,
                                ),
                              ),
                            ),
                            const SizedBox(height: 24),
                            Text(
                              _headlineFor(phase),
                              textAlign: TextAlign.center,
                              style: const TextStyle(
                                color: _ink,
                                fontSize: 28,
                                fontWeight: FontWeight.w700,
                                letterSpacing: -0.4,
                              ),
                            ),
                            const SizedBox(height: 6),
                            Text(
                              (phase == DrivePhase.idle && c.driveNotice != null)
                                  ? c.driveNotice!
                                  : _hintFor(phase, c),
                              key: (phase == DrivePhase.idle && c.driveNotice != null)
                                  ? const Key('drive-notice-text')
                                  : null,
                              textAlign: TextAlign.center,
                              style: TextStyle(
                                color: (phase == DrivePhase.idle && c.driveNotice != null)
                                    ? _thinkAccent
                                    : _muted,
                                fontSize: 15,
                                fontWeight: (phase == DrivePhase.idle && c.driveNotice != null)
                                    ? FontWeight.w600
                                    : FontWeight.w400,
                              ),
                            ),
                            if (phase == DrivePhase.listening &&
                                c.liveVoiceCaption.isNotEmpty) ...[
                              const SizedBox(height: 22),
                              Container(
                                key: const Key('drive-live-caption'),
                                width: double.infinity,
                                padding: const EdgeInsets.all(16),
                                decoration: BoxDecoration(
                                  color: _surface,
                                  borderRadius: BorderRadius.circular(14),
                                  border: Border.all(
                                    color: _listenAccent.withValues(alpha: 0.55),
                                  ),
                                ),
                                child: Text(
                                  c.liveVoiceCaption,
                                  style: const TextStyle(
                                    color: _ink,
                                    fontSize: 19,
                                    height: 1.38,
                                  ),
                                ),
                              ),
                            ],
                            if (c.driveError != null) ...[
                              const SizedBox(height: 20),
                              Container(
                                width: double.infinity,
                                padding: const EdgeInsets.all(16),
                                decoration: BoxDecoration(
                                  color: _listenAccent.withValues(alpha: 0.14),
                                  borderRadius: BorderRadius.circular(14),
                                  border: Border.all(
                                    color: _listenAccent.withValues(alpha: 0.5),
                                  ),
                                ),
                                child: Text(
                                  c.driveError!,
                                  key: const Key('drive-error-text'),
                                  style: const TextStyle(
                                    color: _ink,
                                    fontSize: 16,
                                    height: 1.4,
                                  ),
                                ),
                              ),
                            ],
                            if (c.drivePrompt.isNotEmpty) ...[
                              const SizedBox(height: 28),
                              Container(
                                width: double.infinity,
                                padding: const EdgeInsets.all(18),
                                decoration: BoxDecoration(
                                  color: _surface,
                                  borderRadius: BorderRadius.circular(16),
                                ),
                                child: Column(
                                  crossAxisAlignment: CrossAxisAlignment.start,
                                  children: [
                                    const Text(
                                      'YOU',
                                      style: TextStyle(
                                        color: _muted,
                                        fontSize: 12,
                                        fontWeight: FontWeight.w700,
                                        letterSpacing: 0.8,
                                      ),
                                    ),
                                    const SizedBox(height: 6),
                                    Text(
                                      c.drivePrompt,
                                      key: const Key('drive-prompt-text'),
                                      style: const TextStyle(
                                        color: _ink,
                                        fontSize: 19,
                                        height: 1.38,
                                      ),
                                    ),
                                  ],
                                ),
                              ),
                            ],
                            if (c.driveReply.isNotEmpty) ...[
                              const SizedBox(height: 14),
                              Container(
                                width: double.infinity,
                                padding: const EdgeInsets.all(20),
                                decoration: BoxDecoration(
                                  color: _surface,
                                  borderRadius: BorderRadius.circular(16),
                                  border: Border.all(
                                    color: phase == DrivePhase.speaking
                                        ? _speakAccent
                                        : const Color(0xFF2B3530),
                                    width: 1.5,
                                  ),
                                ),
                                child: Column(
                                  crossAxisAlignment: CrossAxisAlignment.start,
                                  children: [
                                    Text(
                                      c.activeSession != null
                                          ? c.activeSession!.title.toUpperCase()
                                          : 'CANOPY',
                                      maxLines: 1,
                                      overflow: TextOverflow.ellipsis,
                                      style: const TextStyle(
                                        color: _speakAccent,
                                        fontSize: 12,
                                        fontWeight: FontWeight.w700,
                                        letterSpacing: 0.8,
                                      ),
                                    ),
                                    const SizedBox(height: 8),
                                    Text(
                                      c.driveReply,
                                      key: const Key('drive-reply-text'),
                                      style: const TextStyle(
                                        color: _ink,
                                        fontSize: 22,
                                        fontWeight: FontWeight.w500,
                                        height: 1.42,
                                      ),
                                    ),
                                  ],
                                ),
                              ),
                            ],
                          ],
                        ),
                      ),
                    ),
                  ),
                ),

                // Minimal bottom thumb bar: Auto-Listen toggle only
                const Divider(color: Color(0xFF252D29), height: 1),
                InkWell(
                  key: const Key('drive-auto-listen-row'),
                  onTap: () => c.toggleDriveAutoListen(!c.driveAutoListen),
                  child: ConstrainedBox(
                    constraints: const BoxConstraints(minHeight: 64),
                    child: Padding(
                      padding: const EdgeInsets.symmetric(
                        horizontal: 20,
                        vertical: 10,
                      ),
                      child: Row(
                        children: [
                          const Expanded(
                            child: Text(
                              'Auto-listen after reply',
                              style: TextStyle(
                                color: _ink,
                                fontSize: 15.5,
                                fontWeight: FontWeight.w500,
                              ),
                            ),
                          ),
                          SizedBox(
                            width: 64,
                            height: 56,
                            child: Center(
                              child: Switch(
                                key: const Key('drive-auto-listen-switch'),
                                value: c.driveAutoListen,
                                activeThumbColor: _speakAccent,
                                onChanged: c.toggleDriveAutoListen,
                              ),
                            ),
                          ),
                        ],
                      ),
                    ),
                  ),
                ),
              ],
            ),
          ),
        );
      },
    );
  }
}
