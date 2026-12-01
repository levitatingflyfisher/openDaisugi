import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';

import '../models/canopy_models.dart';
import 'canopy_api.dart';

/// Tiny valid 1x1 warm-sage PNG (67 bytes) for offline demo clipboard/share testing.
final Uint8List kDemoSamplePngBytes = base64Decode(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=',
);

/// Built-in 100% standalone offline Sandbox Demo backend conforming to the
/// frozen openDaisugi `/api/v1/*` contract so the mobile & desktop app works
/// joyfully with zero daemon, zero network, and zero API cost.
class SandboxCanopyEngine implements CanopyBackend {
  SandboxCanopyEngine() {
    _seedInitialState();
  }

  final StreamController<Map<String, dynamic>> _events =
      StreamController<Map<String, dynamic>>.broadcast();
  final Map<String, MediaAttachment> _attachments = {};
  final List<StreamItem> _items = [];
  final List<SwarmWorker> _workers = [];
  final List<KaggleCandidate> _leaderboard = [];
  final List<ChatSession> _sandboxSessions = [];
  final Map<String, List<SessionTurn>> _sandboxTranscripts = {};
  int _seq = 40;
  bool _dryRun = true;
  int _pandoNodes = 42;
  String _pandoHash = 'pando:7a9f2c1e';

  void _seedInitialState() {
    _items.clear();
    _items.addAll([
      const StreamItem(
        id: 'evt_40',
        seq: 40,
        ts: '2026-12-01T06:40:00Z',
        room: '#main',
        willowPath: '/rooms/main/messages/40-warden',
        repo: 'openDaisugi',
        author: 'warden',
        kind: 'warden_ask',
        priority: 'P0',
        status: 'unread',
        title: 'Approve release tag & APK publish',
        body:
            'sprig requested permission to copy canopy-mobile.apk into the local Tailscale preview directory. Z3 policy check passed read-only checks and asks for operator confirmation.',
        spokenBrief:
            'Priority zero ask from Warden. Sprig wants permission to publish the Canopy mobile APK to your local preview folder.',
        warden: WardenProof(
          mode: 'dryrun',
          verdict: 'ask',
          clause: 'write_preview_artifact',
          latencyMs: 2.8,
          askId: 'ask_40',
        ),
        pandoHash: 'pando:7a9f2c1e',
      ),
      const StreamItem(
        id: 'evt_39',
        seq: 39,
        ts: '2026-12-01T06:34:00Z',
        room: '#main',
        willowPath: '/rooms/main/messages/39-sprig',
        repo: 'sprig',
        author: 'sprig',
        kind: 'agent_result',
        priority: 'P1',
        status: 'unread',
        title: 'Direct Gemini 4 Neon wire passed race tests',
        body:
            'Native --wire gemini backend completed all 28 unit and race tests with prefix-stable caching at 87.55% hit rate and 1M Neon context ceiling active.',
        spokenBrief:
            'Sprig finished the native Gemini 4 Neon backend. All twenty-eight race tests passed with eighty-seven percent cache savings.',
        warden: WardenProof(
          mode: 'enforce',
          verdict: 'allow',
          clause: 'go_test_workspace',
          latencyMs: 1.9,
        ),
        usage: UsageMetrics(
          inputTokens: 14200,
          outputTokens: 640,
          cachedTokens: 12432,
          thoughtTokens: 410,
          contextTokens: 18400,
          contextCeiling: 1000000,
          tier: 'neon',
          estCostUsd: 0.0,
        ),
        pandoHash: 'pando:6b3d910a',
      ),
      const StreamItem(
        id: 'evt_38',
        seq: 38,
        ts: '2026-12-01T06:22:00Z',
        room: '#family',
        willowPath: '/rooms/family/messages/38-peer-tablet',
        repo: 'openDaisugi',
        author: 'peer:tablet',
        kind: 'chat',
        priority: 'P1',
        status: 'unread',
        title: 'Willow sync check from kitchen tablet',
        body:
            'Synced the Kyoto workshop notes over local Willow prefix /rooms/family. Everything converged offline without touching a cloud server.',
        spokenBrief:
            'Message from the kitchen tablet in family room. Workshop notes synced cleanly over Willow.',
        pandoHash: 'pando:5e10a4bc',
      ),
      const StreamItem(
        id: 'evt_37',
        seq: 37,
        ts: '2026-12-01T06:10:00Z',
        room: '#swarm',
        willowPath: '/rooms/swarm/messages/37-swarm-floor',
        repo: 'isometric-canopy',
        author: 'swarm:canopy-stream-aaa-ui',
        kind: 'swarm_post',
        priority: 'P2',
        status: 'read',
        title: 'AAA Kyoto-Workshop canvas hit 60fps',
        body:
            'Golden-hour architectural diorama with reflective pond ripples and pavilion status beacons passed visual inspection at 1440px and 390px.',
        spokenBrief:
            'Swarm update on isometric canopy. The Kyoto workshop canvas passed visual checks at desktop and mobile sizes.',
        pandoHash: 'pando:4c92d8f1',
      ),
    ]);

    _workers.clear();
    _workers.addAll(const [
      SwarmWorker(
        name: 'sprig-native-gemini',
        state: 'done',
        model: 'gemini-4-neon',
        repo: 'sprig',
        pandoHash: 'pando:6b3d910a',
        lastSeq: 39,
      ),
      SwarmWorker(
        name: 'canopy-stream-aaa-ui',
        state: 'working',
        model: 'gemini-4-neon',
        repo: 'isometric-canopy',
        pandoHash: 'pando:4c92d8f1',
        lastSeq: 37,
      ),
      SwarmWorker(
        name: 'pando-willow-bridge',
        state: 'working',
        model: 'gemini-4-neon',
        repo: 'openDaisugi',
        pandoHash: 'pando:7a9f2c1e',
        lastSeq: 40,
      ),
    ]);

    _leaderboard.clear();
    _leaderboard.addAll(const [
      KaggleCandidate(candidate: 'Candidate A', score: 9.3, dq: false, round: 2),
      KaggleCandidate(candidate: 'Candidate B', score: 8.8, dq: false, round: 2),
    ]);
  }

