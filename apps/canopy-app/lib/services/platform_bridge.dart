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

  /// Native in-app PCM16 WAV microphone capture (never launches third-party apps).
  Future<bool> startAudioRecording({
    bool autoStopOnSilence = true,
    int silenceMs = 1400,
    int maxMs = 30000,
  });
  Future<Uint8List?> stopAudioRecording();
  Future<void> cancelAudioRecording();
  Stream<double> get voiceLevelStream;
  Stream<Uint8List> get partialAudioStream;
  Stream<Uint8List?> get recordingCompleteStream;
  Stream<String> get buildingSelectedStream;
  Future<void> focusFloorWebViewRepo(String repoId);

  /// Native gapless PCM/WAV chunk streaming playback (Bluetooth/car-audio friendly).
  Future<bool> playWavChunk(Uint8List wavBytes, {bool reset = false});
  Future<void> finishAudioStream();
  Future<void> stopAudioPlayback();
  Stream<int> get audioPlaybackDoneStream;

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
  final StreamController<double> _voiceLevelController =
      StreamController<double>.broadcast();
  final StreamController<Uint8List> _partialAudioController =
      StreamController<Uint8List>.broadcast();
  final StreamController<Uint8List?> _recordingCompleteController =
      StreamController<Uint8List?>.broadcast();
  final StreamController<String> _buildingSelectedController =
      StreamController<String>.broadcast();
  final StreamController<int> _audioPlaybackDoneController =
      StreamController<int>.broadcast();
  Process? _linuxTtsProcess;

  Future<dynamic> _handleNativeCall(MethodCall call) async {
    switch (call.method) {
      case 'onShareReceived':
        if (call.arguments is Map) {
          final payload =
              _parseShareMap(Map<String, dynamic>.from(call.arguments as Map));
          if (!payload.isEmpty) {
            _shareController.add(payload);
          }
        }
        return null;
      case 'onVoiceLevel':
        if (call.arguments is num) {
          _voiceLevelController.add((call.arguments as num).toDouble());
        }
        return null;
      case 'onPartialAudio':
        final b64 = call.arguments?.toString();
        if (b64 != null && b64.isNotEmpty) {
          try {
            _partialAudioController.add(Uint8List.fromList(base64Decode(b64)));
          } catch (_) {}
        }
        return null;
      case 'onBuildingSelected':
        final repoId = call.arguments?.toString() ?? '';
        _buildingSelectedController.add(repoId);
        return null;
      case 'onRecordingComplete':
        final b64 = call.arguments?.toString();
        if (b64 != null && b64.isNotEmpty) {
          try {
            _recordingCompleteController.add(Uint8List.fromList(base64Decode(b64)));
          } catch (_) {
            _recordingCompleteController.add(null);
          }
        } else {
          _recordingCompleteController.add(null);
        }
        return null;
      case 'onAudioPlaybackDone':
        final gen = (call.arguments is num) ? (call.arguments as num).toInt() : 0;
        _audioPlaybackDoneController.add(gen);
        return null;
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
  Stream<double> get voiceLevelStream => _voiceLevelController.stream;

  @override
  Stream<Uint8List> get partialAudioStream => _partialAudioController.stream;

  @override
  Stream<Uint8List?> get recordingCompleteStream =>
      _recordingCompleteController.stream;

  @override
  Stream<String> get buildingSelectedStream => _buildingSelectedController.stream;

  @override
  Future<void> focusFloorWebViewRepo(String repoId) async {
    if (!kIsWeb && Platform.isAndroid) {
      try {
        await _channel.invokeMethod<bool>('focusWebViewRepo', {'repo': repoId});
      } catch (_) {}
    }
  }

  @override
  Stream<int> get audioPlaybackDoneStream => _audioPlaybackDoneController.stream;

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
    await stopAudioPlayback();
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
  Future<bool> startAudioRecording({
    bool autoStopOnSilence = true,
    int silenceMs = 1400,
    int maxMs = 30000,
  }) async {
    if (!kIsWeb && Platform.isAndroid) {
      final ok = await _channel.invokeMethod<bool>('startAudioRecording', {
        'auto_stop_on_silence': autoStopOnSilence,
        'silence_ms': silenceMs,
        'max_ms': maxMs,
      });
      return ok ?? false;
    }
    return false;
  }

  @override
  Future<Uint8List?> stopAudioRecording() async {
    if (!kIsWeb && Platform.isAndroid) {
      try {
        final b64 = await _channel.invokeMethod<String>('stopAudioRecording');
        if (b64 != null && b64.isNotEmpty) {
          return Uint8List.fromList(base64Decode(b64));
        }
      } catch (_) {}
    }
    return null;
  }

  @override
  Future<void> cancelAudioRecording() async {
    if (!kIsWeb && Platform.isAndroid) {
      try {
        await _channel.invokeMethod<bool>('cancelAudioRecording');
      } catch (_) {}
    }
  }

  @override
  Future<bool> playWavChunk(Uint8List wavBytes, {bool reset = false}) async {
    if (wavBytes.isEmpty) return false;
    if (!kIsWeb && Platform.isAndroid) {
      try {
        final ok = await _channel.invokeMethod<bool>('playWavChunk', {
          'wav_b64': base64Encode(wavBytes),
          'reset': reset,
        });
        return ok ?? false;
      } catch (_) {
        return false;
      }
    }
    return false;
  }

  @override
  Future<void> finishAudioStream() async {
    if (!kIsWeb && Platform.isAndroid) {
      try {
        await _channel.invokeMethod<bool>('finishAudioStream');
      } catch (_) {}
    }
  }

  @override
  Future<void> stopAudioPlayback() async {
    if (!kIsWeb && Platform.isAndroid) {
      try {
        await _channel.invokeMethod<bool>('stopAudioPlayback');
      } catch (_) {}
    }
  }

  @override
  Future<String?> startVoiceInput({String prompt = 'Speak to Canopy'}) async {
    // Deliberately does NOT fire Android RecognizerIntent.ACTION_RECOGNIZE_SPEECH.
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
    _voiceLevelController.close();
    _partialAudioController.close();
    _recordingCompleteController.close();
    _buildingSelectedController.close();
    _audioPlaybackDoneController.close();
  }
}
