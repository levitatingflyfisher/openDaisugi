package dev.opendaisugi.canopy_app

import android.Manifest
import android.app.Activity
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.media.AudioAttributes
import android.media.AudioFocusRequest
import android.media.AudioFormat
import android.media.AudioManager
import android.media.AudioRecord
import android.media.AudioTrack
import android.media.MediaRecorder
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.provider.OpenableColumns
import android.speech.tts.TextToSpeech
import android.util.Base64
import android.view.MotionEvent
import android.view.View
import android.webkit.JavascriptInterface
import android.webkit.WebChromeClient
import android.webkit.WebSettings
import android.webkit.WebView
import android.webkit.WebViewClient
import org.json.JSONObject
import io.flutter.embedding.android.FlutterActivity
import io.flutter.embedding.engine.FlutterEngine
import io.flutter.plugin.common.MethodChannel
import io.flutter.plugin.common.StandardMessageCodec
import io.flutter.plugin.platform.PlatformView
import io.flutter.plugin.platform.PlatformViewFactory
import java.io.ByteArrayOutputStream
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.util.Locale
import java.util.concurrent.LinkedBlockingQueue
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import kotlin.math.min
import kotlin.math.sqrt

class MainActivity : FlutterActivity(), TextToSpeech.OnInitListener {
    companion object {
        private const val CHANNEL = "dev.opendaisugi.canopy/platform"
        private const val PREFS_NAME = "canopy_app_prefs"
        private const val REQ_PICK_IMAGE = 4101
        private const val REQ_AUDIO_PERMISSION = 4103
        private const val MAX_ATTACHMENT_BYTES = 6 * 1024 * 1024 // 6 MB cap
        private const val REC_SAMPLE_RATE = 16000
    }

    private val mainHandler = Handler(Looper.getMainLooper())
    private var methodChannel: MethodChannel? = null
    @Volatile private var activeFloorWebView: WebView? = null
    private var tts: TextToSpeech? = null
    private var ttsReady: Boolean = false
    private var pendingPickResult: MethodChannel.Result? = null
    private var pendingSharePayload: Map<String, Any?>? = null
    private var pendingPermCallback: ((Boolean) -> Unit)? = null

    // Native in-app PCM16 WAV recorder (replaces ACTION_RECOGNIZE_SPEECH so third-party apps never open).
    private val recordingActive = AtomicBoolean(false)
    private val recordingCancelled = AtomicBoolean(false)
    private val recordingDelivered = AtomicBoolean(false)
    @Volatile private var recorderThread: Thread? = null
    @Volatile private var activeAudioRecord: AudioRecord? = null
    private val recordingDoneLock = Object()
    @Volatile private var lastRecordedWav: ByteArray? = null

    // Native gapless AudioTrack player for streamed Chatterbox 500M WAV chunks (Bluetooth/car friendly).
    private val playbackGen = AtomicInteger(0)
    private val playbackQueue = LinkedBlockingQueue<AudioQueueItem>()
    @Volatile private var playbackThread: Thread? = null
    @Volatile private var activeAudioTrack: AudioTrack? = null
    private var audioFocusRequest: AudioFocusRequest? = null

