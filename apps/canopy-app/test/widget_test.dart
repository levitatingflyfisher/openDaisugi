import 'dart:async';
import 'dart:convert';
import 'dart:math' as math;
import 'dart:typed_data';

import 'package:canopy_app/main.dart';
import 'package:canopy_app/models/canopy_models.dart';
import 'package:canopy_app/services/canopy_api.dart';
import 'package:canopy_app/services/platform_bridge.dart';
import 'package:canopy_app/services/sandbox_engine.dart';
import 'package:canopy_app/state/canopy_controller.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

class FakePlatformBridge implements CanopyPlatformBridge {
  final List<String> spokenTexts = [];
  final List<String> openedUrls = [];
  final List<Uint8List> playedWavChunks = [];
  final List<String> focusedWebViewRepos = [];
  int stopPlaybackCalls = 0;
  final StreamController<SharePayload> shareController =
      StreamController<SharePayload>.broadcast();
  final StreamController<double> voiceLevelController =
      StreamController<double>.broadcast();
  final StreamController<Uint8List> partialAudioController =
      StreamController<Uint8List>.broadcast();
  final StreamController<Uint8List?> recordingCompleteController =
      StreamController<Uint8List?>.broadcast();
  final StreamController<String> buildingSelectedController =
      StreamController<String>.broadcast();
  final StreamController<int> audioPlaybackDoneController =
      StreamController<int>.broadcast();

  ConnectionConfig storedConfig = const ConnectionConfig(sandboxDemoMode: true);
  String? nextVoiceResult = 'Run dry-run swarm check on openDaisugi';
  bool nativeRecordingEnabled = false;
  Uint8List? nextRecordedWav;
  SharePayload? nextClipboard;
  MediaAttachment? nextGallery;

  @override
  Stream<SharePayload> get shareStream => shareController.stream;

  @override
  Stream<double> get voiceLevelStream => voiceLevelController.stream;

  @override
  Stream<Uint8List> get partialAudioStream => partialAudioController.stream;

  @override
  Stream<Uint8List?> get recordingCompleteStream =>
      recordingCompleteController.stream;

  @override
  Stream<String> get buildingSelectedStream => buildingSelectedController.stream;

  @override
  Stream<int> get audioPlaybackDoneStream => audioPlaybackDoneController.stream;

  @override
  Future<void> focusFloorWebViewRepo(String repoId) async {
    focusedWebViewRepos.add(repoId);
  }

  @override
  Future<bool> speak(String text) async {
    spokenTexts.add(text);
    return true;
  }

  @override
  Future<void> stopSpeaking() async {
    stopPlaybackCalls++;
  }

  @override
  Future<String?> startVoiceInput({String prompt = 'Speak to Canopy'}) async =>
      nextVoiceResult;

  @override
  Future<bool> startAudioRecording({
    bool autoStopOnSilence = true,
    int silenceMs = 1400,
    int maxMs = 30000,
  }) async {
    if (!nativeRecordingEnabled) return false;
    if (nextRecordedWav != null) {
      scheduleMicrotask(() => recordingCompleteController.add(nextRecordedWav));
    }
    return true;
  }

  @override
  Future<Uint8List?> stopAudioRecording() async => nextRecordedWav;

  @override
  Future<void> cancelAudioRecording() async {}

  @override
  Future<bool> playWavChunk(Uint8List wavBytes, {bool reset = false}) async {
    playedWavChunks.add(wavBytes);
    return true;
  }

  @override
  Future<void> finishAudioStream() async {
    scheduleMicrotask(() => audioPlaybackDoneController.add(1));
  }

  @override
  Future<void> stopAudioPlayback() async {
    stopPlaybackCalls++;
  }

  @override
  Future<SharePayload?> readClipboardImage() async => nextClipboard;

  @override
  Future<MediaAttachment?> pickGalleryImage() async => nextGallery;

  @override
  Future<SharePayload?> getInitialShare() async => null;

  @override
  Future<bool> openUrl(String url) async {
    openedUrls.add(url);
    return true;
  }

  @override
  Future<ConnectionConfig> loadConfig() async => storedConfig;

  @override
  Future<void> saveConfig(ConnectionConfig config) async {
    storedConfig = config;
  }

  @override
  void dispose() {
    shareController.close();
    voiceLevelController.close();
    partialAudioController.close();
    recordingCompleteController.close();
    buildingSelectedController.close();
    audioPlaybackDoneController.close();
  }
}

