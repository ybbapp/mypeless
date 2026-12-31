package dev.mygo

import java.util.concurrent.CancellationException

internal data class Candidate(
    val text: String,
    val consumed: Int,
    val last: String,
    val generation: Long,
    val baseID: Int = -1,
    val personalID: Int = -1,
    val isAI: Boolean = false
)

internal class PinyinDecoder(
    private val base: PinyinPack?,
    private val personal: PinyinPack?,
    private val domains: List<PinyinPack> = emptyList(),
    private val english: PinyinPack? = null,
    private val assoc: AssocPack? = null,
    private val lm: LanguageModelPack? = null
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

    private data class Path(
        val previous: Path?,
        val last: String,
        val score: Int,
        val keyStart: Int = 0,
        val keyEnd: Int = 0,
        val midShort: Boolean = false
    ) {
        val count: Int = (previous?.count ?: -1) + 1
        val hasMidShort: Boolean = (previous?.hasMidShort == true) || midShort
        val text: String by lazy { if (previous == null) "" else previous.text + last }
    }

    private val order = compareByDescending<Path> { it.score }.thenBy { it.count }
        .thenComparator { a, b -> compareUTF8(a.text, b.text) }

    /**
     * Per-`decode()` ephemeral LM lookup cache (`lmIDCache` + `lm2Cache`) so each
     * unique word and bigram is queried from the mmap'd `LanguageModelPack` at most once.
     */
    private class LmScorer(private val lm: LanguageModelPack) {
        private val idCache = HashMap<String, Int>(64)
        private val score2Cache = HashMap<Long, Int>(128)

        fun wordID(text: String): Int {
            if (text.isEmpty()) return -1
            return idCache.getOrPut(text) { lm.wordID(text) }
        }

        private fun score2Q(w1: Int, w2: Int): Int {
            val key = (w1.toLong() shl 32) or (w2.toLong() and 0xFFFFFFFFL)
            return score2Cache.getOrPut(key) { lm.score2Q(w1, w2) }
        }

        fun transitionBoost(from: String, to: String): Int {
            if (from.isEmpty() || to.isEmpty()) return 0
            val w1 = wordID(from)
            if (w1 < 0) return 0
            val w2 = wordID(to)
            if (w2 < 0) return 0
            return LanguageModelPack.transitionBoostForScore2Q(score2Q(w1, w2))
        }

        fun trigramDelta(prev2: String, prev1: String, cur: String): Int {
            if (prev2.isEmpty() || prev1.isEmpty() || cur.isEmpty()) return 0
            val w1 = wordID(prev2)
            if (w1 < 0) return 0
            val w2 = wordID(prev1)
            if (w2 < 0) return 0
            val w3 = wordID(cur)
            if (w3 < 0) return 0
            val s2 = score2Q(w2, w3)
            val s3 = lm.score3QWithScore2Q(w1, w2, w3, s2)
            return LanguageModelPack.trigramDeltaForDiff(s3 - s2)
        }
    }

    /**
     * Inserts [candidate] into a Viterbi column preserving up to the top-2 best histories
     * (distinct `previous?.last`) per `candidate.last` so inline 3-gram scoring retains
     * competing 2-word contexts without beam explosion.
     */
    private fun insertBeamPath(column: MutableMap<String, MutableList<Path>>, candidate: Path) {
        val bucket = column.getOrPut(candidate.last) { ArrayList(2) }
        val prevLast = candidate.previous?.last.orEmpty()
        for (i in bucket.indices) {
            val existing = bucket[i]
            if (existing.previous?.last.orEmpty() == prevLast) {
                if (order.compare(candidate, existing) < 0) {
                    bucket[i] = candidate
                    if (bucket.size == 2 && order.compare(bucket[1], bucket[0]) < 0) {
                        val tmp = bucket[0]
                        bucket[0] = bucket[1]
                        bucket[1] = tmp
                    }
                }
                return
            }
        }
        if (bucket.size < 2) {
            bucket.add(candidate)
            if (bucket.size == 2 && order.compare(bucket[1], bucket[0]) < 0) {
                val tmp = bucket[0]
                bucket[0] = bucket[1]
                bucket[1] = tmp
            }
            return
        }
        if (order.compare(candidate, bucket[1]) < 0) {
            bucket[1] = candidate
            if (order.compare(bucket[1], bucket[0]) < 0) {
                val tmp = bucket[0]
                bucket[0] = bucket[1]
                bucket[1] = tmp
            }
        }
    }

    private fun extractBeam(column: Map<String, List<Path>>, width: Int): List<Path> {
        if (column.isEmpty()) return emptyList()
        val all = ArrayList<Path>(column.size * 2)
        for (bucket in column.values) {
            all.addAll(bucket)
        }
        all.sortWith(order)
        return if (all.size <= width) all else all.subList(0, width)
    }

    private val mountedDomains = domains.take(4)

    // Lightweight thread-safe single-session prefix DP cache.
    // Stores only the latest query (raw, previous, topLimit) and reuses completed
    // DP columns [0 until prevLen) when nextRaw extends prevRaw without apostrophes.
    private class SessionPrefixSnapshot(
        val raw: String,
        val previous: String,
        val topLimit: Int,
        val beams: Array<List<Path>>,
        val bestPrefix: List<Candidate>,
        val firstSyllableLen: Int,
        val firstSyllableChars: List<Candidate>,
        val fallbackFirstSyllableLen: Int,
        val fallbackFirstSyllableChars: List<Candidate>,
        val zhAliveAt: BooleanArray,
        val enAliveAt: BooleanArray,
        val lastResult: List<Candidate>
    )

    private val sessionCacheLock = Any()
    private var sessionCache: SessionPrefixSnapshot? = null

    private fun loadSessionCache(raw: String, previous: String, topLimit: Int): Pair<List<Candidate>?, SessionPrefixSnapshot?> {
        synchronized(sessionCacheLock) {
            val snap = sessionCache ?: return null to null
            if (snap.previous != previous || snap.topLimit != topLimit) return null to null
            if (snap.raw == raw) return snap.lastResult to null
            if (snap.raw.isNotEmpty() && raw.length > snap.raw.length &&
                '\'' !in snap.raw && '\'' !in raw && raw.startsWith(snap.raw)
            ) {
                return null to snap
            }
            return null to null
        }
    }

    private fun storeSessionCache(snapshot: SessionPrefixSnapshot?) {
        synchronized(sessionCacheLock) {
            sessionCache = snapshot
        }
    }

    fun next(last: String, generation: Long, limit: Int = 16): List<Candidate> =
        nextForContext(last, generation, extra = emptyList(), limit = limit)

    fun nextForContext(
        context: String,
        generation: Long,
        extra: List<String> = emptyList(),
        limit: Int = 16
    ): List<Candidate> {
        if (context.isEmpty() || limit <= 0) return emptyList()
        val results = ArrayList<Candidate>(limit)
        val seen = HashSet<String>(limit * 2)
        fun add(text: String) {
            if (text.isEmpty() || results.size >= limit) return
            if (seen.add(text)) {
                results.add(Candidate(text, 0, text, generation))
            }
        }
        for (item in extra) {
            add(item)
            if (results.size >= limit) return results
        }
        val queries = buildList {
            val suffixes = suffixQueries(context, maxChars = 4)
            if (suffixes.isEmpty()) {
                add(context)
            } else {
                if (context !in suffixes) add(context)
                addAll(suffixes)
            }
        }
        if (assoc != null) {
            for (q in queries) {
                val hits = assoc.next(q, limit)
                if (hits.isNotEmpty()) {
                    for ((text, _) in hits) {
                        add(text)
                        if (results.size >= limit) return results
                    }
                    break
                }
            }
        }
        if (results.size < limit && base != null) {
            for (q in queries) {
                val hits = base.next(q, limit)
                if (hits.isNotEmpty()) {
                    for ((text, _) in hits) {
                        add(text)
                        if (results.size >= limit) return results
                    }
                    break
                }
            }
        }
        if (results.size < limit && mountedDomains.isNotEmpty()) {
            for (q in queries) {
                var matchedDomain = false
                for (pack in mountedDomains) {
                    val hits = pack.next(q, limit)
                    if (hits.isNotEmpty()) {
                        matchedDomain = true
                        for ((text, _) in hits) {
                            add(text)
                            if (results.size >= limit) return results
                        }
                    }
                }
                if (matchedDomain) break
            }
        }
        return results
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

    private data class FuzzyVariant(val key: String, val penalty: Int, val syllables: Int)
    private data class FuzzyHit(val candidate: Candidate, val score: Int, val freq: Int, val penalty: Int)

    private fun fuzzyChinese(
        raw: String,
        generation: Long,
        previous: String,
        phoneticOnly: Boolean,
        hasExactZhFull: Boolean,
        allowThreeLetterNeighbor: Boolean,
        minFreq: Int,
        probeBudget: Int,
        transitions: MutableMap<String, Map<String, Int>>
    ): List<FuzzyHit> {
        val prevWeights = if (previous.isEmpty()) emptyMap() else transitions.getOrPut(previous) { transitionMap(previous) }
        val packs = buildList {
            if (base != null) add(base to 0)
            for (domain in mountedDomains) add(domain to 64)
            if (personal != null) add(personal to 0)
        }
        if (packs.isEmpty()) return emptyList()
        val budget = probeBudget.coerceIn(0, FUZZY_TOTAL_PROBE_BUDGET)
        if (budget <= 0) return emptyList()
        var probesUsed = 0
        val probedKeys = HashSet<String>(budget * 2)
        val hits = HashMap<String, FuzzyHit>()
        var bestPhaseAFreq = 0
        var bestPhaseAPenalty = Int.MAX_VALUE

        fun probe(variants: List<FuzzyVariant>) {
            for (v in variants) {
                if (probesUsed >= budget) break
                if (!probedKeys.add(v.key)) continue
                probesUsed++
                if (Thread.currentThread().isInterrupted) throw CancellationException()
                val merged = HashMap<String, Entry>()
                for ((pack, domainBoost) in packs) {
                    val match = pack.lookup(v.key, abbreviated = false, complete = false, limit = 3)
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
                    val score = entry.score + (prevWeights[entry.text] ?: 0) - v.penalty
                    if (entry.freq > bestPhaseAFreq) {
                        bestPhaseAFreq = entry.freq
                        bestPhaseAPenalty = v.penalty
                    } else if (entry.freq == bestPhaseAFreq && v.penalty < bestPhaseAPenalty) {
                        bestPhaseAPenalty = v.penalty
                    }
                    val prev = hits[entry.text]
                    if (prev != null && prev.score >= score) continue
                    hits[entry.text] = FuzzyHit(
                        Candidate(entry.text, raw.length, entry.text, generation, entry.baseID, entry.personalID),
                        score,
                        entry.freq,
                        v.penalty
                    )
                }
            }
        }
        probe(generateChineseFuzzyVariants(raw, phoneticOnly, hasExactZhFull, budget))
        val hasStrongPhaseAHit = bestPhaseAFreq >= 50_000 && bestPhaseAPenalty <= 256
        val remaining = budget - probesUsed
        if (!phoneticOnly && !hasStrongPhaseAHit && remaining > 0) {
            probe(generateQWERTYNeighborVariants(raw, allowThreeLetterNeighbor, remaining, probedKeys))
        }
        if (hits.isEmpty()) return emptyList()
        return hits.values.sortedWith(
            compareByDescending<FuzzyHit> { it.score }
                .thenByDescending { it.freq }
                .thenComparator { a, b -> compareUTF8(a.candidate.text, b.candidate.text) }
        ).take(5)
    }

    private data class SentenceVariant(val key: String, val penalty: Int, val syllables: Int, val phonetic: Boolean)
    private data class RepairedSentence(val candidate: Candidate, val score: Int, val count: Int)

    private fun viterbiChineseOnly(
        raw: String,
        previous: String,
        transitions: MutableMap<String, Map<String, Int>>,
        lmScorer: LmScorer? = null
    ): Path? {
        val n = raw.length
        if (n !in 1..40) return null
        val packs = buildList {
            if (base != null) add(base to 0)
            for (domain in mountedDomains) add(domain to 64)
            if (personal != null) add(personal to 0)
        }
        if (packs.isEmpty()) return null
        fun weight(from: String, to: String): Int {
            val baseW = transitions.getOrPut(from) { transitionMap(from) }[to] ?: 0
            return if (lmScorer == null) baseW else maxOf(baseW, lmScorer.transitionBoost(from, to))
        }
        val paths = Array(n + 1) { HashMap<String, Path>() }
        paths[0][previous] = Path(null, previous, 0)
        for (start in 0 until n) {
            if (paths[start].isEmpty()) continue
            val beam = paths[start].values.sortedWith(order).take(4)
            paths[start].clear()
            for (end in start + 1..n) {
                if (Thread.currentThread().isInterrupted) throw CancellationException()
                val seg = raw.substring(start, end)
                var hasPrefix = false
                val merged = HashMap<String, Entry>()
                for ((pack, domainBoost) in packs) {
                    val m = pack.lookup(seg, abbreviated = false, complete = false, limit = 6)
                    if (m.exists) hasPrefix = true
                    for (word in m.exact) {
                        if (!containsHan(word.text)) continue
                        val effBonus = word.bonus + domainBoost
                        val old = merged[word.text]
                        val bestFreq = maxOf(word.freq, old?.freq ?: 0)
                        val bestBonus = maxOf(effBonus, old?.bonus ?: 0)
                        val baseId = if (pack === base) word.id else old?.baseID ?: (base?.wordFor(word.text)?.id ?: -1)
                        val personalId = if (pack === personal) word.id else old?.personalID ?: (personal?.wordFor(word.text)?.id ?: -1)
                        merged[word.text] = Entry(word.text, bestFreq, bestBonus, baseId, personalId, abbreviated = false, completion = false)
                    }
                }
                if (!hasPrefix) break
                val entries = merged.values.sortedWith(
                    compareByDescending<Entry> { it.bonus }.thenByDescending { it.freq }.thenComparator { a, b -> compareUTF8(a.text, b.text) }
                ).take(6)
                for (entry in entries) {
                    for (path in beam) {
                        val splitPenalty = if (path.count > 0) 768 else 0
                        val prev2 = if (path.count >= 1) path.previous?.last.orEmpty() else ""
                        val delta3 = if (lmScorer != null && prev2.isNotEmpty()) {
                            lmScorer.trigramDelta(prev2, path.last, entry.text)
                        } else 0
                        val score = path.score + entry.score + weight(path.last, entry.text) + delta3 - splitPenalty
                        val old = paths[end][entry.text]
                        if (old != null && old.score > score) continue
                        val cand = Path(path, entry.text, score, start, end, false)
                        if (old == null || order.compare(cand, old) < 0) paths[end][entry.text] = cand
                    }
                }
            }
        }
        return paths[n].values.filter { it.count > 0 }.minWithOrNull(order)
    }

    private fun repairSentence(
        raw: String,
        generation: Long,
        previous: String,
        bestPath: Path?,
        hasPrefixCompletions: Boolean,
        transitions: MutableMap<String, Map<String, Int>>,
        lmScorer: LmScorer? = null
    ): List<RepairedSentence> {
        val n = raw.length
        if (n !in 4..32 || '\'' in raw) return emptyList()
        if (hasPrefixCompletions && bestPath != null && !bestPath.hasMidShort) return emptyList()
        val (syl, fwd, bwd) = pinyinSegmentMetrics(raw)
        val broken = bestPath == null || bestPath.hasMidShort || syl < 0

        val variants = ArrayList<SentenceVariant>()
        if (broken) {
            var lo = maxOf(0, minOf(fwd, bwd) - 3)
            var hi = minOf(n, maxOf(fwd, bwd) + 3)
            if (bestPath != null && bestPath.hasMidShort) {
                var cur: Path? = bestPath
                while (cur != null && cur.count > 0) {
                    if (cur.midShort) {
                        lo = minOf(lo, maxOf(0, cur.keyStart - 3))
                        hi = maxOf(hi, minOf(n, cur.keyEnd + 3))
                    }
                    cur = cur.previous
                }
            }
            variants.addAll(generateSentencePhoneticVariants(raw))
            variants.addAll(generateWindowTypoVariants(raw, lo, hi, maxSyllables = 0))
            if (variants.isEmpty() && n >= 8) {
                var bestSeed = ""
                var bestSeedReach = fwd
                var bestSeedPenalty = 0
                fun trySeed(cand: String, pen: Int) {
                    val r = pinyinSegmentMetrics(cand).second
                    if (r > bestSeedReach) {
                        bestSeedReach = r
                        bestSeed = cand
                        bestSeedPenalty = pen
                    }
                }
                for (i in lo until hi) {
                    if (i + 1 < n) {
                        if (raw[i] == raw[i + 1]) {
                            trySeed(raw.removeRange(i, i + 1), 192)
                        } else {
                            val arr = raw.toCharArray()
                            val tmp = arr[i]; arr[i] = arr[i + 1]; arr[i + 1] = tmp
                            trySeed(String(arr), 224)
                        }
                    }
                }
                for (i in lo until hi) {
                    val neighbors = QWERTY_NEIGHBORS[raw[i]] ?: continue
                    val arr = raw.toCharArray()
                    val orig = arr[i]
                    for (nb in neighbors) {
                        arr[i] = nb
                        trySeed(String(arr), 300)
                    }
                    arr[i] = orig
                }
                if (bestSeed.isNotEmpty()) {
                    val (_, f2, b2) = pinyinSegmentMetrics(bestSeed)
                    val lo2 = maxOf(0, minOf(f2, b2) - 3)
                    val hi2 = minOf(bestSeed.length, maxOf(f2, b2) + 3)
                    for (v in generateSentencePhoneticVariants(bestSeed)) {
                        variants.add(v.copy(penalty = v.penalty + bestSeedPenalty))
                    }
                    for (v in generateWindowTypoVariants(bestSeed, lo2, hi2, maxSyllables = 0)) {
                        variants.add(v.copy(penalty = v.penalty + bestSeedPenalty))
                    }
                }
            }
        } else if (bestPath.count >= 2) {
            variants.addAll(generateSentencePhoneticVariants(raw))
            var weakLo = n
            var weakHi = 0
            var cur: Path? = bestPath
            while (cur != null && cur.count > 0) {
                if (cur.last.length == 1) {
                    weakLo = minOf(weakLo, cur.keyStart)
                    weakHi = maxOf(weakHi, cur.keyEnd)
                }
                cur = cur.previous
            }
            if (weakLo < weakHi && (weakHi - weakLo) <= 10) {
                variants.addAll(generateWindowTypoVariants(raw, maxOf(0, weakLo - 2), minOf(n, weakHi + 2), maxSyllables = syl))
            }
        }

        if (variants.isEmpty()) return emptyList()
        val bestByKey = HashMap<String, SentenceVariant>()
        for (v in variants) {
            val old = bestByKey[v.key]
            if (old == null || v.penalty < old.penalty) bestByKey[v.key] = v
        }
        val pass1Budget = if (broken && n >= 10) maxOf(1, REPAIR_VITERBI_BUDGET - 2) else REPAIR_VITERBI_BUDGET
        val unique = bestByKey.values.sortedWith(
            compareBy<SentenceVariant> { it.penalty + it.syllables * 96 }
                .thenBy { it.penalty }
                .thenComparator { a, b -> compareUTF8(a.key, b.key) }
        ).take(pass1Budget)

        val resultsByText = HashMap<String, RepairedSentence>()
        var bestBrokenKey = ""
        var bestBrokenPenalty = 0
        var bestBrokenPath: Path? = null
        var viterbiUsed = 0

        for (v in unique) {
            if (viterbiUsed >= REPAIR_VITERBI_BUDGET) break
            viterbiUsed++
            val p = viterbiChineseOnly(v.key, previous, transitions, lmScorer) ?: continue
            if (p.count == 0) continue
            val text = p.text
            if (!containsHan(text) || text.length < 2) continue
            val adjScore = p.score - v.penalty
            if (broken && (bestBrokenPath == null || adjScore > bestBrokenPath.score - bestBrokenPenalty)) {
                bestBrokenKey = v.key
                bestBrokenPenalty = v.penalty
                bestBrokenPath = p
            }
            if (bestPath != null && !bestPath.hasMidShort && syl > 0) {
                if (p.count < bestPath.count) {
                    if (adjScore <= bestPath.score) continue
                } else if (v.phonetic) {
                    if (adjScore <= bestPath.score + 128) continue
                } else {
                    continue
                }
            }
            val cand = Candidate(
                text, n, p.last, generation,
                base?.wordFor(p.last)?.id ?: -1,
                personal?.wordFor(p.last)?.id ?: -1
            )
            val old = resultsByText[text]
            if (old == null || adjScore > old.score) {
                resultsByText[text] = RepairedSentence(cand, adjScore, p.count)
            }
        }

        if (broken && viterbiUsed < REPAIR_VITERBI_BUDGET && bestBrokenPath != null && bestBrokenPath.count >= 3) {
            val phon = generateSentencePhoneticVariants(bestBrokenKey).take(REPAIR_VITERBI_BUDGET - viterbiUsed)
            for (pv in phon) {
                if (viterbiUsed >= REPAIR_VITERBI_BUDGET) break
                viterbiUsed++
                val p = viterbiChineseOnly(pv.key, previous, transitions, lmScorer) ?: continue
                if (p.count == 0 || p.count >= bestBrokenPath.count) continue
                val text = p.text
                if (!containsHan(text) || text.length < 2) continue
                val adjScore = p.score - (bestBrokenPenalty + pv.penalty)
                if (adjScore <= bestBrokenPath.score - bestBrokenPenalty) continue
                val cand = Candidate(
                    text, n, p.last, generation,
                    base?.wordFor(p.last)?.id ?: -1,
                    personal?.wordFor(p.last)?.id ?: -1
                )
                val old = resultsByText[text]
                if (old == null || adjScore > old.score) {
                    resultsByText[text] = RepairedSentence(cand, adjScore, p.count)
                }
            }
        }

        return resultsByText.values.sortedWith(
            compareByDescending<RepairedSentence> { it.score }
                .thenBy { it.count }
                .thenComparator { a, b -> compareUTF8(a.candidate.text, b.candidate.text) }
        ).take(3)
    }

    fun decode(raw: String, generation: Long, previous: String = "", limit: Int = 32): List<Candidate> {
        require(raw.length <= 64)
        if (raw.isEmpty()) {
            storeSessionCache(null)
            return emptyList()
        }
        val extractLimit = limit.coerceIn(16, 128)
        val completionLimit = minOf(extractLimit, 32)
        val (exactCached, reusableSnap) = loadSessionCache(raw, previous, extractLimit)
        if (exactCached != null) {
            return exactCached.map { it.copy(generation = generation) }
        }
        val reusableEnd = reusableSnap?.raw?.length ?: 0

        val transitions = mutableMapOf<String, Map<String, Int>>()
        val lmScorer = lm?.let(::LmScorer)
        fun weight(from: String, to: String): Int {
            val baseW = transitions.getOrPut(from) { transitionMap(from) }[to] ?: 0
            return if (lmScorer == null) baseW else maxOf(baseW, lmScorer.transitionBoost(from, to))
        }
        val paths = Array(raw.length + 1) { HashMap<String, MutableList<Path>>() }
        val savedBeams = Array<List<Path>>(raw.length) { emptyList() }
        val zhAliveAt = BooleanArray(raw.length) { true }
        val enAliveAt = BooleanArray(raw.length) { english != null }
        val targetFirstLen = firstSyllableLength(raw)
        var partial = emptyList<Candidate>()
        var firstSyllableChars = emptyList<Candidate>()
        var fallbackFirstSyllableLen = 0
        var fallbackFirstSyllableChars = emptyList<Candidate>()
        if (reusableSnap != null) {
            for (i in 0 until reusableEnd) {
                savedBeams[i] = reusableSnap.beams[i]
                for (p in reusableSnap.beams[i]) {
                    insertBeamPath(paths[i], p)
                }
            }
            partial = reusableSnap.bestPrefix.map { it.copy(generation = generation) }
            if (targetFirstLen > 0 && reusableSnap.firstSyllableLen == targetFirstLen) {
                firstSyllableChars = reusableSnap.firstSyllableChars.map { it.copy(generation = generation) }
            }
            fallbackFirstSyllableLen = reusableSnap.fallbackFirstSyllableLen
            fallbackFirstSyllableChars = reusableSnap.fallbackFirstSyllableChars.map { it.copy(generation = generation) }
        } else {
            insertBeamPath(paths[0], Path(null, previous, 0))
        }

        val whole = mutableListOf<Candidate>()
        var wholeExactCount = 0
        var hasExactZhFull = false
        var topExactZhFreq = 0
        var topCompletionFreq = 0
        val pinned = mutableListOf<Candidate>()
        for (start in raw.indices) {
            if (paths[start].isEmpty()) continue
            val beam = if (reusableSnap != null && start < reusableEnd) {
                savedBeams[start]
            } else {
                val b = extractBeam(paths[start], VITERBI_BEAM_WIDTH)
                savedBeams[start] = b
                b
            }
            paths[start].clear()
            if (raw[start] == '\'') {
                beam.forEach { insertBeamPath(paths[start + 1], it) }
                continue
            }
            val startEnd: Int
            var zhMatchedPrefix: Boolean
            var enMatchedPrefix: Boolean
            if (reusableSnap != null && start < reusableEnd) {
                startEnd = maxOf(start + 1, reusableEnd)
                if (start + 1 < reusableEnd) {
                    zhMatchedPrefix = reusableSnap.zhAliveAt[start]
                    enMatchedPrefix = reusableSnap.enAliveAt[start]
                } else {
                    zhMatchedPrefix = true
                    enMatchedPrefix = english != null
                }
            } else {
                startEnd = start + 1
                zhMatchedPrefix = true
                enMatchedPrefix = english != null
            }
            if (!zhMatchedPrefix && !enMatchedPrefix) {
                zhAliveAt[start] = false
                enAliveAt[start] = false
                continue
            }
            for (end in startEnd..raw.length) {
                if (Thread.currentThread().isInterrupted) throw CancellationException()
                if (raw[end - 1] == '\'') break
                val entire = start == 0 && end == raw.length
                val segment = raw.substring(start, end)
                val entries = if (zhMatchedPrefix) matches(segment, entire, if (start == 0) extractLimit else 16) else null
                if (entries == null) zhMatchedPrefix = false
                val segHasZhExact = entries?.any { !it.abbreviated && !it.completion && containsHan(it.text) } == true
                val enSeg = if (enMatchedPrefix && english != null && (entries == null || segment.length >= 2)) englishSegmentEntry(segment, segHasZhExact) else null
                if (enMatchedPrefix && english != null && enSeg == null && !english.lookup(segment, false, false, 1).exists) {
                    enMatchedPrefix = false
                }
                if (end == raw.length - 1) {
                    zhAliveAt[start] = zhMatchedPrefix
                    enAliveAt[start] = enMatchedPrefix
                }
                if (entries == null && enSeg == null) {
                    if (!enMatchedPrefix && !zhMatchedPrefix) {
                        if (end < raw.length - 1) {
                            zhAliveAt[start] = false
                            enAliveAt[start] = false
                        }
                        break
                    }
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
                            if (entire && it.rank == 2 && containsHan(it.text) && it.freq > topCompletionFreq) {
                                topCompletionFreq = it.freq
                            }
                            item
                        }
                        if (entire) {
                            wholeExactCount = choices.count { it.rank == 0 }
                            whole.addAll(items)
                        } else {
                            partial = items
                            val captureTarget = end == targetFirstLen
                            val captureFallback = end in 1..6 &&
                                segment in VALID_PINYIN_SYLLABLES &&
                                end >= fallbackFirstSyllableLen
                            if (captureTarget || captureFallback) {
                                val exactSingles = extractSingleCharCandidates(
                                    entries = groups[0].orEmpty(),
                                    consumed = consumed,
                                    generation = generation,
                                    previous = previous,
                                    limit = extractLimit,
                                    weight = ::weight
                                )
                                if (exactSingles.isNotEmpty()) {
                                    if (captureTarget) {
                                        firstSyllableChars = exactSingles
                                    }
                                    if (captureFallback) {
                                        fallbackFirstSyllableLen = end
                                        fallbackFirstSyllableChars = exactSingles
                                    }
                                }
                            }
                        }
                    }
                    // Keep Viterbi beam search strictly capped at 16 for consistent low latency.
                    for (rank in 0..1) for (entry in groups[rank].orEmpty().take(16)) {
                        val isOneLetterMidShort = rank == 1 && end - start == 1 && end < raw.length
                        val isMidShort = rank == 1 && end < raw.length
                        val midShortPenalty = if (isOneLetterMidShort) 576 else 0
                        for (path in beam) {
                            val splitPenalty = if (path.count > 0) 768 else 0
                            val prev2 = if (path.count >= 1) path.previous?.last.orEmpty() else ""
                            val delta3 = if (lmScorer != null && prev2.isNotEmpty()) {
                                lmScorer.trigramDelta(prev2, path.last, entry.text)
                            } else 0
                            val score = path.score + entry.score + weight(path.last, entry.text) + delta3 - splitPenalty - midShortPenalty
                            val candidate = Path(path, entry.text, score, start, end, isMidShort)
                            insertBeamPath(paths[end], candidate)
                        }
                    }
                }
                if (enSeg != null) {
                    for (path in beam) {
                        val splitPenalty = if (path.count > 0) 768 else 0
                        val score = path.score + enSeg.score - splitPenalty
                        val candidate = Path(path, enSeg.text, score)
                        insertBeamPath(paths[end], candidate)
                    }
                }
            }
        }
        val finalPaths = paths.last().values.flatMap { it }.filter { it.count > 0 }.sortedWith(order)
        val best = finalPaths.firstOrNull()
        if (targetFirstLen > 0 && firstSyllableChars.isEmpty()) {
            val firstSeg = raw.substring(0, targetFirstLen)
            if (firstSeg in VALID_PINYIN_SYLLABLES) {
                val firstEntries = matches(firstSeg, complete = false, limit = extractLimit)
                if (firstEntries != null) {
                    val consumed = if (raw.getOrNull(targetFirstLen) == '\'') targetFirstLen + 1 else targetFirstLen
                    firstSyllableChars = extractSingleCharCandidates(
                        entries = firstEntries.filter { it.rank == 0 },
                        consumed = consumed,
                        generation = generation,
                        previous = previous,
                        limit = extractLimit,
                        weight = ::weight
                    )
                }
            }
        }
        val effectiveFirstSyllableChars = firstSyllableChars.ifEmpty { fallbackFirstSyllableChars }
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

        val fuzzy = if (pinned.isEmpty() && !hasExactBrandedEn && '\'' !in raw && raw.length in 2..QWERTY_LEN_MAX) {
            when {
                !hasExactZhFull -> fuzzyChinese(
                    raw, generation, previous,
                    phoneticOnly = false, hasExactZhFull = false,
                    allowThreeLetterNeighbor = raw.length == 3,
                    minFreq = 1, probeBudget = FUZZY_TOTAL_PROBE_BUDGET,
                    transitions = transitions
                )
                topExactZhFreq < 5_000 -> fuzzyChinese(
                    raw, generation, previous,
                    phoneticOnly = true, hasExactZhFull = true,
                    allowThreeLetterNeighbor = raw.length == 3,
                    minFreq = maxOf(20_000, topExactZhFreq * 5),
                    probeBudget = FUZZY_TOTAL_PROBE_BUDGET,
                    transitions = transitions
                )
                topExactZhFreq < 30_000 -> fuzzyChinese(
                    raw, generation, previous,
                    phoneticOnly = true, hasExactZhFull = true,
                    allowThreeLetterNeighbor = false,
                    minFreq = maxOf(2_000, topExactZhFreq * 2),
                    probeBudget = FUZZY_TOTAL_PROBE_BUDGET,
                    transitions = transitions
                )
                topExactZhFreq < 100_000 -> fuzzyChinese(
                    raw, generation, previous,
                    phoneticOnly = true, hasExactZhFull = true,
                    allowThreeLetterNeighbor = false,
                    minFreq = maxOf(200_000, topExactZhFreq * 5),
                    probeBudget = 6,
                    transitions = transitions
                )
                else -> emptyList()
            }
        } else emptyList()

        val blockedByHighFreqCompletion = fuzzy.isNotEmpty() && topCompletionFreq > 0 && fuzzy[0].freq < topCompletionFreq
        val promoteFuzzy = !hasExactZhFull && fuzzy.isNotEmpty() && !blockedByHighFreqCompletion && (
            best == null ||
            (best.count >= 2 && fuzzy[0].score > best.score) ||
            (best.count == 1 && !containsHan(best.text) && !hasUpperAscii(best.text) && fuzzy[0].score > best.score) ||
            (best.count == 1 && containsHan(best.text) && fuzzy[0].score > best.score + 256)
        )

        val sentenceRepairs = if (pinned.isEmpty() && !hasExactZhFull && !hasExactBrandedEn && !promoteFuzzy &&
            '\'' !in raw && raw.length in 4..32 && (best == null || best.hasMidShort || best.count >= 2)
        ) {
            repairSentence(raw, generation, previous, best, hasPrefixCompletions = whole.isNotEmpty(), transitions = transitions, lmScorer = lmScorer)
        } else emptyList()
        val promoteSentenceRepair = sentenceRepairs.isNotEmpty() && (
            best == null || best.hasMidShort || sentenceRepairs[0].score > best.score
        )

        val enTypo = if (!hasExactZhFull && englishExact.isEmpty() && englishPrefix.isEmpty() &&
            english != null && raw.length >= 4 && '\'' !in raw
        ) {
            decodeEnglish(raw, generation, limit = 3).filter { !it.text.equals(raw, ignoreCase = false) }
        } else emptyList()
        val enSuggested = if (englishPrefix.isNotEmpty()) englishPrefix else enTypo
        val promoteEnSuggested = !hasExactZhFull && !promoteFuzzy && !promoteSentenceRepair && englishExact.isEmpty() &&
            enSuggested.isNotEmpty() && hasUpperAscii(enSuggested[0].text) &&
            (best == null || (best.count >= 2 && hasAsciiLetter(best.text)))

        val fallback = Candidate(raw, raw.length, "", generation)
        val ordered = buildList {
            addAll(pinned)
            if (promoteFuzzy) {
                fuzzy.forEach { add(it.candidate) }
            }
            if (promoteSentenceRepair) {
                sentenceRepairs.forEach { add(it.candidate) }
            }
            if (promoteEnSuggested) {
                addAll(enSuggested)
            }
            if (!hasExactZhFull && !promoteFuzzy && !promoteSentenceRepair && englishExact.isNotEmpty() && sentence == null) {
                addAll(englishExact)
                addAll(whole)
            } else if (!hasExactZhFull && !promoteFuzzy && !promoteSentenceRepair && englishExact.isNotEmpty() &&
                sentence != null && sentence.text.none { it.code < 128 } && raw.length >= 3 &&
                englishExact.first().text.equals(raw, ignoreCase = true)
            ) {
                addAll(englishExact)
                add(sentence)
                addAll(whole)
            } else {
                if (sentence != null) add(sentence)
                if (!promoteSentenceRepair && sentenceRepairs.isNotEmpty()) {
                    sentenceRepairs.forEach { add(it.candidate) }
                }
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
            addAll(effectiveFirstSyllableChars)
        }
        val finalResult = ordered.distinctBy { it.text to it.consumed }.ifEmpty { listOf(fallback) }
        storeSessionCache(
            SessionPrefixSnapshot(
                raw = raw,
                previous = previous,
                topLimit = extractLimit,
                beams = savedBeams,
                bestPrefix = partial,
                firstSyllableLen = if (firstSyllableChars.isNotEmpty()) targetFirstLen else 0,
                firstSyllableChars = firstSyllableChars,
                fallbackFirstSyllableLen = fallbackFirstSyllableLen,
                fallbackFirstSyllableChars = fallbackFirstSyllableChars,
                zhAliveAt = zhAliveAt,
                enAliveAt = enAliveAt,
                lastResult = finalResult
            )
        )
        return finalResult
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
        private const val VITERBI_BEAM_WIDTH = 10
        private const val FUZZY_TOTAL_PROBE_BUDGET = 24
        private const val REPAIR_VITERBI_BUDGET = 6
        private const val QWERTY_LEN_MIN = 4
        private const val QWERTY_LEN_MAX = 24
        private const val QWERTY_THREE_LETTER_CAP = 6
        private const val MID_INSERT_CAP_BROKEN = 12
        private const val MID_INSERT_CAP_VALID = 8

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

        private fun isSingleHanChar(text: String): Boolean =
            text.codePointCount(0, text.length) == 1 && containsHan(text)

        private fun firstSyllableLength(raw: String): Int {
            val apostrophe = raw.indexOf('\'')
            if (apostrophe > 0) {
                val head = raw.substring(0, apostrophe)
                val fmt = formatPreedit(head)
                val sp = fmt.indexOf(' ')
                val len = if (sp > 0) sp else head.length
                return if (len in 1 until raw.length) len else 0
            }
            val fmt = formatPreedit(raw)
            val sp = fmt.indexOf(' ')
            return if (sp in 1 until raw.length) sp else 0
        }

        private fun extractSingleCharCandidates(
            entries: List<Entry>,
            consumed: Int,
            generation: Long,
            previous: String,
            limit: Int,
            weight: (String, String) -> Int
        ): List<Candidate> = entries
            .filter { isSingleHanChar(it.text) }
            .sortedWith(
                compareByDescending<Entry> { it.score + weight(previous, it.text) }
                    .thenByDescending { it.freq }
                    .thenComparator { a, b -> compareUTF8(a.text, b.text) }
            )
            .take(limit)
            .map { Candidate(it.text, consumed, it.text, generation, it.baseID, it.personalID) }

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

        private fun generateChineseFuzzyVariants(
            raw: String,
            phoneticOnly: Boolean,
            hasExactZhFull: Boolean,
            maxCount: Int
        ): List<FuzzyVariant> {
            val n = raw.length
            if (n !in 2..QWERTY_LEN_MAX || '\'' in raw) return emptyList()
            val (inputSyl, inputFwd, inputBwd) = pinyinSegmentMetrics(raw)
            val isBroken = inputSyl < 0
            val out = mutableListOf<FuzzyVariant>()
            val seen = HashMap<String, Int>()
            val indexByKey = HashMap<String, Int>()
            seen[raw] = 0

            fun add(s: String, penalty: Int, requireValid: Boolean = true) {
                if (s.isEmpty() || s.length > 28) return
                val prev = seen[s]
                if (prev != null && prev <= penalty) return
                val syl = pinyinSegmentMetrics(s).first
                if (requireValid && syl <= 0) return
                val idx = indexByKey[s]
                if (idx != null) {
                    seen[s] = penalty
                    out[idx] = FuzzyVariant(s, penalty, syl)
                    return
                }
                seen[s] = penalty
                indexByKey[s] = out.size
                out.add(FuzzyVariant(s, penalty, syl))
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
            if (n <= 4) {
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
                if (i + 1 < n && raw[i + 1] == 'h') {
                    sites.add(i to true)
                } else if (i + 1 < n && isPinyinVowel(raw[i + 1])) {
                    sites.add(i to false)
                }
            }
            fun applySite(s: String, site: Pair<Int, Boolean>): String =
                if (site.second) s.substring(0, site.first + 1) + s.substring(site.first + 2)
                else s.substring(0, site.first + 1) + "h" + s.substring(site.first + 1)
            for (st in sites) add(applySite(raw, st), 160)
            if (sites.size == 2) add(applySite(applySite(raw, sites[1]), sites[0]), 192)

            // 3. Front / back nasals (an<->ang, en<->eng, in<->ing), merged ng+g (yingai->yinggai), in->ian
            for (i in 0 until n - 1) {
                val v = raw[i]
                if (raw[i + 1] != 'n' || (v != 'a' && v != 'e' && v != 'i' && v != 'o')) continue
                if (i + 2 < n && raw[i + 2] == 'g') {
                    if (i + 3 < n && raw[i + 3] in "aeou") {
                        add(raw.substring(0, i + 3) + "g" + raw.substring(i + 3), 160)
                    }
                    if (v != 'o') add(raw.substring(0, i + 2) + raw.substring(i + 3), 160)
                } else if (i + 2 == n || !isPinyinVowel(raw[i + 2])) {
                    if (v != 'o') {
                        add(raw.substring(0, i + 2) + "g" + raw.substring(i + 2), 160)
                        if (v == 'i') add(raw.substring(0, i + 1) + "an" + raw.substring(i + 2), 200)
                    }
                }
            }

            // 4. n <-> l fuzzy initials (e.g. luli <-> nuli, li <-> ni, la <-> na), penalty 180
            var nlCount = 0
            for (i in raw.indices) {
                if (nlCount >= 2) break
                val c = raw[i]
                if (c != 'n' && c != 'l') continue
                if (i + 1 >= n || !isPinyinVowel(raw[i + 1])) continue
                if (i > 0) {
                    val p = raw[i - 1]
                    if (!isPinyinVowel(p) && p != 'n' && p != 'g') continue
                }
                nlCount++
                val arr = raw.toCharArray()
                arr[i] = if (c == 'n') 'l' else 'n'
                add(String(arr), 180)
            }

            // 5. f <-> h fuzzy initials (e.g. fu <-> hu, fa <-> ha), penalty 200
            var fhCount = 0
            for (i in raw.indices) {
                if (fhCount >= 2) break
                val c = raw[i]
                if (c != 'f' && c != 'h') continue
                if (i + 1 >= n || !isPinyinVowel(raw[i + 1])) continue
                if (i > 0) {
                    val p = raw[i - 1]
                    // Exclude digraphs zh/ch/sh; only treat h as an initial after syllable boundary.
                    if (!isPinyinVowel(p) && p != 'n' && p != 'g') continue
                }
                fhCount++
                val arr = raw.toCharArray()
                arr[i] = if (c == 'f') 'h' else 'f'
                add(String(arr), 200)
            }

            if (phoneticOnly || n < 4) {
                return out.sortedWith(
                    compareBy<FuzzyVariant> { it.penalty }
                        .thenBy { it.syllables }
                        .thenComparator { a, b -> compareUTF8(a.key, b.key) }
                ).take(maxCount)
            }

            val lo = if (isBroken) maxOf(0, minOf(inputFwd, inputBwd) - 3) else 0
            val hi = if (isBroken) minOf(n, maxOf(inputFwd, inputBwd) + 3) else n

            // 6. Double-tap deduplication (niihao->nihao, wommen->women, nnihao->nihao)
            for (i in 0 until n - 1) {
                if (raw[i] == raw[i + 1]) add(raw.removeRange(i, i + 1), 192)
            }

            // 7. Adjacent transposition (nhiao->nihao, womne->women, shenem->shenme, kyei->keyi)
            for (i in 0 until n - 1) {
                if (raw[i] != raw[i + 1]) {
                    val arr = raw.toCharArray()
                    val tmp = arr[i]; arr[i] = arr[i + 1]; arr[i + 1] = tmp
                    add(String(arr), 224)
                }
            }

            // 8. Word-level extra character deletion for unsegmentable input
            //    (e.g. nihaoi->nihao neighbor penalty 230, jintiant->jintian / nihaob->nihao dangling penalty 250)
            if (isBroken) {
                for (i in lo until hi) {
                    val adjNeighbor = (i > 0 && isQWERTYNeighbor(raw[i], raw[i - 1])) ||
                        (i + 1 < n && isQWERTYNeighbor(raw[i], raw[i + 1]))
                    if (adjNeighbor) {
                        add(raw.removeRange(i, i + 1), 230)
                    } else if (i >= inputFwd || i < inputBwd || i == n - 1) {
                        add(raw.removeRange(i, i + 1), 250)
                    }
                }
            }

            // 9. Missing vowel/nasal/h insertion (shnme->shenme, sheme->shenme, wanshag->wanshang, buhaoyis->buhaoyisi)
            val inserts = "aeioungh"
            val insertCandidates = ArrayList<FuzzyVariant>()
            val insertSeen = HashSet<String>()
            insertSeen.add(raw)
            if (isBroken) {
                for (i in lo..hi) {
                    val penalty = if (i == n) 256 else 240
                    for (ch in inserts) {
                        val s = raw.substring(0, i) + ch + raw.substring(i)
                        if (s in seen || !insertSeen.add(s)) continue
                        val syl = pinyinSegmentMetrics(s).first
                        if (syl > 0) insertCandidates.add(FuzzyVariant(s, penalty, syl))
                    }
                }
                insertCandidates.sortWith(
                    compareBy<FuzzyVariant> { it.syllables }
                        .thenBy { it.penalty }
                        .thenComparator { a, b -> compareUTF8(a.key, b.key) }
                )
                for (v in insertCandidates.take(MID_INSERT_CAP_BROKEN)) add(v.key, v.penalty)
            } else if (!hasExactZhFull && n <= 8) {
                // Segmentable yet no exact Chinese word (e.g. sheme->shenme, zenmeyan->zenmeyang):
                // only accept insertions that do not increase syllable count.
                for (i in 0..n) {
                    val penalty = if (i == n) 256 else 240
                    for (ch in inserts) {
                        val s = raw.substring(0, i) + ch + raw.substring(i)
                        if (s in seen || !insertSeen.add(s)) continue
                        val syl = pinyinSegmentMetrics(s).first
                        if (syl in 1..inputSyl) insertCandidates.add(FuzzyVariant(s, penalty, syl))
                    }
                }
                insertCandidates.sortWith(
                    compareBy<FuzzyVariant> { it.syllables }
                        .thenBy { it.penalty }
                        .thenComparator { a, b -> compareUTF8(a.key, b.key) }
                )
                for (v in insertCandidates.take(MID_INSERT_CAP_VALID)) add(v.key, v.penalty)
            }

            return out.sortedWith(
                compareBy<FuzzyVariant> { it.penalty }
                    .thenBy { it.syllables }
                    .thenComparator { a, b -> compareUTF8(a.key, b.key) }
            ).take(maxCount)
        }

        private val VALID_PINYIN_SYLLABLES = setOf(
            "a", "ai", "an", "ang", "ao",
            "ba", "bai", "ban", "bang", "bao", "bei", "ben", "beng", "bi", "bian", "biao", "bie", "bin", "bing", "bo", "bu",
            "ca", "cai", "can", "cang", "cao", "ce", "cei", "cen", "ceng", "cha", "chai", "chan", "chang", "chao", "che", "chen", "cheng", "chi", "chong", "chou", "chu", "chua", "chuai", "chuan", "chuang", "chui", "chun", "chuo", "ci", "cong", "cou", "cu", "cuan", "cui", "cun", "cuo",
            "da", "dai", "dan", "dang", "dao", "de", "dei", "den", "deng", "di", "dia", "dian", "diao", "die", "ding", "diu", "dong", "dou", "du", "duan", "dui", "dun", "duo",
            "e", "ei", "en", "eng", "er",
            "fa", "fan", "fang", "fei", "fen", "feng", "fiao", "fo", "fou", "fu",
            "ga", "gai", "gan", "gang", "gao", "ge", "gei", "gen", "geng", "gong", "gou", "gu", "gua", "guai", "guan", "guang", "gui", "gun", "guo",
            "ha", "hai", "han", "hang", "hao", "he", "hei", "hen", "heng", "hong", "hou", "hu", "hua", "huai", "huan", "huang", "hui", "hun", "huo",
            "ji", "jia", "jian", "jiang", "jiao", "jie", "jin", "jing", "jiong", "jiu", "ju", "juan", "jue", "jun",
            "ka", "kai", "kan", "kang", "kao", "ke", "kei", "ken", "keng", "kong", "kou", "ku", "kua", "kuai", "kuan", "kuang", "kui", "kun", "kuo",
            "la", "lai", "lan", "lang", "lao", "le", "lei", "leng", "li", "lia", "lian", "liang", "liao", "lie", "lin", "ling", "liu", "lo", "long", "lou", "lu", "luan", "lue", "lun", "luo", "lv", "lve",
            "ma", "mai", "man", "mang", "mao", "me", "mei", "men", "meng", "mi", "mian", "miao", "mie", "min", "ming", "miu", "mo", "mou", "mu",
            "na", "nai", "nan", "nang", "nao", "ne", "nei", "nen", "neng", "ni", "nian", "niang", "niao", "nie", "nin", "ning", "niu", "nong", "nou", "nu", "nuan", "nue", "nun", "nuo", "nv", "nve",
            "o", "ou",
            "pa", "pai", "pan", "pang", "pao", "pei", "pen", "peng", "pi", "pian", "piao", "pie", "pin", "ping", "po", "pou", "pu",
            "qi", "qia", "qian", "qiang", "qiao", "qie", "qin", "qing", "qiong", "qiu", "qu", "quan", "que", "qun",
            "ran", "rang", "rao", "re", "ren", "reng", "ri", "rong", "rou", "ru", "rua", "ruan", "rui", "run", "ruo",
            "sa", "sai", "san", "sang", "sao", "se", "sen", "seng", "sha", "shai", "shan", "shang", "shao", "she", "shei", "shen", "sheng", "shi", "shou", "shu", "shua", "shuai", "shuan", "shuang", "shui", "shun", "shuo", "si", "song", "sou", "su", "suan", "sui", "sun", "suo",
            "ta", "tai", "tan", "tang", "tao", "te", "tei", "teng", "ti", "tian", "tiao", "tie", "ting", "tong", "tou", "tu", "tuan", "tui", "tun", "tuo",
            "wa", "wai", "wan", "wang", "wei", "wen", "weng", "wo", "wu",
            "xi", "xia", "xian", "xiang", "xiao", "xie", "xin", "xing", "xiong", "xiu", "xu", "xuan", "xue", "xun",
            "ya", "yan", "yang", "yao", "ye", "yi", "yin", "ying", "yo", "yong", "you", "yu", "yuan", "yue", "yun",
            "za", "zai", "zan", "zang", "zao", "ze", "zei", "zen", "zeng", "zha", "zhai", "zhan", "zhang", "zhao", "zhe", "zhei", "zhen", "zheng", "zhi", "zhong", "zhou", "zhu", "zhua", "zhuai", "zhuan", "zhuang", "zhui", "zhun", "zhuo", "zi", "zong", "zou", "zu", "zuan", "zui", "zun", "zuo"
        )

        private val VALID_PINYIN_PREFIXES: Set<String> = HashSet<String>(256).apply {
            for (syl in VALID_PINYIN_SYLLABLES) {
                for (len in 1 until syl.length) {
                    add(syl.substring(0, len))
                }
            }
        }

        internal fun formatPreedit(raw: String): String {
            if (raw.length <= 1) return raw
            var hasApostrophe = false
            for (c in raw) {
                if (c == '\'') {
                    hasApostrophe = true
                } else if (c !in 'a'..'z') {
                    return raw
                }
            }
            if (!hasApostrophe) return formatPreeditChunk(raw)
            return raw.split('\'').joinToString("'") { part ->
                if (part.isEmpty()) "" else formatPreeditChunk(part)
            }
        }

        private fun formatPreeditChunk(chunk: String): String {
            val n = chunk.length
            if (n <= 1) return chunk
            val inf = 1 shl 20
            val dpCost = IntArray(n + 1) { inf }
            val dpPrev = IntArray(n + 1) { -1 }
            dpCost[0] = 0
            for (i in 0 until n) {
                if (dpCost[i] >= inf) continue
                val maxL = minOf(6, n - i)
                val c0 = chunk[i]
                val onsetPenalty = if (i > 0 && (c0 == 'a' || c0 == 'e' || c0 == 'o')) 5 else 0
                for (l in 1..maxL) {
                    val seg = chunk.substring(i, i + l)
                    if (seg in VALID_PINYIN_SYLLABLES) {
                        val cost = dpCost[i] + 100 + onsetPenalty
                        if (cost < dpCost[i + l]) {
                            dpCost[i + l] = cost
                            dpPrev[i + l] = i
                        }
                    }
                }
            }
            var bestCost = dpCost[n]
            var bestSplit = -1
            val minK = maxOf(0, n - 5)
            for (k in minK until n) {
                if (dpCost[k] >= inf) continue
                val tailLen = n - k
                // Keep 1-letter vowel + 1..2 letter incomplete prefix unsplit (e.g. "ok", "at", "os", "ash").
                if (k == 1 && tailLen <= 2) continue
                val tail = chunk.substring(k, n)
                if (tail in VALID_PINYIN_PREFIXES && tail !in VALID_PINYIN_SYLLABLES) {
                    val cost = dpCost[k] + 120
                    if (cost < bestCost) {
                        bestCost = cost
                        bestSplit = k
                    }
                }
            }
            if (bestCost >= inf) return chunk
            val parts = ArrayList<String>(n / 2 + 1)
            var cur = if (bestSplit >= 0) bestSplit else n
            if (bestSplit >= 0) {
                parts.add(chunk.substring(bestSplit, n))
            }
            while (cur > 0) {
                val prev = dpPrev[cur]
                if (prev < 0) return chunk
                parts.add(chunk.substring(prev, cur))
                cur = prev
            }
            if (parts.size <= 1) return chunk
            parts.reverse()
            return parts.joinToString(" ")
        }

        internal fun isHanCodePoint(cp: Int): Boolean =
            cp in 0x4E00..0x9FFF || cp in 0x3400..0x4DBF || cp in 0xF900..0xFAFF || cp in 0x20000..0x2FA1F

        internal fun extractHanTail(beforeCursor: CharSequence?, maxChars: Int = 4): String {
            if (beforeCursor.isNullOrEmpty() || maxChars <= 0) return ""
            val s = beforeCursor.toString()
            var end = s.length
            var count = 0
            while (end > 0 && count < maxChars) {
                val cp = Character.codePointBefore(s, end)
                if (!isHanCodePoint(cp)) break
                end -= Character.charCount(cp)
                count++
            }
            return if (count == 0) "" else s.substring(end)
        }

        internal fun suffixQueries(beforeCursor: CharSequence?, maxChars: Int = 4): List<String> {
            val tail = extractHanTail(beforeCursor, maxChars)
            if (tail.isEmpty()) return emptyList()
            val out = ArrayList<String>(maxChars)
            var idx = 0
            while (idx < tail.length) {
                out.add(tail.substring(idx))
                val cp = tail.codePointAt(idx)
                idx += Character.charCount(cp)
            }
            return out
        }

        private fun pinyinSegmentMetrics(s: String): Triple<Int, Int, Int> {
            val n = s.length
            if (n == 0) return Triple(0, 0, 0)
            val inf = 1 shl 20
            val dp = IntArray(n + 1) { inf }
            dp[0] = 0
            var fwdReach = 0
            for (i in 0 until n) {
                if (dp[i] >= inf) continue
                if (i > fwdReach) fwdReach = i
                val maxL = minOf(6, n - i)
                for (l in 1..maxL) {
                    if (s.substring(i, i + l) in VALID_PINYIN_SYLLABLES && dp[i] + 1 < dp[i + l]) {
                        dp[i + l] = dp[i] + 1
                    }
                }
            }
            if (dp[n] < inf) return Triple(dp[n], n, 0)
            for (i in n downTo 0) {
                if (dp[i] < inf) {
                    fwdReach = i
                    break
                }
            }
            val bdp = BooleanArray(n + 1)
            bdp[n] = true
            var bwdReach = n
            for (i in n - 1 downTo 0) {
                val maxL = minOf(6, n - i)
                for (l in 1..maxL) {
                    if (bdp[i + l] && s.substring(i, i + l) in VALID_PINYIN_SYLLABLES) {
                        bdp[i] = true
                        bwdReach = i
                        break
                    }
                }
            }
            return Triple(-1, fwdReach, bwdReach)
        }

        private fun isQWERTYNeighbor(a: Char, b: Char): Boolean =
            QWERTY_NEIGHBORS[a]?.indexOf(b)?.let { it >= 0 } == true

        private fun generateSentencePhoneticVariants(raw: String): List<SentenceVariant> {
            val n = raw.length
            if (n !in 4..32) return emptyList()
            val out = ArrayList<SentenceVariant>()
            val seen = HashMap<String, Int>()
            seen[raw] = 0
            fun add(s: String, penalty: Int) {
                if (s.isEmpty() || s.length > 36) return
                val prev = seen[s]
                if (prev != null && prev <= penalty) return
                val syl = pinyinSegmentMetrics(s).first
                if (syl <= 0) return
                seen[s] = penalty
                out.add(SentenceVariant(s, penalty, syl, phonetic = true))
            }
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
            for (i in 0 until n) {
                val c = raw[i]
                if (c != 'z' && c != 'c' && c != 's') continue
                if (i > 0) {
                    val p = raw[i - 1]
                    if (!isPinyinVowel(p) && p != 'n' && p != 'g') continue
                }
                if (i + 1 < n && raw[i + 1] == 'h') {
                    add(raw.substring(0, i + 1) + raw.substring(i + 2), 160)
                } else if (i + 1 < n && isPinyinVowel(raw[i + 1])) {
                    add(raw.substring(0, i + 1) + "h" + raw.substring(i + 1), 160)
                }
            }
            for (i in 0 until n - 1) {
                val v = raw[i]
                if (raw[i + 1] != 'n' || (v != 'a' && v != 'e' && v != 'i' && v != 'o')) continue
                if (i + 2 < n && raw[i + 2] == 'g') {
                    if (i + 3 < n && raw[i + 3] in "aeou") {
                        add(raw.substring(0, i + 3) + "g" + raw.substring(i + 3), 160)
                    }
                    if (v != 'o') add(raw.substring(0, i + 2) + raw.substring(i + 3), 160)
                } else if (i + 2 == n || !isPinyinVowel(raw[i + 2])) {
                    if (v != 'o') {
                        add(raw.substring(0, i + 2) + "g" + raw.substring(i + 2), 160)
                        if (v == 'i') add(raw.substring(0, i + 1) + "an" + raw.substring(i + 2), 192)
                    }
                }
            }
            return out
        }

        private fun generateWindowTypoVariants(raw: String, rawLo: Int, rawHi: Int, maxSyllables: Int): List<SentenceVariant> {
            val n = raw.length
            if (n !in 4..32) return emptyList()
            val lo = maxOf(0, rawLo)
            val hi = minOf(n, rawHi)
            if (lo >= hi) return emptyList()
            val out = ArrayList<SentenceVariant>()
            val seen = HashMap<String, Int>()
            seen[raw] = 0
            fun add(s: String, penalty: Int) {
                if (s.isEmpty() || s.length > 36) return
                val prev = seen[s]
                if (prev != null && prev <= penalty) return
                val syl = pinyinSegmentMetrics(s).first
                if (syl <= 0) return
                if (maxSyllables > 0 && syl > maxSyllables) return
                seen[s] = penalty
                out.add(SentenceVariant(s, penalty, syl, phonetic = false))
            }
            for (i in lo until hi) {
                if (i + 1 < n && raw[i] == raw[i + 1]) {
                    add(raw.removeRange(i, i + 1), 192)
                }
            }
            for (i in lo until hi) {
                if (i + 1 < n && raw[i] != raw[i + 1]) {
                    val arr = raw.toCharArray()
                    val tmp = arr[i]; arr[i] = arr[i + 1]; arr[i + 1] = tmp
                    add(String(arr), 224)
                }
            }
            for (i in lo until hi) {
                val dupOrNbr = (i > 0 && (raw[i] == raw[i - 1] || isQWERTYNeighbor(raw[i], raw[i - 1]))) ||
                    (i + 1 < n && (raw[i] == raw[i + 1] || isQWERTYNeighbor(raw[i], raw[i + 1])))
                if (dupOrNbr) {
                    add(raw.removeRange(i, i + 1), 240)
                }
            }
            if (maxSyllables == 0) {
                val inserts = "aeioungh"
                for (i in lo..hi) {
                    for (ch in inserts) {
                        add(raw.substring(0, i) + ch + raw.substring(i), 256)
                    }
                }
            }
            val arr = raw.toCharArray()
            for (i in lo until hi) {
                val orig = arr[i]
                val neighbors = QWERTY_NEIGHBORS[orig] ?: continue
                for (nb in neighbors) {
                    arr[i] = nb
                    add(String(arr), 300)
                }
                arr[i] = orig
            }
            return out
        }

        private fun generateQWERTYNeighborVariants(
            raw: String,
            allowThreeLetter: Boolean,
            maxCount: Int,
            skip: Set<String>
        ): List<FuzzyVariant> {
            if (maxCount <= 0 || '\'' in raw) return emptyList()
            val n = raw.length
            val isThree = n == 3 && allowThreeLetter
            if (!isThree && n !in QWERTY_LEN_MIN..QWERTY_LEN_MAX) return emptyList()
            val cap = if (isThree) minOf(QWERTY_THREE_LETTER_CAP, maxCount) else maxCount
            val (syl, fwd, bwd) = pinyinSegmentMetrics(raw)
            val lo = if (syl < 0) maxOf(0, minOf(fwd, bwd) - 3) else 0
            val hi = if (syl < 0) minOf(n, maxOf(fwd, bwd) + 3) else n
            if (lo >= hi) return emptyList()

            val out = ArrayList<FuzzyVariant>()
            val seen = HashSet<String>()
            seen.add(raw)
            val arr = raw.toCharArray()
            for (i in lo until hi) {
                val orig = arr[i]
                val neighbors = QWERTY_NEIGHBORS[orig] ?: continue
                for (nb in neighbors) {
                    arr[i] = nb
                    val s = String(arr)
                    if (s in skip || !seen.add(s)) continue
                    val vSyl = pinyinSegmentMetrics(s).first
                    if (vSyl > 0) {
                        out.add(FuzzyVariant(s, 320, vSyl))
                    }
                }
                arr[i] = orig
            }
            out.sortWith(
                compareBy<FuzzyVariant> { it.syllables }
                    .thenComparator { a, b -> compareUTF8(a.key, b.key) }
            )
            return out.take(cap)
        }
    }
}
