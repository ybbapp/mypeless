package dev.mygo

internal class PinyinSession(
    private val commit: (String) -> Boolean,
    private val delete: () -> Unit,
    private val enter: () -> Unit,
    private val overflow: () -> Unit
) {
    data class CommittedWord(
        val text: String,
        val keys: String,
        val previous: String,
        val isAssociation: Boolean
    )

    private data class Segment(val text: String, val keys: String, val last: String)
    private val selected = mutableListOf<Segment>()
    private var undo = false
    private var recent = ""
    private var choices = emptyList<Candidate>()
    var lastCommit: CommittedWord? = null
        private set
    var onCommit: ((CommittedWord) -> Unit)? = null
    var onTransformCandidates: ((raw: String, candidates: List<Candidate>, previous: String, generation: Long, secure: Boolean) -> List<Candidate>)? = null
    var onExtraAssociations: ((previous: String, limit: Int, secure: Boolean) -> List<String>)? = null
    var stale = false
        private set
    var raw = ""
        private set
    var cursorOffset = 0
        private set
    val isCursorAtEnd get() = cursorOffset == raw.length
    var generation = 0L
        private set
    var page = 0
        private set
    var secure = false
        private set
    var chinese = true
        private set
    var voice = false
        private set
    val composing get() = raw.isNotEmpty() || selected.isNotEmpty()
    val selectedText get() = selected.joinToString("") { it.text }
    val rawPreview get() = selectedText + raw
    val preview: String get() {
        val sel = selectedText
        if (raw.isEmpty()) return sel
        val formatted = PinyinDecoder.formatPreedit(raw)
        return if (sel.isEmpty()) formatted else "$sel $formatted"
    }
    val previous get() = selected.lastOrNull()?.last ?: recent
    val allChoices: List<Candidate> get() = choices
    val visible get() = choices.drop(page * 5).take(5)
    val more get() = (page + 1) * 5 < choices.size

    companion object {
        internal fun displayCursorOffset(rawOffset: Int, formattedRaw: String): Int {
            if (rawOffset <= 0) return 0
            var seen = 0
            for (i in formattedRaw.indices) {
                if (formattedRaw[i] != ' ') {
                    seen++
                    if (seen == rawOffset) return i + 1
                }
            }
            return formattedRaw.length
        }

        internal fun rawOffsetForDisplay(displayOffset: Int, formattedRaw: String, rawLength: Int): Int {
            if (rawLength <= 0 || displayOffset <= 0) return 0
            val limit = displayOffset.coerceAtMost(formattedRaw.length)
            var rawCount = 0
            for (i in 0 until limit) {
                if (formattedRaw[i] != ' ') {
                    rawCount++
                }
            }
            return rawCount.coerceIn(0, rawLength)
        }
    }

    fun fullDisplayCursorOffset(): Int {
        val sel = selectedText
        if (raw.isEmpty()) return sel.length
        val prefixLen = if (sel.isEmpty()) 0 else sel.length + 1
        return prefixLen + displayCursorOffset(cursorOffset, PinyinDecoder.formatPreedit(raw))
    }

    fun rawOffsetForFullDisplay(displayOffset: Int): Int {
        if (raw.isEmpty()) return 0
        val sel = selectedText
        val prefixLen = if (sel.isEmpty()) 0 else sel.length + 1
        if (displayOffset <= prefixLen) return 0
        return rawOffsetForDisplay(displayOffset - prefixLen, PinyinDecoder.formatPreedit(raw), raw.length)
    }

    fun moveCursor(delta: Int): Boolean = setCursor(cursorOffset + delta)

    fun setCursor(index: Int): Boolean {
        if (voice || !composing) return false
        val target = index.coerceIn(0, raw.length)
        if (target == cursorOffset) return false
        cursorOffset = target
        undo = false
        return true
    }

    private fun edited(clearImmediately: Boolean = false) {
        generation++
        page = 0
        undo = false
        if (clearImmediately) {
            choices = emptyList()
            stale = false
        } else {
            // Keep previous candidates visible until async decode delivers new results (prevents white flash).
            stale = choices.isNotEmpty()
        }
    }

    fun reset(password: Boolean = secure, zh: Boolean = chinese) {
        edited(clearImmediately = true)
        raw = ""
        cursorOffset = 0
        selected.clear()
        recent = ""
        lastCommit = null
        secure = password
        chinese = zh && !password
        voice = false
    }

    fun acceptPrepared(ticket: Long, values: List<Candidate>) {
        if (ticket == generation && chinese && !voice && values.all { it.generation == ticket }) {
            choices = values
            stale = false
            turn(0)
        }
    }

    /**
     * Injects a private LAN `✦` AI sentence candidate at Slot #2 (index 1) without shifting
     * Slot #1 (index 0). Validates generation, raw pinyin, composing state, and deduplication.
     */
    fun injectAICandidate(ticket: Long, expectedRaw: String, aiText: String): Boolean {
        if (
            ticket != generation ||
            !chinese ||
            voice ||
            secure ||
            !composing ||
            stale ||
            raw != expectedRaw
        ) {
            return false
        }
        val updated = AIPredictPolicy.injectIntoSlot2(choices, aiText, raw.length, ticket) ?: return false
        choices = updated
        return true
    }

    fun accept(ticket: Long, values: List<Candidate>) {
        if (ticket == generation && chinese && !voice && values.all { it.generation == ticket }) {
            val transformed = when {
                composing && raw.isNotEmpty() -> {
                    onTransformCandidates?.invoke(raw, values, previous, ticket, secure) ?: values
                }
                !composing && previous.isNotEmpty() -> {
                    val extra = onExtraAssociations?.invoke(previous, 16, secure).orEmpty()
                    UserLexiconBridge.mergeAssociations(extra, values, ticket, limit = 16)
                }
                else -> values
            }
            choices = transformed
            stale = false
            turn(0)
        }
    }

    fun turn(delta: Int) {
        page = (page + delta).coerceIn(0, (choices.size - 1).coerceAtLeast(0) / 5)
    }

    private fun finish(text: String, last: String = ""): Boolean {
        if (text.isNotEmpty() && !commit(text)) return false
        reset()
        recent = last
        return true
    }

    fun choose(item: Candidate): Boolean {
        lastCommit = null
        if (item.generation != generation || item !in choices) return false
        if (!composing) {
            val prev = recent
            if (!finish(item.text, item.last)) return false
            val committed = CommittedWord(item.text, "", prev, isAssociation = true)
            lastCommit = committed
            onCommit?.invoke(committed)
            return true
        }
        if (item.consumed !in 1..raw.length) return false
        if (item.consumed == raw.length) {
            val prev = recent
            val fullKeys = selected.joinToString("") { it.keys } + raw
            val text = selected.joinToString("") { it.text } + item.text
            if (!finish(text, item.last)) return false
            val committed = CommittedWord(text, fullKeys, prev, isAssociation = false)
            lastCommit = committed
            onCommit?.invoke(committed)
            return true
        }
        val oldCursor = cursorOffset
        selected.add(Segment(item.text, raw.take(item.consumed), item.last))
        raw = raw.drop(item.consumed)
        cursorOffset = when {
            raw.isEmpty() -> 0
            oldCursor >= item.consumed + raw.length || oldCursor <= item.consumed -> raw.length
            else -> maxOf(0, oldCursor - item.consumed)
        }
        edited(clearImmediately = false)
        undo = true
        return true
    }

    fun chooseAt(index: Int): Boolean {
        val item = choices.getOrNull(index) ?: return false
        return choose(item)
    }

    fun settle(): Boolean {
        lastCommit = null
        if (voice) return false
        val best = choices.firstOrNull { !stale && it.generation == generation && it.consumed == raw.length && composing }
        val prev = recent
        val fullKeys = if (best != null) selected.joinToString("") { it.keys } + raw else ""
        val text = selected.joinToString("") { it.text } + (best?.text ?: raw)
        if (!finish(text)) return false
        if (best != null) {
            val committed = CommittedWord(text, fullKeys, prev, isAssociation = false)
            lastCommit = committed
            onCommit?.invoke(committed)
        }
        return true
    }

    fun toggle(): Boolean {
        if (secure || !settle()) return false
        chinese = !chinese
        return true
    }

    fun beginVoice(): Boolean {
        if (secure) return false
        if (voice) return true
        if (!finish(rawPreview)) return false
        voice = true
        return true
    }

    fun type(value: String) {
        if (voice) return
        val letter = value.lowercase().singleOrNull()
        val pos = cursorOffset.coerceIn(0, raw.length)
        val canInsertApostrophe = letter == '\'' &&
            pos > 0 &&
            raw[pos - 1] != '\'' &&
            (pos >= raw.length || raw[pos] != '\'')
        when {
            !chinese -> commit(value)
            value == " " && composing -> {
                val first = if (stale) null else visible.firstOrNull()?.takeIf { it.generation == generation }
                if (first == null) finish(rawPreview) else choose(first)
            }
            letter != null && (letter in 'a'..'z' || canInsertApostrophe) -> {
                if (raw.length + selected.sumOf { it.keys.length } >= 64) return overflow()
                raw = if (pos == raw.length) {
                    raw + letter
                } else {
                    raw.substring(0, pos) + letter + raw.substring(pos)
                }
                cursorOffset = pos + 1
                edited(clearImmediately = false)
            }
            settle() -> commit(value)
        }
    }

    fun backspace() {
        if (voice) return
        when {
            !composing -> {
                reset()
                delete()
                return
            }
            undo || raw.isEmpty() -> {
                raw = selected.removeAt(selected.lastIndex).keys + raw
                cursorOffset = raw.length
            }
            cursorOffset == 0 -> return
            else -> {
                val pos = cursorOffset.coerceIn(1, raw.length)
                raw = raw.removeRange(pos - 1, pos)
                cursorOffset = pos - 1
            }
        }
        edited(clearImmediately = !composing)
        if (!composing) recent = ""
    }

    fun returnKey() {
        if (voice) return
        if (composing) finish(rawPreview) else {
            reset()
            enter()
        }
    }
}

