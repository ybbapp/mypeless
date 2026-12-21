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
    }

    private val main = Handler(Looper.getMainLooper())
    private val worker = Executors.newSingleThreadExecutor()
    private val store by lazy { IMEPackStore(File(ime.noBackupFilesDir, "ime"), Os::rename) }

    private data class Version(val active: IMEPackStore.Active, val inode: Long)

    private fun readVersionOnWorker(): Version? = runCatching {
        val active = store.active()
        if (active.source.isEmpty()) null else Version(active, Os.stat(store.file(active).path).st_ino)
    }.getOrNull()

    private fun openAssetPack(assetPath: String, maxBytes: Int): PinyinPack? = runCatching {
        ime.assets.openFd(assetPath).use { fd ->
            FileInputStream(fd.fileDescriptor).use {
                PinyinPack.map(it.channel, fd.startOffset, fd.length, personal = false, maxBytes = maxBytes)
            }
        }
    }.getOrNull()

    private fun openAssetAssoc(assetPath: String): AssocPack? = runCatching {
        ime.assets.openFd(assetPath).use { fd ->
            FileInputStream(fd.fileDescriptor).use {
                AssocPack.map(it.channel, fd.startOffset, fd.length)
            }
        }
    }.getOrNull()

    private val base by lazy { openAssetPack("ime/base-zh.pack", PinyinPack.BASE_LIMIT) }
    private val english by lazy { openAssetPack("ime/base-en.pack", PinyinPack.ENGLISH_LIMIT) }
    private val assoc by lazy { openAssetAssoc("ime/assoc-zh.pack") }

    // Worker-thread-only dictionary state
    private var loadedPersonalVersion: Version? = null
    private var loadedDomainsStamp: String = ""
    private var personalPack: PinyinPack? = null
    private var domainPacks: List<PinyinPack> = emptyList()
    private var cachedDecoder: PinyinDecoder? = null

    private fun decoderOnWorker(): PinyinDecoder {
        var dirty = cachedDecoder == null
        val version = readVersionOnWorker()
        if (loadedPersonalVersion != version) {
            personalPack = version?.let { runCatching { store.read(it.active) }.getOrNull() }
            loadedPersonalVersion = version.takeIf { personalPack != null }
            dirty = true
        }
        val stamp = runCatching { store.domainsFingerprint() }.getOrDefault("")
        if (loadedDomainsStamp != stamp) {
            domainPacks = runCatching { store.readDomains() }.getOrDefault(emptyList())
            loadedDomainsStamp = stamp
            dirty = true
        }
        if (dirty) {
            cachedDecoder = PinyinDecoder(base, personalPack, domainPacks, english, assoc)
        }
        return cachedDecoder!!
    }

    private var preferChinese = true
    private var currentProfile = InputFieldProfile.classify(0)
    private var task: Future<*>? = null
    private var englishTask: Future<*>? = null
    private var expandedTask: Future<*>? = null
    private val pending = ArrayDeque<() -> Unit>()
    private var editor: InputConnection? = null
    private var cursor = -1
    private var anchor = -1
    private var span = ""
    private var barOnly = false
    private var trackpadActive = false
    private var expandedFetched = false
    private var englishGen = 0L
    private var englishWord = ""
    var englishSuggestions: List<Candidate> = emptyList()
        private set

    val isBarOnly: Boolean get() = barOnly

    private data class Selection(val cursor: Int, val start: Int, val composing: Boolean)
    private val expected = ArrayDeque<Selection>()

    val session = PinyinSession(
        ::commit,
        { ime.sendDownUpKeyEvents(KeyEvent.KEYCODE_DEL) },
        { if (!ime.sendDefaultEditorAction(true)) ime.sendKeyChar('\n') },
        { Toast.makeText(ime, "拼音最多 64 键", Toast.LENGTH_SHORT).show() }
    )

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
        worker.execute {
            if (!profile.secure && !profile.disablePinyin) {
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

    private fun expect(start: Int, length: Int, composing: Boolean) {
        cursor = if (start < 0) -1 else start + length
        anchor = if (composing) start else -1
        if (expected.size == 64) expected.removeFirst()
        expected.add(Selection(cursor, anchor, composing))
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
        val start = if (span.isEmpty()) cursor else anchor
        if (connection.setComposingText(value, 1)) {
            expect(start, value.length, true)
            span = value
        } else if (span.isEmpty()) {
            barOnly = true
        } else {
            val tail = connection.getTextBeforeCursor(span.length, 0)?.toString()
            if (connection.getSelectedText(0).isNullOrEmpty() && tail == span && connection.setComposingText("", 1)) {
                expect(anchor, 0, false)
                connection.finishComposingText()
                span = ""
                barOnly = true
            } else cancel(false)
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
                composingStart >= 0 && composingEnd == end && (it.start < 0 || it.start == composingStart)
            } else composingStart < 0 && composingEnd < 0
            start == end && (it.cursor == end || it.cursor < 0) && rangeMatches
        }
        if (match >= 0) {
            repeat(match + 1) { expected.removeFirst() }
            if (expected.isEmpty()) {
                cursor = end
                if (span.isNotEmpty()) anchor = composingStart
            }
            return
        }
        if (start == end && end == cursor && composingStart == anchor &&
            (span.isEmpty() || composingEnd == end)) return
        if (span.isNotEmpty() && composingStart < 0 && start == end && end == anchor && expected.isNotEmpty()) {
            span = ""
            barOnly = true
            expected.clear()
            cursor = end
            anchor = -1
            return
        }
        val stillOwned = span.isNotEmpty() && anchor >= 0 && composingStart == anchor && composingEnd == anchor + span.length
        val removed = stillOwned && clearSpan()
        clearEnglishSuggestions(notify = false)
        if (session.composing || session.previous.isNotEmpty() || task != null) cancel(false)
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
        task?.cancel(true)
        task = null
        expandedTask?.cancel(true)
        expandedTask = null
        expandedFetched = false
        clearEnglishSuggestions(notify = false)
        pending.clear()
        if (erase) clearSpan() else if (span.isNotEmpty() && editor === ime.currentInputConnection) {
            editor?.finishComposingText()
        }
        span = ""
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
        task?.cancel(true)
        task = null
        expandedTask?.cancel(true)
        expandedTask = null
        expandedFetched = false
        val ticket = session.generation
        val raw = session.raw
        val previous = session.previous
        if (!session.chinese || session.voice || (raw.isEmpty() && previous.isEmpty())) return
        val connection = editor
        task = worker.submit {
            val decoder = decoderOnWorker()
            val results = if (raw.isEmpty()) {
                decoder.next(previous, ticket)
            } else {
                decoder.decode(raw, ticket, previous, limit = NORMAL_LIMIT)
            }
            main.post {
                if (ticket != session.generation || connection !== editor || connection !== ime.currentInputConnection) return@post
                task = null
                session.accept(ticket, results)
                render()
                while (pending.isNotEmpty() && task == null) pending.removeFirst().invoke()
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
        val connection = editor ?: return
        expandedTask?.cancel(true)
        expandedTask = worker.submit {
            val decoder = decoderOnWorker()
            val results = decoder.decode(raw, ticket, previous, limit = EXPANDED_LIMIT)
            main.post {
                if (ticket != session.generation || connection !== editor || connection !== ime.currentInputConnection) return@post
                expandedTask = null
                expandedFetched = true
                session.accept(ticket, results)
                render()
            }
        }
    }

    private fun clearEnglishSuggestions(notify: Boolean = true) {
        englishTask?.cancel(true)
        englishTask = null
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
            englishTask?.cancel(true)
            englishTask = null
            englishGen++
            if (englishSuggestions.isNotEmpty()) {
                englishSuggestions = emptyList()
                render()
            }
            return
        }
        val ticket = ++englishGen
        englishTask?.cancel(true)
        englishTask = worker.submit {
            val decoder = decoderOnWorker()
            val results = decoder.decodeEnglish(word, ticket, limit = 8)
            main.post {
                if (ticket != englishGen || session.chinese || session.secure || session.voice ||
                    connection !== editor || connection !== ime.currentInputConnection) return@post
                englishTask = null
                englishSuggestions = results
                render()
            }
        }
    }

    private fun extractEnglishWordBeforeCursor(connection: InputConnection): String {
        val before = connection.getTextBeforeCursor(32, 0)?.toString().orEmpty()
        if (before.isEmpty()) return ""
        var i = before.length
        while (i > 0) {
            val c = before[i - 1]
            if (c in 'a'..'z' || c in 'A'..'Z') i-- else break
        }
        if (i == before.length) return ""
        // Skip paths/URLs/identifiers with preceding ., /, :, _, @
        if (i > 0 && before[i - 1] in "./:_@#") return ""
        return before.substring(i)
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

    // A fast space/punctuation must wait for its own candidates, without blocking the main thread.
    private fun event(needsChoices: Boolean = false, action: () -> Unit) {
        if (editor == null || editor !== ime.currentInputConnection) return
        if (pending.isNotEmpty() || (needsChoices && session.composing && task != null)) {
            pending.add { runEvent(action) }
        } else runEvent(action)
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
            event { session.type(text) }
            updateEnglishSuggestions(typedText = text)
            return
        }
        event(text != "'" && text.firstOrNull()?.isLetter() != true) { session.type(text) }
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
            pending.clear()
            after()
        }
    }
}