  Map<String, int> _computeTriageCounts() {
    final counts = {'P0': 0, 'P1': 0, 'P2': 0};
    for (final item in _items) {
      if (item.status == 'archived' || item.status == 'snoozed') continue;
      counts[item.priority] = (counts[item.priority] ?? 0) + 1;
    }
    return counts;
  }

  CanopyState _buildState() {
    int unreadFor(String room) => _items
        .where((i) => i.room == room && i.status == 'unread')
        .length;

    return CanopyState(
      version: 'v1',
      dryRun: _dryRun,
      mode: 'dryrun',
      wire: 'gemini',
      defaultModel: 'gemini-4-neon',
      wardenMode: 'dryrun',
      host: 'sandbox://offline',
      rooms: [
        RoomSummary(id: '#main', unread: unreadFor('#main'), peers: 1, kind: 'singleplayer'),
        RoomSummary(id: '#swarm', unread: unreadFor('#swarm'), peers: 3, kind: 'swarm'),
        RoomSummary(id: '#family', unread: unreadFor('#family'), peers: 2, kind: 'multiplayer'),
      ],
      repos: const [
        RepoStatus(
          id: 'openDaisugi',
          path: '~/workspace/openDaisugi',
          branch: 'master',
          dirty: false,
          activeAgents: 2,
          status: 'working',
          x: 0,
          y: 0,
        ),
        RepoStatus(
          id: 'isometric-canopy',
          path: '~/workspace/openDaisugi/isometric-canopy',
          branch: 'master',
          dirty: true,
          activeAgents: 1,
          status: 'working',
          x: 2,
          y: 1,
        ),
        RepoStatus(
          id: 'sprig',
          path: '~/workspace/openDaisugi/harness/sprig',
          branch: 'master',
          dirty: false,
          activeAgents: 0,
          status: 'done',
          x: -1,
          y: 2,
        ),
        RepoStatus(
          id: 'canopy-app',
          path: '~/workspace/openDaisugi/apps/canopy-app',
          branch: 'master',
          dirty: false,
          activeAgents: 1,
          status: 'working',
          x: 1,
          y: -1,
        ),
      ],
      pando: PandoSummary(
        store: 'work',
        rootHash: _pandoHash,
        nodes: _pandoNodes,
        branches: const ['root', 'feat/wire-gemini', 'exp/canopy-v1'],
      ),
      router: const RouterSummary(
        activeTier: 'neon',
        compiledPathways: 14,
        cacheHitPct: 87.55,
        contextCeiling: 1000000,
      ),
      triageCounts: _computeTriageCounts(),
    );
  }

