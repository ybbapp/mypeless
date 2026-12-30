package dev.mygo

import java.nio.ByteBuffer

// JVM unit tests for ScreenStreamColor. Compile with ScreenStreamColor.kt and run main().
private fun assertEq(expected: Any?, actual: Any?, msg: String) {
    if (expected != actual) {
        error("$msg: expected=$expected actual=$actual")
    }
}

private fun assertBytesEq(expected: ByteArray, actual: ByteArray, msg: String) {
    if (!expected.contentEquals(actual)) {
        error("$msg: expected=${expected.joinToString(",") { (it.toInt() and 0xFF).toString() }} actual=${actual.joinToString(",") { (it.toInt() and 0xFF).toString() }}")
    }
}

private fun expectedNV12(
    w: Int,
    h: Int,
    yAt: (x: Int, y: Int) -> Byte,
    uAt: (cx: Int, cy: Int) -> Byte,
    vAt: (cx: Int, cy: Int) -> Byte
): ByteArray {
    val out = ByteArray(w * h * 3 / 2)
    for (y in 0 until h) {
        for (x in 0 until w) {
            out[y * w + x] = yAt(x, y)
        }
    }
    val uvBase = w * h
    for (cy in 0 until h / 2) {
        for (cx in 0 until w / 2) {
            out[uvBase + cy * w + cx * 2] = uAt(cx, cy)
            out[uvBase + cy * w + cx * 2 + 1] = vAt(cx, cy)
        }
    }
    return out
}

private fun readOut(buf: ByteBuffer, len: Int): ByteArray {
    val out = ByteArray(len)
    for (i in 0 until len) out[i] = buf.get(i)
    return out
}

private fun testColorNegotiation() {
    val op7p = intArrayOf(
        ScreenStreamColor.COLOR_FORMAT_QCOM_PACKED_SEMI_PLANAR_32M,
        ScreenStreamColor.COLOR_FORMAT_YUV420_PLANAR,
        ScreenStreamColor.COLOR_FORMAT_YUV420_SEMI_PLANAR,
        ScreenStreamColor.COLOR_FORMAT_YUV420_FLEXIBLE
    )
    assertEq(
        listOf(
            ScreenStreamColor.COLOR_FORMAT_YUV420_SEMI_PLANAR,
            ScreenStreamColor.COLOR_FORMAT_YUV420_PLANAR,
            ScreenStreamColor.COLOR_FORMAT_YUV420_FLEXIBLE
        ),
        ScreenStreamColor.candidateColorFormats(op7p).toList(),
        "OP7P priority must avoid 0x7fa30c04"
    )
    assertEq(
        ScreenStreamColor.COLOR_FORMAT_YUV420_SEMI_PLANAR,
        ScreenStreamColor.preferredColorFormat(op7p),
        "OP7P preferred"
    )

    val planarOnly = intArrayOf(
        ScreenStreamColor.COLOR_FORMAT_QCOM_PACKED_SEMI_PLANAR_32M,
        ScreenStreamColor.COLOR_FORMAT_YUV420_PLANAR
    )
    assertEq(
        listOf(
            ScreenStreamColor.COLOR_FORMAT_YUV420_PLANAR,
            ScreenStreamColor.COLOR_FORMAT_YUV420_FLEXIBLE
        ),
        ScreenStreamColor.candidateColorFormats(planarOnly).toList(),
        "planar-only priority"
    )

    val vendorOnly = intArrayOf(ScreenStreamColor.COLOR_FORMAT_QCOM_PACKED_SEMI_PLANAR_32M)
    assertEq(
        listOf(ScreenStreamColor.COLOR_FORMAT_YUV420_FLEXIBLE),
        ScreenStreamColor.candidateColorFormats(vendorOnly).toList(),
        "vendor-only falls back to flexible"
    )

    assertEq(
        listOf(ScreenStreamColor.COLOR_FORMAT_YUV420_FLEXIBLE),
        ScreenStreamColor.candidateColorFormats(null).toList(),
        "null caps falls back to flexible"
    )
}

