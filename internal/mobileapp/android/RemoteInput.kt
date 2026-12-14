package dev.mygo

import android.media.AudioFormat
import android.media.AudioRecord
import android.media.MediaRecorder
import android.util.Base64
import android.view.MotionEvent
import android.view.Window
import org.json.JSONObject
import kotlin.math.hypot

class RemoteInput : MyGoPlugin {
    @Volatile private var recorder: AudioRecord? = null

    override fun call(method: String, args: JSONObject, reply: PluginReply) {
        try {
            when (method) {
                "observe" -> PluginHost.activity?.window?.let { window ->
                    val original = window.callback
                    if (original != null && original !is Observer) window.callback = Observer(original)
                }
                "start" -> start()
                "stop" -> stop()
                else -> return reply.failure(PluginFailure("NoMethod"))
            }
            reply.success(null)
        } catch (failure: Exception) {
            stop()
            reply.failure(PluginFailure("Microphone"))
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