    private data class AudioQueueItem(
        val gen: Int,
        val pcm: ByteArray?,
        val sampleRate: Int,
        val isEnd: Boolean,
    )

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        tts = TextToSpeech(applicationContext, this)
        pendingSharePayload = extractShareIntent(intent)
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        val payload = extractShareIntent(intent)
        if (payload != null) {
            if (methodChannel != null) {
                methodChannel?.invokeMethod("onShareReceived", payload)
            } else {
                pendingSharePayload = payload
            }
        }
    }

    override fun onInit(status: Int) {
        if (status == TextToSpeech.SUCCESS) {
            tts?.language = Locale.US
            ttsReady = true
        }
    }

    override fun onDestroy() {
        cancelRecordingInternal()
        stopAudioPlaybackInternal()
        tts?.stop()
        tts?.shutdown()
        tts = null
        super.onDestroy()
    }

    override fun configureFlutterEngine(flutterEngine: FlutterEngine) {
        super.configureFlutterEngine(flutterEngine)
        flutterEngine.platformViewsController.registry.registerViewFactory(
            "dev.opendaisugi.canopy/floor_webview",
            CanopyFloorWebViewFactory(
                onAttach = { wv -> activeFloorWebView = wv },
                onDetach = { wv -> if (activeFloorWebView === wv) activeFloorWebView = null },
                onBuildingSelected = { repoId ->
                    mainHandler.post {
                        methodChannel?.invokeMethod("onBuildingSelected", repoId)
                    }
                }
            )
        )
        val channel = MethodChannel(flutterEngine.dartExecutor.binaryMessenger, CHANNEL)
        methodChannel = channel
        channel.setMethodCallHandler { call, result ->
            when (call.method) {
                "speak" -> {
                    val text = call.argument<String>("text") ?: ""
                    if (ttsReady && text.isNotBlank()) {
                        tts?.speak(text, TextToSpeech.QUEUE_FLUSH, null, "canopy_tts")
                        result.success(true)
                    } else {
                        result.success(false)
                    }
                }
                "stopSpeaking" -> {
                    stopAudioPlaybackInternal()
                    tts?.stop()
                    result.success(true)
                }
                "playWavChunk" -> {
                    val wavB64 = call.argument<String>("wav_b64") ?: ""
                    val reset = call.argument<Boolean>("reset") ?: false
                    if (wavB64.isBlank()) {
                        result.success(false)
                    } else {
                        try {
                            val wavBytes = Base64.decode(wavB64, Base64.DEFAULT)
                            enqueueWavChunk(wavBytes, reset)
                            result.success(true)
                        } catch (e: Exception) {
                            result.error("AUDIO_PLAY_ERROR", e.message, null)
                        }
                    }
                }
                "finishAudioStream" -> {
                    val gen = playbackGen.get()
                    playbackQueue.offer(AudioQueueItem(gen, null, 24000, true))
                    result.success(true)
                }
                "stopAudioPlayback" -> {
                    stopAudioPlaybackInternal()
                    result.success(true)
                }
                "ensureRecordPermission" -> {
                    ensureRecordPermission { granted ->
                        result.success(granted)
                    }
                }
                "startAudioRecording" -> {
                    val autoStop = call.argument<Boolean>("auto_stop_on_silence") ?: true
                    val silenceMs = call.argument<Int>("silence_ms") ?: 1400
                    val maxMs = call.argument<Int>("max_ms") ?: 30000
                    ensureRecordPermission { granted ->
                        if (!granted) {
                            result.error(
                                "PERMISSION_DENIED",
                                "Microphone permission (RECORD_AUDIO) is required for voice capture.",
                                null
                            )
                        } else {
                            // Barge-in: immediately stop any ongoing audio playback when mic opens.
                            stopAudioPlaybackInternal()
                            tts?.stop()
                            val started = startNativeRecording(autoStop, silenceMs, maxMs)
                            result.success(started)
                        }
                    }
                }
                "stopAudioRecording" -> {
                    val wav = stopNativeRecordingAndWait()
                    if (wav != null && wav.size > 44) {
                        result.success(Base64.encodeToString(wav, Base64.NO_WRAP))
                    } else {
                        result.success(null)
                    }
                }
                "cancelAudioRecording" -> {
                    cancelRecordingInternal()
                    result.success(true)
                }
                "focusWebViewRepo" -> {
                    val repo = call.argument<String>("repo") ?: ""
                    val wv = activeFloorWebView
                    if (wv != null) {
                        val jsArg = JSONObject.quote(repo)
                        mainHandler.post {
                            wv.evaluateJavascript(
                                "window.canopyFocusRepo && window.canopyFocusRepo($jsArg);",
                                null
                            )
                        }
                        result.success(true)
                    } else {
                        result.success(false)
                    }
                }
                "startVoiceInput" -> {
                    // Never invoke ACTION_RECOGNIZE_SPEECH (avoids opening third-party Transcriptor).
                    // Dart controller uses startAudioRecording -> Parakeet TDT -> Wispr cleanup directly.
                    result.success(null)
                }
                "readClipboardImage" -> {
                    try {
                        result.success(readClipboardAttachment())
                    } catch (e: Exception) {
                        result.error("CLIPBOARD_ERROR", e.message, null)
                    }
                }
                "pickGalleryImage" -> {
                    if (pendingPickResult != null) {
                        result.error("BUSY", "Gallery picker already open", null)
                        return@setMethodCallHandler
                    }
                    val pickIntent = Intent(Intent.ACTION_GET_CONTENT).apply {
                        type = "image/*"
                        addCategory(Intent.CATEGORY_OPENABLE)
                    }
                    try {
                        pendingPickResult = result
                        @Suppress("DEPRECATION")
                        startActivityForResult(
                            Intent.createChooser(pickIntent, "Attach image to Canopy"),
                            REQ_PICK_IMAGE
                        )
                    } catch (e: Exception) {
                        pendingPickResult = null
                        result.error("PICK_ERROR", e.message, null)
                    }
                }
                "getInitialShare" -> {
                    val payload = pendingSharePayload
                    pendingSharePayload = null
                    result.success(payload)
                }
                "openUrl" -> {
                    val url = call.argument<String>("url") ?: ""
                    if (url.startsWith("http://") || url.startsWith("https://")) {
                        try {
                            val viewIntent = Intent(Intent.ACTION_VIEW, Uri.parse(url))
                            startActivity(viewIntent)
                            result.success(true)
                        } catch (e: Exception) {
                            result.success(false)
                        }
                    } else {
                        result.success(false)
                    }
                }
                "loadSettings" -> {
                    val prefs = getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
                    val map = HashMap<String, Any?>()
                    for ((k, v) in prefs.all) {
                        map[k] = v
                    }
                    result.success(map)
                }
                "saveSettings" -> {
                    val prefs = getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
                    val editor = prefs.edit()
                    val args = call.arguments as? Map<*, *>
                    args?.forEach { (k, v) ->
                        val key = k as? String ?: return@forEach
                        when (v) {
                            is String -> editor.putString(key, v)
                            is Boolean -> editor.putBoolean(key, v)
                            is Int -> editor.putInt(key, v)
                            null -> editor.remove(key)
                        }
                    }
                    editor.apply()
                    result.success(true)
                }
                else -> result.notImplemented()
            }
        }
    }

    private fun ensureRecordPermission(callback: (Boolean) -> Unit) {
        if (checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED) {
            callback(true)
            return
        }
        pendingPermCallback = callback
        requestPermissions(arrayOf(Manifest.permission.RECORD_AUDIO), REQ_AUDIO_PERMISSION)
    }

    override fun onRequestPermissionsResult(
        requestCode: Int,
        permissions: Array<out String>,
        grantResults: IntArray,
    ) {
        super.onRequestPermissionsResult(requestCode, permissions, grantResults)
        if (requestCode == REQ_AUDIO_PERMISSION) {
            val cb = pendingPermCallback
            pendingPermCallback = null
            val granted = grantResults.isNotEmpty() && grantResults[0] == PackageManager.PERMISSION_GRANTED
            cb?.invoke(granted)
        }
    }

    private fun startNativeRecording(autoStop: Boolean, silenceMs: Int, maxMs: Int): Boolean {
        if (recordingActive.get()) return true
        val minBuf = AudioRecord.getMinBufferSize(
            REC_SAMPLE_RATE,
            AudioFormat.CHANNEL_IN_MONO,
            AudioFormat.ENCODING_PCM_16BIT
        )
        if (minBuf <= 0) return false
        val bufSize = maxOf(minBuf * 2, REC_SAMPLE_RATE * 2 / 4)
        val recorder = try {
            AudioRecord(
                MediaRecorder.AudioSource.VOICE_RECOGNITION,
                REC_SAMPLE_RATE,
                AudioFormat.CHANNEL_IN_MONO,
                AudioFormat.ENCODING_PCM_16BIT,
                bufSize
            )
        } catch (_: SecurityException) {
            return false
        } catch (_: Exception) {
            return false
        }
        if (recorder.state != AudioRecord.STATE_INITIALIZED) {
            recorder.release()
            return false
        }

        lastRecordedWav = null
        recordingCancelled.set(false)
        recordingDelivered.set(false)
        recordingActive.set(true)
        activeAudioRecord = recorder

        val thread = Thread({
            val pcmOut = ByteArrayOutputStream()
            val frameBuf = ShortArray(REC_SAMPLE_RATE / 20) // 50 ms frames
            val byteBuf = ByteArray(frameBuf.size * 2)
            val startedAt = System.currentTimeMillis()
            var speechHeard = false
            var speechMs = 0L
            var silentRunMs = 0L
            var lastLevelSent = 0L
            var lastPartialSent = startedAt
            var lastPartialBytes = 0

            try {
                recorder.startRecording()
                while (recordingActive.get()) {
                    val read = recorder.read(frameBuf, 0, frameBuf.size)
                    if (read <= 0) continue

                    var sumSq = 0.0
                    for (i in 0 until read) {
                        val s = frameBuf[i].toInt()
                        sumSq += (s * s).toDouble()
                        byteBuf[i * 2] = (s and 0xFF).toByte()
                        byteBuf[i * 2 + 1] = ((s shr 8) and 0xFF).toByte()
                    }
                    pcmOut.write(byteBuf, 0, read * 2)

                    val rms = sqrt(sumSq / read.toDouble()) / 32768.0
                    val frameMs = (read * 1000L) / REC_SAMPLE_RATE
                    val now = System.currentTimeMillis()

                    if (now - lastLevelSent >= 70L) {
                        lastLevelSent = now
                        val normLevel = min(1.0, rms * 6.5)
                        mainHandler.post {
                            methodChannel?.invokeMethod("onVoiceLevel", normLevel)
                        }
                    }

                    if (rms > 0.022) {
                        speechHeard = true
                        speechMs += frameMs
                        silentRunMs = 0L
                    } else if (speechHeard) {
                        silentRunMs += frameMs
                    }

                    // Stream ~1.0s partial WAV snapshots for live inline captions
                    if (speechHeard && now - lastPartialSent >= 1000L && pcmOut.size() - lastPartialBytes >= 8000) {
                        lastPartialSent = now
                        lastPartialBytes = pcmOut.size()
                        val partialWav = wrapPcm16AsWav(pcmOut.toByteArray(), REC_SAMPLE_RATE)
                        val partialB64 = Base64.encodeToString(partialWav, Base64.NO_WRAP)
                        mainHandler.post {
                            methodChannel?.invokeMethod("onPartialAudio", partialB64)
                        }
                    }

                    val elapsed = now - startedAt
                    if (elapsed >= maxMs) {
                        recordingActive.set(false)
                        break
                    }
                    if (autoStop && speechHeard && speechMs >= 320L && silentRunMs >= silenceMs.toLong()) {
                        recordingActive.set(false)
                        break
                    }
                }
            } catch (_: Exception) {
            } finally {
                try {
                    recorder.stop()
                } catch (_: Exception) {}
                try {
                    recorder.release()
                } catch (_: Exception) {}
                activeAudioRecord = null
                recordingActive.set(false)

                val wavBytes = if (!recordingCancelled.get() && pcmOut.size() > 640) {
                    wrapPcm16AsWav(pcmOut.toByteArray(), REC_SAMPLE_RATE)
                } else {
                    null
                }
                synchronized(recordingDoneLock) {
                    lastRecordedWav = wavBytes
                    recordingDoneLock.notifyAll()
                }
                if (!recordingCancelled.get() && recordingDelivered.compareAndSet(false, true)) {
                    val b64 = wavBytes?.let { Base64.encodeToString(it, Base64.NO_WRAP) }
                    mainHandler.post {
                        methodChannel?.invokeMethod("onRecordingComplete", b64)
                    }
                }
            }
        }, "canopy-audio-record")
        recorderThread = thread
        thread.start()
        return true
    }

    private fun stopNativeRecordingAndWait(): ByteArray? {
        recordingDelivered.set(true)
        if (!recordingActive.get()) {
            return lastRecordedWav
        }
        recordingActive.set(false)
        try {
            recorderThread?.join(2500)
        } catch (_: InterruptedException) {}
        return lastRecordedWav
    }

    private fun cancelRecordingInternal() {
        recordingCancelled.set(true)
        recordingActive.set(false)
        try {
            activeAudioRecord?.stop()
        } catch (_: Exception) {}
        try {
            recorderThread?.join(800)
        } catch (_: InterruptedException) {}
        lastRecordedWav = null
    }

    private fun wrapPcm16AsWav(pcm: ByteArray, sampleRate: Int): ByteArray {
        val totalDataLen = pcm.size + 36
        val byteRate = sampleRate * 2
        val header = ByteBuffer.allocate(44).order(ByteOrder.LITTLE_ENDIAN)
        header.put("RIFF".toByteArray(Charsets.US_ASCII))
        header.putInt(totalDataLen)
        header.put("WAVE".toByteArray(Charsets.US_ASCII))
        header.put("fmt ".toByteArray(Charsets.US_ASCII))
        header.putInt(16) // PCM fmt chunk size
        header.putShort(1) // PCM format
        header.putShort(1) // mono
        header.putInt(sampleRate)
        header.putInt(byteRate)
        header.putShort(2) // block align
        header.putShort(16) // bits per sample
        header.put("data".toByteArray(Charsets.US_ASCII))
        header.putInt(pcm.size)
        val out = ByteArray(44 + pcm.size)
        System.arraycopy(header.array(), 0, out, 0, 44)
        System.arraycopy(pcm, 0, out, 44, pcm.size)
        return out
    }

    private fun parseWavPcm(wav: ByteArray): Pair<Int, ByteArray> {
        if (wav.size < 44) return Pair(24000, ByteArray(0))
        val bb = ByteBuffer.wrap(wav).order(ByteOrder.LITTLE_ENDIAN)
        var sampleRate = 24000
        var pos = 12
        var pcm = ByteArray(0)
        while (pos + 8 <= wav.size) {
            val chunkId = String(wav, pos, 4, Charsets.US_ASCII)
            val chunkSize = bb.getInt(pos + 4)
            val dataStart = pos + 8
            if (chunkSize < 0 || dataStart > wav.size) break
            val safeEnd = min(wav.size, dataStart + chunkSize)
            if (chunkId == "fmt " && safeEnd - dataStart >= 8) {
                sampleRate = bb.getInt(dataStart + 4)
            } else if (chunkId == "data") {
                pcm = wav.copyOfRange(dataStart, safeEnd)
                break
            }
            pos = dataStart + chunkSize + (chunkSize and 1)
        }
        return Pair(if (sampleRate in 8000..48000) sampleRate else 24000, pcm)
    }

    private fun requestSpeechAudioFocus() {
        val am = getSystemService(Context.AUDIO_SERVICE) as? AudioManager ?: return
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            val attrs = AudioAttributes.Builder()
                .setUsage(AudioAttributes.USAGE_ASSISTANT)
                .setContentType(AudioAttributes.CONTENT_TYPE_SPEECH)
                .build()
            val req = AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN_TRANSIENT_MAY_DUCK)
                .setAudioAttributes(attrs)
                .setAcceptsDelayedFocusGain(false)
                .build()
            audioFocusRequest = req
            am.requestAudioFocus(req)
        }
    }

    private fun abandonSpeechAudioFocus() {
        val am = getSystemService(Context.AUDIO_SERVICE) as? AudioManager ?: return
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            audioFocusRequest?.let { am.abandonAudioFocusRequest(it) }
            audioFocusRequest = null
        }
    }

    private fun ensurePlaybackThread() {
        val existing = playbackThread
        if (existing != null && existing.isAlive) return
        val t = Thread({
            var track: AudioTrack? = null
            var trackSr = 0
            var activeGen = -1
            while (!Thread.currentThread().isInterrupted) {
                val item = try {
                    playbackQueue.poll(600, TimeUnit.MILLISECONDS)
                } catch (_: InterruptedException) {
                    break
                } ?: continue

                if (item.gen != playbackGen.get()) continue

                if (item.isEnd) {
                    val curTrack = track
                    if (curTrack != null && item.gen == playbackGen.get()) {
                        try {
                            // Small silent tail so AudioTrack drains the final syllable cleanly over Bluetooth.
                            val pad = ByteArray((trackSr * 2 * 180) / 1000)
                            curTrack.write(pad, 0, pad.size)
                            curTrack.stop()
                            curTrack.release()
                        } catch (_: Exception) {}
                        track = null
                        activeAudioTrack = null
                        trackSr = 0
                    }
                    abandonSpeechAudioFocus()
                    if (item.gen == playbackGen.get()) {
                        mainHandler.post {
                            methodChannel?.invokeMethod("onAudioPlaybackDone", item.gen)
                        }
                    }
                    continue
                }

                val pcm = item.pcm ?: continue
                if (pcm.isEmpty()) continue

                if (track == null || trackSr != item.sampleRate || activeGen != item.gen) {
                    try {
                        track?.stop()
                        track?.release()
                    } catch (_: Exception) {}
                    requestSpeechAudioFocus()
                    val minBuf = AudioTrack.getMinBufferSize(
                        item.sampleRate,
                        AudioFormat.CHANNEL_OUT_MONO,
                        AudioFormat.ENCODING_PCM_16BIT
                    )
                    val bufBytes = maxOf(minBuf * 2, item.sampleRate * 2 / 4)
                    val attrs = AudioAttributes.Builder()
                        .setUsage(AudioAttributes.USAGE_ASSISTANT)
                        .setContentType(AudioAttributes.CONTENT_TYPE_SPEECH)
                        .build()
                    val fmt = AudioFormat.Builder()
                        .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
                        .setSampleRate(item.sampleRate)
                        .setChannelMask(AudioFormat.CHANNEL_OUT_MONO)
                        .build()
                    val newTrack = AudioTrack.Builder()
                        .setAudioAttributes(attrs)
                        .setAudioFormat(fmt)
                        .setBufferSizeInBytes(bufBytes)
                        .setTransferMode(AudioTrack.MODE_STREAM)
                        .build()
                    newTrack.play()
                    track = newTrack
                    activeAudioTrack = newTrack
                    trackSr = item.sampleRate
                    activeGen = item.gen
                }

                // Write in 1600-byte (~33 ms) chunks so barge-in stop responds within <15 ms!
                var offset = 0
                val step = 1600
                while (offset < pcm.size && item.gen == playbackGen.get()) {
                    val n = min(step, pcm.size - offset)
                    val written = try {
                        track?.write(pcm, offset, n) ?: -1
                    } catch (_: Exception) {
                        -1
                    }
                    if (written <= 0) break
                    offset += written
                }
            }
        }, "canopy-audio-play")
        t.isDaemon = true
        playbackThread = t
        t.start()
    }

    private fun enqueueWavChunk(wavBytes: ByteArray, reset: Boolean) {
        if (reset) {
            stopAudioPlaybackInternal()
        }
        val (sr, pcm) = parseWavPcm(wavBytes)
        if (pcm.isEmpty()) return
        ensurePlaybackThread()
        val gen = playbackGen.get()
        playbackQueue.offer(AudioQueueItem(gen, pcm, sr, false))
    }

    private fun stopAudioPlaybackInternal() {
        playbackGen.incrementAndGet()
        playbackQueue.clear()
        val track = activeAudioTrack
        activeAudioTrack = null
        if (track != null) {
            try {
                track.pause()
                track.flush()
                track.stop()
                track.release()
            } catch (_: Exception) {}
        }
        abandonSpeechAudioFocus()
    }

    @Suppress("DEPRECATION")
    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        super.onActivityResult(requestCode, resultCode, data)
        if (requestCode == REQ_PICK_IMAGE) {
            val cb = pendingPickResult
            pendingPickResult = null
            if (cb != null) {
                val uri = if (resultCode == Activity.RESULT_OK) data?.data else null
                if (uri != null) {
                    val encoded = readUriAsBase64(uri)
                    cb.success(encoded)
                } else {
                    cb.success(null)
                }
            }
        }
    }

    private fun readClipboardAttachment(): Map<String, Any?>? {
        val cm = getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager ?: return null
        val clip = cm.primaryClip ?: return null
        if (clip.itemCount <= 0) return null
        val item = clip.getItemAt(0)
        val uri = item.uri
        if (uri != null) {
            return readUriAsBase64(uri)
        }
        val text = item.coerceToText(this)?.toString()
        if (!text.isNullOrBlank()) {
            return mapOf("text" to text)
        }
        return null
    }

    private fun extractShareIntent(intent: Intent?): Map<String, Any?>? {
        if (intent == null || intent.action != Intent.ACTION_SEND) return null
        val type = intent.type ?: return null
        if (type.startsWith("image/")) {
            val uri: Uri? = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                intent.getParcelableExtra(Intent.EXTRA_STREAM, Uri::class.java)
            } else {
                @Suppress("DEPRECATION")
                intent.getParcelableExtra(Intent.EXTRA_STREAM)
            }
            val caption = intent.getStringExtra(Intent.EXTRA_TEXT)
            if (uri != null) {
                val media = readUriAsBase64(uri)?.toMutableMap() ?: return null
                if (!caption.isNullOrBlank()) {
                    media["text"] = caption
                }
                return media
            }
        } else if (type == "text/plain") {
            val text = intent.getStringExtra(Intent.EXTRA_TEXT)
            if (!text.isNullOrBlank()) {
                return mapOf("text" to text)
            }
        }
        return null
    }

    private fun readUriAsBase64(uri: Uri): Map<String, Any?>? {
        val resolver = applicationContext.contentResolver
        val mime = resolver.getType(uri) ?: "image/png"
        var filename = "clipboard.png"
        resolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use { cursor ->
            if (cursor.moveToFirst()) {
                val idx = cursor.getColumnIndex(OpenableColumns.DISPLAY_NAME)
                if (idx >= 0) {
                    val name = cursor.getString(idx)
                    if (!name.isNullOrBlank()) filename = name
                }
            }
        }
        val bytes = resolver.openInputStream(uri)?.use { input ->
            val out = ByteArrayOutputStream()
            val buf = ByteArray(16 * 1024)
            var total = 0
            while (true) {
                val read = input.read(buf)
                if (read <= 0) break
                total += read
                if (total > MAX_ATTACHMENT_BYTES) {
                    return null
                }
                out.write(buf, 0, read)
            }
            out.toByteArray()
        } ?: return null

        val b64 = Base64.encodeToString(bytes, Base64.NO_WRAP)
        return mapOf(
            "mime_type" to mime,
            "filename" to filename,
            "size_bytes" to bytes.size,
            "data_b64" to b64,
        )
    }
}

