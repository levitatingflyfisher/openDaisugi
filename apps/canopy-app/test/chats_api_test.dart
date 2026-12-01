import 'dart:convert';
import 'dart:io';

import 'package:canopy_app/models/canopy_models.dart';
import 'package:canopy_app/services/canopy_api.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  group('ChatSession parsing & HttpCanopyClient (/api/sessions + /api/chat)', () {
    test('sorts open-in-terminal chats first, deduplicates tmux panes, and ignores non-agy harnesses', () {
      final raw = <dynamic>[
        {
          'harness': 'claude',
          'session_id': 'claude-ignored-1',
          'title': 'Claude session',
          'updated_at': '2026-12-29T20:00:00Z',
        },
        {
          'harness': 'agy',
          'session_id': 'chat-archive-3',
          'title': 'Archive-3',
          'preview': 'Older saved chat',
          'repo_path': '/work/archive',
          'updated_at': '2026-12-29T19:00:00Z',
        },
        {
          'harness': 'tmux',
          'session_id': 'harbor:0.0',
          'title': 'Harbor pane dup',
          'updated_at': '2026-12-29T19:30:00Z',
          'meta': {
            'agy_running': true,
            'agy_conversation_id': 'chat-harbor-1',
            'display_title': 'Harbor-1',
          },
        },
        {
          'harness': 'agy',
          'session_id': 'chat-harbor-1',
          'title': 'Initial prompt title',
          'preview': 'Open in terminal',
          'repo_path': '/work/harbor',
          'updated_at': '2026-12-29T18:00:00Z',
          'live_in_tmux': true,
          'meta': {
            'live_tmux': {
              'display_title': 'Harbor-1',
              'cwd': '/work/harbor',
            },
          },
        },
        {
          'harness': 'tmux',
          'session_id': 'lantern:0.0',
          'title': 'Lantern raw pane',
          'repo_path': '/work/lantern',
          'updated_at': '2026-12-29T17:00:00Z',
          'meta': {
            'agy_running': true,
            'display_title': 'Lantern-2',
          },
        },
        {
          'harness': 'tmux',
          'session_id': 'shell:0.0',
          'title': 'Plain shell pane',
          'updated_at': '2026-12-29T21:00:00Z',
          'meta': {'agy_running': false},
        },
      ];

      final parsed = ChatSession.parseAndSortList(raw);
      expect(parsed.map((s) => s.title).toList(), ['Harbor-1', 'Lantern-2', 'Archive-3']);
      expect(parsed[0].openInTerminal, isTrue);
      expect(parsed[0].sessionId, 'chat-harbor-1');
      expect(parsed[1].openInTerminal, isTrue);
      expect(parsed[1].harness, 'tmux');
      expect(parsed[1].sessionId, 'lantern:0.0');
      expect(parsed[2].openInTerminal, isFalse);
    });

    test('HttpCanopyClient fetches /api/sessions, /api/sessions/transcript, and streams POST /api/chat SSE + poll fallback', () async {
      final seenRequests = <String>[];
      final postedChatBodies = <Map<String, dynamic>>[];
      var streamShouldDropEarly = false;
      var jobShouldError = false;

      final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
      addTearDown(() => server.close(force: true));

      server.listen((req) async {
        seenRequests.add('${req.method} ${req.uri.path}');
        final rawBody = await utf8.decoder.bind(req).join();
        final body = rawBody.isNotEmpty
            ? jsonDecode(rawBody) as Map<String, dynamic>
            : <String, dynamic>{};

        if (req.uri.path == '/api/sessions') {
          req.response.headers.contentType = ContentType.json;
          req.response.write(jsonEncode({
            'ok': true,
            'sessions': [
              {
                'harness': 'agy',
                'session_id': 'chat-archive-3',
                'title': 'Archive-3',
                'preview': 'Older notes',
                'updated_at': '2026-12-28T10:00:00Z',
              },
              {
                'harness': 'agy',
                'session_id': 'chat-harbor-1',
                'title': 'Harbor-1',
                'repo_path': '/work/harbor',
                'updated_at': '2026-12-29T18:00:00Z',
                'live_in_tmux': true,
                'meta': {
                  'live_tmux': {'display_title': 'Harbor-1', 'cwd': '/work/harbor'},
                },
              },
            ],
          }));
        } else if (req.uri.path == '/api/sessions/transcript') {
          req.response.headers.contentType = ContentType.json;
          req.response.write(jsonEncode({
            'ok': true,
            'harness': req.uri.queryParameters['harness'] ?? 'agy',
            'session_id': req.uri.queryParameters['session_id'] ?? '',
            'conversation_id': 'chat-harbor-1',
            'live_tmux': {'display_title': 'Harbor-1', 'pane_id': '%2'},
            'turns': [
              {'role': 'user', 'text': 'Status report?', 'timestamp': '2026-12-29T18:00:00Z'},
              {'role': 'assistant', 'text': 'All green in Harbor-1.', 'timestamp': '2026-12-29T18:00:05Z'},
            ],
          }));
        } else if (req.uri.path == '/api/chat' && req.method == 'POST') {
          postedChatBodies.add(body);
          req.response.statusCode = 202;
          req.response.headers.contentType = ContentType.json;
          req.response.write(jsonEncode({
            'ok': true,
            'job_id': 'job-harbor-42',
            'status': 'running',
            'stream_url': '/api/chat/job/job-harbor-42/stream',
          }));
        } else if (req.uri.path == '/api/chat/job/job-harbor-42/stream') {
          req.response.headers.set('Content-Type', 'text/event-stream');
          req.response.write('event: status\ndata: {"seq":1,"status_line":"Sending to terminal..."}\n\n');
          if (!streamShouldDropEarly) {
            req.response.write('event: delta\ndata: {"seq":2,"text":"Hello from "}\n\n');
            req.response.write('event: delta\ndata: {"seq":3,"text":"Harbor-1."}\n\n');
            if (jobShouldError) {
              req.response.write(
                'event: done\ndata: ${jsonEncode({
                  "ok": true,
                  "job_id": "job-harbor-42",
                  "status": "error",
                  "http_status": 409,
                  "result": {
                    "ok": false,
                    "error": "agy_terminal_identity_unknown",
                    "reply_text": "Did not start a second agy process.",
                  },
                })}\n\n',
              );
            } else {
              req.response.write(
                'event: done\ndata: ${jsonEncode({
                  "ok": true,
                  "job_id": "job-harbor-42",
                  "status": "done",
                  "http_status": 200,
                  "result": {
                    "ok": true,
                    "mode": "agy-tmux-live",
                    "session_id": "chat-harbor-1",
                    "harness": "agy",
                    "reply_text": "Hello from Harbor-1.",
                  },
                })}\n\n',
              );
            }
          }
        } else if (req.uri.path == '/api/chat/job/job-harbor-42') {
          req.response.headers.contentType = ContentType.json;
          req.response.write(jsonEncode({
            'ok': true,
            'job_id': 'job-harbor-42',
            'status': 'done',
            'http_status': 200,
            'result': {
              'ok': true,
              'mode': 'agy-live',
              'session_id': 'chat-created-7',
              'harness': 'agy',
              'reply_text': 'Polled fallback reply.',
            },
          }));
        } else {
          req.response.statusCode = 404;
          req.response.headers.contentType = ContentType.json;
          req.response.write(jsonEncode({'ok': false, 'error': 'not_found'}));
        }
        await req.response.close();
      });

      final client = HttpCanopyClient(
        ConnectionConfig(
          host: '127.0.0.1',
          port: server.port,
          token: 'test-tok',
          sandboxDemoMode: false,
        ),
      );
      addTearDown(client.close);

      final sessions = await client.fetchSessions(refresh: true);
      expect(sessions.map((s) => s.title).toList(), ['Harbor-1', 'Archive-3']);
      expect(sessions.first.openInTerminal, isTrue);

      final tr = await client.fetchSessionTranscript(sessionId: 'chat-harbor-1');
      expect(tr.turns.length, 2);
      expect(tr.turns.last.text, 'All green in Harbor-1.');
      expect(tr.openInTerminal, isTrue);

      final statuses = <String>[];
      final deltas = <String>[];
      final res = await client.sendSessionChat(
        message: 'Ping Harbor',
        sessionId: 'chat-harbor-1',
        harness: 'agy',
        onStatus: statuses.add,
        onDelta: deltas.add,
      );
      expect(res.replyText, 'Hello from Harbor-1.');
      expect(res.sessionId, 'chat-harbor-1');
      expect(statuses, contains('Sending to terminal...'));
      expect(deltas.join(), 'Hello from Harbor-1.');
      expect(postedChatBodies.last['target_type'], 'session');
      expect(postedChatBodies.last['harness'], 'agy');
      expect(postedChatBodies.last['session_id'], 'chat-harbor-1');
      expect(postedChatBodies.last['async'], isTrue);

      // Stream drops early -> falls back to GET /api/chat/job/<id>
      streamShouldDropEarly = true;
      final polled = await client.sendSessionChat(
        message: 'Start fresh',
        sessionId: '',
        harness: 'agy',
      );
      expect(polled.replyText, 'Polled fallback reply.');
      expect(polled.sessionId, 'chat-created-7');
      expect(seenRequests, contains('GET /api/chat/job/job-harbor-42'));

      // Error inside done payload throws CanopyApiException with server reply_text
      streamShouldDropEarly = false;
      jobShouldError = true;
      await expectLater(
        client.sendSessionChat(
          message: 'Ambiguous turn',
          sessionId: 'chat-harbor-1',
        ),
        throwsA(
          isA<CanopyApiException>().having(
            (e) => e.message,
            'message',
            contains('Did not start a second agy process'),
          ),
        ),
      );
    });
  });
}
