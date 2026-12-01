import 'dart:convert';
import 'dart:io';

import 'package:canopy_app/models/canopy_models.dart';
import 'package:canopy_app/services/canopy_api.dart';
import 'package:canopy_app/services/sandbox_engine.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  test('the desktop launcher hands its connection over the saved one', () {
    const saved = ConnectionConfig(host: 'box', port: 9, token: 'saved');
    expect(saved.withEnvironment({'CANOPY_HOST': 'other'}).token, 'saved');
    expect(saved.withEnvironment({'CANOPY_HOST': 'other'}).host, 'box');
    final handed = saved.withEnvironment({
      'CANOPY_TOKEN': 'new',
      'CANOPY_HOST': '127.0.0.1',
      'CANOPY_PORT': '8097',
      'CANOPY_SCHEME': 'http',
    });
    expect(handed.token, 'new');
    expect(handed.baseUrl, 'http://127.0.0.1:8097');
    expect(handed.floorCanvasUrl, 'http://127.0.0.1:8097/#token=new');
    expect(const ConnectionConfig().floorCanvasUrl, 'http://127.0.0.1:8096/');
  });

  group('SandboxCanopyEngine (offline demo)', () {
    test('seeds P0/P1/P2 stream, repos, Pando, and supports triage + multimodal chat', () async {
      final engine = SandboxCanopyEngine();
      addTearDown(engine.close);

      final state = await engine.fetchState();
      expect(state.version, 'v1');
      expect(state.dryRun, isTrue);
      expect(state.defaultModel, 'gemini-4-neon');
      expect(state.repos.length, greaterThanOrEqualTo(3));
      expect(state.pando.branches, contains('root'));
      expect(state.triageCounts['P0'], 1);

      final stream = await engine.fetchStream();
      expect(stream.length, greaterThanOrEqualTo(4));
      final p0 = stream.firstWhere((e) => e.priority == 'P0');
      expect(p0.isWardenAsk, isTrue);

      final approved = await engine.triage(itemId: p0.id, action: 'approve');
      expect(approved.item.status, 'approved');
      expect(approved.item.warden?.verdict, 'allow');

      final upload = await engine.uploadMultimodal(
        mimeType: 'image/png',
        dataB64: base64Encode(kDemoSamplePngBytes),
        filename: 'clip.png',
        room: '#main',
        repo: 'openDaisugi',
      );
      expect(upload.attachment.id, startsWith('att_'));
      expect(upload.previewUrl, contains(upload.attachment.id));

      final reply = await engine.sendChat(
        prompt: 'Check this UI screenshot',
        room: '#main',
        repo: 'openDaisugi',
        attachmentIds: [upload.attachment.id],
      );
      expect(reply.status, 'done');
      expect(reply.answer, contains('clip.png'));
      expect(reply.spokenBrief, isNotEmpty);

      final swarm = await engine.postSwarm(action: 'start_dryrun_swarm');
      expect(swarm.workers.length, greaterThanOrEqualTo(4));
    });
  });

  group('HttpCanopyClient (/api/v1/* wire contract)', () {
    late HttpServer server;
    final seenPaths = <String>[];
    final chatBodies = <Map<String, dynamic>>[];
    String? seenAuth;

    setUp(() async {
      seenPaths.clear();
      chatBodies.clear();
      seenAuth = null;
      server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
      server.listen((HttpRequest req) async {
        seenPaths.add('${req.method} ${req.uri.path}');
        seenAuth = req.headers.value(HttpHeaders.authorizationHeader);
        final bodyText = await utf8.decoder.bind(req).join();
        final bodyJson = bodyText.isNotEmpty
            ? jsonDecode(bodyText) as Map<String, dynamic>
            : <String, dynamic>{};
        if (req.uri.path == '/api/v1/chat') {
          chatBodies.add(bodyJson);
        }

        req.response.headers.contentType = ContentType.json;
        if (req.uri.path == '/api/v1/state') {
          req.response.write(jsonEncode({
            'ok': true,
            'version': 'v1',
            'dry_run': false,
            'mode': 'live',
            'wire': 'gemini',
            'default_model': 'gemini-4-neon',
            'warden_mode': 'enforce',
            'host': '127.0.0.1:${server.port}',
            'rooms': [
              {'id': '#main', 'unread': 1, 'peers': 1, 'kind': 'singleplayer'}
            ],
            'repos': [
              {
                'id': 'openDaisugi',
                'path': '/code/openDaisugi',
                'branch': 'master',
                'dirty': false,
                'active_agents': 2,
                'status': 'working',
                'x': 0,
                'y': 0
              }
            ],
            'pando': {
              'store': 'work',
              'root_hash': 'pando:abc123',
              'nodes': 19,
              'branches': ['root', 'feat/mobile']
            },
            'router': {
              'active_tier': 'neon',
              'compiled_pathways': 12,
              'cache_hit_pct': 87.55,
              'context_ceiling': 1000000
            },
            'triage_counts': {'P0': 1, 'P1': 2, 'P2': 3},
          }));
        } else if (req.uri.path == '/api/v1/stream') {
          req.response.write(jsonEncode({
            'ok': true,
            'head_seq': 12,
            'items': [
              {
                'id': 'evt_12',
                'seq': 12,
                'ts': '2026-12-01T07:00:00Z',
                'room': '#main',
                'willow_path': '/rooms/main/messages/12-sprig',
                'repo': 'openDaisugi',
                'author': 'sprig',
                'kind': 'agent_result',
                'priority': 'P1',
                'status': 'unread',
                'title': 'Live daemon test item',
                'body': 'Verified /api/v1/stream round-trip.',
                'spoken_brief': 'Live daemon item verified.',
                'attachments': [],
                'pando_hash': 'pando:abc123',
              }
            ],
          }));
        } else if (req.uri.path == '/api/v1/multimodal') {
          req.response.write(jsonEncode({
            'ok': true,
            'attachment': {
              'id': 'att_99',
              'mime_type': bodyJson['mime_type'],
              'filename': bodyJson['filename'],
              'size_bytes': 67,
            },
            'preview_url': '/api/v1/multimodal/att_99',
            'chat_result': null,
          }));
        } else if (req.uri.path == '/api/v1/chat') {
          req.response.write(jsonEncode({
            'ok': true,
            'job_id': 'job_99',
            'status': 'done',
            'answer': 'Echo: ${bodyJson['prompt']}',
            'spoken_brief': 'Echo ready.',
            'pando_hash': 'pando:def456',
            'echo_has_wire': bodyJson.containsKey('wire'),
            'echo_wire': bodyJson['wire'],
          }));
        } else if (req.uri.path == '/api/v1/triage') {
          req.response.write(jsonEncode({
            'ok': true,
            'item': {
              'id': bodyJson['item_id'],
              'seq': 12,
              'ts': '2026-12-01T07:00:00Z',
              'room': '#main',
              'willow_path': '/rooms/main/messages/12-sprig',
              'repo': 'openDaisugi',
              'author': 'sprig',
              'kind': 'agent_result',
              'priority': 'P1',
              'status': 'snoozed',
              'title': 'Live daemon test item',
              'body': 'Verified /api/v1/stream round-trip.',
              'spoken_brief': 'Live daemon item verified.',
            },
            'triage_counts': {'P0': 0, 'P1': 1, 'P2': 3},
          }));
        } else if (req.uri.path == '/api/v1/swarm') {
          req.response.write(jsonEncode({
            'ok': true,
            'room': '#swarm',
            'workers': [
              {
                'name': 'sprig-native-gemini',
                'state': 'done',
                'model': 'gemini-4-neon',
                'repo': 'openDaisugi',
                'pando_hash': 'pando:abc123',
                'last_seq': 12,
              }
            ],
            'messages': [],
            'kaggle': {'status': 'idle', 'leaderboard': []},
          }));
        } else {
          req.response.statusCode = 404;
          req.response.write(jsonEncode({
            'ok': false,
            'error': {'code': 'not_found', 'message': 'Unknown route'},
          }));
        }
        await req.response.close();
      });
    });

    tearDown(() async {
      await server.close(force: true);
    });

    test('speaks frozen /api/v1/* contract with bearer auth', () async {
      final client = HttpCanopyClient(
        ConnectionConfig(
          host: '127.0.0.1',
          port: server.port,
          token: 'secret-token-123',
          sandboxDemoMode: false,
        ),
      );
      addTearDown(client.close);

      final st = await client.fetchState();
      expect(st.mode, 'live');
      expect(st.router.cacheHitPct, 87.55);
      expect(seenAuth, 'Bearer secret-token-123');

      final items = await client.fetchStream(room: '#main');
      expect(items.single.id, 'evt_12');

      final up = await client.uploadMultimodal(
        mimeType: 'image/png',
        dataB64: base64Encode(kDemoSamplePngBytes),
        filename: 'shot.png',
        room: '#main',
        repo: 'openDaisugi',
      );
      expect(up.attachment.id, 'att_99');

      final chat = await client.sendChat(
        prompt: 'Hello Neon',
        room: '#main',
        repo: 'openDaisugi',
        attachmentIds: [up.attachment.id],
      );
      expect(chat.answer, 'Echo: Hello Neon');

      final chatPi = await client.sendChat(
        prompt: 'Hello Pi',
        room: '#main',
        repo: 'openDaisugi',
        wire: 'pi',
      );
      expect(chatPi.answer, 'Echo: Hello Pi');
      expect(chatBodies.length, 2);
      expect(chatBodies[0].containsKey('wire'), isFalse);
      expect(chatBodies[1]['wire'], 'pi');

      final tri = await client.triage(itemId: 'evt_12', action: 'snooze');
      expect(tri.item.status, 'snoozed');

      final sw = await client.fetchSwarm();
      expect(sw.workers.single.name, 'sprig-native-gemini');

      expect(
        seenPaths,
        containsAll([
          'GET /api/v1/state',
          'GET /api/v1/stream',
          'POST /api/v1/multimodal',
          'POST /api/v1/chat',
          'POST /api/v1/triage',
          'GET /api/v1/swarm',
        ]),
      );
    });
  });
}
