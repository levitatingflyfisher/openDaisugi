import 'dart:convert';
import 'dart:typed_data';

class WardenProof {
  const WardenProof({
    required this.mode,
    required this.verdict,
    required this.clause,
    required this.latencyMs,
    this.askId,
  });

  final String mode;
  final String verdict;
  final String clause;
  final double latencyMs;
  final String? askId;

  factory WardenProof.fromJson(Map<String, dynamic> json) {
    return WardenProof(
      mode: (json['mode'] ?? 'dryrun').toString(),
      verdict: (json['verdict'] ?? 'allow').toString(),
      clause: (json['clause'] ?? '').toString(),
      latencyMs: (json['latency_ms'] is num)
          ? (json['latency_ms'] as num).toDouble()
          : 0.0,
      askId: json['ask_id']?.toString(),
    );
  }

  Map<String, dynamic> toJson() => {
        'mode': mode,
        'verdict': verdict,
        'clause': clause,
        'latency_ms': latencyMs,
        'ask_id': askId,
      };
}

class UsageMetrics {
  const UsageMetrics({
    this.inputTokens = 0,
    this.outputTokens = 0,
    this.cachedTokens = 0,
    this.thoughtTokens = 0,
    this.contextTokens = 0,
    this.contextCeiling = 1000000,
    this.tier = 'neon',
    this.estCostUsd = 0.0,
  });

  final int inputTokens;
  final int outputTokens;
  final int cachedTokens;
  final int thoughtTokens;
  final int contextTokens;
  final int contextCeiling;
  final String tier;
  final double estCostUsd;

  factory UsageMetrics.fromJson(Map<String, dynamic> json) {
    int asInt(dynamic v, [int fallback = 0]) =>
        v is num ? v.toInt() : int.tryParse('$v') ?? fallback;

    return UsageMetrics(
      inputTokens: asInt(json['input_tokens']),
      outputTokens: asInt(json['output_tokens']),
      cachedTokens: asInt(json['cached_tokens'] ?? json['cache_read_input_tokens']),
      thoughtTokens: asInt(json['thought_tokens']),
      contextTokens: asInt(json['context_tokens']),
      contextCeiling: asInt(json['context_ceiling'], 1000000),
      tier: (json['tier'] ?? 'neon').toString(),
      estCostUsd: (json['est_cost_usd'] is num)
          ? (json['est_cost_usd'] as num).toDouble()
          : 0.0,
    );
  }

  Map<String, dynamic> toJson() => {
        'input_tokens': inputTokens,
        'output_tokens': outputTokens,
        'cached_tokens': cachedTokens,
        'thought_tokens': thoughtTokens,
        'context_tokens': contextTokens,
        'context_ceiling': contextCeiling,
        'tier': tier,
        'est_cost_usd': estCostUsd,
      };
}

class MediaAttachment {
  const MediaAttachment({
    required this.id,
    required this.mimeType,
    required this.filename,
    required this.sizeBytes,
    this.dataB64,
    this.caption,
    this.previewUrl,
  });

  final String id;
  final String mimeType;
  final String filename;
  final int sizeBytes;
  final String? dataB64;
  final String? caption;
  final String? previewUrl;

  bool get isImage => mimeType.startsWith('image/');

  Uint8List? decodeBytes() {
    final raw = dataB64;
    if (raw == null || raw.isEmpty) return null;
    try {
      return base64Decode(raw);
    } catch (_) {
      return null;
    }
  }

  factory MediaAttachment.fromJson(Map<String, dynamic> json) {
    return MediaAttachment(
      id: (json['id'] ?? '').toString(),
      mimeType: (json['mime_type'] ?? 'image/png').toString(),
      filename: (json['filename'] ?? 'attachment.png').toString(),
      sizeBytes: (json['size_bytes'] is num)
          ? (json['size_bytes'] as num).toInt()
          : 0,
      dataB64: json['data_b64']?.toString(),
      caption: json['caption']?.toString(),
      previewUrl: json['preview_url']?.toString(),
    );
  }

  Map<String, dynamic> toJson() => {
        'id': id,
        'mime_type': mimeType,
        'filename': filename,
        'size_bytes': sizeBytes,
        if (dataB64 != null) 'data_b64': dataB64,
        if (caption != null) 'caption': caption,
      };
}

class StreamItem {
  const StreamItem({
    required this.id,
    required this.seq,
    required this.ts,
    required this.room,
    required this.willowPath,
    required this.repo,
    required this.author,
    required this.kind,
    required this.priority,
    required this.status,
    required this.title,
    required this.body,
    required this.spokenBrief,
    this.attachments = const [],
    this.warden,
    this.usage,
    this.pandoHash = '',
    this.replyTo,
  });

  final String id;
  final int seq;
  final String ts;
  final String room;
  final String willowPath;
  final String repo;
  final String author;
  final String kind;
  final String priority; // P0 | P1 | P2
  final String status; // unread | read | snoozed | archived | approved | denied
  final String title;
  final String body;
  final String spokenBrief;
  final List<MediaAttachment> attachments;
  final WardenProof? warden;
  final UsageMetrics? usage;
  final String pandoHash;
  final String? replyTo;

