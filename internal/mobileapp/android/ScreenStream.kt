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
        private const val DECODE_DROPPED = -1L
        private const val MAX_DIM = 4096
        private const val INPUT_TIMEOUT_US = 12_000L
        private const val DRAIN_WAIT_US = 4_000L
        private const val INPUT_RETRY_TIMEOUT_US = 8_000L
        private const val OUTPUT_TIMEOUT_US = 12_000L
        private const val MAX_OUTPUT_POLLS = 8
        private const val MAX_DRAIN_FRAMES = 32
        private const val INPUT_DROP_LOG_INTERVAL_NS = 1_000_000_000L
        private const val UV_ZERO_FALLBACK_FRAMES = 3
        private const val UV_ZERO_CHECK_WINDOW = 10
    }

    private data class CopyResult(val size: Long, val diag: String)

    private var codec: MediaCodec? = null
    private var codecName: String = ""
    private var configuration = byteArrayOf()
    private var configuredWidth = 0
    private var configuredHeight = 0
    private var configuredHEVC = false
    private var requestedColorFormat = 0
    private var outputFormat: MediaFormat? = null
    private var outputColorFormat = 0
    private val scratch = ScreenStreamColor.Scratch()
    private val blockedCodecs = mutableSetOf<String>()
    private var loggedInvalidDims = false
    private var loggedUnsupportedFormat = false
    private var loggedFirstFrame = false
    private var preferRawOutputBuffer = false
    private var triedRawOutputBuffer = false
    private var uvZeroStreak = 0
    private var uvCheckFrames = 0
    private var uvHealthy = false
    private var lastInputDropLogNs = 0L
    private var inputDropCount = 0L

    override fun close() {
        val current = codec
        codec = null
        codecName = ""
        configuration = byteArrayOf()
        configuredWidth = 0
        configuredHeight = 0
        configuredHEVC = false
        requestedColorFormat = 0
        outputFormat = null
        outputColorFormat = 0
        loggedFirstFrame = false
        preferRawOutputBuffer = false
        triedRawOutputBuffer = false
        uvZeroStreak = 0
        uvCheckFrames = 0
        uvHealthy = false
        lastInputDropLogNs = 0L
        inputDropCount = 0L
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

    private fun formatInt(fmt: MediaFormat?, key: String, defaultValue: Int): Int {
        if (fmt == null || !fmt.containsKey(key)) return defaultValue
        return runCatching { fmt.getInteger(key) }.getOrDefault(defaultValue)
    }

    private fun listCodecCandidates(mime: String): List<ScreenStreamColor.CodecCandidate> = runCatching {
        MediaCodecList(MediaCodecList.REGULAR_CODECS).codecInfos.mapNotNull { info ->
            if (info.isEncoder) return@mapNotNull null
            if (!info.supportedTypes.any { it.equals(mime, true) }) return@mapNotNull null
            val isSw = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) info.isSoftwareOnly else false
            val isVendor = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) info.isVendor else false
            ScreenStreamColor.CodecCandidate(info.name, isSw, isVendor)
        }
    }.getOrDefault(emptyList())

    private fun createDecoder(mime: String): MediaCodec {
        if (blockedCodecs.isEmpty()) {
            return MediaCodec.createDecoderByType(mime)
        }
        val fallbackName = ScreenStreamColor.chooseFallbackDecoderName(mime, listCodecCandidates(mime), blockedCodecs)
        if (fallbackName != null) {
            Log.w(TAG, "ScreenStream: creating fallback decoder codec=$fallbackName mime=$mime blocked=$blockedCodecs")
            return MediaCodec.createByCodecName(fallbackName)
        }
        return MediaCodec.createDecoderByType(mime)
    }

    private fun buildDecoderFormat(
        mime: String,
        initW: Int,
        initH: Int,
        hevc: Boolean,
        parsed: ParsedConfig,
        colorFormat: Int
    ): MediaFormat {
        val format = MediaFormat.createVideoFormat(mime, initW, initH)
        format.setInteger(MediaFormat.KEY_COLOR_FORMAT, colorFormat)
        runCatching { format.setInteger(MediaFormat.KEY_LOW_LATENCY, 1) }
        runCatching { format.setInteger(MediaFormat.KEY_OPERATING_RATE, 60) }
        if (hevc) {
            format.setByteBuffer("csd-0", ByteBuffer.wrap(parsed.configBytes))
        } else {
            parsed.sets.forEachIndexed { i, set ->
                format.setByteBuffer("csd-$i", ByteBuffer.wrap(set))
            }
        }
        return format
    }

    private fun triggerSoftwareFallback(outFmt: Int): Boolean {
        val mime = if (configuredHEVC) MediaFormat.MIMETYPE_VIDEO_HEVC else MediaFormat.MIMETYPE_VIDEO_AVC
        val prevCodec = codecName
        if (prevCodec.isNotEmpty()) {
            blockedCodecs.add(prevCodec)
        }
        val nextName = ScreenStreamColor.chooseFallbackDecoderName(mime, listCodecCandidates(mime), blockedCodecs)
        if (nextName == null) {
            if (prevCodec.isNotEmpty()) blockedCodecs.remove(prevCodec)
            Log.w(
                TAG,
                "ScreenStream: zero UV persisted on codec=$prevCodec outFmt=${ScreenStreamColor.colorFormatName(outFmt)} but no alternate decoder available"
            )
            return false
        }
        Log.w(
            TAG,
            "ScreenStream: switching decoder after $uvZeroStreak zero-UV frames: $prevCodec (outFmt=${ScreenStreamColor.colorFormatName(outFmt)}) -> $nextName; awaiting next keyframe"
        )
        close()
        return true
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
        val decoder = createDecoder(mime)
        codec = decoder
        codecName = runCatching { decoder.name }.getOrDefault(mime)
        val supportedColorFormats = runCatching {
            decoder.codecInfo.getCapabilitiesForType(mime).colorFormats
        }.getOrNull()
        val colorCandidates = ScreenStreamColor.candidateColorFormats(supportedColorFormats)
        var chosenColorFormat = colorCandidates[0]
        var lastError: Throwable? = null
        var started = false
        for ((idx, colorFmt) in colorCandidates.withIndex()) {
            val format = buildDecoderFormat(mime, initW, initH, hevc, parsed, colorFmt)
            try {
                decoder.configure(format, null, null, 0)
                decoder.start()
                chosenColorFormat = colorFmt
                started = true
                break
            } catch (e: Throwable) {
                lastError = e
                if (idx + 1 < colorCandidates.size) {
                    Log.w(
                        TAG,
                        "ScreenStream: configure/start failed codec=$codecName reqFmt=${ScreenStreamColor.colorFormatName(colorFmt)}, retrying next format: ${formatError(e)}"
                    )
                    runCatching { decoder.reset() }
                }
            }
        }
        if (!started) {
            val err = lastError ?: IllegalStateException("MediaCodec configure/start failed")
            Log.e(TAG, "ScreenStream: configure/start failed codec=$codecName mime=$mime size=${initW}x${initH} cfgBytes=${parsed.configBytes.size}: ${formatError(err)}", err)
            close()
            throw err
        }
        configuration = parsed.configBytes
        configuredWidth = initW
        configuredHeight = initH
        configuredHEVC = hevc
        requestedColorFormat = chosenColorFormat
        loggedInvalidDims = false
        loggedUnsupportedFormat = false
        Log.i(
            TAG,
            "ScreenStream: started codec=$codecName mime=$mime size=${initW}x${initH} reqFmt=${ScreenStreamColor.colorFormatName(chosenColorFormat)} supportedFmts=${ScreenStreamColor.formatListHex(supportedColorFormats)} cfgBytes=${parsed.configBytes.size}"
        )
        return parsed.vclOffset
    }

    private fun formatError(e: Throwable): String {
        if (e is MediaCodec.CodecException) {
            return "${e.javaClass.simpleName}(code=${e.errorCode}, recoverable=${e.isRecoverable}, transient=${e.isTransient}, info=${e.diagnosticInfo}): ${e.message}"
        }
        return "${e.javaClass.simpleName}: ${e.message}"
    }

    private fun handleOutputFormatChanged(decoder: MediaCodec) {
        val fmt = runCatching { decoder.outputFormat }.getOrNull()
        outputFormat = fmt
        outputColorFormat = formatInt(fmt, MediaFormat.KEY_COLOR_FORMAT, 0)
        Log.i(TAG, "ScreenStream: output format changed codec=$codecName outFmt=${ScreenStreamColor.colorFormatName(outputColorFormat)} fmt=$fmt")
    }

    // Drain ready output frames, releasing older buffers immediately and
    // copying only the newest frame so the MediaCodec output pool never backs up.
    @Suppress("DEPRECATION")
    private fun drainOutput(
        decoder: MediaCodec,
        info: MediaCodec.BufferInfo,
        firstTimeoutUs: Long,
        output: ByteBuffer
    ): Long {
        var latestIndex = -1
        var latestFlags = 0
        var latestOffset = 0
        var latestSize = 0
        var timeoutUs = firstTimeoutUs
        var statusChanges = 0
        var drained = 0
        while (drained < MAX_DRAIN_FRAMES) {
            val index = decoder.dequeueOutputBuffer(info, timeoutUs)
            when {
                index == MediaCodec.INFO_OUTPUT_FORMAT_CHANGED -> {
                    handleOutputFormatChanged(decoder)
                    statusChanges++
                    if (statusChanges >= MAX_OUTPUT_POLLS) break
                }
                index == MediaCodec.INFO_OUTPUT_BUFFERS_CHANGED -> {
                    // Legacy status; retry dequeue immediately.
                    statusChanges++
                    if (statusChanges >= MAX_OUTPUT_POLLS) break
                }
                index >= 0 -> {
                    if (latestIndex >= 0) {
                        decoder.releaseOutputBuffer(latestIndex, false)
                    }
                    latestIndex = index
                    latestFlags = info.flags
                    latestOffset = info.offset
                    latestSize = info.size
                    timeoutUs = 0L
                    drained++
                }
                else -> break
            }
        }
        if (latestIndex < 0) return 0L
        try {
            info.flags = latestFlags
            info.offset = latestOffset
            info.size = latestSize
            return extractOutputFrame(decoder, latestIndex, info, output)
        } finally {
            decoder.releaseOutputBuffer(latestIndex, false)
        }
    }

    private fun extractOutputFrame(
        decoder: MediaCodec,
        index: Int,
        info: MediaCodec.BufferInfo,
        output: ByteBuffer
    ): Long {
        val fmt = outputFormat ?: runCatching { decoder.outputFormat }.getOrNull()?.also {
            outputFormat = it
            outputColorFormat = formatInt(it, MediaFormat.KEY_COLOR_FORMAT, 0)
        }
        val outFmt = outputColorFormat
        var usedPath = "image"
        var copy = CopyResult(0L, "")
        val tryRawFirst = preferRawOutputBuffer && ScreenStreamColor.isRawCopySupported(outFmt)
        if (tryRawFirst) {
            usedPath = "buffer"
            val buf = decoder.getOutputBuffer(index)
            if (buf != null) {
                copy = copyRawFromFormat(buf, info, fmt, outFmt, output)
            } else {
                Log.w(TAG, "ScreenStream: getOutputBuffer returned null (codec=$codecName, index=$index, outFmt=${ScreenStreamColor.colorFormatName(outFmt)})")
            }
            if (copy.size == 0L) {
                Log.w(TAG, "ScreenStream: raw buffer fallback failed (codec=$codecName, outFmt=${ScreenStreamColor.colorFormatName(outFmt)}, ${copy.diag})")
                preferRawOutputBuffer = false
                if (uvZeroStreak > 0) {
                    triggerSoftwareFallback(outFmt)
                }
                return 0L
            }
        } else {
            val image = decoder.getOutputImage(index)
            if (image != null) {
                copy = image.use { copyNV12(it, output) }
            } else if (ScreenStreamColor.isRawCopySupported(outFmt)) {
                usedPath = "buffer-fallback"
                val buf = decoder.getOutputBuffer(index)
                if (buf != null) {
                    copy = copyRawFromFormat(buf, info, fmt, outFmt, output)
                } else {
                    Log.w(TAG, "ScreenStream: getOutputImage and getOutputBuffer both null (codec=$codecName, index=$index, flags=${info.flags}, outFmt=${ScreenStreamColor.colorFormatName(outFmt)})")
                }
            } else {
                Log.w(TAG, "ScreenStream: getOutputImage returned null (codec=$codecName, index=$index, flags=${info.flags}, outFmt=${ScreenStreamColor.colorFormatName(outFmt)})")
            }
        }
        if (copy.size == 0L) return 0L
        val fw = (copy.size ushr 32).toInt()
        val fh = copy.size.toInt()
        return handleDecodedFrame(fw, fh, outFmt, usedPath, copy.diag, output)
    }

    // Returns > 0L packed (width<<32|height) on output frame, 0L when accepted
    // without an output frame yet, or DECODE_DROPPED (-1L) when the input unit
    // was dropped before entering MediaCodec and requires a fresh keyframe/PLI.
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
            val info = MediaCodec.BufferInfo()

            // Drain any ready output frames BEFORE asking for an input slot so
            // a full MediaCodec output pool cannot starve dequeueInputBuffer.
            var pendingFrame = drainOutput(decoder, info, 0L, output)
            if (codec !== decoder) return 0L

            var slot = decoder.dequeueInputBuffer(INPUT_TIMEOUT_US)
            if (slot < 0) {
                val retryFrame = drainOutput(decoder, info, DRAIN_WAIT_US, output)
                if (retryFrame > 0L) pendingFrame = retryFrame
                if (codec !== decoder) return 0L
                slot = decoder.dequeueInputBuffer(INPUT_RETRY_TIMEOUT_US)
            }
            if (slot < 0) {
                inputDropCount++
                val nowNs = System.nanoTime()
                if (lastInputDropLogNs == 0L || nowNs - lastInputDropLogNs >= INPUT_DROP_LOG_INTERVAL_NS) {
                    lastInputDropLogNs = nowNs
                    Log.w(
                        TAG,
                        "ScreenStream: dequeueInputBuffer timeout (codec=$codecName, size=${configuredWidth}x${configuredHeight}, payload=$payloadLen, drops=$inputDropCount)"
                    )
                }
                return DECODE_DROPPED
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

            val postTimeout = if (pendingFrame > 0L) 0L else OUTPUT_TIMEOUT_US
            val postFrame = drainOutput(decoder, info, postTimeout, output)
            return if (postFrame > 0L) postFrame else pendingFrame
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

    private fun handleDecodedFrame(
        fw: Int,
        fh: Int,
        outFmt: Int,
        usedPath: String,
        diagInfo: String,
        output: ByteBuffer
    ): Long {
        if (!loggedFirstFrame || (!uvHealthy && uvCheckFrames < UV_ZERO_CHECK_WINDOW)) {
            val summary = ScreenStreamColor.sampleNV12(output, fw, fh)
            if (!loggedFirstFrame) {
                loggedFirstFrame = true
                Log.i(
                    TAG,
                    "ScreenStream: first frame codec=$codecName reqFmt=${ScreenStreamColor.colorFormatName(requestedColorFormat)} outFmt=${ScreenStreamColor.colorFormatName(outFmt)} size=${fw}x${fh} path=$usedPath $diagInfo Y=[${summary.yHex}] UV=[${summary.uvHex}] nonBlackY=${summary.hasNonBlackY} allZeroUV=${summary.allZeroUV}"
                )
            }
            if (!uvHealthy && uvCheckFrames < UV_ZERO_CHECK_WINDOW) {
                uvCheckFrames++
                if (summary.hasNonBlackY && summary.allZeroUV) {
                    uvZeroStreak++
                    Log.w(
                        TAG,
                        "ScreenStream: zero UV detected (streak=$uvZeroStreak/$UV_ZERO_FALLBACK_FRAMES, path=$usedPath, codec=$codecName, outFmt=${ScreenStreamColor.colorFormatName(outFmt)}, Y=[${summary.yHex}], UV=[${summary.uvHex}])"
                    )
                    if (!preferRawOutputBuffer && !triedRawOutputBuffer && ScreenStreamColor.isRawCopySupported(outFmt)) {
                        triedRawOutputBuffer = true
                        preferRawOutputBuffer = true
                        Log.w(TAG, "ScreenStream: trying raw getOutputBuffer extraction for ${ScreenStreamColor.colorFormatName(outFmt)} before software fallback")
                    }
                    if (uvZeroStreak >= UV_ZERO_FALLBACK_FRAMES) {
                        if (triggerSoftwareFallback(outFmt)) {
                            return 0L
                        }
                        uvHealthy = true
                    }
                } else if (summary.hasNonBlackY) {
                    if (preferRawOutputBuffer && uvZeroStreak > 0) {
                        Log.i(
                            TAG,
                            "ScreenStream: raw getOutputBuffer recovered non-zero UV (codec=$codecName, outFmt=${ScreenStreamColor.colorFormatName(outFmt)}, UV=[${summary.uvHex}])"
                        )
                    }
                    uvZeroStreak = 0
                    uvHealthy = true
                }
            }
        }
        return (fw.toLong() shl 32) or fh.toLong()
    }

    private fun copyRawFromFormat(
        buf: ByteBuffer,
        info: MediaCodec.BufferInfo,
        fmt: MediaFormat?,
        outFmt: Int,
        output: ByteBuffer
    ): CopyResult {
        val width = formatInt(fmt, MediaFormat.KEY_WIDTH, configuredWidth)
        val height = formatInt(fmt, MediaFormat.KEY_HEIGHT, configuredHeight)
        val stride = formatInt(fmt, MediaFormat.KEY_STRIDE, width).coerceAtLeast(width)
        val sliceHeight = formatInt(fmt, MediaFormat.KEY_SLICE_HEIGHT, height).coerceAtLeast(height)
        val cropLeft = formatInt(fmt, "crop-left", 0)
        val cropTop = formatInt(fmt, "crop-top", 0)
        val cropRightExcl = formatInt(fmt, "crop-right", width - 1) + 1
        val cropBottomExcl = formatInt(fmt, "crop-bottom", height - 1) + 1
        val diag = "crop=$cropLeft,$cropTop-$cropRightExcl,$cropBottomExcl raw(w=$width,h=$height,stride=$stride,slice=$sliceHeight,off=${info.offset},sz=${info.size})"
        val size = ScreenStreamColor.copyRawBufferToNV12(
            src = buf,
            infoOffset = info.offset,
            infoSize = info.size,
            colorFormat = outFmt,
            stride = stride,
            sliceHeight = sliceHeight,
            cropLeft = cropLeft,
            cropTop = cropTop,
            cropRightExcl = cropRightExcl,
            cropBottomExcl = cropBottomExcl,
            output = output,
            scratch = scratch
        )
        return CopyResult(size, diag)
    }

    private fun copyNV12(image: Image, output: ByteBuffer): CopyResult {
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
            return CopyResult(0L, "")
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
            return CopyResult(0L, "")
        }

        val crop = image.cropRect
        val w = crop.width()
        val h = crop.height()
        val required = w * h * 3 / 2
        require(w > 0 && h > 0 && w % 2 == 0 && h % 2 == 0 && required <= output.capacity()) {
            "invalid NV12 frame crop=${w}x${h} required=$required capacity=${output.capacity()}"
        }
        val ySrc = yPlane.buffer
        val uSrc = uPlane.buffer
        val vSrc = vPlane.buffer
        val yInitPos = ySrc.position()
        val yInitLimit = ySrc.limit()
        val uInitPos = uSrc.position()
        val uInitLimit = uSrc.limit()
        val vInitPos = vSrc.position()
        val vInitLimit = vSrc.limit()
        val diag = "crop=${crop.left},${crop.top}-${crop.right},${crop.bottom} y(rs=${yPlane.rowStride},ps=$yPS,pos=$yInitPos,lim=$yInitLimit) u(rs=${uPlane.rowStride},ps=$uPS,pos=$uInitPos,lim=$uInitLimit) v(rs=${vPlane.rowStride},ps=$vPS,pos=$vInitPos,lim=$vInitLimit)"
        val size = ScreenStreamColor.interleaveYUV420ToNV12(
            w = w,
            h = h,
            cropLeft = crop.left,
            cropTop = crop.top,
            ySrc = ySrc,
            yInitPos = yInitPos,
            yInitLimit = yInitLimit,
            yRowStride = yPlane.rowStride,
            yPS = yPS,
            uSrc = uSrc,
            uInitPos = uInitPos,
            uInitLimit = uInitLimit,
            uRowStride = uPlane.rowStride,
            uPS = uPS,
            vSrc = vSrc,
            vInitPos = vInitPos,
            vInitLimit = vInitLimit,
            vRowStride = vPlane.rowStride,
            vPS = vPS,
            output = output,
            scratch = scratch,
            hintNV12 = outputColorFormat == ScreenStreamColor.COLOR_FORMAT_YUV420_SEMI_PLANAR
        )
        if (size == 0L && !loggedUnsupportedFormat) {
            loggedUnsupportedFormat = true
            Log.w(TAG, "ScreenStream: image plane bounds invalid codec=$codecName $diag")
        }
        return CopyResult(size, diag)
    }
}
