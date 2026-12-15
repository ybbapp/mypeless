package dev.mygo

import android.Manifest
import android.content.Intent
import android.media.AudioFormat
import android.media.AudioRecord
import android.media.MediaRecorder
import android.os.Build
import android.util.Base64
import android.view.MotionEvent
import android.view.Window
import android.view.WindowManager
import org.json.JSONObject
import kotlin.math.hypot

class RemoteInput : MyGoPlugin {
    @Volatile private var recorder: AudioRecord? = null
    private var keepAlive = false
    private var askedNotifications = false

    private fun updateService() {
        val context = PluginHost.context
        val intent = Intent(context, KeepAliveService::class.java).putExtra("mic", recorder != null)
        if (keepAlive) context.startForegroundService(intent) else context.stopService(intent)
    }

    override fun call(method: String, args: JSONObject, reply: PluginReply) {
        try {
            when (method) {
                "observe" -> PluginHost.activity?.window?.let { window ->
                    val original = window.callback
                    if (original != null && original !is Observer) window.callback = Observer(original)
                }
                "keepAlive" -> {
                    keepAlive = args.optBoolean("enabled")
                    updateService()
                    if (keepAlive && !askedNotifications && Build.VERSION.SDK_INT >= 33 && PluginHost.activity != null) {
                        askedNotifications = true
                        PluginHost.requestPermissions(arrayOf(Manifest.permission.POST_NOTIFICATIONS)) { }
                    }
                }
                "keepScreenOn" -> PluginHost.activity?.window?.let { window ->
                    val flag = WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON
                    if (args.optBoolean("enabled")) window.addFlags(flag) else window.clearFlags(flag)
                }
                "start" -> {
                    start()
                    if (keepAlive) updateService()
                }
                "stop" -> {
                    stop()
                    if (keepAlive) updateService()
                }
                "setCallMuted" -> Unit
                else -> return reply.failure(PluginFailure("NoMethod"))
            }
            reply.success(null)
        } catch (failure: Exception) {
            if (method == "start") stop()
            reply.failure(PluginFailure(method))
        }
    }

    private class Observer(original: Window.Callback) : Window.Callback by original {
        private val callback = original
        private val density = PluginHost.context.resources.displayMetrics.density
        private var lastX = 0.0
        private var lastY = 0.0
        private var scrolling = false
        private var tracking = false

        override fun dispatchTouchEvent(event: MotionEvent): Boolean {
            if (event.pointerCount != 2) tracking = false
            else {
                val centerX = (event.getX(0) + event.getX(1)) / (2.0 * density)
                val centerY = (event.getY(0) + event.getY(1)) / (2.0 * density)
                val dx = centerX - lastX
                val dy = centerY - lastY
                when (event.actionMasked) {
                    MotionEvent.ACTION_POINTER_DOWN -> {
                        tracking = true
                        scrolling = false
                        lastX = centerX
                        lastY = centerY
                    }
                    MotionEvent.ACTION_MOVE -> if (tracking && (scrolling || hypot(dx, dy) > 4)) {
                        scrolling = true
                        lastX = centerX
                        lastY = centerY
                        PluginHost.emit("remoteinput", "two", JSONObject().put("dx", dx).put("dy", dy))
                    }
                    MotionEvent.ACTION_POINTER_UP -> if (tracking && !scrolling && event.eventTime - event.downTime < 320) {
                        PluginHost.emit("remoteinput", "two", JSONObject().put("tap", true))
                    }
                }
            }
            return callback.dispatchTouchEvent(event)
        }
    }

    private fun stop() {
        val audio = recorder ?: return
        recorder = null
        runCatching { audio.stop() }
        audio.release()
    }

    private fun start() {
        if (recorder != null) return
        val channels = AudioFormat.CHANNEL_IN_MONO
        val format = AudioFormat.ENCODING_PCM_16BIT
        val size = AudioRecord.getMinBufferSize(16000, channels, format)
        val audio = AudioRecord(MediaRecorder.AudioSource.VOICE_RECOGNITION, 16000, channels, format, maxOf(size, 2560))
        recorder = audio
        audio.startRecording()
        check(audio.recordingState == AudioRecord.RECORDSTATE_RECORDING)
        Thread {
            val data = ByteArray(640)
            while (recorder === audio) {
                val count = audio.read(data, 0, data.size)
                if (count <= 0 || recorder !== audio) break
                val encoded = Base64.encodeToString(data, 0, count, Base64.NO_WRAP)
                PluginHost.emit("remoteinput", "pcm", JSONObject().put("data", encoded))
            }
        }.start()
    }
}