  bool get isWardenAsk =>
      kind == 'warden_ask' || (warden?.verdict == 'ask' && status != 'approved' && status != 'denied');

  String get textForSpeech =>
      spokenBrief.trim().isNotEmpty ? spokenBrief.trim() : '$title. $body';

  StreamItem copyWith({
    String? priority,
    String? status,
    String? body,
    String? spokenBrief,
    WardenProof? warden,
  }) {
    return StreamItem(
      id: id,
      seq: seq,
      ts: ts,
      room: room,
      willowPath: willowPath,
      repo: repo,
      author: author,
      kind: kind,
      priority: priority ?? this.priority,
      status: status ?? this.status,
      title: title,
      body: body ?? this.body,
      spokenBrief: spokenBrief ?? this.spokenBrief,
      attachments: attachments,
      warden: warden ?? this.warden,
      usage: usage,
      pandoHash: pandoHash,
      replyTo: replyTo,
    );
  }

  factory StreamItem.fromJson(Map<String, dynamic> json) {
    final rawAttachments = json['attachments'];
    final attachments = <MediaAttachment>[];
    if (rawAttachments is List) {
      for (final entry in rawAttachments) {
        if (entry is Map<String, dynamic>) {
          attachments.add(MediaAttachment.fromJson(entry));
        } else if (entry is Map) {
          attachments.add(MediaAttachment.fromJson(Map<String, dynamic>.from(entry)));
        }
      }
    }

    final rawWarden = json['warden'];
    final rawUsage = json['usage'];

    return StreamItem(
      id: (json['id'] ?? '').toString(),
      seq: (json['seq'] is num) ? (json['seq'] as num).toInt() : 0,
      ts: (json['ts'] ?? '').toString(),
      room: (json['room'] ?? '#main').toString(),
      willowPath: (json['willow_path'] ?? '').toString(),
      repo: (json['repo'] ?? 'openDaisugi').toString(),
      author: (json['author'] ?? 'sprig').toString(),
      kind: (json['kind'] ?? 'chat').toString(),
      priority: (json['priority'] ?? 'P2').toString(),
      status: (json['status'] ?? 'unread').toString(),
      title: (json['title'] ?? '').toString(),
      body: (json['body'] ?? '').toString(),
      spokenBrief: (json['spoken_brief'] ?? '').toString(),
      attachments: attachments,
      warden: rawWarden is Map
          ? WardenProof.fromJson(Map<String, dynamic>.from(rawWarden))
          : null,
      usage: rawUsage is Map
          ? UsageMetrics.fromJson(Map<String, dynamic>.from(rawUsage))
          : null,
      pandoHash: (json['pando_hash'] ?? '').toString(),
      replyTo: json['reply_to']?.toString(),
    );
  }
}

class RoomSummary {
  const RoomSummary({
    required this.id,
    required this.unread,
    required this.peers,
    required this.kind,
  });

  final String id;
  final int unread;
  final int peers;
  final String kind;

  factory RoomSummary.fromJson(Map<String, dynamic> json) => RoomSummary(
        id: (json['id'] ?? '#main').toString(),
        unread: (json['unread'] is num) ? (json['unread'] as num).toInt() : 0,
        peers: (json['peers'] is num) ? (json['peers'] as num).toInt() : 1,
        kind: (json['kind'] ?? 'singleplayer').toString(),
      );
}

class RepoStatus {
  const RepoStatus({
    required this.id,
    required this.path,
    required this.branch,
    required this.dirty,
    required this.activeAgents,
    required this.status,
    this.x = 0,
    this.y = 0,
  });

  final String id;
  final String path;
  final String branch;
  final bool dirty;
  final int activeAgents;
  final String status; // idle | working | blocked | done
  final double x;
  final double y;

  factory RepoStatus.fromJson(Map<String, dynamic> json) => RepoStatus(
        id: (json['id'] ?? '').toString(),
        path: (json['path'] ?? '').toString(),
        branch: (json['branch'] ?? 'main').toString(),
        dirty: json['dirty'] == true,
        activeAgents: (json['active_agents'] is num)
            ? (json['active_agents'] as num).toInt()
            : 0,
        status: (json['status'] ?? 'idle').toString(),
        x: (json['x'] is num) ? (json['x'] as num).toDouble() : 0.0,
        y: (json['y'] is num) ? (json['y'] as num).toDouble() : 0.0,
      );
}

class PandoSummary {
  const PandoSummary({
    required this.store,
    required this.rootHash,
    required this.nodes,
    required this.branches,
  });

  final String store;
  final String rootHash;
  final int nodes;
  final List<String> branches;

  factory PandoSummary.fromJson(Map<String, dynamic> json) {
    final rawBranches = json['branches'];
    return PandoSummary(
      store: (json['store'] ?? 'work').toString(),
      rootHash: (json['root_hash'] ?? '').toString(),
      nodes: (json['nodes'] is num) ? (json['nodes'] as num).toInt() : 0,
      branches: rawBranches is List
          ? rawBranches.map((e) => e.toString()).toList()
          : const ['root'],
    );
  }
}

