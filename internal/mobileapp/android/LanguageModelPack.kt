package dev.mygo

import java.io.File
import java.io.RandomAccessFile
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.nio.channels.FileChannel
import java.security.MessageDigest

/**
 * Pure Kotlin zero-copy `mmap` reader for `MLM1` 3-gram language model packs (`lm-zh.pack`).
 *
 * Matches Go `internal/imepack/lm.go` bit-for-bit:
 * - Fixed 96-byte little-endian header + 4-byte-aligned Struct-of-Arrays (SoA) sections.
 * - O(1) header, alignment, section bounds, and sentinel verification on `open(file)`
 *   (no full-file SHA-256 scan on open; streaming 64 KiB SHA-256 runs once on install).
 * - Exact Katz/Kneser-Ney backoff for 2-gram (`score2Q`) and 3-gram (`score3Q`) queries,
 *   plus mathematical floor-division `transitionBoost` ([0, 560]) and `trigramDelta` ([-256, +384]).
 */
internal class LanguageModelPack(
    buffer: ByteBuffer,
    verifySha: Boolean = false
) {
    companion object {
        const val MAGIC = "MLM1"
        const val HEADER_BYTES = 96
        const val VERSION = 1
        const val PROB_SCALE = 3000
        const val MISSING: Short = Short.MIN_VALUE // -32768

        const val MAX_BYTES = 68 * 1024 * 1024
        const val MAX_UNIGRAMS = 1_000_000
        const val MAX_BIGRAMS = 8_000_000
        const val MAX_TRIGRAMS = 8_000_000

        private const val UNIGRAM_ROW_BYTES = 16
        private const val SHA_CHUNK_BYTES = 64 * 1024

        private fun align4(n: Long): Long = (n + 3L) and 3L.inv()

        /**
         * Mathematical floor division matching Go `floorDiv` in `internal/imepack/lm.go`
         * for negative numerators (with positive denominator).
         */
        internal fun floorDiv(num: Long, den: Long): Long {
            var q = num / den
            if (num < 0L && num % den != 0L) {
                q--
            }
            return q
        }

        internal fun transitionBoostForScore2Q(score2Q: Int): Int {
            val boost = floorDiv((score2Q.toLong() + 15000L) * 560L, 15000L)
            return when {
                boost < 0L -> 0
                boost > 560L -> 560
                else -> boost.toInt()
            }
        }

        internal fun trigramDeltaForDiff(diff: Int): Int {
            val delta = floorDiv(diff.toLong() * 212L, PROB_SCALE.toLong())
            return when {
                delta < -256L -> -256
                delta > 384L -> 384
                else -> delta.toInt()
            }
        }

        fun map(
            channel: FileChannel,
            offset: Long,
            size: Long,
            verifySha: Boolean = false
        ): LanguageModelPack {
            require(size in HEADER_BYTES.toLong()..MAX_BYTES.toLong()) {
                "MLM1 size out of range: $size"
            }
            require(offset >= 0L && offset <= channel.size() - size) {
                "MLM1 map range out of bounds"
            }
            return LanguageModelPack(
                channel.map(FileChannel.MapMode.READ_ONLY, offset, size),
                verifySha = verifySha
            )
        }

        fun open(file: File, verifySha: Boolean = false): LanguageModelPack =
            RandomAccessFile(file, "r").use {
                map(it.channel, 0L, it.length(), verifySha = verifySha)
            }
    }

    private val data: ByteBuffer = buffer.slice().asReadOnlyBuffer().order(ByteOrder.LITTLE_ENDIAN)

    val unigramCount: Int
    val bigramCount: Int
    val tgParentCount: Int
    val trigramCount: Int
    val poolBytes: Int
    val probScale: Short
    val unkProbQ: Short

    private val offUni: Int
    private val offPool: Int
    private val offBgW2: Int
    private val offBgProb: Int
    private val offTpBgIdx: Int
    private val offTpTgStart: Int
    private val offTpBo: Int
    private val offTgW3: Int
    private val offTgProb: Int

    private fun u16(at: Int): Int = data.getShort(at).toInt() and 0xFFFF
    private fun i16(at: Int): Short = data.getShort(at)
    private fun u32(at: Int): Long = data.getInt(at).toLong() and 0xFFFFFFFFL
    private fun i32(at: Int): Int = data.getInt(at)

    init {
        val size = data.limit()
        require(size in HEADER_BYTES..MAX_BYTES) { "Invalid MLM1 size: $size" }
        require(
            data.get(0) == 'M'.code.toByte() &&
                data.get(1) == 'L'.code.toByte() &&
                data.get(2) == 'M'.code.toByte() &&
                data.get(3) == '1'.code.toByte()
        ) { "Invalid MLM1 magic" }
        require(u16(4) == VERSION && u16(6) == 0) { "Unsupported MLM1 version/flags" }

        val fileBytes = u32(8)
        require(fileBytes == size.toLong() && fileBytes % 4L == 0L) { "Invalid MLM1 fileBytes" }

        val vCount = u32(12)
        val bCount = u32(16)
        val pCount = u32(20)
        val tCount = u32(24)
        val pBytes = u32(28)
        val scale = i16(32)
        val unkQ = i16(34)

        require(
            vCount in 1L..MAX_UNIGRAMS.toLong() &&
                bCount <= MAX_BIGRAMS.toLong() &&
                pCount <= bCount &&
                tCount <= MAX_TRIGRAMS.toLong() &&
                pBytes % 4L == 0L
        ) { "Invalid MLM1 counts" }
        require(scale == PROB_SCALE.toShort() && unkQ <= 0 && unkQ != MISSING) {
            "Invalid MLM1 quantization header"
        }
        for (i in 36 until 64) {
            require(data.get(i).toInt() == 0) { "Non-zero reserved MLM1 header byte at $i" }
        }

        val uniOff = HEADER_BYTES.toLong()
        val poolOff = uniOff + (vCount + 1L) * UNIGRAM_ROW_BYTES.toLong()
        val bgW2Off = poolOff + pBytes
        val bgProbOff = bgW2Off + bCount * 4L
        val tpBgIdxOff = bgProbOff + align4(bCount * 2L)
        val tpTgStartOff = tpBgIdxOff + pCount * 4L
        val tpBoOff = tpTgStartOff + (pCount + 1L) * 4L
        val tgW3Off = tpBoOff + align4(pCount * 2L)
        val tgProbOff = tgW3Off + tCount * 4L
        val total = tgProbOff + align4(tCount * 2L)
        require(total == fileBytes) { "MLM1 section layout size mismatch" }

        // O(1) sentinel rows & alignment padding checks matching Go OpenLM.
        val sentinelUniOff = (uniOff + vCount * UNIGRAM_ROW_BYTES.toLong()).toInt()
        for (i in 0 until 12) {
            require(data.get(sentinelUniOff + i).toInt() == 0) { "Non-zero MLM1 unigram sentinel" }
        }
        require(u32(sentinelUniOff + 12) == bCount) { "MLM1 unigram sentinel bgStart mismatch" }
        require(u32(uniOff.toInt() + 12) == 0L) { "MLM1 first unigram bgStart must be 0" }
        require(
            u32(tpTgStartOff.toInt()) == 0L &&
                u32((tpTgStartOff + pCount * 4L).toInt()) == tCount
        ) { "MLM1 tpTgStart sentinels invalid" }
        if ((bCount and 1L) == 1L) {
            require(u16((bgProbOff + bCount * 2L).toInt()) == 0) { "Non-zero MLM1 bgProbQ pad" }
        }
        if ((pCount and 1L) == 1L) {
            require(u16((tpBoOff + pCount * 2L).toInt()) == 0) { "Non-zero MLM1 tpBoQ pad" }
        }
        if ((tCount and 1L) == 1L) {
            require(u16((tgProbOff + tCount * 2L).toInt()) == 0) { "Non-zero MLM1 tgProbQ pad" }
        }

        if (verifySha) {
            verifyEmbeddedSha256(size)
        }

        unigramCount = vCount.toInt()
        bigramCount = bCount.toInt()
        tgParentCount = pCount.toInt()
        trigramCount = tCount.toInt()
        poolBytes = pBytes.toInt()
        probScale = scale
        unkProbQ = unkQ

        offUni = uniOff.toInt()
        offPool = poolOff.toInt()
        offBgW2 = bgW2Off.toInt()
        offBgProb = bgProbOff.toInt()
        offTpBgIdx = tpBgIdxOff.toInt()
        offTpTgStart = tpTgStartOff.toInt()
        offTpBo = tpBoOff.toInt()
        offTgW3 = tgW3Off.toInt()
        offTgProb = tgProbOff.toInt()
    }

    private fun verifyEmbeddedSha256(size: Int) {
        val md = MessageDigest.getInstance("SHA-256")
        val view = data.duplicate()
        val head = ByteArray(64)
        view.position(0)
        view.get(head)
        md.update(head)
        md.update(ByteArray(32))
        val expected = ByteArray(32)
        view.position(64)
        view.get(expected)
        view.position(HEADER_BYTES)
        val chunk = ByteArray(minOf(SHA_CHUNK_BYTES, maxOf(1, size - HEADER_BYTES)))
        var remaining = size - HEADER_BYTES
        while (remaining > 0) {
            val n = minOf(remaining, chunk.size)
            view.get(chunk, 0, n)
            md.update(chunk, 0, n)
            remaining -= n
        }
        val actual = md.digest()
        require(actual.contentEquals(expected)) { "MLM1 embedded SHA-256 mismatch" }
    }

    private fun uniRow(w: Int): Int = offUni + w * UNIGRAM_ROW_BYTES

    /** Returns the UTF-8 string for unigram ID [w], or "" if out of bounds. */
    fun wordText(w: Int): String {
        if (w !in 0 until unigramCount) return ""
        val row = uniRow(w)
        val textOff = u32(row)
        val textLen = u16(row + 4)
        if (textLen == 0 || textOff + textLen.toLong() > poolBytes.toLong()) return ""
        val bytes = ByteArray(textLen)
        val view = data.duplicate()
        view.position(offPool + textOff.toInt())
        view.get(bytes)
        return bytes.decodeToString(throwOnInvalidSequence = false)
    }

    /** Returns quantized log10 unigram probability for [w], or [unkProbQ] if OOV. */
    fun unigramProbQ(w: Int): Short {
        if (w !in 0 until unigramCount) return unkProbQ
        return i16(uniRow(w) + 8)
    }

    /** Returns quantized log10 unigram backoff weight for [w], or 0 if OOV. */
    fun unigramBOQ(w: Int): Short {
        if (w !in 0 until unigramCount) return 0
        return i16(uniRow(w) + 10)
    }

    private fun compareUnigramUtf8(w: Int, targetUtf8: ByteArray): Int {
        val row = uniRow(w)
        val textOff = u32(row)
        val textLen = u16(row + 4)
        if (textOff + textLen.toLong() > poolBytes.toLong()) return -1
        val start = offPool + textOff.toInt()
        val minLen = minOf(textLen, targetUtf8.size)
        for (i in 0 until minLen) {
            val a = data.get(start + i).toInt() and 0xFF
            val b = targetUtf8[i].toInt() and 0xFF
            if (a != b) return a - b
        }
        return textLen - targetUtf8.size
    }

    /** Looks up [text] via binary search over the sorted unigram table. Returns -1 if OOV. */
    fun wordID(text: String): Int {
        if (text.isEmpty() || unigramCount == 0) return -1
        val targetUtf8 = text.toByteArray(Charsets.UTF_8)
        var lo = 0
        var hi = unigramCount - 1
        while (lo <= hi) {
            val mid = (lo + hi) ushr 1
            val cmp = compareUnigramUtf8(mid, targetUtf8)
            when {
                cmp == 0 -> return mid
                cmp < 0 -> lo = mid + 1
                else -> hi = mid - 1
            }
        }
        return -1
    }

    /** Returns the bigram row index for ([w1], [w2]), or -1 if absent. */
    fun bigramIndex(w1: Int, w2: Int): Int {
        if (w1 !in 0 until unigramCount || w2 !in 0 until unigramCount) return -1
        val lo = u32(uniRow(w1) + 12).toInt()
        val hi = u32(uniRow(w1 + 1) + 12).toInt()
        if (lo < 0 || lo >= hi || hi > bigramCount) return -1
        var l = lo
        var r = hi - 1
        while (l <= r) {
            val mid = (l + r) ushr 1
            val cur = i32(offBgW2 + mid * 4)
            when {
                cur == w2 -> return mid
                cur < w2 -> l = mid + 1
                else -> r = mid - 1
            }
        }
        return -1
    }

    private fun findTrigramParent(bIdx: Int): Int {
        var l = 0
        var r = tgParentCount - 1
        while (l <= r) {
            val mid = (l + r) ushr 1
            val cur = i32(offTpBgIdx + mid * 4)
            when {
                cur == bIdx -> return mid
                cur < bIdx -> l = mid + 1
                else -> r = mid - 1
            }
        }
        return -1
    }

    /** Returns quantized log10 P(w2 | w1) (scale 3000) with Katz/KN backoff. */
    fun score2Q(w1: Int, w2: Int): Int {
        val bIdx = bigramIndex(w1, w2)
        if (bIdx >= 0) {
            return i16(offBgProb + bIdx * 2).toInt()
        }
        return unigramBOQ(w1).toInt() + unigramProbQ(w2).toInt()
    }

    /**
     * Returns quantized log10 P(w3 | w1, w2) (scale 3000) using a precomputed [score2Q_w2_w3]
     * to avoid duplicate bigram lookups inside the decoder loop.
     */
    internal fun score3QWithScore2Q(w1: Int, w2: Int, w3: Int, score2Q_w2_w3: Int): Int {
        if (w1 in 0 until unigramCount && w2 in 0 until unigramCount && w3 in 0 until unigramCount) {
            val bIdx = bigramIndex(w1, w2)
            if (bIdx >= 0) {
                val pIdx = findTrigramParent(bIdx)
                if (pIdx >= 0) {
                    val lo = u32(offTpTgStart + pIdx * 4).toInt()
                    val hi = u32(offTpTgStart + (pIdx + 1) * 4).toInt()
                    if (lo in 0 until hi && hi <= trigramCount) {
                        var l = lo
                        var r = hi - 1
                        while (l <= r) {
                            val mid = (l + r) ushr 1
                            val cur = i32(offTgW3 + mid * 4)
                            when {
                                cur == w3 -> return i16(offTgProb + mid * 2).toInt()
                                cur < w3 -> l = mid + 1
                                else -> r = mid - 1
                            }
                        }
                    }
                    return i16(offTpBo + pIdx * 2).toInt() + score2Q_w2_w3
                }
            }
        }
        return score2Q_w2_w3
    }

    /** Returns quantized log10 P(w3 | w1, w2) (scale 3000) with Katz/KN backoff. */
    fun score3Q(w1: Int, w2: Int, w3: Int): Int =
        score3QWithScore2Q(w1, w2, w3, score2Q(w2, w3))

    /**
     * Converts `score2Q(prev, cur)` into the decoder's Viterbi transition boost in `[0, 560]`:
     * `clamp(floor((score2Q + 15000) * 560 / 15000), 0, 560)`.
     * Returns 0 when either word is OOV (`< 0` or `>= unigramCount`).
     */
    fun transitionBoost(prev: Int, cur: Int): Int {
        if (prev !in 0 until unigramCount || cur !in 0 until unigramCount) return 0
        return transitionBoostForScore2Q(score2Q(prev, cur))
    }

    /**
     * Computes 3-gram lift over 2-gram in `[-256, +384]`:
     * `clamp(floor((score3Q(prev2, prev1, cur) - score2Q(prev1, cur)) * 212 / 3000), -256, 384)`.
     * Returns 0 when any word is OOV.
     */
    fun trigramDelta(prev2: Int, prev1: Int, cur: Int): Int {
        if (
            prev2 !in 0 until unigramCount ||
            prev1 !in 0 until unigramCount ||
            cur !in 0 until unigramCount
        ) return 0
        val s2 = score2Q(prev1, cur)
        val s3 = score3QWithScore2Q(prev2, prev1, cur, s2)
        return trigramDeltaForDiff(s3 - s2)
    }
}
