package dev.mygo

import android.media.Image
import android.media.MediaCodec
import android.media.MediaCodecInfo
import android.media.MediaFormat
import android.media.MediaCodecList
import java.nio.ByteBuffer

// MyGo's binary module ABI keeps decoded pixels out of JSON and the UI thread.
object ScreenStream : NativeModule() {
    fun capabilities(): org.json.JSONObject {
        val hz = PluginHost.activity?.display?.refreshRate ?: 60f
        val hevc = runCatching { MediaCodecList(MediaCodecList.REGULAR_CODECS).codecInfos.any { i -> !i.isEncoder && i.supportedTypes.any { it.equals(MediaFormat.MIMETYPE_VIDEO_HEVC, true) } } }.getOrDefault(false)
        return org.json.JSONObject().put("zeroCopy", false).put("maxRefreshHz", hz.toInt()).put("hevcMain10", hevc).put("hevcMain444", false)
    }
    override fun direct(sym: String, h: Long, args: LongArray): Long {
        if (sym != "supportsHEVC") return 0
        val supported = runCatching {
            MediaCodecList(MediaCodecList.REGULAR_CODECS).codecInfos.any { info ->
                !info.isEncoder && info.supportedTypes.any { it.equals(MediaFormat.MIMETYPE_VIDEO_HEVC, true) }
            }
        }.getOrDefault(false)
        return if (supported) 1 else 0
    }

    override fun invoke(sym: String, h: Long, args: ByteArray, call: Long) = answer { writer ->
        when (sym) {
            "new_Decoder" -> writer.i64(retain(Decoder()))
            "close" -> close(h)
            "decode" -> {
                val input = NativeReader(args)
                val width = input.i64().toInt()
                val height = input.i64().toInt()
                val hevc = input.bool()
                val data = input.data()
                writer.i64(obj<Decoder>(h).decode(width, height, hevc, data, input.buffer().bytes))
            }
            else -> throw NativeUnsupportedException()
        }
    }
}

private class Decoder : AutoCloseable {
    private var codec: MediaCodec? = null
    private var configuration = byteArrayOf()
    private var uRow = ByteArray(0)
    private var vRow = ByteArray(0)
    private var uvOut = ByteArray(0)

    override fun close() {
        codec?.release()
        codec = null
    }

    // Pion emits one Annex-B access unit. Keep the parameter sets as codec
    // configuration so a new keyframe can change the encoder's resolution.
    private fun configure(w: Int, h: Int, hevc: Boolean, data: ByteArray): Int {
        val sets = mutableListOf<ByteArray>()
        var offset = 0
        while (offset + 4 < data.size) {
            val header = data[offset + 4].toInt()
            val parameter = if (hevc) ((header shr 1) and 63) in 32..34 else (header and 31) in 7..8
            if (!parameter) break
            var end = offset + 5
            while (end + 3 < data.size && !(data[end].toInt() == 0 && data[end + 1].toInt() == 0 &&
                data[end + 2].toInt() == 0 && data[end + 3].toInt() == 1)) end++
            if (end + 3 >= data.size) end = data.size
            sets.add(data.copyOfRange(offset, end))
            offset = end
        }
        if (sets.isEmpty()) return 0
        require(sets.size == if (hevc) 3 else 2)
        val config = data.copyOf(offset)
        if (codec != null && configuration.contentEquals(config)) return offset
        close()
        val mime = if (hevc) MediaFormat.MIMETYPE_VIDEO_HEVC else MediaFormat.MIMETYPE_VIDEO_AVC
        val format = MediaFormat.createVideoFormat(mime, w, h)
        format.setInteger(MediaFormat.KEY_COLOR_FORMAT, MediaCodecInfo.CodecCapabilities.COLOR_FormatYUV420Flexible)
        runCatching { format.setInteger(MediaFormat.KEY_LOW_LATENCY, 1) }
        runCatching { format.setInteger(MediaFormat.KEY_OPERATING_RATE, 60) }
        if (hevc) format.setByteBuffer("csd-0", ByteBuffer.wrap(config))
        else sets.forEachIndexed { i, set -> format.setByteBuffer("csd-$i", ByteBuffer.wrap(set)) }
        val decoder = MediaCodec.createDecoderByType(mime)
        codec = decoder
        decoder.configure(format, null, null, 0)
        decoder.start()
        configuration = config
        return offset
    }