class RouterSummary {
  const RouterSummary({
    required this.activeTier,
    required this.compiledPathways,
    required this.cacheHitPct,
    required this.contextCeiling,
  });

  final String activeTier;
  final int compiledPathways;
  final double cacheHitPct;
  final int contextCeiling;

  factory RouterSummary.fromJson(Map<String, dynamic> json) => RouterSummary(
        activeTier: (json['active_tier'] ?? 'neon').toString(),
        compiledPathways: (json['compiled_pathways'] is num)
            ? (json['compiled_pathways'] as num).toInt()
            : 0,
        cacheHitPct: (json['cache_hit_pct'] is num)
            ? (json['cache_hit_pct'] as num).toDouble()
            : 0.0,
        contextCeiling: (json['context_ceiling'] is num)
            ? (json['context_ceiling'] as num).toInt()
            : 1000000,
      );
}

class CanopyState {
  const CanopyState({
    required this.version,
    required this.dryRun,
    required this.mode,
    required this.wire,
    required this.defaultModel,
    required this.wardenMode,
    required this.host,
    required this.rooms,
    required this.repos,
    required this.pando,
    required this.router,
    required this.triageCounts,
  });

  final String version;
  final bool dryRun;
  final String mode;
  final String wire;
  final String defaultModel;
  final String wardenMode;
  final String host;
  final List<RoomSummary> rooms;
  final List<RepoStatus> repos;
  final PandoSummary pando;
  final RouterSummary router;
  final Map<String, int> triageCounts;

  factory CanopyState.fromJson(Map<String, dynamic> json) {
    final rawRooms = json['rooms'];
    final rawRepos = json['repos'];
    final rawPando = json['pando'];
    final rawRouter = json['router'];
    final rawTriage = json['triage_counts'];

    final triage = <String, int>{'P0': 0, 'P1': 0, 'P2': 0};
    if (rawTriage is Map) {
      for (final entry in rawTriage.entries) {
        final v = entry.value;
        triage[entry.key.toString()] =
            v is num ? v.toInt() : int.tryParse('$v') ?? 0;
      }
    }

    return CanopyState(
      version: (json['version'] ?? 'v1').toString(),
      dryRun: json['dry_run'] == true,
      mode: (json['mode'] ?? 'dryrun').toString(),
      wire: (json['wire'] ?? 'pi').toString(),
      defaultModel: (json['default_model'] ?? 'gemini-4-neon').toString(),
      wardenMode: (json['warden_mode'] ?? 'enforce').toString(),
      host: (json['host'] ?? '127.0.0.1:8096').toString(),
      rooms: rawRooms is List
          ? rawRooms
              .whereType<Map>()
              .map((e) => RoomSummary.fromJson(Map<String, dynamic>.from(e)))
              .toList()
          : const [],
      repos: rawRepos is List
          ? rawRepos
              .whereType<Map>()
              .map((e) => RepoStatus.fromJson(Map<String, dynamic>.from(e)))
              .toList()
          : const [],
      pando: rawPando is Map
          ? PandoSummary.fromJson(Map<String, dynamic>.from(rawPando))
          : const PandoSummary(
              store: 'work',
              rootHash: 'pando:0000',
              nodes: 0,
              branches: ['root'],
            ),
      router: rawRouter is Map
          ? RouterSummary.fromJson(Map<String, dynamic>.from(rawRouter))
          : const RouterSummary(
              activeTier: 'neon',
              compiledPathways: 0,
              cacheHitPct: 0.0,
              contextCeiling: 1000000,
            ),
      triageCounts: triage,
    );
  }
}

class SwarmWorker {
  const SwarmWorker({
    required this.name,
    required this.state,
    required this.model,
    required this.repo,
    required this.pandoHash,
    required this.lastSeq,
  });

  final String name;
  final String state; // working | waiting | done | dq
  final String model;
  final String repo;
  final String pandoHash;
  final int lastSeq;

  factory SwarmWorker.fromJson(Map<String, dynamic> json) => SwarmWorker(
        name: (json['name'] ?? '').toString(),
        state: (json['state'] ?? 'waiting').toString(),
        model: (json['model'] ?? 'gemini-4-neon').toString(),
        repo: (json['repo'] ?? 'openDaisugi').toString(),
        pandoHash: (json['pando_hash'] ?? '').toString(),
        lastSeq: (json['last_seq'] is num) ? (json['last_seq'] as num).toInt() : 0,
      );
}

class KaggleCandidate {
  const KaggleCandidate({
    required this.candidate,
    required this.score,
    required this.dq,
    required this.round,
    this.dqReasons = const [],
  });

  final String candidate;
  final double score;
  final bool dq;
  final int round;
  final List<String> dqReasons;

