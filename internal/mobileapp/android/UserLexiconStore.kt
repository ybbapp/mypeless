package dev.mygo

import java.io.File
import java.io.IOException
import java.io.RandomAccessFile
import java.nio.file.Files
import java.nio.file.StandardCopyOption
import java.nio.file.attribute.BasicFileAttributes
import java.util.Arrays
import java.util.Base64
import java.util.concurrent.Executors
import java.util.concurrent.ScheduledFuture
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicLong
import kotlin.math.log2

// Pass context.noBackupFilesDir from both the IME and the host plugin.
internal class UserLexiconStore(root: File) {
    data class SyncEntry(val text: String, val pinyin: String?, val count: Int, val lastUsedAt: Long)

    private data class WordEntry(
        val count: Int,
        val lastUsedAt: Long,
        val pinyin: String?,
        val initials: String?,
        val syncedCount: Int
    ) {
        fun bonus(now: Long): Int {
            val days = (now - lastUsedAt).coerceAtLeast(0) / 86400.0
            return ((8 * log2(count + 1.0) + 16 / (1 + days)) / (1 + days / 30)).toInt().coerceAtMost(48)
        }
    }

    private data class BigramEntry(
        val count: Int,
        val lastUsedAt: Long
    )

    private class Snapshot(
        val words: Map<String, WordEntry>,
        val fullIndex: Map<String, Set<String>>,
        val shortIndex: Map<String, Set<String>>,
        val sortedFullKeys: Array<String>,
        val bigrams: Map<String, Map<String, BigramEntry>>
    ) {
        companion object {
            val EMPTY = Snapshot(emptyMap(), emptyMap(), emptyMap(), emptyArray(), emptyMap())
        }
    }

    private companion object {
        const val MAX_WORDS = 10_000
        const val MAX_BIGRAMS = 20_000
        const val MAX_BIGRAM_ROW = 8
        const val SAVE_DEBOUNCE_MS = 800L
        const val MAX_PREFIX_KEYS_SCAN = 48

        val diskWriter = Any()
        val ioExecutor = Executors.newSingleThreadScheduledExecutor { runnable ->
            Thread(runnable, "mypeless-userlex-io").apply { isDaemon = true }
        }

        val wordRank = compareBy<Map.Entry<String, WordEntry>> { it.value.count }.thenBy { it.value.lastUsedAt }
        val bigramRank = compareBy<Map.Entry<String, BigramEntry>> { it.value.count }.thenBy { it.value.lastUsedAt }
        val bigramRankDesc = bigramRank.reversed()

        fun now() = System.currentTimeMillis() / 1000
        fun key(pinyin: String?) = pinyin?.lowercase()?.replace("'", "")?.replace(" ", "")
            ?.takeIf { it.length in 1..72 && it.all { c -> c in 'a'..'z' } }

        fun initialsFor(rawPinyin: String?): String? {
            if (rawPinyin == null) return null
            val cleaned = rawPinyin.lowercase().replace(" ", "")
            if (cleaned.isEmpty() || cleaned.length > 72) return null
            if (cleaned.any { it !in 'a'..'z' && it != '\'' }) return null
            val formatted = PinyinDecoder.formatPreedit(cleaned)
            if (' ' !in formatted && '\'' !in formatted) return null
            val out = StringBuilder(8)
            var startOfToken = true
            for (c in formatted) {
                if (c == ' ' || c == '\'') {
                    startOfToken = true
                } else if (startOfToken && c in 'a'..'z') {
                    out.append(c)
                    startOfToken = false
                }
            }
            return out.toString().takeIf { it.length >= 2 }
        }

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

        fun buildSnapshot(
            words: Map<String, WordEntry>,
            bigrams: Map<String, Map<String, BigramEntry>>,
            reuseSortedFullKeys: Array<String>? = null
        ): Snapshot {
            val fullIdx = HashMap<String, HashSet<String>>(words.size)
            val shortIdx = HashMap<String, HashSet<String>>(words.size / 2 + 1)
            for ((text, entry) in words) {
                entry.pinyin?.let { fullIdx.getOrPut(it) { HashSet() }.add(text) }
                entry.initials?.let { shortIdx.getOrPut(it) { HashSet() }.add(text) }
            }
            val sortedKeys = reuseSortedFullKeys ?: fullIdx.keys.toTypedArray().also { Arrays.sort(it) }
            return Snapshot(
                words = HashMap(words),
                fullIndex = fullIdx,
                shortIndex = shortIdx,
                sortedFullKeys = sortedKeys,
                bigrams = bigrams.mapValues { HashMap(it.value) }
            )
        }

        fun lowerBound(sorted: Array<String>, target: String): Int {
            var low = 0
            var high = sorted.size
            while (low < high) {
                val mid = (low + high) ushr 1
                if (sorted[mid] < target) low = mid + 1 else high = mid
            }
            return low
        }
    }

