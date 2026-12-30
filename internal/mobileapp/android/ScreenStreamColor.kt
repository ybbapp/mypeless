package dev.mygo

import java.nio.ByteBuffer

// Pure JVM/Kotlin color-format negotiation, NV12 extraction, and UV sanity
// helpers (no android.* imports so ScreenStreamColorTest.kt runs on the JVM).
internal object ScreenStreamColor {
    const val COLOR_FORMAT_YUV420_PLANAR = 0x13
    const val COLOR_FORMAT_YUV420_SEMI_PLANAR = 0x15
    const val COLOR_FORMAT_YUV420_PACKED_SEMI_PLANAR = 0x27
    const val COLOR_FORMAT_YUV420_FLEXIBLE = 0x7f420888
    const val COLOR_FORMAT_QCOM_PACKED_SEMI_PLANAR_32M = 0x7fa30c04

    private const val QCOM_PLANE_ALIGN = 4096L
    private const val BLACK_LUMA_THRESHOLD = 24
    private const val SAMPLE_GRID_POINTS = 64

    class Scratch {
        var uRow = ByteArray(0)
        var vRow = ByteArray(0)
        var uvOut = ByteArray(0)

        fun ensureU(len: Int): ByteArray {
            if (uRow.size < len) uRow = ByteArray(len)
            return uRow
        }

        fun ensureV(len: Int): ByteArray {
            if (vRow.size < len) vRow = ByteArray(len)
            return vRow
        }

        fun ensureUV(len: Int): ByteArray {
            if (uvOut.size < len) uvOut = ByteArray(len)
            return uvOut
        }
    }

    data class CodecCandidate(
        val name: String,
        val isSoftwareOnly: Boolean,
        val isVendor: Boolean
    )

    data class YuvSampleSummary(
        val yHex: String,
        val uvHex: String,
        val hasNonBlackY: Boolean,
        val allZeroUV: Boolean
    )

    // Prioritize standard 8-bit semi-planar (0x15), then planar (0x13), and
    // fall back to YUV420Flexible (0x7f420888) last so legacy Qualcomm OMX
    // decoders do not silently negotiate vendor-private 0x7fa30c04.
    fun candidateColorFormats(supported: IntArray?): IntArray {
        val out = IntArray(3)
        var n = 0
        if (supported != null) {
            if (supported.contains(COLOR_FORMAT_YUV420_SEMI_PLANAR)) {
                out[n++] = COLOR_FORMAT_YUV420_SEMI_PLANAR
            }
            if (supported.contains(COLOR_FORMAT_YUV420_PLANAR)) {
                out[n++] = COLOR_FORMAT_YUV420_PLANAR
            }
        }
        out[n++] = COLOR_FORMAT_YUV420_FLEXIBLE
        return out.copyOf(n)
    }

    fun preferredColorFormat(supported: IntArray?): Int = candidateColorFormats(supported)[0]

    fun colorFormatName(format: Int): String = when (format) {
        COLOR_FORMAT_YUV420_SEMI_PLANAR -> "YUV420SemiPlanar(0x15)"
        COLOR_FORMAT_YUV420_PLANAR -> "YUV420Planar(0x13)"
        COLOR_FORMAT_YUV420_PACKED_SEMI_PLANAR -> "YUV420PackedSemiPlanar(0x27)"
        COLOR_FORMAT_YUV420_FLEXIBLE -> "YUV420Flexible(0x7f420888)"
        COLOR_FORMAT_QCOM_PACKED_SEMI_PLANAR_32M -> "QOMX_YUV420PackedSemiPlanar32m(0x7fa30c04)"
        0 -> "unset(0)"
        else -> "0x${format.toUInt().toString(16)}($format)"
    }

    fun formatListHex(formats: IntArray?): String {
        if (formats == null || formats.isEmpty()) return "[]"
        return formats.joinToString(prefix = "[", postfix = "]") { "0x${it.toUInt().toString(16)}" }
    }

    fun isSemiPlanarNV12Format(format: Int): Boolean =
        format == COLOR_FORMAT_YUV420_SEMI_PLANAR ||
            format == COLOR_FORMAT_YUV420_PACKED_SEMI_PLANAR ||
            format == COLOR_FORMAT_QCOM_PACKED_SEMI_PLANAR_32M

