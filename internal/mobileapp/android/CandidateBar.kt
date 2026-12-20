package dev.mygo

import android.text.TextUtils
import android.view.Gravity
import android.widget.LinearLayout

internal class CandidateBar(private val keyboard: IMEKeyboard, private val ime: MypelessIME) : LinearLayout(ime) {
    private val preview = keyboard.label("").apply {
        gravity = Gravity.CENTER_VERTICAL or Gravity.START
        textSize = 13f
        setSingleLine()
        ellipsize = TextUtils.TruncateAt.START
        setPadding(keyboard.dp(8), 0, keyboard.dp(8), 0)
    }
    private val row = LinearLayout(ime)
    private val left = keyboard.key(row, "‹", 0.65f) { ime.input.turn(-1) }
    private val cells = List(5) { keyboard.key(row, "", control = false) {} }
    private val right = keyboard.key(row, "›", 0.65f) { ime.input.turn(1) }

    init {
        orientation = VERTICAL
        addView(preview, -1, keyboard.dp(19))
        addView(row, -1, keyboard.dp(41))
        left.contentDescription = "上一页"
        right.contentDescription = "下一页"
        visibility = GONE
    }

    fun render(session: PinyinSession, show: Boolean) {
        visibility = if (show && session.chinese && !session.voice) VISIBLE else GONE
        if (visibility == GONE) return
        preview.text = session.preview
        preview.visibility = if (session.composing) VISIBLE else GONE
        val items = session.visible
        val shortcuts = items.isEmpty() && !session.composing
        left.isEnabled = session.page > 0
        right.isEnabled = session.more
        left.alpha = if (left.isEnabled) 1f else 0.35f
        right.alpha = if (right.isEnabled) 1f else 0.35f
        cells.forEachIndexed { index, cell ->
            val item = items.getOrNull(index)
            val title = if (shortcuts) "，。？！、"[index].toString() else item?.text.orEmpty()
            cell.text = title
            cell.textSize = if (title.length > 3) 14f else 18f
            cell.visibility = if (title.isEmpty()) INVISIBLE else VISIBLE
            cell.setOnClickListener {
                if (item != null) ime.input.choose(item) else ime.input.type(title)
            }
        }
    }
}
