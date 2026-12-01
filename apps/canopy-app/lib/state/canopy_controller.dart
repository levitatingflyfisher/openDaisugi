import 'dart:async';
import 'dart:convert';
import 'dart:math' as math;

import 'package:flutter/foundation.dart';

import '../models/canopy_models.dart';
import '../services/canopy_api.dart';
import '../services/platform_bridge.dart';
import '../services/sandbox_engine.dart';

enum ConnectionHealth { sandbox, connecting, connected, error }

enum DrivePhase { idle, listening, transcribing, thinking, speaking, error }

class CanopyController extends ChangeNotifier {
  CanopyController({
    required this.platform,
    CanopyBackend? backendOverride,
    ConnectionConfig? initialConfig,
    this.daemonClient = HttpCanopyClient.new,
  })  : _backendOverride = backendOverride,
        _config = initialConfig ?? const ConnectionConfig();

  final CanopyPlatformBridge platform;
  final CanopyBackend? _backendOverride;
  final CanopyBackend Function(ConnectionConfig config) daemonClient;

  late CanopyBackend _backend =
      _backendOverride ?? SandboxCanopyEngine();

  ConnectionConfig _config;
  ConnectionHealth _health = ConnectionHealth.sandbox;
  String? _errorMessage;
  String? _statusNotice;
  PlainHttpNeedsConsent? _plainHttpQuestion;
  bool _loading = false;
  bool _disposed = false;
  bool _sendingChat = false;
  String _sendingPrompt = '';
  bool _listeningVoice = false;
  bool _polishingVoice = false;
  String _liveVoiceCaption = '';
  bool _partialInFlight = false;

  int _selectedTab = 0; // Kept for legacy API compatibility
  String _focusedRepo = ''; // '' = Workshop (All)
  String _searchQuery = '';
  String _priorityFilter = 'ALL'; // ALL | P0 | P1 | P2
  String? _speakingItemId;
  StreamItem? _lastUndoItem;
  String? _lastUndoMessage;
  Timer? _undoTimer;

  // Road-Trip Drive Mode state
  bool _driveActive = false;
  bool _driveAutoListen = true;
  DrivePhase _drivePhase = DrivePhase.idle;
  double _driveVoiceLevel = 0.0;
  String _drivePrompt = '';
  String _driveReply = '';
  String? _driveError;
  String? _driveNotice;
  int _ttsEpoch = 0;
  int _driveTurnEpoch = 0;
  bool _usingNativeAudioTrack = false;
  StreamSubscription<TtsAudioChunk>? _ttsSub;
  Completer<Uint8List?>? _chatRecordCompleter;

  CanopyState? _state;
  List<StreamItem> _items = const [];
  SwarmSnapshot? _swarm;
  List<ChatSession> _sessions = const [];
  bool _sessionsLoading = false;
  ChatSession? _activeSession;
  List<SessionTurn> _activeSessionTurns = const [];
  bool _loadingTranscript = false;
  String _streamingText = '';
  String _streamingStatus = '';
  final List<MediaAttachment> _pendingAttachments = [];
  String _draftChatText = '';

  StreamSubscription<SharePayload>? _shareSub;
  StreamSubscription<Map<String, dynamic>>? _eventSub;
  StreamSubscription<double>? _voiceLevelSub;
  StreamSubscription<Uint8List>? _partialAudioSub;
  StreamSubscription<Uint8List?>? _recordDoneSub;
  StreamSubscription<String>? _buildingSelectedSub;
  StreamSubscription<int>? _playbackDoneSub;
  Timer? _autoRelistenTimer;

  ConnectionConfig get config => _config;
  ConnectionHealth get health => _health;
  String? get errorMessage => _errorMessage;
  String? get statusNotice => _statusNotice;

  /// Set while the app waits for an answer about plain http to a public host.
  PlainHttpNeedsConsent? get plainHttpQuestion => _plainHttpQuestion;
  bool get loading => _loading;
  bool get sendingChat => _sendingChat;
  String get sendingPrompt => _sendingPrompt;
  bool get listeningVoice => _listeningVoice;
  bool get polishingVoice => _polishingVoice;
  String get liveVoiceCaption => _liveVoiceCaption;
  int get selectedTab => _selectedTab;
  String get focusedRepo => _focusedRepo;
  String get searchQuery => _searchQuery;
  String get priorityFilter => _priorityFilter;
  String? get speakingItemId => _speakingItemId;
  String? get lastUndoMessage => _lastUndoMessage;
  CanopyState? get state => _state;
  List<StreamItem> get items => _items;
  SwarmSnapshot? get swarm => _swarm;
  List<ChatSession> get sessions => _sessions;
  List<ChatSession> get openTerminalSessions =>
      _sessions.where((s) => s.openInTerminal).toList();
  List<ChatSession> get olderSessions =>
      _sessions.where((s) => !s.openInTerminal).toList();
  bool get sessionsLoading => _sessionsLoading;
  ChatSession? get activeSession => _activeSession;
  List<SessionTurn> get activeSessionTurns => _activeSessionTurns;
  bool get loadingTranscript => _loadingTranscript;
  String get streamingText => _streamingText;
  String get streamingStatus => _streamingStatus;
  List<MediaAttachment> get pendingAttachments =>
      List.unmodifiable(_pendingAttachments);
  String get draftChatText => _draftChatText;

  String get driveSubtitle {
    final sess = _activeSession;
    if (sess != null) {
      if (sess.isNew) return 'New agy chat';
      if (sess.openInTerminal) return '${sess.title} · Open in terminal';
      return '${sess.title} · agy';
    }
    return _config.sandboxDemoMode
        ? 'Sandbox Voice'
        : '${_config.activeRepo} · ${_config.activeRoom}';
  }

  // Drive Mode getters
  bool get driveActive => _driveActive;
  bool get driveAutoListen => _driveAutoListen;
  DrivePhase get drivePhase => _drivePhase;
  double get driveVoiceLevel => _driveVoiceLevel;
  String get drivePrompt => _drivePrompt;
  String get driveReply => _driveReply;
  String? get driveError => _driveError;
  String? get driveNotice => _driveNotice;