internal enum class ComposingSelectionStatus {
    OUTSIDE,
    IN_SPAN_AT_CURSOR,
    IN_SPAN_MOVED
}

internal object ComposingSelectionPolicy {
    fun classify(
        composingActive: Boolean,
        newSelStart: Int,
        newSelEnd: Int,
        candidatesStart: Int,
        candidatesEnd: Int,
        lastComposingLength: Int,
        expectedCursorOffset: Int = lastComposingLength
    ): ComposingSelectionStatus {
        if (!composingActive ||
            newSelStart != newSelEnd ||
            candidatesStart < 0 ||
            candidatesEnd < candidatesStart ||
            (candidatesEnd - candidatesStart) != lastComposingLength ||
            newSelStart !in candidatesStart..candidatesEnd
        ) {
            return ComposingSelectionStatus.OUTSIDE
        }
        return if (newSelStart - candidatesStart == expectedCursorOffset) {
            ComposingSelectionStatus.IN_SPAN_AT_CURSOR
        } else {
            ComposingSelectionStatus.IN_SPAN_MOVED
        }
    }

    fun isInsideComposingSpan(
        composingActive: Boolean,
        newSelStart: Int,
        newSelEnd: Int,
        candidatesStart: Int,
        candidatesEnd: Int,
        lastComposingLength: Int
    ): Boolean = classify(
        composingActive = composingActive,
        newSelStart = newSelStart,
        newSelEnd = newSelEnd,
        candidatesStart = candidatesStart,
        candidatesEnd = candidatesEnd,
        lastComposingLength = lastComposingLength
    ) != ComposingSelectionStatus.OUTSIDE
}