private fun testInterleaveNV12AndNV21AndAliasedBuffer() {
    val w = 4
    val h = 4
    val stride = 6
    val scratch = ScreenStreamColor.Scratch()
    val yAt = { x: Int, y: Int -> (16 + y * 10 + x).toByte() }
    val uAt = { cx: Int, cy: Int -> (100 + cy * 7 + cx).toByte() }
    val vAt = { cx: Int, cy: Int -> (160 + cy * 5 + cx).toByte() }
    val expected = expectedNV12(w, h, yAt, uAt, vAt)

    val yBuf = ByteBuffer.allocateDirect(stride * h)
    for (y in 0 until h) {
        for (x in 0 until w) yBuf.put(y * stride + x, yAt(x, y))
    }

    // NV12 packed semi-planar: U0 V0 U1 V1, exact last-byte boundary on U/V planes.
    val nv12Uv = ByteBuffer.allocateDirect(stride * (h / 2))
    for (cy in 0 until h / 2) {
        for (cx in 0 until w / 2) {
            nv12Uv.put(cy * stride + cx * 2, uAt(cx, cy))
            nv12Uv.put(cy * stride + cx * 2 + 1, vAt(cx, cy))
        }
    }
    // Simulate exact Android plane limits where U ends on last U and V starts at +1.
    val uView = nv12Uv.duplicate().apply { position(0); limit(stride * (h / 2 - 1) + (w / 2 - 1) * 2 + 1) }
    val vView = nv12Uv.duplicate().apply { position(1); limit(stride * (h / 2 - 1) + (w / 2 - 1) * 2 + 2) }
    val out = ByteBuffer.allocateDirect(w * h * 3 / 2)
    val resNV12 = ScreenStreamColor.interleaveYUV420ToNV12(
        w, h, 0, 0,
        yBuf, 0, yBuf.capacity(), stride, 1,
        uView, uView.position(), uView.limit(), stride, 2,
        vView, vView.position(), vView.limit(), stride, 2,
        out, scratch
    )
    assertEq((w.toLong() shl 32) or h.toLong(), resNV12, "NV12 size")
    assertBytesEq(expected, readOut(out, expected.size), "NV12 pixels")

    // NV21 packed semi-planar: V0 U0 V1 U1 (U plane starts at offset +1, V at offset 0).
    val nv21Uv = ByteBuffer.allocateDirect(stride * (h / 2))
    for (cy in 0 until h / 2) {
        for (cx in 0 until w / 2) {
            nv21Uv.put(cy * stride + cx * 2, vAt(cx, cy))
            nv21Uv.put(cy * stride + cx * 2 + 1, uAt(cx, cy))
        }
    }
    // Intentionally pass the exact same backing ByteBuffer instance for U and V.
    val resNV21 = ScreenStreamColor.interleaveYUV420ToNV12(
        w, h, 0, 0,
        yBuf, 0, yBuf.capacity(), stride, 1,
        nv21Uv, 1, nv21Uv.capacity(), stride, 2,
        nv21Uv, 0, nv21Uv.capacity(), stride, 2,
        out, scratch
    )
    assertEq((w.toLong() shl 32) or h.toLong(), resNV21, "NV21 aliased size")
    assertBytesEq(expected, readOut(out, expected.size), "NV21 aliased pixels")
}