  /// Guard against empty, too-short (< 0.25s), or silence-only WAV recordings
  /// so neither Drive Mode nor Chat hammers `/api/voice/transcribe` with noise.
  static bool isAudioUsable(Uint8List? wavBytes) {
    if (wavBytes == null || wavBytes.length <= 44) return false;
    final bd = ByteData.sublistView(wavBytes);
    final isRiff = wavBytes[0] == 0x52 &&
        wavBytes[1] == 0x49 &&
        wavBytes[2] == 0x46 &&
        wavBytes[3] == 0x46;
    if (!isRiff) {
      // Non-WAV container: require at least 1 KB of payload.
      return wavBytes.length >= 1024;
    }

    var sampleRate = 16000;
    var channels = 1;
    var bitsPerSample = 16;
    var dataOffset = 44;
    var dataLength = wavBytes.length - 44;

    var pos = 12;
    while (pos + 8 <= wavBytes.length) {
      final c0 = wavBytes[pos];
      final c1 = wavBytes[pos + 1];
      final c2 = wavBytes[pos + 2];
      final c3 = wavBytes[pos + 3];
      final chunkSize = bd.getUint32(pos + 4, Endian.little);
      final chunkStart = pos + 8;
      if (chunkStart > wavBytes.length) break;
      final safeEnd = math.min(wavBytes.length, chunkStart + chunkSize);

      // 'fmt '
      if (c0 == 0x66 && c1 == 0x6d && c2 == 0x74 && c3 == 0x20) {
        if (safeEnd - chunkStart >= 16) {
          channels = bd.getUint16(chunkStart + 2, Endian.little);
          sampleRate = bd.getUint32(chunkStart + 4, Endian.little);
          bitsPerSample = bd.getUint16(chunkStart + 14, Endian.little);
        }
      } else if (c0 == 0x64 && c1 == 0x61 && c2 == 0x74 && c3 == 0x61) {
        // 'data'
        dataOffset = chunkStart;
        dataLength = safeEnd - chunkStart;
        break;
      }
      pos = chunkStart + chunkSize + (chunkSize & 1);
    }

    if (sampleRate < 4000 || sampleRate > 96000) sampleRate = 16000;
    if (channels < 1 || channels > 8) channels = 1;
    if (bitsPerSample != 8 && bitsPerSample != 16 && bitsPerSample != 24 && bitsPerSample != 32) {
      bitsPerSample = 16;
    }
    final bytesPerSecond = sampleRate * channels * (bitsPerSample ~/ 8);
    if (bytesPerSecond <= 0) return false;
    final durationSec = dataLength / bytesPerSecond;
    if (durationSec < 0.25) return false;

    if (bitsPerSample == 16) {
      final sampleCount = dataLength ~/ 2;
      if (sampleCount <= 0) return false;
      var sumSq = 0.0;
      var peak = 0;
      for (var i = 0; i < sampleCount; i++) {
        final s = bd.getInt16(dataOffset + (i * 2), Endian.little);
        final absS = s < 0 ? -s : s;
        if (absS > peak) peak = absS;
        final norm = s / 32768.0;
        sumSq += norm * norm;
      }
      final rms = math.sqrt(sumSq / sampleCount);
      if (peak < 120 || rms < 0.003) {
        return false;
      }
    }
    return true;
  }

  List<StreamItem> get filteredInboxItems {
    final q = _searchQuery.trim().toLowerCase();
    return _items.where((item) {
      if (item.status == 'archived') return false;
      if (_priorityFilter != 'ALL' && item.priority != _priorityFilter) {
        return false;
      }
      if (q.isNotEmpty) {
        final hay =
            '${item.title} ${item.body} ${item.author} ${item.room} ${item.repo}'
                .toLowerCase();
        if (!hay.contains(q)) return false;
      }
      return true;
    }).toList();
  }

  List<StreamItem> get chatItems => _items
      .where((i) => i.room == _config.activeRoom || i.kind == 'chat')
      .toList()
      .reversed
      .toList();

  /// Unified conversation stream filtered by focused Kyoto pavilion when set.
  List<StreamItem> get unifiedStreamItems => _items
      .where((i) {
        if (i.status == 'archived') return false;
        if (_focusedRepo.isNotEmpty &&
            i.repo.toLowerCase() != _focusedRepo.toLowerCase()) {
          return false;
        }
        return true;
      })
      .toList()
      .reversed
      .toList();

  /// Waiting approvals/triage items (filtered by focused repo when set).
  List<StreamItem> get waitingTriageItems => _items.where((i) {
        if (i.status == 'approved' ||
            i.status == 'denied' ||
            i.status == 'snoozed' ||
            i.status == 'archived') {
          return false;
        }
        if (_focusedRepo.isNotEmpty &&
            i.repo.toLowerCase() != _focusedRepo.toLowerCase()) {
          return false;
        }
        return i.isWardenAsk || (i.priority == 'P0' && i.status == 'unread');
      }).toList();

  /// Waiting triage count for a specific repo (powers amber lanterns on the Kyoto map).
  int waitingCountForRepo(String repoId) {
    final target = repoId.toLowerCase();
    return _items.where((i) {
      if (i.status == 'approved' ||
          i.status == 'denied' ||
          i.status == 'snoozed' ||
          i.status == 'archived') {
        return false;
      }
      if (i.repo.toLowerCase() != target) return false;
      return i.isWardenAsk || (i.priority == 'P0' && i.status == 'unread');
    }).length;
  }

  List<String> _recentPriorTurns() {
    if (_activeSession != null && _activeSessionTurns.isNotEmpty) {
      final start = _activeSessionTurns.length > 6
          ? _activeSessionTurns.length - 6
          : 0;
      return _activeSessionTurns
          .sublist(start)
          .map((t) => t.text.trim())
          .where((s) => s.isNotEmpty)
          .toList();
    }
    final recent = chatItems;
    final start = recent.length > 6 ? recent.length - 6 : 0;
    return recent
        .sublist(start)
        .map((it) => it.body.trim())
        .where((s) => s.isNotEmpty)
        .toList();
  }

