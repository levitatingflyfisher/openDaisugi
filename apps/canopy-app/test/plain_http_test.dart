import 'dart:convert';
import 'dart:io';

import 'package:canopy_app/models/canopy_models.dart';
import 'package:canopy_app/services/canopy_api.dart';
import 'package:canopy_app/services/plain_http.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  test('private, loopback and tailnet addresses are private; others are not', () {
    const private = [
      '127.0.0.1', '127.9.9.9', '10.0.0.1', '10.255.255.255', //
      '172.16.0.1', '172.31.255.255', '192.168.0.1', '169.254.1.1',
      '100.64.0.0', '100.127.255.255', '::1', 'fc00::1', 'fd7a:115c:a1e0::1',
      'fe80::1', '::ffff:192.168.1.1', '::ffff:100.64.0.1',
    ];
    const public = [
      '8.8.8.8', '9.255.255.255', '11.0.0.1', '172.15.255.255', '172.32.0.1',
      '192.167.1.1', '192.169.1.1', '169.253.1.1', '100.63.255.255',
      '100.128.0.0', '2001:db8::1', 'fe00::1', 'fec0::1', '::ffff:8.8.8.8',
    ];
    for (final a in private) {
      expect(isPrivateAddress(InternetAddress(a)), isTrue, reason: a);
    }
    for (final a in public) {
      expect(isPrivateAddress(InternetAddress(a)), isFalse, reason: a);
    }
  });

  test('an https:// typed before the host is kept', () {
    const typed = ConnectionConfig(host: ' HTTPS://box.example/ ', port: 8443);
    expect(typed.baseUrl, 'https://box.example:8443');
    expect(typed.wsUrl, 'wss://box.example:8443/ws/v1/events');
    expect(const ConnectionConfig(host: 'http://box').baseUrl, 'http://box:8096');
    expect(const ConnectionConfig(host: 'box').baseUrl, 'http://box:8096');
  });

  test('a remembered answer survives saving, for that host and port only', () {
    const config = ConnectionConfig(
      host: 'daemon.example',
      plainHttpAllowed: {'daemon.example:8096', 'other.example:1'},
    );
    final saved = ConnectionConfig.fromMap(
      Map<String, dynamic>.from(jsonDecode(jsonEncode(config.toMap())) as Map),
    );
    expect(saved.plainHttpAllowed, config.plainHttpAllowed);
    expect(saved.allowsPlainHttp, isTrue);
    expect(saved.copyWith(port: 8097).allowsPlainHttp, isFalse);
    expect(saved.copyWith(host: 'sub.daemon.example').allowsPlainHttp, isFalse);
    expect(ConnectionConfig.fromMap(const {}).plainHttpAllowed, isEmpty);
  });

  group('the daemon client', () {
    late HttpServer server;
    late List<String> seen;
    late List<String> dialled;
    String? redirectTo;

    setUp(() async {
      seen = [];
      dialled = [];
      redirectTo = null;
      server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
      server.listen((req) async {
        seen.add('${req.uri.path} ${req.headers.value('authorization')}');
        if (redirectTo != null) {
          await req.response.redirect(Uri.parse(redirectTo!));
          return;
        }
        if (WebSocketTransformer.isUpgradeRequest(req)) {
          (await WebSocketTransformer.upgrade(req)).add('{"type":"hello"}');
          return;
        }
        req.response.write('{"ok":true}');
        await req.response.close();
      });
    });
    tearDown(() => server.close(force: true));

    /// A client whose names resolve to [addresses]; every dial that gets
    /// through lands on the test server.
    HttpCanopyClient client(
      List<String> addresses, {
      String host = 'box',
      Set<String> allowed = const {},
      Set<String> dead = const {},
    }) {
      final config = ConnectionConfig(
        host: host,
        port: server.port,
        token: 'dummy',
        plainHttpAllowed: allowed,
      );
      final c = HttpCanopyClient(
        config,
        httpClient: daemonHttpClient(
          config,
          lookup: (_) async => addresses.map(InternetAddress.new).toList(),
          dial: (address, port) {
            dialled.add(address.address);
            if (dead.contains(address.address)) {
              throw const SocketException('refused');
            }
            return Socket.connect(InternetAddress.loopbackIPv4, port);
          },
        ),
      );
      addTearDown(c.close);
      return c;
    }

    test('reaches a tailnet name over plain http without asking', () async {
      await client(['100.64.0.9'], host: 'box.tail.ts.net').fetchState();
      expect(dialled, ['100.64.0.9']);
      expect(seen, ['/api/v1/state Bearer dummy']);
    });

    test('reaches localhost with its real lookup', () async {
      final c = HttpCanopyClient(
        ConnectionConfig(host: 'localhost', port: server.port, token: 'dummy'),
      );
      addTearDown(c.close);
      await c.fetchState();
      expect(seen, ['/api/v1/state Bearer dummy']);
    });

    test('a typed https:// never falls back to plain http', () async {
      final c = HttpCanopyClient(ConnectionConfig(
        host: 'https://localhost',
        port: server.port,
        token: 'dummy',
      ));
      addTearDown(c.close);
      await expectLater(c.fetchState(), throwsA(isA<CanopyApiException>()));
      expect(seen, isEmpty);
    });

    test('sends nothing to a public address before consent', () async {
      for (final host in ['daemon.example', 'box.tail.ts.net']) {
        final c = client(['203.0.113.5'], host: host);
        await expectLater(
          c.fetchState(),
          throwsA(isA<PlainHttpNeedsConsent>().having(
            (e) => e.hostAndPort,
            'hostAndPort',
            '$host:${server.port}',
          )),
        );
        expect(await c.connectEvents().toList(), isEmpty);
      }
      expect(dialled, isEmpty);
      expect(seen, isEmpty);
    });

    test('reaches a public address after consent', () async {
      await client(
        ['203.0.113.5'],
        host: 'daemon.example',
        allowed: {'daemon.example:${server.port}'},
      ).fetchState();
      expect(dialled, ['203.0.113.5']);
    });

    test('uses only the private addresses of a name that has both', () async {
      await client(
        ['203.0.113.5', 'fd7a::1', '100.64.0.9'],
        dead: {'fd7a::1'},
      ).fetchState();
      expect(dialled, ['fd7a::1', '100.64.0.9']);
    });

    test('opens the event stream on the same rule', () async {
      final first = await client(['192.168.1.9']).connectEvents().first;
      expect(first['type'], 'hello');
      expect(dialled, ['192.168.1.9']);
      expect(seen, ['/ws/v1/events Bearer dummy']);
    });

    test('follows no redirect to another address', () async {
      final other = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
      addTearDown(() => other.close(force: true));
      final reached = <String>[];
      other.listen((req) {
        reached.add(req.uri.path);
        req.response.close();
      });
      for (final target in [
        'http://box:${other.port}/x',
        'http://tail.ts.net:${server.port}/x',
      ]) {
        redirectTo = target;
        final c = client(['100.64.0.9'], host: 'box.tail.ts.net');
        await expectLater(c.fetchState(), throwsA(isA<CanopyApiException>()));
        expect(await c.connectEvents().toList(), isEmpty);
      }
      expect(reached, isEmpty);
      expect(seen.where((s) => s.startsWith('/x')), isEmpty);
    });
  });
}
