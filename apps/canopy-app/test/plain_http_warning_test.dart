import 'package:canopy_app/main.dart';
import 'package:canopy_app/models/canopy_models.dart';
import 'package:canopy_app/services/canopy_api.dart';
import 'package:canopy_app/services/sandbox_engine.dart';
import 'package:canopy_app/state/canopy_controller.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'widget_test.dart' show FakePlatformBridge;

/// Asks before plain http to [publicHost], like the real client does.
class _AskingBackend extends SandboxCanopyEngine {
  _AskingBackend(this.config);

  final ConnectionConfig config;

  @override
  Future<CanopyState> fetchState() async {
    if (!config.allowsPlainHttp) throw PlainHttpNeedsConsent(config.hostAndPort);
    return super.fetchState();
  }
}

void main() {
  testWidgets('asks once, and remembers "Connect anyway"', (tester) async {
    final platform = FakePlatformBridge()
      ..storedConfig =
          const ConnectionConfig(host: 'daemon.example', sandboxDemoMode: false);
    final controller =
        CanopyController(platform: platform, daemonClient: _AskingBackend.new);
    addTearDown(controller.dispose);
    await controller.init();
    await tester.pumpWidget(CanopyApp(controller: controller));
    await tester.pumpAndSettle();

    const line =
        'Your token and chat would travel unencrypted to daemon.example:8096.';
    expect(find.text(line), findsOneWidget);

    await tester.tap(find.text('Cancel'));
    await tester.pumpAndSettle();
    expect(find.text(line), findsNothing);
    expect(controller.health, ConnectionHealth.error);
    expect(platform.storedConfig.plainHttpAllowed, isEmpty);

    await controller.refreshAll();
    await tester.pumpAndSettle();
    await tester.tap(find.text('Connect anyway'));
    await tester.pumpAndSettle();
    expect(find.text(line), findsNothing);
    expect(controller.health, ConnectionHealth.connected);
    expect(platform.storedConfig.plainHttpAllowed, {'daemon.example:8096'});

    await controller.refreshAll();
    expect(controller.plainHttpQuestion, isNull);
  });

  testWidgets('the question fits a small screen with large text', (tester) async {
    tester.view.physicalSize = const Size(320, 640);
    tester.view.devicePixelRatio = 1;
    tester.platformDispatcher.textScaleFactorTestValue = 2;
    addTearDown(tester.view.reset);
    addTearDown(tester.platformDispatcher.clearAllTestValues);
    final controller = CanopyController(
      platform: FakePlatformBridge()
        ..storedConfig = const ConnectionConfig(
          host: 'a-rather-long-daemon-name.example',
          sandboxDemoMode: false,
        ),
      daemonClient: _AskingBackend.new,
    );
    addTearDown(controller.dispose);
    await controller.init();
    await tester.pumpWidget(CanopyApp(controller: controller));
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
    expect(find.byKey(const Key('plain-http-question')), findsOneWidget);
    for (final key in ['plain-http-cancel', 'plain-http-connect']) {
      await tester.scrollUntilVisible(
        find.byKey(Key(key)),
        100,
        scrollable: find.byType(Scrollable).first,
      );
      expect(tester.getSize(find.byKey(Key(key))).height, greaterThanOrEqualTo(48));
    }
  });
}
