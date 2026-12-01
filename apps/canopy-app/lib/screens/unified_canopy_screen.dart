import 'dart:async';
import 'dart:math' as math;

import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../models/canopy_models.dart';
import '../state/canopy_controller.dart';
import '../theme/canopy_theme.dart';
import 'connect_screen.dart';
import 'drive_mode_screen.dart';

enum SheetDetent { peek, half, full }

/// Unified Canopy Screen (Recommended Remix):
///   - Top/background: Living Kyoto Village (native Android WebView ?embed=1 in
///     Live mode with CanopyBridge tap focus, or interactive custom-painted Kyoto
///     sanctuary diorama in Sandbox/Desktop/Test mode).
///   - Bottom: 3-detent draggable & toggleable Steward Conversation & Triage Sheet
///     (Peek / Half / Full) with 1-line 1 OF N triage ribbon, reversible Undo,
///     calm Steward thread, inline live-streaming voice captions, and 56dp Speak orb.
///   - Top-right: minimal Car icon (Road-Trip Drive Mode) + Gear icon (Connect sheet).
///   - Zero Inbox/Chat/Floor/Connect bottom tabs!
class UnifiedCanopyScreen extends StatefulWidget {
  const UnifiedCanopyScreen({
    super.key,
    required this.controller,
    this.initialDetent = SheetDetent.half,
  });

  final CanopyController controller;
  final SheetDetent initialDetent;

  @override
  State<UnifiedCanopyScreen> createState() => _UnifiedCanopyScreenState();
}

class _UnifiedCanopyScreenState extends State<UnifiedCanopyScreen> {
  late final TextEditingController _promptController;
  late SheetDetent _detent;
  bool _triageExpanded = false;
  double _dragAccumY = 0.0;

  static const _auxExact = {
    'docs',
    'doc',
    'notes',
    'private',
    'scratch',
    'tmp',
    'temp',
    'sandbox',
    'worktrees',
    'scripts',
    'inputs',
    'outputs',
    'out',
    'preview',
    'packages',
    'vendor',
    'third_party',
    'archive',
    'backups',
    'backup',
  };

  static const _auxSuffixes = [
    '-notes',
    '_notes',
    '-private',
    '_private',
    '-worktrees',
    '_worktrees',
    '-worktree',
    '_worktree',
    '-out',
    '_out',
    '-services',
    '_services',
    '-box',
    '_box',
    '-preview',
    '_preview',
    '-inputs',
    '_inputs',
    '-docs',
    '_docs',
    '-backup',
    '_backup',
    '-backups',
    '_backups',
    '.github.io',
    '.work',
    'scripts',
  ];

  static bool isFlagshipRepo(RepoStatus repo) {
    final low = repo.id.trim().toLowerCase();
    if (low.isEmpty || low.startsWith('.')) return false;
    if (RegExp(r'^code\s*\(\d+\)$').hasMatch(low)) return false;
    if (_auxExact.contains(low)) return false;
    if (low.startsWith('scratch-') ||
        low.startsWith('scratch_') ||
        low.startsWith('tmp-') ||
        low.startsWith('tmp_')) {
      return false;
    }
    for (final s in _auxSuffixes) {
      if (low.endsWith(s)) return false;
    }
    if (repo.branch == 'untracked' && repo.status == 'unknown') {
      return false;
    }
    return true;
  }