Uint8List _makePcm16Wav({
  required double durationSec,
  int sampleRate = 16000,
  int amplitude = 6000,
}) {
  final sampleCount = (sampleRate * durationSec).round();
  final dataLen = sampleCount * 2;
  final bytes = Uint8List(44 + dataLen);
  final bd = ByteData.sublistView(bytes);
  bytes.setRange(0, 4, ascii.encode('RIFF'));
  bd.setUint32(4, 36 + dataLen, Endian.little);
  bytes.setRange(8, 12, ascii.encode('WAVE'));
  bytes.setRange(12, 16, ascii.encode('fmt '));
  bd.setUint32(16, 16, Endian.little);
  bd.setUint16(20, 1, Endian.little);
  bd.setUint16(22, 1, Endian.little);
  bd.setUint32(24, sampleRate, Endian.little);
  bd.setUint32(28, sampleRate * 2, Endian.little);
  bd.setUint16(32, 2, Endian.little);
  bd.setUint16(34, 16, Endian.little);
  bytes.setRange(36, 40, ascii.encode('data'));
  bd.setUint32(40, dataLen, Endian.little);
  for (var i = 0; i < sampleCount; i++) {
    final s = (amplitude * math.sin(2 * math.pi * 440 * i / sampleRate)).round();
    bd.setInt16(44 + i * 2, s, Endian.little);
  }
  return bytes;
}

class _FailingTranscribeBackend extends SandboxCanopyEngine {
  int transcribeCalls = 0;

  @override
  Future<VoiceTranscribeResult> transcribeAudio(
    Uint8List audioBytes, {
    String contentType = 'audio/wav',
    List<String> priorTurns = const [],
  }) async {
    transcribeCalls++;
    throw const CanopyApiException(
      'Empty audio payload. (HTTP 400)',
      code: 'http_400',
    );
  }
}

class _ClutteredFloorBackend extends SandboxCanopyEngine {
  @override
  Future<CanopyState> fetchState() async {
    final base = await super.fetchState();
    return CanopyState(
      version: base.version,
      dryRun: base.dryRun,
      mode: base.mode,
      wire: base.wire,
      defaultModel: base.defaultModel,
      wardenMode: base.wardenMode,
      host: base.host,
      rooms: base.rooms,
      repos: const [
        RepoStatus(
          id: 'openDaisugi',
          path: '/code/openDaisugi',
          branch: 'master',
          dirty: true,
          activeAgents: 1,
          status: 'working',
          x: 0,
          y: 0,
        ),
        RepoStatus(
          id: 'pando',
          path: '/code/pando',
          branch: 'main',
          dirty: false,
          activeAgents: 0,
          status: 'idle',
          x: 1,
          y: 0,
        ),
        RepoStatus(
          id: 'openDaisugi-notes',
          path: '/code/openDaisugi-notes',
          branch: 'main',
          dirty: false,
          activeAgents: 0,
          status: 'idle',
          x: 2,
          y: 0,
        ),
        RepoStatus(
          id: 'site-out',
          path: '/code/site-out',
          branch: 'untracked',
          dirty: false,
          activeAgents: 0,
          status: 'unknown',
          x: 0,
          y: 1,
        ),
        RepoStatus(
          id: 'bench-worktrees',
          path: '/code/bench-worktrees',
          branch: 'untracked',
          dirty: false,
          activeAgents: 0,
          status: 'unknown',
          x: 1,
          y: 1,
        ),
      ],
      pando: base.pando,
      router: base.router,
      triageCounts: base.triageCounts,
    );
  }
}

class _FailingChatBackend extends SandboxCanopyEngine {
  @override
  Future<ChatResponse> sendChat({
    required String prompt,
    required String room,
    required String repo,
    String wire = 'gemini',
    String model = 'gemini-4-neon',
    String thinkingLevel = 'high',
    List<MediaAttachment> attachments = const [],
    List<String> attachmentIds = const [],
    bool talkBack = false,
    bool? dryRun,
    String pandoBranch = 'root',
  }) async {
    throw const CanopyApiException(
      'Daemon unreachable on port 8096.',
      code: 'connection_refused',
    );
  }
}

