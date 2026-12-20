package dev.mygo

import java.util.concurrent.CancellationException

internal data class Candidate(val text: String, val consumed: Int, val last: String, val generation: Long,
                              val baseID: Int = -1, val personalID: Int = -1)

internal class PinyinDecoder(private val base: PinyinPack?, private val personal: PinyinPack?) {
    private data class Entry(val text: String, val freq: Int, val bonus: Int, val baseID: Int, val personalID: Int,
                             val abbreviated: Boolean, val completion: Boolean) {
        val rank get() = if (completion) 2 else if (abbreviated) 1 else 0
        val score get() = 64 * (31 - Integer.numberOfLeadingZeros(freq)) - 1152 + bonus - if (abbreviated && !completion) 192 else 0
    }

    private data class Path(val previous: Path?, val last: String, val score: Int) {
        val count: Int = (previous?.count ?: -1) + 1
        val text: String by lazy { if (previous == null) "" else previous.text + last }
    }
    private val order = compareByDescending<Path> { it.score }.thenBy { it.count }
        .thenComparator { a, b -> compareUTF8(a.text, b.text) }

    fun next(last: String, generation: Long) = base?.next(last).orEmpty().map {
        Candidate(it.first, 0, it.first, generation)
    }

    private fun matches(key: String, complete: Boolean, limit: Int): List<Entry>? {
        val merged = mutableMapOf<String, Entry>()
        var exists = false
        for (pack in listOfNotNull(base, personal)) {
            for (abbr in listOf(false, true)) {
                val match = pack.lookup(key, abbr, complete, limit)
                exists = exists || match.exists
                fun add(word: PinyinPack.Word, prefix: Boolean) {
                    val old = merged[word.text]
                    val other = if (old != null) null else if (pack === base) personal?.wordFor(word.text) else base?.wordFor(word.text)
                    val entry = Entry(word.text, maxOf(word.freq, old?.freq ?: other?.freq ?: 0), maxOf(word.bonus, old?.bonus ?: other?.bonus ?: 0),
                        if (pack === base) word.id else old?.baseID ?: other?.id ?: -1,
                        if (pack === personal) word.id else old?.personalID ?: other?.id ?: -1, abbr, prefix)
                    merged[word.text] = if (old != null && (old.rank < entry.rank || old.rank == entry.rank && !old.abbreviated)) {
                        entry.copy(abbreviated = old.abbreviated, completion = old.completion)
                    } else entry
                }
                match.exact.forEach { add(it, false) }
                match.prefix.forEach { add(it, true) }
            }
        }
        if (!exists) return null
        return merged.values.sortedWith(compareByDescending<Entry> { it.bonus }.thenByDescending { it.freq }
            .thenComparator { a, b -> compareUTF8(a.text, b.text) })
    }

    fun decode(raw: String, generation: Long, previous: String = ""): List<Candidate> {
        require(raw.length <= 64)
        if (raw.isEmpty()) return emptyList()
        val transitions = mutableMapOf<String, Map<String, Int>>()
        fun weight(from: String, to: String): Int = transitions.getOrPut(from) {
            if (from.isEmpty()) emptyMap() else base?.next(from).orEmpty().toMap()
        }[to] ?: 0
        val paths = Array(raw.length + 1) { mutableMapOf<String, Path>() }
        paths[0][previous] = Path(null, previous, 0)
        val whole = mutableListOf<Candidate>()
        val pinned = mutableListOf<Candidate>()
        var partial = emptyList<Candidate>()
        for (start in raw.indices) {
            if (paths[start].isEmpty()) continue
            val beam = paths[start].values.sortedWith(order).take(8)
            paths[start].clear()
            if (raw[start] == '\'') {
                beam.forEach { paths[start + 1][it.last] = it }
                continue
            }
            for (end in start + 1..raw.length) {
                if (Thread.currentThread().isInterrupted) throw CancellationException()
                if (raw[end - 1] == '\'') break
                val entire = start == 0 && end == raw.length
                val entries = matches(raw.substring(start, end), entire, if (start == 0) 32 else 16) ?: break
                val groups = entries.groupBy { it.rank }
                if (start == 0 && (entire || entries.any { !it.completion })) {
                    val choices = (0..(if (entire) 2 else 1)).flatMap { groups[it].orEmpty().take(32) }.sortedWith(
                        compareBy<Entry> { it.rank }.thenByDescending { it.score + weight(previous, it.text) }
                            .thenComparator { a, b -> compareUTF8(a.text, b.text) })
                    val consumed = if (raw.getOrNull(end) == '\'') end + 1 else end
                    val items = choices.map {
                        val item = Candidate(it.text, consumed, it.text, generation, it.baseID, it.personalID)
                        if (entire && !it.completion && it.bonus >= 512) pinned.add(item)
                        item
                    }
                    if (entire) whole.addAll(items) else partial = items
                }
                for (rank in 0..1) for (entry in groups[rank].orEmpty().take(16)) {
                    for (path in beam) {
                        val splitPenalty = if (path.count > 0) 768 else 0
                        val score = path.score + entry.score + weight(path.last, entry.text) - splitPenalty
                        val old = paths[end][entry.text]
                        if (old != null && old.score > score) continue
                        val candidate = Path(path, entry.text, score)
                        if (old == null || order.compare(candidate, old) < 0) paths[end][entry.text] = candidate
                    }
                }
            }
        }
        val best = paths.last().values.filter { it.count > 0 }.minWithOrNull(order)
        val sentence = best?.let {
            Candidate(it.text, raw.length, it.last, generation, base?.wordFor(it.last)?.id ?: -1,
                personal?.wordFor(it.last)?.id ?: -1)
        }
        val fallback = Candidate(raw, raw.length, "", generation)
        return (pinned + listOfNotNull(sentence) + whole + partial)
            .distinctBy { it.text to it.consumed }.ifEmpty { listOf(fallback) }
    }
}