  factory KaggleCandidate.fromJson(Map<String, dynamic> json) => KaggleCandidate(
        candidate: (json['candidate'] ?? 'Candidate').toString(),
        score: (json['score'] is num) ? (json['score'] as num).toDouble() : 0.0,
        dq: json['dq'] == true,
        round: (json['round'] is num) ? (json['round'] as num).toInt() : 1,
        dqReasons: json['dq_reasons'] is List
            ? (json['dq_reasons'] as List).map((e) => e.toString()).toList()
            : const [],
      );
}

class KaggleState {
  const KaggleState({
    this.runId,
    this.round = 1,
    this.maxRounds = 4,
    this.winThreshold = 9.0,
    this.status = 'idle',
    this.leaderboard = const [],
  });

  final String? runId;
  final int round;
  final int maxRounds;
  final double winThreshold;
  final String status;
  final List<KaggleCandidate> leaderboard;

  factory KaggleState.fromJson(Map<String, dynamic> json) {
    final rawLb = json['leaderboard'];
    return KaggleState(
      runId: json['run_id']?.toString(),
      round: (json['round'] is num) ? (json['round'] as num).toInt() : 1,
      maxRounds: (json['max_rounds'] is num) ? (json['max_rounds'] as num).toInt() : 4,
      winThreshold: (json['win_threshold'] is num)
          ? (json['win_threshold'] as num).toDouble()
          : 9.0,
      status: (json['status'] ?? 'idle').toString(),
      leaderboard: rawLb is List
          ? rawLb
              .whereType<Map>()
              .map((e) => KaggleCandidate.fromJson(Map<String, dynamic>.from(e)))
              .toList()
          : const [],
    );
  }
}

class SwarmSnapshot {
  const SwarmSnapshot({
    required this.room,
    required this.workers,
    required this.messages,
    required this.kaggle,
  });

  final String room;
  final List<SwarmWorker> workers;
  final List<StreamItem> messages;
  final KaggleState kaggle;

  factory SwarmSnapshot.fromJson(Map<String, dynamic> json) {
    final rawWorkers = json['workers'];
    final rawMessages = json['messages'];
    final rawKaggle = json['kaggle'];
    return SwarmSnapshot(
      room: (json['room'] ?? '#swarm').toString(),
      workers: rawWorkers is List
          ? rawWorkers
              .whereType<Map>()
              .map((e) => SwarmWorker.fromJson(Map<String, dynamic>.from(e)))
              .toList()
          : const [],
      messages: rawMessages is List
          ? rawMessages
              .whereType<Map>()
              .map((e) => StreamItem.fromJson(Map<String, dynamic>.from(e)))
              .toList()
          : const [],
      kaggle: rawKaggle is Map
          ? KaggleState.fromJson(Map<String, dynamic>.from(rawKaggle))
          : const KaggleState(),
    );
  }
}

class ChatResponse {
  const ChatResponse({
    required this.jobId,
    required this.status,
    required this.item,
    required this.answer,
    required this.spokenBrief,
    this.warden,
    this.usage,
    this.pandoHash = '',
  });

  final String jobId;
  final String status;
  final StreamItem item;
  final String answer;
  final String spokenBrief;
  final WardenProof? warden;
  final UsageMetrics? usage;
  final String pandoHash;

  factory ChatResponse.fromJson(Map<String, dynamic> json) {
    final rawItem = json['item'];
    final rawWarden = json['warden'];
    final rawUsage = json['usage'];
    final answer = (json['answer'] ?? '').toString();
    final spoken = (json['spoken_brief'] ?? answer).toString();
    return ChatResponse(
      jobId: (json['job_id'] ?? 'job_local').toString(),
      status: (json['status'] ?? 'done').toString(),
      item: rawItem is Map
          ? StreamItem.fromJson(Map<String, dynamic>.from(rawItem))
          : StreamItem(
              id: 'evt_${DateTime.now().millisecondsSinceEpoch}',
              seq: 0,
              ts: DateTime.now().toUtc().toIso8601String(),
              room: '#main',
              willowPath: '/rooms/main/messages/chat',
              repo: 'openDaisugi',
              author: 'sprig',
              kind: 'chat',
              priority: 'P1',
              status: 'unread',
              title: 'Sprig reply',
              body: answer,
              spokenBrief: spoken,
            ),
      answer: answer,
      spokenBrief: spoken,
      warden: rawWarden is Map
          ? WardenProof.fromJson(Map<String, dynamic>.from(rawWarden))
          : null,
      usage: rawUsage is Map
          ? UsageMetrics.fromJson(Map<String, dynamic>.from(rawUsage))
          : null,
      pandoHash: (json['pando_hash'] ?? '').toString(),
    );
  }
}

class MultimodalUploadResult {
  const MultimodalUploadResult({
    required this.attachment,
    required this.previewUrl,
    this.chatResult,
  });

  final MediaAttachment attachment;
  final String previewUrl;
  final ChatResponse? chatResult;

