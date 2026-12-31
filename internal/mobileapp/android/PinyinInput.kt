package dev.mygo

import android.os.Handler
import android.os.Looper
import android.system.Os
import android.view.KeyEvent
import android.view.inputmethod.EditorInfo
import android.view.inputmethod.InputConnection
import android.widget.Toast
import java.io.File
import java.io.FileInputStream
import java.util.ArrayDeque
import java.util.concurrent.Executors
import java.util.concurrent.Future

// All editor calls and session mutations run on the IME thread. Only immutable queries
// cross to the worker, which owns all mapped dictionaries and file-stat checks.
internal class PinyinInput(private val ime: MypelessIME, private val render: () -> Unit) {
    companion object {
        const val NORMAL_LIMIT = 64
        const val EXPANDED_LIMIT = 100
        const val CHOICE_WAIT_WATCHDOG_MS = 60L
    }

    private val main = Handler(Looper.getMainLooper())
    private val worker = Executors.newSingleThreadExecutor()
    private val engine by lazy { SharedPinyinEngine(ime) }

    private fun decoderOnWorker(): PinyinDecoder = engine.decoder()

    private var preferChinese = true
    private var currentProfile = InputFieldProfile.classify(0)
    private val decodeLock = Any()
    private data class DecodeJob(
        val ticket: Long,
        val raw: String,
        val previous: String,
        val composing: Boolean,
        val secure: Boolean,
        val connection: InputConnection?
    )
    private var nextDecodeJob: DecodeJob? = null
    private var decodeRunning = false
    private data class EnglishJob(
        val ticket: Long,
        val word: String,
        val connection: InputConnection?
    )
    private var nextEnglishJob: EnglishJob? = null
    private var englishRunning = false
    private var expandedTask: Future<*>? = null
    private val pending = ArrayDeque<() -> Unit>()
    private var pendingWatchdogGen = -1L
    private val pendingWatchdogRunnable = Runnable {
        if (pending.isEmpty()) return@Runnable
        queryInFlight = false
        drainPendingWithFallback()
    }
    private var editor: InputConnection? = null
    private var cursor = -1
    private var anchor = -1
    private var span = ""
    private var spanCursorOffset = -1
    private var barOnly = false
    private var trackpadActive = false
    private var expandedFetched = false
    private var englishGen = 0L
    private var englishWord = ""
    var englishSuggestions: List<Candidate> = emptyList()
        private set
    var transformCandidatesOnWorker: ((raw: String, candidates: List<Candidate>, previous: String, generation: Long, secure: Boolean) -> List<Candidate>)? = null
    var extraAssociationsOnWorker: ((previous: String, limit: Int, secure: Boolean) -> List<String>)? = null

    val isBarOnly: Boolean get() = barOnly
    val activeSpan: String get() = span
    val activeAnchor: Int get() = anchor
    val activeCursorOffset: Int get() = spanCursorOffset
    val activeConnection: InputConnection? get() = editor

    private data class Selection(val cursor: Int, val start: Int, val composing: Boolean, val spanLength: Int = -1)
    private val expected = ArrayDeque<Selection>()

    val session = PinyinSession(
        ::commit,
        { ime.sendDownUpKeyEvents(KeyEvent.KEYCODE_DEL) },
        { if (!ime.sendDefaultEditorAction(true)) ime.sendKeyChar('\n') },
        { Toast.makeText(ime, "拼音最多 64 键", Toast.LENGTH_SHORT).show() }
    )

    @Volatile private var queryInFlight = false

    fun start(info: EditorInfo, profile: InputFieldProfile) {
        cancel(false)
        currentProfile = profile
        editor = ime.currentInputConnection
        cursor = minOf(info.initialSelStart, info.initialSelEnd)
        barOnly = false
        trackpadActive = false
        expandedFetched = false
        clearEnglishSuggestions(notify = false)
        session.reset(profile.secure, profile.effectiveChinese(preferChinese))
        if (!profile.secure && !profile.disablePinyin) {
            runCatching { engine.invalidatePackCache() }
            worker.execute {
                decoderOnWorker() // warm up packs off the first keystroke
            }
        }
    }