    fun decode(w: Int, h: Int, hevc: Boolean, data: ByteArray, output: ByteBuffer): Long {
        if (w !in 1..4096 || h !in 1..4096) return 0
        try {
            val start = configure(w, h, hevc, data)
            val decoder = codec ?: return 0
            if (data.size == start) return 0
            val slot = decoder.dequeueInputBuffer(12000)
            check(slot >= 0)
            decoder.getInputBuffer(slot)!!.put(data, start, data.size - start)
            decoder.queueInputBuffer(slot, 0, data.size - start, System.nanoTime() / 1000, 0)
            val info = MediaCodec.BufferInfo()
            var index = decoder.dequeueOutputBuffer(info, 8000)
            while (index == MediaCodec.INFO_OUTPUT_FORMAT_CHANGED) index = decoder.dequeueOutputBuffer(info, 8000)
            if (index < 0) return 0
            try {
                return decoder.getOutputImage(index)!!.use { copyNV12(it, output) }
            } finally {
                decoder.releaseOutputBuffer(index, false)
            }
        } catch (e: Exception) {
            close()
            throw e
        }
    }

    private fun copyNV12(image: Image, output: ByteBuffer): Long {
        val crop = image.cropRect
        val w = crop.width()
        val h = crop.height()
        require(w % 2 == 0 && h % 2 == 0 && w * h * 3 / 2 <= output.capacity())
        output.clear()

        // 1. Bulk-copy Y luma plane (single shot when rowStride == w).
        val yPlane = image.planes[0]
        val ySrc = yPlane.buffer
        val yBase = ySrc.position() + crop.top * yPlane.rowStride + crop.left * yPlane.pixelStride
        if (yPlane.pixelStride == 1 && yPlane.rowStride == w) {
            ySrc.limit(yBase + w * h)
            ySrc.position(yBase)
            output.put(ySrc)
        } else {
            for (row in 0 until h) {
                val pos = yBase + row * yPlane.rowStride
                ySrc.limit(pos + w)
                ySrc.position(pos)
                output.put(ySrc)
            }
        }

        // 2. Fast bulk-read + primitive ByteArray UV interleave (avoids millions
        // of per-byte ByteBuffer get/put calls on 2K/3K 60fps streams).
        val uPlane = image.planes[1]
        val vPlane = image.planes[2]
        val uSrc = uPlane.buffer
        val vSrc = vPlane.buffer
        val uPS = uPlane.pixelStride
        val vPS = vPlane.pixelStride
        val halfW = w / 2
        val halfH = h / 2
        val uSpan = (halfW - 1) * uPS + 1
        val vSpan = (halfW - 1) * vPS + 1
        if (uRow.size < uSpan) uRow = ByteArray(uSpan)
        if (vRow.size < vSpan) vRow = ByteArray(vSpan)
        if (uvOut.size < w) uvOut = ByteArray(w)
        val uBase = uSrc.position() + (crop.top / 2) * uPlane.rowStride + (crop.left / 2) * uPS
        val vBase = vSrc.position() + (crop.top / 2) * vPlane.rowStride + (crop.left / 2) * vPS
        for (row in 0 until halfH) {
            val uPos = uBase + row * uPlane.rowStride
            val vPos = vBase + row * vPlane.rowStride
            uSrc.limit(uPos + uSpan)
            uSrc.position(uPos)
            uSrc.get(uRow, 0, uSpan)
            vSrc.limit(vPos + vSpan)
            vSrc.position(vPos)
            vSrc.get(vRow, 0, vSpan)
            if (uPS == 2 && vPS == 2) {
                var srcIdx = 0
                var dstIdx = 0
                while (dstIdx < w) {
                    uvOut[dstIdx] = uRow[srcIdx]
                    uvOut[dstIdx + 1] = vRow[srcIdx]
                    srcIdx += 2
                    dstIdx += 2
                }
            } else {
                for (x in 0 until halfW) {
                    uvOut[x * 2] = uRow[x * uPS]
                    uvOut[x * 2 + 1] = vRow[x * vPS]
                }
            }
            output.put(uvOut, 0, w)
        }
        return (w.toLong() shl 32) or h.toLong()
    }
}