private fun testNV12BulkCopyBoundariesAndNV21Rejection() {
    val scratch = ScreenStreamColor.Scratch()

    // 1. Tightly packed NV12 (rowStride == w) with exact Android uPlane limit:
    // u(lim = w*h/2 - 1), missing only the very last V byte (single-shot bulk copy).
    val w = 16
    val h = 12
    val yAt = { x: Int, y: Int -> ((16 + y * 13 + x * 3) and 0xFF).toByte() }
    val uAt = { cx: Int, cy: Int -> ((40 + cy * 19 + cx * 7) and 0xFF).toByte() }
    val vAt = { cx: Int, cy: Int -> ((180 + cy * 11 + cx * 5) and 0xFF).toByte() }
    val expected = expectedNV12(w, h, yAt, uAt, vAt)

    val yBuf = ByteBuffer.allocateDirect(w * h)
    for (y in 0 until h) {
        for (x in 0 until w) yBuf.put(y * w + x, yAt(x, y))
    }
    val uvSize = w * h / 2
    val nv12Uv = ByteBuffer.allocateDirect(uvSize)
    for (cy in 0 until h / 2) {
        for (cx in 0 until w / 2) {
            nv12Uv.put(cy * w + cx * 2, uAt(cx, cy))
            nv12Uv.put(cy * w + cx * 2 + 1, vAt(cx, cy))
        }
    }
    val uTight = nv12Uv.duplicate().apply { position(0); limit(uvSize - 1) }
    val vTight = nv12Uv.duplicate().apply { position(1); limit(uvSize) }
    val out = ByteBuffer.allocateDirect(w * h * 3 / 2)
    val resTight = ScreenStreamColor.interleaveYUV420ToNV12(
        w, h, 0, 0,
        yBuf, 0, yBuf.capacity(), w, 1,
        uTight, uTight.position(), uTight.limit(), w, 2,
        vTight, vTight.position(), vTight.limit(), w, 2,
        out, scratch,
        hintNV12 = true
    )
    assertEq((w.toLong() shl 32) or h.toLong(), resTight, "NV12 tight bulk-copy size")
    assertBytesEq(expected, readOut(out, expected.size), "NV12 tight bulk-copy pixels (lim=w*h/2-1)")

    // Also pass the exact same direct ByteBuffer object for U and V (aliased).
    val resTightAliased = ScreenStreamColor.interleaveYUV420ToNV12(
        w, h, 0, 0,
        yBuf, 0, yBuf.capacity(), w, 1,
        nv12Uv, 0, uvSize - 1, w, 2,
        nv12Uv, 1, uvSize, w, 2,
        out, scratch
    )
    assertEq((w.toLong() shl 32) or h.toLong(), resTightAliased, "NV12 aliased tight size")
    assertBytesEq(expected, readOut(out, expected.size), "NV12 aliased tight pixels")

    // 2. Padded rowStride + non-zero cropRect on direct NV12 (row-by-row bulk copy).
    val fullW = 24
    val fullH = 16
    val cropLeft = 4
    val cropTop = 2
    val yPad = ByteBuffer.allocateDirect(fullW * fullH)
    for (y in 0 until fullH) {
        for (x in 0 until fullW) yPad.put(y * fullW + x, ((y * 17 + x * 5) and 0xFF).toByte())
    }
    val uvPadSize = fullW * fullH / 2
    val uvPad = ByteBuffer.allocateDirect(uvPadSize)
    for (cy in 0 until fullH / 2) {
        for (cx in 0 until fullW / 2) {
            uvPad.put(cy * fullW + cx * 2, ((60 + cy * 13 + cx * 9) and 0xFF).toByte())
            uvPad.put(cy * fullW + cx * 2 + 1, ((150 + cy * 7 + cx * 11) and 0xFF).toByte())
        }
    }
    val expectedCrop = expectedNV12(
        w, h,
        { x, y -> (((y + cropTop) * 17 + (x + cropLeft) * 5) and 0xFF).toByte() },
        { cx, cy -> ((60 + (cy + cropTop / 2) * 13 + (cx + cropLeft / 2) * 9) and 0xFF).toByte() },
        { cx, cy -> ((150 + (cy + cropTop / 2) * 7 + (cx + cropLeft / 2) * 11) and 0xFF).toByte() }
    )
    val uPad = uvPad.duplicate().apply { position(0); limit(uvPadSize - 1) }
    val vPad = uvPad.duplicate().apply { position(1); limit(uvPadSize) }
    val resCrop = ScreenStreamColor.interleaveYUV420ToNV12(
        w, h, cropLeft, cropTop,
        yPad, 0, yPad.capacity(), fullW, 1,
        uPad, uPad.position(), uPad.limit(), fullW, 2,
        vPad, vPad.position(), vPad.limit(), fullW, 2,
        out, scratch,
        hintNV12 = true
    )
    assertEq((w.toLong() shl 32) or h.toLong(), resCrop, "NV12 padded crop size")
    assertBytesEq(expectedCrop, readOut(out, expectedCrop.size), "NV12 padded crop pixels")

    // 3. NV21 on direct ByteBuffer must NEVER take the NV12 bulk-copy path (even with hintNV12=true).
    val nv21Uv = ByteBuffer.allocateDirect(uvSize)
    for (cy in 0 until h / 2) {
        for (cx in 0 until w / 2) {
            nv21Uv.put(cy * w + cx * 2, vAt(cx, cy))
            nv21Uv.put(cy * w + cx * 2 + 1, uAt(cx, cy))
        }
    }
    val uNv21 = nv21Uv.duplicate().apply { position(1); limit(uvSize) }
    val vNv21 = nv21Uv.duplicate().apply { position(0); limit(uvSize - 1) }
    val resNv21 = ScreenStreamColor.interleaveYUV420ToNV12(
        w, h, 0, 0,
        yBuf, 0, yBuf.capacity(), w, 1,
        uNv21, uNv21.position(), uNv21.limit(), w, 2,
        vNv21, vNv21.position(), vNv21.limit(), w, 2,
        out, scratch,
        hintNV12 = true
    )
    assertEq((w.toLong() shl 32) or h.toLong(), resNv21, "direct NV21 size")
    assertBytesEq(expected, readOut(out, expected.size), "direct NV21 must preserve U/V order")

    // 4. Separate direct U/V buffers where only byte 0 matches (u[1] == v[0]) must NOT bulk-copy.
    val uSep = ByteBuffer.allocateDirect(uvSize)
    val vSep = ByteBuffer.allocateDirect(uvSize)
    for (cy in 0 until h / 2) {
        for (cx in 0 until w / 2) {
            uSep.put(cy * w + cx * 2, uAt(cx, cy))
            uSep.put(cy * w + cx * 2 + 1, if (cx == 0 && cy == 0) vAt(0, 0) else 0x55.toByte())
            vSep.put(cy * w + cx * 2, vAt(cx, cy))
            vSep.put(cy * w + cx * 2 + 1, 0x33.toByte())
        }
    }
    val resSep = ScreenStreamColor.interleaveYUV420ToNV12(
        w, h, 0, 0,
        yBuf, 0, yBuf.capacity(), w, 1,
        uSep, 0, uvSize - 1, w, 2,
        vSep, 0, uvSize - 1, w, 2,
        out, scratch,
        hintNV12 = true
    )
    assertEq((w.toLong() shl 32) or h.toLong(), resSep, "separate U/V size")
    assertBytesEq(expected, readOut(out, expected.size), "separate U/V must not mis-use bulk copy")

    // 5. Uniform solid chroma NV12 with hintNV12=true produces exact output.
    val solidU = { _: Int, _: Int -> 128.toByte() }
    val solidV = { _: Int, _: Int -> 148.toByte() }
    val solidUv = ByteBuffer.allocateDirect(uvSize)
    for (i in 0 until uvSize step 2) {
        solidUv.put(i, 128.toByte())
        solidUv.put(i + 1, 148.toByte())
    }
    val resSolid = ScreenStreamColor.interleaveYUV420ToNV12(
        w, h, 0, 0,
        yBuf, 0, yBuf.capacity(), w, 1,
        solidUv, 0, uvSize - 1, w, 2,
        solidUv, 1, uvSize, w, 2,
        out, scratch,
        hintNV12 = true
    )
    assertEq((w.toLong() shl 32) or h.toLong(), resSolid, "solid NV12 size")
    assertBytesEq(expectedNV12(w, h, yAt, solidU, solidV), readOut(out, expected.size), "solid NV12 pixels")
}