    private val file = File(root, "learning.json")
    private val lock = File(root, "learning.lock")
    // Lock-free immutable snapshot for readers (boostCandidates, learnedWords, associations).
    @Volatile private var snapshot: Snapshot = Snapshot.EMPTY

    // In-memory write state guarded by stateLock (microseconds only; NEVER held during disk I/O).
    private val stateLock = Any()
    private val mutableWords = HashMap<String, WordEntry>()
    private val mutableFullIndex = HashMap<String, HashSet<String>>()
    private val mutableShortIndex = HashMap<String, HashSet<String>>()
    private var cachedSortedFullKeys: Array<String> = emptyArray()
    private var fullKeysDirty = false
    private val mutableBigrams = HashMap<String, HashMap<String, BigramEntry>>()
    private var pairs = 0

    // Disk sync tracking (guarded by diskWriter during I/O).
    private var diskVersion: Pair<Any?, Long>? = null
    private val dirtyGen = AtomicLong(0L)
    private val flushedGen = AtomicLong(0L)
    private val scheduleLock = Any()
    private var pendingFlush: ScheduledFuture<*>? = null

    init {
        root.mkdirs()
        runCatching {
            synchronized(diskWriter) {
                val loaded = loadFromDisk()
                if (loaded != null) {
                    val (w, b, ver) = loaded
                    synchronized(stateLock) {
                        replaceStateLocked(w, b)
                        publishSnapshotLocked()
                    }
                    diskVersion = ver
                }
            }
        }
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

    private fun serialize(snap: Snapshot) = buildString {
        append("{\"words\":[")
        var firstWord = true
        for ((text, word) in snap.words) {
            if (!firstWord) append(',')
            firstWord = false
            append("[\"${encode(text)}\",\"${word.pinyin.orEmpty()}\",${word.count},${word.lastUsedAt},${word.syncedCount}")
            if (word.initials != null && word.initials != initialsFor(word.pinyin)) {
                append(",\"${word.initials}\"")
            }
            append(']')
        }
        append("],\"bigrams\":[")
        var first = true
        for ((prev, row) in snap.bigrams) for ((next, pair) in row) {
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

    private fun loadFromDisk(): Triple<HashMap<String, WordEntry>, HashMap<String, HashMap<String, BigramEntry>>, Pair<Any?, Long>?>? {
        val current = fileVersion() ?: return Triple(HashMap(), HashMap(), null)
        val data = file.readText()
        require(data.startsWith("{\"words\":[") && data.endsWith("]}"))
        val sections = data.removePrefix("{\"words\":[").removeSuffix("]}").split("],\"bigrams\":[")
        require(sections.size == 2)
        val loadedWords = HashMap<String, WordEntry>()
        for (cols in rows(sections[0])) {
            val text = cols[0]
            val rawPy = cols[1].trim('"')
            val count = cols[2].toInt()
            val last = cols[3].toLong()
            val synced = cols[4].toInt()
            val cleanPy = key(rawPy)
            val explicitInit = cols.getOrNull(5)?.trim('"')?.takeIf { it.length >= 2 && it.all { c -> c in 'a'..'z' } }
            val init = explicitInit ?: initialsFor(rawPy)
            loadedWords[decode(text)] = WordEntry(count, last, cleanPy, init, synced)
        }
        val loadedBigrams = HashMap<String, HashMap<String, BigramEntry>>()
        for ((prev, next, count, last) in rows(sections[1])) {
            loadedBigrams.getOrPut(decode(prev)) { HashMap() }[decode(next)] = BigramEntry(count.toInt(), last.toLong())
        }
        return Triple(loadedWords, loadedBigrams, current)
    }

    private fun addIndexLocked(index: HashMap<String, HashSet<String>>, k: String?, text: String): Boolean {
        if (k == null) return false
        val existing = index[k]
        if (existing == null) {
            index[k] = hashSetOf(text)
            return true
        }
        existing.add(text)
        return false
    }

    private fun removeIndexLocked(index: HashMap<String, HashSet<String>>, k: String?, text: String): Boolean {
        if (k == null) return false
        val matches = index[k] ?: return false
        matches.remove(text)
        if (matches.isEmpty()) {
            index.remove(k)
            return true
        }
        return false
    }

    private fun replaceStateLocked(
        newWords: Map<String, WordEntry>,
        newBigrams: Map<String, Map<String, BigramEntry>>
    ) {
        mutableWords.clear()
        mutableWords.putAll(newWords)
        mutableFullIndex.clear()
        mutableShortIndex.clear()
        for ((text, entry) in mutableWords) {
            addIndexLocked(mutableFullIndex, entry.pinyin, text)
            addIndexLocked(mutableShortIndex, entry.initials, text)
        }
        fullKeysDirty = true
        mutableBigrams.clear()
        var total = 0
        for ((prev, row) in newBigrams) {
            mutableBigrams[prev] = HashMap(row)
            total += row.size
        }
        pairs = total
    }

    private fun publishSnapshotLocked() {
        val sortedKeys = if (fullKeysDirty) {
            mutableFullIndex.keys.toTypedArray().also {
                Arrays.sort(it)
                cachedSortedFullKeys = it
                fullKeysDirty = false
            }
        } else {
            cachedSortedFullKeys
        }
        val wordsCopy = HashMap(mutableWords)
        val fullCopy = HashMap<String, Set<String>>(mutableFullIndex.size)
        for ((k, v) in mutableFullIndex) fullCopy[k] = HashSet(v)
        val shortCopy = HashMap<String, Set<String>>(mutableShortIndex.size)
        for ((k, v) in mutableShortIndex) shortCopy[k] = HashSet(v)
        val bigramsCopy = HashMap<String, Map<String, BigramEntry>>(mutableBigrams.size)
        for ((k, v) in mutableBigrams) bigramsCopy[k] = HashMap(v)
        snapshot = Snapshot(wordsCopy, fullCopy, shortCopy, sortedKeys, bigramsCopy)
    }

    private fun scheduleFlush() {
        dirtyGen.incrementAndGet()
        synchronized(scheduleLock) {
            pendingFlush?.cancel(false)
            pendingFlush = ioExecutor.schedule({
                runCatching { flush() }
            }, SAVE_DEBOUNCE_MS, TimeUnit.MILLISECONDS)
        }
    }

    private fun mergeWord(local: WordEntry, disk: WordEntry): WordEntry {
        val newer = if (local.lastUsedAt >= disk.lastUsedAt) local else disk
        val py = newer.pinyin ?: local.pinyin ?: disk.pinyin
        val init = newer.initials ?: local.initials ?: disk.initials
        return WordEntry(
            count = maxOf(local.count, disk.count),
            lastUsedAt = maxOf(local.lastUsedAt, disk.lastUsedAt),
            pinyin = py,
            initials = init,
            syncedCount = maxOf(local.syncedCount, disk.syncedCount).coerceAtMost(maxOf(local.count, disk.count))
        )
    }

    private fun mergeIntoSnapshot(base: Snapshot, diskWords: Map<String, WordEntry>, diskBigrams: Map<String, Map<String, BigramEntry>>): Snapshot {
        val mergedWords = HashMap<String, WordEntry>(maxOf(base.words.size, diskWords.size))
        for ((text, dw) in diskWords) mergedWords[text] = dw
        for ((text, lw) in base.words) {
            val dw = mergedWords[text]
            mergedWords[text] = if (dw == null) lw else mergeWord(lw, dw)
        }
        while (mergedWords.size > MAX_WORDS) {
            val cold = mergedWords.entries.minWith(wordRank)
            mergedWords.remove(cold.key)
        }

        val mergedBigrams = HashMap<String, HashMap<String, BigramEntry>>(maxOf(base.bigrams.size, diskBigrams.size))
        for ((prev, row) in diskBigrams) {
            mergedBigrams[prev] = HashMap(row)
        }
        for ((prev, row) in base.bigrams) {
            val target = mergedBigrams.getOrPut(prev) { HashMap() }
            for ((next, le) in row) {
                val de = target[next]
                target[next] = if (de == null) le else BigramEntry(
                    count = maxOf(le.count, de.count),
                    lastUsedAt = maxOf(le.lastUsedAt, de.lastUsedAt)
                )
            }
            while (target.size > MAX_BIGRAM_ROW) {
                target.remove(target.entries.minWith(bigramRank).key)
            }
        }
        var totalPairs = mergedBigrams.values.sumOf { it.size }
        while (totalPairs > MAX_BIGRAMS) {
            val oldest = mergedBigrams.entries.minWith { a, b ->
                bigramRank.compare(a.value.entries.minWith(bigramRank), b.value.entries.minWith(bigramRank))
            }
            oldest.value.remove(oldest.value.entries.minWith(bigramRank).key)
            if (oldest.value.isEmpty()) mergedBigrams.remove(oldest.key)
            totalPairs--
        }
        return buildSnapshot(mergedWords, mergedBigrams)
    }

    /**
     * Synchronously flushes any pending in-memory updates to disk (safe for destroy/background save).
     */
    fun flush() {
        synchronized(scheduleLock) {
            pendingFlush?.cancel(false)
            pendingFlush = null
        }
        synchronized(diskWriter) {
            val targetGen = dirtyGen.get()
            if (targetGen == flushedGen.get()) return
            try {
                RandomAccessFile(lock, "rw").use { handle ->
                    handle.channel.lock().use {
                        val currentVer = runCatching { fileVersion() }.getOrNull()
                        val localSnap = snapshot
                        val toWrite = if (currentVer != null && currentVer != diskVersion) {
                            val disk = runCatching { loadFromDisk() }.getOrNull()
                            if (disk != null) mergeIntoSnapshot(localSnap, disk.first, disk.second) else localSnap
                        } else {
                            localSnap
                        }
                        val temp = File(file.parentFile, "learning.tmp")
                        temp.outputStream().use { out ->
                            out.write(serialize(toWrite).toByteArray())
                            out.fd.sync()
                        }
                        Files.move(
                            temp.toPath(),
                            file.toPath(),
                            StandardCopyOption.ATOMIC_MOVE,
                            StandardCopyOption.REPLACE_EXISTING
                        )
                        diskVersion = fileVersion()
                        flushedGen.set(targetGen)
                        if (toWrite !== localSnap && dirtyGen.get() == targetGen) {
                            synchronized(stateLock) {
                                if (dirtyGen.get() == targetGen) {
                                    replaceStateLocked(toWrite.words, toWrite.bigrams)
                                    publishSnapshotLocked()
                                }
                            }
                        }
                    }
                }
            } catch (_: IOException) {
                diskVersion = null
            } catch (_: IllegalArgumentException) {
                // Keep an unreadable snapshot intact.
            }
        }
    }

    fun recordCommit(text: String, pinyin: String?, prevContext: String?, secure: Boolean) {
        if (secure || !valid(text)) return
        val now = now()
        val py = key(pinyin)
        val init = if (py != null) initialsFor(pinyin) else null
        synchronized(stateLock) {
            val existing = mutableWords[text]
            val nextPy = py ?: existing?.pinyin
            val nextInit = if (py != null) (init ?: existing?.initials?.takeIf { py == existing.pinyin }) else existing?.initials
            val updated = WordEntry(
                count = ((existing?.count ?: 0) + 1).coerceAtMost(1_000_000),
                lastUsedAt = now,
                pinyin = nextPy,
                initials = nextInit,
                syncedCount = existing?.syncedCount ?: 0
            )
            mutableWords[text] = updated
            if (existing == null || existing.pinyin != nextPy) {
                if (existing != null && removeIndexLocked(mutableFullIndex, existing.pinyin, text)) {
                    fullKeysDirty = true
                }
                if (addIndexLocked(mutableFullIndex, nextPy, text)) {
                    fullKeysDirty = true
                }
            }
            if (existing == null || existing.initials != nextInit) {
                if (existing != null) removeIndexLocked(mutableShortIndex, existing.initials, text)
                addIndexLocked(mutableShortIndex, nextInit, text)
            }
            if (mutableWords.size > MAX_WORDS) {
                val cold = mutableWords.entries.minWith(wordRank)
                if (removeIndexLocked(mutableFullIndex, cold.value.pinyin, cold.key)) {
                    fullKeysDirty = true
                }
                removeIndexLocked(mutableShortIndex, cold.value.initials, cold.key)
                mutableWords.remove(cold.key)
            }
            val prev = prevContext?.let { suffix(it, 4) }
            if (prev != null && valid(prev)) {
                val row = mutableBigrams.getOrPut(prev) { HashMap() }
                val prevPair = row[text]
                if (prevPair == null) pairs++
                row[text] = BigramEntry(
                    count = ((prevPair?.count ?: 0) + 1).coerceAtMost(1_000_000),
                    lastUsedAt = now
                )
                if (row.size > MAX_BIGRAM_ROW) {
                    row.remove(row.entries.minWith(bigramRank).key)
                    pairs--
                }
                if (pairs > MAX_BIGRAMS) {
                    val oldest = mutableBigrams.entries.minWith { a, b ->
                        bigramRank.compare(a.value.entries.minWith(bigramRank), b.value.entries.minWith(bigramRank))
                    }
                    oldest.value.remove(oldest.value.entries.minWith(bigramRank).key)
                    if (oldest.value.isEmpty()) mutableBigrams.remove(oldest.key)
                    pairs--
                }
            }
            publishSnapshotLocked()
        }
        scheduleFlush()
    }

    /**
     * Lock-free candidate score boosting against the latest immutable snapshot.
     * Exact full pinyin and exact initials receive full bonus; prefix matches receive half bonus.
     */
    fun boostCandidates(pinyin: String, base: List<Pair<String, Int>>): List<Pair<String, Int>> {
        val py = key(pinyin) ?: return base
        val snap = snapshot
        val exact = snap.fullIndex[py]
        val shorts = snap.shortIndex[py]
        val now = now()
        return base.map { (text, score) ->
            val entry = snap.words[text]
            val bonus = when {
                entry == null -> 0
                exact != null && text in exact -> entry.bonus(now)
                shorts != null && text in shorts -> entry.bonus(now)
                py.length >= 2 && entry.pinyin != null && entry.pinyin.startsWith(py) -> entry.bonus(now) / 2
                else -> 0
            }
            text to (score.coerceAtMost(Int.MAX_VALUE - bonus) + bonus)
        }
    }

    /** Exact full-pinyin learned words (lock-free). */
    fun learnedExactWords(forPinyin: String, limit: Int): List<String> {
        if (limit <= 0) return emptyList()
        val py = key(forPinyin) ?: return emptyList()
        val snap = snapshot
        val matches = snap.fullIndex[py] ?: return emptyList()
        val now = now()
        return matches.sortedByDescending { snap.words[it]?.bonus(now) ?: 0 }.take(limit)
    }

    /** Exact initials (简拼) learned words (lock-free). */
    fun learnedShortWords(forShort: String, limit: Int): List<String> {
        if (limit <= 0) return emptyList()
        val py = key(forShort) ?: return emptyList()
        val snap = snapshot
        val matches = snap.shortIndex[py] ?: return emptyList()
        val now = now()
        return matches.sortedByDescending { snap.words[it]?.bonus(now) ?: 0 }.take(limit)
    }

    /** Full-pinyin prefix learned words (lock-free, O(log N) binary search). */
    fun learnedPrefixWords(forPrefix: String, limit: Int): List<String> {
        if (limit <= 0) return emptyList()
        val py = key(forPrefix) ?: return emptyList()
        if (py.length < 2) return emptyList()
        val snap = snapshot
        val sorted = snap.sortedFullKeys
        var idx = lowerBound(sorted, py)
        val found = LinkedHashSet<String>()
        var scanned = 0
        while (idx < sorted.size && scanned < MAX_PREFIX_KEYS_SCAN) {
            val k = sorted[idx++]
            if (!k.startsWith(py)) break
            if (k == py) continue
            scanned++
            snap.fullIndex[k]?.let { found.addAll(it) }
        }
        if (found.isEmpty()) return emptyList()
        val now = now()
        return found.sortedByDescending { snap.words[it]?.bonus(now) ?: 0 }.take(limit)
    }

    /**
     * Unified lock-free recall returning exact full-pinyin hits first, then exact initials (简拼),
     * then full-pinyin prefix hits (deduplicated).
     */
    fun learnedWords(forPinyin: String, limit: Int): List<String> {
        if (limit <= 0) return emptyList()
        val py = key(forPinyin) ?: return emptyList()
        val snap = snapshot
        val now = now()
        val result = LinkedHashSet<String>(limit * 2)

        snap.fullIndex[py]?.let { matches ->
            for (word in matches.sortedByDescending { snap.words[it]?.bonus(now) ?: 0 }) {
                result.add(word)
                if (result.size >= limit) return result.toList()
            }
        }
        snap.shortIndex[py]?.let { matches ->
            for (word in matches.sortedByDescending { snap.words[it]?.bonus(now) ?: 0 }) {
                result.add(word)
                if (result.size >= limit) return result.toList()
            }
        }
        if (py.length >= 2) {
            val sorted = snap.sortedFullKeys
            var idx = lowerBound(sorted, py)
            val prefixCandidates = LinkedHashSet<String>()
            var scanned = 0
            while (idx < sorted.size && scanned < MAX_PREFIX_KEYS_SCAN) {
                val k = sorted[idx++]
                if (!k.startsWith(py)) break
                if (k == py) continue
                scanned++
                snap.fullIndex[k]?.let { prefixCandidates.addAll(it) }
            }
            for (word in prefixCandidates.sortedByDescending { snap.words[it]?.bonus(now) ?: 0 }) {
                result.add(word)
                if (result.size >= limit) return result.toList()
            }
        }
        return result.toList()
    }

    /** O(1) lock-free count of locally learned words. */
    fun wordCount(): Int = snapshot.words.size

    /** Count of locally learned words not yet synced to desktop personal-ime.pack. */
    fun unsyncedWordCount(): Int = snapshot.words.values.count { it.syncedCount == 0 }

    /** Lock-free bigram association lookup against the latest immutable snapshot. */
    fun associations(after: String, limit: Int): List<String> {
        if (limit <= 0) return emptyList()
        val snap = snapshot
        val result = linkedSetOf<String>()
        for (size in 4 downTo 1) {
            val row = snap.bigrams[suffix(after, size)] ?: continue
            for (entry in row.entries.sortedWith(bigramRankDesc)) {
                result.add(entry.key)
                if (result.size == limit) return result.toList()
            }
        }
        return result.toList()
    }

    fun pendingSyncEntries(limit: Int): List<SyncEntry> {
        if (limit <= 0) return emptyList()
        runCatching {
            val currentVer = fileVersion()
            if (currentVer != null && currentVer != diskVersion && dirtyGen.get() == flushedGen.get()) {
                synchronized(diskWriter) {
                    val loaded = loadFromDisk()
                    if (loaded != null) {
                        synchronized(stateLock) {
                            if (dirtyGen.get() == flushedGen.get()) {
                                replaceStateLocked(loaded.first, loaded.second)
                                publishSnapshotLocked()
                            }
                        }
                        diskVersion = loaded.third
                    }
                }
            }
        }
        val snap = snapshot
        return snap.words.entries
            .filter { (text, word) -> word.count >= 2 && word.count > word.syncedCount && syncable(text) }
            .sortedWith(wordRank.reversed())
            .take(limit)
            .map { (text, word) -> SyncEntry(text, word.pinyin, word.count, word.lastUsedAt) }
    }

    fun markSynced(entries: List<SyncEntry>) {
        if (entries.isEmpty()) return
        var changed = false
        synchronized(stateLock) {
            for (entry in entries) {
                val word = mutableWords[entry.text] ?: continue
                if (entry.count in (word.syncedCount + 1)..word.count && entry.lastUsedAt <= word.lastUsedAt) {
                    mutableWords[entry.text] = word.copy(syncedCount = entry.count)
                    changed = true
                }
            }
            if (changed) {
                publishSnapshotLocked()
            }
        }
        if (changed) {
            dirtyGen.incrementAndGet()
            flush()
        }
    }
}