  factory MultimodalUploadResult.fromJson(Map<String, dynamic> json) {
    final rawAtt = json['attachment'];
    final rawChat = json['chat_result'];
    return MultimodalUploadResult(
      attachment: rawAtt is Map
          ? MediaAttachment.fromJson(Map<String, dynamic>.from(rawAtt))
          : const MediaAttachment(
              id: 'att_unknown',
              mimeType: 'image/png',
              filename: 'paste.png',
              sizeBytes: 0,
            ),
      previewUrl: (json['preview_url'] ?? '').toString(),
      chatResult: rawChat is Map
          ? ChatResponse.fromJson(Map<String, dynamic>.from(rawChat))
          : null,
    );
  }
}

class TriageResult {
  const TriageResult({
    required this.item,
    required this.triageCounts,
  });

  final StreamItem item;
  final Map<String, int> triageCounts;
}

class SharePayload {
  const SharePayload({
    this.attachment,
    this.text,
  });

  final MediaAttachment? attachment;
  final String? text;

  bool get isEmpty => attachment == null && (text == null || text!.trim().isEmpty);
}

class ParsedHostInput {
  const ParsedHostInput({
    required this.host,
    this.port,
    this.useHttps,
    this.token,
  });

  final String host;
  final int? port;
  final bool? useHttps;
  final String? token;
}

class ConnectionConfig {
  const ConnectionConfig({
    this.host = '127.0.0.1',
    this.port = 8096,
    this.useHttps = false,
    this.token = '',
    this.sandboxDemoMode = true,
    this.autoTalkBack = false,
    this.thinkingLevel = 'high',
    this.activeRoom = '#main',
    this.activeRepo = 'openDaisugi',
    this.plainHttpAllowed = const {},
  });

  final String host;
  final int port;
  final bool useHttps;
  final String token;
  final bool sandboxDemoMode;
  final bool autoTalkBack;
  final String thinkingLevel; // low | medium | high | xhigh
  final String activeRoom;
  final String activeRepo;

  /// The `host:port` pairs outside the private network that the person agreed
  /// to reach over plain http.
  final Set<String> plainHttpAllowed;

  /// The switch, or an `https://` typed in front of the host.
  bool get usesHttps =>
      useHttps || host.trim().toLowerCase().startsWith('https://');

  String get scheme => usesHttps ? 'https' : 'http';
  String get wsScheme => usesHttps ? 'wss' : 'ws';

  String get cleanHost {
    var h = host.trim().replaceFirst(RegExp('^https?://', caseSensitive: false), '');
    final slashIdx = h.indexOf('/');
    if (slashIdx >= 0) h = h.substring(0, slashIdx);
    final hashIdx = h.indexOf('#');
    if (hashIdx >= 0) h = h.substring(0, hashIdx);
    final queryIdx = h.indexOf('?');
    if (queryIdx >= 0) h = h.substring(0, queryIdx);
    h = h.trim();
    if (h.isEmpty) return '127.0.0.1';
    try {
      Uri.parseIPv6Address(h);
      return '[$h]';
    } on FormatException {
      return h;
    }
  }

  /// Parses a user-pasted host or full URL (such as `http://box.tail.ts.net:8096`
  /// or `http://box.tail.ts.net:8096/#token=...`) into discrete host, optional
  /// port, optional scheme, and optional pairing token.
  static ParsedHostInput parseHostInput(String raw) {
    var text = raw.trim();
    if (text.isEmpty) {
      return const ParsedHostInput(host: '');
    }

    bool? useHttps;
    final lower = text.toLowerCase();
    if (lower.startsWith('https://')) {
      useHttps = true;
      text = text.substring(8);
    } else if (lower.startsWith('http://')) {
      useHttps = false;
      text = text.substring(7);
    }

    String? extractedToken;
    final hashIdx = text.indexOf('#');
    if (hashIdx >= 0) {
      final fragment = text.substring(hashIdx + 1);
      text = text.substring(0, hashIdx);
      try {
        final params = Uri.splitQueryString(fragment);
        final tok = (params['token'] ?? '').trim();
        if (tok.isNotEmpty) {
          extractedToken = tok;
        }
      } catch (_) {}
    }

    final queryIdx = text.indexOf('?');
    if (queryIdx >= 0) {
      text = text.substring(0, queryIdx);
    }
    final slashIdx = text.indexOf('/');
    if (slashIdx >= 0) {
      text = text.substring(0, slashIdx);
    }
    text = text.trim();

    if (text.isEmpty) {
      return ParsedHostInput(host: '', useHttps: useHttps, token: extractedToken);
    }

    // Bracketed IPv6, e.g. `[fd7a::1]:8096` or `[::1]`
    if (text.startsWith('[')) {
      final closeIdx = text.indexOf(']');
      if (closeIdx > 0) {
        final ipv6 = text.substring(0, closeIdx + 1);
        final rest = text.substring(closeIdx + 1);
        if (rest.startsWith(':')) {
          final parsedPort = int.tryParse(rest.substring(1));
          if (parsedPort != null && parsedPort > 0 && parsedPort <= 65535) {
            return ParsedHostInput(
              host: ipv6,
              port: parsedPort,
              useHttps: useHttps,
              token: extractedToken,
            );
          }
        } else if (rest.isEmpty) {
          return ParsedHostInput(
            host: ipv6,
            useHttps: useHttps,
            token: extractedToken,
          );
        }
      }
      return ParsedHostInput(host: text, useHttps: useHttps, token: extractedToken);
    }

    // Bare IPv6 address (contains multiple colons)
    if (text.indexOf(':') != text.lastIndexOf(':')) {
      return ParsedHostInput(host: text, useHttps: useHttps, token: extractedToken);
    }

    // Hostname or IPv4 with optional `:port`
    final colonIdx = text.lastIndexOf(':');
    if (colonIdx > 0) {
      final maybePort = int.tryParse(text.substring(colonIdx + 1));
      if (maybePort != null && maybePort > 0 && maybePort <= 65535) {
        return ParsedHostInput(
          host: text.substring(0, colonIdx),
          port: maybePort,
          useHttps: useHttps,
          token: extractedToken,
        );
      }
    }

    return ParsedHostInput(host: text, useHttps: useHttps, token: extractedToken);
  }

