package dev.mygo

/**
 * Pure Kotlin request payload for private LAN `✦` AI sentence prediction.
 */
internal data class AIPredictRequest(
    val generation: Long,
    val rawPinyin: String,
    val selectedPrefix: String,
    val topLocal: List<String>,
    val contextBefore: String
)

/**
 * Minimal timer abstraction so production uses Android `Handler.postDelayed` and JVM tests
 * can drive deterministic virtual clocks without sleeping.
 */
internal fun interface AIPredictScheduler {
    /** Schedules [task] after [delayMs] ms and returns a cancel handle. */
    fun schedule(delayMs: Long, task: Runnable): () -> Unit
}

/**
 * Async network/proxy transport abstraction for `POST /api/compute/ime/predict`
 * or `HostComputeBridge` `op = "ime_predict"`.
 */
internal fun interface AIPredictFetcher {
    /** Starts fetching [request] and invokes [onResult] (on owner thread) with text or null. Returns cancel handle. */
    fun fetch(request: AIPredictRequest, onResult: (String?) -> Unit): () -> Unit
}

/**
 * Pure-Kotlin policy rules for private LAN `✦` AI sentence candidates, shared between
 * [AIPredictController], [PinyinSession], [CandidateBar], and JVM unit tests (`PinyinTest.kt`).
 */
internal object AIPredictPolicy {
    const val DEBOUNCE_MS = 250L
    const val REQUEST_TIMEOUT_MS = 1400
    const val CACHE_CAPACITY = 32
    const val CACHE_TTL_MS = 30_000L
    const val MISTAP_GUARD_MS = 120L
    const val FADE_IN_DURATION_MS = 160L
    const val MAX_SCROLL_DP = 4f
    const val MIN_CLEAN_RAW_LEN = 6
    const val MAX_RAW_LEN = 64

    fun isMultiSyllable(rawPinyin: String): Boolean {
        if (rawPinyin.isEmpty()) return false
        if ('\'' in rawPinyin) {
            val parts = rawPinyin.split('\'').filter { it.isNotEmpty() }
            if (parts.size >= 2) return true
        }
        val formatted = PinyinDecoder.formatPreedit(rawPinyin)
        return ' ' in formatted
    }

    fun shouldTrigger(
        enabled: Boolean,
        effectiveChinese: Boolean,
        composing: Boolean,
        secure: Boolean,
        voice: Boolean,
        drawerOpen: Boolean,
        candidateExpanded: Boolean,
        trackpadActive: Boolean,
        isCursorAtEnd: Boolean,
        rawPinyin: String,
        backendAvailable: Boolean
    ): Boolean {
        if (
            !enabled ||
            !effectiveChinese ||
            !composing ||
            secure ||
            voice ||
            drawerOpen ||
            candidateExpanded ||
            trackpadActive ||
            !isCursorAtEnd ||
            !backendAvailable
        ) {
            return false
        }
        if (rawPinyin.length !in MIN_CLEAN_RAW_LEN..MAX_RAW_LEN) return false
        var cleanLen = 0
        for (c in rawPinyin) {
            when {
                c in 'a'..'z' -> cleanLen++
                c == '\'' -> Unit
                else -> return false
            }
        }
        if (cleanLen < MIN_CLEAN_RAW_LEN) return false
        return isMultiSyllable(rawPinyin)
    }

    /**
     * Injects [aiText] into **Slot #2 (index 1)** while keeping Slot #1 (index 0) 100% locked
     * and deduplicating against existing candidates.
     *
     * Returns `null` when [aiText] is blank, [local] is empty, or [aiText] equals Slot #1
     * (so no mutation or UI re-layout is performed).
     */
    fun injectIntoSlot2(
        local: List<Candidate>,
        aiText: String,
        rawLength: Int,
        generation: Long
    ): List<Candidate>? {
        val clean = aiText.trim()
        if (clean.isEmpty() || local.isEmpty() || rawLength <= 0) return null
        // Slot #1 is strictly locked: never replace or shift index 0.
        if (local[0].text == clean) return null

        val aiCandidate = Candidate(
            text = clean,
            consumed = rawLength,
            last = clean,
            generation = generation,
            baseID = -1,
            personalID = -1,
            isAI = true
        )
        val out = ArrayList<Candidate>(local.size + 1)
        out.add(local[0])
        out.add(aiCandidate)
        for (i in 1 until local.size) {
            val item = local[i]
            if (item.text != clean && !item.isAI) {
                out.add(item)
            }
        }
        return out
    }

    /**
     * Anti-flicker guard: only allow Slot #2 insertion when the user is not touching/scrolling
     * the candidate bar and horizontal scroll offset is `<= 4dp`.
     */
    fun canInjectInBar(isUserInteracting: Boolean, scrollXPx: Int, maxScrollPx: Int): Boolean =
        !isUserInteracting && scrollXPx <= maxScrollPx

