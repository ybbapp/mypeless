package dev.mygo

import android.Manifest
import android.content.Context
import android.content.pm.PackageManager
import android.inputmethodservice.InputMethodService
import android.media.AudioFormat
import android.media.AudioRecord
import android.media.MediaRecorder
import android.net.Uri
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.text.InputType
import android.view.Gravity
import android.view.View
import android.view.inputmethod.EditorInfo
import android.view.inputmethod.InputMethodManager
import android.widget.Button
import android.widget.LinearLayout
import android.widget.TextView
import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.net.HttpURLConnection
import java.net.Proxy
import java.net.URL
import java.util.concurrent.atomic.AtomicBoolean

internal fun readIMEConfig(context: Context): JSONObject? = context
    .getSharedPreferences("mypeless_ime_config", Context.MODE_PRIVATE)
    .getString("config", null)?.let { JSONObject(it) }

class MypelessIME : InputMethodService() {
    private val main = Handler(Looper.getMainLooper())
    private lateinit var status: TextView
    private lateinit var voice: Button
    @Volatile private var generation = 0
    private var recording: AtomicBoolean? = null
    private var busy = false

    override fun onCreateInputView(): View {
        val panel = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL }
        status = TextView(this).apply { gravity = Gravity.CENTER; maxLines = 2 }
        panel.addView(status)
        voice = Button(this).apply {
            text = "点击语音输入 (Mac 算力)"
            setOnClickListener {
                val active = recording
                if (active == null) submit(true) else {
                    active.set(false)
                    text = "处理中…"
                }
            }
        }
        panel.addView(voice)
        val row = LinearLayout(this)
        fun key(label: String, weight: Float = 1f, action: () -> Unit) {
            val button = Button(this).apply { text = label; setOnClickListener { action() } }
            row.addView(button, LinearLayout.LayoutParams(0, -2, weight))
        }
        key("AI 润色", 1.6f) { submit(false) }
        key("退格") { sendDownUpKeyEvents(android.view.KeyEvent.KEYCODE_DEL) }
        key("换行") { currentInputConnection?.commitText("\n", 1) }
        key("切换") {
            if (Build.VERSION.SDK_INT < 28 || !switchToNextInputMethod(false)) {
                getSystemService(InputMethodManager::class.java)?.showInputMethodPicker()
            }
        }
        panel.addView(row)
        return panel
    }

    override fun onStartInputView(info: EditorInfo, restarting: Boolean) {
        super.onStartInputView(info, restarting)
        reset()
        status.text = readIMEConfig(this)?.optString("hostName") ?: "请在 Mypeless 设置中选择 Mac"
    }

    override fun onFinishInputView(finishingInput: Boolean) {
        reset()
        super.onFinishInputView(finishingInput)
    }

    private fun reset() {
        generation++
        recording?.set(false)
        recording = null
        busy = false
        if (::voice.isInitialized) voice.text = "点击语音输入 (Mac 算力)"
    }

    private fun submit(dictate: Boolean) {
        if (busy) return
        val config = readIMEConfig(this) ?: return
        val connection = currentInputConnection ?: return
        val editor = currentInputEditorInfo ?: return
        val kind = editor.inputType and (InputType.TYPE_MASK_CLASS or InputType.TYPE_MASK_VARIATION)
        if (kind in listOf(InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_PASSWORD,
                InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_VISIBLE_PASSWORD,
                InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_WEB_PASSWORD,
                InputType.TYPE_CLASS_NUMBER or InputType.TYPE_NUMBER_VARIATION_PASSWORD)) {
            status.text = "密码框不支持远程输入"
            return
        }
        val before = connection.getTextBeforeCursor(2048, 0)?.toString().orEmpty()
        if (!connection.getSelectedText(0).isNullOrEmpty() || (!dictate && before.isBlank())) {
            status.text = "请取消选区并将光标移到文字末尾"
            return
        }
        if (dictate && checkSelfPermission(Manifest.permission.RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED) {
            status.text = "请先在系统设置中允许 Mypeless 使用麦克风"
            return
        }
        val active = if (dictate) AtomicBoolean(true) else null
        recording = active
        busy = true
        val ticket = generation
        status.text = config.getString("hostName") + if (dictate) " · 录音中" else " · 润色中"
        if (dictate) voice.text = "停止并上屏"
        Thread {
            val result = runCatching {
                val audio = active?.let { capture(it) }
                if (ticket != generation) return@Thread
                request(config, editor.packageName.orEmpty(), before, audio)
            }.getOrNull()
            main.post {
                if (ticket != generation) return@post
                reset()
                if (result.isNullOrBlank()) {
                    status.text = "处理失败，请检查麦克风或 Mac 连接"
                } else if (connection !== currentInputConnection || !connection.getSelectedText(0).isNullOrEmpty() ||
                    connection.getTextBeforeCursor(2048, 0)?.toString().orEmpty() != before) {
                    status.text = "光标或文字已改变，未替换"
                } else {
                    connection.beginBatchEdit()
                    try {
                        val ready = dictate || connection.deleteSurroundingText(before.length, 0)
                        val ok = ready && connection.commitText(result, 1)
                        if (!ok && ready && !dictate) connection.commitText(before, 1)
                        status.text = if (ok) config.getString("hostName") else "当前应用不支持替换"
                    } finally { connection.endBatchEdit() }
                }
            }
        }.start()
    }

    private fun capture(active: AtomicBoolean): ByteArray {
        val mono = AudioFormat.CHANNEL_IN_MONO
        val pcm = AudioFormat.ENCODING_PCM_16BIT
        val buffer = ByteArray(3200)
        val recorder = AudioRecord(MediaRecorder.AudioSource.MIC, 16000, mono, pcm,
            maxOf(6400, AudioRecord.getMinBufferSize(16000, mono, pcm)))
        try {
            recorder.startRecording()
            check(recorder.recordingState == AudioRecord.RECORDSTATE_RECORDING)
            val bytes = ByteArrayOutputStream()
            while (active.get() && bytes.size() < 60 * 32000) {
                val count = recorder.read(buffer, 0, buffer.size)
                check(count > 0)
                bytes.write(buffer, 0, count)
            }
            check(bytes.size() > 0)
            return bytes.toByteArray()
        } finally { recorder.release() }
    }

    private fun request(config: JSONObject, app: String, before: String, audio: ByteArray?): String {
        val device = mypelessDeviceName(this)
        val endpoint = if (audio == null) "polish" else
            "dictate?format=pcm16&scene=auto&appName=${Uri.encode(app)}&deviceName=${Uri.encode(device)}"
        val url = URL("http", config.getString("ip"), config.getInt("computePort"), "/api/compute/$endpoint")
        val http = url.openConnection(Proxy.NO_PROXY) as HttpURLConnection
        try {
            http.instanceFollowRedirects = false
            http.connectTimeout = 5000
            http.readTimeout = 45000
            http.requestMethod = "POST"
            http.doOutput = true
            http.setRequestProperty("Authorization", "Bearer " + config.getString("computeToken"))
            http.setRequestProperty("X-Mypeless-Device-ID", config.getString("deviceID"))
            http.setRequestProperty("Content-Type", if (audio == null) "application/json" else "application/octet-stream")
            val body = audio ?: JSONObject().put("text", before).put("scene", "auto").put("appName", app)
                .put("deviceName", device).toString().toByteArray()
            http.outputStream.use { it.write(body) }
            check(http.responseCode == 200)
            val response = JSONObject(http.inputStream.bufferedReader().use { it.readText() })
            check(response.getBoolean("ok"))
            return response.getString("finalText")
        } finally { http.disconnect() }
    }
}
