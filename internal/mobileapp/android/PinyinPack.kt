package dev.mygo

import java.io.File
import java.io.RandomAccessFile
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.nio.channels.FileChannel
import java.security.MessageDigest
import java.text.Normalizer
import java.util.PriorityQueue

// UTF-8 byte order follows Unicode scalar order, including supplementary characters.
internal fun compareUTF8(left: String, right: String): Int {
    var i = 0
    while (i < minOf(left.length, right.length)) {
        val a = left.codePointAt(i)
        val b = right.codePointAt(i)
        if (a != b) return a - b
        i += Character.charCount(a)
    }
    return left.length - right.length
}

internal class PinyinPack(
    buffer: ByteBuffer,
    private val personal: Boolean,
    maxBytes: Int = if (personal) PERSONAL_LIMIT else BASE_LIMIT,
    allowAnyRevision: Boolean = personal
) {
    companion object {
        const val PERSONAL_LIMIT = 128 * 1024
        const val BASE_LIMIT = 40 * 1024 * 1024
        const val ENGLISH_LIMIT = 16 * 1024 * 1024
        const val DOMAIN_LIMIT = 8 * 1024 * 1024
        private const val BLOCK = 256

        fun map(
            channel: FileChannel,
            offset: Long,
            size: Long,
            personal: Boolean,
            maxBytes: Int = if (personal) PERSONAL_LIMIT else BASE_LIMIT,
            allowAnyRevision: Boolean = personal
        ): PinyinPack {
            require(size in 96L..maxBytes.toLong())
            require(offset >= 0 && offset <= channel.size() - size)
            return PinyinPack(
                channel.map(FileChannel.MapMode.READ_ONLY, offset, size),
                personal,
                maxBytes,
                allowAnyRevision
            )
        }

        fun open(
            file: File,
            personal: Boolean,
            maxBytes: Int = if (personal) PERSONAL_LIMIT else BASE_LIMIT,
            allowAnyRevision: Boolean = personal
        ) = RandomAccessFile(file, "r").use {
            map(it.channel, 0, it.length(), personal, maxBytes, allowAnyRevision)
        }
    }

    data class Word(val text: String, val freq: Int, val bonus: Int, val id: Int)
    data class Match(val exact: List<Word>, val prefix: List<Word>, val exists: Boolean)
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

    val revision: ULong
    val sha: String
    private val words: Int
    private val readings: Int
    private val edges: Int
    private val readingTable: Int
    private val fullTable: Int
    private val shortTable: Int
    private val edgeTable: Int
    private val pool: Int

    init {
        val size = data.limit()
        require(size in 96..maxBytes)
        require(String(bytes(0, 4), Charsets.US_ASCII) == "MPY1" && short(4) == 1)
        require(byte(6) == (if (personal) 1 else 0) && byte(7) == 96 && uint(8) == 1L)
        require(uint(12) == size.toLong() && (40 until 64).all { byte(it) == 0 })
        require(96 + 24 * uint(24) + 32 * uint(28) + 8 * uint(32) + uint(36) == size.toLong())
        revision = data.getLong(16).toULong()
        require(revision > 0uL && (personal || allowAnyRevision || revision == 1uL))
        val hash = MessageDigest.getInstance("SHA-256")
        hash.update(bytes(0, 64))
        hash.update(ByteArray(32))
        val payload = data.duplicate()
        payload.position(96)
        hash.update(payload)
        val digest = hash.digest()
        require(digest.contentEquals(bytes(64, 32)))
        sha = digest.joinToString("") { (it.toInt() and 255).toString(16).padStart(2, '0') }
        words = index(24)
        readings = index(28)
        edges = index(32)
        require(if (personal) edges == 0 else words > 0)
        readingTable = 96 + words * 24
        fullTable = readingTable + readings * 16
        shortTable = fullTable + readings * 8
        edgeTable = shortTable + readings * 8
        pool = edgeTable + edges * 8
        validate()
    }

    private fun word(id: Int) = 96 + id * 24
    private fun reading(id: Int) = readingTable + id * 16
    private fun wordID(id: Int) = index(reading(id))
    private fun text(id: Int): String {
        val row = word(id)
        return bytes(pool + index(row), short(row + 4)).decodeToString(throwOnInvalidSequence = true)
    }
    private fun key(id: Int, abbreviated: Boolean): String {
        val row = reading(id)
        val offset = index(row + if (abbreviated) 8 else 4)
        val length = byte(row + if (abbreviated) 13 else 12)
        return String(bytes(pool + offset, length), Charsets.US_ASCII)
    }

    private fun validate() {
        var offset = 0
        var edge = 0
        var previous = ""
        for (id in 0 until words) {
            val row = word(id)
            require(index(row) == offset && short(row + 4) in 1..144)
            offset += short(row + 4)
            val value = text(id)
            require(Normalizer.isNormalized(value, Normalizer.Form.NFC) && compareUTF8(previous, value) < 0)
            previous = value
            val flags = short(row + 6)
            require(flags in 0..(if (personal) 1 else 0) && index(row + 8) > 0 && index(row + 20) == 0)
            require(short(row + 18) == (if (personal) 256 else 0) + flags * 512)
            val count = short(row + 16)
            require(index(row + 12) == edge && count <= 16 && edge + count <= edges)
            var weight = 1025
            var target = -1
            val seen = HashSet<Int>()
            repeat(count) {
                val at = edgeTable + edge++ * 8
                val next = index(at)
                val score = short(at + 4)
                require(next < words && seen.add(next) && short(at + 6) == 0)
                require(score in 1..weight && (score != weight || next > target))
                weight = score
                target = next
            }
        }
        require(edge == edges)
        var lastWord = -1
        previous = ""
        for (id in 0 until readings) {
            val row = reading(id)
            val owner = wordID(id)
            require(owner < words && owner in lastWord..lastWord + 1 && short(row + 14) == 0)
            require(index(row + 4) == offset && byte(row + 12) in 1..64)
            offset += byte(row + 12)
            require(index(row + 8) == offset && byte(row + 13) in 1..64)
            offset += byte(row + 13)
            val full = key(id, false)
            val initials = key(id, true)
            require(full.all { it in 'a'..'z' } && initials.all { it in 'a'..'z' })
            val pair = full + '\u0000' + initials
            require(owner != lastWord || pair > previous)
            previous = pair
            lastWord = owner
        }
        require(lastWord + 1 == words && pool + offset == data.limit())
        validateIndex(fullTable)
        validateIndex(shortTable)
    }

    private fun priority(a: Int, b: Int): Int {
        val left = word(wordID(a))
        val right = word(wordID(b))
        val bonus = short(right + 18) - short(left + 18)
        if (bonus != 0) return bonus
        val frequency = index(right + 8) - index(left + 8)
        return if (frequency != 0) frequency else a - b
    }

    private fun validateIndex(table: Int) {
        var previous = ""
        var last = -1
        for (start in 0 until readings step BLOCK) {
            val best = index(table + start * 8 + 4)
            var found = false
            require(best < readings)
            for (i in start until minOf(start + BLOCK, readings)) {
                val row = table + i * 8
                val id = index(row)
                require(id < readings && index(row + 4) == best && priority(best, id) <= 0)
                found = found || id == best
                val current = key(id, table == shortTable)
                // Strict (key,id) order across R valid rows also proves permutation.
                require(current > previous || current == previous && id > last)
                previous = current
                last = id
            }
            require(found)
        }
    }

    /**
     * Zero-copy byte-range comparison between an indexed reading key in the mapped buffer
     * and [queryBytes] (first [queryLength] bytes), avoiding ByteArray copies and String allocations.
     */
    internal fun compareKeyAt(
        tableIndex: Int,
        queryBytes: ByteArray,
        abbreviated: Boolean = false,
        queryLength: Int = queryBytes.size
    ): Int {
        val table = if (abbreviated) shortTable else fullTable
        val id = index(table + tableIndex * 8)
        val row = reading(id)
        val offset = pool + index(row + if (abbreviated) 8 else 4)
        val length = byte(row + if (abbreviated) 13 else 12)
        val minLen = minOf(length, queryLength)
        for (i in 0 until minLen) {
            val a = data.get(offset + i).toInt() and 255
            val b = queryBytes[i].toInt() and 255
            if (a != b) return a - b
        }
        return length - queryLength
    }

    private data class Hit(val id: Int, val block: Int = -1)

    fun lookup(raw: String, abbreviated: Boolean, complete: Boolean = true, limit: Int = 32): Match {
        val table = if (abbreviated) shortTable else fullTable
        val rawLen = raw.length
        var asciiOnly = true
        val asciiBuf = ByteArray(rawLen + 1)
        for (i in 0 until rawLen) {
            val c = raw[i].code
            if (c > 127) {
                asciiOnly = false
                break
            }
            asciiBuf[i] = c.toByte()
        }
        val queryBytes: ByteArray
        val queryLen: Int
        if (asciiOnly) {
            asciiBuf[rawLen] = '{'.code.toByte()
            queryBytes = asciiBuf
            queryLen = rawLen
        } else {
            val utf8 = raw.toByteArray(Charsets.UTF_8)
            val buf = ByteArray(utf8.size + 1)
            utf8.copyInto(buf)
            buf[utf8.size] = '{'.code.toByte()
            queryBytes = buf
            queryLen = utf8.size
        }
        fun bound(length: Int, upper: Boolean = false, lowStart: Int = 0, highEnd: Int = readings): Int {
            var low = lowStart
            var high = highEnd
            while (low < high) {
                val mid = (low + high) ushr 1
                val cmp = compareKeyAt(mid, queryBytes, abbreviated, length)
                if (cmp < 0 || (upper && cmp == 0)) low = mid + 1 else high = mid
            }
            return low
        }
        fun top(start: Int, end: Int): List<Word> {
            if (start == end) return emptyList()
            val queue = PriorityQueue<Hit> { a, b -> priority(a.id, b.id) }
            var i = start
            while (i < end) {
                val blockEnd = minOf(i + BLOCK, readings)
                if (i % BLOCK == 0 && blockEnd <= end) {
                    queue.add(Hit(index(table + i * 8 + 4), i))
                    i = blockEnd
                } else queue.add(Hit(index(table + i++ * 8)))
            }
            val found = linkedMapOf<Int, Word>()
            while (queue.isNotEmpty() && found.size < limit) {
                val hit = queue.remove()
                if (hit.block >= 0) {
                    for (j in hit.block until minOf(hit.block + BLOCK, readings)) {
                        queue.add(Hit(index(table + j * 8)))
                    }
                } else {
                    val id = wordID(hit.id)
                    val row = word(id)
                    found.getOrPut(id) { Word(text(id), index(row + 8), short(row + 18), id) }
                }
            }
            return found.values.toList()
        }
        val start = bound(queryLen)
        val end = bound(queryLen + 1, lowStart = start)
        val exactEnd = if (start == end) start else bound(queryLen, upper = true, lowStart = start, highEnd = end)
        return Match(top(start, exactEnd), if (complete) top(exactEnd, end) else emptyList(), start < end)
    }

    fun wordFor(value: String): Word? {
        val id = find(value)
        if (id < 0) return null
        val at = word(id)
        return Word(value, index(at + 8), short(at + 18), id)
    }

    private fun find(value: String): Int {
        var low = 0
        var high = words
        while (low < high) {
            val mid = (low + high) ushr 1
            val comparison = compareUTF8(text(mid), value)
            if (comparison == 0) return mid
            if (comparison < 0) low = mid + 1 else high = mid
        }
        return -1
    }

    fun next(previous: String, limit: Int = 16): List<Pair<String, Int>> {
        val id = find(previous)
        if (id < 0) return emptyList()
        val row = word(id)
        val start = edgeTable + index(row + 12) * 8
        return List(minOf(short(row + 16), limit.coerceAtLeast(0))) {
            val at = start + it * 8
            text(index(at)) to short(at + 4)
        }
    }
}
