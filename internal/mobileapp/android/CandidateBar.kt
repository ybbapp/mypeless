package dev.mygo

import android.graphics.Typeface
import android.text.TextUtils
import android.view.Gravity
import android.view.HapticFeedbackConstants
import android.view.View
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.TextView

internal class CandidateBar(private val keyboard: IMEKeyboard, private val ime: MypelessIME) : LinearLayout(ime) {
    private val previewHeight = keyboard.dp(if (keyboard.landscape) 18 else 22)
    private val rowHeight = keyboard.dp(if (keyboard.landscape) 36 else 44)
    private val pageWidth = keyboard.dp(if (keyboard.landscape) 38 else 42)
    private val preview = keyboard.label("").apply {
        gravity = Gravity.CENTER_VERTICAL or Gravity.START
        textSize = 13f
        letterSpacing = 0.04f
        typeface = keyboard.mediumTypeface
        setTextColor(keyboard.accentText)
        setSingleLine()
        ellipsize = TextUtils.TruncateAt.START
        setPadding(keyboard.dp(14), keyboard.dp(2), keyboard.dp(14), 0)
    }
    private val row = LinearLayout(ime).apply {
        gravity = Gravity.CENTER_VERTICAL
        setPadding(keyboard.dp(2), 0, keyboard.dp(2), 0)
    }
    private val left = pageButton(-1, "上一页") { ime.input.turn(-1) }
    private val cells: List<TextView>
    private val dividers: List<View>
    private val right = pageButton(1, "下一页") { ime.input.turn(1) }

    init {
        orientation = VERTICAL
        setBackgroundColor(keyboard.deckBg)
        addView(keyboard.hairline(), -1, 1)
        addView(preview, -1, previewHeight)
        row.addView(left, LayoutParams(pageWidth, -1))
        val cellList = mutableListOf<TextView>()
        val dividerList = mutableListOf<View>()
        for (i in 0 until 5) {
            if (i > 0) {
                val divider = View(ime).apply { setBackgroundColor(keyboard.hairlineColor) }
                row.addView(divider, LayoutParams(1, keyboard.dp(16)))
                dividerList.add(divider)
            }
            val cell = keyboard.label("").apply {
                maxLines = 1
                ellipsize = TextUtils.TruncateAt.END
                background = keyboard.flatRipple(radiusDp = 8, hInsetDp = 2f, vInsetDp = 5f)
                setPadding(keyboard.dp(4), 0, keyboard.dp(4), 0)
            }
            row.addView(cell, LayoutParams(0, -1, 1f))
            cellList.add(cell)
        }
        cells = cellList
        dividers = dividerList
        row.addView(right, LayoutParams(pageWidth, -1))
        addView(row, -1, rowHeight)
        visibility = GONE
    }

    private fun pageButton(direction: Int, description: String, action: () -> Unit) = ImageView(ime).apply {
        setImageDrawable(ChevronDrawable(direction, keyboard.ink, keyboard.dpf(1f)))
        scaleType = ImageView.ScaleType.CENTER
        contentDescription = description
        background = keyboard.flatRipple(radiusDp = 8, hInsetDp = 2f, vInsetDp = 5f)
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            action()
        }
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
        left.visibility = if (left.isEnabled) VISIBLE else INVISIBLE
        right.visibility = if (right.isEnabled) VISIBLE else INVISIBLE
        val present = BooleanArray(5)
        cells.forEachIndexed { index, cell ->
            val item = items.getOrNull(index)
            val title = if (shortcuts) "，。？！、"[index].toString() else item?.text.orEmpty()
            val active = title.isNotEmpty()
            present[index] = active
            val primary = session.composing && index == 0 && item != null
            cell.text = title
            cell.textSize = when {
                shortcuts -> 17f
                title.length <= 2 -> 17.5f
                title.length == 3 -> 15.5f
                title.length == 4 -> 13.5f
                else -> 12f
            }
            val weight = when {
                shortcuts || !active || title.length <= 2 -> 1f
                title.length == 3 -> 1.18f
                title.length == 4 -> 1.4f
                else -> 1.55f
            }
            val lp = cell.layoutParams as LayoutParams
            if (lp.weight != weight) {
                lp.weight = weight
                cell.layoutParams = lp
            }
            val highlighted = cell.tag == true
            if (highlighted != primary) {
                cell.tag = primary
                cell.background = if (primary) {
                    keyboard.flatRipple(fill = keyboard.accentSoft, radiusDp = 8, hInsetDp = 2f, vInsetDp = 5f)
                } else {
                    keyboard.flatRipple(radiusDp = 8, hInsetDp = 2f, vInsetDp = 5f)
                }
                cell.setPadding(keyboard.dp(4), 0, keyboard.dp(4), 0)
            }
            cell.typeface = if (primary) keyboard.mediumTypeface else Typeface.DEFAULT
            cell.setTextColor(when {
                primary -> keyboard.accentText
                shortcuts -> keyboard.secondaryInk
                else -> keyboard.ink
            })
            cell.visibility = if (active) VISIBLE else INVISIBLE
            cell.isEnabled = active
            cell.isClickable = active
            if (active) {
                cell.setOnClickListener {
                    cell.performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
                    if (item != null) ime.input.choose(item) else ime.input.type(title)
                }
            } else {
                cell.setOnClickListener(null)
            }
        }
        dividers.forEachIndexed { index, divider ->
            val adjacent = present[index] && present[index + 1]
            val besidePrimary = session.composing && index == 0 && present[0]
            divider.visibility = if (adjacent && !besidePrimary) VISIBLE else INVISIBLE
        }
    }
}
