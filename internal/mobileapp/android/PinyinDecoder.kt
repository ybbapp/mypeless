package dev.mygo

import java.util.concurrent.CancellationException

internal data class Candidate(
    val text: String,
    val consumed: Int,
    val last: String,
    val generation: Long,
    val baseID: Int = -1,
    val personalID: Int = -1
)

internal class PinyinDecoder(
    private val base: PinyinPack?,
    private val personal: PinyinPack?,
    private val domains: List<PinyinPack> = emptyList(),
    private val english: PinyinPack? = null,
    private val assoc: AssocPack? = null
) {
    private data class Entry(
        val text: String,
        val freq: Int,
        val bonus: Int,
        val baseID: Int,
        val personalID: Int,
        val abbreviated: Boolean,
        val completion: Boolean
    ) {
        val rank get() = if (completion) 2 else if (abbreviated) 1 else 0
        val score get() = 64 * (31 - Integer.numberOfLeadingZeros(freq)) - 1152 + bonus - if (abbreviated && !completion) 192 else 0
    }

    private data class Path(val previous: Path?, val last: String, val score: Int) {
        val count: Int = (previous?.count ?: -1) + 1
        val text: String by lazy { if (previous == null) "" else previous.text + last }
    }

    private val order = compareByDescending<Path> { it.score }.thenBy { it.count }
        .thenComparator { a, b -> compareUTF8(a.text, b.text) }

    private val mountedDomains = domains.take(4)

    fun next(last: String, generation: Long, limit: Int = 16): List<Candidate> {
        if (last.isEmpty() || limit <= 0) return emptyList()
        val sidecar = assoc?.next(last, limit).orEmpty()
        val edges = when {
            sidecar.isNotEmpty() -> sidecar
            else -> {
                val baseEdges = base?.next(last, limit).orEmpty()
                if (baseEdges.isNotEmpty()) baseEdges
                else mountedDomains.firstNotNullOfOrNull { pack ->
                    pack.next(last, limit).takeIf { it.isNotEmpty() }
                }.orEmpty()
            }
        }
        return edges.map { Candidate(it.first, 0, it.first, generation) }
    }

    private fun transitionMap(from: String): Map<String, Int> {
        if (from.isEmpty()) return emptyMap()
        // Viterbi decoding uses base-zh.pack bigram weights (1..1024), matching Go/iOS.
        // MPA1 sidecar weights (up to 65535) are reserved for post-commit next() suggestions.
        return base?.next(from).orEmpty().toMap()
    }

    private fun matches(key: String, complete: Boolean, limit: Int): List<Entry>? {
        val merged = mutableMapOf<String, Entry>()
        var exists = false
        val packs = buildList {
            if (base != null) add(base to 0)
            for (domain in mountedDomains) add(domain to 64)
            if (personal != null) add(personal to 0)
        }
        for ((pack, domainBoost) in packs) {
            for (abbr in listOf(false, true)) {
                val match = pack.lookup(key, abbr, complete, limit)
                exists = exists || match.exists
                fun add(word: PinyinPack.Word, prefix: Boolean) {
                    val effectiveBonus = word.bonus + domainBoost
                    val old = merged[word.text]
                    val other = if (old != null) null else when {
                        pack === base -> personal?.wordFor(word.text)
                        pack === personal -> base?.wordFor(word.text)
                        else -> personal?.wordFor(word.text) ?: base?.wordFor(word.text)
                    }
                    val bestFreq = maxOf(word.freq, old?.freq ?: other?.freq ?: 0)
                    val bestBonus = maxOf(effectiveBonus, old?.bonus ?: other?.bonus ?: 0)
                    val baseId = if (pack === base) word.id else old?.baseID ?: (if (pack === personal) other?.id else base?.wordFor(word.text)?.id) ?: -1
                    val personalId = if (pack === personal) word.id else old?.personalID ?: (if (pack === base) other?.id else personal?.wordFor(word.text)?.id) ?: -1
                    val entry = Entry(word.text, bestFreq, bestBonus, baseId, personalId, abbr, prefix)
                    merged[word.text] = if (old != null && (old.rank < entry.rank || old.rank == entry.rank && !old.abbreviated)) {
                        entry.copy(abbreviated = old.abbreviated, completion = old.completion)
                    } else entry
                }
                match.exact.forEach { add(it, false) }
                match.prefix.forEach { add(it, true) }
            }
        }
        if (!exists) return null
        return merged.values.sortedWith(
            compareByDescending<Entry> { it.bonus }
                .thenByDescending { it.freq }
                .thenComparator { a, b -> compareUTF8(a.text, b.text) }
        )
    }

    private fun englishSegmentEntry(segment: String): Entry? {
        val en = english ?: return null
        if (segment.length < 2 || segment.any { it !in 'a'..'z' }) return null
        val exact = en.lookup(segment, abbreviated = false, complete = false, limit = 2).exact
        val best = exact.firstOrNull() ?: return null
        val hasUpper = best.text.any { it.isUpperCase() }
        // Protect short 2-3 letter lowercase Chinese pinyin syllables from being hijacked by English words,
        // while allowing branded/tech acronyms (AI, Go, UI, LLM, Docker, GitHub, Python).
        if (segment.length == 2 && !hasUpper) return null
        if (segment.length == 3 && !hasUpper && base?.lookup(segment, false, false, 1)?.exact?.isNotEmpty() == true) return null
        return Entry(best.text, best.freq, if (hasUpper) 64 else 0, -1, -1, abbreviated = false, completion = false)
    }

    fun decode(raw: String, generation: Long, previous: String = "", limit: Int = 32): List<Candidate> {
        require(raw.length <= 64)
        if (raw.isEmpty()) return emptyList()
        val extractLimit = limit.coerceIn(16, 128)
        val completionLimit = minOf(extractLimit, 32)
        val transitions = mutableMapOf<String, Map<String, Int>>()
        fun weight(from: String, to: String): Int = transitions.getOrPut(from) { transitionMap(from) }[to] ?: 0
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
                val segment = raw.substring(start, end)
                val entries = matches(segment, entire, if (start == 0) extractLimit else 16)
                val enSeg = if (english != null && (entries == null || segment.length >= 2)) englishSegmentEntry(segment) else null
                if (entries == null && enSeg == null) {
                    if (english == null || !english.lookup(segment, false, false, 1).exists) break
                    continue
                }
                if (entries != null) {
                    val groups = entries.groupBy { it.rank }
                    if (start == 0 && (entire || entries.any { !it.completion })) {
                        val choices = (0..(if (entire) 2 else 1)).flatMap { rank ->
                            val cap = if (rank == 2) completionLimit else extractLimit
                            groups[rank].orEmpty().take(cap)
                        }.sortedWith(
                            compareBy<Entry> { it.rank }
                                .thenByDescending { it.score + weight(previous, it.text) }
                                .thenComparator { a, b -> compareUTF8(a.text, b.text) }
                        )
                        val consumed = if (raw.getOrNull(end) == '\'') end + 1 else end
                        val items = choices.map {
                            val item = Candidate(it.text, consumed, it.text, generation, it.baseID, it.personalID)
                            if (entire && !it.completion && it.bonus >= 512) pinned.add(item)
                            item
                        }
                        if (entire) whole.addAll(items) else partial = items
                    }
                    // Keep Viterbi beam search strictly capped at 16 for consistent low latency.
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
                if (enSeg != null) {
                    for (path in beam) {
                        val splitPenalty = if (path.count > 0) 768 else 0
                        // Slightly penalize English segments so valid pure-Chinese full sentences win by default,
                        // while mixed phrases like "aimoxing" (AI模型) and "yongdocker" (用Docker) assemble cleanly.
                        val score = path.score + enSeg.score - 96 - splitPenalty
                        val old = paths[end][enSeg.text]
                        if (old != null && old.score > score) continue
                        val candidate = Path(path, enSeg.text, score)
                        if (old == null || order.compare(candidate, old) < 0) paths[end][enSeg.text] = candidate
                    }
                }
            }
        }
        val best = paths.last().values.filter { it.count > 0 }.minWithOrNull(order)
        val sentence = best?.let {
            Candidate(
                it.text, raw.length, it.last, generation,
                base?.wordFor(it.last)?.id ?: -1,
                personal?.wordFor(it.last)?.id ?: -1
            )
        }

        // Seamless Chinese-mode English candidates from base-en.pack
        val englishExact = mutableListOf<Candidate>()
        val englishPrefix = mutableListOf<Candidate>()
        if (english != null && raw.length >= 2 && '\'' !in raw) {
            val enMatch = english.lookup(raw, abbreviated = false, complete = raw.length >= 3, limit = 6)
            for (w in enMatch.exact) {
                if (raw.length == 2 && w.text.none { it.isUpperCase() }) continue
                englishExact.add(Candidate(w.text, raw.length, w.text, generation))
            }
            if (raw.length >= 3) {
                for (w in enMatch.prefix.take(3)) {
                    englishPrefix.add(Candidate(w.text, raw.length, w.text, generation))
                }
            }
        }

        val hasExactChineseWhole = whole.any { it.consumed == raw.length && it.baseID >= 0 || it.personalID >= 0 }
        val fallback = Candidate(raw, raw.length, "", generation)
        val ordered = buildList {
            addAll(pinned)
            if (!hasExactChineseWhole && englishExact.isNotEmpty() && sentence == null) {
                addAll(englishExact)
                addAll(whole)
            } else if (!hasExactChineseWhole && englishExact.isNotEmpty() &&
                sentence != null && sentence.text.none { it.code < 128 } && raw.length >= 3 &&
                englishExact.first().text.equals(raw, ignoreCase = true)
            ) {
                // No single Chinese word matches raw (e.g. "github", "docker", "chatgpt"),
                // promote exact English match ahead of broken multi-character pinyin splits.
                addAll(englishExact)
                add(sentence)
                addAll(whole)
            } else {
                if (sentence != null) add(sentence)
                if (whole.isNotEmpty()) {
                    add(whole.first())
                    addAll(englishExact)
                    addAll(whole.drop(1))
                } else {
                    addAll(englishExact)
                }
            }
            addAll(englishPrefix)
            addAll(partial)
        }
        return ordered.distinctBy { it.text to it.consumed }.ifEmpty { listOf(fallback) }
    }

    /**
     * English-mode prefix completion, canonical capitalization, and light edit-distance-1 spell correction.
     */
    fun decodeEnglish(raw: String, generation: Long, limit: Int = 8): List<Candidate> {
        val en = english ?: return emptyList()
        if (raw.isEmpty() || raw.length > 48) return emptyList()
        // Protect identifiers, paths, URLs, numbers, or intentional camelCase/all-caps acronyms from noisy rewriting.
        if (raw.any { it !in 'a'..'z' && it !in 'A'..'Z' }) return emptyList()
        val folded = raw.lowercase()
        val match = en.lookup(folded, abbreviated = false, complete = true, limit = limit)
        val out = linkedMapOf<String, Candidate>()
        fun addText(text: String) {
            if (out.size >= limit) return
            val cased = applyCasing(raw, text)
            out.putIfAbsent(cased, Candidate(cased, raw.length, cased, generation))
        }
        // Exact canonical word (e.g. github -> GitHub, iphone -> iPhone) first
        match.exact.forEach { addText(it.text) }
        // Prefix completions next
        match.prefix.forEach { addText(it.text) }
        // Light edit-distance-1 spell correction for length >= 4 when exact match is absent
        if (match.exact.isEmpty() && folded.length in 4..20 && out.size < limit) {
            val corrections = spellCorrect1(en, folded, limit = 4)
            corrections.forEach { addText(it.text) }
        }
        // Always ensure verbatim raw stays selectable if it differs from suggestions
        if (out.isNotEmpty() && !out.containsKey(raw)) {
            val list = out.values.toMutableList()
            if (list.size >= limit) list[list.lastIndex] = Candidate(raw, raw.length, raw, generation)
            else list.add(Candidate(raw, raw.length, raw, generation))
            return list
        }
        return out.values.toList()
    }

    private fun applyCasing(typed: String, dictWord: String): String {
        // Preserve canonical brand/acronym casing (e.g., GitHub, iPhone, OpenAI, ChatGPT, LLM, KV)
        if (dictWord.any { it.isUpperCase() }) return dictWord
        return when {
            typed.length > 1 && typed.all { it.isUpperCase() } -> dictWord.uppercase()
            typed.firstOrNull()?.isUpperCase() == true -> dictWord.replaceFirstChar { it.uppercaseChar() }
            else -> dictWord
        }
    }

    private fun spellCorrect1(en: PinyinPack, folded: String, limit: Int): List<PinyinPack.Word> {
        val found = linkedMapOf<String, Pair<Int, PinyinPack.Word>>() // text -> (cost, word)
        fun probe(candidateKey: String, cost: Int) {
            if (candidateKey.isEmpty() || candidateKey == folded) return
            val hits = en.lookup(candidateKey, abbreviated = false, complete = false, limit = 1).exact
            val word = hits.firstOrNull() ?: return
            val prev = found[word.text]
            if (prev == null || cost < prev.first || (cost == prev.first && word.freq > prev.second.freq)) {
                found[word.text] = cost to word
            }
        }
        // 1. Adjacent transpositions (lowest edit cost: 1)
        for (i in 0 until folded.length - 1) {
            if (folded[i] == folded[i + 1]) continue
            val arr = folded.toCharArray()
            val tmp = arr[i]; arr[i] = arr[i + 1]; arr[i + 1] = tmp
            probe(String(arr), 1)
        }
        // 2. Single deletions (cost: 2)
        for (i in folded.indices) {
            probe(folded.removeRange(i, i + 1), 2)
        }
        // 3. Adjacent QWERTY key substitutions (cost: 2)
        for (i in folded.indices) {
            val neighbors = QWERTY_NEIGHBORS[folded[i]] ?: continue
            val arr = folded.toCharArray()
            for (n in neighbors) {
                arr[i] = n
                probe(String(arr), 2)
            }
        }
        // 4. Single character insertions at/near tail or missing vowel (cost: 3, bounded)
        if (found.size < limit) {
            val common = "etaoinshrdlu"
            for (i in 0..folded.length) {
                for (c in common) {
                    val cand = folded.substring(0, i) + c + folded.substring(i)
                    probe(cand, 3)
                }
            }
        }
        return found.values
            .sortedWith(compareBy<Pair<Int, PinyinPack.Word>> { it.first }.thenByDescending { it.second.freq })
            .take(limit)
            .map { it.second }
    }

    companion object {
        private val QWERTY_NEIGHBORS = mapOf(
            'q' to "wa", 'w' to "qesa", 'e' to "wrds", 'r' to "etfd", 't' to "rygf",
            'y' to "tuhg", 'u' to "yijh", 'i' to "uokj", 'o' to "iplk", 'p' to "ol",
            'a' to "qwsz", 's' to "awedxz", 'd' to "serfcx", 'f' to "drtgvc", 'g' to "ftyhbv",
            'h' to "gyujnb", 'j' to "huikmn", 'k' to "jiolm", 'l' to "kop",
            'z' to "asx", 'x' to "zsdc", 'c' to "xdfv", 'v' to "cfgb", 'b' to "vghn",
            'n' to "bhjm", 'm' to "njk"
        )
    }
}