  @override
  void initState() {
    super.initState();
    _detent = widget.initialDetent;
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

  void _cycleDetent() {
    setState(() {
      _detent = switch (_detent) {
        SheetDetent.peek => SheetDetent.half,
        SheetDetent.half => SheetDetent.full,
        SheetDetent.full => SheetDetent.half,
      };
    });
  }

  void _openDriveMode() {
    Navigator.of(context).push(
      MaterialPageRoute<void>(
        builder: (_) => DriveModeScreen(controller: widget.controller),
      ),
    );
  }

  void _openTargetPickerSheet() {
    unawaited(widget.controller.refreshSessions(forceRefresh: true));
    showModalBottomSheet<void>(
      context: context,
      isScrollControlled: true,
      useSafeArea: true,
      backgroundColor: context.canopy.paper,
      shape: const RoundedRectangleBorder(
        borderRadius: BorderRadius.vertical(top: Radius.circular(22)),
      ),
      builder: (sheetCtx) {
        return ConstrainedBox(
          key: const Key('chat-target-picker-sheet'),
          constraints: BoxConstraints(
            maxHeight: MediaQuery.sizeOf(sheetCtx).height * 0.78,
          ),
          child: ListenableBuilder(
            listenable: widget.controller,
            builder: (context, _) {
              final c = widget.controller;
              final colors = context.canopy;
              final openChats = c.openTerminalSessions;
              final olderChats = c.olderSessions;
              final active = c.activeSession;

              return Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  const SizedBox(height: 8),
                  Container(
                    width: 36,
                    height: 4,
                    decoration: BoxDecoration(
                      color: colors.hairline,
                      borderRadius: BorderRadius.circular(999),
                    ),
                  ),
                  Padding(
                    padding: const EdgeInsets.fromLTRB(20, 8, 8, 6),
                    child: Row(
                      children: [
                        Expanded(
                          child: Text(
                            'Talk to',
                            style: Theme.of(context)
                                .textTheme
                                .titleMedium
                                ?.copyWith(fontWeight: FontWeight.w700),
                          ),
                        ),
                        IconButton(
                          key: const Key('refresh-sessions-btn'),
                          tooltip: 'Refresh chats',
                          constraints: const BoxConstraints(
                            minWidth: 56,
                            minHeight: 56,
                          ),
                          icon: Icon(Icons.refresh_rounded, color: colors.muted),
                          onPressed: () => c.refreshSessions(forceRefresh: true),
                        ),
                        const SizedBox(width: 4),
                        IconButton(
                          key: const Key('close-target-picker-btn'),
                          tooltip: 'Close chat list',
                          constraints: const BoxConstraints(
                            minWidth: 56,
                            minHeight: 56,
                          ),
                          icon: Icon(Icons.close, color: colors.ink),
                          onPressed: () => Navigator.of(sheetCtx).pop(),
                        ),
                      ],
                    ),
                  ),
                  const Divider(),
                  Flexible(
                    child: ListView(
                      shrinkWrap: true,
                      padding: const EdgeInsets.fromLTRB(12, 8, 12, 20),
                      children: [
                        // 1. Open in terminal chats first
                        for (final sess in openChats)
                          _TargetPickerRow(
                            key: Key('session-row-${sess.sessionId}'),
                            title: sess.title,
                            subtitle: sess.subtitle,
                            selected: active != null &&
                                !active.isNew &&
                                active.sessionId == sess.sessionId,
                            liveIndicator: true,
                            onTap: () {
                              Navigator.of(sheetCtx).pop();
                              unawaited(c.selectSession(sess));
                            },
                          ),

                        // 2. Steward (default)
                        _TargetPickerRow(
                          key: const Key('target-steward-row'),
                          title: 'Steward',
                          subtitle: c.focusedRepo.isEmpty
                              ? 'Workshop · Default'
                              : 'Workshop / ${c.focusedRepo}',
                          selected: active == null,
                          leadingIcon: Icons.home_outlined,
                          onTap: () {
                            Navigator.of(sheetCtx).pop();
                            unawaited(c.selectSteward());
                          },
                        ),

                        // 3. New agy chat
                        _TargetPickerRow(
                          key: const Key('target-new-agy-row'),
                          title: 'New agy chat',
                          subtitle: 'Start a fresh chat',
                          selected: active != null && active.isNew,
                          leadingIcon: Icons.add_comment_outlined,
                          onTap: () {
                            Navigator.of(sheetCtx).pop();
                            unawaited(c.selectNewAgyChat());
                          },
                        ),

                        if (c.sessionsLoading && c.sessions.isEmpty)
                          Padding(
                            padding: const EdgeInsets.fromLTRB(12, 10, 12, 4),
                            child: Text(
                              'Checking open chats…',
                              style: TextStyle(
                                color: colors.muted,
                                fontSize: 13,
                              ),
                            ),
                          ),

                        // 4. Older chats below, out of the way
                        if (olderChats.isNotEmpty) ...[
                          const Padding(
                            padding: EdgeInsets.symmetric(vertical: 8),
                            child: Divider(),
                          ),
                          Padding(
                            padding: const EdgeInsets.fromLTRB(12, 2, 12, 6),
                            child: Text(
                              'Older chats',
                              style: TextStyle(
                                color: colors.muted,
                                fontSize: 12,
                                fontWeight: FontWeight.w700,
                                letterSpacing: 0.4,
                              ),
                            ),
                          ),
                          for (final sess in olderChats.take(20))
                            _TargetPickerRow(
                              key: Key('session-row-${sess.sessionId}'),
                              title: sess.title,
                              subtitle: sess.subtitle,
                              selected: active != null &&
                                  !active.isNew &&
                                  active.sessionId == sess.sessionId,
                              onTap: () {
                                Navigator.of(sheetCtx).pop();
                                unawaited(c.selectSession(sess));
                              },
                            ),
                        ],
                      ],
                    ),
                  ),
                ],
              );
            },
          ),
        );
      },
    );
  }

  void _openSettingsSheet() {
    showModalBottomSheet<void>(
      context: context,
      isScrollControlled: true,
      useSafeArea: true,
      backgroundColor: context.canopy.paper,
      shape: const RoundedRectangleBorder(
        borderRadius: BorderRadius.vertical(top: Radius.circular(22)),
      ),
      builder: (sheetCtx) {
        return SizedBox(
          height: MediaQuery.sizeOf(sheetCtx).height * 0.88,
          child: ListenableBuilder(
            listenable: widget.controller,
            builder: (context, _) {
              final colors = context.canopy;
              return Column(
                children: [
                  Padding(
                    padding: const EdgeInsets.fromLTRB(20, 14, 8, 8),
                    child: Row(
                      children: [
                        Expanded(
                          child: Text(
                            'Connect & Settings',
                            style: Theme.of(context)
                                .textTheme
                                .titleMedium
                                ?.copyWith(fontWeight: FontWeight.w700),
                          ),
                        ),
                        IconButton(
                          key: const Key('close-settings-btn'),
                          tooltip: 'Close settings',
                          constraints: const BoxConstraints(
                            minWidth: 48,
                            minHeight: 48,
                          ),
                          icon: Icon(Icons.close, color: colors.ink),
                          onPressed: () => Navigator.of(sheetCtx).pop(),
                        ),
                      ],
                    ),
                  ),
                  const Divider(),
                  Expanded(
                    child: ConnectScreen(controller: widget.controller),
                  ),
                ],
              );
            },
          ),
        );
      },
    );
  }

  List<RepoStatus> _flagshipRepos(CanopyController c) {
    final raw = c.state?.repos ?? const <RepoStatus>[];
    final filtered = raw.where(isFlagshipRepo).toList();
    final source = filtered.isNotEmpty ? filtered : raw;
    final sorted = List<RepoStatus>.from(source)
      ..sort((a, b) {
        final aw = c.waitingCountForRepo(a.id);
        final bw = c.waitingCountForRepo(b.id);
        if (aw != bw) return bw.compareTo(aw);
        if (a.activeAgents != b.activeAgents) {
          return b.activeAgents.compareTo(a.activeAgents);
        }
        return a.id.toLowerCase().compareTo(b.id.toLowerCase());
      });
    return sorted.take(5).toList();
  }

  @override
  Widget build(BuildContext context) {
    final c = widget.controller;
    final colors = context.canopy;
    final isDark = Theme.of(context).brightness == Brightness.dark;
    final flagships = _flagshipRepos(c);
    final useLiveWebView = !kIsWeb &&
        defaultTargetPlatform == TargetPlatform.android &&
        !c.config.sandboxDemoMode &&
        c.health == ConnectionHealth.connected;

    return LayoutBuilder(
      builder: (context, constraints) {
        final totalH = constraints.maxHeight;
        final textScale = MediaQuery.textScalerOf(context).scale(14) / 14.0;
        final minPeekH = textScale > 1.25 ? 228.0 : 186.0;
        final minHalfH = textScale > 1.25 ? 360.0 : 300.0;
        final sheetH = switch (_detent) {
          SheetDetent.peek => (totalH * 0.30).clamp(minPeekH, totalH * 0.50),
          SheetDetent.half => (totalH * 0.60).clamp(minHalfH, totalH * 0.74),
          SheetDetent.full => (totalH * 0.88).clamp(320.0, totalH - 48.0),
        };
        final mapH = (totalH - sheetH + 22).clamp(140.0, totalH);

        return Stack(
          fit: StackFit.expand,
          children: [
            // 1. LIVING KYOTO VILLAGE (Upper stage)
            Positioned(
              left: 0,
              right: 0,
              top: 0,
              height: mapH,
              child: useLiveWebView
                  ? AndroidView(
                      key: ValueKey('floor-webview-${c.config.embedFloorCanvasUrl}'),
                      viewType: 'dev.opendaisugi.canopy/floor_webview',
                      creationParams: <String, dynamic>{
                        'url': c.config.embedFloorCanvasUrl,
                      },
                      creationParamsCodec: const StandardMessageCodec(),
                    )
                  : _InteractiveKyotoDiorama(
                      repos: flagships,
                      focusedRepo: c.focusedRepo,
                      waitingForRepo: c.waitingCountForRepo,
                      isDark: isDark,
                      onSelectRepo: (repoId) {
                        if (repoId.isEmpty ||
                            c.focusedRepo.toLowerCase() == repoId.toLowerCase()) {
                          c.clearFocusedRepo();
                        } else {
                          c.focusRepo(repoId);
                        }
                      },
                    ),
            ),

            // 2. MINIMAL FLOATING TOP CHROME: Status Pill + Car (Drive) + Gear (Settings)
            Positioned(
              left: 12,
              right: 12,
              top: 8,
              child: SafeArea(
                bottom: false,
                child: Row(
                  mainAxisAlignment: MainAxisAlignment.spaceBetween,
                  children: [
                    Flexible(
                      child: Material(
                        color: colors.paper.withValues(alpha: 0.90),
                        borderRadius: BorderRadius.circular(999),
                        elevation: 1,
                        child: InkWell(
                          key: const Key('mode-indicator-btn'),
                          borderRadius: BorderRadius.circular(999),
                          onTap: _openSettingsSheet,
                          child: Container(
                            constraints: const BoxConstraints(minHeight: 56),
                            padding: const EdgeInsets.symmetric(
                              horizontal: 14,
                              vertical: 10,
                            ),
                            decoration: BoxDecoration(
                              borderRadius: BorderRadius.circular(999),
                              border: Border.all(color: colors.hairline),
                            ),
                            child: Row(
                              mainAxisSize: MainAxisSize.min,
                              children: [
                                Container(
                                  width: 8,
                                  height: 8,
                                  decoration: BoxDecoration(
                                    shape: BoxShape.circle,
                                    color: c.health == ConnectionHealth.error
                                        ? colors.p0
                                        : (c.config.sandboxDemoMode
                                            ? colors.p1
                                            : colors.p2),
                                  ),
                                ),
                                const SizedBox(width: 8),
                                Flexible(
                                  child: Text(
                                    c.config.sandboxDemoMode
                                        ? 'Canopy · Sandbox'
                                        : (c.health == ConnectionHealth.connected
                                            ? 'Canopy · Live'
                                            : 'Canopy · Offline'),
                                    maxLines: 1,
                                    overflow: TextOverflow.ellipsis,
                                    style: TextStyle(
                                      color: colors.ink,
                                      fontSize: 13,
                                      fontWeight: FontWeight.w700,
                                    ),
                                  ),
                                ),
                              ],
                            ),
                          ),
                        ),
                      ),
                    ),
                    const SizedBox(width: 8),
                    Row(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        _FloatingCircleIcon(
                          key: const Key('open-drive-mode-btn'),
                          icon: Icons.directions_car_outlined,
                          tooltip: 'Drive Mode',
                          onTap: _openDriveMode,
                        ),
                        const SizedBox(width: 10),
                        _FloatingCircleIcon(
                          key: const Key('open-settings-btn'),
                          icon: Icons.settings_outlined,
                          tooltip: 'Settings',
                          onTap: _openSettingsSheet,
                        ),
                      ],
                    ),
                  ],
                ),
              ),
            ),

            // 3. 3-DETENT DRAGGABLE & TOGGLEABLE STEWARD CONVERSATION & TRIAGE SHEET
            Positioned(
              left: 0,
              right: 0,
              bottom: 0,
              child: AnimatedContainer(
                key: const Key('steward-unified-sheet'),
                duration: const Duration(milliseconds: 240),
                curve: Curves.easeOutCubic,
                height: sheetH,
                decoration: BoxDecoration(
                  color: colors.paper,
                  borderRadius: const BorderRadius.vertical(
                    top: Radius.circular(22),
                  ),
                  border: Border(
                    top: BorderSide(color: colors.hairline, width: 1.2),
                  ),
                  boxShadow: [
                    BoxShadow(
                      color: Colors.black.withValues(alpha: isDark ? 0.42 : 0.14),
                      blurRadius: 24,
                      offset: const Offset(0, -6),
                    ),
                  ],
                ),
                child: LayoutBuilder(
                  builder: (context, sheetConstraints) {
                    final compactSheet = _detent == SheetDetent.peek ||
                        sheetConstraints.maxHeight < 250;
                    if (compactSheet) {
                      return SingleChildScrollView(
                        child: Column(
                          mainAxisSize: MainAxisSize.min,
                          crossAxisAlignment: CrossAxisAlignment.stretch,
                          children: [
                            _buildSheetHeader(context, c, colors),
                            const Divider(),
                            _buildComposer(context, c, colors),
                          ],
                        ),
                      );
                    }
                    return Column(
                      crossAxisAlignment: CrossAxisAlignment.stretch,
                      children: [
                        _buildSheetHeader(context, c, colors),
                        const Divider(),
                        Expanded(
                          child: _buildSheetBody(context, c, colors),
                        ),
                        ConstrainedBox(
                          constraints: BoxConstraints(
                            maxHeight: sheetConstraints.maxHeight * 0.52,
                          ),
                          child: SingleChildScrollView(
                            child: _buildComposer(context, c, colors),
                          ),
                        ),
                      ],
                    );
                  },
                ),
              ),
            ),
          ],
        );
      },
    );
  }

  Widget _buildSheetHeader(
    BuildContext context,
    CanopyController c,
    CanopyColors colors,
  ) {
    return GestureDetector(
      behavior: HitTestBehavior.opaque,
      onVerticalDragStart: (_) => _dragAccumY = 0,
      onVerticalDragUpdate: (d) => _dragAccumY += d.delta.dy,
      onVerticalDragEnd: (_) {
        if (_dragAccumY < -24) {
          setState(() {
            _detent =
                _detent == SheetDetent.peek ? SheetDetent.half : SheetDetent.full;
          });
        } else if (_dragAccumY > 24) {
          setState(() {
            _detent =
                _detent == SheetDetent.full ? SheetDetent.half : SheetDetent.peek;
          });
        }
      },
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          const SizedBox(height: 6),
          Container(
            width: 36,
            height: 4,
            decoration: BoxDecoration(
              color: colors.hairline,
              borderRadius: BorderRadius.circular(999),
            ),
          ),
          Padding(
            padding: const EdgeInsets.fromLTRB(12, 2, 6, 4),
            child: Row(
              children: [
                Expanded(
                  child: Wrap(
                    spacing: 6,
                    runSpacing: 4,
                    crossAxisAlignment: WrapCrossAlignment.center,
                    children: [
                      InkWell(
                        key: const Key('chat-target-header-btn'),
                        borderRadius: BorderRadius.circular(10),
                        onTap: _openTargetPickerSheet,
                        child: ConstrainedBox(
                          constraints: const BoxConstraints(
                            minWidth: 56,
                            minHeight: 56,
                          ),
                          child: Padding(
                            padding: const EdgeInsets.symmetric(
                              horizontal: 10,
                              vertical: 10,
                            ),
                            child: Row(
                              mainAxisSize: MainAxisSize.min,
                              children: [
                                if (c.activeSession?.openInTerminal == true) ...[
                                  Container(
                                    width: 9,
                                    height: 9,
                                    decoration: BoxDecoration(
                                      shape: BoxShape.circle,
                                      color: colors.p2,
                                    ),
                                  ),
                                  const SizedBox(width: 8),
                                ],
                                Flexible(
                                  child: Text(
                                    c.activeSession?.title ?? 'Workshop',
                                    maxLines: 1,
                                    overflow: TextOverflow.ellipsis,
                                    style: TextStyle(
                                      color: colors.ink,
                                      fontSize: 16.5,
                                      fontWeight: FontWeight.w700,
                                      fontFamily: 'serif',
                                    ),
                                  ),
                                ),
                                const SizedBox(width: 4),
                                Icon(
                                  Icons.keyboard_arrow_down_rounded,
                                  size: 22,
                                  color: colors.muted,
                                ),
                              ],
                            ),
                          ),
                        ),
                      ),
                      if (c.activeSession == null && c.focusedRepo.isNotEmpty) ...[
                        Text('/', style: TextStyle(color: colors.muted)),
                        Container(
                          padding: const EdgeInsets.only(
                            left: 10,
                            right: 4,
                            top: 2,
                            bottom: 2,
                          ),
                          decoration: BoxDecoration(
                            color: colors.accent.withValues(alpha: 0.13),
                            borderRadius: BorderRadius.circular(999),
                          ),
                          child: Row(
                            mainAxisSize: MainAxisSize.min,
                            children: [
                              ConstrainedBox(
                                constraints: const BoxConstraints(maxWidth: 110),
                                child: Text(
                                  c.focusedRepo,
                                  overflow: TextOverflow.ellipsis,
                                  style: TextStyle(
                                    color: colors.accent,
                                    fontSize: 13,
                                    fontWeight: FontWeight.w700,
                                  ),
                                ),
                              ),
                              InkWell(
                                key: const Key('scope-clear-btn'),
                                borderRadius: BorderRadius.circular(999),
                                onTap: c.clearFocusedRepo,
                                child: Padding(
                                  padding: const EdgeInsets.all(4),
                                  child: Icon(
                                    Icons.close,
                                    size: 15,
                                    color: colors.accent,
                                  ),
                                ),
                              ),
                            ],
                          ),
                        ),
                      ],
                    ],
                  ),
                ),
                IconButton(
                  key: const Key('auto-talk-back-switch'),
                  tooltip: c.config.autoTalkBack
                      ? 'Voice replies on'
                      : 'Voice replies off',
                  constraints: const BoxConstraints(minWidth: 56, minHeight: 56),
                  icon: Icon(
                    c.config.autoTalkBack
                        ? Icons.volume_up_rounded
                        : Icons.volume_off_outlined,
                    size: 22,
                    color: c.config.autoTalkBack ? colors.p2 : colors.muted,
                  ),
                  onPressed: () => c.toggleAutoTalkBack(!c.config.autoTalkBack),
                ),
                IconButton(
                  key: const Key('sheet-detent-toggle'),
                  tooltip:
                      _detent == SheetDetent.full ? 'Lower sheet' : 'Expand sheet',
                  constraints: const BoxConstraints(minWidth: 56, minHeight: 56),
                  icon: Icon(
                    _detent == SheetDetent.full
                        ? Icons.keyboard_arrow_down_rounded
                        : Icons.keyboard_arrow_up_rounded,
                    size: 24,
                    color: colors.muted,
                  ),
                  onPressed: _cycleDetent,
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }

  Widget _buildSheetBody(
    BuildContext context,
    CanopyController c,
    CanopyColors colors,
  ) {
    final activeSess = c.activeSession;
    if (activeSess != null) {
      return _buildSessionSheetBody(context, c, colors, activeSess);
    }

    final waiting = c.waitingTriageItems;
    final messages = c.unifiedStreamItems;

    return CustomScrollView(
      slivers: [
        // 1. Pinned 1-line 1 OF N Triage Ribbon
        if (waiting.isNotEmpty)
          SliverToBoxAdapter(
            child: Container(
              key: const Key('triage-ribbon'),
              color: colors.surfaceTint,
              padding: const EdgeInsets.fromLTRB(14, 8, 14, 8),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  InkWell(
                    onTap: () =>
                        setState(() => _triageExpanded = !_triageExpanded),
                    child: Wrap(
                      spacing: 8,
                      runSpacing: 6,
                      crossAxisAlignment: WrapCrossAlignment.center,
                      alignment: WrapAlignment.spaceBetween,
                      children: [
                        Row(
                          mainAxisSize: MainAxisSize.min,
                          children: [
                            Text(
                              '1 OF ${waiting.length}',
                              style: TextStyle(
                                color: colors.accent,
                                fontSize: 11,
                                fontWeight: FontWeight.w800,
                                letterSpacing: 0.6,
                              ),
                            ),
                            const SizedBox(width: 8),
                            Flexible(
                              child: Text(
                                '${waiting.first.repo}: ${waiting.first.title}',
                                maxLines: 2,
                                overflow: TextOverflow.ellipsis,
                                style: TextStyle(
                                  color: colors.ink,
                                  fontSize: 13.5,
                                  fontWeight: FontWeight.w600,
                                ),
                              ),
                            ),
                          ],
                        ),
                        Wrap(
                          spacing: 6,
                          runSpacing: 6,
                          children: [
                            FilledButton(
                              key: Key('approve-${waiting.first.id}'),
                              style: FilledButton.styleFrom(
                                minimumSize: const Size(48, 40),
                                padding:
                                    const EdgeInsets.symmetric(horizontal: 14),
                              ),
                              onPressed: () => c.resolveTriageWithUndo(
                                waiting.first,
                                'approve',
                              ),
                              child: const Text('Approve'),
                            ),
                            OutlinedButton(
                              key: Key('later-${waiting.first.id}'),
                              style: OutlinedButton.styleFrom(
                                minimumSize: const Size(48, 40),
                                padding:
                                    const EdgeInsets.symmetric(horizontal: 12),
                              ),
                              onPressed: () => c.resolveTriageWithUndo(
                                waiting.first,
                                'snooze',
                              ),
                              child: const Text('Later'),
                            ),
                          ],
                        ),
                      ],
                    ),
                  ),
                  if (_triageExpanded) ...[
                    const SizedBox(height: 8),
                    Text(
                      waiting.first.body,
                      style: TextStyle(
                        color: colors.muted,
                        fontSize: 13,
                        height: 1.45,
                      ),
                    ),
                    Align(
                      alignment: Alignment.centerLeft,
                      child: TextButton(
                        key: Key('read-aloud-${waiting.first.id}'),
                        onPressed: () => c.toggleReadAloud(waiting.first),
                        child: Text(
                          c.speakingItemId == waiting.first.id
                              ? 'Stop'
                              : 'Listen',
                        ),
                      ),
                    ),
                  ],
                ],
              ),
            ),
          ),

        // 2. Reversible Undo Strip
        if (c.lastUndoMessage != null)
          SliverToBoxAdapter(
            child: Container(
              key: const Key('triage-undo-bar'),
              color: colors.ink,
              padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 6),
              child: Wrap(
                spacing: 8,
                runSpacing: 4,
                alignment: WrapAlignment.spaceBetween,
                crossAxisAlignment: WrapCrossAlignment.center,
                children: [
                  Text(
                    c.lastUndoMessage!,
                    style: TextStyle(
                      color: colors.paper,
                      fontSize: 13,
                      fontWeight: FontWeight.w500,
                    ),
                  ),
                  TextButton(
                    key: const Key('triage-undo-btn'),
                    onPressed: c.undoLastTriage,
                    style: TextButton.styleFrom(
                      foregroundColor: const Color(0xFFF8CA72),
                      minimumSize: const Size(48, 40),
                    ),
                    child: const Text('Undo'),
                  ),
                ],
              ),
            ),
          ),

        // 3. Focused Repo Scope Strip with Show All reset
        if (c.focusedRepo.isNotEmpty)
          SliverToBoxAdapter(
            child: Container(
              color: colors.accent.withValues(alpha: 0.08),
              padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 6),
              child: Wrap(
                spacing: 8,
                runSpacing: 4,
                alignment: WrapAlignment.spaceBetween,
                crossAxisAlignment: WrapCrossAlignment.center,
                children: [
                  Text(
                    'Focused on ${c.focusedRepo}',
                    style: TextStyle(
                      color: colors.ink,
                      fontSize: 13,
                      fontWeight: FontWeight.w600,
                    ),
                  ),
                  TextButton(
                    key: const Key('show-all-btn'),
                    style: TextButton.styleFrom(
                      minimumSize: const Size(48, 36),
                      padding: const EdgeInsets.symmetric(horizontal: 8),
                    ),
                    onPressed: c.clearFocusedRepo,
                    child: const Text('Show all'),
                  ),
                ],
              ),
            ),
          ),

        if (c.statusNotice != null)
          SliverToBoxAdapter(
            child: Container(
              color: colors.surfaceTint,
              padding: const EdgeInsets.fromLTRB(14, 6, 6, 6),
              child: Row(
                children: [
                  Expanded(
                    child: Text(
                      c.statusNotice!,
                      style: TextStyle(color: colors.ink, fontSize: 13),
                    ),
                  ),
                  IconButton(
                    tooltip: 'Dismiss notice',
                    constraints: const BoxConstraints(
                      minWidth: 48,
                      minHeight: 48,
                    ),
                    icon: const Icon(Icons.close, size: 18),
                    onPressed: c.clearNotice,
                  ),
                ],
              ),
            ),
          ),

        // 4. Single Calm Steward Conversation Stream
        if (messages.isEmpty)
          SliverToBoxAdapter(
            child: Padding(
              padding: const EdgeInsets.fromLTRB(16, 18, 16, 18),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    'Steward',
                    style: TextStyle(
                      color: colors.ink,
                      fontWeight: FontWeight.w700,
                      fontSize: 13,
                    ),
                  ),
                  const SizedBox(height: 6),
                  Text(
                    c.focusedRepo.isEmpty
                        ? 'The workshop is quiet and ready. Tap any Kyoto pavilion above to focus our thread, or speak below.'
                        : 'Everything is quiet in ${c.focusedRepo}. Speak or write below and I will handle it.',
                    style: TextStyle(
                      color: colors.ink,
                      fontFamily: 'serif',
                      fontSize: 15.5,
                      height: 1.52,
                    ),
                  ),
                ],
              ),
            ),
          )
        else
          SliverList.separated(
            itemCount: messages.length,
            separatorBuilder: (_, _) => const Divider(),
            itemBuilder: (context, index) {
              final msg = messages[index];
              return _UnifiedTurnRow(
                item: msg,
                speaking: c.speakingItemId == msg.id,
                onReadAloud: () => c.toggleReadAloud(msg),
                onFocusRepo: (repo) => c.focusRepo(repo),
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
                      style: TextStyle(color: colors.muted, fontSize: 14),
                    ),
                  ],
                ],
              ),
            ),
          ),

        // Safe bottom scroll padding so last item never clips above composer
        const SliverToBoxAdapter(child: SizedBox(height: 16)),
      ],
    );
  }

  Widget _buildSessionSheetBody(
    BuildContext context,
    CanopyController c,
    CanopyColors colors,
    ChatSession sess,
  ) {
    final turns = c.activeSessionTurns;

    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        if (sess.openInTerminal || sess.isNew)
          Container(
            color: colors.surfaceTint,
            padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 6),
            child: Text(
              sess.openInTerminal
                  ? 'Open in terminal · Messages go straight into the live terminal.'
                  : 'New agy chat · First message starts the conversation.',
              maxLines: 2,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(
                color: colors.muted,
                fontSize: 12.5,
                fontWeight: FontWeight.w500,
              ),
            ),
          ),
        if (c.statusNotice != null)
          Container(
            color: colors.surfaceTint,
            padding: const EdgeInsets.fromLTRB(14, 6, 6, 6),
            child: Row(
              children: [
                Expanded(
                  child: Text(
                    c.statusNotice!,
                    style: TextStyle(color: colors.ink, fontSize: 13),
                  ),
                ),
                IconButton(
                  tooltip: 'Dismiss notice',
                  constraints: const BoxConstraints(
                    minWidth: 48,
                    minHeight: 48,
                  ),
                  icon: const Icon(Icons.close, size: 18),
                  onPressed: c.clearNotice,
                ),
              ],
            ),
          ),
        Expanded(
          child: (turns.isEmpty && !c.sendingChat)
              ? SingleChildScrollView(
                  padding: const EdgeInsets.fromLTRB(16, 18, 16, 18),
                  child: c.loadingTranscript
                      ? Text(
                          'Loading conversation…',
                          style: TextStyle(color: colors.muted, fontSize: 14),
                        )
                      : Column(
                          crossAxisAlignment: CrossAxisAlignment.start,
                          children: [
                            Text(
                              sess.title,
                              style: TextStyle(
                                color: colors.ink,
                                fontWeight: FontWeight.w700,
                                fontSize: 13,
                              ),
                            ),
                            const SizedBox(height: 6),
                            Text(
                              sess.openInTerminal
                                  ? 'Connected to ${sess.title}. Write or speak below to send directly to the open terminal.'
                                  : (sess.isNew
                                      ? 'Ready to start a new agy chat. Write or speak below.'
                                      : 'Continuing ${sess.title}. Write or speak below.'),
                              style: TextStyle(
                                color: colors.ink,
                                fontFamily: 'serif',
                                fontSize: 15.5,
                                height: 1.52,
                              ),
                            ),
                          ],
                        ),
                )
              : CustomScrollView(
                  reverse: true,
                  slivers: [
                    const SliverToBoxAdapter(child: SizedBox(height: 8)),
                    if (c.sendingChat)
                      SliverToBoxAdapter(
                        child: Padding(
                          padding: const EdgeInsets.fromLTRB(16, 12, 16, 12),
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.start,
                            children: [
                              Text(
                                c.streamingStatus.isNotEmpty
                                    ? c.streamingStatus
                                    : 'You · Sending…',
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
                                  style: TextStyle(
                                    color: colors.muted,
                                    fontSize: 14,
                                  ),
                                ),
                              ],
                              if (c.streamingText.isNotEmpty) ...[
                                const SizedBox(height: 8),
                                Text(
                                  c.streamingText,
                                  style: TextStyle(
                                    color: colors.ink,
                                    fontFamily: 'serif',
                                    fontSize: 15.5,
                                    height: 1.5,
                                  ),
                                ),
                              ],
                            ],
                          ),
                        ),
                      ),
                    SliverList.separated(
                      itemCount: turns.length,
                      separatorBuilder: (_, _) => const Divider(),
                      itemBuilder: (context, revIndex) {
                        final index = turns.length - 1 - revIndex;
                        final turn = turns[index];
                        final turnId = 'session-turn-$index';
                        return _SessionTurnRow(
                          turn: turn,
                          speakerLabel: sess.isNew ? 'agy' : sess.title,
                          speaking: c.speakingItemId == turnId,
                          onReadAloud: () => c.toggleReadAloudText(
                            turn.text,
                            itemId: turnId,
                          ),
                        );
                      },
                    ),
                    const SliverToBoxAdapter(child: SizedBox(height: 8)),
                  ],
                ),
        ),
      ],
    );
  }

  Widget _buildComposer(
    BuildContext context,
    CanopyController c,
    CanopyColors colors,
  ) {
    final showVoiceCaption = c.listeningVoice || c.polishingVoice;

    return SafeArea(
      top: false,
      child: Container(
        decoration: BoxDecoration(
          color: colors.paper,
          border: Border(top: BorderSide(color: colors.hairline)),
        ),
        padding: const EdgeInsets.fromLTRB(12, 8, 12, 10),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            if (c.errorMessage != null)
              Container(
                key: const Key('chat-error-banner'),
                margin: const EdgeInsets.only(bottom: 8),
                padding: const EdgeInsets.fromLTRB(12, 6, 4, 6),
                decoration: BoxDecoration(
                  color: colors.p0.withValues(alpha: 0.12),
                  borderRadius: BorderRadius.circular(10),
                ),
                child: Row(
                  children: [
                    Expanded(
                      child: Text(
                        c.errorMessage!,
                        style: TextStyle(
                          color: colors.p0,
                          fontSize: 12.5,
                          fontWeight: FontWeight.w600,
                        ),
                      ),
                    ),
                    IconButton(
                      tooltip: 'Dismiss error',
                      constraints: const BoxConstraints(
                        minWidth: 48,
                        minHeight: 48,
                      ),
                      icon: Icon(Icons.close, size: 18, color: colors.p0),
                      onPressed: c.clearError,
                    ),
                  ],
                ),
              ),

            if (c.pendingAttachments.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(bottom: 8),
                child: Wrap(
                  spacing: 8,
                  runSpacing: 6,
                  children: c.pendingAttachments.map((att) {
                    return Container(
                      padding: const EdgeInsets.only(left: 10, right: 2),
                      decoration: BoxDecoration(
                        color: colors.surfaceTint,
                        border: Border.all(color: colors.hairline),
                        borderRadius: BorderRadius.circular(8),
                      ),
                      child: Row(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          ConstrainedBox(
                            constraints: const BoxConstraints(maxWidth: 120),
                            child: Text(
                              att.filename,
                              overflow: TextOverflow.ellipsis,
                              style: const TextStyle(fontSize: 12.5),
                            ),
                          ),
                          IconButton(
                            tooltip: 'Remove attachment',
                            constraints: const BoxConstraints(
                              minWidth: 40,
                              minHeight: 40,
                            ),
                            icon: const Icon(Icons.close, size: 16),
                            onPressed: () => c.removePendingAttachment(att.id),
                          ),
                        ],
                      ),
                    );
                  }).toList(),
                ),
              ),

            // Inline live-streaming voice caption bar right above composer
            if (showVoiceCaption)
              Container(
                key: const Key('chat-voice-listening-bar'),
                margin: const EdgeInsets.only(bottom: 8),
                padding: const EdgeInsets.fromLTRB(12, 8, 8, 8),
                decoration: BoxDecoration(
                  color: colors.accent.withValues(alpha: 0.10),
                  borderRadius: BorderRadius.circular(12),
                  border: Border.all(color: colors.accent),
                ),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Row(
                      children: [
                        Icon(
                          c.polishingVoice
                              ? Icons.auto_awesome
                              : Icons.graphic_eq,
                          size: 18,
                          color: colors.accent,
                        ),
                        const SizedBox(width: 8),
                        Expanded(
                          child: Text(
                            c.polishingVoice ? 'Polishing…' : 'Listening…',
                            style: TextStyle(
                              color: colors.accent,
                              fontSize: 13,
                              fontWeight: FontWeight.w700,
                            ),
                          ),
                        ),
                        if (c.listeningVoice)
                          TextButton(
                            key: const Key('voice-cancel-btn'),
                            style: TextButton.styleFrom(
                              minimumSize: const Size(48, 36),
                              padding:
                                  const EdgeInsets.symmetric(horizontal: 8),
                            ),
                            onPressed: c.cancelVoiceCapture,
                            child: const Text('Cancel'),
                          ),
                      ],
                    ),
                    if (c.liveVoiceCaption.isNotEmpty) ...[
                      const SizedBox(height: 4),
                      Text(
                        c.liveVoiceCaption,
                        key: const Key('live-voice-caption-text'),
                        style: TextStyle(
                          color: colors.ink,
                          fontSize: 14.5,
                          height: 1.38,
                        ),
                      ),
                    ],
                  ],
                ),
              ),

            TextField(
              key: const Key('chat-prompt-field'),
              controller: _promptController,
              onChanged: c.setDraftChatText,
              minLines: 1,
              maxLines: 3,
              textInputAction: TextInputAction.send,
              onSubmitted: (_) => _send(),
              decoration: InputDecoration(
                hintText: c.activeSession != null
                    ? (c.activeSession!.isNew
                        ? 'Start a new agy chat…'
                        : 'Message ${c.activeSession!.title}…')
                    : (c.focusedRepo.isEmpty
                        ? 'Talk to Steward…'
                        : 'Ask Steward about ${c.focusedRepo}…'),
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
                        constraints:
                            const BoxConstraints(minWidth: 56, minHeight: 56),
                        onPressed: c.sendingChat ? null : c.pasteFromClipboard,
                        icon: const Icon(Icons.content_paste_outlined, size: 24),
                      ),
                      const SizedBox(width: 6),
                      IconButton(
                        key: const Key('gallery-pick-btn'),
                        tooltip: 'Gallery',
                        constraints:
                            const BoxConstraints(minWidth: 56, minHeight: 56),
                        onPressed: c.sendingChat ? null : c.pickImageFromGallery,
                        icon: const Icon(Icons.photo_library_outlined, size: 24),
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
                          message: c.listeningVoice
                              ? 'Tap to stop listening'
                              : 'Speak',
                          child: Semantics(
                            button: true,
                            label: c.listeningVoice ? 'Stop listening' : 'Speak',
                            child: Material(
                              color: c.listeningVoice
                                  ? const Color(0xFF8F2D14)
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
                                  width: 64,
                                  height: 64,
                                  child: Center(
                                    child: Icon(
                                      c.listeningVoice
                                          ? Icons.stop_rounded
                                          : Icons.mic_rounded,
                                      size: 30,
                                      color: c.sendingChat
                                          ? colors.muted
                                          : Colors.white,
                                    ),
                                  ),
                                ),
                              ),
                            ),
                          ),
                        ),
                      ),
                      const SizedBox(width: 12),
                      FilledButton(
                        key: const Key('chat-send-btn'),
                        style: FilledButton.styleFrom(
                          backgroundColor: colors.ink,
                          foregroundColor: colors.paper,
                          minimumSize: const Size(76, 56),
                          padding: const EdgeInsets.symmetric(horizontal: 20),
                        ),
                        onPressed: c.sendingChat ? null : _send,
                        child: c.sendingChat
                            ? const SizedBox(
                                width: 18,
                                height: 18,
                                child:
                                    CircularProgressIndicator(strokeWidth: 2),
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
    );
  }
}

