package dev.mygo

import android.graphics.ImageFormat
import android.media.Image
import android.media.MediaCodec
import android.media.MediaCodecInfo
import android.media.MediaCodecList
import android.media.MediaFormat
import android.os.Build
import android.util.Log
import java.nio.ByteBuffer

// MyGo's binary module ABI keeps decoded pixels out of JSON and the UI thread.
object ScreenStream : NativeModule() {
    private const val TAG = "Mypeless"

    @Suppress("DEPRECATION")
    private fun displayRefreshRate(): Float {
        val activity = PluginHost.activity ?: return 60f
        return runCatching {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                activity.display?.refreshRate ?: 60f
            } else {
                activity.windowManager?.defaultDisplay?.refreshRate ?: 60f
            }
        }.getOrDefault(60f)
    }

    @Suppress("unused")
    private fun supportsHevcMain10(): Boolean = runCatching {
        MediaCodecList(MediaCodecList.REGULAR_CODECS).codecInfos.any { info ->
            if (info.isEncoder) return@any false
            val supported = info.supportedTypes.any { it.equals(MediaFormat.MIMETYPE_VIDEO_HEVC, true) }
            if (!supported) return@any false
            val caps = runCatching { info.getCapabilitiesForType(MediaFormat.MIMETYPE_VIDEO_HEVC) }.getOrNull()
                ?: return@any false
            caps.profileLevels.any { pl ->
                pl.profile == MediaCodecInfo.CodecProfileLevel.HEVCProfileMain10 ||
                    pl.profile == MediaCodecInfo.CodecProfileLevel.HEVCProfileMain10HDR10 ||
                    (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q &&
                        pl.profile == MediaCodecInfo.CodecProfileLevel.HEVCProfileMain10HDR10Plus)
            }
        }
    }.getOrDefault(false)

    fun capabilities(): org.json.JSONObject {
        val hz = displayRefreshRate().coerceAtLeast(30f)
        // Aligned with iOS (u49): copyNV12() and Go ui.NV12 are strictly 8-bit NV12.
        // Advertising Main10 lets Qualcomm decoders output 16-bit/P010 samples,
        // causing alternating vertical stripes and bright green corruption.
        val hevcMain10 = false
        return org.json.JSONObject()
            .put("zeroCopy", false)
            .put("maxRefreshHz", hz.toInt())
            .put("hevcMain10", hevcMain10)
            .put("hevcMain444", false)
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
    companion object {
        private const val TAG = "Mypeless"
        private const val MAX_DIM = 4096
        private const val INPUT_TIMEOUT_US = 12_000L
        private const val OUTPUT_TIMEOUT_US = 12_000L
        private const val MAX_OUTPUT_POLLS = 8
    }

    private var codec: MediaCodec? = null
    private var codecName: String = ""
    private var configuration = byteArrayOf()
    private var configuredWidth = 0
    private var configuredHeight = 0
    private var configuredHEVC = false
    private var uRow = ByteArray(0)
    private var vRow = ByteArray(0)
    private var uvOut = ByteArray(0)
    private var loggedInvalidDims = false
    private var loggedUnsupportedFormat = false

    override fun close() {
        val current = codec
        codec = null
        codecName = ""
        configuration = byteArrayOf()
        configuredWidth = 0
        configuredHeight = 0
        configuredHEVC = false
        if (current != null) {
            runCatching { current.stop() }
            runCatching { current.release() }
        }
    }

    // Locate the next Annex-B start code (00 00 01 or 00 00 00 01).
    private fun findStartCode(data: ByteArray, from: Int): Pair<Int, Int>? {
        var i = from.coerceAtLeast(0)
        while (i + 3 <= data.size) {
            if (data[i].toInt() == 0 && data[i + 1].toInt() == 0) {
                if (i + 4 <= data.size && data[i + 2].toInt() == 0 && data[i + 3].toInt() == 1) {
                    return i to 4
                }
                if (data[i + 2].toInt() == 1) {
                    return i to 3
                }
            }
            i++
        }
        return null
    }

    private fun isParameterSet(nalHeader: Int, hevc: Boolean): Boolean =
        if (hevc) ((nalHeader shr 1) and 63) in 32..34 else (nalHeader and 31) in 7..8

    private fun isVCLSlice(nalHeader: Int, hevc: Boolean): Boolean =
        if (hevc) ((nalHeader shr 1) and 63) <= 31 else (nalHeader and 31) in 1..5

    private fun normalizeStartCode4(nalPayload: ByteArray, start: Int, end: Int): ByteArray {
        val len = end - start
        val out = ByteArray(4 + len)
        out[0] = 0
        out[1] = 0
        out[2] = 0
        out[3] = 1
        System.arraycopy(nalPayload, start, out, 4, len)
        return out
    }

    private data class ParsedConfig(
        val configBytes: ByteArray,
        val sets: List<ByteArray>,
        val vclOffset: Int
    )

    // Parse parameter sets (HEVC VPS/SPS/PPS or H.264 SPS/PPS) even when
    // preceded by AUD/SEI NALs or formatted with 3-byte start codes.
    private fun parseParameterSets(hevc: Boolean, data: ByteArray): ParsedConfig? {
        val sets = mutableListOf<ByteArray>()
        var vclOffset = -1
        var cursor = 0
        while (cursor < data.size) {
            val sc = findStartCode(data, cursor) ?: break
            val nalStart = sc.first + sc.second
            if (nalStart >= data.size) break
            val next = findStartCode(data, nalStart)
            val nalEnd = next?.first ?: data.size
            val header = data[nalStart].toInt() and 0xFF
            if (isParameterSet(header, hevc)) {
                sets.add(normalizeStartCode4(data, nalStart, nalEnd))
            } else if (isVCLSlice(header, hevc)) {
                vclOffset = sc.first
                break
            }
            cursor = nalEnd
        }
        val minSets = if (hevc) 3 else 2
        if (sets.size < minSets) return null
        val kept = if (sets.size == minSets) sets else sets.take(minSets)
        val total = kept.sumOf { it.size }
        val config = ByteArray(total)
        var pos = 0
        for (s in kept) {
            System.arraycopy(s, 0, config, pos, s.size)
            pos += s.size
        }
        val startOffset = if (vclOffset >= 0) vclOffset else data.size
        return ParsedConfig(config, kept, startOffset)
    }

    // Configure or reconfigure MediaCodec when parameter sets or codec change.
    private fun configure(w: Int, h: Int, hevc: Boolean, data: ByteArray): Int {
        val parsed = parseParameterSets(hevc, data) ?: return 0
        val sameCodec = codec != null &&
            configuredHEVC == hevc &&
            configuration.contentEquals(parsed.configBytes)
        if (sameCodec) return parsed.vclOffset

        val initW = if (w in 1..MAX_DIM) w else configuredWidth.takeIf { it in 1..MAX_DIM } ?: return 0
        val initH = if (h in 1..MAX_DIM) h else configuredHeight.takeIf { it in 1..MAX_DIM } ?: return 0

        if (codec != null) {
            Log.i(TAG, "ScreenStream: reconfiguring codec=$codecName hevc=$hevc ${configuredWidth}x${configuredHeight}->${initW}x${initH} cfgBytes=${parsed.configBytes.size}")
        }
        close()
        val mime = if (hevc) MediaFormat.MIMETYPE_VIDEO_HEVC else MediaFormat.MIMETYPE_VIDEO_AVC
        val format = MediaFormat.createVideoFormat(mime, initW, initH)
        format.setInteger(MediaFormat.KEY_COLOR_FORMAT, MediaCodecInfo.CodecCapabilities.COLOR_FormatYUV420Flexible)
        runCatching { format.setInteger(MediaFormat.KEY_LOW_LATENCY, 1) }
        runCatching { format.setInteger(MediaFormat.KEY_OPERATING_RATE, 60) }
        if (hevc) {
            format.setByteBuffer("csd-0", ByteBuffer.wrap(parsed.configBytes))
        } else {
            parsed.sets.forEachIndexed { i, set ->
                format.setByteBuffer("csd-$i", ByteBuffer.wrap(set))
            }
        }
        val decoder = MediaCodec.createDecoderByType(mime)
        codec = decoder
        codecName = runCatching { decoder.name }.getOrDefault(mime)
        try {
            decoder.configure(format, null, null, 0)
            decoder.start()
        } catch (e: Throwable) {
            Log.e(TAG, "ScreenStream: configure/start failed codec=$codecName mime=$mime size=${initW}x${initH} cfgBytes=${parsed.configBytes.size}: ${formatError(e)}", e)
            close()
            throw e
        }
        configuration = parsed.configBytes
        configuredWidth = initW
        configuredHeight = initH
        configuredHEVC = hevc
        loggedInvalidDims = false
        loggedUnsupportedFormat = false
        Log.i(TAG, "ScreenStream: started codec=$codecName mime=$mime size=${initW}x${initH} cfgBytes=${parsed.configBytes.size}")
        return parsed.vclOffset
    }

    private fun formatError(e: Throwable): String {
        if (e is MediaCodec.CodecException) {
            return "${e.javaClass.simpleName}(code=${e.errorCode}, recoverable=${e.isRecoverable}, transient=${e.isTransient}, info=${e.diagnosticInfo}): ${e.message}"
        }
        return "${e.javaClass.simpleName}: ${e.message}"
    }

    @Suppress("DEPRECATION")
    fun decode(w: Int, h: Int, hevc: Boolean, data: ByteArray, output: ByteBuffer): Long {
        if (data.isEmpty()) return 0
        if (codec == null && (w !in 1..MAX_DIM || h !in 1..MAX_DIM)) {
            if (!loggedInvalidDims) {
                loggedInvalidDims = true
                Log.w(TAG, "ScreenStream: waiting for valid dimensions (got ${w}x${h}, hevc=$hevc, len=${data.size})")
            }
            return 0
        }
        try {
            val start = configure(w, h, hevc, data)
            val decoder = codec ?: return 0
            if (start >= data.size) return 0
            val payloadLen = data.size - start
            val slot = decoder.dequeueInputBuffer(INPUT_TIMEOUT_US)
            if (slot < 0) {
                Log.w(TAG, "ScreenStream: dequeueInputBuffer timeout (codec=$codecName, size=${configuredWidth}x${configuredHeight}, payload=$payloadLen)")
                return 0
            }
            val inBuf = decoder.getInputBuffer(slot)
                ?: throw IllegalStateException("MediaCodec input buffer null for slot=$slot")
            if (inBuf.capacity() < payloadLen) {
                decoder.queueInputBuffer(slot, 0, 0, 0, 0)
                throw IllegalStateException("MediaCodec input buffer too small: cap=${inBuf.capacity()} need=$payloadLen")
            }
            inBuf.clear()
            inBuf.put(data, start, payloadLen)
            decoder.queueInputBuffer(slot, 0, payloadLen, System.nanoTime() / 1000, 0)

            val info = MediaCodec.BufferInfo()
            var index = MediaCodec.INFO_TRY_AGAIN_LATER
            var polls = 0
            while (polls < MAX_OUTPUT_POLLS) {
                index = decoder.dequeueOutputBuffer(info, OUTPUT_TIMEOUT_US)
                polls++
                when (index) {
                    MediaCodec.INFO_OUTPUT_FORMAT_CHANGED -> {
                        val fmt = runCatching { decoder.outputFormat }.getOrNull()
                        Log.i(TAG, "ScreenStream: output format changed codec=$codecName fmt=$fmt")
                    }
                    MediaCodec.INFO_OUTPUT_BUFFERS_CHANGED -> {
                        // Legacy status; retry dequeue immediately.
                    }
                    else -> break
                }
            }
            if (index < 0) return 0
            try {
                val image = decoder.getOutputImage(index)
                if (image == null) {
                    Log.w(TAG, "ScreenStream: getOutputImage returned null (codec=$codecName, index=$index, flags=${info.flags})")
                    return 0
                }
                return image.use { copyNV12(it, output) }
            } finally {
                decoder.releaseOutputBuffer(index, false)
            }
        } catch (e: Exception) {
            Log.e(
                TAG,
                "ScreenStream: decode error codec=$codecName hevc=$hevc dims=${w}x${h} configured=${configuredWidth}x${configuredHeight} dataLen=${data.size} cfgLen=${configuration.size}: ${formatError(e)}",
                e
            )
            close()
            throw e
        }
    }

    private fun copyNV12(image: Image, output: ByteBuffer): Long {
        val planes = image.planes
        val format = image.format
        if (format != ImageFormat.YUV_420_888 || planes.size < 3) {
            if (!loggedUnsupportedFormat) {
                loggedUnsupportedFormat = true
                val yPS = planes.getOrNull(0)?.pixelStride
                val uPS = planes.getOrNull(1)?.pixelStride
                val vPS = planes.getOrNull(2)?.pixelStride
                Log.w(
                    TAG,
                    "ScreenStream: skipping unsupported frame format=$format planes=${planes.size} yPixelStride=$yPS uPixelStride=$uPS vPixelStride=$vPS (expected YUV_420_888 8-bit NV12)"
                )
            }
            return 0L
        }
        val yPlane = planes[0]
        val uPlane = planes[1]
        val vPlane = planes[2]
        val yPS = yPlane.pixelStride
        val uPS = uPlane.pixelStride
        val vPS = vPlane.pixelStride
        if (yPS != 1 || (uPS != 1 && uPS != 2) || (vPS != 1 && vPS != 2)) {
            if (!loggedUnsupportedFormat) {
                loggedUnsupportedFormat = true
                Log.w(
                    TAG,
                    "ScreenStream: skipping non-8-bit frame format=$format yPixelStride=$yPS uPixelStride=$uPS vPixelStride=$vPS (expected y=1, u/v=1 or 2)"
                )
            }
            return 0L
        }

        val crop = image.cropRect
        val w = crop.width()
        val h = crop.height()
        val required = w * h * 3 / 2
        require(w > 0 && h > 0 && w % 2 == 0 && h % 2 == 0 && required <= output.capacity()) {
            "invalid NV12 frame crop=${w}x${h} required=$required capacity=${output.capacity()}"
        }
        output.clear()

        // 1. Bulk-copy Y luma plane (single shot when rowStride == w).
        val ySrc = yPlane.buffer
        val yBase = ySrc.position() + crop.top * yPlane.rowStride + crop.left * yPS
        if (yPlane.rowStride == w) {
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
        val uSrc = uPlane.buffer
        val vSrc = vPlane.buffer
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
