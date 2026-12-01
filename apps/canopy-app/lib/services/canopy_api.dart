import 'dart:async';
import 'dart:convert';
import 'dart:io';

import '../models/canopy_models.dart';
import 'plain_http.dart';

class CanopyApiException implements Exception {
  const CanopyApiException(this.message, {this.code, this.wardenVerdict});

  final String message;
  final String? code;
  final String? wardenVerdict;

  @override
  String toString() => message;
}

/// Nothing was sent: the host is outside the private network, and the person
/// hasn't agreed to reach it over plain http.
class PlainHttpNeedsConsent extends CanopyApiException {
  const PlainHttpNeedsConsent(this.hostAndPort)
      : super('Your token and chat would travel unencrypted to $hostAndPort.');

  final String hostAndPort;
}

abstract class CanopyBackend {
  Future<CanopyState> fetchState();

  Future<List<StreamItem>> fetchStream({
    String? room,
    String? repo,
    String? priority,
    String? status,
    int since = 0,
    int limit = 50,
  });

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
  });

  Future<MultimodalUploadResult> uploadMultimodal({
    required String mimeType,
    required String dataB64,
    required String filename,
    required String room,
    required String repo,
    String prompt = '',
    bool dispatch = false,
    String thinkingLevel = 'high',
    bool talkBack = false,
  });

  Future<TriageResult> triage({
    required String itemId,
    required String action,
    String? priority,
    int snoozeMinutes = 30,
    String note = '',
  });

  Future<SwarmSnapshot> fetchSwarm({String room = '#swarm', int since = 0});

  Future<SwarmSnapshot> postSwarm({
    required String action,
    String room = '#swarm',
    String text = '',
    String name = '',
    String brief = '',
    bool dryRun = true,
  });

  Future<CanopyState> toggleDryRun({required bool enabled, String action = 'toggle'});

  Stream<Map<String, dynamic>> connectEvents({
    List<String> rooms = const ['#main', '#swarm', '#family'],
    int since = 0,
  });

  void close();
}

/// Pure dart:io HTTP + WebSocket client implementing the frozen openDaisugi v1 contract.
class HttpCanopyClient implements CanopyBackend {
  HttpCanopyClient(this.config, {HttpClient? httpClient})
      : _http = httpClient ?? daemonHttpClient(config);

  final ConnectionConfig config;
  final HttpClient _http;
  WebSocket? _ws;

  Map<String, String> get _headers => {
        'Content-Type': 'application/json',
        'Accept': 'application/json',
        if (config.token.trim().isNotEmpty)
          'Authorization': 'Bearer ${config.token.trim()}',
      };

  Uri _uri(String path, [Map<String, String>? query]) {
    final base = Uri.parse(config.baseUrl);
    return base.replace(
      path: path,
      queryParameters: (query != null && query.isNotEmpty) ? query : null,
    );
  }

  Future<Map<String, dynamic>> _request(
    String method,
    String path, {
    Map<String, String>? query,
    Map<String, dynamic>? body,
  }) async {
    final Uri uri;
    try {
      uri = _uri(path, query);
    } on FormatException {
      throw CanopyApiException(
        'The app can\'t read the host "${config.host}". Check it on the Connect tab.',
      );
    }
    try {
      final req = await _http
          .openUrl(method, uri)
          .timeout(const Duration(seconds: 8));
      _headers.forEach(req.headers.set);
      if (body != null) {
        req.add(utf8.encode(jsonEncode(body)));
      }
      final resp = await req.close().timeout(const Duration(seconds: 25));
      final raw = await utf8.decoder.bind(resp).join();
      final decoded = raw.isNotEmpty ? jsonDecode(raw) : <String, dynamic>{};
      if (decoded is! Map<String, dynamic>) {
        throw const CanopyApiException('Daemon returned a non-JSON object.');
      }
      if (resp.statusCode >= 400 || decoded['ok'] == false) {
        final err = decoded['error'];
        final errCode = err is Map ? err['code']?.toString() : null;
        final errMsg = err is Map ? err['message']?.toString() : null;
        final wardenVerdict = err is Map ? err['warden_verdict']?.toString() : null;

        if (resp.statusCode == 401 || errCode == 'unauthorized') {
          throw const CanopyApiException(
            'Auth token rejected (HTTP 401). Paste the daemon\'s CANOPY_TOKEN on the Connect tab.',
            code: 'unauthorized',
          );
        }
        if (resp.statusCode == 403 &&
            (errCode == 'unknown_host' || errCode == 'origin_not_allowed')) {
          throw CanopyApiException(
            'Daemon rejected host "${config.cleanHost}" (HTTP 403). Start canopy_daemon with --allow-origin ${config.baseUrl}.',
            code: errCode,
          );
        }
        if (err is Map) {
          throw CanopyApiException(
            errMsg ?? 'Daemon request failed (${resp.statusCode})',
            code: errCode,
            wardenVerdict: wardenVerdict,
          );
        }
        throw CanopyApiException('Daemon returned HTTP ${resp.statusCode}.');
      }
      return decoded;
    } on CanopyApiException {
      rethrow;
    } on HandshakeException {
      throw CanopyApiException(
        'TLS handshake failed for ${config.baseUrl}. If canopy_daemon serves plain HTTP over Tailscale, turn off "Use HTTPS / WSS" on the Connect tab.',
        code: 'tls_handshake_failed',
      );
    } on SocketException catch (e) {
      throw _classifySocketException(e);
    } on TimeoutException {
      throw CanopyApiException(
        'Timed out connecting to ${config.baseUrl}. Check that canopy_daemon is running and port ${config.port} is reachable over Tailscale/LAN.',
        code: 'timeout',
      );
    } catch (e) {
      throw CanopyApiException('Connection error: $e');
    }
  }