class _TargetPickerRow extends StatelessWidget {
  const _TargetPickerRow({
    super.key,
    required this.title,
    required this.subtitle,
    required this.selected,
    required this.onTap,
    this.liveIndicator = false,
    this.leadingIcon,
  });

  final String title;
  final String subtitle;
  final bool selected;
  final VoidCallback onTap;
  final bool liveIndicator;
  final IconData? leadingIcon;

  @override
  Widget build(BuildContext context) {
    final colors = context.canopy;
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 4),
      child: Material(
        color: selected ? colors.accent.withValues(alpha: 0.10) : Colors.transparent,
        borderRadius: BorderRadius.circular(14),
        child: InkWell(
          borderRadius: BorderRadius.circular(14),
          onTap: onTap,
          child: ConstrainedBox(
            constraints: const BoxConstraints(minHeight: 64),
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 12),
              child: Row(
                crossAxisAlignment: CrossAxisAlignment.center,
                children: [
                  SizedBox(
                    width: 24,
                    child: Center(
                      child: liveIndicator
                          ? Container(
                              width: 10,
                              height: 10,
                              decoration: BoxDecoration(
                                shape: BoxShape.circle,
                                color: colors.p2,
                              ),
                            )
                          : Icon(
                              leadingIcon ?? Icons.chat_bubble_outline_rounded,
                              size: 19,
                              color: selected ? colors.accent : colors.muted,
                            ),
                    ),
                  ),
                  const SizedBox(width: 12),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        Text(
                          title,
                          maxLines: 2,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(
                            color: colors.ink,
                            fontSize: 15,
                            fontWeight: selected ? FontWeight.w700 : FontWeight.w600,
                          ),
                        ),
                        if (subtitle.isNotEmpty) ...[
                          const SizedBox(height: 2),
                          Text(
                            subtitle,
                            maxLines: 2,
                            overflow: TextOverflow.ellipsis,
                            style: TextStyle(
                              color: liveIndicator ? colors.p2 : colors.muted,
                              fontSize: 12.5,
                              fontWeight:
                                  liveIndicator ? FontWeight.w600 : FontWeight.w400,
                            ),
                          ),
                        ],
                      ],
                    ),
                  ),
                  if (selected) ...[
                    const SizedBox(width: 8),
                    Icon(
                      Icons.check_rounded,
                      size: 20,
                      color: colors.accent,
                    ),
                  ],
                ],
              ),
            ),
          ),
        ),
      ),
    );
  }
}