  Future<void> init() async {
    if (_backendOverride == null) {
      _config = await platform.loadConfig();
      _rebuildBackend();
    }
    _shareSub = platform.shareStream.listen(_handleIncomingShare);
    _voiceLevelSub = platform.voiceLevelStream.listen((lvl) {
      if (_driveActive || _listeningVoice) {
        _driveVoiceLevel = lvl.clamp(0.0, 1.0);
        notifyListeners();
      }
    });
    _partialAudioSub = platform.partialAudioStream.listen(_onNativePartialAudio);
    _recordDoneSub = platform.recordingCompleteStream.listen(_onNativeRecordingComplete);
    _buildingSelectedSub = platform.buildingSelectedStream.listen((repoId) {
      focusRepo(repoId, syncWebView: false);
    });
    _playbackDoneSub = platform.audioPlaybackDoneStream.listen(_onNativeAudioPlaybackDone);

    final initialShare = await platform.getInitialShare();
    if (initialShare != null && !initialShare.isEmpty) {
      _handleIncomingShare(initialShare);
    }
    await refreshAll();
  }

  void _rebuildBackend() {
    if (_backendOverride != null) {
      _backend = _backendOverride;
      return;
    }
    _eventSub?.cancel();
    _backend.close();
    if (_config.sandboxDemoMode) {
      _backend = SandboxCanopyEngine();
      _health = ConnectionHealth.sandbox;
    } else {
      _backend = daemonClient(_config);
      _health = ConnectionHealth.connecting;
    }
  }

  void selectTab(int index) {
    if (index < 0 || index > 3) return;
    _selectedTab = index;
    notifyListeners();
  }

  /// Focus the unified Steward desk on a single Kyoto pavilion ('' returns to Workshop All).
  void focusRepo(String repoId, {bool syncWebView = true}) {
    final next = repoId.trim();
    if (_focusedRepo == next) return;
    _focusedRepo = next;
    if (next.isNotEmpty) {
      _config = _config.copyWith(activeRepo: next);
    }
    if (syncWebView) {
      unawaited(platform.focusFloorWebViewRepo(next));
    }
    notifyListeners();
  }

  void clearFocusedRepo() => focusRepo('');

  Future<void> resolveTriageWithUndo(StreamItem item, String action) async {
    await triageItem(item, action);
    _lastUndoItem = item;
    _lastUndoMessage = action == 'approve'
        ? 'Approved: ${item.title}'
        : 'Saved for later: ${item.title}';
    _undoTimer?.cancel();
    _undoTimer = Timer(const Duration(seconds: 6), () {
      _lastUndoItem = null;
      _lastUndoMessage = null;
      notifyListeners();
    });
    notifyListeners();
  }

  Future<void> undoLastTriage() async {
    final item = _lastUndoItem;
    if (item == null) return;
    _undoTimer?.cancel();
    _lastUndoItem = null;
    _lastUndoMessage = null;
    notifyListeners();
    await triageItem(item, 'unread');
  }

  void setSearchQuery(String query) {
    _searchQuery = query;
    notifyListeners();
  }

  void setPriorityFilter(String filter) {
    _priorityFilter = filter;
    notifyListeners();
  }

  void setDraftChatText(String text) {
    _draftChatText = text;
  }

  void clearNotice() {
    _statusNotice = null;
    notifyListeners();
  }

  void clearError() {
    _errorMessage = null;
    notifyListeners();
  }

  Future<void> refreshAll() async {
    _loading = true;
    _errorMessage = null;
    _plainHttpQuestion = null;
    final backend = _backend;
    if (!_config.sandboxDemoMode) {
      _health = ConnectionHealth.connecting;
    }
    notifyListeners();

    try {
      final results = await Future.wait<dynamic>([
        _backend.fetchState(),
        _backend.fetchStream(limit: 80),
        _backend.fetchSwarm(room: '#swarm'),
      ]);
      if (!identical(backend, _backend)) return;
      _state = results[0] as CanopyState;
      _items = results[1] as List<StreamItem>;
      _swarm = results[2] as SwarmSnapshot;
      _health = _config.sandboxDemoMode
          ? ConnectionHealth.sandbox
          : ConnectionHealth.connected;
      _subscribeEvents();
      unawaited(refreshSessions());
    } catch (e) {
      if (!identical(backend, _backend)) return;
      if (e is PlainHttpNeedsConsent) {
        _plainHttpQuestion = e;
      } else {
        _errorMessage = e.toString();
      }
      _health = ConnectionHealth.error;
    } finally {
      _loading = false;
      notifyListeners();
    }
  }

  void _subscribeEvents() {
    _eventSub?.cancel();
    _eventSub = _backend.connectEvents().listen((frame) {
      final type = frame['type']?.toString() ?? '';
      if (type == 'stream_item' ||
          type == 'triage_update' ||
          type == 'swarm_update' ||
          type == 'state_delta') {
        unawaited(_silentRefresh());
      }
    });
  }

  Future<void> _silentRefresh() async {
    try {
      final st = await _backend.fetchState();
      final list = await _backend.fetchStream(limit: 80);
      final sw = await _backend.fetchSwarm(room: '#swarm');
      _state = st;
      _items = list;
      _swarm = sw;
      notifyListeners();
    } catch (_) {}
  }