    fun setTrackpadActive(active: Boolean) {
        trackpadActive = active
        if (active) {
            clearEnglishSuggestions(notify = false)
            if (!session.composing && session.allChoices.isNotEmpty()) {
                session.reset()
            }
        }
    }

    private fun expect(start: Int, length: Int, composing: Boolean, cursorInSpan: Int = length) {
        val clampedCursorInSpan = if (composing) cursorInSpan.coerceIn(0, length) else length
        cursor = if (start < 0) -1 else start + clampedCursorInSpan
        anchor = if (composing) start else -1
        spanCursorOffset = if (composing) clampedCursorInSpan else -1
        if (expected.size == 64) expected.removeFirst()
        expected.add(Selection(cursor, anchor, composing, if (composing) length else -1))
    }

    internal fun recordHostComposingAnchor(start: Int) {
        if (start >= 0 && span.isNotEmpty()) {
            anchor = start
        }
    }

    internal fun recordHostComposingSelection(start: Int, selectionPos: Int, spanLen: Int) {
        if (start >= 0 && span.length == spanLen) {
            anchor = start
            cursor = selectionPos
            spanCursorOffset = (selectionPos - start).coerceIn(0, span.length)
            expected.clear()
        }
    }

    private fun commit(text: String): Boolean {
        val connection = editor ?: return false
        if (connection !== ime.currentInputConnection) return false
        val start = if (span.isEmpty()) cursor else anchor
        if (!connection.commitText(text, 1)) return false
        span = ""
        expect(start, text.length, false)
        return true
    }

    private fun clearSpan(): Boolean {
        val connection = editor ?: return false
        if (span.isEmpty() || connection !== ime.currentInputConnection) return false
        val removed = connection.setComposingText("", 1)
        if (removed) expect(anchor, 0, false)
        connection.finishComposingText()
        span = ""
        spanCursorOffset = -1
        return removed
    }

    private fun preview() {
        if (!session.composing) {
            clearSpan()
            return
        }
        val connection = editor ?: return
        if (barOnly || connection !== ime.currentInputConnection) return
        val value = session.preview
        val displayCursor = session.fullDisplayCursorOffset().coerceIn(0, value.length)
        val start = if (span.isEmpty()) cursor else anchor
        val needsInnerCursor = !session.isCursorAtEnd && start >= 0
        ime.markSelfComposingGuard()
        val applied: Boolean
        var actualCursor = value.length
        connection.beginBatchEdit()
        try {
            applied = connection.setComposingText(value, 1)
            if (applied && needsInnerCursor) {
                val selPos = start + displayCursor
                if (connection.setSelection(selPos, selPos)) {
                    actualCursor = displayCursor
                }
            }
        } finally {
            connection.endBatchEdit()
        }
        if (applied) {
            expect(start, value.length, true, actualCursor)
            span = value
        } else if (span.isEmpty()) {
            barOnly = true
        } else {
            val tail = connection.getTextBeforeCursor(span.length, 0)?.toString()
            if (connection.getSelectedText(0).isNullOrEmpty() && tail == span && connection.setComposingText("", 1)) {
                expect(anchor, 0, false)
                connection.finishComposingText()
                span = ""
                spanCursorOffset = -1
                barOnly = true
            } else cancel(false)
        }
    }

    fun syncComposingCursor() {
        if (!session.composing) {
            clearSpan()
            return
        }
        val connection = editor ?: return
        if (barOnly || connection !== ime.currentInputConnection) return
        val value = session.preview
        if (value.isEmpty()) return
        val displayCursor = session.fullDisplayCursorOffset().coerceIn(0, value.length)
        if (span == value && anchor >= 0) {
            val selPos = anchor + displayCursor
            ime.markSelfComposingGuard()
            val ok = runCatching {
                connection.beginBatchEdit()
                try {
                    connection.setSelection(selPos, selPos)
                } finally {
                    connection.endBatchEdit()
                }
            }.getOrDefault(false)
            if (ok) {
                expect(anchor, value.length, true, displayCursor)
            }
        } else {
            preview()
        }
    }

