package dev.mygo

import java.io.File
import java.io.RandomAccessFile
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.nio.channels.FileChannel
import java.security.MessageDigest

/**
 * Pure Kotlin reader for MPA1 cross-word association sidecar packs (`assoc-zh.pack`).
 *
 * Binary layout (little-endian, no implicit padding):
 * - Header (64B):
 *   [0..4]   "MPA1" ASCII magic
 *   [4..6]   u16(1) format
 *   [6..8]   u16(0) flags
 *   [8..12]  u32(fileBytes) (64..16 MiB)
 *   [12..16] u32(sourcesCount)
 *   [16..20] u32(edgesCount)
 *   [20..24] u32(poolBytes)
 *   [24..32] zeros (8B)
 *   [32..64] SHA-256 of entire file with bytes [32..64] zeroed
 * - Sources (sourcesCount * 12B):
 *   off32, len16, edgeStart32, edgeCount16 (sorted strictly ascending by source UTF-8 byte order)
 * - Edges (edgesCount * 8B):
 *   targetOff32, targetLen16, weight16 (<= 16 per source, descending by weight)
 * - Pool (poolBytes): UTF-8 string pool
 */
internal class AssocPack(buffer: ByteBuffer) {
    companion object {
        const val HEADER_BYTES = 64
        const val MAX_BYTES = 16 * 1024 * 1024
        const val MAX_EDGES_PER_SOURCE = 16

        fun map(channel: FileChannel, offset: Long, size: Long): AssocPack {
            require(size in HEADER_BYTES.toLong()..MAX_BYTES.toLong())
            require(offset >= 0 && offset <= channel.size() - size)
            return AssocPack(channel.map(FileChannel.MapMode.READ_ONLY, offset, size))
        }

        fun open(file: File): AssocPack = RandomAccessFile(file, "r").use {
            map(it.channel, 0, it.length())
        }
    }

    private val data = buffer.slice().asReadOnlyBuffer().order(ByteOrder.LITTLE_ENDIAN)
    private fun byte(at: Int) = data.get(at).toInt() and 255
    private fun short(at: Int) = data.getShort(at).toInt() and 65535
    private fun uint(at: Int) = data.getInt(at).toLong() and 0xffffffffL
    private fun index(at: Int) = data.getInt(at).also { require(it >= 0) }
    private fun bytes(at: Int, length: Int) = ByteArray(length).also {
        val view = data.duplicate()
        view.position(at)
        view.get(it)
    }

    val sha: String
    val sourcesCount: Int
    val edgesCount: Int
    private val poolBytes: Int
    private val edgeTable: Int
    private val pool: Int

    init {
        val size = data.limit()
        require(size in HEADER_BYTES..MAX_BYTES)
        require(String(bytes(0, 4), Charsets.US_ASCII) == "MPA1")
        require(short(4) == 1 && short(6) == 0)
        require(uint(8) == size.toLong())
        require((24 until 32).all { byte(it) == 0 })
        val sCount = uint(12)
        val eCount = uint(16)
        val pBytes = uint(20)
        require(HEADER_BYTES.toLong() + 12L * sCount + 8L * eCount + pBytes == size.toLong())

        val hash = MessageDigest.getInstance("SHA-256")
        hash.update(bytes(0, 32))
        hash.update(ByteArray(32))
        val payload = data.duplicate()
        payload.position(HEADER_BYTES)
        hash.update(payload)
        val digest = hash.digest()
        require(digest.contentEquals(bytes(32, 32)))
        sha = digest.joinToString("") { (it.toInt() and 255).toString(16).padStart(2, '0') }

        sourcesCount = index(12)
        edgesCount = index(16)
        poolBytes = index(20)
        edgeTable = HEADER_BYTES + sourcesCount * 12
        pool = edgeTable + edgesCount * 8
        validate()
    }

    private fun sourceRow(id: Int) = HEADER_BYTES + id * 12
    private fun edgeRow(id: Int) = edgeTable + id * 8

    private fun poolString(offset: Int, length: Int): String {
        require(offset >= 0 && length in 1..65535 && offset.toLong() + length.toLong() <= poolBytes.toLong())
        return bytes(pool + offset, length).decodeToString(throwOnInvalidSequence = true)
    }

    private fun sourceText(id: Int): String {
        val row = sourceRow(id)
        return poolString(index(row), short(row + 4))
    }

    private fun validate() {
        bytes(pool, poolBytes).decodeToString(throwOnInvalidSequence = true)
        var previous = ""
        var edgeCursor = 0
        for (id in 0 until sourcesCount) {
            val row = sourceRow(id)
            val src = sourceText(id)
            require(id == 0 || compareUTF8(previous, src) < 0)
            previous = src
            val edgeStart = index(row + 6)
            val edgeCount = short(row + 10)
            require(edgeStart == edgeCursor && edgeCount in 1..MAX_EDGES_PER_SOURCE && edgeStart.toLong() + edgeCount.toLong() <= edgesCount.toLong())
            var prevWeight = Int.MAX_VALUE
            var prevTarget = ""
            val seenTargets = HashSet<String>()
            for (k in 0 until edgeCount) {
                val eRow = edgeRow(edgeStart + k)
                val target = poolString(index(eRow), short(eRow + 4))
                val weight = short(eRow + 6)
                require(weight in 1..prevWeight && seenTargets.add(target))
                if (weight == prevWeight) {
                    require(compareUTF8(prevTarget, target) < 0)
                }
                prevWeight = weight
                prevTarget = target
            }
            edgeCursor += edgeCount
        }
        require(edgeCursor == edgesCount)
    }

    private fun findSource(value: String): Int {
        var low = 0
        var high = sourcesCount
        while (low < high) {
            val mid = (low + high) ushr 1
            val cmp = compareUTF8(sourceText(mid), value)
            if (cmp == 0) return mid
            if (cmp < 0) low = mid + 1 else high = mid
        }
        return -1
    }

    fun next(previous: String, limit: Int = MAX_EDGES_PER_SOURCE): List<Pair<String, Int>> {
        if (previous.isEmpty() || limit <= 0 || sourcesCount == 0) return emptyList()
        val id = findSource(previous)
        if (id < 0) return emptyList()
        val row = sourceRow(id)
        val edgeStart = index(row + 6)
        val count = minOf(short(row + 10), limit)
        return List(count) { k ->
            val eRow = edgeRow(edgeStart + k)
            poolString(index(eRow), short(eRow + 4)) to short(eRow + 6)
        }
    }
}
