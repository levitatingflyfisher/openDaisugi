import 'package:canopy_app/main.dart';
import 'package:canopy_app/models/canopy_models.dart';
import 'package:canopy_app/state/canopy_controller.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'widget_test.dart' show FakePlatformBridge;

void main() {
  group('ConnectionConfig.parseHostInput & .tx.net typo detection', () {
    test('strips scheme, port, path, and #token fragment cleanly', () {
      final p1 = ConnectionConfig.parseHostInput('http://box.tail.ts.net:8096');
      expect(p1.host, 'box.tail.ts.net');
      expect(p1.port, 8096);
      expect(p1.useHttps, isFalse);
      expect(p1.token, isNull);

      final p2 = ConnectionConfig.parseHostInput(
        'https://box.tail.ts.net:8443/api/v1/state?foo=1',
      );
      expect(p2.host, 'box.tail.ts.net');
      expect(p2.port, 8443);
      expect(p2.useHttps, isTrue);

      final p3 = ConnectionConfig.parseHostInput(
        'http://100.64.0.9:8096/#token=tok_abc_123',
      );
      expect(p3.host, '100.64.0.9');
      expect(p3.port, 8096);
      expect(p3.useHttps, isFalse);
      expect(p3.token, 'tok_abc_123');

      final p4 = ConnectionConfig.parseHostInput('[fd7a:115c:a1e0::9]:8099');
      expect(p4.host, '[fd7a:115c:a1e0::9]');
      expect(p4.port, 8099);

      final p5 = ConnectionConfig.parseHostInput('box:80x');
      expect(p5.host, 'box:80x');
      expect(p5.port, isNull);
    });

    test('detects .tx.net typo and suggests .ts.net fix', () {
      expect(
        ConnectionConfig.suggestTxNetFix('box.tailnet.tx.net'),
        'box.tailnet.ts.net',
      );
      expect(
        ConnectionConfig.suggestTxNetFix('http://box.tailnet.tx.net:8096'),
        'http://box.tailnet.ts.net:8096',
      );
      expect(ConnectionConfig.suggestTxNetFix('box.tailnet.ts.net'), isNull);
      expect(ConnectionConfig.suggestTxNetFix('127.0.0.1'), isNull);
    });

    test('detects .apk download URLs pasted into host input', () {
      expect(
        ConnectionConfig.looksLikeApkUrl(
          'http://host.tailnet.ts.net:8090/canopy-app/canopy-mobile.apk',
        ),
        isTrue,
      );
      expect(
        ConnectionConfig.looksLikeApkUrl(
          'https://box.tail.ts.net:8090/canopy-mobile.APK?v=3',
        ),
        isTrue,
      );
      expect(ConnectionConfig.looksLikeApkUrl('canopy-mobile.apk'), isTrue);
      expect(
        ConnectionConfig.looksLikeApkUrl(
          'http://host.tailnet.ts.net:8096/#token=abc',
        ),
        isFalse,
      );
      expect(ConnectionConfig.looksLikeApkUrl('127.0.0.1'), isFalse);
    });
  });

  group('ConnectScreen live UX', () {
    testWidgets('shows .tx.net typo hint with 1-tap fix and parses pasted URLs',
        (tester) async {
      final platform = FakePlatformBridge();
      final controller = CanopyController(platform: platform);
      await controller.init();
      addTearDown(controller.dispose);

      await tester.pumpWidget(CanopyApp(controller: controller));
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const Key('open-settings-btn')));
      await tester.pumpAndSettle();

      final connectScroll = find.descendant(
        of: find.byType(ListView),
        matching: find.byType(Scrollable),
      );
      final hostField = find.byKey(const Key('connect-host-field'));
      await tester.scrollUntilVisible(
        hostField,
        150,
        scrollable: connectScroll.last,
      );
      await tester.enterText(hostField, 'box.tailnet.tx.net');
      await tester.pumpAndSettle();

      expect(
        find.text('Did you mean .ts.net (Tailscale MagicDNS)?'),
        findsOneWidget,
      );
      final fixBtn = find.byKey(const Key('fix-tx-net-btn'));
      expect(fixBtn, findsOneWidget);
      await tester.tap(fixBtn);
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('tx-net-hint-banner')), findsNothing);
      final tf = tester.widget<TextField>(hostField);
      expect(tf.controller?.text, 'box.tailnet.ts.net');

      // Paste full URL with scheme + port + #token fragment and save
      await tester.enterText(
        hostField,
        'https://box.tailnet.ts.net:8443/#token=pasted_secret',
      );
      await tester.pumpAndSettle();

      final saveBtn = find.byKey(const Key('connect-save-btn'));
      await tester.scrollUntilVisible(
        saveBtn,
        200,
        scrollable: connectScroll.last,
      );
      await tester.drag(connectScroll.last, const Offset(0, -120));
      await tester.pumpAndSettle();
      await tester.tap(saveBtn);
      await tester.pumpAndSettle();

      expect(controller.config.host, 'box.tailnet.ts.net');
      expect(controller.config.port, 8443);
      expect(controller.config.useHttps, isTrue);
      expect(controller.config.token, 'pasted_secret');
    });

    testWidgets('rejects .apk download URL pasted into Host box with friendly warning',
        (tester) async {
      final platform = FakePlatformBridge();
      final controller = CanopyController(platform: platform);
      await controller.init();
      addTearDown(controller.dispose);

      await tester.pumpWidget(CanopyApp(controller: controller));
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const Key('open-settings-btn')));
      await tester.pumpAndSettle();

      final initialHost = controller.config.host;
      final initialPort = controller.config.port;

      final connectScroll = find.descendant(
        of: find.byType(ListView),
        matching: find.byType(Scrollable),
      );
      final hostField = find.byKey(const Key('connect-host-field'));
      await tester.scrollUntilVisible(
        hostField,
        150,
        scrollable: connectScroll.last,
      );
      await tester.enterText(
        hostField,
        'http://box.tailnet.ts.net:8090/canopy-app/canopy-mobile.apk',
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('apk-url-warning-banner')), findsOneWidget);
      expect(
        find.text(
          'That looks like the APK download link (port 8090). Paste the Canopy daemon pairing URL (port 8096).',
        ),
        findsOneWidget,
      );

      final saveBtn = find.byKey(const Key('connect-save-btn'));
      await tester.scrollUntilVisible(
        saveBtn,
        200,
        scrollable: connectScroll.last,
      );
      await tester.drag(connectScroll.last, const Offset(0, -120));
      await tester.pumpAndSettle();
      await tester.tap(saveBtn);
      await tester.pumpAndSettle();

      // Config was NOT overwritten with port 8090 from the APK link.
      expect(controller.config.host, initialHost);
      expect(controller.config.port, initialPort);
      expect(find.byKey(const Key('apk-url-warning-banner')), findsOneWidget);
    });
  });
}
