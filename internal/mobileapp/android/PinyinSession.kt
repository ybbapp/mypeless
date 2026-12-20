package dev.mygo

internal class PinyinSession(private val commit: (String) -> Boolean, private val delete: () -> Unit,
                             private val enter: () -> Unit, private val overflow: () -> Unit) {
    private data class Segment(val text: String, val keys: String, val last: String)
    private val selected = mutableListOf<Segment>()
    private var undo = false
    private var recent = ""
    private var choices = emptyList<Candidate>()
    var raw = ""
        private set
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
    val preview get() = selected.joinToString("") { it.text } + raw
    val previous get() = selected.lastOrNull()?.last ?: recent
    val visible get() = choices.drop(page * 5).take(5)
    val more get() = (page + 1) * 5 < choices.size

    private fun edited() {
        generation++
        page = 0
        choices = emptyList()
        undo = false
    }

    fun reset(password: Boolean = secure, zh: Boolean = chinese) {
        edited()
        raw = ""
        selected.clear()
        recent = ""
        secure = password
        chinese = zh && !password
        voice = false
    }

    fun accept(ticket: Long, values: List<Candidate>) {
        if (ticket == generation && chinese && !voice && values.all { it.generation == ticket }) {
            choices = values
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
        if (item.generation != generation || item !in visible) return false
        if (!composing) return finish(item.text, item.last)
        if (item.consumed !in 1..raw.length) return false
        if (item.consumed == raw.length) return finish(selected.joinToString("") { it.text } + item.text, item.last)
        selected.add(Segment(item.text, raw.take(item.consumed), item.last))
        raw = raw.drop(item.consumed)
        edited()
        undo = true
        return true
    }

    fun settle(): Boolean {
        if (voice) return false
        val best = choices.firstOrNull { it.consumed == raw.length && composing }
        return finish(selected.joinToString("") { it.text } + (best?.text ?: raw))
    }

    fun toggle(): Boolean {
        if (secure || !settle()) return false
        chinese = !chinese
        return true
    }

    fun beginVoice(): Boolean {
        if (secure) return false
        if (voice) return true
        if (!finish(preview)) return false
        voice = true
        return true
    }

    fun type(value: String) {
        if (voice) return
        val letter = value.lowercase().singleOrNull()
        when {
            !chinese -> commit(value)
            value == " " && composing -> {
                val first = visible.firstOrNull()
                if (first == null) finish(preview) else choose(first)
            }
            letter != null && (letter in 'a'..'z' || letter == '\'' && raw.isNotEmpty() && !raw.endsWith("'")) -> {
                if (raw.length + selected.sumOf { it.keys.length } >= 64) return overflow()
                raw += letter
                edited()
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
            undo || raw.isEmpty() -> raw = selected.removeAt(selected.lastIndex).keys + raw
            else -> raw = raw.dropLast(1)
        }
        edited()
        if (!composing) recent = ""
    }

    fun returnKey() {
        if (voice) return
        if (composing) finish(preview) else {
            reset()
            enter()
        }
    }
}