class _SessionTurnRow extends StatelessWidget {
  const _SessionTurnRow({
    required this.turn,
    required this.speakerLabel,
    required this.speaking,
    required this.onReadAloud,
  });

  final SessionTurn turn;
  final String speakerLabel;
  final bool speaking;
  final VoidCallback onReadAloud;

  @override
  Widget build(BuildContext context) {
    final colors = context.canopy;
    if (turn.role == 'user') {
      return Padding(
        padding: const EdgeInsets.fromLTRB(32, 10, 14, 10),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.end,
          children: [
            Container(
              padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 10),
              decoration: BoxDecoration(
                color: colors.surfaceTint,
                borderRadius: const BorderRadius.only(
                  topLeft: Radius.circular(16),
                  topRight: Radius.circular(16),
                  bottomLeft: Radius.circular(16),
                  bottomRight: Radius.circular(4),
                ),
                border: Border.all(color: colors.hairline),
              ),
              child: Text(
                turn.text,
                style: TextStyle(color: colors.ink, fontSize: 15, height: 1.45),
              ),
            ),
            const SizedBox(height: 4),
            Text(
              'You',
              style: TextStyle(color: colors.muted, fontSize: 11.5),
            ),
          ],
        ),
      );
    }

    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 12, 16, 8),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            speakerLabel,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: TextStyle(
              color: colors.ink,
              fontWeight: FontWeight.w700,
              fontSize: 13,
            ),
          ),
          const SizedBox(height: 4),
          Text(
            turn.text,
            style: TextStyle(
              color: colors.ink,
              fontFamily: 'serif',
              fontSize: 15.5,
              height: 1.5,
            ),
          ),
          TextButton(
            onPressed: onReadAloud,
            style: TextButton.styleFrom(
              foregroundColor: colors.muted,
              minimumSize: const Size(48, 36),
              padding: EdgeInsets.zero,
            ),
            child: Text(speaking ? 'Stop' : 'Listen'),
          ),
        ],
      ),
    );
  }
}