private fun testInterleaveI420WithCropRect() {
    val fullW = 8
    val fullH = 6
    val cropLeft = 2
    val cropTop = 2
    val w = 4
    val h = 4
    val scratch = ScreenStreamColor.Scratch()

    val yFull = ByteBuffer.allocate(fullW * fullH)
    for (y in 0 until fullH) {
        for (x in 0 until fullW) yFull.put(y * fullW + x, (y * 20 + x).toByte())
    }
    val uvStride = fullW / 2
    val uFull = ByteBuffer.allocate(uvStride * (fullH / 2))
    val vFull = ByteBuffer.allocate(uvStride * (fullH / 2))
    for (cy in 0 until fullH / 2) {
        for (cx in 0 until uvStride) {
            uFull.put(cy * uvStride + cx, (80 + cy * 10 + cx).toByte())
            vFull.put(cy * uvStride + cx, (170 + cy * 10 + cx).toByte())
        }
    }
    val expected = expectedNV12(
        w, h,
        { x, y -> ((y + cropTop) * 20 + (x + cropLeft)).toByte() },
        { cx, cy -> (80 + (cy + cropTop / 2) * 10 + (cx + cropLeft / 2)).toByte() },
        { cx, cy -> (170 + (cy + cropTop / 2) * 10 + (cx + cropLeft / 2)).toByte() }
    )
    val out = ByteBuffer.allocate(w * h * 3 / 2)
    val res = ScreenStreamColor.interleaveYUV420ToNV12(
        w, h, cropLeft, cropTop,
        yFull, 0, yFull.capacity(), fullW, 1,
        uFull, 0, uFull.capacity(), uvStride, 1,
        vFull, 0, vFull.capacity(), uvStride, 1,
        out, scratch
    )
    assertEq((w.toLong() shl 32) or h.toLong(), res, "I420 crop size")
    assertBytesEq(expected, readOut(out, expected.size), "I420 crop pixels")

    // Bounds check: truncated V buffer must return 0L instead of throwing.
    val bad = ScreenStreamColor.interleaveYUV420ToNV12(
        w, h, cropLeft, cropTop,
        yFull, 0, yFull.capacity(), fullW, 1,
        uFull, 0, uFull.capacity(), uvStride, 1,
        vFull, 0, vFull.capacity() - 3, uvStride, 1,
        out, scratch
    )
    assertEq(0L, bad, "truncated V buffer must return 0L")
}

