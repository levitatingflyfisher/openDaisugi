import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';

import '../models/canopy_models.dart';

/// Injectable platform bridge so Android MethodChannels, Linux desktop utilities,
/// and deterministic widget tests share one narrow interface.
abstract class CanopyPlatformBridge {
  Future<bool> speak(String text);
  Future<void> stopSpeaking();
  Future<String?> startVoiceInput({String prompt = 'Speak to Canopy'});
  Future<SharePayload?> readClipboardImage();
  Future<MediaAttachment?> pickGalleryImage();
  Future<SharePayload?> getInitialShare();
  Stream<SharePayload> get shareStream;
  Future<bool> openUrl(String url);
  Future<ConnectionConfig> loadConfig();
  Future<void> saveConfig(ConnectionConfig config);
  void dispose();
}

class NativeCanopyPlatformBridge implements CanopyPlatformBridge {
  NativeCanopyPlatformBridge() {
    if (!kIsWeb && Platform.isAndroid) {
      _channel.setMethodCallHandler(_handleNativeCall);
    }
  }

  static const MethodChannel _channel =
      MethodChannel('dev.opendaisugi.canopy/platform');

  final StreamController<SharePayload> _shareController =
      StreamController<SharePayload>.broadcast();
  Process? _linuxTtsProcess;

  Future<dynamic> _handleNativeCall(MethodCall call) async {
    if (call.method == 'onShareReceived' && call.arguments is Map) {
      final payload = _parseShareMap(Map<String, dynamic>.from(call.arguments as Map));
      if (!payload.isEmpty) {
        _shareController.add(payload);
      }
    }
    return null;
  }

  SharePayload _parseShareMap(Map<String, dynamic> map) {
    final b64 = map['data_b64']?.toString();
    MediaAttachment? att;
    if (b64 != null && b64.isNotEmpty) {
      att = MediaAttachment(
        id: 'att_${DateTime.now().millisecondsSinceEpoch}',
        mimeType: (map['mime_type'] ?? 'image/png').toString(),
        filename: (map['filename'] ?? 'shared.png').toString(),
        sizeBytes: (map['size_bytes'] is num)
            ? (map['size_bytes'] as num).toInt()
            : (b64.length * 3) ~/ 4,
        dataB64: b64,
      );
    }
    return SharePayload(
      attachment: att,
      text: map['text']?.toString(),
    );
  }

  @override
  Stream<SharePayload> get shareStream => _shareController.stream;

  @override
  Future<bool> speak(String text) async {
    final clean = text.trim();
    if (clean.isEmpty) return false;
    if (!kIsWeb && Platform.isAndroid) {
      try {
        final ok = await _channel.invokeMethod<bool>('speak', {'text': clean});
        return ok ?? false;
      } catch (_) {
        return false;
      }
    }
    if (!kIsWeb && Platform.isLinux) {
      await stopSpeaking();
      for (final bin in ['spd-say', 'espeak-ng', 'espeak']) {
        try {
          _linuxTtsProcess = await Process.start(bin, [clean]);
          return true;
        } catch (_) {
          continue;
        }
      }
    }
    return false;
  }

  @override
  Future<void> stopSpeaking() async {
    if (!kIsWeb && Platform.isAndroid) {
      try {
        await _channel.invokeMethod<bool>('stopSpeaking');
      } catch (_) {}
      return;
    }
    _linuxTtsProcess?.kill();
    _linuxTtsProcess = null;
  }

  @override
  Future<String?> startVoiceInput({String prompt = 'Speak to Canopy'}) async {
    if (!kIsWeb && Platform.isAndroid) {
      try {
        final text = await _channel.invokeMethod<String>(
          'startVoiceInput',
          {'prompt': prompt},
        );
        return text;
      } catch (_) {
        return null;
      }
    }
    return null;
  }

  @override
  Future<SharePayload?> readClipboardImage() async {
    if (!kIsWeb && Platform.isAndroid) {
      try {
        final res = await _channel.invokeMethod<dynamic>('readClipboardImage');
        if (res is Map) {
          final payload = _parseShareMap(Map<String, dynamic>.from(res));
          return payload.isEmpty ? null : payload;
        }
      } catch (_) {}
      return null;
    }
    if (!kIsWeb && Platform.isLinux) {
      final png = await _readLinuxClipboardPng();
      if (png != null && png.isNotEmpty) {
        return SharePayload(
          attachment: MediaAttachment(
            id: 'att_${DateTime.now().millisecondsSinceEpoch}',
            mimeType: 'image/png',
            filename: 'clipboard.png',
            sizeBytes: png.length,
            dataB64: base64Encode(png),
          ),
        );
      }
    }
    final textData = await Clipboard.getData(Clipboard.kTextPlain);
    final text = textData?.text?.trim();
    if (text != null && text.isNotEmpty) {
      return SharePayload(text: text);
    }
    return null;
  }