class _FloatingCircleIcon extends StatelessWidget {
  const _FloatingCircleIcon({
    super.key,
    required this.icon,
    required this.tooltip,
    required this.onTap,
  });

  final IconData icon;
  final String tooltip;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final colors = context.canopy;
    return Tooltip(
      message: tooltip,
      child: Semantics(
        button: true,
        label: tooltip,
        child: Material(
          color: colors.paper.withValues(alpha: 0.90),
          shape: CircleBorder(side: BorderSide(color: colors.hairline)),
          elevation: 1,
          child: InkWell(
            customBorder: const CircleBorder(),
            onTap: onTap,
            child: SizedBox(
              width: 56,
              height: 56,
              child: Icon(icon, size: 24, color: colors.ink),
            ),
          ),
        ),
      ),
    );
  }
}

class _UnifiedTurnRow extends StatelessWidget {
  const _UnifiedTurnRow({
    required this.item,
    required this.speaking,
    required this.onReadAloud,
    required this.onFocusRepo,
  });

  final StreamItem item;
  final bool speaking;
  final VoidCallback onReadAloud;
  final ValueChanged<String> onFocusRepo;

  @override
  Widget build(BuildContext context) {
    final colors = context.canopy;
    final isOperator = item.author == 'operator' || item.author == 'you';

    if (isOperator) {
      return Padding(
        padding: const EdgeInsets.fromLTRB(32, 10, 14, 10),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.end,
          children: [
            Container(
              padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 10),
              decoration: BoxDecoration(
                color: colors.surfaceTint,
                borderRadius: const BorderRadius.only(
                  topLeft: Radius.circular(16),
                  topRight: Radius.circular(16),
                  bottomLeft: Radius.circular(16),
                  bottomRight: Radius.circular(4),
                ),
                border: Border.all(color: colors.hairline),
              ),
              child: Text(
                item.body,
                style: TextStyle(color: colors.ink, fontSize: 15, height: 1.45),
              ),
            ),
            const SizedBox(height: 4),
            Text(
              'You · ${item.repo}',
              style: TextStyle(color: colors.muted, fontSize: 11.5),
            ),
          ],
        ),
      );
    }

    final speaker = item.author == 'sprig' ? 'Steward' : item.author;
    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 12, 16, 8),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Wrap(
            spacing: 8,
            crossAxisAlignment: WrapCrossAlignment.center,
            children: [
              Text(
                speaker,
                style: TextStyle(
                  color: colors.ink,
                  fontWeight: FontWeight.w700,
                  fontSize: 13,
                ),
              ),
              if (item.repo.isNotEmpty)
                InkWell(
                  onTap: () => onFocusRepo(item.repo),
                  child: Text(
                    item.repo,
                    style: TextStyle(
                      color: colors.accent,
                      fontWeight: FontWeight.w600,
                      fontSize: 12.5,
                    ),
                  ),
                ),
            ],
          ),
          if (item.title.isNotEmpty && item.title != item.body) ...[
            const SizedBox(height: 4),
            Text(
              item.title,
              style: TextStyle(
                color: colors.ink,
                fontWeight: FontWeight.w600,
                fontSize: 14.5,
              ),
            ),
          ],
          const SizedBox(height: 4),
          Text(
            item.body,
            style: TextStyle(
              color: colors.ink,
              fontFamily: 'serif',
              fontSize: 15.5,
              height: 1.5,
            ),
          ),
          if (item.attachments.isNotEmpty) ...[
            const SizedBox(height: 8),
            Wrap(
              spacing: 8,
              runSpacing: 6,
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
                            width: 32,
                            height: 32,
                            fit: BoxFit.cover,
                            errorBuilder: (_, _, _) =>
                                const Icon(Icons.image_outlined, size: 18),
                          ),
                        )
                      else
                        const Icon(Icons.attach_file, size: 16),
                      const SizedBox(width: 6),
                      ConstrainedBox(
                        constraints: const BoxConstraints(maxWidth: 140),
                        child: Text(
                          att.filename,
                          overflow: TextOverflow.ellipsis,
                          style: const TextStyle(fontSize: 12.5),
                        ),
                      ),
                    ],
                  ),
                );
              }).toList(),
            ),
          ],
          TextButton(
            key: Key('listen-${item.id}'),
            onPressed: onReadAloud,
            style: TextButton.styleFrom(
              foregroundColor: colors.muted,
              minimumSize: const Size(48, 36),
              padding: EdgeInsets.zero,
            ),
            child: Text(speaking ? 'Stop' : 'Listen'),
          ),
        ],
      ),
    );
  }
}

