import 'dart:async';
import 'dart:io';

import '../models/canopy_models.dart';
import 'canopy_api.dart';

/// Plain http is the normal way to reach a daemon over localhost, the LAN or a
/// tailnet. Anywhere else the token and chat could be read on the way, so the
/// person is asked first. The rule looks at the address the socket will use,
/// because a name proves nothing about where its traffic goes.
bool isPrivateAddress(InternetAddress address) {
  var b = address.rawAddress;
  if (b.length == 16) {
    final mapped = b.take(10).every((x) => x == 0) && b[10] == 0xff && b[11] == 0xff;
    if (!mapped) {
      return address.isLoopback ||
          (b[0] & 0xfe) == 0xfc || // fc00::/7, which holds the tailnet's range
          (b[0] == 0xfe && (b[1] & 0xc0) == 0x80); // fe80::/10
    }
    b = b.sublist(12);
  }
  if (b.length != 4) return false;
  return b[0] == 127 ||
      b[0] == 10 ||
      (b[0] == 172 && (b[1] & 0xf0) == 16) ||
      (b[0] == 192 && b[1] == 168) ||
      (b[0] == 169 && b[1] == 254) ||
      (b[0] == 100 && (b[1] & 0xc0) == 64); // 100.64.0.0/10, the tailnet
}

typedef AddressLookup = Future<List<InternetAddress>> Function(String host);
typedef AddressDial = Future<Socket> Function(InternetAddress address, int port);

Future<Socket> _dial(InternetAddress address, int port) =>
    Socket.connect(address, port, timeout: const Duration(seconds: 3));

/// An [HttpClient] that opens sockets only to the configured daemon. A redirect
/// to another scheme, host or port fails before anything is sent.
HttpClient daemonHttpClient(
  ConnectionConfig config, {
  AddressLookup lookup = InternetAddress.lookup,
  AddressDial dial = _dial,
}) {
  final daemon = Uri.parse(config.baseUrl);
  final client = HttpClient()..connectionTimeout = const Duration(seconds: 6);
  if (!config.usesHttps) {
    // A proxy would carry the plain text somewhere this rule can't see.
    client.findProxy = (_) => 'DIRECT';
  }
  client.connectionFactory = (uri, proxyHost, proxyPort) async {
    if (uri.scheme != daemon.scheme ||
        uri.host != daemon.host ||
        uri.port != daemon.port) {
      throw CanopyApiException(
        '${config.baseUrl} sent the app to another address, so it stopped there.',
      );
    }
    if (config.usesHttps) {
      return proxyHost != null
          ? Socket.startConnect(proxyHost, proxyPort!)
          : SecureSocket.startConnect(uri.host, uri.port);
    }
    final found = await lookup(uri.host);
    final private = found.where(isPrivateAddress).toList();
    final List<InternetAddress> targets;
    if (private.isNotEmpty) {
      targets = private;
    } else if (found.isNotEmpty && !config.allowsPlainHttp) {
      throw PlainHttpNeedsConsent(config.hostAndPort);
    } else {
      targets = found;
    }
    var cancelled = false;
    Future<Socket> connect() async {
      Object failure = SocketException('No address for ${uri.host}');
      for (final address in targets) {
        if (cancelled) break;
        try {
          final socket = await dial(address, uri.port);
          if (!cancelled) return socket;
          socket.destroy();
        } on SocketException catch (e) {
          failure = e;
        }
      }
      throw failure;
    }

    return ConnectionTask.fromSocket(connect(), () => cancelled = true);
  };
  return client;
}