    fun isRawCopySupported(format: Int): Boolean =
        isSemiPlanarNV12Format(format) || format == COLOR_FORMAT_YUV420_PLANAR

    fun chooseFallbackDecoderName(
        mime: String,
        candidates: List<CodecCandidate>,
        blocked: Set<String>
    ): String? {
        val allowed = candidates.filter { it.name.isNotEmpty() && !blocked.contains(it.name) }
        if (allowed.isEmpty()) return null
        val exactSoftware = when {
            mime.equals("video/hevc", ignoreCase = true) -> "c2.android.hevc.decoder"
            mime.equals("video/avc", ignoreCase = true) -> "c2.android.avc.decoder"
            else -> ""
        }
        if (exactSoftware.isNotEmpty()) {
            allowed.firstOrNull { it.name.equals(exactSoftware, ignoreCase = true) }?.let { return it.name }
        }
        allowed.firstOrNull {
            it.isSoftwareOnly ||
                it.name.startsWith("c2.android.", ignoreCase = true) ||
                it.name.startsWith("OMX.google.", ignoreCase = true)
        }?.let { return it.name }
        allowed.firstOrNull { !it.isVendor }?.let { return it.name }
        return allowed.first().name
    }

    // Interleave 8-bit YUV 4:2:0 planes into compact NV12 (Y=w*h, UV=w*h/2).
    // Safe for NV12 (pixelStride=2, U before V), NV21 (pixelStride=2, V before U),
    // I420/YV12 (pixelStride=1), non-zero cropRect, non-aligned rowStride, and
    // aliased backing ByteBuffers. Returns 0L if any plane is out of bounds.
    // When hintNV12 is true (e.g. MediaFormat COLOR_FormatYUV420SemiPlanar),
    // uniform chroma patches still pass the bulk-copy fast path as long as all
    // sampled adjacency checks match NV12.
    fun interleaveYUV420ToNV12(
        w: Int,
        h: Int,
        cropLeft: Int,
        cropTop: Int,
        ySrc: ByteBuffer,
        yInitPos: Int,
        yInitLimit: Int,
        yRowStride: Int,
        yPS: Int,
        uSrc: ByteBuffer,
        uInitPos: Int,
        uInitLimit: Int,
        uRowStride: Int,
        uPS: Int,
        vSrc: ByteBuffer,
        vInitPos: Int,
        vInitLimit: Int,
        vRowStride: Int,
        vPS: Int,
        output: ByteBuffer,
        scratch: Scratch,
        hintNV12: Boolean = false
    ): Long {
        if (w <= 0 || h <= 0 || w % 2 != 0 || h % 2 != 0) return 0L
        if (cropLeft < 0 || cropTop < 0) return 0L
        if (yPS != 1 || (uPS != 1 && uPS != 2) || (vPS != 1 && vPS != 2)) return 0L
        if (yRowStride < w || uRowStride <= 0 || vRowStride <= 0) return 0L
        val required = w.toLong() * h.toLong() * 3L / 2L
        if (required > output.capacity().toLong()) return 0L

        val yBase = yInitPos.toLong() + cropTop.toLong() * yRowStride + cropLeft.toLong() * yPS
        val yEnd = yBase + (h - 1).toLong() * yRowStride + (w - 1).toLong() * yPS + 1L
        val yMax = minOf(yInitLimit, ySrc.capacity()).toLong()
        if (yBase < 0L || yEnd > yMax) return 0L

        val halfW = w / 2
        val halfH = h / 2
        val uSpan = (halfW - 1) * uPS + 1
        val vSpan = (halfW - 1) * vPS + 1
        val uBase = uInitPos.toLong() + (cropTop / 2).toLong() * uRowStride + (cropLeft / 2).toLong() * uPS
        val vBase = vInitPos.toLong() + (cropTop / 2).toLong() * vRowStride + (cropLeft / 2).toLong() * vPS
        val uEnd = uBase + (halfH - 1).toLong() * uRowStride + uSpan.toLong()
        val vEnd = vBase + (halfH - 1).toLong() * vRowStride + vSpan.toLong()
        val uMax = minOf(uInitLimit, uSrc.capacity()).toLong()
        val vMax = minOf(vInitLimit, vSrc.capacity()).toLong()
        if (uBase < 0L || uEnd > uMax || vBase < 0L || vEnd > vMax) return 0L

        output.clear()

        // 1. Bulk-copy Y luma plane (single shot when tightly packed).
        val yBaseInt = yBase.toInt()
        if (yRowStride == w && yBase + w.toLong() * h.toLong() <= yMax) {
            ySrc.limit(yBaseInt + w * h)
            ySrc.position(yBaseInt)
            output.put(ySrc)
        } else {
            for (row in 0 until h) {
                val pos = yBaseInt + row * yRowStride
                ySrc.limit(pos + w)
                ySrc.position(pos)
                output.put(ySrc)
            }
        }

        // 2. Fast NV12 bulk-copy when U precedes V by 1 byte, else exact interleave.
        val uBaseInt = uBase.toInt()
        val vBaseInt = vBase.toInt()
        val uMaxInt = uMax.toInt()
        val vMaxInt = vMax.toInt()
        if (uSrc === ySrc || vSrc === ySrc) {
            if (uSrc === vSrc) {
                uSrc.limit(maxOf(uMaxInt, vMaxInt))
            } else {
                if (uSrc === ySrc) uSrc.limit(uMaxInt)
                if (vSrc === ySrc) vSrc.limit(vMaxInt)
            }
        }
        if (uPS == 2 && vPS == 2 && isNV12SemiPlanarLayout(
                halfW = halfW,
                halfH = halfH,
                uSrc = uSrc,
                uBaseInt = uBaseInt,
                uRowStride = uRowStride,
                vSrc = vSrc,
                vBaseInt = vBaseInt,
                vRowStride = vRowStride,
                hintNV12 = hintNV12
            )
        ) {
            // Android's NV12 uPlane.limit() commonly ends on the last U byte
            // (1 byte short of the trailing V byte). Bulk-copy rowBytes - 1
            // from uSrc and append the final V byte from vSrc to stay strictly
            // in bounds without bouncing through Java heap arrays.
            if (uRowStride == w && vRowStride == w) {
                val totalUV = w * halfH
                val lastV = vSrc.get(vBaseInt + (halfH - 1) * vRowStride + w - 2)
                uSrc.limit(uBaseInt + totalUV - 1)
                uSrc.position(uBaseInt)
                output.put(uSrc)
                output.put(lastV)
            } else {
                val aliasedUV = uSrc === vSrc
                for (row in 0 until halfH) {
                    val uPos = uBaseInt + row * uRowStride
                    val vPos = vBaseInt + row * vRowStride
                    if (aliasedUV) vSrc.limit(vMaxInt)
                    val lastV = vSrc.get(vPos + w - 2)
                    uSrc.limit(uPos + w - 1)
                    uSrc.position(uPos)
                    output.put(uSrc)
                    output.put(lastV)
                }
            }
            return (w.toLong() shl 32) or h.toLong()
        }

        // Exact bulk-read + primitive ByteArray UV interleave (NV21, I420, odd strides).
        val uRow = scratch.ensureU(uSpan)
        val vRow = scratch.ensureV(vSpan)
        val uvOut = scratch.ensureUV(w)
        for (row in 0 until halfH) {
            val uPos = uBaseInt + row * uRowStride
            val vPos = vBaseInt + row * vRowStride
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

    private fun isNV12SemiPlanarLayout(
        halfW: Int,
        halfH: Int,
        uSrc: ByteBuffer,
        uBaseInt: Int,
        uRowStride: Int,
        vSrc: ByteBuffer,
        vBaseInt: Int,
        vRowStride: Int,
        hintNV12: Boolean
    ): Boolean {
        if (halfW < 2 || uRowStride != vRowStride) return false
        val w = halfW * 2
        if (uRowStride < w) return false
        // Heap ByteBuffers: verify exact backing-array aliasing and +1 offset.
        if (uSrc.hasArray() || vSrc.hasArray()) {
            return uSrc.hasArray() && vSrc.hasArray() &&
                uSrc.array() === vSrc.array() &&
                (vSrc.arrayOffset() + vBaseInt) == (uSrc.arrayOffset() + uBaseInt + 1)
        }
        // Direct ByteBuffers: verify NV12 adjacency (u[2*cx+1] == v[2*cx]) across
        // deterministic sample points. Reject immediately on any mismatch.
        val rows = intArrayOf(0, halfH / 4, halfH / 2, (halfH * 3) / 4, halfH - 1)
        val cols = intArrayOf(0, (halfW - 2) / 3, ((halfW - 2) * 2) / 3, halfW - 2)
        var sawDistinguishingU = false
        for (row in rows) {
            val uRowBase = uBaseInt + row * uRowStride
            val vRowBase = vBaseInt + row * vRowStride
            for (cx in cols) {
                val uOff = uRowBase + cx * 2
                val vOff = vRowBase + cx * 2
                if (uSrc.get(uOff + 1) != vSrc.get(vOff)) {
                    return false
                }
                if (uSrc.get(uOff) != vSrc.get(vOff + 1)) {
                    sawDistinguishingU = true
                }
            }
        }
        return hintNV12 || sawDistinguishingU
    }

    // Fallback extractor for MediaCodec.getOutputBuffer(index) when
    // getOutputImage(index) returns null or produces broken planes.
    fun copyRawBufferToNV12(
        src: ByteBuffer,
        infoOffset: Int,
        infoSize: Int,
        colorFormat: Int,
        stride: Int,
        sliceHeight: Int,
        cropLeft: Int,
        cropTop: Int,
        cropRightExcl: Int,
        cropBottomExcl: Int,
        output: ByteBuffer,
        scratch: Scratch
    ): Long {
        if (!isRawCopySupported(colorFormat)) return 0L
        val w = cropRightExcl - cropLeft
        val h = cropBottomExcl - cropTop
        if (w <= 0 || h <= 0 || w % 2 != 0 || h % 2 != 0) return 0L
        if (cropLeft < 0 || cropTop < 0 || stride < w || sliceHeight < h) return 0L
        if (cropRightExcl > stride || cropBottomExcl > sliceHeight) return 0L
        if (infoOffset < 0 || infoSize <= 0) return 0L
        val infoEnd = minOf(infoOffset.toLong() + infoSize.toLong(), src.capacity().toLong())
        if (infoOffset.toLong() >= infoEnd) return 0L
        val required = w.toLong() * h.toLong() * 3L / 2L
        if (required > output.capacity().toLong()) return 0L

        if (isSemiPlanarNV12Format(colorFormat)) {
            val halfH = h / 2
            val rawYSize = stride.toLong() * sliceHeight.toLong()
            val uvCropOff = (cropTop / 2).toLong() * stride + (cropLeft / 2).toLong() * 2L
            val uvEndRel = uvCropOff + (halfH - 1).toLong() * stride + w.toLong()
            val alignedYSize = (rawYSize + QCOM_PLANE_ALIGN - 1L) and (QCOM_PLANE_ALIGN - 1L).inv()
            val yPlaneSize = if (colorFormat == COLOR_FORMAT_QCOM_PACKED_SEMI_PLANAR_32M &&
                infoOffset.toLong() + alignedYSize + uvEndRel <= infoEnd
            ) {
                alignedYSize
            } else {
                rawYSize
            }
            val yBase = infoOffset.toLong() + cropTop.toLong() * stride + cropLeft.toLong()
            val yEnd = yBase + (h - 1).toLong() * stride + w.toLong()
            val uvBase = infoOffset.toLong() + yPlaneSize + uvCropOff
            val uvEnd = uvBase + (halfH - 1).toLong() * stride + w.toLong()
            if (yBase < 0L || yEnd > infoEnd || uvBase < 0L || uvEnd > infoEnd) return 0L

            output.clear()
            val yBaseInt = yBase.toInt()
            if (stride == w && yBase + w.toLong() * h.toLong() <= infoEnd) {
                src.limit(yBaseInt + w * h)
                src.position(yBaseInt)
                output.put(src)
            } else {
                for (row in 0 until h) {
                    val pos = yBaseInt + row * stride
                    src.limit(pos + w)
                    src.position(pos)
                    output.put(src)
                }
            }
            val uvBaseInt = uvBase.toInt()
            if (stride == w && uvBase + w.toLong() * halfH.toLong() <= infoEnd) {
                src.limit(uvBaseInt + w * halfH)
                src.position(uvBaseInt)
                output.put(src)
            } else {
                for (row in 0 until halfH) {
                    val pos = uvBaseInt + row * stride
                    src.limit(pos + w)
                    src.position(pos)
                    output.put(src)
                }
            }
            return (w.toLong() shl 32) or h.toLong()
        }

        // Planar I420 (0x13): Y followed by U then V at half width/height.
        val uvStride = stride / 2
        val uvSliceHeight = sliceHeight / 2
        if (uvStride <= 0 || uvSliceHeight <= 0) return 0L
        val yPlaneSize = stride.toLong() * sliceHeight.toLong()
        val uPlaneSize = uvStride.toLong() * uvSliceHeight.toLong()
        val uPos = infoOffset.toLong() + yPlaneSize
        val vPos = uPos + uPlaneSize
        if (uPos > Int.MAX_VALUE || vPos > Int.MAX_VALUE || infoEnd > Int.MAX_VALUE) return 0L
        return interleaveYUV420ToNV12(
            w = w,
            h = h,
            cropLeft = cropLeft,
            cropTop = cropTop,
            ySrc = src,
            yInitPos = infoOffset,
            yInitLimit = infoEnd.toInt(),
            yRowStride = stride,
            yPS = 1,
            uSrc = src,
            uInitPos = uPos.toInt(),
            uInitLimit = infoEnd.toInt(),
            uRowStride = uvStride,
            uPS = 1,
            vSrc = src,
            vInitPos = vPos.toInt(),
            vInitLimit = infoEnd.toInt(),
            vRowStride = uvStride,
            vPS = 1,
            output = output,
            scratch = scratch
        )
    }

    // Sample the packed NV12 output buffer without mutating position/limit.
    fun sampleNV12(output: ByteBuffer, w: Int, h: Int): YuvSampleSummary {
        val ySize = w * h
        val uvSize = ySize / 2
        val total = ySize + uvSize
        if (w <= 0 || h <= 0 || total > output.capacity()) {
            return YuvSampleSummary("", "", hasNonBlackY = false, allZeroUV = false)
        }
        val yHex = formatBytesHex(output, 0, minOf(4, ySize), ySize)
        val uvHex = formatBytesHex(output, ySize, minOf(4, uvSize), total)

        var hasNonBlackY = false
        val ySamples = minOf(SAMPLE_GRID_POINTS, ySize)
        val yStep = maxOf(1, ySize / ySamples)
        var yi = 0
        while (yi < ySize) {
            if ((output.get(yi).toInt() and 0xFF) > BLACK_LUMA_THRESHOLD) {
                hasNonBlackY = true
                break
            }
            yi += yStep
        }

        var allZeroUV = uvSize >= 2
        if (allZeroUV) {
            val pairs = uvSize / 2
            val pairSamples = minOf(SAMPLE_GRID_POINTS / 2, pairs)
            val pairStep = maxOf(1, pairs / pairSamples)
            var pi = 0
            while (pi < pairs) {
                val base = ySize + pi * 2
                if (output.get(base).toInt() != 0 || output.get(base + 1).toInt() != 0) {
                    allZeroUV = false
                    break
                }
                pi += pairStep
            }
        }
        return YuvSampleSummary(yHex, uvHex, hasNonBlackY, allZeroUV)
    }

    fun formatBytesHex(buf: ByteBuffer, start: Int, count: Int, endLimit: Int): String {
        val safeEnd = minOf(endLimit, buf.capacity(), start + count)
        if (start < 0 || start >= safeEnd) return ""
        val sb = StringBuilder((safeEnd - start) * 3)
        for (i in start until safeEnd) {
            if (i > start) sb.append(' ')
            val v = buf.get(i).toInt() and 0xFF
            if (v < 16) sb.append('0')
            sb.append(v.toString(16))
        }
        return sb.toString()
    }
}