    fun selection(start: Int, end: Int, composingStart: Int, composingEnd: Int) {
        if (editor == null) return
        if (trackpadActive) {
            cursor = minOf(start, end)
            return
        }
        val match = expected.indexOfLast {
            val rangeMatches = if (it.composing) {
                composingStart >= 0 &&
                    (it.start < 0 || it.start == composingStart) &&
                    (if (it.spanLength >= 0) composingEnd == composingStart + it.spanLength else composingEnd == end)
            } else composingStart < 0 && composingEnd < 0
            start == end && (it.cursor == end || it.cursor < 0) && rangeMatches
        }
        if (match >= 0) {
            repeat(match + 1) { expected.removeFirst() }
            if (expected.isEmpty()) {
                cursor = end
                if (span.isNotEmpty()) {
                    anchor = composingStart
                    spanCursorOffset = (end - composingStart).coerceIn(0, span.length)
                }
            }
            return
        }
        if (start == end && end == cursor && composingStart == anchor &&
            (span.isEmpty() || composingEnd == anchor + span.length)) return
        if (span.isNotEmpty() && composingStart < 0 && start == end && end == anchor && expected.isNotEmpty()) {
            span = ""
            spanCursorOffset = -1
            barOnly = true
            expected.clear()
            cursor = end
            anchor = -1
            return
        }
        if (ComposingSelectionPolicy.isInsideComposingSpan(
                composingActive = span.isNotEmpty() && session.composing,
                newSelStart = start,
                newSelEnd = end,
                candidatesStart = composingStart,
                candidatesEnd = composingEnd,
                lastComposingLength = span.length
            )
        ) {
            anchor = composingStart
            cursor = end
            spanCursorOffset = (end - composingStart).coerceIn(0, span.length)
            expected.clear()
            session.setCursor(session.rawOffsetForFullDisplay(spanCursorOffset))
            return
        }
        val stillOwned = span.isNotEmpty() && anchor >= 0 && composingStart == anchor && composingEnd == anchor + span.length
        val removed = stillOwned && clearSpan()
        clearEnglishSuggestions(notify = false)
        if (session.composing || session.previous.isNotEmpty() || queryInFlight) cancel(false)
        expected.clear()
        cursor = minOf(start, end)
        if (removed && editor === ime.currentInputConnection) {
            fun shifted(position: Int) = position - (position - composingStart).coerceIn(0, composingEnd - composingStart)
            if (start >= 0 && end >= 0 && editor?.setSelection(shifted(start), shifted(end)) == true) {
                cursor = shifted(cursor)
            }
        }
    }

    fun cancel(erase: Boolean = true) {
        synchronized(decodeLock) {
            nextDecodeJob = null
        }
        queryInFlight = false
        expandedTask?.cancel(true)
        expandedTask = null
        expandedFetched = false
        clearEnglishSuggestions(notify = false)
        cancelWatchdog()
        pending.clear()
        if (erase) clearSpan() else if (span.isNotEmpty() && editor === ime.currentInputConnection) {
            editor?.finishComposingText()
        }
        span = ""
        spanCursorOffset = -1
        anchor = -1
        expected.clear()
        session.reset()
        render()
    }

    fun dismissSuggestions() {
        clearEnglishSuggestions(notify = false)
        if (!session.composing && (session.allChoices.isNotEmpty() || session.previous.isNotEmpty())) {
            session.reset()
        }
        render()
    }

    fun finish() {
        cancel()
        editor = null
    }

    fun destroy() {
        finish()
        worker.shutdownNow()
    }