void main() {
  testWidgets(
      'Unified Canopy UI: zero bottom tabs, Kyoto pavilion focus, 1 OF N triage + Undo, multimodal voice, and Settings sheet',
      (tester) async {
    final platform = FakePlatformBridge();
    final controller = CanopyController(platform: platform);
    await controller.init();
    addTearDown(controller.dispose);

    await tester.pumpWidget(CanopyApp(controller: controller));
    await tester.pumpAndSettle();

    // 0. Zero bottom NavigationBar / Inbox / Chat / Floor tabs!
    expect(find.byType(NavigationBar), findsNothing);
    expect(find.text('Workshop'), findsOneWidget);

    // 1. Pinned 1 OF N triage ribbon: Approve + reversible Undo
    expect(find.byKey(const Key('triage-ribbon')), findsOneWidget);
    expect(find.text('1 OF 1'), findsOneWidget);
    await tester.tap(find.byKey(const Key('approve-evt_40')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('triage-undo-bar')), findsOneWidget);
    expect(find.byKey(const Key('triage-ribbon')), findsNothing);

    await tester.tap(find.byKey(const Key('triage-undo-btn')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('triage-ribbon')), findsOneWidget);

    // 2. Tap Kyoto pavilion (or WebView JS bridge) -> focuses Workshop / <Repo> x
    platform.buildingSelectedController.add('openDaisugi');
    await tester.pumpAndSettle();
    expect(controller.focusedRepo, 'openDaisugi');
    expect(find.byKey(const Key('scope-clear-btn')), findsOneWidget);
    expect(find.byKey(const Key('show-all-btn')), findsOneWidget);

    await tester.ensureVisible(find.byKey(const Key('show-all-btn')));
    await tester.tap(find.byKey(const Key('show-all-btn')));
    await tester.pumpAndSettle();
    expect(controller.focusedRepo, isEmpty);
    expect(platform.focusedWebViewRepos, contains(''));

    // 3. Share-Intent receiver attaches image directly into unified composer
    platform.shareController.add(
      SharePayload(
        attachment: MediaAttachment(
          id: 'att_share_1',
          mimeType: 'image/png',
          filename: 'shared-screenshot.png',
          sizeBytes: kDemoSamplePngBytes.length,
          dataB64: base64Encode(kDemoSamplePngBytes),
        ),
        text: 'Inspect this shared screen',
      ),
    );
    await tester.pumpAndSettle();
    expect(find.text('shared-screenshot.png'), findsOneWidget);

    // Enable Auto Talk-Back and send multimodal message
    await tester.tap(find.byKey(const Key('auto-talk-back-switch')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('chat-send-btn')));
    await tester.pumpAndSettle();
    expect(platform.spokenTexts, isNotEmpty);

    // Voice orb populates prompt
    await tester.tap(find.byKey(const Key('voice-input-btn')));
    await tester.pumpAndSettle();
    expect(controller.draftChatText, contains('Run dry-run swarm'));

    // 4. Settings gear opens Connect modal sheet with Thinking Level stepper
    await tester.tap(find.byKey(const Key('open-settings-btn')));
    await tester.pumpAndSettle();
    expect(find.text('Sandbox Demo Mode (Offline)'), findsOneWidget);

    final plusBtn = find.byKey(const Key('thinking-plus-btn'));
    final connectList = find.descendant(
      of: find.byType(ListView),
      matching: find.byType(Scrollable),
    );
    await tester.scrollUntilVisible(
      plusBtn,
      200,
      scrollable: connectList.first,
    );
    expect(find.text('high'), findsOneWidget);
    await tester.tap(plusBtn);
    await tester.pumpAndSettle();
    expect(find.text('xhigh'), findsOneWidget);
  });

  testWidgets('Unified screen visibly renders send errors and never silently no-ops',
      (tester) async {
    final platform = FakePlatformBridge();
    final controller = CanopyController(
      platform: platform,
      backendOverride: _FailingChatBackend(),
    );
    await controller.init();
    addTearDown(controller.dispose);

    await tester.pumpWidget(CanopyApp(controller: controller));
    await tester.pumpAndSettle();

    await tester.enterText(
      find.byKey(const Key('chat-prompt-field')),
      'Hello Steward',
    );
    await tester.tap(find.byKey(const Key('chat-send-btn')));
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('chat-error-banner')), findsOneWidget);
    expect(find.textContaining('Daemon unreachable on port 8096'), findsOneWidget);
  });

  testWidgets('Live-streaming voice captions show human copy only (zero Parakeet/Wispr jargon)',
      (tester) async {
    final platform = FakePlatformBridge()
      ..nativeRecordingEnabled = true
      ..nextRecordedWav = null; // Stay recording while partial chunk arrives
    final controller = CanopyController(platform: platform);
    await controller.init();
    addTearDown(controller.dispose);

    await tester.pumpWidget(CanopyApp(controller: controller));
    await tester.pumpAndSettle();

    // Start recording (does not complete yet)
    unawaited(controller.captureVoicePrompt());
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 50));

    expect(find.byKey(const Key('chat-voice-listening-bar')), findsOneWidget);
    expect(find.text('Listening…'), findsOneWidget);
    expect(find.textContaining('Parakeet'), findsNothing);
    expect(find.textContaining('Wispr'), findsNothing);

    // Emit partial WAV snapshot -> streams live caption text directly above composer!
    platform.partialAudioController.add(_makePcm16Wav(durationSec: 0.5));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 50));

    expect(find.byKey(const Key('live-voice-caption-text')), findsOneWidget);
    expect(find.textContaining('Summarize priority zero tasks'), findsOneWidget);

    // Cancel cleanly
    await tester.tap(find.byKey(const Key('voice-cancel-btn')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('chat-voice-listening-bar')), findsNothing);
  });

  testWidgets('1-Tap Road-Trip Drive Mode opens, speaks reply, supports barge-in and clean exit',
      (tester) async {
    final platform = FakePlatformBridge();
    final controller = CanopyController(platform: platform);
    await controller.init();
    addTearDown(controller.dispose);

    await tester.pumpWidget(CanopyApp(controller: controller));
    await tester.pumpAndSettle();

    await tester.tap(find.byKey(const Key('open-drive-mode-btn')));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 400));

    expect(find.text('Drive Mode'), findsOneWidget);
    expect(find.byKey(const Key('drive-tap-surface')), findsOneWidget);
    expect(find.byKey(const Key('drive-reply-text')), findsOneWidget);
    expect(find.textContaining('Parakeet'), findsNothing);
    expect(find.textContaining('Wispr'), findsNothing);
    expect(platform.spokenTexts, isNotEmpty);

    await tester.tap(find.byKey(const Key('drive-auto-listen-switch')));
    await tester.pump();
    await tester.tap(find.byKey(const Key('drive-exit-btn')));
    await tester.pumpAndSettle();
    expect(find.text('Drive Mode'), findsNothing);
    expect(controller.driveActive, isFalse);
  });

  testWidgets('Drive Mode stops in error state on transcribe failure and never loops',
      (tester) async {
    final platform = FakePlatformBridge()
      ..nativeRecordingEnabled = true
      ..nextRecordedWav = _makePcm16Wav(durationSec: 0.5, amplitude: 8000);
    final backend = _FailingTranscribeBackend();
    final controller = CanopyController(
      platform: platform,
      backendOverride: backend,
      initialConfig: const ConnectionConfig(sandboxDemoMode: false),
    );
    await controller.init();
    addTearDown(controller.dispose);

    await tester.pumpWidget(CanopyApp(controller: controller));
    await tester.pumpAndSettle();

    await tester.tap(find.byKey(const Key('open-drive-mode-btn')));
    await tester.pump();
    await tester.pump(const Duration(seconds: 2));

    expect(controller.drivePhase, DrivePhase.error);
    expect(backend.transcribeCalls, 1);
    expect(find.byKey(const Key('drive-error-text')), findsOneWidget);
    expect(find.textContaining('Empty audio payload. (HTTP 400)'), findsOneWidget);

    await tester.pump(const Duration(seconds: 3));
    expect(backend.transcribeCalls, 1);
    expect(controller.drivePhase, DrivePhase.error);
  });

  testWidgets('Drive Mode guards against silent or sub-0.25s recordings without hitting server',
      (tester) async {
    final platform = FakePlatformBridge()
      ..nativeRecordingEnabled = true
      ..nextRecordedWav = _makePcm16Wav(durationSec: 0.5, amplitude: 0);
    final backend = _FailingTranscribeBackend();
    final controller = CanopyController(
      platform: platform,
      backendOverride: backend,
      initialConfig: const ConnectionConfig(sandboxDemoMode: false),
    );
    await controller.init();
    addTearDown(controller.dispose);

    await tester.pumpWidget(CanopyApp(controller: controller));
    await tester.pumpAndSettle();

    await tester.tap(find.byKey(const Key('open-drive-mode-btn')));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 500));

    expect(backend.transcribeCalls, 0);
    expect(controller.drivePhase, DrivePhase.idle);
    expect(find.byKey(const Key('drive-notice-text')), findsOneWidget);
    expect(find.text("Didn't catch that. Tap to speak."), findsOneWidget);
  });

  testWidgets('Unified screen renders prominent 56dp mic button and Kyoto diorama hides auxiliary clutter',
      (tester) async {
    final platform = FakePlatformBridge();
    final controller = CanopyController(
      platform: platform,
      backendOverride: _ClutteredFloorBackend(),
    );
    await controller.init();
    addTearDown(controller.dispose);

    await tester.pumpWidget(CanopyApp(controller: controller));
    await tester.pumpAndSettle();

    final micSize = tester.getSize(find.byKey(const Key('voice-input-btn')));
    expect(micSize.width, greaterThanOrEqualTo(56.0));
    expect(micSize.height, greaterThanOrEqualTo(56.0));

    expect(find.byKey(const Key('pavilion-openDaisugi')), findsOneWidget);
    expect(find.byKey(const Key('pavilion-pando')), findsOneWidget);
    expect(find.byKey(const Key('pavilion-openDaisugi-notes')), findsNothing);
    expect(find.byKey(const Key('pavilion-site-out')), findsNothing);
    expect(find.byKey(const Key('pavilion-bench-worktrees')), findsNothing);
  });
}
