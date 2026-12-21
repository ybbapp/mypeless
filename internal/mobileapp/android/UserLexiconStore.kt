package dev.mygo

import java.io.File
import java.io.RandomAccessFile
import java.io.IOException
import java.nio.file.Files
import java.nio.file.StandardCopyOption
import java.nio.file.attribute.BasicFileAttributes
import java.util.Base64
import kotlin.math.log2

// Pass context.noBackupFilesDir from both the IME and the host plugin.
internal class UserLexiconStore(root: File) {
    data class SyncEntry(val text: String, val pinyin: String?, val count: Int, val lastUsedAt: Long)

    private data class Record(
        var count: Int = 0,
        var lastUsedAt: Long = 0,
        var pinyin: String? = null,
        var syncedCount: Int = 0
    ) {
        fun touch(now: Long) {
            count = (count + 1).coerceAtMost(1_000_000)
            lastUsedAt = now
        }

        fun bonus(now: Long): Int {
            val days = (now - lastUsedAt).coerceAtLeast(0) / 86400.0
            return ((8 * log2(count + 1.0) + 16 / (1 + days)) / (1 + days / 30)).toInt().coerceAtMost(48)
        }
    }

    private companion object {
        val writer = Any()
        val rank = compareBy<Map.Entry<String, Record>> { it.value.count }.thenBy { it.value.lastUsedAt }
        fun now() = System.currentTimeMillis() / 1000
        fun key(pinyin: String?) = pinyin?.lowercase()?.replace("'", "")?.replace(" ", "")
            ?.takeIf { it.length in 1..72 && it.all { c -> c in 'a'..'z' } }

        fun valid(text: String): Boolean {
            if (text.codePointCount(0, text.length) !in 1..24) return false
            return text.codePoints().anyMatch { Character.isLetter(it) } &&
                text.codePoints().noneMatch { Character.isISOControl(it) || Character.getType(it) == Character.FORMAT.toInt() }
        }

        fun syncable(text: String): Boolean {
            if (text.codePointCount(0, text.length) !in 2..12) return false
            var han = false
            for (c in text.codePoints().toArray()) {
                if (Character.UnicodeScript.of(c) == Character.UnicodeScript.HAN) han = true
                else if (c > 127 || !Character.isLetterOrDigit(c)) return false
            }
            return han
        }

        fun suffix(context: String, size: Int): String {
            var start = context.length
            repeat(size) { if (start > 0) start = context.offsetByCodePoints(start, -1) }
            return context.substring(start)
        }
    }

    private val file = File(root, "learning.json")
    private val lock = File(root, "learning.lock")
    private val words = mutableMapOf<String, Record>()
    private val bigrams = mutableMapOf<String, MutableMap<String, Record>>()
    private val index = mutableMapOf<String, MutableSet<String>>()
    private var pairs = 0
    private var version: Pair<Any?, Long>? = null

    init {
        root.mkdirs()
        runCatching { reload() }
    }

    private fun fileVersion(): Pair<Any?, Long>? {
        if (!file.exists()) return null
        val attrs = Files.readAttributes(file.toPath(), BasicFileAttributes::class.java)
        return attrs.fileKey() to attrs.lastModifiedTime().toMillis()
    }

    // Compact JSON rows with base64 UTF-8 strings keep arbitrary committed text
    // out of the delimiters, without requiring Android's JSON classes on JVM.
    private fun encode(text: String) = Base64.getEncoder().encodeToString(text.toByteArray())
    private fun decode(field: String) = Base64.getDecoder().decode(field.removeSurrounding("\"")).decodeToString()

    private fun serialize() = buildString {
        append("{\"words\":[")
        words.entries.forEachIndexed { i, (text, word) ->
            if (i > 0) append(',')
            append("[\"${encode(text)}\",\"${word.pinyin.orEmpty()}\",${word.count},${word.lastUsedAt},${word.syncedCount}]")
        }
        append("],\"bigrams\":[")
        var first = true
        for ((prev, row) in bigrams) for ((next, pair) in row) {
            if (!first) append(',')
            first = false
            append("[\"${encode(prev)}\",\"${encode(next)}\",${pair.count},${pair.lastUsedAt}]")
        }
        append("]}")
    }

    private fun rows(section: String): List<List<String>> {
        if (section.isEmpty()) return emptyList()
        require(section.startsWith('[') && section.endsWith(']'))
        return section.drop(1).dropLast(1).split("],[").map { it.split(',') }
    }