  CanopyApiException _classifySocketException(SocketException e) {
    final msg = '${e.message} ${e.osError?.message ?? ''}'.toLowerCase();
    final osCode = e.osError?.errorCode;
    final host = config.cleanHost;

    final isDnsFailure = msg.contains('failed host lookup') ||
        msg.contains('no address associated') ||
        msg.contains('name or service not known') ||
        msg.contains('nodename nor servname') ||
        msg.contains('no address for') ||
        msg.contains('temporary failure in name resolution') ||
        osCode == 7 ||
        osCode == 8;
    if (isDnsFailure) {
      if (ConnectionConfig.suggestTxNetFix(config.host) != null) {
        return CanopyApiException(
          'DNS lookup failed for "$host". Did you mean .ts.net (Tailscale MagicDNS)?',
          code: 'dns_lookup_failed',
        );
      }
      return CanopyApiException(
        'DNS lookup failed for "$host". Check the hostname spelling and verify Tailscale is connected on this device.',
        code: 'dns_lookup_failed',
      );
    }

    final isRefused = msg.contains('connection refused') ||
        msg.contains('refused') ||
        osCode == 111 ||
        osCode == 61;
    if (isRefused) {
      return CanopyApiException(
        'Daemon offline or refused connection at ${config.baseUrl}. Verify canopy-daemon is running and listening on port ${config.port}.',
        code: 'connection_refused',
      );
    }

    final isUnreachable = msg.contains('network is unreachable') ||
        msg.contains('no route to host') ||
        msg.contains('host is down') ||
        osCode == 101 ||
        osCode == 113;
    if (isUnreachable) {
      return CanopyApiException(
        'Network unreachable for ${config.baseUrl}. Verify Wi-Fi or Tailscale VPN is active.',
        code: 'network_unreachable',
      );
    }

    return CanopyApiException(
      'Could not reach canopy_daemon at ${config.baseUrl} (${e.message}). Check Tailscale or switch to Sandbox Demo Mode.',
      code: 'socket_error',
    );
  }

  @override
  Future<CanopyState> fetchState() async {
    final data = await _request('GET', '/api/v1/state');
    return CanopyState.fromJson(data);
  }

