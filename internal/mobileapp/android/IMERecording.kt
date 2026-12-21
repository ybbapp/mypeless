package dev.mygo

import android.media.AudioFormat
import android.media.AudioRecord
import android.media.MediaRecorder
import android.os.SystemClock
import java.io.ByteArrayOutputStream
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import kotlin.concurrent.thread

internal class IMERecording(
    private val route: ComputeRoute,
    private val app: String,
    private val phone: String,
    private val canRecord: Boolean,
    private val cancelHandle: ComputeCancelHandle,
    private val started: (Boolean) -> Unit,
    private val preview: (String) -> Unit,
    private val finishing: () -> Unit,
    private val onEvent: (VoiceStreamEvent) -> Unit
) {
    private val stopped = CountDownLatch(1)
    private val previewing = AtomicBoolean()
    @Volatile private var cancelled = false

    fun stop() = stopped.countDown()

    fun cancel() {
        cancelled = true
        cancelHandle.cancel()
        stop()
    }

    fun run(): VoiceFinalResult {
        val shared = runCatching { route.shared("start") }.getOrNull()
        if (shared?.optBoolean("shared") == true) {
            val id = shared.getString("sessionId")
            try {
                started(true)
                val deadline = SystemClock.elapsedRealtime() + 60000
                while (!stopped.await(1200, TimeUnit.MILLISECONDS) && SystemClock.elapsedRealtime() < deadline) {
                    requestPreview {
                        val response = route.shared("preview", id)
                        if (!response.optBoolean("active", true)) stop()
                        response.optString("text")
                    }
                }
                check(!cancelled && !cancelHandle.cancelled)
                finishing()
                return route.sharedStop(id, cancelHandle, onEvent)
            } catch (error: Exception) {
                runCatching { route.shared("cancel", id) }
                throw error
            }
        }
        check(!cancelled && !cancelHandle.cancelled)
        if (!canRecord) throw SecurityException()
        val audio = capture()
        check(!cancelled && !cancelHandle.cancelled && audio.isNotEmpty())
        finishing()
        return route.dictateStream(audio, app, phone, cancelHandle, onEvent)
    }

    // A slow preview may skip snapshots, never block AudioRecord.read or queue stale audio.
    private fun requestPreview(fetch: () -> String) {
        if (!previewing.compareAndSet(false, true)) return
        thread {
            try {
                if (stopped.count != 0L && !cancelled) {
                    val text = runCatching(fetch).getOrNull()
                    if (!text.isNullOrBlank() && stopped.count != 0L && !cancelled) preview(text)
                }
            } finally {
                previewing.set(false)
            }
        }
    }

    private fun capture(): ByteArray {
        val mono = AudioFormat.CHANNEL_IN_MONO
        val pcm = AudioFormat.ENCODING_PCM_16BIT
        val buffer = ByteArray(3200)
        val recorder = AudioRecord(MediaRecorder.AudioSource.MIC, 16000, mono, pcm,
            maxOf(6400, AudioRecord.getMinBufferSize(16000, mono, pcm)))
        try {
            recorder.startRecording()
            check(recorder.recordingState == AudioRecord.RECORDSTATE_RECORDING)
            started(false)
            val bytes = ByteArrayOutputStream()
            var nextPreview = 38400
            while (stopped.count != 0L && bytes.size() < 60 * 32000) {
                val count = recorder.read(buffer, 0, buffer.size)
                check(count > 0)
                bytes.write(buffer, 0, count)
                if (bytes.size() >= nextPreview && !previewing.get()) {
                    val snapshot = bytes.toByteArray()
                    requestPreview { route.dictatePreview(snapshot, app, phone) }
                    nextPreview = bytes.size() + 38400
                }
            }
            stop()
            return bytes.toByteArray()
        } finally {
            recorder.release()
        }
    }
}