    private fun query() {
        expandedTask?.cancel(true)
        expandedTask = null
        expandedFetched = false
        val ticket = session.generation
        val raw = session.raw
        val previous = session.previous
        val composing = session.composing
        val secure = session.secure
        if (!session.chinese || session.voice || (raw.isEmpty() && previous.isEmpty())) {
            synchronized(decodeLock) { nextDecodeJob = null }
            queryInFlight = false
            return
        }
        val job = DecodeJob(ticket, raw, previous, composing, secure, editor)
        val shouldStartWorker: Boolean
        synchronized(decodeLock) {
            nextDecodeJob = job
            queryInFlight = true
            shouldStartWorker = !decodeRunning
            if (shouldStartWorker) decodeRunning = true
        }
        if (shouldStartWorker) {
            worker.execute(::drainDecodeLoop)
        }
    }

    private fun drainDecodeLoop() {
        while (true) {
            val job = synchronized(decodeLock) {
                val next = nextDecodeJob
                nextDecodeJob = null
                if (next == null) {
                    decodeRunning = false
                }
                next
            } ?: return
            val results = runCatching {
                val decoder = decoderOnWorker()
                val rawResults = if (job.raw.isEmpty()) {
                    decoder.next(job.previous, job.ticket)
                } else {
                    decoder.decode(job.raw, job.ticket, job.previous, limit = NORMAL_LIMIT)
                }
                when {
                    job.composing && job.raw.isNotEmpty() ->
                        transformCandidatesOnWorker?.invoke(job.raw, rawResults, job.previous, job.ticket, job.secure) ?: rawResults
                    !job.composing && job.previous.isNotEmpty() -> {
                        val extra = extraAssociationsOnWorker?.invoke(job.previous, 16, job.secure).orEmpty()
                        UserLexiconBridge.mergeAssociations(extra, rawResults, job.ticket, limit = 16)
                    }
                    else -> rawResults
                }
            }.getOrDefault(emptyList())
            // Skip posting stale intermediate results if a newer keystroke already queued.
            val superseded = synchronized(decodeLock) { nextDecodeJob != null }
            if (superseded) continue
            main.post {
                if (job.ticket != session.generation || job.connection !== editor || job.connection !== ime.currentInputConnection) {
                    return@post
                }
                queryInFlight = false
                session.acceptPrepared(job.ticket, results)
                render()
                while (pending.isNotEmpty() && !queryInFlight) pending.removeFirst().invoke()
                if (pending.isNotEmpty()) scheduleWatchdogIfNeeded() else cancelWatchdog()
            }
        }
    }

    /**
     * When the expanded 5-column candidate panel opens, immediately show the 64 cached
     * candidates and asynchronously top up to 100+ candidates if near the normal cap.
     */
    fun requestExpandedChoices() {
        if (!session.chinese || session.voice || !session.composing || expandedFetched) return
        if (session.allChoices.size < 48) {
            expandedFetched = true
            return
        }
        val ticket = session.generation
        val raw = session.raw
        val previous = session.previous
        val secure = session.secure
        val connection = editor ?: return
        expandedTask?.cancel(true)
        expandedTask = worker.submit {
            val decoder = decoderOnWorker()
            val rawResults = decoder.decode(raw, ticket, previous, limit = EXPANDED_LIMIT)
            val results = transformCandidatesOnWorker?.invoke(raw, rawResults, previous, ticket, secure) ?: rawResults
            main.post {
                if (ticket != session.generation || connection !== editor || connection !== ime.currentInputConnection) return@post
                expandedTask = null
                expandedFetched = true
                session.acceptPrepared(ticket, results)
                render()
            }
        }
    }

    private fun clearEnglishSuggestions(notify: Boolean = true) {
        synchronized(decodeLock) { nextEnglishJob = null }
        englishGen++
        val changed = englishWord.isNotEmpty() || englishSuggestions.isNotEmpty()
        englishWord = ""
        englishSuggestions = emptyList()
        if (notify && changed) render()
    }