  Future<void> triageItem(
    StreamItem item,
    String action, {
    String? priority,
  }) async {
    try {
      final result = await _backend.triage(
        itemId: item.id,
        action: action,
        priority: priority,
      );
      _items = _items
          .map((e) => e.id == result.item.id ? result.item : e)
          .toList();
      if (_state != null) {
        _state = CanopyState(
          version: _state!.version,
          dryRun: _state!.dryRun,
          mode: _state!.mode,
          wire: _state!.wire,
          defaultModel: _state!.defaultModel,
          wardenMode: _state!.wardenMode,
          host: _state!.host,
          rooms: _state!.rooms,
          repos: _state!.repos,
          pando: _state!.pando,
          router: _state!.router,
          triageCounts: result.triageCounts,
        );
      }
      _statusNotice = switch (action) {
        'approve' => 'Approved "${item.title}".',
        'deny' => 'Denied "${item.title}".',
        'snooze' => 'Snoozed "${item.title}" for 30 min.',
        'archive' => 'Archived "${item.title}".',
        _ => 'Updated "${item.title}".',
      };
      notifyListeners();
    } catch (e) {
      _errorMessage = e.toString();
      notifyListeners();
    }
  }

  void startReplyTo(StreamItem item) {
    _config = _config.copyWith(activeRoom: item.room, activeRepo: item.repo);
    _draftChatText = 'Re: ${item.title}: ';
    _selectedTab = 1;
    notifyListeners();
  }

  Future<void> _cancelTtsStreamOnly() async {
    _ttsEpoch++;
    final sub = _ttsSub;
    _ttsSub = null;
    if (sub != null) {
      try {
        await sub.cancel();
      } catch (_) {}
    }
  }

  /// Stream sentence-by-sentence Chatterbox 500M audio into native AudioTrack,
  /// falling back cleanly to device TTS when in Sandbox/offline/test mode.
  Future<void> _speakTextStreaming(
    String text, {
    String? itemId,
    bool forDrive = false,
  }) async {
    final clean = text.trim();
    if (clean.isEmpty) {
      if (forDrive && _driveActive) {
        _drivePhase = DrivePhase.idle;
        notifyListeners();
      }
      return;
    }

    await _cancelTtsStreamOnly();
    await platform.stopSpeaking();
    final epoch = _ttsEpoch;
    _speakingItemId = itemId;
    _usingNativeAudioTrack = false;
    if (forDrive) {
      _drivePhase = DrivePhase.speaking;
    }
    notifyListeners();

    if (_config.sandboxDemoMode) {
      await platform.speak(clean);
      if (epoch == _ttsEpoch && forDrive && _driveActive) {
        _scheduleDriveRelisten();
      }
      return;
    }

    var chunkCount = 0;
    final doneCompleter = Completer<void>();
    _ttsSub = _backend.streamTts(clean).listen(
      (chunk) async {
        if (epoch != _ttsEpoch) return;
        final played = await platform.playWavChunk(
          chunk.wavBytes,
          reset: chunkCount == 0,
        );
        if (played) {
          _usingNativeAudioTrack = true;
        }
        chunkCount++;
      },
      onError: (_) async {
        if (!doneCompleter.isCompleted) doneCompleter.complete();
      },
      onDone: () async {
        if (!doneCompleter.isCompleted) doneCompleter.complete();
      },
      cancelOnError: true,
    );

    await doneCompleter.future;
    if (epoch != _ttsEpoch) return;

    if (_usingNativeAudioTrack && chunkCount > 0) {
      await platform.finishAudioStream();
    } else {
      // Offline / desktop / fallback when native AudioTrack or daemon TTS unavailable.
      await platform.speak(clean);
      if (epoch == _ttsEpoch) {
        _speakingItemId = null;
        if (forDrive && _driveActive) {
          _scheduleDriveRelisten();
        } else {
          notifyListeners();
        }
      }
    }
  }

  void _onNativeAudioPlaybackDone(int gen) {
    if (gen < 0) return;
    if (_usingNativeAudioTrack) {
      _usingNativeAudioTrack = false;
      _speakingItemId = null;
      if (_driveActive && _drivePhase == DrivePhase.speaking) {
        _scheduleDriveRelisten();
      } else {
        notifyListeners();
      }
    }
  }

  void _scheduleDriveRelisten() {
    _autoRelistenTimer?.cancel();
    if (!_driveActive || _drivePhase == DrivePhase.error || _driveError != null) {
      return;
    }
    if (_driveAutoListen) {
      _drivePhase = DrivePhase.idle;
      notifyListeners();
      _autoRelistenTimer = Timer(const Duration(milliseconds: 450), () {
        if (_driveActive &&
            _drivePhase == DrivePhase.idle &&
            _driveError == null) {
          unawaited(startDriveListening());
        }
      });
    } else {
      _drivePhase = DrivePhase.idle;
      notifyListeners();
    }
  }

  Future<void> refreshSessions({bool forceRefresh = false}) async {
    final backend = _backend;
    _sessionsLoading = true;
    notifyListeners();
    try {
      final list = await backend.fetchSessions(refresh: forceRefresh);
      if (!identical(backend, _backend)) return;
      _sessions = list;
      final active = _activeSession;
      if (active != null && !active.isNew) {
        final matched = list
            .where((s) => s.sessionId == active.sessionId)
            .toList();
        if (matched.isNotEmpty) {
          _activeSession = matched.first;
        }
      }
    } catch (_) {
      // Keep previous list if daemon doesn't expose /api/sessions or is briefly offline.
    } finally {
      if (identical(backend, _backend)) {
        _sessionsLoading = false;
        notifyListeners();
      }
    }
  }

  Future<void> selectSteward() async {
    _activeSession = null;
    _activeSessionTurns = const [];
    _loadingTranscript = false;
    _streamingText = '';
    _streamingStatus = '';
    _errorMessage = null;
    notifyListeners();
  }

  Future<void> selectNewAgyChat() async {
    _activeSession = ChatSession.newAgy();
    _activeSessionTurns = const [];
    _loadingTranscript = false;
    _streamingText = '';
    _streamingStatus = '';
    _errorMessage = null;
    notifyListeners();
  }

