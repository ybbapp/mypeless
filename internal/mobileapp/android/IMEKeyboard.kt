package dev.mygo

import android.content.res.ColorStateList
import android.content.res.Configuration
import android.graphics.Color
import android.graphics.drawable.GradientDrawable
import android.graphics.drawable.RippleDrawable
import android.os.Build
import android.os.SystemClock
import android.text.InputType
import android.text.TextUtils
import android.view.Gravity
import android.view.HapticFeedbackConstants
import android.view.MotionEvent
import android.view.View
import android.view.inputmethod.EditorInfo
import android.view.inputmethod.InputMethodManager
import android.widget.LinearLayout
import android.widget.TextView

private enum class Page(val rows: List<String>) {
    LETTERS(listOf("qwertyuiop", "asdfghjkl", "zxcvbnm")),
    NUMBERS(listOf("1234567890", "-/:;()@&\"'", ".,?!#%+")),
    SYMBOLS(listOf("[]{}<>^*_~", "，。？！、；：“”￥", "|=\\$€…·"))
}

internal class IMEKeyboard(private val ime: MypelessIME) : LinearLayout(ime) {
    private val dark = resources.configuration.uiMode and Configuration.UI_MODE_NIGHT_MASK == Configuration.UI_MODE_NIGHT_YES
    private val ink = Color.parseColor(if (dark) "#F6F7FB" else "#171C25")
    private val normal = Color.parseColor(if (dark) "#424650" else "#FFFFFF")
    private val special = Color.parseColor(if (dark) "#30343D" else "#CFD7E4")
    private val accent = Color.parseColor(if (dark) "#9ABEFF" else "#245DD4")
    private var page = Page.LETTERS
    private var shift = false
    private var locked = false
    private var lastShift = 0L
    private var repeatCount = 0
    private val repeatDelete = object : Runnable {
        override fun run() {
            ime.input.backspace()
            repeatCount++
            postDelayed(this, if (repeatCount > 10) 38L else 85L)
        }
    }
    val unitHeight = dp(if (resources.configuration.orientation == Configuration.ORIENTATION_LANDSCAPE) 40 else 52)
    val toolbar = LinearLayout(ime)
    val body = LinearLayout(ime).apply { orientation = VERTICAL }

    val candidates = CandidateBar(this, ime)

    init {
        orientation = VERTICAL
        layoutDirection = View.LAYOUT_DIRECTION_LTR
        setBackgroundColor(Color.parseColor(if (dark) "#1D2027" else "#E8EDF4"))
        setPadding(dp(3), dp(3), dp(3), dp(5))
        addView(toolbar, -1, unitHeight)
        addView(candidates, -1, LayoutParams.WRAP_CONTENT)
        addView(body, -1, unitHeight * 4)
    }

    fun dp(value: Int) = (value * resources.displayMetrics.density).toInt()

    fun row(parent: LinearLayout = body) = LinearLayout(ime).also { parent.addView(it, -1, unitHeight) }

    fun label(title: String) = TextView(ime).apply {
        text = title
        setTextColor(ink)
        textSize = 16f
        gravity = Gravity.CENTER
    }

    fun key(row: LinearLayout, title: String, weight: Float = 1f, control: Boolean = true,
            highlighted: Boolean = false, action: () -> Unit): TextView {
        val button = label(title).apply {
            setSingleLine()
            ellipsize = TextUtils.TruncateAt.END
            textSize = if (control && title.length > 1) 14f else 20f
            if (highlighted) setTextColor(if (dark) Color.BLACK else Color.WHITE)
            val shape = GradientDrawable().apply {
                cornerRadius = dp(9).toFloat()
                setColor(if (highlighted) accent else if (control) special else normal)
            }
            background = RippleDrawable(ColorStateList.valueOf(0x33000000), shape, null)
            setOnClickListener {
                performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
                action()
            }
        }
        row.addView(button, LayoutParams(0, -1, weight).apply { setMargins(dp(2), dp(3), dp(2), dp(3)) })
        return button
    }

    fun reset(info: EditorInfo) {
        page = when (info.inputType and InputType.TYPE_MASK_CLASS) {
            InputType.TYPE_CLASS_NUMBER, InputType.TYPE_CLASS_PHONE, InputType.TYPE_CLASS_DATETIME -> Page.NUMBERS
            else -> Page.LETTERS
        }
        shift = false
        locked = false
        lastShift = 0L
    }