    private fun updateEnglishSuggestions(typedText: String? = null, deleted: Boolean = false) {
        if (session.chinese || session.secure || session.voice || currentProfile.forceAsciiEnglish) {
            clearEnglishSuggestions(notify = false)
            return
        }
        val connection = editor ?: return
        if (connection !== ime.currentInputConnection) return
        val word = when {
            typedText != null -> {
                val ch = typedText.singleOrNull()
                if (ch != null && (ch in 'a'..'z' || ch in 'A'..'Z')) {
                    (englishWord + ch).takeLast(48)
                } else {
                    clearEnglishSuggestions(notify = true)
                    return
                }
            }
            deleted -> {
                if (englishWord.isNotEmpty()) englishWord.dropLast(1)
                else extractEnglishWordBeforeCursor(connection)
            }
            else -> extractEnglishWordBeforeCursor(connection)
        }
        englishWord = word
        if (word.length < 2) {
            synchronized(decodeLock) { nextEnglishJob = null }
            englishGen++
            if (englishSuggestions.isNotEmpty()) {
                englishSuggestions = emptyList()
                render()
            }
            return
        }
        val ticket = ++englishGen
        val job = EnglishJob(ticket, word, connection)
        val shouldStart: Boolean
        synchronized(decodeLock) {
            nextEnglishJob = job
            shouldStart = !englishRunning
            if (shouldStart) englishRunning = true
        }
        if (shouldStart) {
            worker.execute(::drainEnglishLoop)
        }
    }

    private fun drainEnglishLoop() {
        while (true) {
            val job = synchronized(decodeLock) {
                val next = nextEnglishJob
                nextEnglishJob = null
                if (next == null) {
                    englishRunning = false
                }
                next
            } ?: return
            val results = runCatching {
                decoderOnWorker().decodeEnglish(job.word, job.ticket, limit = 8)
            }.getOrDefault(emptyList())
            val superseded = synchronized(decodeLock) { nextEnglishJob != null }
            if (superseded) continue
            main.post {
                if (job.ticket != englishGen || session.chinese || session.secure || session.voice ||
                    job.connection !== editor || job.connection !== ime.currentInputConnection) return@post
                englishSuggestions = results
                render()
            }
        }
    }

    private fun extractEnglishWordBeforeCursor(connection: InputConnection): String {
        val before = connection.getTextBeforeCursor(32, 0)?.toString().orEmpty()
        return SharedPinyinEngine.extractEnglishWord(before)
    }

    fun applyEnglishSuggestion(item: Candidate) {
        val connection = editor ?: return
        if (connection !== ime.currentInputConnection) return
        if (englishWord.isEmpty()) return
        connection.beginBatchEdit()
        try {
            val tail = connection.getTextBeforeCursor(englishWord.length, 0)?.toString()
            if (tail == englishWord) {
                connection.deleteSurroundingText(englishWord.length, 0)
                connection.commitText(item.text + " ", 1)
            }
        } finally {
            connection.endBatchEdit()
        }
        clearEnglishSuggestions(notify = true)
    }

    private fun cancelWatchdog() {
        pendingWatchdogGen = -1L
        main.removeCallbacks(pendingWatchdogRunnable)
    }

    private fun scheduleWatchdogIfNeeded() {
        if (pending.isEmpty()) {
            cancelWatchdog()
            return
        }
        val gen = session.generation
        if (pendingWatchdogGen != gen) {
            main.removeCallbacks(pendingWatchdogRunnable)
            pendingWatchdogGen = gen
            main.postDelayed(pendingWatchdogRunnable, CHOICE_WAIT_WATCHDOG_MS)
        }
    }

    private fun drainPendingWithFallback() {
        cancelWatchdog()
        if (pending.isEmpty()) return
        val snapshot = ArrayList<() -> Unit>(pending.size)
        while (pending.isNotEmpty()) snapshot.add(pending.removeFirst())
        for (action in snapshot) {
            if (editor == null || editor !== ime.currentInputConnection) break
            action.invoke()
        }
    }