  static const String apkUrlWarningMessage =
      'That looks like the APK download link (port 8090). Paste the Canopy daemon pairing URL (port 8096).';

  /// Returns true when the pasted host input looks like an Android `.apk`
  /// download link rather than a Canopy daemon host/pairing URL.
  static bool looksLikeApkUrl(String raw) {
    final text = raw.trim();
    if (text.isEmpty) return false;
    return RegExp(r'\.apk(\?|#|$)', caseSensitive: false).hasMatch(text);
  }

  /// Detects the common `.tx.net` typo for Tailscale MagicDNS `.ts.net` and
  /// returns the corrected string, or null when not applicable.
  static String? suggestTxNetFix(String raw) {
    final parsed = parseHostInput(raw);
    final hostNoDot = parsed.host.endsWith('.')
        ? parsed.host.substring(0, parsed.host.length - 1)
        : parsed.host;
    if (hostNoDot.length <= 7 || !hostNoDot.toLowerCase().endsWith('.tx.net')) {
      return null;
    }
    return raw.replaceFirst(
      RegExp(r'\.tx\.net(?=\.?($|:|/|#|\?))', caseSensitive: false),
      '.ts.net',
    );
  }

  String get _authority {
    final h = cleanHost;
    final hasPort = h.startsWith('[') ? !h.endsWith(']') : h.contains(':');
    return hasPort ? h : '$h:$port';
  }

  String get baseUrl => '$scheme://$_authority';

  String get wsUrl => '$wsScheme://$_authority/ws/v1/events';

  /// The host and port the app really connects to. Throws a [FormatException]
  /// when [host] can't be read as one.
  String get hostAndPort {
    final uri = Uri.parse(baseUrl);
    final h = uri.host.contains(':') ? '[${uri.host}]' : uri.host;
    return '$h:${uri.port}';
  }

  bool get allowsPlainHttp => plainHttpAllowed.contains(hostAndPort);

  String get floorCanvasUrl {
    final t = token.trim();
    if (t.isEmpty) return '$baseUrl/';
    return '$baseUrl/#token=${Uri.encodeComponent(t)}';
  }

  /// Pure interactive Kyoto Village canvas URL for Android WebView embedding
  /// (zero duplicate web chat drawer or bottom composer bar).
  String get embedFloorCanvasUrl {
    final t = token.trim();
    if (t.isEmpty) return '$baseUrl/?embed=1';
    return '$baseUrl/?embed=1#token=${Uri.encodeComponent(t)}';
  }

  /// The connection the desktop launcher hands over, over the saved one. With
  /// no token in the environment the saved connection stays as it is.
  ConnectionConfig withEnvironment(Map<String, String> env) {
    final handed = (env['CANOPY_TOKEN'] ?? '').trim();
    if (handed.isEmpty) return this;
    return copyWith(
      host: env['CANOPY_HOST'],
      port: int.tryParse(env['CANOPY_PORT'] ?? ''),
      useHttps: env['CANOPY_SCHEME'] == null ? null : env['CANOPY_SCHEME'] == 'https',
      token: handed,
    );
  }

  ConnectionConfig copyWith({
    String? host,
    int? port,
    bool? useHttps,
    String? token,
    bool? sandboxDemoMode,
    bool? autoTalkBack,
    String? thinkingLevel,
    String? activeRoom,
    String? activeRepo,
    Set<String>? plainHttpAllowed,
  }) {
    return ConnectionConfig(
      host: host ?? this.host,
      port: port ?? this.port,
      useHttps: useHttps ?? this.useHttps,
      token: token ?? this.token,
      sandboxDemoMode: sandboxDemoMode ?? this.sandboxDemoMode,
      autoTalkBack: autoTalkBack ?? this.autoTalkBack,
      thinkingLevel: thinkingLevel ?? this.thinkingLevel,
      activeRoom: activeRoom ?? this.activeRoom,
      activeRepo: activeRepo ?? this.activeRepo,
      plainHttpAllowed: plainHttpAllowed ?? this.plainHttpAllowed,
    );
  }

