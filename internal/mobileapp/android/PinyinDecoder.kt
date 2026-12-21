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
                    if (abbr && !prefix) {
                        if (!containsHan(word.text)) return
                        if (!complete && hasAsciiLetter(word.text)) return
                    }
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

    private fun englishSegmentEntry(segment: String, hasChineseExact: Boolean): Entry? {
        val en = english ?: return null
        if (segment.length < 2 || segment.any { it !in 'a'..'z' }) return null
        val exact = en.lookup(segment, abbreviated = false, complete = false, limit = 4).exact
        val best = exact.firstOrNull { allowEnglishInChinese(it.text, segment.length, hasChineseExact) } ?: return null
        val hasUpper = hasUpperAscii(best.text)
        return Entry(best.text, best.freq, if (hasUpper) 64 else -192, -1, -1, abbreviated = false, completion = false)
    }

    private data class FuzzyHit(val candidate: Candidate, val score: Int, val freq: Int)

    private fun fuzzyChinese(
        raw: String,
        generation: Long,
        previous: String,
        phoneticOnly: Boolean,
        minFreq: Int
    ): List<FuzzyHit> {
        val prevWeights = transitionMap(previous)
        val packs = buildList {
            if (base != null) add(base to 0)
            for (domain in mountedDomains) add(domain to 64)
            if (personal != null) add(personal to 0)
        }
        if (packs.isEmpty()) return emptyList()
        val hits = HashMap<String, FuzzyHit>()
        fun probe(variants: List<Pair<String, Int>>) {
            for ((vKey, penalty) in variants) {
                if (Thread.currentThread().isInterrupted) throw CancellationException()
                val merged = HashMap<String, Entry>()
                for ((pack, domainBoost) in packs) {
                    val match = pack.lookup(vKey, abbreviated = false, complete = false, limit = 3)
                    for (word in match.exact) {
                        if (!containsHan(word.text)) continue
                        val effectiveBonus = word.bonus + domainBoost
                        val old = merged[word.text]
                        val bestFreq = maxOf(word.freq, old?.freq ?: 0)
                        val bestBonus = maxOf(effectiveBonus, old?.bonus ?: 0)
                        val baseId = if (pack === base) word.id else old?.baseID ?: (base?.wordFor(word.text)?.id ?: -1)
                        val personalId = if (pack === personal) word.id else old?.personalID ?: (personal?.wordFor(word.text)?.id ?: -1)
                        merged[word.text] = Entry(word.text, bestFreq, bestBonus, baseId, personalId, abbreviated = false, completion = false)
                    }
                }
                for (entry in merged.values) {
                    if (entry.freq < minFreq) continue
                    val score = entry.score + (prevWeights[entry.text] ?: 0) - penalty
                    val prev = hits[entry.text]
                    if (prev != null && prev.score >= score) continue
                    hits[entry.text] = FuzzyHit(
                        Candidate(entry.text, raw.length, entry.text, generation, entry.baseID, entry.personalID),
                        score,
                        entry.freq
                    )
                }
            }
        }
        probe(generateChineseFuzzyVariants(raw, phoneticOnly))
        val bestPhaseAFreq = hits.values.maxOfOrNull { it.freq } ?: 0
        if (!phoneticOnly && bestPhaseAFreq < 50_000) {
            probe(generateQWERTYNeighborVariants(raw))
        }
        if (hits.isEmpty()) return emptyList()
        return hits.values.sortedWith(
            compareByDescending<FuzzyHit> { it.score }
                .thenByDescending { it.freq }
                .thenComparator { a, b -> compareUTF8(a.candidate.text, b.candidate.text) }
        ).take(5)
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
        var wholeExactCount = 0
        var hasExactZhFull = false
        var topExactZhFreq = 0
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
                val segHasZhExact = entries?.any { !it.abbreviated && !it.completion && containsHan(it.text) } == true
                val enSeg = if (english != null && (entries == null || segment.length >= 2)) englishSegmentEntry(segment, segHasZhExact) else null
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
                            if (entire && it.rank == 0 && containsHan(it.text)) {
                                hasExactZhFull = true
                                if (it.freq > topExactZhFreq) topExactZhFreq = it.freq
                            }
                            item
                        }
                        if (entire) {
                            wholeExactCount = choices.count { it.rank == 0 }
                            whole.addAll(items)
                        } else {
                            partial = items
                        }
                    }
                    // Keep Viterbi beam search strictly capped at 16 for consistent low latency.
                    for (rank in 0..1) for (entry in groups[rank].orEmpty().take(16)) {
                        val midShortPenalty = if (rank == 1 && end - start == 1 && end < raw.length) 576 else 0
                        for (path in beam) {
                            val splitPenalty = if (path.count > 0) 768 else 0
                            val score = path.score + entry.score + weight(path.last, entry.text) - splitPenalty - midShortPenalty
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
                        val score = path.score + enSeg.score - splitPenalty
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
        var hasExactBrandedEn = false
        if (english != null && raw.length >= 2 && '\'' !in raw) {
            val enMatch = english.lookup(raw, abbreviated = false, complete = raw.length >= 3, limit = 6)
            for (w in enMatch.exact) {
                if (raw.length >= 3 && hasUpperAscii(w.text)) hasExactBrandedEn = true
                if (!allowEnglishInChinese(w.text, raw.length, hasExactZhFull)) continue
                englishExact.add(Candidate(w.text, raw.length, w.text, generation))
            }
            if (raw.length >= 3) {
                for (w in enMatch.prefix.take(3)) {
                    englishPrefix.add(Candidate(w.text, raw.length, w.text, generation))
                }
            }
        }

        val fuzzy = if (pinned.isEmpty() && !hasExactBrandedEn && '\'' !in raw && raw.length in 2..20) {
            if (!hasExactZhFull) {
                fuzzyChinese(raw, generation, previous, phoneticOnly = false, minFreq = 1)
            } else if (topExactZhFreq < 30_000) {
                fuzzyChinese(raw, generation, previous, phoneticOnly = true, minFreq = maxOf(2000, topExactZhFreq * 2))
            } else emptyList()
        } else emptyList()

        val promoteFuzzy = !hasExactZhFull && fuzzy.isNotEmpty() && (
            best == null ||
            (best.count >= 2 && fuzzy[0].score > best.score) ||
            (best.count == 1 && !containsHan(best.text) && !hasUpperAscii(best.text) && fuzzy[0].score > best.score)
        )

        val enTypo = if (!hasExactZhFull && englishExact.isEmpty() && englishPrefix.isEmpty() &&
            english != null && raw.length >= 4 && '\'' !in raw
        ) {
            decodeEnglish(raw, generation, limit = 3).filter { !it.text.equals(raw, ignoreCase = false) }
        } else emptyList()
        val enSuggested = if (englishPrefix.isNotEmpty()) englishPrefix else enTypo
        val promoteEnSuggested = !hasExactZhFull && !promoteFuzzy && englishExact.isEmpty() &&
            enSuggested.isNotEmpty() && hasUpperAscii(enSuggested[0].text) &&
            (best == null || (best.count >= 2 && hasAsciiLetter(best.text)))

        val fallback = Candidate(raw, raw.length, "", generation)
        val ordered = buildList {
            addAll(pinned)
            if (promoteFuzzy) {
                fuzzy.forEach { add(it.candidate) }
            }
            if (promoteEnSuggested) {
                addAll(enSuggested)
            }
            if (!hasExactZhFull && !promoteFuzzy && englishExact.isNotEmpty() && sentence == null) {
                addAll(englishExact)
                addAll(whole)
            } else if (!hasExactZhFull && !promoteFuzzy && englishExact.isNotEmpty() &&
                sentence != null && sentence.text.none { it.code < 128 } && raw.length >= 3 &&
                englishExact.first().text.equals(raw, ignoreCase = true)
            ) {
                addAll(englishExact)
                add(sentence)
                addAll(whole)
            } else {
                if (sentence != null) add(sentence)
                if (!promoteFuzzy && !hasExactZhFull) {
                    fuzzy.forEach { add(it.candidate) }
                }
                if (englishExact.isNotEmpty()) {
                    if (whole.isNotEmpty()) {
                        add(whole.first())
                        addAll(englishExact)
                        addAll(whole.drop(1))
                    } else {
                        addAll(englishExact)
                    }
                } else if (hasExactZhFull && fuzzy.isNotEmpty()) {
                    val splitAt = minOf(wholeExactCount, whole.size)
                    addAll(whole.take(splitAt))
                    fuzzy.forEach { add(it.candidate) }
                    addAll(whole.drop(splitAt))
                } else {
                    addAll(whole)
                }
            }
            if (!promoteEnSuggested) {
                addAll(enSuggested)
            }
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
        private val CHINESE_MODE_TWO_LETTER_ENGLISH = setOf(
            "AI", "UI", "UX", "OS", "IP", "PR", "CI", "CD", "DB", "QA",
            "PM", "OK", "VS", "TV", "VR", "AR", "IO", "JS", "TS", "Go",
            "ID", "HR", "VP", "IT", "PC", "KV"
        )

        private val QWERTY_NEIGHBORS = mapOf(
            'q' to "wa", 'w' to "qesa", 'e' to "wrds", 'r' to "etfd", 't' to "rygf",
            'y' to "tuhg", 'u' to "yijh", 'i' to "uokj", 'o' to "iplk", 'p' to "ol",
            'a' to "qwsz", 's' to "awedxz", 'd' to "serfcx", 'f' to "drtgvc", 'g' to "ftyhbv",
            'h' to "gyujnb", 'j' to "huikmn", 'k' to "mjiol", 'l' to "kop",
            'z' to "asx", 'x' to "zsdc", 'c' to "xdfv", 'v' to "cfgb", 'b' to "vghn",
            'n' to "mbhj", 'm' to "njk"
        )

        private fun hasUpperAscii(text: String): Boolean = text.any { it in 'A'..'Z' }

        private fun hasAsciiLetter(text: String): Boolean = text.any { it in 'A'..'Z' || it in 'a'..'z' }

        private fun containsHan(text: String): Boolean {
            var i = 0
            while (i < text.length) {
                val cp = text.codePointAt(i)
                if (cp in 0x4E00..0x9FFF || cp in 0x3400..0x4DBF ||
                    cp in 0xF900..0xFAFF || cp in 0x20000..0x2FA1F
                ) return true
                i += Character.charCount(cp)
            }
            return false
        }

        private fun allowEnglishInChinese(word: String, keyLength: Int, hasChineseExact: Boolean): Boolean = when {
            keyLength < 2 -> false
            keyLength == 2 -> word in CHINESE_MODE_TWO_LETTER_ENGLISH
            keyLength == 3 -> hasUpperAscii(word) || !hasChineseExact
            else -> true
        }

        private fun isPinyinVowel(c: Char): Boolean =
            c == 'a' || c == 'e' || c == 'i' || c == 'o' || c == 'u' || c == 'v'

        private fun generateChineseFuzzyVariants(raw: String, phoneticOnly: Boolean): List<Pair<String, Int>> {
            if (raw.length !in 2..20 || '\'' in raw) return emptyList()
            val out = mutableListOf<Pair<String, Int>>()
            val seen = HashMap<String, Int>()
            seen[raw] = 0
            fun add(s: String, penalty: Int) {
                if (s.isEmpty() || s.length > 24 || out.size >= 32) return
                val prev = seen[s]
                if (prev != null) {
                    if (penalty < prev) {
                        seen[s] = penalty
                        val idx = out.indexOfFirst { it.first == s }
                        if (idx >= 0) out[idx] = s to penalty
                    }
                    return
                }
                seen[s] = penalty
                out.add(s to penalty)
            }

            // 1. ü spelling compatibility (j/q/x/y + v -> u; l/n + ue/ve/u/v)
            if ('v' in raw) {
                val arr = raw.toCharArray()
                var changed = false
                for (i in 1 until arr.size) {
                    val p = arr[i - 1]
                    if (arr[i] == 'v' && (p == 'j' || p == 'q' || p == 'x' || p == 'y')) {
                        arr[i] = 'u'
                        changed = true
                    }
                }
                if (changed) add(String(arr), 160)
            }
            for ((from, to) in listOf("lue" to "lve", "lve" to "lue", "nue" to "nve", "nve" to "nue")) {
                val idx = raw.indexOf(from)
                if (idx >= 0) add(raw.replaceRange(idx, idx + from.length, to), 160)
            }
            if (raw.length <= 4) {
                for ((from, to) in listOf("lu" to "lv", "lv" to "lu", "nu" to "nv", "nv" to "nu")) {
                    val idx = raw.indexOf(from)
                    if (idx >= 0) add(raw.replaceRange(idx, idx + from.length, to), 160)
                }
            }

            // 2. Flat / retroflex initials (z<->zh, c<->ch, s<->sh)
            val sites = mutableListOf<Pair<Int, Boolean>>()
            for (i in raw.indices) {
                if (sites.size >= 2) break
                val c = raw[i]
                if (c != 'z' && c != 'c' && c != 's') continue
                if (i > 0) {
                    val p = raw[i - 1]
                    if (!isPinyinVowel(p) && p != 'n' && p != 'g') continue
                }
                if (i + 1 < raw.length && raw[i + 1] == 'h') {
                    sites.add(i to true)
                } else if (i + 1 < raw.length && isPinyinVowel(raw[i + 1])) {
                    sites.add(i to false)
                }
            }
            fun applySite(s: String, site: Pair<Int, Boolean>): String =
                if (site.second) s.substring(0, site.first + 1) + s.substring(site.first + 2)
                else s.substring(0, site.first + 1) + "h" + s.substring(site.first + 1)
            for (st in sites) add(applySite(raw, st), 160)
            if (sites.size == 2) add(applySite(applySite(raw, sites[1]), sites[0]), 192)

            // 3. Front / back nasals (an<->ang, en<->eng, in<->ing), merged ng+g (yingai->yinggai), in->ian
            for (i in 0 until raw.length - 1) {
                val v = raw[i]
                if (raw[i + 1] != 'n' || (v != 'a' && v != 'e' && v != 'i' && v != 'o')) continue
                if (i + 2 < raw.length && raw[i + 2] == 'g') {
                    if (i + 3 < raw.length && raw[i + 3] in "aeou") {
                        add(raw.substring(0, i + 3) + "g" + raw.substring(i + 3), 160)
                    }
                    if (v != 'o') add(raw.substring(0, i + 2) + raw.substring(i + 3), 160)
                } else if (i + 2 == raw.length || !isPinyinVowel(raw[i + 2])) {
                    if (v != 'o') {
                        add(raw.substring(0, i + 2) + "g" + raw.substring(i + 2), 160)
                        if (v == 'i') add(raw.substring(0, i + 1) + "an" + raw.substring(i + 2), 200)
                    }
                }
            }

            if (phoneticOnly || raw.length < 4) return out

            // 4. Double-tap deduplication (niihao->nihao, wommen->women)
            for (i in 0 until raw.length - 1) {
                if (raw[i] == raw[i + 1]) add(raw.removeRange(i, i + 1), 192)
            }

            // 5. Adjacent transposition (nhiao->nihao, womne->women, shenem->shenme, kyei->keyi)
            for (i in 0 until raw.length - 1) {
                if (raw[i] != raw[i + 1]) {
                    val arr = raw.toCharArray()
                    val tmp = arr[i]; arr[i] = arr[i + 1]; arr[i + 1] = tmp
                    add(String(arr), 224)
                }
            }

            // 6. Missing trailing letter for multi-syllable phrases (buhaoyis->buhaoyisi)
            if (raw.length >= 5) {
                for (tail in "ieaougn") add(raw + tail, 256)
            }
            return out
        }

        private fun generateQWERTYNeighborVariants(raw: String): List<Pair<String, Int>> {
            if (raw.length !in 4..12 || '\'' in raw) return emptyList()
            val out = mutableListOf<Pair<String, Int>>()
            val seen = HashSet<String>()
            seen.add(raw)
            val arr = raw.toCharArray()
            for (i in arr.indices) {
                val orig = arr[i]
                val neighbors = QWERTY_NEIGHBORS[orig] ?: continue
                for (n in neighbors) {
                    arr[i] = n
                    val s = String(arr)
                    if (seen.add(s)) {
                        out.add(s to 320)
                        if (out.size >= 32) return out
                    }
                }
                arr[i] = orig
            }
            return out
        }
    }
}