    /**
     * 120ms mis-tap guard: ignores clicks on a freshly injected `✦` AI pill during the first
     * 120ms after insertion so a finger already descending onto the old Slot #2 never mis-taps it.
     */
    fun isTapBlockedByMistapGuard(candidate: Candidate, aiInsertedAtMs: Long, nowMs: Long): Boolean {
        if (!candidate.isAI || aiInsertedAtMs <= 0L) return false
        val elapsed = nowMs - aiInsertedAtMs
        return elapsed in 0L until MISTAP_GUARD_MS
    }
}

/**
 * Pure Kotlin controller coordinating 250ms debounce, immediate cancel on keystroke/delete/commit,
 * generation + raw guard, and 32-entry 30s LRU cache for private LAN `✦` AI candidates.
 *
 * Must be driven from a single owner thread (Android main thread in production).
 */
internal class AIPredictController(
    private val scheduler: AIPredictScheduler,
    private val fetcher: AIPredictFetcher,
    private val nowMs: () -> Long = { System.currentTimeMillis() },
    private val debounceMs: Long = AIPredictPolicy.DEBOUNCE_MS,
    private val cacheCapacity: Int = AIPredictPolicy.CACHE_CAPACITY,
    private val cacheTtlMs: Long = AIPredictPolicy.CACHE_TTL_MS
) {
    private data class CacheKey(
        val contextTail8: String,
        val selectedPrefix: String,
        val cleanRaw: String
    )

    private data class CacheEntry(
        val text: String,
        val savedAtMs: Long
    )

    private val cache = object : LinkedHashMap<CacheKey, CacheEntry>(cacheCapacity + 1, 0.75f, true) {
        override fun removeEldestEntry(eldest: MutableMap.MutableEntry<CacheKey, CacheEntry>?): Boolean =
            size > cacheCapacity
    }

    private var activeEpoch: Long = 0L
    private var cancelDebounce: (() -> Unit)? = null
    private var cancelFetch: (() -> Unit)? = null

    fun cancel() {
        activeEpoch++
        cancelDebounce?.invoke()
        cancelDebounce = null
        cancelFetch?.invoke()
        cancelFetch = null
    }

    fun clearCache() {
        cancel()
        cache.clear()
    }

    internal fun cacheSize(): Int = cache.size

    private fun cacheKey(contextBefore: String, selectedPrefix: String, rawPinyin: String): CacheKey {
        val tail = if (contextBefore.length <= 8) contextBefore else contextBefore.takeLast(8)
        return CacheKey(tail, selectedPrefix, rawPinyin.replace("'", ""))
    }

    private fun lookupCache(key: CacheKey): String? {
        val entry = cache[key] ?: return null
        val age = nowMs() - entry.savedAtMs
        if (age < 0L || age > cacheTtlMs) {
            cache.remove(key)
            return null
        }
        return entry.text
    }

    private fun putCache(key: CacheKey, text: String) {
        if (text.isBlank()) return
        cache[key] = CacheEntry(text.trim(), nowMs())
    }

    /**
     * Evaluates the current composing state after local candidates settle.
     * Always cancels any prior debounce timer and in-flight network request first.
     */
    fun onStateChanged(
        enabled: Boolean,
        effectiveChinese: Boolean,
        composing: Boolean,
        secure: Boolean,
        voice: Boolean,
        drawerOpen: Boolean,
        candidateExpanded: Boolean,
        trackpadActive: Boolean,
        isCursorAtEnd: Boolean,
        generation: Long,
        rawPinyin: String,
        selectedPrefix: String,
        topLocal: List<String>,
        contextBefore: String,
        backendAvailable: Boolean,
        onSuggestionReady: (generation: Long, rawPinyin: String, aiText: String) -> Unit
    ) {
        if (secure) {
            clearCache()
            return
        }
        cancel()

        if (
            !AIPredictPolicy.shouldTrigger(
                enabled = enabled,
                effectiveChinese = effectiveChinese,
                composing = composing,
                secure = false,
                voice = voice,
                drawerOpen = drawerOpen,
                candidateExpanded = candidateExpanded,
                trackpadActive = trackpadActive,
                isCursorAtEnd = isCursorAtEnd,
                rawPinyin = rawPinyin,
                backendAvailable = backendAvailable
            )
        ) {
            return
        }

        val key = cacheKey(contextBefore, selectedPrefix, rawPinyin)
        val cached = lookupCache(key)
        if (cached != null) {
            onSuggestionReady(generation, rawPinyin, cached)
            return
        }

        val epoch = activeEpoch
        val req = AIPredictRequest(
            generation = generation,
            rawPinyin = rawPinyin,
            selectedPrefix = selectedPrefix,
            topLocal = topLocal.take(3),
            contextBefore = if (contextBefore.length <= 40) contextBefore else contextBefore.takeLast(40)
        )
        cancelDebounce = scheduler.schedule(debounceMs) {
            if (epoch != activeEpoch) return@schedule
            cancelDebounce = null
            cancelFetch = fetcher.fetch(req) { resultText ->
                if (epoch != activeEpoch) return@fetch
                cancelFetch = null
                val clean = resultText?.trim().orEmpty()
                if (clean.isEmpty()) return@fetch
                putCache(key, clean)
                onSuggestionReady(req.generation, req.rawPinyin, clean)
            }
        }
    }
}