/// Interactive mist-framed Kyoto Sanctuary Island for Sandbox, Desktop & Widget Tests.
/// Generous courtyard spacing, zero hopping characters, hovering amber lanterns ONLY
/// on waiting pavilions, illuminated gold stepping stones when focused/active,
/// and semantic tap targets on every pavilion + sky tap to return to Workshop (All).
class _InteractiveKyotoDiorama extends StatelessWidget {
  const _InteractiveKyotoDiorama({
    required this.repos,
    required this.focusedRepo,
    required this.waitingForRepo,
    required this.isDark,
    required this.onSelectRepo,
  });

  final List<RepoStatus> repos;
  final String focusedRepo;
  final int Function(String repoId) waitingForRepo;
  final bool isDark;
  final ValueChanged<String> onSelectRepo;

  static const _normSlots = [
    Offset(0.27, 0.30),
    Offset(0.73, 0.30),
    Offset(0.18, 0.56),
    Offset(0.82, 0.56),
    Offset(0.68, 0.78),
  ];

  @override
  Widget build(BuildContext context) {
    return LayoutBuilder(
      builder: (context, constraints) {
        final w = constraints.maxWidth;
        final h = constraints.maxHeight;
        final center = Offset(w * 0.50, h * 0.52);

        return GestureDetector(
          behavior: HitTestBehavior.opaque,
          onTap: () => onSelectRepo(''),
          child: Stack(
            fit: StackFit.expand,
            children: [
              CustomPaint(
                painter: _KyotoSanctuaryPainter(
                  repos: repos,
                  slots: _normSlots,
                  center: center,
                  focusedRepo: focusedRepo,
                  waitingForRepo: waitingForRepo,
                  isDark: isDark,
                ),
              ),
              // Central Steward Hall semantic tap target (returns to All)
              Positioned(
                left: (center.dx - 44).clamp(0.0, math.max(0.0, w - 88)),
                top: (center.dy - 36).clamp(0.0, math.max(0.0, h - 72)),
                width: 88,
                height: 72,
                child: Semantics(
                  button: true,
                  label: 'Steward Hall, show all workshop',
                  child: InkWell(
                    key: const Key('pavilion-steward'),
                    borderRadius: BorderRadius.circular(16),
                    onTap: () => onSelectRepo(''),
                  ),
                ),
              ),
              // Flagship pavilion semantic tap targets
              for (var i = 0; i < repos.length && i < _normSlots.length; i++)
                Positioned(
                  left: (w * _normSlots[i].dx - 48)
                      .clamp(0.0, math.max(0.0, w - 96)),
                  top: (h * _normSlots[i].dy - 38)
                      .clamp(0.0, math.max(0.0, h - 76)),
                  width: 96,
                  height: 76,
                  child: Semantics(
                    button: true,
                    label: 'Focus ${repos[i].id}',
                    child: InkWell(
                      key: Key('pavilion-${repos[i].id}'),
                      borderRadius: BorderRadius.circular(16),
                      onTap: () => onSelectRepo(repos[i].id),
                    ),
                  ),
                ),
            ],
          ),
        );
      },
    );
  }
}