  Future<void> selectSession(ChatSession session) async {
    _activeSession = session;
    _activeSessionTurns = const [];
    _streamingText = '';
    _streamingStatus = '';
    _errorMessage = null;
    if (session.isNew) {
      _loadingTranscript = false;
      notifyListeners();
      return;
    }

    final backend = _backend;
    _loadingTranscript = true;
    notifyListeners();

    try {
      final tr = await backend.fetchSessionTranscript(
        sessionId: session.sessionId,
        harness: session.harness,
        limit: 40,
      );
      if (!identical(backend, _backend) ||
          _activeSession?.sessionId != session.sessionId) {
        return;
      }
      _activeSessionTurns = List<SessionTurn>.from(tr.turns);
      if (tr.openInTerminal || (tr.displayTitle?.isNotEmpty ?? false)) {
        _activeSession = session.copyWith(
          openInTerminal: tr.openInTerminal || session.openInTerminal,
          title: (tr.displayTitle?.isNotEmpty ?? false)
              ? tr.displayTitle
              : session.title,
        );
      }
    } catch (_) {
      // Transcript load is best-effort; user can still send messages to the session.
    } finally {
      if (identical(backend, _backend) &&
          _activeSession?.sessionId == session.sessionId) {
        _loadingTranscript = false;
        notifyListeners();
      }
    }
  }

  Future<void> toggleReadAloud(StreamItem item) async {
    if (_speakingItemId == item.id) {
      await stopReadAloud();
      return;
    }
    await _speakTextStreaming(item.textForSpeech, itemId: item.id);
  }

  Future<void> toggleReadAloudText(
    String text, {
    required String itemId,
  }) async {
    if (_speakingItemId == itemId) {
      await stopReadAloud();
      return;
    }
    await _speakTextStreaming(text, itemId: itemId);
  }

  Future<void> stopReadAloud() async {
    await _cancelTtsStreamOnly();
    await platform.stopSpeaking();
    _usingNativeAudioTrack = false;
    _speakingItemId = null;
    notifyListeners();
  }

  Future<void> toggleAutoTalkBack(bool enabled) async {
    _config = _config.copyWith(autoTalkBack: enabled);
    await platform.saveConfig(_config);
    notifyListeners();
  }

  Future<void> pasteFromClipboard() async {
    final payload = await platform.readClipboardImage();
    if (payload == null || payload.isEmpty) {
      if (_config.sandboxDemoMode) {
        _pendingAttachments.add(
          MediaAttachment(
            id: 'att_demo_${DateTime.now().millisecondsSinceEpoch}',
            mimeType: 'image/png',
            filename: 'sandbox-clipboard.png',
            sizeBytes: kDemoSamplePngBytes.length,
            dataB64: base64Encode(kDemoSamplePngBytes),
          ),
        );
        _statusNotice = 'Attached sample PNG (clipboard was empty in Sandbox Mode).';
      } else {
        _statusNotice = 'Clipboard has no image or text right now.';
      }
      notifyListeners();
      return;
    }
    _applySharePayload(payload, switchToChat: false);
  }

  Future<void> pickImageFromGallery() async {
    final att = await platform.pickGalleryImage();
    if (att != null) {
      _pendingAttachments.add(att);
      _statusNotice = 'Attached ${att.filename}.';
      notifyListeners();
      return;
    }
    if (_config.sandboxDemoMode) {
      _pendingAttachments.add(
        MediaAttachment(
          id: 'att_gallery_${DateTime.now().millisecondsSinceEpoch}',
          mimeType: 'image/png',
          filename: 'workshop-snapshot.png',
          sizeBytes: kDemoSamplePngBytes.length,
          dataB64: base64Encode(kDemoSamplePngBytes),
        ),
      );
      _statusNotice = 'Attached demo gallery PNG in Sandbox Mode.';
      notifyListeners();
    } else {
      _statusNotice = 'No image selected.';
      notifyListeners();
    }
  }

  void removePendingAttachment(String id) {
    _pendingAttachments.removeWhere((a) => a.id == id);
    notifyListeners();
  }

  void _handleIncomingShare(SharePayload payload) {
    _applySharePayload(payload, switchToChat: true);
  }

  void _applySharePayload(SharePayload payload, {required bool switchToChat}) {
    if (payload.attachment != null) {
      _pendingAttachments.add(payload.attachment!);
      _statusNotice = 'Ready to send ${payload.attachment!.filename}.';
    }
    if (payload.text != null && payload.text!.trim().isNotEmpty) {
      _draftChatText = _draftChatText.isEmpty
          ? payload.text!.trim()
          : '$_draftChatText\n${payload.text!.trim()}';
    }
    if (switchToChat) {
      _selectedTab = 1;
    }
    notifyListeners();
  }

  void _onNativeRecordingComplete(Uint8List? wavBytes) {
    final chatWaiter = _chatRecordCompleter;
    if (chatWaiter != null && !chatWaiter.isCompleted) {
      _chatRecordCompleter = null;
      chatWaiter.complete(wavBytes);
      return;
    }
    if (_driveActive && _drivePhase == DrivePhase.listening) {
      unawaited(_finishDriveTurnWithAudio(wavBytes));
    }
  }

  void _onNativePartialAudio(Uint8List wavBytes) {
    if (_partialInFlight) return;
    if (!_listeningVoice && !(_driveActive && _drivePhase == DrivePhase.listening)) {
      return;
    }
    if (wavBytes.length <= 44) return;
    _partialInFlight = true;
    unawaited(() async {
      try {
        final res = await _backend.transcribePartialAudio(
          wavBytes,
          contentType: 'audio/wav',
        );
        final partial = res.displayTranscript;
        if (partial.isNotEmpty &&
            (_listeningVoice || (_driveActive && _drivePhase == DrivePhase.listening))) {
          _liveVoiceCaption = partial;
          notifyListeners();
        }
      } catch (_) {
      } finally {
        _partialInFlight = false;
      }
    }());
  }

  Future<void> cancelVoiceCapture() async {
    _listeningVoice = false;
    _polishingVoice = false;
    _liveVoiceCaption = '';
    _driveVoiceLevel = 0.0;
    final waiter = _chatRecordCompleter;
    _chatRecordCompleter = null;
    if (waiter != null && !waiter.isCompleted) {
      waiter.complete(null);
    }
    await platform.cancelAudioRecording();
    notifyListeners();
  }

