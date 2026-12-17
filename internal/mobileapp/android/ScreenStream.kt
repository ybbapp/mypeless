package dev.mygo

import android.media.Image
import android.media.MediaCodec
import android.media.MediaCodecInfo
import android.media.MediaFormat
import android.media.MediaCodecList
import java.nio.ByteBuffer

// MyGo's binary module ABI keeps decoded pixels out of JSON and the UI thread.
object ScreenStream : NativeModule() {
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
        image.planes.forEachIndexed { i, plane ->
            val scale = if (i == 0) 1 else 2
            val src = plane.buffer
            val base = src.position() + crop.top / scale * plane.rowStride + crop.left / scale * plane.pixelStride
            for (row in 0 until h / scale) {
                val pos = base + row * plane.rowStride
                if (i == 0) {
                    src.limit(pos + w)
                    src.position(pos)
                    output.put(src)
                } else {
                    val dest = w * h + row * w + i - 1
                    for (x in 0 until w / 2) output.put(dest + 2 * x, src.get(pos + x * plane.pixelStride))
                }
            }
        }
        return (w.toLong() shl 32) or h.toLong()
    }
}