class _KyotoSanctuaryPainter extends CustomPainter {
  const _KyotoSanctuaryPainter({
    required this.repos,
    required this.slots,
    required this.center,
    required this.focusedRepo,
    required this.waitingForRepo,
    required this.isDark,
  });

  final List<RepoStatus> repos;
  final List<Offset> slots;
  final Offset center;
  final String focusedRepo;
  final int Function(String repoId) waitingForRepo;
  final bool isDark;

  @override
  void paint(Canvas canvas, Size size) {
    final w = size.width;
    final h = size.height;

    // 1. Calm Kyoto mist sky backdrop
    final mist = Paint()
      ..shader = LinearGradient(
        begin: Alignment.topCenter,
        end: Alignment.bottomCenter,
        colors: isDark
            ? const [Color(0xFF0F1920), Color(0xFF17252F)]
            : const [Color(0xFFD6E2D9), Color(0xFFE5EAE0)],
      ).createShader(Rect.fromLTWH(0, 0, w, h));
    canvas.drawRect(Rect.fromLTWH(0, 0, w, h), mist);

    // 2. Smooth diamond Kyoto sanctuary island (zero sawtooth edges)
    final islandRx = w * 0.45;
    final islandRy = h * 0.39;
    final island = Path()
      ..moveTo(center.dx, center.dy - islandRy)
      ..lineTo(center.dx + islandRx, center.dy)
      ..lineTo(center.dx, center.dy + islandRy)
      ..lineTo(center.dx - islandRx, center.dy)
      ..close();

    // Granite terrace skirt
    final skirt = island.shift(const Offset(0, 8));
    canvas.drawPath(
      skirt,
      Paint()..color = isDark ? const Color(0xFF2B322E) : const Color(0xFF8C897F),
    );
    canvas.drawPath(
      island,
      Paint()
        ..shader = LinearGradient(
          begin: Alignment.topLeft,
          end: Alignment.bottomRight,
          colors: isDark
              ? const [Color(0xFF243828), Color(0xFF1A291E)]
              : const [Color(0xFF6F8F5C), Color(0xFF537247)],
        ).createShader(Rect.fromLTWH(0, 0, w, h)),
    );

    canvas.save();
    canvas.clipPath(island);

    // 3. Turquoise koi stream crossing smoothly
    final stream = Path()
      ..moveTo(center.dx - islandRx * 0.15, center.dy - islandRy)
      ..quadraticBezierTo(
        center.dx - islandRx * 0.25,
        center.dy,
        center.dx + islandRx * 0.12,
        center.dy + islandRy,
      );
    canvas.drawPath(
      stream,
      Paint()
        ..color = isDark ? const Color(0xFF1C5A60) : const Color(0xFF3E9FA3)
        ..style = PaintingStyle.stroke
        ..strokeWidth = (w * 0.08).clamp(18.0, 34.0)
        ..strokeCap = StrokeCap.round,
    );

    // 4. Central raked Zen gravel plaza under Steward Hall
    final plaza = Path()
      ..moveTo(center.dx, center.dy - 26)
      ..lineTo(center.dx + 48, center.dy)
      ..lineTo(center.dx, center.dy + 26)
      ..lineTo(center.dx - 48, center.dy)
      ..close();
    canvas.drawPath(
      plaza,
      Paint()..color = isDark ? const Color(0xFF42403A) : const Color(0xFFE5DFD2),
    );

    // 5. Curved Kyoto stepping-stone paths (gold glow ONLY when focused or active)
    for (var i = 0; i < repos.length && i < slots.length; i++) {
      final repo = repos[i];
      final target = Offset(w * slots[i].dx, h * slots[i].dy);
      final isFocused = focusedRepo.toLowerCase() == repo.id.toLowerCase();
      final isActive = repo.activeAgents > 0 || repo.status == 'working';
      _drawSteppingPath(canvas, center, target, isFocused || isActive);
    }

    canvas.restore();

    // 6. Perimeter maple & bamboo clusters
    final groveSpots = [
      (Offset(center.dx - islandRx * 0.56, center.dy - islandRy * 0.28), const Color(0xFFB73E2A)),
      (Offset(center.dx + islandRx * 0.56, center.dy - islandRy * 0.26), const Color(0xFF3A6736)),
      (Offset(center.dx - islandRx * 0.44, center.dy + islandRy * 0.42), const Color(0xFFC86A28)),
      (Offset(center.dx + islandRx * 0.48, center.dy + islandRy * 0.36), const Color(0xFFB73E2A)),
    ];
    for (final (pos, col) in groveSpots) {
      canvas.drawCircle(pos, 10, Paint()..color = col);
    }

    // 7. Central Steward Hall + generously spaced flagship pavilions
    _drawPavilion(
      canvas,
      center,
      label: 'Steward Hall',
      selected: false,
      waitingCount: 0,
      isSteward: true,
    );
    for (var i = 0; i < repos.length && i < slots.length; i++) {
      final repo = repos[i];
      final pos = Offset(w * slots[i].dx, h * slots[i].dy);
      final isFocused = focusedRepo.toLowerCase() == repo.id.toLowerCase();
      final waiting = waitingForRepo(repo.id);
      _drawPavilion(
        canvas,
        pos,
        label: repo.id,
        selected: isFocused,
        waitingCount: waiting,
        isSteward: false,
      );
    }
  }