internal object UserLexiconBridge {
    private data class ScoredCandidate(val candidate: Candidate, val baseScore: Int, val order: Int)

    fun apply(
        store: UserLexiconStore,
        raw: String,
        candidates: List<Candidate>,
        generation: Long,
        secure: Boolean = false
    ): List<Candidate> {
        if (secure || raw.isEmpty()) return candidates
        val exactLearned = store.learnedExactWords(forPinyin = raw, limit = 6)
        val shortLearned = store.learnedShortWords(forShort = raw, limit = 4)
        val prefixLearned = if (raw.length >= 2) store.learnedPrefixWords(forPrefix = raw, limit = 4) else emptyList()
        if (exactLearned.isEmpty() && shortLearned.isEmpty() && prefixLearned.isEmpty()) return candidates

        val rawLen = raw.length
        val full = ArrayList<Candidate>(candidates.size + exactLearned.size + shortLearned.size + prefixLearned.size)
        val partial = ArrayList<Candidate>()
        for (item in candidates) {
            if (item.consumed == rawLen) full.add(item) else partial.add(item)
        }

        val isRawFallbackOnly = full.size == 1 && full[0].text == raw
        val existingTexts = HashSet<String>(full.size * 2 + exactLearned.size + shortLearned.size + prefixLearned.size)
        val scored = ArrayList<ScoredCandidate>(full.size + exactLearned.size + shortLearned.size + prefixLearned.size)

        full.forEachIndexed { index, item ->
            if (existingTexts.add(item.text)) {
                val baseScore = if (isRawFallbackOnly) 0 else (1000 - index * 12)
                scored.add(ScoredCandidate(item, baseScore, scored.size))
            }
        }

        var injectedIndex = 0
        for (word in exactLearned) {
            if (existingTexts.add(word)) {
                val item = Candidate(word, rawLen, word, generation)
                val baseScore = 1000 - 16 - injectedIndex * 8
                scored.add(ScoredCandidate(item, baseScore, scored.size))
                injectedIndex++
            }
        }
        var shortIndex = 0
        for (word in shortLearned) {
            if (existingTexts.add(word)) {
                val item = Candidate(word, rawLen, word, generation)
                val baseScore = 1000 - 20 - shortIndex * 8
                scored.add(ScoredCandidate(item, baseScore, scored.size))
                shortIndex++
            }
        }
        var prefixIndex = 0
        for (word in prefixLearned) {
            if (existingTexts.add(word)) {
                val item = Candidate(word, rawLen, word, generation)
                // Keep prefix recall visible without hijacking #1 from exact matches.
                val baseScore = 1000 - 30 - prefixIndex * 8
                scored.add(ScoredCandidate(item, baseScore, scored.size))
                prefixIndex++
            }
        }

        val boosted = store.boostCandidates(
            pinyin = raw,
            base = scored.map { it.candidate.text to it.baseScore }
        )
        val ranked = scored.indices
            .sortedWith(compareByDescending<Int> { boosted[it].second }.thenBy { scored[it].order })
            .map { scored[it].candidate }

        return if (partial.isEmpty()) ranked else ranked + partial
    }

    fun mergeAssociations(
        extra: List<String>,
        base: List<Candidate>,
        generation: Long,
        limit: Int = 16
    ): List<Candidate> {
        if (extra.isEmpty() || limit <= 0) return base
        val merged = ArrayList<Candidate>(limit)
        val seen = HashSet<String>(limit * 2)
        for (text in extra) {
            if (text.isNotEmpty() && seen.add(text)) {
                merged.add(Candidate(text, 0, text, generation))
                if (merged.size >= limit) return merged
            }
        }
        for (item in base) {
            if (item.text.isNotEmpty() && seen.add(item.text)) {
                merged.add(item)
                if (merged.size >= limit) return merged
            }
        }
        return merged
    }
}