  Map<String, dynamic> toMap() => {
        'host': host,
        'port': port,
        'useHttps': useHttps,
        'token': token,
        'sandboxDemoMode': sandboxDemoMode,
        'autoTalkBack': autoTalkBack,
        'thinkingLevel': thinkingLevel,
        'activeRoom': activeRoom,
        'activeRepo': activeRepo,
        // One string, because Android's settings store keeps no lists here.
        'plainHttpAllowed': plainHttpAllowed.join(' '),
      };

  factory ConnectionConfig.fromMap(Map<String, dynamic> map) {
    return ConnectionConfig(
      host: (map['host'] ?? '127.0.0.1').toString(),
      port: (map['port'] is int)
          ? map['port'] as int
          : int.tryParse('${map['port']}') ?? 8096,
      useHttps: map['useHttps'] == true,
      token: (map['token'] ?? '').toString(),
      sandboxDemoMode:
          map.containsKey('sandboxDemoMode') ? map['sandboxDemoMode'] == true : true,
      autoTalkBack: map['autoTalkBack'] == true,
      thinkingLevel: (map['thinkingLevel'] ?? 'high').toString(),
      activeRoom: (map['activeRoom'] ?? '#main').toString(),
      activeRepo: (map['activeRepo'] ?? 'openDaisugi').toString(),
      plainHttpAllowed: (map['plainHttpAllowed'] ?? '')
          .toString()
          .split(' ')
          .where((e) => e.isNotEmpty)
          .toSet(),
    );
  }
}

class VoiceTranscribeResult {
  const VoiceTranscribeResult({
    required this.rawTranscript,
    required this.cleanedTranscript,
    required this.cleaned,
    required this.engine,
    required this.cleanupMode,
  });

  final String rawTranscript;
  final String cleanedTranscript;
  final bool cleaned;
  final String engine;
  final String cleanupMode;

  String get displayTranscript =>
      cleanedTranscript.trim().isNotEmpty ? cleanedTranscript.trim() : rawTranscript.trim();

  factory VoiceTranscribeResult.fromJson(Map<String, dynamic> json) {
    final raw = (json['raw_transcript'] ?? json['text'] ?? '').toString().trim();
    final cleaned = (json['cleaned_transcript'] ?? json['text'] ?? raw).toString().trim();
    return VoiceTranscribeResult(
      rawTranscript: raw,
      cleanedTranscript: cleaned,
      cleaned: json['cleaned'] == true,
      engine: (json['engine'] ?? 'parakeet').toString(),
      cleanupMode: (json['cleanup_mode'] ?? 'deterministic').toString(),
    );
  }
}

class TtsAudioChunk {
  const TtsAudioChunk({
    required this.index,
    required this.total,
    required this.text,
    required this.wavBytes,
    required this.durationSec,
    required this.synthMs,
    required this.engine,
    this.sampleRate = 24000,
  });

  final int index;
  final int total;
  final String text;
  final Uint8List wavBytes;
  final double durationSec;
  final double synthMs;
  final String engine;
  final int sampleRate;
}

class ChatSession {
  const ChatSession({
    required this.harness,
    required this.sessionId,
    required this.title,
    this.preview = '',
    this.repoPath = '',
    this.updatedAt = '',
    this.openInTerminal = false,
  });

  final String harness;
  final String sessionId;
  final String title;
  final String preview;
  final String repoPath;
  final String updatedAt;
  final bool openInTerminal;

  bool get isNew => sessionId.trim().isEmpty;

  String get shortRepoPath {
    final clean = repoPath.trim().replaceFirst(RegExp(r'/+$'), '');
    if (clean.isEmpty) return '';
    final parts = clean.split('/').where((p) => p.isNotEmpty).toList();
    if (parts.length <= 2) return clean;
    return parts.sublist(parts.length - 2).join('/');
  }

  String get subtitle {
    if (isNew) return 'Start a fresh chat';
    if (openInTerminal) {
      final shortPath = shortRepoPath;
      return shortPath.isNotEmpty
          ? 'Open in terminal · $shortPath'
          : 'Open in terminal';
    }
    if (preview.trim().isNotEmpty) return preview.trim();
    return sessionId.length > 8 ? sessionId.substring(0, 8) : sessionId;
  }

  factory ChatSession.newAgy() => const ChatSession(
        harness: 'agy',
        sessionId: '',
        title: 'New agy chat',
        preview: '',
        repoPath: '',
        updatedAt: '',
        openInTerminal: false,
      );

  ChatSession copyWith({
    String? harness,
    String? sessionId,
    String? title,
    String? preview,
    String? repoPath,
    String? updatedAt,
    bool? openInTerminal,
  }) {
    return ChatSession(
      harness: harness ?? this.harness,
      sessionId: sessionId ?? this.sessionId,
      title: title ?? this.title,
      preview: preview ?? this.preview,
      repoPath: repoPath ?? this.repoPath,
      updatedAt: updatedAt ?? this.updatedAt,
      openInTerminal: openInTerminal ?? this.openInTerminal,
    );
  }