private class CanopyFloorWebViewFactory(
    private val onAttach: (WebView) -> Unit,
    private val onDetach: (WebView) -> Unit,
    private val onBuildingSelected: (String) -> Unit,
) : PlatformViewFactory(StandardMessageCodec.INSTANCE) {
    override fun create(context: Context, viewId: Int, args: Any?): PlatformView {
        val params = args as? Map<*, *>
        val url = params?.get("url") as? String ?: ""
        return CanopyFloorWebView(context, url, onAttach, onDetach, onBuildingSelected)
    }
}

private class CanopyFloorWebView(
    context: Context,
    initialUrl: String,
    private val onAttach: (WebView) -> Unit,
    private val onDetach: (WebView) -> Unit,
    private val onBuildingSelected: (String) -> Unit,
) : PlatformView {
    private inner class CanopyJsBridge {
        @JavascriptInterface
        fun postMessage(repoId: String?) {
            onBuildingSelected(repoId ?: "")
        }
    }

    private val webView: WebView = WebView(context).apply {
        settings.javaScriptEnabled = true
        settings.domStorageEnabled = true
        settings.useWideViewPort = true
        settings.loadWithOverviewMode = true
        settings.cacheMode = WebSettings.LOAD_DEFAULT
        settings.mediaPlaybackRequiresUserGesture = false
        addJavascriptInterface(CanopyJsBridge(), "CanopyBridge")
        webViewClient = WebViewClient()
        webChromeClient = WebChromeClient()
        setOnTouchListener { v, event ->
            if (event.action == MotionEvent.ACTION_DOWN || event.action == MotionEvent.ACTION_MOVE) {
                v.parent?.requestDisallowInterceptTouchEvent(true)
            }
            false
        }
        onAttach(this)
        if (initialUrl.startsWith("http://") || initialUrl.startsWith("https://")) {
            loadUrl(initialUrl)
        }
    }

    override fun getView(): View = webView

    override fun dispose() {
        onDetach(webView)
        webView.removeJavascriptInterface("CanopyBridge")
        webView.stopLoading()
        webView.destroy()
    }
}