  @override
  Future<CanopyState> fetchState() async => _buildState();

  @override
  Future<List<StreamItem>> fetchStream({
    String? room,
    String? repo,
    String? priority,
    String? status,
    int since = 0,
    int limit = 50,
  }) async {
    return _items.where((item) {
      if (item.seq <= since) return false;
      if (room != null && room.isNotEmpty && item.room != room) return false;
      if (repo != null && repo.isNotEmpty && item.repo != repo) return false;
      if (priority != null && priority.isNotEmpty && item.priority != priority) {
        return false;
      }
      if (status != null && status.isNotEmpty && item.status != status) {
        return false;
      }
      return true;
    }).take(limit).toList();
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
    final id = 'att_${++_seq}';
    final approxBytes = (dataB64.length * 3) ~/ 4;
    final att = MediaAttachment(
      id: id,
      mimeType: mimeType,
      filename: filename,
      sizeBytes: approxBytes,
      dataB64: dataB64,
      previewUrl: '/api/v1/multimodal/$id',
    );
    _attachments[id] = att;

    ChatResponse? chat;
    if (dispatch) {
      chat = await sendChat(
        prompt: prompt.isNotEmpty ? prompt : 'Inspect attached $filename',
        room: room,
        repo: repo,
        thinkingLevel: thinkingLevel,
        attachments: [att],
        attachmentIds: [id],
        talkBack: talkBack,
        dryRun: true,
      );
    }

    return MultimodalUploadResult(
      attachment: att,
      previewUrl: '/api/v1/multimodal/$id',
      chatResult: chat,
    );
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
    final resolvedAttachments = <MediaAttachment>[...attachments];
    for (final id in attachmentIds) {
      final found = _attachments[id];
      if (found != null && !resolvedAttachments.any((a) => a.id == found.id)) {
        resolvedAttachments.add(found);
      }
    }

    final userSeq = ++_seq;
    final now = DateTime.now().toUtc().toIso8601String();
    _items.insert(
      0,
      StreamItem(
        id: 'evt_$userSeq',
        seq: userSeq,
        ts: now,
        room: room,
        willowPath: '/rooms/${room.replaceFirst('#', '')}/messages/$userSeq-operator',
        repo: repo,
        author: 'operator',
        kind: 'chat',
        priority: 'P2',
        status: 'read',
        title: resolvedAttachments.isNotEmpty
            ? 'You shared ${resolvedAttachments.first.filename}'
            : 'You asked Sprig',
        body: prompt.trim().isNotEmpty
            ? prompt.trim()
            : 'Inspect attached image (${resolvedAttachments.first.filename}).',
        spokenBrief: prompt.trim(),
        attachments: resolvedAttachments,
        pandoHash: _pandoHash,
      ),
    );

    final replySeq = ++_seq;
    _pandoNodes += 1;
    _pandoHash = 'pando:${(0x7a9f2c1e + replySeq * 131).toRadixString(16)}';

    final hasMedia = resolvedAttachments.isNotEmpty;
    final mediaNote = hasMedia
        ? 'Received ${resolvedAttachments.first.filename} (${resolvedAttachments.first.mimeType}, ${resolvedAttachments.first.sizeBytes} B) via /api/v1/multimodal. '
        : '';
    final answer =
        '$mediaNote[Sandbox · $model · thinking=$thinkingLevel] Logged in $room ($repo, branch $pandoBranch). '
        'Warden verified the turn with zero side effects and cached 87.55% of prefix context.';
    final spoken = hasMedia
        ? 'I received ${resolvedAttachments.first.filename} in sandbox mode. Ready for your next instruction.'
        : 'Sandbox reply from Gemini 4 Neon on $repo. Your note is saved on branch $pandoBranch.';

    const proof = WardenProof(
      mode: 'dryrun',
      verdict: 'allow',
      clause: 'sandbox_chat_turn',
      latencyMs: 1.4,
    );
    const usage = UsageMetrics(
      inputTokens: 2140,
      outputTokens: 96,
      cachedTokens: 1874,
      thoughtTokens: 180,
      contextTokens: 19200,
      contextCeiling: 1000000,
      tier: 'neon',
      estCostUsd: 0.0,
    );

    final replyItem = StreamItem(
      id: 'evt_$replySeq',
      seq: replySeq,
      ts: DateTime.now().toUtc().toIso8601String(),
      room: room,
      willowPath: '/rooms/${room.replaceFirst('#', '')}/messages/$replySeq-sprig',
      repo: repo,
      author: 'sprig',
      kind: 'chat',
      priority: 'P1',
      status: 'unread',
      title: hasMedia ? 'Multimodal analysis ready' : 'Sprig ($model)',
      body: answer,
      spokenBrief: spoken,
      warden: proof,
      usage: usage,
      pandoHash: _pandoHash,
      replyTo: 'evt_$userSeq',
    );
    _items.insert(0, replyItem);

    _events.add({
      'v': 1,
      'type': 'stream_item',
      'seq': replySeq,
      'ts': replyItem.ts,
      'payload': {'id': replyItem.id},
    });

    return ChatResponse(
      jobId: 'job_$replySeq',
      status: 'done',
      item: replyItem,
      answer: answer,
      spokenBrief: spoken,
      warden: proof,
      usage: usage,
      pandoHash: _pandoHash,
    );
  }