  static List<ChatSession> parseAndSortList(List<dynamic> raw) {
    final liveByCid = <String>{};
    final filtered = <Map<String, dynamic>>[];

    for (final entry in raw) {
      if (entry is! Map) continue;
      final map = Map<String, dynamic>.from(entry);
      final harness = (map['harness'] ?? '').toString().trim().toLowerCase();
      final meta = map['meta'] is Map
          ? Map<String, dynamic>.from(map['meta'] as Map)
          : const <String, dynamic>{};

      if (harness == 'agy') {
        final sid = (map['session_id'] ?? '').toString().trim();
        if (map['live_in_tmux'] == true && sid.isNotEmpty) {
          liveByCid.add(sid);
        }
        filtered.add(map);
      } else if (harness == 'tmux' && meta['agy_running'] == true) {
        filtered.add(map);
      }
    }

    final parsed = <ChatSession>[];
    for (final map in filtered) {
      final harness = (map['harness'] ?? 'agy').toString().trim().toLowerCase();
      final meta = map['meta'] is Map
          ? Map<String, dynamic>.from(map['meta'] as Map)
          : const <String, dynamic>{};

      if (harness == 'tmux') {
        final cid = (meta['agy_conversation_id'] ?? '').toString().trim();
        if (cid.isNotEmpty && liveByCid.contains(cid)) {
          continue;
        }
      }

      final liveTmux = meta['live_tmux'] is Map
          ? Map<String, dynamic>.from(meta['live_tmux'] as Map)
          : null;
      final sid = (map['session_id'] ?? '').toString().trim();
      final isOpen = map['live_in_tmux'] == true ||
          (harness == 'tmux' && meta['agy_running'] == true);

      String pickTitle() {
        final candidates = [
          liveTmux?['display_title'],
          meta['display_title'],
          map['title'],
        ];
        for (final c in candidates) {
          final s = (c ?? '').toString().trim();
          if (s.isNotEmpty) return s;
        }
        if (sid.isNotEmpty) {
          return 'agy ${sid.length > 8 ? sid.substring(0, 8) : sid}';
        }
        return 'agy chat';
      }

      final rawRepo = (map['repo_path'] ?? '').toString().trim();
      final liveCwd = (liveTmux?['cwd'] ?? '').toString().trim();

      parsed.add(
        ChatSession(
          harness: harness == 'tmux' ? 'tmux' : 'agy',
          sessionId: sid,
          title: pickTitle(),
          preview: (map['preview'] ?? '').toString().trim(),
          repoPath: rawRepo.isNotEmpty ? rawRepo : liveCwd,
          updatedAt: (map['updated_at'] ?? '').toString().trim(),
          openInTerminal: isOpen,
        ),
      );
    }

    parsed.sort((a, b) {
      if (a.openInTerminal != b.openInTerminal) {
        return a.openInTerminal ? -1 : 1;
      }
      return b.updatedAt.compareTo(a.updatedAt);
    });
    return parsed;
  }
}

class SessionTurn {
  const SessionTurn({
    required this.role,
    required this.text,
    this.timestamp = '',
  });

  final String role; // user | assistant
  final String text;
  final String timestamp;

  factory SessionTurn.fromJson(Map<String, dynamic> json) {
    return SessionTurn(
      role: (json['role'] ?? 'assistant').toString().trim().toLowerCase(),
      text: (json['text'] ?? '').toString(),
      timestamp: (json['timestamp'] ?? '').toString(),
    );
  }
}

class SessionTranscript {
  const SessionTranscript({
    required this.harness,
    required this.sessionId,
    required this.conversationId,
    required this.openInTerminal,
    this.displayTitle,
    this.turns = const [],
  });

  final String harness;
  final String sessionId;
  final String conversationId;
  final bool openInTerminal;
  final String? displayTitle;
  final List<SessionTurn> turns;

  factory SessionTranscript.fromJson(Map<String, dynamic> json) {
    final liveTmux = json['live_tmux'] is Map
        ? Map<String, dynamic>.from(json['live_tmux'] as Map)
        : null;
    final rawTitle = (liveTmux?['display_title'] ?? '').toString().trim();
    final rawTurns = json['turns'];
    final turns = rawTurns is List
        ? rawTurns
            .whereType<Map>()
            .map((e) => SessionTurn.fromJson(Map<String, dynamic>.from(e)))
            .where((t) => t.text.trim().isNotEmpty)
            .toList()
        : const <SessionTurn>[];

    return SessionTranscript(
      harness: (json['harness'] ?? 'agy').toString(),
      sessionId: (json['session_id'] ?? '').toString(),
      conversationId: (json['conversation_id'] ?? '').toString(),
      openInTerminal: liveTmux != null,
      displayTitle: rawTitle.isNotEmpty ? rawTitle : null,
      turns: turns,
    );
  }
}

class SessionChatResponse {
  const SessionChatResponse({
    required this.replyText,
    required this.sessionId,
    required this.harness,
    this.jobId = '',
    this.mode = '',
  });

  final String replyText;
  final String sessionId;
  final String harness;
  final String jobId;
  final String mode;
}