    fun renderCandidates() = candidates.render(ime.input.session, page == Page.LETTERS)

    fun clearBody() {
        removeCallbacks(repeatDelete)
        body.removeAllViews()
    }

    private fun changePage(target: Page) {
        ime.input.settle {
            page = target
            typing()
        }
    }

    private fun toggleShift() {
        val now = SystemClock.uptimeMillis()
        locked = shift && !locked && now - lastShift < 400
        shift = locked || !shift
        lastShift = now
        typing()
    }

    private fun type(text: String) {
        ime.input.type(text)
        if (shift && !locked) {
            shift = false
            typing()
        }
    }

    private fun backspace(row: LinearLayout) {
        val key = key(row, "⌫", 1.5f) { ime.input.backspace() }
        key.contentDescription = "退格"
        key.setOnLongClickListener {
            repeatCount = 0
            repeatDelete.run()
            true
        }
        key.setOnTouchListener { _, event ->
            if (event.actionMasked == MotionEvent.ACTION_UP || event.actionMasked == MotionEvent.ACTION_CANCEL) {
                removeCallbacks(repeatDelete)
            }
            false
        }
    }

    fun typing() {
        clearBody()
        val letters = page == Page.LETTERS
        val chinese = letters && ime.input.session.chinese
        candidates.render(ime.input.session, letters)
        page.rows.forEachIndexed { index, characters ->
            val line = row()
            if (letters && index == 1) {
                val inset = resources.displayMetrics.widthPixels / 20
                line.setPadding(inset, 0, inset, 0)
            }
            if (index == 2) {
                when (page) {
                    Page.LETTERS -> if (chinese) {
                        key(line, "'", 1.5f) { type("'") }.contentDescription = "隔音符"
                    } else {
                        key(line, if (locked) "⇪" else "⇧", 1.5f, highlighted = shift) { toggleShift() }
                            .contentDescription = "大写，双击锁定"
                    }
                    Page.NUMBERS -> key(line, "#+=", 1.5f) { changePage(Page.SYMBOLS) }
                    Page.SYMBOLS -> key(line, "123", 1.5f) { changePage(Page.NUMBERS) }
                }
            }
            for (char in characters) {
                val value = if (letters && shift) char.uppercaseChar().toString() else char.toString()
                key(line, value, control = false) { type(value) }
            }
            if (index == 2) backspace(line)
        }
        val bottom = row()
        key(bottom, if (letters) "123" else "ABC", 1.5f) {
            changePage(if (letters) Page.NUMBERS else Page.LETTERS)
        }
        if (letters && !ime.input.session.secure) {
            key(bottom, if (chinese) "中" else "英", 1.1f) {
                ime.input.toggle {
                    shift = false
                    locked = false
                    typing()
                }
            }
        }
        key(bottom, "切换", 1.4f) {
            ime.input.cancel()
            if (Build.VERSION.SDK_INT < 28 || !ime.switchToNextInputMethod(false)) {
                ime.getSystemService(InputMethodManager::class.java)?.showInputMethodPicker()
            }
        }
        val comma = if (chinese) "，" else ","
        val period = if (chinese) "。" else "."
        key(bottom, comma, control = false) { type(comma) }
        key(bottom, "空格", 3.3f, control = false) { type(" ") }.textSize = 14f
        key(bottom, period, control = false) { type(period) }
        val options = ime.currentInputEditorInfo?.imeOptions ?: 0
        val action = if (options and EditorInfo.IME_FLAG_NO_ENTER_ACTION != 0) 0 else options and EditorInfo.IME_MASK_ACTION
        val title = when (action) {
            EditorInfo.IME_ACTION_SEARCH -> "搜索"
            EditorInfo.IME_ACTION_SEND -> "发送"
            EditorInfo.IME_ACTION_NEXT -> "下一项"
            EditorInfo.IME_ACTION_PREVIOUS -> "上一项"
            EditorInfo.IME_ACTION_DONE -> "完成"
            EditorInfo.IME_ACTION_GO -> "前往"
            else -> "换行"
        }
        key(bottom, title, 1.8f, highlighted = true) {
            ime.input.returnKey()
        }
    }
}