  @override
  Future<List<ChatSession>> fetchSessions({bool refresh = false}) async {
    return List.unmodifiable(_sandboxSessions);
  }

  @override
  Future<SessionTranscript> fetchSessionTranscript({
    required String sessionId,
    String harness = 'agy',
    int limit = 40,
  }) async {
    final turns = _sandboxTranscripts[sessionId] ?? const <SessionTurn>[];
    final match = _sandboxSessions.where((s) => s.sessionId == sessionId).toList();
    return SessionTranscript(
      harness: harness,
      sessionId: sessionId,
      conversationId: sessionId,
      openInTerminal: match.isNotEmpty && match.first.openInTerminal,
      displayTitle: match.isNotEmpty ? match.first.title : null,
      turns: turns.length > limit ? turns.sublist(turns.length - limit) : List.unmodifiable(turns),
    );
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
    final now = DateTime.now().toUtc().toIso8601String();
    final sid = sessionId.trim().isNotEmpty
        ? sessionId.trim()
        : 'sandbox-chat-${++_seq}';
    final cleanMsg = message.trim();
    final reply = '[Sandbox · agy] Received: $cleanMsg';
    onStatus?.call('Sandbox agy reply…');
    onDelta?.call(reply);

    final turns = _sandboxTranscripts.putIfAbsent(sid, () => []);
    turns.add(SessionTurn(role: 'user', text: cleanMsg, timestamp: now));
    turns.add(SessionTurn(role: 'assistant', text: reply, timestamp: now));

    if (!_sandboxSessions.any((s) => s.sessionId == sid)) {
      final title = cleanMsg.length > 40 ? '${cleanMsg.substring(0, 40)}…' : cleanMsg;
      _sandboxSessions.insert(
        0,
        ChatSession(
          harness: 'agy',
          sessionId: sid,
          title: title.isNotEmpty ? title : 'Sandbox chat',
          preview: cleanMsg,
          updatedAt: now,
          openInTerminal: false,
        ),
      );
    }

    return SessionChatResponse(
      replyText: reply,
      sessionId: sid,
      harness: harness,
      jobId: 'job_sandbox_$_seq',
      mode: 'sandbox-agy',
    );
  }

  @override
  Future<TriageResult> triage({
    required String itemId,
    required String action,
    String? priority,
    int snoozeMinutes = 30,
    String note = '',
  }) async {
    final idx = _items.indexWhere((e) => e.id == itemId);
    if (idx < 0) {
      throw CanopyApiException('Item $itemId not found.');
    }
    final current = _items[idx];
    String nextStatus = current.status;
    String nextPriority = current.priority;
    WardenProof? nextWarden = current.warden;

    switch (action) {
      case 'approve':
        nextStatus = 'approved';
        if (nextWarden != null) {
          nextWarden = WardenProof(
            mode: nextWarden.mode,
            verdict: 'allow',
            clause: nextWarden.clause,
            latencyMs: nextWarden.latencyMs,
            askId: nextWarden.askId,
          );
        }
        break;
      case 'deny':
        nextStatus = 'denied';
        break;
      case 'snooze':
        nextStatus = 'snoozed';
        break;
      case 'archive':
        nextStatus = 'archived';
        break;
      case 'read':
        nextStatus = 'read';
        break;
      case 'unread':
        nextStatus = 'unread';
        break;
      case 'reprioritize':
        if (priority != null && priority.isNotEmpty) {
          nextPriority = priority;
        }
        break;
    }

    final updated = current.copyWith(
      status: nextStatus,
      priority: nextPriority,
      warden: nextWarden,
    );
    _items[idx] = updated;
    return TriageResult(item: updated, triageCounts: _computeTriageCounts());
  }