private fun testRawBufferCopyFormats() {
    val scratch = ScreenStreamColor.Scratch()

    // 1. QOMX 0x7fa30c04 with stride=128, sliceHeight=32 (Y plane=4096 aligned).
    val stride = 128
    val sliceHeight = 32
    val w = 4
    val h = 4
    val yPlaneSize = stride * sliceHeight // 4096 (already 4K aligned)
    val rawQcom = ByteBuffer.allocate(yPlaneSize + stride * (sliceHeight / 2))
    val yAt = { x: Int, y: Int -> (30 + y * 9 + x).toByte() }
    val uAt = { cx: Int, cy: Int -> (110 + cy * 8 + cx).toByte() }
    val vAt = { cx: Int, cy: Int -> (145 + cy * 6 + cx).toByte() }
    for (y in 0 until h) {
        for (x in 0 until w) rawQcom.put(y * stride + x, yAt(x, y))
    }
    for (cy in 0 until h / 2) {
        for (cx in 0 until w / 2) {
            rawQcom.put(yPlaneSize + cy * stride + cx * 2, uAt(cx, cy))
            rawQcom.put(yPlaneSize + cy * stride + cx * 2 + 1, vAt(cx, cy))
        }
    }
    val out = ByteBuffer.allocate(w * h * 3 / 2)
    val resQcom = ScreenStreamColor.copyRawBufferToNV12(
        rawQcom, 0, rawQcom.capacity(),
        ScreenStreamColor.COLOR_FORMAT_QCOM_PACKED_SEMI_PLANAR_32M,
        stride, sliceHeight, 0, 0, w, h,
        out, scratch
    )
    assertEq((w.toLong() shl 32) or h.toLong(), resQcom, "QCOM 0x7fa30c04 raw size")
    assertBytesEq(expectedNV12(w, h, yAt, uAt, vAt), readOut(out, w * h * 3 / 2), "QCOM 0x7fa30c04 raw pixels")

    // 2. QOMX 0x7fa30c04 with unaligned rawYSize padded up to 4096 boundary.
    val unalignedStride = 16
    val unalignedSlice = 8 // 128 bytes -> aligned to 4096
    val alignedOff = 4096
    val rawPadded = ByteBuffer.allocate(alignedOff + unalignedStride * 4)
    for (y in 0 until h) {
        for (x in 0 until w) rawPadded.put(y * unalignedStride + x, yAt(x, y))
    }
    for (cy in 0 until h / 2) {
        for (cx in 0 until w / 2) {
            rawPadded.put(alignedOff + cy * unalignedStride + cx * 2, uAt(cx, cy))
            rawPadded.put(alignedOff + cy * unalignedStride + cx * 2 + 1, vAt(cx, cy))
        }
    }
    val resPadded = ScreenStreamColor.copyRawBufferToNV12(
        rawPadded, 0, rawPadded.capacity(),
        ScreenStreamColor.COLOR_FORMAT_QCOM_PACKED_SEMI_PLANAR_32M,
        unalignedStride, unalignedSlice, 0, 0, w, h,
        out, scratch
    )
    assertEq((w.toLong() shl 32) or h.toLong(), resPadded, "QCOM 4K-aligned size")
    assertBytesEq(expectedNV12(w, h, yAt, uAt, vAt), readOut(out, w * h * 3 / 2), "QCOM 4K-aligned pixels")

    // 3. Planar I420 (0x13) raw buffer with crop and non-zero infoOffset.
    val off = 10
    val pStride = 8
    val pSlice = 6
    val rawI420 = ByteBuffer.allocate(off + pStride * pSlice * 3 / 2)
    val yOff = off
    val uOff = yOff + pStride * pSlice
    val vOff = uOff + (pStride / 2) * (pSlice / 2)
    for (y in 0 until h) {
        for (x in 0 until w) rawI420.put(yOff + (y + 2) * pStride + (x + 2), yAt(x, y))
    }
    for (cy in 0 until h / 2) {
        for (cx in 0 until w / 2) {
            rawI420.put(uOff + (cy + 1) * (pStride / 2) + (cx + 1), uAt(cx, cy))
            rawI420.put(vOff + (cy + 1) * (pStride / 2) + (cx + 1), vAt(cx, cy))
        }
    }
    val resI420 = ScreenStreamColor.copyRawBufferToNV12(
        rawI420, off, rawI420.capacity() - off,
        ScreenStreamColor.COLOR_FORMAT_YUV420_PLANAR,
        pStride, pSlice, 2, 2, 6, 6,
        out, scratch
    )
    assertEq((w.toLong() shl 32) or h.toLong(), resI420, "I420 raw size")
    assertBytesEq(expectedNV12(w, h, yAt, uAt, vAt), readOut(out, w * h * 3 / 2), "I420 raw pixels")
}

