package dev.opendaisugi.canopy_app

import android.app.Activity
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.provider.OpenableColumns
import android.speech.RecognizerIntent
import android.speech.tts.TextToSpeech
import android.util.Base64
import io.flutter.embedding.android.FlutterActivity
import io.flutter.embedding.engine.FlutterEngine
import io.flutter.plugin.common.MethodChannel
import java.io.ByteArrayOutputStream
import java.util.Locale

class MainActivity : FlutterActivity(), TextToSpeech.OnInitListener {
    companion object {
        private const val CHANNEL = "dev.opendaisugi.canopy/platform"
        private const val PREFS_NAME = "canopy_app_prefs"
        private const val REQ_PICK_IMAGE = 4101
        private const val REQ_VOICE_INPUT = 4102
        private const val MAX_ATTACHMENT_BYTES = 6 * 1024 * 1024 // 6 MB cap
    }

    private var methodChannel: MethodChannel? = null
    private var tts: TextToSpeech? = null
    private var ttsReady: Boolean = false
    private var pendingVoiceResult: MethodChannel.Result? = null
    private var pendingPickResult: MethodChannel.Result? = null
    private var pendingSharePayload: Map<String, Any?>? = null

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
        tts?.stop()
        tts?.shutdown()
        tts = null
        super.onDestroy()
    }

    override fun configureFlutterEngine(flutterEngine: FlutterEngine) {
        super.configureFlutterEngine(flutterEngine)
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
                    tts?.stop()
                    result.success(true)
                }
                "startVoiceInput" -> {
                    if (pendingVoiceResult != null) {
                        result.error("BUSY", "Voice input already active", null)
                        return@setMethodCallHandler
                    }
                    val prompt = call.argument<String>("prompt") ?: "Speak to Canopy"
                    val speechIntent = Intent(RecognizerIntent.ACTION_RECOGNIZE_SPEECH).apply {
                        putExtra(
                            RecognizerIntent.EXTRA_LANGUAGE_MODEL,
                            RecognizerIntent.LANGUAGE_MODEL_FREE_FORM
                        )
                        putExtra(RecognizerIntent.EXTRA_LANGUAGE, Locale.getDefault())
                        putExtra(RecognizerIntent.EXTRA_PROMPT, prompt)
                    }
                    try {
                        pendingVoiceResult = result
                        @Suppress("DEPRECATION")
                        startActivityForResult(speechIntent, REQ_VOICE_INPUT)
                    } catch (e: Exception) {
                        pendingVoiceResult = null
                        result.error("UNAVAILABLE", "Speech recognition unavailable on device", e.message)
                    }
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

    @Suppress("DEPRECATION")
    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        super.onActivityResult(requestCode, resultCode, data)
        if (requestCode == REQ_VOICE_INPUT) {
            val cb = pendingVoiceResult
            pendingVoiceResult = null
            if (cb != null) {
                if (resultCode == Activity.RESULT_OK && data != null) {
                    val matches = data.getStringArrayListExtra(RecognizerIntent.EXTRA_RESULTS)
                    cb.success(matches?.firstOrNull() ?: "")
                } else {
                    cb.success("")
                }
            }
        } else if (requestCode == REQ_PICK_IMAGE) {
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