  /// Composer voice capture: native in-app RECORD_AUDIO with live partial captions
  /// -> final cleanup (never launches third-party speech apps).
  Future<String?> captureVoicePrompt() async {
    // Instant <15ms barge-in if audio is playing
    if (_speakingItemId != null || _usingNativeAudioTrack) {
      await stopReadAloud();
    }

    if (_listeningVoice) {
      // Second tap stops recording immediately and resolves the waiting completer.
      final wav = await platform.stopAudioRecording();
      if (_chatRecordCompleter != null && !_chatRecordCompleter!.isCompleted) {
        _chatRecordCompleter!.complete(wav);
      }
      return null;
    }

    _listeningVoice = true;
    _polishingVoice = false;
    _liveVoiceCaption = '';
    _errorMessage = null;
    notifyListeners();

    try {
      // First try native in-app RECORD_AUDIO capture (Android).
      final completer = Completer<Uint8List?>();
      _chatRecordCompleter = completer;
      final started = await platform.startAudioRecording(
        autoStopOnSilence: true,
        silenceMs: 1400,
        maxMs: 30000,
      );
      if (started) {
        notifyListeners();
        final wavBytes = await completer.future.timeout(
          const Duration(seconds: 35),
          onTimeout: () => null,
        );
        _chatRecordCompleter = null;
        if (!isAudioUsable(wavBytes)) {
          _statusNotice = "Didn't catch that. Tap Speak to try again.";
          return null;
        }
        _listeningVoice = false;
        _polishingVoice = true;
        notifyListeners();
        final res = await _backend.transcribeAudio(
          wavBytes!,
          contentType: 'audio/wav',
          priorTurns: _recentPriorTurns(),
        );
        final clean = res.displayTranscript;
        if (clean.isNotEmpty) {
          _draftChatText = clean;
          _statusNotice = null;
          return _draftChatText;
        }
        _statusNotice = 'No speech detected.';
        return null;
      }

      _chatRecordCompleter = null;
      // Non-Android / widget-test path: check bridge text hook (never ACTION_RECOGNIZE_SPEECH).
      final spoken = await platform.startVoiceInput(prompt: 'Speak to Canopy');
      if (spoken != null && spoken.trim().isNotEmpty) {
        _draftChatText = spoken.trim();
        return _draftChatText;
      }
      if (_config.sandboxDemoMode) {
        _draftChatText = 'Summarize priority zero tasks across the workshop.';
        return _draftChatText;
      }
      _errorMessage = 'Microphone capture is unavailable on this device.';
      return null;
    } catch (e) {
      _chatRecordCompleter = null;
      _errorMessage = e.toString();
      return null;
    } finally {
      _listeningVoice = false;
      _polishingVoice = false;
      _liveVoiceCaption = '';
      _driveVoiceLevel = 0.0;
      notifyListeners();
    }
  }

  // ---------------------------------------------------------------------------
  // 1-Tap Road-Trip Drive Mode (Giant Tap-Anywhere, Instant Barge-In, Auto-Loop)
  // ---------------------------------------------------------------------------

  Future<void> enterDriveMode() async {
    _autoRelistenTimer?.cancel();
    _driveActive = true;
    _driveError = null;
    _driveNotice = null;
    _drivePhase = DrivePhase.idle;
    _driveVoiceLevel = 0.0;
    notifyListeners();
    await startDriveListening();
  }

  Future<void> exitDriveMode() async {
    _autoRelistenTimer?.cancel();
    _driveActive = false;
    _driveTurnEpoch++;
    _driveError = null;
    _driveNotice = null;
    _drivePhase = DrivePhase.idle;
    _driveVoiceLevel = 0.0;
    await platform.cancelAudioRecording();
    await stopReadAloud();
    notifyListeners();
  }

  void toggleDriveAutoListen(bool enabled) {
    _driveAutoListen = enabled;
    if (!enabled) {
      _autoRelistenTimer?.cancel();
    }
    notifyListeners();
  }

  /// Giant tap-anywhere surface handler for hands-free / stoplight operation.
  Future<void> tapDriveSurface() async {
    if (!_driveActive) return;
    _autoRelistenTimer?.cancel();
    switch (_drivePhase) {
      case DrivePhase.speaking:
        // Instant barge-in: cut Chatterbox playback & open mic immediately!
        await stopReadAloud();
        await startDriveListening();
        break;
      case DrivePhase.listening:
        // Transition out of listening immediately so any async onRecordingComplete cannot double-submit.
        _drivePhase = DrivePhase.transcribing;
        _driveNotice = null;
        notifyListeners();
        final wav = await platform.stopAudioRecording();
        if (_driveActive && _drivePhase == DrivePhase.transcribing) {
          unawaited(_finishDriveTurnWithAudio(wav));
        }
        break;
      case DrivePhase.transcribing:
      case DrivePhase.thinking:
        // Allow user to cancel a slow turn and start fresh.
        _driveTurnEpoch++;
        await startDriveListening();
        break;
      case DrivePhase.idle:
      case DrivePhase.error:
        await startDriveListening();
        break;
    }
  }

  Future<void> startDriveListening() async {
    if (!_driveActive) return;
    _autoRelistenTimer?.cancel();
    await stopReadAloud();
    _driveError = null;
    _driveNotice = null;
    _liveVoiceCaption = '';
    _driveVoiceLevel = 0.0;
    _drivePhase = DrivePhase.listening;
    notifyListeners();

    try {
      final started = await platform.startAudioRecording(
        autoStopOnSilence: true,
        silenceMs: 1400,
        maxMs: 30000,
      );
      if (!started) {
        if (_config.sandboxDemoMode) {
          // Deterministic sandbox voice turn so Drive Mode is testable without a mic.
          await _finishDriveTurnWithPrompt(
            'Give me a quick status check on priority zero tasks.',
          );
          return;
        }
        final fallback = await platform.startVoiceInput(prompt: 'Drive Mode');
        if (fallback != null && fallback.trim().isNotEmpty) {
          await _finishDriveTurnWithPrompt(fallback.trim());
          return;
        }
        _drivePhase = DrivePhase.error;
        _driveError = 'Microphone capture unavailable. Check RECORD_AUDIO permission.';
        notifyListeners();
      }
    } catch (e) {
      _drivePhase = DrivePhase.error;
      _driveError = e.toString();
      notifyListeners();
    }
  }

