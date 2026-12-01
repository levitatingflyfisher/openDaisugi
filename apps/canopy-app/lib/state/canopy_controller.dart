import 'dart:async';
import 'dart:convert';

import 'package:flutter/foundation.dart';

import '../models/canopy_models.dart';
import '../services/canopy_api.dart';
import '../services/platform_bridge.dart';
import '../services/sandbox_engine.dart';

enum ConnectionHealth { sandbox, connecting, connected, error }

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
  bool _sendingChat = false;
  bool _listeningVoice = false;

  int _selectedTab = 0; // 0=Inbox, 1=Chat, 2=Floor, 3=Connect
  String _searchQuery = '';
  String _priorityFilter = 'ALL'; // ALL | P0 | P1 | P2
  String? _speakingItemId;

  CanopyState? _state;
  List<StreamItem> _items = const [];
  SwarmSnapshot? _swarm;
  final List<MediaAttachment> _pendingAttachments = [];
  String _draftChatText = '';

  StreamSubscription<SharePayload>? _shareSub;
  StreamSubscription<Map<String, dynamic>>? _eventSub;

  ConnectionConfig get config => _config;
  ConnectionHealth get health => _health;
  String? get errorMessage => _errorMessage;
  String? get statusNotice => _statusNotice;

  /// Set while the app waits for an answer about plain http to a public host.
  PlainHttpNeedsConsent? get plainHttpQuestion => _plainHttpQuestion;
  bool get loading => _loading;
  bool get sendingChat => _sendingChat;
  bool get listeningVoice => _listeningVoice;
  int get selectedTab => _selectedTab;
  String get searchQuery => _searchQuery;
  String get priorityFilter => _priorityFilter;
  String? get speakingItemId => _speakingItemId;
  CanopyState? get state => _state;
  List<StreamItem> get items => _items;
  SwarmSnapshot? get swarm => _swarm;
  List<MediaAttachment> get pendingAttachments =>
      List.unmodifiable(_pendingAttachments);
  String get draftChatText => _draftChatText;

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

  Future<void> init() async {
    if (_backendOverride == null) {
      _config = await platform.loadConfig();
      _rebuildBackend();
    }
    _shareSub = platform.shareStream.listen(_handleIncomingShare);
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
    } catch (e) {
      // An answer from a connection that has since been replaced.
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

  Future<void> toggleReadAloud(StreamItem item) async {
    if (_speakingItemId == item.id) {
      await platform.stopSpeaking();
      _speakingItemId = null;
      notifyListeners();
      return;
    }
    _speakingItemId = item.id;
    notifyListeners();
    await platform.speak(item.textForSpeech);
  }

  Future<void> stopReadAloud() async {
    await platform.stopSpeaking();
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
        // Provide a real sample PNG in offline sandbox mode when system clipboard is empty.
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

  Future<String?> captureVoicePrompt() async {
    _listeningVoice = true;
    notifyListeners();
    try {
      final spoken = await platform.startVoiceInput(prompt: 'Speak to Canopy');
      if (spoken != null && spoken.trim().isNotEmpty) {
        _draftChatText = spoken.trim();
        _statusNotice = 'Voice captured.';
        return _draftChatText;
      }
      if (_config.sandboxDemoMode) {
        _draftChatText = 'Summarize priority zero tasks across the workshop.';
        _statusNotice = 'Sandbox voice transcript filled.';
        return _draftChatText;
      }
      _statusNotice = 'No speech detected.';
      return null;
    } finally {
      _listeningVoice = false;
      notifyListeners();
    }
  }

  Future<void> sendChatMessage(String promptText) async {
    final trimmed = promptText.trim();
    if (trimmed.isEmpty && _pendingAttachments.isEmpty) return;

    _sendingChat = true;
    _errorMessage = null;
    notifyListeners();

    try {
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

      final resp = await _backend.sendChat(
        prompt: trimmed.isNotEmpty ? trimmed : 'Analyze attached media.',
        room: _config.activeRoom,
        repo: _config.activeRepo,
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
        _speakingItemId = resp.item.id;
        notifyListeners();
        await platform.speak(resp.spokenBrief);
      }
    } catch (e) {
      _errorMessage = e.toString();
    } finally {
      _sendingChat = false;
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
      // What is on screen came from the demo or from another daemon.
      _state = null;
      _items = const [];
      _swarm = null;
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
  void dispose() {
    _shareSub?.cancel();
    _eventSub?.cancel();
    _backend.close();
    platform.dispose();
    super.dispose();
  }
}