  void _drawSteppingPath(Canvas canvas, Offset a, Offset b, bool lit) {
    final mid = Offset((a.dx + b.dx) * 0.5, (a.dy + b.dy) * 0.5 + 10);
    if (lit) {
      final glow = Path()
        ..moveTo(a.dx, a.dy)
        ..quadraticBezierTo(mid.dx, mid.dy, b.dx, b.dy);
      canvas.drawPath(
        glow,
        Paint()
          ..color = const Color(0xFFF3BA54).withValues(alpha: 0.45)
          ..style = PaintingStyle.stroke
          ..strokeWidth = 7
          ..strokeCap = StrokeCap.round,
      );
    }
    final stonePaint = Paint()
      ..color = lit
          ? const Color(0xFFF8E1A8)
          : (isDark ? const Color(0xFF566068) : const Color(0xFFD9D3C5));
    for (var s = 1; s < 6; s++) {
      final t = s / 6.0;
      final u = 1.0 - t;
      final px = u * u * a.dx + 2 * u * t * mid.dx + t * t * b.dx;
      final py = u * u * a.dy + 2 * u * t * mid.dy + t * t * b.dy;
      canvas.drawOval(
        Rect.fromCenter(center: Offset(px, py), width: 8, height: 4.5),
        stonePaint,
      );
    }
  }

  void _drawPavilion(
    Canvas canvas,
    Offset c, {
    required String label,
    required bool selected,
    required int waitingCount,
    required bool isSteward,
  }) {
    if (selected) {
      canvas.drawOval(
        Rect.fromCenter(center: c, width: 70, height: 36),
        Paint()..color = const Color(0xFFF3BA54).withValues(alpha: 0.36),
      );
    }

    // Stone plinth
    final plinth = Path()
      ..moveTo(c.dx, c.dy + 13)
      ..lineTo(c.dx + 26, c.dy)
      ..lineTo(c.dx, c.dy - 12)
      ..lineTo(c.dx - 26, c.dy)
      ..close();
    canvas.drawPath(
      plinth,
      Paint()..color = isDark ? const Color(0xFF3A3732) : const Color(0xFFDCD6C9),
    );

    // Timber walls & warm paper shoji glow
    canvas.drawRect(
      Rect.fromCenter(center: c.translate(0, -8), width: 26, height: 14),
      Paint()..color = const Color(0xFF6B4423),
    );
    canvas.drawRect(
      Rect.fromCenter(center: c.translate(0, -8), width: 12, height: 8),
      Paint()..color = const Color(0xFFF6C667),
    );

    // Curved hinoki tile roof
    final roof = Path()
      ..moveTo(c.dx, c.dy - (isSteward ? 28 : 25))
      ..lineTo(c.dx + 23, c.dy - 12)
      ..lineTo(c.dx - 23, c.dy - 12)
      ..close();
    canvas.drawPath(
      roof,
      Paint()..color = isSteward ? const Color(0xFF2C343D) : const Color(0xFF232B33),
    );

    // Hovering warm amber paper lantern ONLY when waiting triage exists
    if (waitingCount > 0) {
      final lc = c.translate(0, -37);
      canvas.drawCircle(
        lc,
        16,
        Paint()..color = const Color(0xFFF6B74E).withValues(alpha: 0.35),
      );
      canvas.drawRRect(
        RRect.fromRectAndRadius(
          Rect.fromCenter(center: lc, width: 16, height: 19),
          const Radius.circular(7),
        ),
        Paint()..color = const Color(0xFFF5B649),
      );
      final lt = TextPainter(
        text: TextSpan(
          text: '$waitingCount',
          style: const TextStyle(
            color: Color(0xFF1F160D),
            fontSize: 10.5,
            fontWeight: FontWeight.w800,
          ),
        ),
        textDirection: TextDirection.ltr,
      )..layout();
      lt.paint(canvas, Offset(lc.dx - lt.width / 2, lc.dy - lt.height / 2));
    }

    // Grounded nameplate strictly below plinth base (zero roof overlap)
    final tp = TextPainter(
      text: TextSpan(
        text: label,
        style: TextStyle(
          color: selected
              ? const Color(0xFFFAF6EE)
              : (isDark ? const Color(0xFFF3EEE6) : const Color(0xFF1E231E)),
          fontSize: 10.5,
          fontWeight: FontWeight.w700,
        ),
      ),
      textDirection: TextDirection.ltr,
      maxLines: 1,
      ellipsis: '…',
    )..layout(maxWidth: 96);

    final pillCenter = c.translate(0, 21);
    final pill = RRect.fromRectAndRadius(
      Rect.fromCenter(
        center: pillCenter,
        width: tp.width + 12,
        height: tp.height + 5,
      ),
      const Radius.circular(999),
    );
    canvas.drawRRect(
      pill,
      Paint()
        ..color = selected
            ? const Color(0xFFB54822)
            : (isDark ? const Color(0xFF1A1815) : const Color(0xFFFAF6EE))
                .withValues(alpha: 0.94),
    );
    tp.paint(
      canvas,
      Offset(pillCenter.dx - tp.width / 2, pillCenter.dy - tp.height / 2),
    );
  }

  @override
  bool shouldRepaint(covariant _KyotoSanctuaryPainter oldDelegate) =>
      oldDelegate.isDark != isDark ||
      oldDelegate.focusedRepo != focusedRepo ||
      oldDelegate.repos.length != repos.length;
}
