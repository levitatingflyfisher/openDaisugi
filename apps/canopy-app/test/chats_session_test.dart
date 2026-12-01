import 'package:canopy_app/main.dart';
import 'package:canopy_app/models/canopy_models.dart';
import 'package:canopy_app/screens/drive_mode_screen.dart';
import 'package:canopy_app/screens/unified_canopy_screen.dart';
import 'package:canopy_app/services/sandbox_engine.dart';
import 'package:canopy_app/state/canopy_controller.dart';
import 'package:canopy_app/theme/canopy_theme.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'accessibility_sweep_test.dart';
import 'widget_test.dart';

class _RecordingSessionBackend extends SandboxCanopyEngine {
  List<ChatSession> stubSessions = const [
    ChatSession(
      harness: 'agy',
      sessionId: 'chat-harbor-1',
      title: 'Harbor-1',
      preview: 'Open in terminal',
      repoPath: '~/workspace/harbor',
      updatedAt: '2026-12-29T18:00:00Z',
      openInTerminal: true,
    ),
    ChatSession(
      harness: 'agy',
      sessionId: 'chat-lantern-2',
      title: 'Lantern-2',
      preview: 'Open in terminal',
      repoPath: '~/workspace/lantern',
      updatedAt: '2026-12-29T17:30:00Z',
      openInTerminal: true,
    ),
    ChatSession(
      harness: 'agy',
      sessionId: 'chat-archive-3',
      title: 'Archive-3',
      preview: 'Earlier notes on build scripts',
      repoPath: '~/workspace/archive',
      updatedAt: '2026-12-28T10:00:00Z',
      openInTerminal: false,
    ),
  ];

  final Map<String, List<SessionTurn>> stubTranscripts = {
    'chat-harbor-1': const [
      SessionTurn(
        role: 'user',
        text: 'Check the harbor pier status.',
        timestamp: '2026-12-29T17:58:00Z',
      ),
      SessionTurn(
        role: 'assistant',
        text: 'Pier two is clear and ready for departure.',
        timestamp: '2026-12-29T17:59:00Z',
      ),
    ],
    'chat-archive-3': const [
      SessionTurn(
        role: 'user',
        text: 'Draft release checklist.',
        timestamp: '2026-12-28T09:59:00Z',
      ),
      SessionTurn(
        role: 'assistant',
        text: 'Checklist saved to notes.',
        timestamp: '2026-12-28T10:00:00Z',
      ),
    ],
  };

  final List<Map<String, dynamic>> stewardChatCalls = [];
  final List<Map<String, dynamic>> sessionChatCalls = [];
  final List<String> transcriptRequests = [];
  int fetchSessionsCalls = 0;

  @override
  Future<List<ChatSession>> fetchSessions({bool refresh = false}) async {
    fetchSessionsCalls++;
    return stubSessions;
  }

  @override
  Future<SessionTranscript> fetchSessionTranscript({
    required String sessionId,
    String harness = 'agy',
    int limit = 40,
  }) async {
    transcriptRequests.add('$harness:$sessionId');
    final match = stubSessions.where((s) => s.sessionId == sessionId).toList();
    return SessionTranscript(
      harness: harness,
      sessionId: sessionId,
      conversationId: sessionId,
      openInTerminal: match.isNotEmpty && match.first.openInTerminal,
      displayTitle: match.isNotEmpty ? match.first.title : null,
      turns: stubTranscripts[sessionId] ?? const [],
    );
  }

  @override
  Future<SessionChatResponse> sendSessionChat({
    required String message,
    String sessionId = '',
    String harness = 'agy',
    String? repoId,
    bool spoken = false,
    void Function(String delta)? onDelta,
    void Function(String status)? onStatus,
  }) async {
    sessionChatCalls.add({
      'message': message,
      'session_id': sessionId,
      'harness': harness,
      'repo_id': repoId,
      'spoken': spoken,
    });
    onStatus?.call('Streaming via agy…');
    final reply = sessionId.isEmpty
        ? 'Started new agy chat for: $message'
        : 'Reply from $sessionId: $message';
    onDelta?.call(reply);
    return SessionChatResponse(
      replyText: reply,
      sessionId: sessionId.isEmpty ? 'chat-new-99' : sessionId,
      harness: harness,
      jobId: 'job-test-1',
      mode: 'agy-tmux-live',
    );
  }

