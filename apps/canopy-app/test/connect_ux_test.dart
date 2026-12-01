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

      await tester.tap(find.text('Connect'));
      await tester.pumpAndSettle();

      final hostField = find.byKey(const Key('connect-host-field'));
      await tester.scrollUntilVisible(
        hostField,
        150,
        scrollable: find.byType(Scrollable).first,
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
        scrollable: find.byType(Scrollable).first,
      );
      await tester.tap(saveBtn);
      await tester.pumpAndSettle();

      expect(controller.config.host, 'box.tailnet.ts.net');
      expect(controller.config.port, 8443);
      expect(controller.config.useHttps, isTrue);
      expect(controller.config.token, 'pasted_secret');
    });
  });
}