  Future<void> _finishDriveTurnWithAudio(Uint8List? wavBytes) async {
    if (!_driveActive) return;
    _autoRelistenTimer?.cancel();
    final turnEpoch = ++_driveTurnEpoch;
    _driveVoiceLevel = 0.0;

    if (!isAudioUsable(wavBytes)) {
      _drivePhase = DrivePhase.idle;
      _driveError = null;
      _driveNotice = "Didn't catch that. Tap to speak.";
      notifyListeners();
      return;
    }

    _drivePhase = DrivePhase.transcribing;
    _driveError = null;
    _driveNotice = null;
    notifyListeners();

    try {
      final stt = await _backend.transcribeAudio(
        wavBytes!,
        contentType: 'audio/wav',
        priorTurns: _recentPriorTurns(),
      );
      if (!_driveActive || turnEpoch != _driveTurnEpoch) return;
      final prompt = stt.displayTranscript;
      if (prompt.isEmpty) {
        _drivePhase = DrivePhase.idle;
        _driveError = null;
        _driveNotice = "Didn't catch that. Tap to speak.";
        notifyListeners();
        return;
      }
      await _finishDriveTurnWithPrompt(prompt, turnEpoch: turnEpoch);
    } catch (e) {
      if (!_driveActive || turnEpoch != _driveTurnEpoch) return;
      _autoRelistenTimer?.cancel();
      _drivePhase = DrivePhase.error;
      _driveError = e.toString();
      _driveNotice = null;
      notifyListeners();
    }
  }

  Future<void> _finishDriveTurnWithPrompt(
    String prompt, {
    int? turnEpoch,
  }) async {
    if (!_driveActive) return;
    _autoRelistenTimer?.cancel();
    final epoch = turnEpoch ?? ++_driveTurnEpoch;
    _drivePrompt = prompt;
    _driveError = null;
    _driveNotice = null;
    _drivePhase = DrivePhase.thinking;
    notifyListeners();

    try {
      final activeSess = _activeSession;
      if (activeSess != null) {
        final resp = await _backend.sendSessionChat(
          message: prompt,
          sessionId: activeSess.sessionId,
          harness: activeSess.harness,
          repoId: _focusedRepo.isNotEmpty ? _focusedRepo : null,
          spoken: true,
        );
        if (!_driveActive || epoch != _driveTurnEpoch) return;

        final replyText = resp.replyText.trim();
        _driveReply = replyText;
        final stillSameSession = _activeSession?.sessionId == activeSess.sessionId &&
            _activeSession?.harness == activeSess.harness;
        if (stillSameSession) {
          if (activeSess.isNew && resp.sessionId.isNotEmpty) {
            final derivedTitle = prompt.length > 48
                ? '${prompt.substring(0, 48)}…'
                : prompt;
            _activeSession = activeSess.copyWith(
              sessionId: resp.sessionId,
              title: derivedTitle.isNotEmpty ? derivedTitle : 'agy chat',
            );
          }
          final now = DateTime.now().toUtc().toIso8601String();
          _activeSessionTurns = [
            ..._activeSessionTurns,
            SessionTurn(role: 'user', text: prompt, timestamp: now),
            if (replyText.isNotEmpty)
              SessionTurn(role: 'assistant', text: replyText, timestamp: now),
          ];
        }
        await _speakTextStreaming(
          replyText,
          itemId: 'session-turn-${_activeSessionTurns.length - 1}',
          forDrive: true,
        );
        return;
      }

      final liveWire = (_state != null &&
              _state!.wire.isNotEmpty &&
              _state!.wire != 'dryrun')
          ? _state!.wire
          : null;
      final resp = await _backend.sendChat(
        prompt: prompt,
        room: _config.activeRoom,
        repo: _config.activeRepo,
        wire: liveWire,
        thinkingLevel: _config.thinkingLevel,
        talkBack: true,
        dryRun: _config.sandboxDemoMode ? true : null,
      );
      if (!_driveActive || epoch != _driveTurnEpoch) return;
      final replyText = resp.spokenBrief.trim().isNotEmpty
          ? resp.spokenBrief.trim()
          : resp.answer.trim();
      _driveReply = replyText;
      unawaited(_silentRefresh());
      await _speakTextStreaming(replyText, itemId: resp.item.id, forDrive: true);
    } catch (e) {
      if (!_driveActive || epoch != _driveTurnEpoch) return;
      _autoRelistenTimer?.cancel();
      _drivePhase = DrivePhase.error;
      _driveError = e.toString();
      _driveNotice = null;
      notifyListeners();
    }
  }