  @override
  Future<SwarmSnapshot> fetchSwarm({String room = '#swarm', int since = 0}) async {
    final msgs = _items
        .where((e) => e.room == room && e.seq > since)
        .toList();
    return SwarmSnapshot(
      room: room,
      workers: List.unmodifiable(_workers),
      messages: msgs,
      kaggle: KaggleState(
        runId: 'kaggle_demo_01',
        round: 2,
        maxRounds: 4,
        winThreshold: 9.0,
        status: 'winner_found',
        leaderboard: List.unmodifiable(_leaderboard),
      ),
    );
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
    final seq = ++_seq;
    final now = DateTime.now().toUtc().toIso8601String();
    if (action == 'start_dryrun_swarm') {
      _workers.add(
        SwarmWorker(
          name: name.isNotEmpty ? name : 'dryrun-scout-$seq',
          state: 'working',
          model: 'gemini-4-neon',
          repo: 'openDaisugi',
          pandoHash: _pandoHash,
          lastSeq: seq,
        ),
      );
      _items.insert(
        0,
        StreamItem(
          id: 'evt_$seq',
          seq: seq,
          ts: now,
          room: room,
          willowPath: '/rooms/swarm/messages/$seq-swarm',
          repo: 'openDaisugi',
          author: 'swarm:dryrun',
          kind: 'swarm_post',
          priority: 'P1',
          status: 'unread',
          title: 'Dry-run swarm wave launched',
          body: 'Spawned offline verification scout on branch root with zero API cost.',
          spokenBrief: 'Launched a dry-run swarm wave with zero API cost.',
          pandoHash: _pandoHash,
        ),
      );
    } else if (text.trim().isNotEmpty) {
      _items.insert(
        0,
        StreamItem(
          id: 'evt_$seq',
          seq: seq,
          ts: now,
          room: room,
          willowPath: '/rooms/swarm/messages/$seq-operator',
          repo: 'openDaisugi',
          author: 'operator',
          kind: 'swarm_post',
          priority: 'P2',
          status: 'read',
          title: 'Swarm note posted',
          body: text.trim(),
          spokenBrief: text.trim(),
          pandoHash: _pandoHash,
        ),
      );
    }
    return fetchSwarm(room: room);
  }

  @override
  Future<CanopyState> toggleDryRun({
    required bool enabled,
    String action = 'toggle',
  }) async {
    _dryRun = enabled;
    if (action == 'reset') {
      _seedInitialState();
    }
    return _buildState();
  }

  @override
  Future<VoiceTranscribeResult> transcribeAudio(
    Uint8List audioBytes, {
    String contentType = 'audio/wav',
    List<String> priorTurns = const [],
  }) async {
    return const VoiceTranscribeResult(
      rawTranscript: 'um summarize priority zero tasks across the workshop',
      cleanedTranscript: 'Summarize priority zero tasks across the workshop.',
      cleaned: true,
      engine: 'sandbox-voice',
      cleanupMode: 'deterministic',
    );
  }

  @override
  Future<VoiceTranscribeResult> transcribePartialAudio(
    Uint8List audioBytes, {
    String contentType = 'audio/wav',
  }) async {
    return const VoiceTranscribeResult(
      rawTranscript: 'Summarize priority zero tasks…',
      cleanedTranscript: 'Summarize priority zero tasks…',
      cleaned: false,
      engine: 'sandbox-voice',
      cleanupMode: 'none',
    );
  }

  @override
  Stream<TtsAudioChunk> streamTts(
    String text, {
    String? voice,
    String? engine,
  }) async* {
    // Sandbox mode falls back cleanly to device TTS without dummy audio buffers.
    return;
  }

  @override
  Stream<Map<String, dynamic>> connectEvents({
    List<String> rooms = const ['#main', '#swarm', '#family'],
    int since = 0,
  }) =>
      _events.stream;

  @override
  void close() {
    _events.close();
  }
}
