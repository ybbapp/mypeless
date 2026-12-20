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
// cross to the worker, which owns the mapped dictionaries.
internal class PinyinInput(private val ime: MypelessIME, private val render: () -> Unit) {
    private val main = Handler(Looper.getMainLooper())
    private val worker = Executors.newSingleThreadExecutor()
    private val store by lazy { IMEPackStore(File(ime.noBackupFilesDir, "ime"), Os::rename) }
    private data class Version(val active: IMEPackStore.Active, val inode: Long)
    private fun version(): Version? = runCatching {
        val active = store.active()
        if (active.source.isEmpty()) null else Version(active, Os.stat(store.file(active).path).st_ino)
    }.getOrNull()

    private val base by lazy {
        runCatching {
            ime.assets.openFd("ime/base-zh.pack").use { fd ->
                FileInputStream(fd.fileDescriptor).use { PinyinPack.map(it.channel, fd.startOffset, fd.length, false) }
            }
        }.getOrNull()
    }
    private var loaded: Version? = null
    private var personal: PinyinPack? = null
    private fun refresh(version: Version?) {
        if (loaded == version) return
        personal = version?.let { runCatching { store.read(it.active) }.getOrNull() }
        loaded = version.takeIf { personal != null }
    }

    private var preferChinese = true
    private var dictionary: Version? = null
    private var task: Future<*>? = null
    private val pending = ArrayDeque<() -> Unit>()
    private var editor: InputConnection? = null
    private var cursor = -1
    private var anchor = -1
    private var span = ""
    private var barOnly = false
    private data class Selection(val cursor: Int, val start: Int, val composing: Boolean)
    private val expected = ArrayDeque<Selection>()
    val session = PinyinSession(::commit, { ime.sendDownUpKeyEvents(KeyEvent.KEYCODE_DEL) }, {
        if (!ime.sendDefaultEditorAction(true)) ime.sendKeyChar('\n')
    }, { Toast.makeText(ime, "拼音最多 64 键", Toast.LENGTH_SHORT).show() })

    fun start(info: EditorInfo, secure: Boolean) {
        cancel(false)
        editor = ime.currentInputConnection
        cursor = minOf(info.initialSelStart, info.initialSelEnd)
        barOnly = false
        session.reset(secure, preferChinese)
        dictionary = if (secure) null else version()
        val requested = dictionary
        worker.execute {
            refresh(requested)
            if (!secure) base // warm up outside the first keystroke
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
            // A previous span may already have become ordinary text. Never insert a second copy.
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
        // Some editors acknowledge setComposingText but never expose a span.
        // Preserve the keys in the bar only when nothing reached the editor.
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
        if (session.composing || session.previous.isNotEmpty() || task != null) cancel(false)
        expected.clear()
        cursor = minOf(start, end)
        if (removed && editor === ime.currentInputConnection) {
            // Removing the old composition moves the cursor. Keep the user's new selection.
            fun shifted(position: Int) = position - (position - composingStart).coerceIn(0, composingEnd - composingStart)
            if (start >= 0 && end >= 0 && editor?.setSelection(shifted(start), shifted(end)) == true) {
                cursor = shifted(cursor)
            }
        }
    }

    fun cancel(erase: Boolean = true) {
        task?.cancel(true)
        task = null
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
        val ticket = session.generation
        val raw = session.raw
        val previous = session.previous
        if (!session.chinese || session.voice || raw.isEmpty() && previous.isEmpty()) return
        val requested = version()
        dictionary = requested
        val connection = editor
        task = worker.submit {
            refresh(requested)
            val decoder = PinyinDecoder(base, personal)
            val results = if (raw.isEmpty()) decoder.next(previous, ticket) else decoder.decode(raw, ticket, previous)
            main.post {
                if (ticket != session.generation || connection !== editor || connection !== ime.currentInputConnection) return@post
                task = null
                if (requested != version()) {
                    query()
                    return@post
                }
                session.accept(ticket, results)
                render()
                while (pending.isNotEmpty() && task == null) pending.removeFirst().invoke()
            }
        }
    }

    // A fast space/punctuation must wait for its own candidates, without blocking the main thread.
    private fun event(needsChoices: Boolean = false, action: () -> Unit) {
        if (editor == null || editor !== ime.currentInputConnection) return
        if (needsChoices && session.composing && dictionary != version()) {
            session.accept(session.generation, emptyList())
            query()
            render()
        }
        if (pending.isNotEmpty() || needsChoices && session.composing && task != null) {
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

    fun type(text: String) = event(text != "'" && text.firstOrNull()?.isLetter() != true) { session.type(text) }
    fun backspace() = event { session.backspace() }
    fun returnKey() = event { session.returnKey() }
    fun turn(delta: Int) = event(true) { session.turn(delta) }
    fun choose(item: Candidate) = event {
        if (dictionary == version()) session.choose(item) else {
            session.accept(session.generation, emptyList())
            query()
        }
    }
    fun settle(after: () -> Unit) = event(true) { if (session.settle()) after() }
    fun toggle(after: () -> Unit) = event(true) {
        if (session.toggle()) {
            preferChinese = session.chinese
            after()
        }
    }
    fun voice(after: () -> Unit) = event {
        if (session.beginVoice()) {
            pending.clear()
            after()
        }
    }
}
