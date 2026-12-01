import 'dart:convert';
import 'dart:io';

import 'package:canopy_app/models/canopy_models.dart';
import 'package:canopy_app/services/canopy_api.dart';
import 'package:canopy_app/services/plain_http.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  test('distinguishes 401 unauthorized, 403 unknown_host, DNS lookup, and refused',
      () async {
    final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    addTearDown(() => server.close(force: true));

    var mode = '401';
    server.listen((req) async {
      req.response.headers.contentType = ContentType.json;
      if (mode == '401') {
        req.response.statusCode = 401;
        req.response.write(jsonEncode({
          'ok': false,
          'error': {'code': 'unauthorized', 'message': 'bad token'},
        }));
      } else if (mode == '403') {
        req.response.statusCode = 403;
        req.response.write(jsonEncode({
          'ok': false,
          'error': {'code': 'unknown_host', 'message': 'unknown host'},
        }));
      }
      await req.response.close();
    });

    final cfg = ConnectionConfig(
      host: '127.0.0.1',
      port: server.port,
      token: 'wrong',
      sandboxDemoMode: false,
    );
    final client = HttpCanopyClient(cfg);
    addTearDown(client.close);

    await expectLater(
      client.fetchState(),
      throwsA(isA<CanopyApiException>()
          .having((e) => e.code, 'code', 'unauthorized')
          .having((e) => e.message, 'message', contains('CANOPY_TOKEN'))),
    );

    mode = '403';
    await expectLater(
      client.fetchState(),
      throwsA(isA<CanopyApiException>()
          .having((e) => e.code, 'code', 'unknown_host')
          .having((e) => e.message, 'message', contains('--allow-origin'))),
    );

    // DNS lookup failure with .tx.net typo hint
    const dnsCfg = ConnectionConfig(
      host: 'box.tail.tx.net',
      port: 8096,
      sandboxDemoMode: false,
    );
    final dnsClient = HttpCanopyClient(
      dnsCfg,
      httpClient: daemonHttpClient(
        dnsCfg,
        lookup: (_) => Future.error(
          const SocketException(
            'Failed host lookup: \'box.tail.tx.net\'',
            osError: OSError('No address associated with hostname', 7),
          ),
        ),
      ),
    );
    addTearDown(dnsClient.close);

    await expectLater(
      dnsClient.fetchState(),
      throwsA(isA<CanopyApiException>()
          .having((e) => e.code, 'code', 'dns_lookup_failed')
          .having((e) => e.message, 'message', contains('.ts.net'))),
    );

    // Connection refused / daemon offline
    const refusedCfg = ConnectionConfig(
      host: '127.0.0.1',
      port: 8096,
      sandboxDemoMode: false,
    );
    final refusedClient = HttpCanopyClient(
      refusedCfg,
      httpClient: daemonHttpClient(
        refusedCfg,
        lookup: (_) async => [InternetAddress.loopbackIPv4],
        dial: (_, _) => Future.error(
          const SocketException(
            'Connection refused',
            osError: OSError('Connection refused', 111),
          ),
        ),
      ),
    );
    addTearDown(refusedClient.close);

    await expectLater(
      refusedClient.fetchState(),
      throwsA(isA<CanopyApiException>()
          .having((e) => e.code, 'code', 'connection_refused')
          .having((e) => e.message, 'message', contains('Daemon offline'))),
    );
  });

  test('returns friendly CanopyApiException for HTML error pages instead of FormatException',
      () async {
    final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    addTearDown(() => server.close(force: true));

    var mode = 'html_404';
    server.listen((req) async {
      if (mode == 'html_404') {
        req.response.statusCode = 404;
        req.response.headers.contentType = ContentType.html;
        req.response.write('<!DOCTYPE HTML><html><body>404 Not Found</body></html>');
      } else if (mode == 'html_plain_header') {
        req.response.statusCode = 200;
        req.response.headers.contentType = ContentType.text;
        req.response.write('  <html><body>Static preview server</body></html>');
      } else if (mode == 'plain_text_502') {
        req.response.statusCode = 502;
        req.response.headers.contentType = ContentType.text;
        req.response.write('Bad Gateway');
      }
      await req.response.close();
    });

    final cfg = ConnectionConfig(
      host: '127.0.0.1',
      port: server.port,
      token: 'tok',
      sandboxDemoMode: false,
    );
    final client = HttpCanopyClient(cfg);
    addTearDown(client.close);

    await expectLater(
      client.fetchState(),
      throwsA(isA<CanopyApiException>()
          .having((e) => e.code, 'code', 'non_json_html')
          .having(
            (e) => e.message,
            'message',
            'Port ${server.port} at 127.0.0.1 returned an HTML page (HTTP 404) instead of Canopy JSON. Canopy daemon runs on port 8096.',
          )),
    );

    mode = 'html_plain_header';
    await expectLater(
      client.fetchState(),
      throwsA(isA<CanopyApiException>()
          .having((e) => e.code, 'code', 'non_json_html')
          .having((e) => e.message, 'message', contains('HTTP 200'))
          .having((e) => e.message, 'message', contains('port 8096'))),
    );

    mode = 'plain_text_502';
    await expectLater(
      client.fetchState(),
      throwsA(isA<CanopyApiException>()
          .having((e) => e.code, 'code', 'non_json_response')
          .having((e) => e.message, 'message', contains('HTTP 502'))
          .having((e) => e.message, 'message', contains('port 8096'))),
    );
  });
}