    // Ordinary letter input never blocks on decode head-of-line queues.
    // Only space/punctuation/commit waits briefly (<= 60ms watchdog) when no fresh candidates exist yet.
    private fun event(needsChoices: Boolean = false, action: () -> Unit) {
        if (editor == null || editor !== ime.currentInputConnection) return
        val lacksFreshChoices = session.composing && queryInFlight && (session.stale || session.allChoices.isEmpty())
        if (needsChoices && lacksFreshChoices) {
            pending.add { runEvent(action) }
            scheduleWatchdogIfNeeded()
        } else {
            if (pending.isNotEmpty()) {
                queryInFlight = false
                drainPendingWithFallback()
            }
            runEvent(action)
        }
    }

    private fun runEvent(action: () -> Unit) {
        val old = session.generation
        action()
        if (old != session.generation) {
            preview()
            query()
        }
        render()
    }

    fun type(text: String) {
        if (!session.chinese) {
            event(needsChoices = false) { session.type(text) }
            updateEnglishSuggestions(typedText = text)
            return
        }
        val ch = text.singleOrNull()
        val isPinyinKey = ch != null && (ch in 'a'..'z' || ch in 'A'..'Z' || ch == '\'')
        event(needsChoices = !isPinyinKey) { session.type(text) }
    }

    /**
     * Commits text directly to the editor without entering Chinese pinyin composing
     * (used for single-tap Shift uppercase English initials while in Chinese idle mode).
     */
    fun commitDirect(text: String) {
        if (text.isEmpty()) return
        clearEnglishSuggestions(notify = false)
        event {
            if (!session.voice && !session.composing) {
                commit(text)
                session.reset()
            } else {
                session.type(text)
            }
        }
    }

    fun textBeforeCursor(maxChars: Int = 16): CharSequence? {
        val connection = editor ?: ime.currentInputConnection ?: return null
        if (connection !== ime.currentInputConnection) return null
        return runCatching { connection.getTextBeforeCursor(maxChars, 0) }.getOrNull()
    }

    /**
     * Replaces a trailing single space after an alphanumeric character with ". "
     * when double-space period triggers in English mode.
     */
    fun replaceTrailingSpaceWithPeriod(): Boolean {
        val connection = editor ?: ime.currentInputConnection ?: return false
        if (connection !== ime.currentInputConnection || session.composing || session.voice) return false
        val before = runCatching { connection.getTextBeforeCursor(2, 0) }.getOrNull() ?: return false
        if (before.length < 2 || before[before.length - 1] != ' ' || !before[before.length - 2].isLetterOrDigit()) {
            return false
        }
        clearEnglishSuggestions(notify = false)
        connection.beginBatchEdit()
        return try {
            val deleted = connection.deleteSurroundingText(1, 0)
            if (!deleted) return false
            val committed = connection.commitText(". ", 1)
            if (!committed) {
                connection.commitText(" ", 1)
                false
            } else {
                val baseCursor = if (cursor >= 1) cursor - 1 else -1
                expect(baseCursor, 2, false)
                render()
                true
            }
        } finally {
            connection.endBatchEdit()
        }
    }

    fun backspace() {
        if (!session.chinese) {
            event { session.backspace() }
            updateEnglishSuggestions(deleted = true)
            return
        }
        event { session.backspace() }
    }

    fun returnKey() {
        clearEnglishSuggestions(notify = false)
        event { session.returnKey() }
    }

    fun turn(delta: Int) = event(true) { session.turn(delta) }

    fun choose(item: Candidate) = event {
        session.choose(item)
    }

    fun settle(after: () -> Unit) = event(true) {
        clearEnglishSuggestions(notify = false)
        if (session.settle()) after()
    }

    fun toggle(after: () -> Unit) = event(true) {
        if (currentProfile.disablePinyin) return@event
        clearEnglishSuggestions(notify = false)
        if (session.toggle()) {
            if (currentProfile.shouldPersistLanguageToggle()) {
                preferChinese = session.chinese
            }
            after()
        }
    }

    fun voice(after: () -> Unit) = event {
        clearEnglishSuggestions(notify = false)
        if (session.beginVoice()) {
            cancelWatchdog()
            pending.clear()
            after()
        }
    }
}