  @override
  Future<ChatResponse> sendChat({
    required String prompt,
    required String room,
    required String repo,
    String? wire,
    String model = 'gemini-4-neon',
    String thinkingLevel = 'high',
    List<MediaAttachment> attachments = const [],
    List<String> attachmentIds = const [],
    bool talkBack = false,
    bool? dryRun,
    String pandoBranch = 'root',
  }) async {
    stewardChatCalls.add({
      'prompt': prompt,
      'room': room,
      'repo': repo,
      'talk_back': talkBack,
    });
    return super.sendChat(
      prompt: prompt,
      room: room,
      repo: repo,
      wire: wire,
      model: model,
      thinkingLevel: thinkingLevel,
      attachments: attachments,
      attachmentIds: attachmentIds,
      talkBack: talkBack,
      dryRun: dryRun,
      pandoBranch: pandoBranch,
    );
  }
}

void main() {
  group('CanopyController session & Drive Mode routing', () {
    test('defaults to Steward, routes both normal chat and Drive Mode to active agy chat, and switches back to Steward', () async {
      final platform = FakePlatformBridge()
        ..nextVoiceResult = 'Voice status check';
      final backend = _RecordingSessionBackend();
      final controller = CanopyController(
        platform: platform,
        backendOverride: backend,
        initialConfig: const ConnectionConfig(sandboxDemoMode: false),
      );
      await controller.init();
      addTearDown(controller.dispose);

      // Default is Steward (activeSession == null)
      expect(controller.activeSession, isNull);
      await controller.sendChatMessage('Hello Steward');
      expect(backend.stewardChatCalls.length, 1);
      expect(backend.sessionChatCalls, isEmpty);

      // Pick Harbor-1 -> loads transcript and routes BOTH normal chat + Drive Mode to POST /api/chat
      await controller.refreshSessions();
      await controller.selectSession(controller.openTerminalSessions.first);
      expect(controller.activeSession?.title, 'Harbor-1');
      expect(controller.activeSessionTurns.length, 2);
      expect(backend.transcriptRequests, contains('agy:chat-harbor-1'));

      await controller.sendChatMessage('Run harbor tests');
      expect(backend.sessionChatCalls.length, 1);
      expect(backend.sessionChatCalls.last['harness'], 'agy');
      expect(backend.sessionChatCalls.last['session_id'], 'chat-harbor-1');
      expect(backend.sessionChatCalls.last['message'], 'Run harbor tests');
      expect(backend.stewardChatCalls.length, 1);
      expect(controller.activeSessionTurns.length, 4);

      // Drive Mode also routes to Harbor-1 via POST /api/chat!
      await controller.enterDriveMode();
      expect(backend.sessionChatCalls.length, 2);
      expect(backend.sessionChatCalls.last['session_id'], 'chat-harbor-1');
      expect(backend.sessionChatCalls.last['spoken'], isTrue);
      expect(controller.driveReply, contains('Reply from chat-harbor-1'));
      await controller.exitDriveMode();

      // Switch to New agy chat -> sends session_id: "" and promotes returned session_id
      await controller.selectNewAgyChat();
      expect(controller.activeSession?.isNew, isTrue);
      await controller.sendChatMessage('Plan lantern sprint');
      expect(backend.sessionChatCalls.length, 3);
      expect(backend.sessionChatCalls.last['session_id'], '');
      expect(controller.activeSession?.sessionId, 'chat-new-99');
      expect(controller.activeSession?.isNew, isFalse);

      // Switch back to Steward -> routes both normal chat & Drive Mode back to /api/v1/chat
      await controller.selectSteward();
      expect(controller.activeSession, isNull);
      await controller.sendChatMessage('Back to Steward');
      expect(backend.stewardChatCalls.length, 2);

      await controller.enterDriveMode();
      expect(backend.stewardChatCalls.length, 3);
      expect(backend.sessionChatCalls.length, 3);
      await controller.exitDriveMode();
    });
  });

  group('UnifiedCanopyScreen target list & DriveModeScreen subtitle', () {
    testWidgets('pressing sheet header opens 1-tap list in exact order with zero new tabs, loads transcript, and sends', (tester) async {
      final platform = FakePlatformBridge();
      final backend = _RecordingSessionBackend();
      final controller = CanopyController(
        platform: platform,
        backendOverride: backend,
      );
      await controller.init();
      addTearDown(controller.dispose);

      await tester.pumpWidget(CanopyApp(controller: controller));
      await tester.pumpAndSettle();

      // Zero new tabs
      expect(find.byType(NavigationBar), findsNothing);
      expect(find.byKey(const Key('chat-target-header-btn')), findsOneWidget);

      // Tap sheet header to open the 1-tap target picker
      await tester.tap(find.byKey(const Key('chat-target-header-btn')));
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('chat-target-picker-sheet')), findsOneWidget);
      final harborFinder = find.byKey(const Key('session-row-chat-harbor-1'));
      final lanternFinder = find.byKey(const Key('session-row-chat-lantern-2'));
      final stewardFinder = find.byKey(const Key('target-steward-row'));
      final newAgyFinder = find.byKey(const Key('target-new-agy-row'));
      final archiveFinder = find.byKey(const Key('session-row-chat-archive-3'));

      expect(harborFinder, findsOneWidget);
      expect(lanternFinder, findsOneWidget);
      expect(stewardFinder, findsOneWidget);
      expect(newAgyFinder, findsOneWidget);
      expect(archiveFinder, findsOneWidget);

      // Exact required vertical order: open terminals first -> Steward -> New agy chat -> Older chats
      final yHarbor = tester.getTopLeft(harborFinder).dy;
      final yLantern = tester.getTopLeft(lanternFinder).dy;
      final ySteward = tester.getTopLeft(stewardFinder).dy;
      final yNewAgy = tester.getTopLeft(newAgyFinder).dy;
      final yArchive = tester.getTopLeft(archiveFinder).dy;
      expect(yHarbor, lessThan(yLantern));
      expect(yLantern, lessThan(ySteward));
      expect(ySteward, lessThan(yNewAgy));
      expect(yNewAgy, lessThan(yArchive));

      // 1-tap pick Harbor-1 -> closes picker, shows Harbor-1 in header & latest transcript turn immediately visible
      await tester.tap(harborFinder);
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('chat-target-picker-sheet')), findsNothing);
      expect(
        find.descendant(
          of: find.byKey(const Key('chat-target-header-btn')),
          matching: find.text('Harbor-1'),
        ),
        findsOneWidget,
      );
      expect(find.text('Pier two is clear and ready for departure.'), findsOneWidget);

      // Send a message to Harbor-1 and see reply arrive immediately visible in stream
      await tester.enterText(
        find.byKey(const Key('chat-prompt-field')),
        'Check lantern fuel',
      );
      await tester.tap(find.byKey(const Key('chat-send-btn')));
      await tester.pumpAndSettle();

      expect(backend.sessionChatCalls.length, 1);
      expect(find.text('Reply from chat-harbor-1: Check lantern fuel'), findsOneWidget);
    });

    testWidgets('DriveModeScreen has zero new buttons and shows active target name in top subtitle', (tester) async {
      final platform = FakePlatformBridge()
        ..nextVoiceResult = 'How is Harbor-1?';
      final backend = _RecordingSessionBackend();
      final controller = CanopyController(
        platform: platform,
        backendOverride: backend,
        initialConfig: const ConnectionConfig(sandboxDemoMode: false),
      );
      await controller.init();
      await controller.refreshSessions();
      await controller.selectSession(controller.openTerminalSessions.first);
      addTearDown(controller.dispose);

      await tester.pumpWidget(CanopyApp(controller: controller));
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const Key('open-drive-mode-btn')));
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 400));

      expect(find.byType(DriveModeScreen), findsOneWidget);
      expect(find.byKey(const Key('drive-target-subtitle')), findsOneWidget);
      expect(find.text('Harbor-1 · Open in terminal'), findsOneWidget);
      expect(
        tester.widget<Text>(find.byKey(const Key('drive-reply-text'))).data,
        'Reply from chat-harbor-1: How is Harbor-1?',
      );

      // Zero new buttons in DriveModeScreen: only Exit (1 TextButton) + Auto-listen Switch (1 Switch)
      final driveScope = find.byType(DriveModeScreen);
      expect(
        find.descendant(of: driveScope, matching: find.byType(TextButton)),
        findsOneWidget,
      );
      expect(
        find.descendant(of: driveScope, matching: find.byType(IconButton)),
        findsNothing,
      );
      expect(
        find.descendant(of: driveScope, matching: find.byType(FilledButton)),
        findsNothing,
      );
      expect(
        find.descendant(of: driveScope, matching: find.byType(OutlinedButton)),
        findsNothing,
      );
      expect(
        find.descendant(of: driveScope, matching: find.byType(ElevatedButton)),
        findsNothing,
      );
      expect(
        find.descendant(of: driveScope, matching: find.byType(Switch)),
        findsOneWidget,
      );

      await tester.tap(find.byKey(const Key('drive-exit-btn')));
      await tester.pumpAndSettle();
      expect(find.byType(DriveModeScreen), findsNothing);
    });

    testWidgets('Target picker sheet and active chat stream survive 320dp at 2x text scaling', (tester) async {
      tester.view.physicalSize = kNarrow;
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.reset);

      final platform = FakePlatformBridge();
      final backend = _RecordingSessionBackend();
      final controller = CanopyController(
        platform: platform,
        backendOverride: backend,
      );
      await controller.init();
      addTearDown(controller.dispose);

      await tester.pumpWidget(
        MediaQuery(
          data: const MediaQueryData(
            size: kNarrow,
            textScaler: NonLinearTextScaler(kMaxScale),
          ),
          child: MaterialApp(
            theme: buildCanopyTheme(Brightness.light),
            home: Scaffold(
              body: UnifiedCanopyScreen(controller: controller),
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const Key('chat-target-header-btn')));
      await tester.pumpAndSettle();
      expect(tester.takeException(), isNull);

      await tester.tap(find.byKey(const Key('session-row-chat-harbor-1')));
      await tester.pumpAndSettle();
      expect(tester.takeException(), isNull);

      await tester.tap(find.byKey(const Key('open-drive-mode-btn')));
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 400));
      expect(tester.takeException(), isNull);

      await tester.tap(find.byKey(const Key('drive-exit-btn')));
      await tester.pumpAndSettle();
      expect(tester.takeException(), isNull);
    });

    testWidgets('All primary tap targets meet thumb-sized >= 56dp–64dp minimums', (tester) async {
      final platform = FakePlatformBridge();
      final backend = _RecordingSessionBackend();
      final controller = CanopyController(
        platform: platform,
        backendOverride: backend,
      );
      await controller.init();
      addTearDown(controller.dispose);

      await tester.pumpWidget(CanopyApp(controller: controller));
      await tester.pumpAndSettle();

      // Sheet header target switcher & header controls >= 56dp
      expect(tester.getSize(find.byKey(const Key('chat-target-header-btn'))).height, greaterThanOrEqualTo(56.0));
      expect(tester.getSize(find.byKey(const Key('auto-talk-back-switch'))).height, greaterThanOrEqualTo(56.0));
      expect(tester.getSize(find.byKey(const Key('sheet-detent-toggle'))).height, greaterThanOrEqualTo(56.0));
      expect(tester.getSize(find.byKey(const Key('open-drive-mode-btn'))).height, greaterThanOrEqualTo(56.0));
      expect(tester.getSize(find.byKey(const Key('open-settings-btn'))).height, greaterThanOrEqualTo(56.0));

      // Main composer controls: Speak orb >= 64dp, Send/attach >= 56dp
      final speakSize = tester.getSize(find.byKey(const Key('voice-input-btn')));
      expect(speakSize.width, greaterThanOrEqualTo(64.0));
      expect(speakSize.height, greaterThanOrEqualTo(64.0));
      expect(tester.getSize(find.byKey(const Key('chat-send-btn'))).height, greaterThanOrEqualTo(56.0));
      expect(tester.getSize(find.byKey(const Key('paste-image-btn'))).height, greaterThanOrEqualTo(56.0));
      expect(tester.getSize(find.byKey(const Key('gallery-pick-btn'))).height, greaterThanOrEqualTo(56.0));

      // Target picker rows >= 64dp & picker action buttons >= 56dp
      await tester.tap(find.byKey(const Key('chat-target-header-btn')));
      await tester.pumpAndSettle();

      for (final key in const [
        Key('session-row-chat-harbor-1'),
        Key('session-row-chat-lantern-2'),
        Key('target-steward-row'),
        Key('target-new-agy-row'),
        Key('session-row-chat-archive-3'),
      ]) {
        expect(
          tester.getSize(find.byKey(key)).height,
          greaterThanOrEqualTo(64.0),
          reason: '$key should be thumb-sized (>= 64dp)',
        );
      }
      expect(tester.getSize(find.byKey(const Key('refresh-sessions-btn'))).height, greaterThanOrEqualTo(56.0));
      expect(tester.getSize(find.byKey(const Key('close-target-picker-btn'))).height, greaterThanOrEqualTo(56.0));

      // Close picker, open Drive Mode, check Drive Mode targets >= 56dp–64dp
      await tester.tap(find.byKey(const Key('close-target-picker-btn')));
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const Key('open-drive-mode-btn')));
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 400));

      expect(tester.getSize(find.byKey(const Key('drive-exit-btn'))).height, greaterThanOrEqualTo(56.0));
      expect(tester.getSize(find.byKey(const Key('drive-auto-listen-row'))).height, greaterThanOrEqualTo(64.0));

      await tester.tap(find.byKey(const Key('drive-exit-btn')));
      await tester.pumpAndSettle();
    });
  });
}