  @override
  Future<List<StreamItem>> fetchStream({
    String? room,
    String? repo,
    String? priority,
    String? status,
    int since = 0,
    int limit = 50,
  }) async {
    final q = <String, String>{
      'since': '$since',
      'limit': '$limit',
      'sse': '0',
      if (room != null && room.isNotEmpty) 'room': room,
      if (repo != null && repo.isNotEmpty) 'repo': repo,
      if (priority != null && priority.isNotEmpty) 'priority': priority,
      if (status != null && status.isNotEmpty) 'status': status,
    };
    final data = await _request('GET', '/api/v1/stream', query: q);
    final raw = data['items'];
    if (raw is! List) return const [];
    return raw
        .whereType<Map>()
        .map((e) => StreamItem.fromJson(Map<String, dynamic>.from(e)))
        .toList();
  }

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
    final data = await _request('POST', '/api/v1/chat', body: {
      'prompt': prompt,
      'room': room,
      'repo': repo,
      'wire': wire,
      'model': model,
      'thinking_level': thinkingLevel,
      'attachments': attachments.map((a) => a.toJson()).toList(),
      'attachment_ids': attachmentIds,
      'talk_back': talkBack,
      'dry_run': dryRun,
      'async': false,
      'pando_branch': pandoBranch,
    });
    return ChatResponse.fromJson(data);
  }

  @override
  Future<MultimodalUploadResult> uploadMultimodal({
    required String mimeType,
    required String dataB64,
    required String filename,
    required String room,
    required String repo,
    String prompt = '',
    bool dispatch = false,
    String thinkingLevel = 'high',
    bool talkBack = false,
  }) async {
    final data = await _request('POST', '/api/v1/multimodal', body: {
      'mime_type': mimeType,
      'data_b64': dataB64,
      'filename': filename,
      'room': room,
      'repo': repo,
      'prompt': prompt,
      'dispatch': dispatch,
      'thinking_level': thinkingLevel,
      'talk_back': talkBack,
    });
    return MultimodalUploadResult.fromJson(data);
  }

  @override
  Future<TriageResult> triage({
    required String itemId,
    required String action,
    String? priority,
    int snoozeMinutes = 30,
    String note = '',
  }) async {
    final data = await _request('POST', '/api/v1/triage', body: {
      'item_id': itemId,
      'action': action,
      'priority': ?priority,
      'snooze_minutes': snoozeMinutes,
      'note': note,
    });
    final rawItem = data['item'];
    final rawCounts = data['triage_counts'];
    final counts = <String, int>{'P0': 0, 'P1': 0, 'P2': 0};
    if (rawCounts is Map) {
      for (final e in rawCounts.entries) {
        counts[e.key.toString()] =
            e.value is num ? (e.value as num).toInt() : 0;
      }
    }
    return TriageResult(
      item: rawItem is Map
          ? StreamItem.fromJson(Map<String, dynamic>.from(rawItem))
          : throw const CanopyApiException('Missing item in triage response.'),
      triageCounts: counts,
    );
  }

  @override
  Future<SwarmSnapshot> fetchSwarm({String room = '#swarm', int since = 0}) async {
    final data = await _request('GET', '/api/v1/swarm', query: {
      'room': room,
      'since': '$since',
    });
    return SwarmSnapshot.fromJson(data);
  }

  @override
  Future<SwarmSnapshot> postSwarm({
    required String action,
    String room = '#swarm',
    String text = '',
    String name = '',
    String brief = '',
    bool dryRun = true,
  }) async {
    final data = await _request('POST', '/api/v1/swarm', body: {
      'action': action,
      'room': room,
      'text': text,
      'name': name,
      'brief': brief,
      'dry_run': dryRun,
    });
    final rawSwarm = data['swarm'];
    if (rawSwarm is Map) {
      return SwarmSnapshot.fromJson(Map<String, dynamic>.from(rawSwarm));
    }
    return fetchSwarm(room: room);
  }

  @override
  Future<CanopyState> toggleDryRun({
    required bool enabled,
    String action = 'toggle',
  }) async {
    final data = await _request('POST', '/api/v1/dryrun', body: {
      'enabled': enabled,
      'action': action,
    });
    final rawState = data['state'];
    if (rawState is Map) {
      return CanopyState.fromJson(Map<String, dynamic>.from(rawState));
    }
    return fetchState();
  }

  @override
  Stream<Map<String, dynamic>> connectEvents({
    List<String> rooms = const ['#main', '#swarm', '#family'],
    int since = 0,
  }) {
    final controller = StreamController<Map<String, dynamic>>();
    () async {
      try {
        final ws = await WebSocket.connect(
          config.wsUrl,
          headers: config.token.trim().isNotEmpty
              ? {'Authorization': 'Bearer ${config.token.trim()}'}
              : null,
          customClient: _http,
        ).timeout(const Duration(seconds: 6));
        _ws = ws;
        ws.add(jsonEncode({
          'v': 1,
          'type': 'subscribe',
          'rooms': rooms,
          'since': since,
          'repo': config.activeRepo,
        }));
        ws.listen(
          (event) {
            if (event is String) {
              try {
                final decoded = jsonDecode(event);
                if (decoded is Map<String, dynamic>) {
                  controller.add(decoded);
                }
              } catch (_) {}
            }
          },
          onDone: () => controller.close(),
          onError: (_) => controller.close(),
        );
      } catch (_) {
        await controller.close();
      }
    }();
    return controller.stream;
  }

  @override
  void close() {
    _ws?.close();
    _ws = null;
    _http.close(force: true);
  }
}