private fun testSampleNV12AndFallbackSelection() {
    val w = 8
    val h = 8
    val buf = ByteBuffer.allocate(w * h * 3 / 2)
    // Green-screen corruption signature: non-black Y, UV all 0x00.
    for (i in 0 until w * h) buf.put(i, 0x70)
    val green = ScreenStreamColor.sampleNV12(buf, w, h)
    assertEq(true, green.hasNonBlackY, "green hasNonBlackY")
    assertEq(true, green.allZeroUV, "green allZeroUV")
    assertEq("70 70 70 70", green.yHex, "green yHex")
    assertEq("00 00 00 00", green.uvHex, "green uvHex")

    // Pure black limited-range frame: Y=16, UV=128 (NOT green-screen).
    for (i in 0 until w * h) buf.put(i, 16)
    for (i in w * h until buf.capacity()) buf.put(i, 0x80.toByte())
    val black = ScreenStreamColor.sampleNV12(buf, w, h)
    assertEq(false, black.hasNonBlackY, "black hasNonBlackY")
    assertEq(false, black.allZeroUV, "black allZeroUV")

    // Normal colored frame: Y=100, UV=0x80/0x90.
    for (i in 0 until w * h) buf.put(i, 100)
    for (i in w * h until buf.capacity() step 2) {
        buf.put(i, 0x80.toByte())
        buf.put(i + 1, 0x90.toByte())
    }
    val normal = ScreenStreamColor.sampleNV12(buf, w, h)
    assertEq(true, normal.hasNonBlackY, "normal hasNonBlackY")
    assertEq(false, normal.allZeroUV, "normal allZeroUV")
    assertEq("80 90 80 90", normal.uvHex, "normal uvHex")

    // Fallback decoder selection avoids blocked hardware codec and picks c2.android.hevc.decoder.
    val candidates = listOf(
        ScreenStreamColor.CodecCandidate("OMX.qcom.video.decoder.hevc", isSoftwareOnly = false, isVendor = true),
        ScreenStreamColor.CodecCandidate("c2.android.hevc.decoder", isSoftwareOnly = true, isVendor = false),
        ScreenStreamColor.CodecCandidate("OMX.google.hevc.decoder", isSoftwareOnly = true, isVendor = false)
    )
    assertEq(
        "c2.android.hevc.decoder",
        ScreenStreamColor.chooseFallbackDecoderName("video/hevc", candidates, setOf("OMX.qcom.video.decoder.hevc")),
        "fallback picks c2.android.hevc.decoder"
    )
    assertEq(
        "OMX.google.hevc.decoder",
        ScreenStreamColor.chooseFallbackDecoderName(
            "video/hevc",
            candidates,
            setOf("OMX.qcom.video.decoder.hevc", "c2.android.hevc.decoder")
        ),
        "fallback picks next software decoder"
    )
    assertEq(
        null,
        ScreenStreamColor.chooseFallbackDecoderName(
            "video/hevc",
            candidates,
            candidates.map { it.name }.toSet()
        ),
        "fallback returns null when all blocked"
    )
}

fun main() {
    testColorNegotiation()
    testInterleaveNV12AndNV21AndAliasedBuffer()
    testNV12BulkCopyBoundariesAndNV21Rejection()
    testInterleaveI420WithCropRect()
    testRawBufferCopyFormats()
    testSampleNV12AndFallbackSelection()
    println("ScreenStreamColorTest: PASS")
}
