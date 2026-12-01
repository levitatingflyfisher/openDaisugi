import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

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
    String? wire,
    String model = 'gemini-4-neon',
    String thinkingLevel = 'high',
    List<MediaAttachment> attachments = const [],
    List<String> attachmentIds = const [],
    bool talkBack = false,
    bool? dryRun,
    String pandoBranch = 'root',
  });

  Future<List<ChatSession>> fetchSessions({bool refresh = false});

  Future<SessionTranscript> fetchSessionTranscript({
    required String sessionId,
    String harness = 'agy',
    int limit = 40,
  });

  Future<SessionChatResponse> sendSessionChat({
    required String message,
    String sessionId = '',
    String harness = 'agy',
    String? repoId,
    bool spoken = false,
    void Function(String delta)? onDelta,
    void Function(String status)? onStatus,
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

  Future<VoiceTranscribeResult> transcribeAudio(
    Uint8List audioBytes, {
    String contentType = 'audio/wav',
    List<String> priorTurns = const [],
  });

  Future<VoiceTranscribeResult> transcribePartialAudio(
    Uint8List audioBytes, {
    String contentType = 'audio/wav',
  });

  Stream<TtsAudioChunk> streamTts(
    String text, {
    String? voice,
    String? engine,
  });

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
    Duration responseTimeout = const Duration(seconds: 25),
  }) async {
    final Uri uri;
    try {
      uri = _uri(path, query);
    } on FormatException {
      throw CanopyApiException(
        'The app can\'t read the host "${config.host}". Check it in Settings.',
      );
    }
    try {
      final req = await _http
          .openUrl(method, uri)
          .timeout(const Duration(seconds: 10));
      _headers.forEach(req.headers.set);
      if (body != null) {
        final encoded = utf8.encode(jsonEncode(body));
        req.contentLength = encoded.length;
        req.add(encoded);
      }
      final resp = await req.close().timeout(responseTimeout);
      final raw = await utf8.decoder.bind(resp).join();
      final trimmed = raw.trimLeft();
      final mime = resp.headers.contentType?.mimeType.toLowerCase();
      if (mime == 'text/html' || trimmed.startsWith('<')) {
        throw CanopyApiException(
          'Port ${config.port} at ${config.cleanHost} returned an HTML page (HTTP ${resp.statusCode}) instead of Canopy JSON. Canopy daemon runs on port 8096.',
          code: 'non_json_html',
        );
      }
      final dynamic decoded;
      try {
        decoded = raw.isNotEmpty ? jsonDecode(raw) : <String, dynamic>{};
      } on FormatException {
        throw CanopyApiException(
          'Port ${config.port} at ${config.cleanHost} returned non-JSON text (HTTP ${resp.statusCode}). Canopy daemon runs on port 8096.',
          code: 'non_json_response',
        );
      }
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
            'Auth token rejected (HTTP 401). Paste the daemon\'s CANOPY_TOKEN in Settings.',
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
        if (err is String && err.trim().isNotEmpty) {
          throw CanopyApiException(
            '${err.trim()} (HTTP ${resp.statusCode})',
            code: 'http_${resp.statusCode}',
          );
        }
        throw CanopyApiException('Daemon returned HTTP ${resp.statusCode}.');
      }
      return decoded;
    } on CanopyApiException {
      rethrow;
    } on HandshakeException {
      throw CanopyApiException(
        'TLS handshake failed for ${config.baseUrl}. If canopy_daemon serves plain HTTP over Tailscale, turn off "Use HTTPS / WSS" in Settings.',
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
    String? wire,
    String model = 'gemini-4-neon',
    String thinkingLevel = 'high',
    List<MediaAttachment> attachments = const [],
    List<String> attachmentIds = const [],
    bool talkBack = false,
    bool? dryRun,
    String pandoBranch = 'root',
  }) async {
    final trimmedWire = wire?.trim();
    final data = await _request(
      'POST',
      '/api/v1/chat',
      responseTimeout: const Duration(seconds: 120),
      body: {
        'prompt': prompt,
        'room': room,
        'repo': repo,
        if (trimmedWire != null && trimmedWire.isNotEmpty) 'wire': trimmedWire,
        'model': model,
        'thinking_level': thinkingLevel,
        'attachments': attachments.map((a) => a.toJson()).toList(),
        'attachment_ids': attachmentIds,
        'talk_back': talkBack,
        'dry_run': dryRun,
        'async': false,
        'pando_branch': pandoBranch,
      },
    );
    return ChatResponse.fromJson(data);
  }

  @override
  Future<List<ChatSession>> fetchSessions({bool refresh = false}) async {
    final data = await _request(
      'GET',
      '/api/sessions',
      query: refresh ? const {'refresh': '1'} : null,
    );
    final raw = data['sessions'];
    if (raw is! List) return const [];
    return ChatSession.parseAndSortList(raw);
  }

  @override
  Future<SessionTranscript> fetchSessionTranscript({
    required String sessionId,
    String harness = 'agy',
    int limit = 40,
  }) async {
    final data = await _request(
      'GET',
      '/api/sessions/transcript',
      query: {
        'harness': harness.isNotEmpty ? harness : 'agy',
        'session_id': sessionId,
        'limit': '$limit',
      },
    );
    return SessionTranscript.fromJson(data);
  }

  @override
  Future<SessionChatResponse> sendSessionChat({
    required String message,
    String sessionId = '',
    String harness = 'agy',
    String? repoId,
    bool spoken = false,
    void Function(String delta)? onDelta,
    void Function(String status)? onStatus,
  }) async {
    final effectiveHarness = harness.trim().isNotEmpty ? harness.trim() : 'agy';
    final submitted = await _request(
      'POST',
      '/api/chat',
      responseTimeout: const Duration(seconds: 120),
      body: {
        'message': message,
        'target_type': 'session',
        'harness': effectiveHarness,
        'session_id': sessionId,
        'async': true,
        if (repoId != null && repoId.trim().isNotEmpty) 'repo_id': repoId.trim(),
        if (spoken) 'spoken': true,
      },
    );

    final jobId = (submitted['job_id'] ?? '').toString().trim();
    if (jobId.isEmpty) {
      final replyText = (submitted['reply_text'] ?? '').toString().trim();
      final outSid = (submitted['session_id'] ?? sessionId).toString().trim();
      return SessionChatResponse(
        replyText: replyText,
        sessionId: outSid,
        harness: (submitted['harness'] ?? effectiveHarness).toString(),
        mode: (submitted['mode'] ?? '').toString(),
      );
    }

    final streamed = StringBuffer();
    Map<String, dynamic>? finalPayload = await _streamChatJob(
      jobId,
      streamed: streamed,
      onDelta: onDelta,
      onStatus: onStatus,
    );

    finalPayload ??= await _pollChatJob(jobId);

    final jobStatus = (finalPayload['status'] ?? '').toString().toLowerCase();
    final rawResult = finalPayload['result'];
    final result = rawResult is Map
        ? Map<String, dynamic>.from(rawResult)
        : finalPayload;

    final failed = jobStatus == 'error' ||
        jobStatus == 'cancelled' ||
        finalPayload['ok'] == false ||
        result['ok'] == false;
    if (failed) {
      final errText = (result['reply_text'] ??
              result['error'] ??
              finalPayload['error'] ??
              'agy turn failed.')
          .toString()
          .trim();
      throw CanopyApiException(
        errText.isNotEmpty ? errText : 'agy turn failed.',
        code: (result['error'] ?? jobStatus).toString(),
      );
    }

    final replyText = (result['reply_text'] ?? '').toString().trim();
    final effectiveReply =
        replyText.isNotEmpty ? replyText : streamed.toString().trim();
    final receipt = result['receipt'] is Map
        ? Map<String, dynamic>.from(result['receipt'] as Map)
        : null;
    final resolvedSid = (result['session_id'] ??
            receipt?['conversation_id'] ??
            sessionId)
        .toString()
        .trim();

    return SessionChatResponse(
      replyText: effectiveReply,
      sessionId: resolvedSid,
      harness: (result['harness'] ?? effectiveHarness).toString(),
      jobId: jobId,
      mode: (result['mode'] ?? '').toString(),
    );
  }

  Future<Map<String, dynamic>?> _streamChatJob(
    String jobId, {
    required StringBuffer streamed,
    void Function(String delta)? onDelta,
    void Function(String status)? onStatus,
  }) async {
    final encodedId = Uri.encodeComponent(jobId);
    final uri = _uri('/api/chat/job/$encodedId/stream');
    try {
      final req = await _http
          .openUrl('GET', uri)
          .timeout(const Duration(seconds: 12));
      _headers.forEach(req.headers.set);
      req.headers.set('Accept', 'text/event-stream');
      final resp = await req.close().timeout(const Duration(seconds: 240));
      if (resp.statusCode >= 400) {
        await resp.drain<void>();
        return null;
      }

      var curEvent = 'message';
      final dataLines = <String>[];
      Map<String, dynamic>? finalPayload;

      void flushFrame() {
        if (dataLines.isEmpty) {
          curEvent = 'message';
          return;
        }
        final rawData = dataLines.join('\n');
        dataLines.clear();
        final evName = curEvent;
        curEvent = 'message';
        final dynamic decoded;
        try {
          decoded = jsonDecode(rawData);
        } catch (_) {
          return;
        }
        if (decoded is! Map<String, dynamic>) return;
        if (evName == 'status') {
          final statusLine =
              (decoded['status_line'] ?? decoded['text'] ?? '').toString().trim();
          if (statusLine.isNotEmpty) onStatus?.call(statusLine);
        } else if (evName == 'delta') {
          final text = (decoded['text'] ?? '').toString();
          if (text.isNotEmpty) {
            streamed.write(text);
            onDelta?.call(text);
          }
        } else if (evName == 'done' || evName == 'error') {
          finalPayload = decoded;
        }
      }

      await for (final line
          in resp.transform(utf8.decoder).transform(const LineSplitter())) {
        if (line.isEmpty) {
          flushFrame();
          if (finalPayload != null) break;
          continue;
        }
        if (line.startsWith(':')) continue;
        if (line.startsWith('event:')) {
          curEvent = line.substring(6).trim();
        } else if (line.startsWith('data:')) {
          dataLines.add(line.substring(5).trimLeft());
        }
      }
      if (finalPayload == null && dataLines.isNotEmpty) {
        flushFrame();
      }
      return finalPayload;
    } on TimeoutException {
      throw const CanopyApiException(
        'Chat turn timed out waiting for reply.',
        code: 'timeout',
      );
    } on SocketException catch (e) {
      throw _classifySocketException(e);
    } catch (_) {
      return null;
    }
  }

  Future<Map<String, dynamic>> _pollChatJob(String jobId) async {
    final encodedId = Uri.encodeComponent(jobId);
    final deadline = DateTime.now().add(const Duration(seconds: 240));
    while (true) {
      final snap = await _request('GET', '/api/chat/job/$encodedId');
      final status = (snap['status'] ?? '').toString().toLowerCase();
      if (status != 'running') return snap;
      if (DateTime.now().isAfter(deadline)) {
        throw const CanopyApiException(
          'Chat turn timed out waiting for reply.',
          code: 'timeout',
        );
      }
      await Future<void>.delayed(const Duration(milliseconds: 350));
    }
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
    final data = await _request(
      'POST',
      '/api/v1/multimodal',
      responseTimeout: const Duration(seconds: 120),
      body: {
        'mime_type': mimeType,
        'data_b64': dataB64,
        'filename': filename,
        'room': room,
        'repo': repo,
        'prompt': prompt,
        'dispatch': dispatch,
        'thinking_level': thinkingLevel,
        'talk_back': talkBack,
      },
    );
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
  Future<VoiceTranscribeResult> transcribeAudio(
    Uint8List audioBytes, {
    String contentType = 'audio/wav',
    List<String> priorTurns = const [],
  }) async {
    final data = await _request(
      'POST',
      '/api/voice/transcribe',
      responseTimeout: const Duration(seconds: 35),
      body: {
        'audio_b64': base64Encode(audioBytes),
        'content_type': contentType,
        'cleanup': true,
        if (priorTurns.isNotEmpty) 'prior_turns': priorTurns,
      },
    );
    return VoiceTranscribeResult.fromJson(data);
  }

  @override
  Future<VoiceTranscribeResult> transcribePartialAudio(
    Uint8List audioBytes, {
    String contentType = 'audio/wav',
  }) async {
    final data = await _request(
      'POST',
      '/api/voice/partial',
      responseTimeout: const Duration(seconds: 10),
      body: {
        'audio_b64': base64Encode(audioBytes),
        'content_type': contentType,
        'cleanup': false,
      },
    );
    return VoiceTranscribeResult.fromJson(data);
  }

  @override
  Stream<TtsAudioChunk> streamTts(
    String text, {
    String? voice,
    String? engine,
  }) {
    final controller = StreamController<TtsAudioChunk>();
    HttpClientRequest? activeReq;
    var cancelled = false;

    controller.onCancel = () {
      cancelled = true;
      try {
        activeReq?.abort();
      } catch (_) {}
    };

    () async {
      try {
        final uri = _uri('/api/voice/tts/stream');
        final req = await _http
            .openUrl('POST', uri)
            .timeout(const Duration(seconds: 12));
        activeReq = req;
        _headers.forEach(req.headers.set);
        req.headers.set('Accept', 'application/x-ndjson');
        final payload = <String, dynamic>{
          'text': text,
          'format': 'wav',
          if (voice != null && voice.isNotEmpty) 'voice': voice,
          if (engine != null && engine.isNotEmpty) 'engine': engine,
        };
        final encoded = utf8.encode(jsonEncode(payload));
        req.contentLength = encoded.length;
        req.add(encoded);
        final resp = await req.close().timeout(const Duration(seconds: 180));
        if (resp.statusCode >= 400) {
          final errBody = await utf8.decoder.bind(resp).join();
          throw CanopyApiException(
            'Voice TTS unavailable (HTTP ${resp.statusCode}): $errBody',
            code: 'tts_unavailable',
          );
        }
        await for (final line
            in resp.transform(utf8.decoder).transform(const LineSplitter())) {
          if (cancelled) break;
          final trimmed = line.trim();
          if (trimmed.isEmpty) continue;
          final dynamic parsed;
          try {
            parsed = jsonDecode(trimmed);
          } catch (_) {
            continue;
          }
          if (parsed is! Map<String, dynamic>) continue;
          final type = parsed['type']?.toString();
          if (type == 'error') {
            throw CanopyApiException(
              (parsed['error'] ?? 'TTS synthesis failed').toString(),
              code: 'tts_error',
            );
          }
          if (type == 'chunk') {
            final b64 = (parsed['audio_b64'] ?? '').toString();
            if (b64.isEmpty) continue;
            controller.add(
              TtsAudioChunk(
                index: (parsed['index'] is num)
                    ? (parsed['index'] as num).toInt()
                    : 0,
                total: (parsed['total'] is num)
                    ? (parsed['total'] as num).toInt()
                    : 1,
                text: (parsed['text'] ?? '').toString(),
                wavBytes: Uint8List.fromList(base64Decode(b64)),
                durationSec: (parsed['duration_sec'] is num)
                    ? (parsed['duration_sec'] as num).toDouble()
                    : 0.0,
                synthMs: (parsed['synth_ms'] is num)
                    ? (parsed['synth_ms'] as num).toDouble()
                    : 0.0,
                engine: (parsed['engine'] ?? 'chatterbox-500m').toString(),
                sampleRate: (parsed['sample_rate'] is num)
                    ? (parsed['sample_rate'] as num).toInt()
                    : 24000,
              ),
            );
          }
        }
      } catch (e, st) {
        if (!cancelled && !controller.isClosed) {
          controller.addError(e, st);
        }
      } finally {
        if (!controller.isClosed) {
          await controller.close();
        }
      }
    }();

    return controller.stream;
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
