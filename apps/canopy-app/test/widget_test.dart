import 'dart:async';
import 'dart:convert';

import 'package:canopy_app/main.dart';
import 'package:canopy_app/models/canopy_models.dart';
import 'package:canopy_app/services/platform_bridge.dart';
import 'package:canopy_app/services/sandbox_engine.dart';
import 'package:canopy_app/state/canopy_controller.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

class FakePlatformBridge implements CanopyPlatformBridge {
  final List<String> spokenTexts = [];
  final List<String> openedUrls = [];
  final StreamController<SharePayload> shareController =
      StreamController<SharePayload>.broadcast();
  ConnectionConfig storedConfig = const ConnectionConfig(sandboxDemoMode: true);
  String? nextVoiceResult = 'Run dry-run swarm check on openDaisugi';
  SharePayload? nextClipboard;
  MediaAttachment? nextGallery;

  @override
  Stream<SharePayload> get shareStream => shareController.stream;

  @override
  Future<bool> speak(String text) async {
    spokenTexts.add(text);
    return true;
  }

  @override
  Future<void> stopSpeaking() async {}

  @override
  Future<String?> startVoiceInput({String prompt = 'Speak to Canopy'}) async =>
      nextVoiceResult;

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
  }
}

void main() {
  testWidgets('Full 4-tab operator flow: Inbox, Chat multimodal/voice, Floor, Connect',
      (tester) async {
    final platform = FakePlatformBridge();
    final controller = CanopyController(platform: platform);
    await controller.init();
    addTearDown(controller.dispose);

    await tester.pumpWidget(CanopyApp(controller: controller));
    await tester.pumpAndSettle();

    // 1. Inbox tab: shows P0 ask, supports Read Aloud + Approve + Search
    expect(find.text('Approve release tag & APK publish'), findsOneWidget);
    await tester.tap(find.byKey(const Key('read-aloud-evt_40')));
    await tester.pumpAndSettle();
    expect(platform.spokenTexts, isNotEmpty);

    await tester.tap(find.byKey(const Key('approve-evt_40')));
    await tester.pumpAndSettle();
    expect(find.text('APPROVED'), findsOneWidget);

    await tester.enterText(find.byKey(const Key('inbox-search-field')), 'Willow');
    await tester.pumpAndSettle();
    expect(find.text('Willow sync check from kitchen tablet'), findsOneWidget);
    expect(find.text('Approve release tag & APK publish'), findsNothing);

    // 2. Share-Intent receiver jumps straight to Chat with attached image!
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
    expect(controller.selectedTab, 1);
    expect(find.text('shared-screenshot.png'), findsOneWidget);

    // Enable Auto Talk-Back and send multimodal message
    await tester.tap(find.byKey(const Key('auto-talk-back-switch')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('chat-send-btn')));
    await tester.pumpAndSettle();
    expect(platform.spokenTexts.length, greaterThanOrEqualTo(2));

    // Push-to-Talk voice input populates prompt
    await tester.tap(find.byKey(const Key('voice-input-btn')));
    await tester.pumpAndSettle();
    expect(controller.draftChatText, contains('Run dry-run swarm'));

    // 3. Floor tab: repos, active swarms, Pando branches, and 1-tap AAA Floor URL launch
    await tester.tap(find.text('Floor'));
    await tester.pumpAndSettle();
    expect(find.text('Kyoto Workshop Floor'), findsOneWidget);
    expect(find.text('openDaisugi'), findsOneWidget);

    await tester.tap(find.byKey(const Key('open-isometric-floor-btn')));
    await tester.pumpAndSettle();
    expect(platform.openedUrls, contains('http://127.0.0.1:8096/'));

    await tester.scrollUntilVisible(
      find.byKey(const Key('trigger-dryrun-swarm-btn')),
      200,
      scrollable: find.byType(Scrollable).first,
    );
    await tester.tap(find.byKey(const Key('trigger-dryrun-swarm-btn')));
    await tester.pumpAndSettle();
    expect(controller.swarm!.workers.length, greaterThanOrEqualTo(4));

    // 4. Connect tab: Sandbox toggle & anti-chipitis Thinking Level stepper
    await tester.tap(find.text('Connect'));
    await tester.pumpAndSettle();
    expect(find.text('Sandbox Demo Mode (Offline)'), findsOneWidget);

    await tester.scrollUntilVisible(
      find.byKey(const Key('thinking-plus-btn')),
      200,
      scrollable: find.byType(Scrollable).first,
    );
    expect(find.text('high'), findsOneWidget);
    await tester.tap(find.byKey(const Key('thinking-plus-btn')));
    await tester.pumpAndSettle();
    expect(find.text('xhigh'), findsOneWidget);
  });
}
