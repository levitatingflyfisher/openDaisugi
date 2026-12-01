import 'package:canopy_app/models/canopy_models.dart';
import 'package:canopy_app/state/canopy_controller.dart';
import 'package:flutter_test/flutter_test.dart';

import 'widget_test.dart' show FakePlatformBridge;

void main() {
  const badHosts = ['box:80x', '[fd7a::9'];

  void expectError(CanopyController c, String host) {
    expect(c.health, ConnectionHealth.error, reason: host);
    expect(c.errorMessage, contains('"$host"'));
    expect(c.state, isNull);
    expect(c.items, isEmpty);
    expect(c.swarm, isNull);
  }

  test('saving an unreadable host shows an error and no demo data', () async {
    for (final host in badHosts) {
      final c = CanopyController(platform: FakePlatformBridge());
      await c.init();
      expect(c.items, isNotEmpty);
      await c.updateConnection(
        c.config.copyWith(host: host, sandboxDemoMode: false, token: 'dummy'),
      );
      expectError(c, host);
      await c.refreshAll();
      expectError(c, host);
      c.dispose();
    }
  });

  test('starting with an unreadable host shows an error and no demo data',
      () async {
    for (final host in badHosts) {
      final c = CanopyController(
        platform: FakePlatformBridge()
          ..storedConfig = ConnectionConfig(host: host, sandboxDemoMode: false),
      );
      await c.init();
      expectError(c, host);
      await c.refreshAll();
      expectError(c, host);
      c.dispose();
    }
  });
}