    private fun reload() {
        val current = fileVersion()
        if (current == version) return
        val data = if (current == null) "{\"words\":[],\"bigrams\":[]}" else file.readText()
        require(data.startsWith("{\"words\":[") && data.endsWith("]}"))
        val sections = data.removePrefix("{\"words\":[").removeSuffix("]}").split("],\"bigrams\":[")
        require(sections.size == 2)
        val loaded = rows(sections[0]).associate { (text, py, count, last, synced) ->
            decode(text) to Record(count.toInt(), last.toLong(), key(py.trim('"')), synced.toInt())
        }
        val links = mutableMapOf<String, MutableMap<String, Record>>()
        for ((prev, next, count, last) in rows(sections[1])) {
            links.getOrPut(decode(prev)) { mutableMapOf() }[decode(next)] = Record(count.toInt(), last.toLong())
        }
        words.clear()
        words.putAll(loaded)
        bigrams.clear()
        bigrams.putAll(links)
        pairs = links.values.sumOf { it.size }
        index.clear()
        for ((text, word) in words) word.pinyin?.let { index.getOrPut(it) { mutableSetOf() }.add(text) }
        version = current
    }

    private fun update(edit: () -> Unit) = synchronized(writer) {
        try {
            RandomAccessFile(lock, "rw").use { handle ->
                handle.channel.lock().use {
                    reload()
                    edit()
                    val temp = File(file.parentFile, "learning.tmp")
                    temp.outputStream().use { out ->
                        out.write(serialize().toByteArray())
                        out.fd.sync()
                    }
                    Files.move(temp.toPath(), file.toPath(), StandardCopyOption.ATOMIC_MOVE, StandardCopyOption.REPLACE_EXISTING)
                    version = fileVersion()
                }
            }
        } catch (_: IOException) {
            version = null
        } catch (_: IllegalArgumentException) {
            // Keep an unreadable snapshot intact.
        }
    }

    private fun unindex(text: String, key: String?) {
        if (key == null) return
        val matches = index[key] ?: return
        matches.remove(text)
        if (matches.isEmpty()) index.remove(key)
    }

    @Synchronized
    fun recordCommit(text: String, pinyin: String?, prevContext: String?, secure: Boolean) {
        if (secure || !valid(text)) return
        update {
            val now = now()
            val word = words.getOrPut(text) { Record() }
            word.touch(now)
            val py = key(pinyin)
            if (py != null && py != word.pinyin) {
                unindex(text, word.pinyin)
                word.pinyin = py
                index.getOrPut(py) { mutableSetOf() }.add(text)
            }
            if (words.size > 3000) {
                val cold = words.entries.minWith(rank)
                unindex(cold.key, cold.value.pinyin)
                words.remove(cold.key)
            }
            val prev = prevContext?.let { suffix(it, 4) } ?: return@update
            if (!valid(prev)) return@update
            val row = bigrams.getOrPut(prev) { mutableMapOf() }
            row.getOrPut(text) { pairs++; Record() }.touch(now)
            if (row.size > 8) {
                row.remove(row.entries.minWith(rank).key)
                pairs--
            }
            if (pairs > 4000) {
                val oldest = bigrams.entries.minWith { a, b -> rank.compare(a.value.entries.minWith(rank), b.value.entries.minWith(rank)) }
                oldest.value.remove(oldest.value.entries.minWith(rank).key)
                if (oldest.value.isEmpty()) bigrams.remove(oldest.key)
                pairs--
            }
        }
    }

    @Synchronized
    fun boostCandidates(pinyin: String, base: List<Pair<String, Int>>): List<Pair<String, Int>> {
        val matches = index[key(pinyin)] ?: return base
        val now = now()
        return base.map { (text, score) ->
            val bonus = if (text in matches) words.getValue(text).bonus(now) else 0
            text to (score.coerceAtMost(Int.MAX_VALUE - bonus) + bonus)
        }
    }

    @Synchronized
    fun learnedWords(forPinyin: String, limit: Int): List<String> {
        val now = now()
        return index[key(forPinyin)].orEmpty().sortedByDescending { words.getValue(it).bonus(now) }.take(limit.coerceAtLeast(0))
    }

    @Synchronized
    fun associations(after: String, limit: Int): List<String> {
        if (limit <= 0) return emptyList()
        val result = linkedSetOf<String>()
        for (size in 4 downTo 1) {
            val row = bigrams[suffix(after, size)] ?: continue
            for (entry in row.entries.sortedWith(rank.reversed())) {
                result.add(entry.key)
                if (result.size == limit) return result.toList()
            }
        }
        return result.toList()
    }

    @Synchronized
    fun pendingSyncEntries(limit: Int): List<SyncEntry> {
        if (limit <= 0 || runCatching { reload() }.isFailure) return emptyList()
        return words.entries.filter { (text, word) -> word.count >= 2 && word.count > word.syncedCount && syncable(text) }
            .sortedWith(rank.reversed()).take(limit).map { (text, word) -> SyncEntry(text, word.pinyin, word.count, word.lastUsedAt) }
    }

    @Synchronized
    fun markSynced(entries: List<SyncEntry>) {
        update {
            for (entry in entries) {
                val word = words[entry.text] ?: continue
                if (entry.count in (word.syncedCount + 1)..word.count && entry.lastUsedAt <= word.lastUsedAt) {
                    word.syncedCount = entry.count
                }
            }
        }
    }
}