  Future<List<int>?> _readLinuxClipboardPng() async {
    try {
      final r = await Process.run(
        'wl-paste',
        ['--no-newline', '--type', 'image/png'],
        stdoutEncoding: null,
      );
      if (r.exitCode == 0 && r.stdout is List<int> && (r.stdout as List<int>).isNotEmpty) {
        return r.stdout as List<int>;
      }
    } catch (_) {}
    try {
      final r = await Process.run(
        'xclip',
        ['-selection', 'clipboard', '-t', 'image/png', '-o'],
        stdoutEncoding: null,
      );
      if (r.exitCode == 0 && r.stdout is List<int> && (r.stdout as List<int>).isNotEmpty) {
        return r.stdout as List<int>;
      }
    } catch (_) {}
    return null;
  }

  @override
  Future<MediaAttachment?> pickGalleryImage() async {
    if (!kIsWeb && Platform.isAndroid) {
      try {
        final res = await _channel.invokeMethod<dynamic>('pickGalleryImage');
        if (res is Map) {
          final payload = _parseShareMap(Map<String, dynamic>.from(res));
          return payload.attachment;
        }
      } catch (_) {}
      return null;
    }
    return null;
  }

  @override
  Future<SharePayload?> getInitialShare() async {
    if (!kIsWeb && Platform.isAndroid) {
      try {
        final res = await _channel.invokeMethod<dynamic>('getInitialShare');
        if (res is Map) {
          final payload = _parseShareMap(Map<String, dynamic>.from(res));
          return payload.isEmpty ? null : payload;
        }
      } catch (_) {}
    }
    return null;
  }

  @override
  Future<bool> openUrl(String url) async {
    if (!kIsWeb && Platform.isAndroid) {
      try {
        final ok = await _channel.invokeMethod<bool>('openUrl', {'url': url});
        return ok ?? false;
      } catch (_) {
        return false;
      }
    }
    if (!kIsWeb && Platform.isLinux) {
      try {
        await Process.start('xdg-open', [url]);
        return true;
      } catch (_) {
        return false;
      }
    }
    return false;
  }

  File _linuxConfigFile() {
    final xdg = Platform.environment['XDG_CONFIG_HOME'];
    final home = Platform.environment['HOME'] ?? '/tmp';
    final dir = (xdg != null && xdg.isNotEmpty) ? xdg : '$home/.config';
    return File('$dir/opendaisugi/canopy-app.json');
  }

  @override
  Future<ConnectionConfig> loadConfig() async {
    if (!kIsWeb && Platform.isAndroid) {
      try {
        final res = await _channel.invokeMethod<dynamic>('loadSettings');
        if (res is Map && res.isNotEmpty) {
          return ConnectionConfig.fromMap(Map<String, dynamic>.from(res));
        }
      } catch (_) {}
      return const ConnectionConfig();
    }
    if (!kIsWeb && Platform.isLinux) {
      var config = const ConnectionConfig();
      try {
        final file = _linuxConfigFile();
        if (await file.exists()) {
          final raw = jsonDecode(await file.readAsString());
          if (raw is Map) {
            config = ConnectionConfig.fromMap(Map<String, dynamic>.from(raw));
          }
        }
      } catch (_) {}
      return config.withEnvironment(Platform.environment);
    }
    return const ConnectionConfig();
  }

  @override
  Future<void> saveConfig(ConnectionConfig config) async {
    if (!kIsWeb && Platform.isAndroid) {
      try {
        await _channel.invokeMethod<bool>('saveSettings', config.toMap());
      } catch (_) {}
      return;
    }
    if (!kIsWeb && Platform.isLinux) {
      try {
        final file = _linuxConfigFile();
        await file.parent.create(recursive: true);
        await file.writeAsString(jsonEncode(config.toMap()));
      } catch (_) {}
    }
  }

  @override
  void dispose() {
    _linuxTtsProcess?.kill();
    _shareController.close();
  }
}