  Future<void> sendChatMessage(String promptText) async {
    final trimmed = promptText.trim();
    if (trimmed.isEmpty && _pendingAttachments.isEmpty) {
      _statusNotice = 'Type a message or attach an image first.';
      notifyListeners();
      return;
    }

    _sendingChat = true;
    _sendingPrompt = trimmed.isNotEmpty ? trimmed : 'Analyze attached media.';
    _streamingText = '';
    _streamingStatus = '';
    _errorMessage = null;
    notifyListeners();

    try {
      final activeSess = _activeSession;
      if (activeSess != null) {
        final resp = await _backend.sendSessionChat(
          message: _sendingPrompt,
          sessionId: activeSess.sessionId,
          harness: activeSess.harness,
          repoId: _focusedRepo.isNotEmpty ? _focusedRepo : null,
          spoken: _config.autoTalkBack,
          onStatus: (statusLine) {
            _streamingStatus = statusLine;
            notifyListeners();
          },
          onDelta: (delta) {
            _streamingText += delta;
            notifyListeners();
          },
        );

        final replyText = resp.replyText.trim();
        final stillSameSession =
            _activeSession?.sessionId == activeSess.sessionId &&
                _activeSession?.harness == activeSess.harness;
        if (stillSameSession) {
          if (activeSess.isNew && resp.sessionId.isNotEmpty) {
            final derivedTitle = trimmed.length > 48
                ? '${trimmed.substring(0, 48)}…'
                : trimmed;
            _activeSession = activeSess.copyWith(
              sessionId: resp.sessionId,
              title: derivedTitle.isNotEmpty ? derivedTitle : 'agy chat',
            );
          }
          final now = DateTime.now().toUtc().toIso8601String();
          _activeSessionTurns = [
            ..._activeSessionTurns,
            SessionTurn(role: 'user', text: _sendingPrompt, timestamp: now),
            if (replyText.isNotEmpty)
              SessionTurn(role: 'assistant', text: replyText, timestamp: now),
          ];
        }
        _pendingAttachments.clear();
        _draftChatText = '';

        if (_config.autoTalkBack && replyText.isNotEmpty) {
          await _speakTextStreaming(
            replyText,
            itemId: 'session-turn-${_activeSessionTurns.length - 1}',
          );
        }
        return;
      }

      final uploadedIds = <String>[];
      final uploadedAttachments = <MediaAttachment>[];

      for (final att in _pendingAttachments) {
        if (att.dataB64 != null && att.dataB64!.isNotEmpty) {
          final upload = await _backend.uploadMultimodal(
            mimeType: att.mimeType,
            dataB64: att.dataB64!,
            filename: att.filename,
            room: _config.activeRoom,
            repo: _config.activeRepo,
            dispatch: false,
          );
          uploadedIds.add(upload.attachment.id);
          uploadedAttachments.add(att);
        }
      }

      final liveWire = (_state != null &&
              _state!.wire.isNotEmpty &&
              _state!.wire != 'dryrun')
          ? _state!.wire
          : null;
      final resp = await _backend.sendChat(
        prompt: _sendingPrompt,
        room: _config.activeRoom,
        repo: _config.activeRepo,
        wire: liveWire,
        thinkingLevel: _config.thinkingLevel,
        attachments: uploadedAttachments,
        attachmentIds: uploadedIds,
        talkBack: _config.autoTalkBack,
        dryRun: _config.sandboxDemoMode ? true : null,
      );

      _pendingAttachments.clear();
      _draftChatText = '';
      await _silentRefresh();

      if (_config.autoTalkBack && resp.spokenBrief.trim().isNotEmpty) {
        await _speakTextStreaming(resp.spokenBrief, itemId: resp.item.id);
      }
    } catch (e) {
      _errorMessage = e.toString();
    } finally {
      _sendingChat = false;
      _sendingPrompt = '';
      _streamingText = '';
      _streamingStatus = '';
      notifyListeners();
    }
  }

  Future<void> launchDryRunSwarm() async {
    try {
      _swarm = await _backend.postSwarm(
        action: 'start_dryrun_swarm',
        room: '#swarm',
        dryRun: true,
      );
      await _silentRefresh();
      _statusNotice = 'Dry-run swarm wave triggered.';
      notifyListeners();
    } catch (e) {
      _errorMessage = e.toString();
      notifyListeners();
    }
  }

  Future<void> postSwarmNote(String text) async {
    if (text.trim().isEmpty) return;
    try {
      _swarm = await _backend.postSwarm(
        action: 'post',
        room: '#swarm',
        text: text.trim(),
        dryRun: _config.sandboxDemoMode,
      );
      await _silentRefresh();
      _statusNotice = 'Posted to #swarm.';
      notifyListeners();
    } catch (e) {
      _errorMessage = e.toString();
      notifyListeners();
    }
  }

  Future<void> openIsometricFloor() async {
    final url = _config.floorCanvasUrl;
    final opened = await platform.openUrl(url);
    _statusNotice = opened
        ? 'Opening AAA Isometric Floor ($url)'
        : 'Floor URL: $url (open in browser)';
    notifyListeners();
  }

  Future<void> updateConnection(ConnectionConfig next) async {
    if (next.sandboxDemoMode != _config.sandboxDemoMode ||
        next.baseUrl != _config.baseUrl) {
      _state = null;
      _items = const [];
      _swarm = null;
      _sessions = const [];
      _activeSession = null;
      _activeSessionTurns = const [];
    }
    _config = next;
    await platform.saveConfig(_config);
    _rebuildBackend();
    await refreshAll();
  }

  Future<void> connectOverPlainHttp() async {
    final question = _plainHttpQuestion;
    if (question == null) return;
    await updateConnection(_config.copyWith(
      plainHttpAllowed: {..._config.plainHttpAllowed, question.hostAndPort},
    ));
  }

  void cancelPlainHttp() {
    final question = _plainHttpQuestion;
    if (question == null) return;
    _plainHttpQuestion = null;
    _errorMessage = 'Not connected to ${question.hostAndPort}.';
    notifyListeners();
  }

  Future<void> enableSandboxDemoMode() async {
    await updateConnection(_config.copyWith(sandboxDemoMode: true));
    _statusNotice = 'Switched to offline Sandbox Demo Mode.';
    notifyListeners();
  }

  @override
  void notifyListeners() {
    if (_disposed) return;
    super.notifyListeners();
  }

  @override
  void dispose() {
    _disposed = true;
    _autoRelistenTimer?.cancel();
    _undoTimer?.cancel();
    _ttsSub?.cancel();
    _shareSub?.cancel();
    _eventSub?.cancel();
    _voiceLevelSub?.cancel();
    _partialAudioSub?.cancel();
    _recordDoneSub?.cancel();
    _buildingSelectedSub?.cancel();
    _playbackDoneSub?.cancel();
    _backend.close();
    platform.dispose();
    super.dispose();
  }
}
