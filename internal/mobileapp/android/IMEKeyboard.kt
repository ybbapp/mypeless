package dev.mygo

import android.content.res.ColorStateList
import android.content.res.Configuration
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.ColorFilter
import android.graphics.Paint
import android.graphics.Path
import android.graphics.PixelFormat
import android.graphics.RectF
import android.graphics.Typeface
import android.graphics.drawable.Drawable
import android.graphics.drawable.GradientDrawable
import android.graphics.drawable.InsetDrawable
import android.graphics.drawable.LayerDrawable
import android.graphics.drawable.RippleDrawable
import android.graphics.drawable.StateListDrawable
import android.os.Build
import android.os.SystemClock
import android.text.InputType
import android.text.SpannableString
import android.text.Spanned
import android.text.TextUtils
import android.text.style.ForegroundColorSpan
import android.text.style.RelativeSizeSpan
import android.text.style.StyleSpan
import android.view.Gravity
import android.view.HapticFeedbackConstants
import android.view.MotionEvent
import android.view.View
import android.view.inputmethod.EditorInfo
import android.view.inputmethod.InputMethodManager
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.TextView
import kotlin.math.roundToInt
import kotlin.math.sqrt

private enum class Page(val rows: List<String>) {
    LETTERS(listOf("qwertyuiop", "asdfghjkl", "zxcvbnm")),
    NUMBERS(listOf("1234567890", "-/:;()@&\"'", ".,?!#%+")),
    SYMBOLS(listOf("[]{}<>^*_~", "，。？！、；：“”￥", "|=\\$€…·"))
}

internal class IMEKeyboard(private val ime: MypelessIME) : LinearLayout(ime) {
    val dark = resources.configuration.uiMode and Configuration.UI_MODE_NIGHT_MASK == Configuration.UI_MODE_NIGHT_YES
    val landscape = resources.configuration.orientation == Configuration.ORIENTATION_LANDSCAPE

    val canvasBg = Color.parseColor(if (dark) "#161920" else "#E6EBF2")
    val deckBg = Color.parseColor(if (dark) "#1D212A" else "#EEF2F7")
    val cardBg = Color.parseColor(if (dark) "#252A35" else "#FFFFFF")
    val cardBorder = Color.parseColor(if (dark) "#1AFFFFFF" else "#14101828")
    val hairlineColor = Color.parseColor(if (dark) "#18FFFFFF" else "#16101828")
    val ink = Color.parseColor(if (dark) "#F2F4F8" else "#161B26")
    val secondaryInk = Color.parseColor(if (dark) "#99A2B3" else "#5E687B")
    private val normalFace = Color.parseColor(if (dark) "#363B46" else "#FFFFFF")
    private val normalPressed = Color.parseColor(if (dark) "#484F5E" else "#E5EBF4")
    private val normalLip = Color.parseColor(if (dark) "#0E1016" else "#B8C2D1")
    private val specialFace = Color.parseColor(if (dark) "#262A34" else "#D0D8E5")
    private val specialPressed = Color.parseColor(if (dark) "#353B49" else "#BFC9D9")
    private val specialLip = Color.parseColor(if (dark) "#0E1016" else "#B0BCCA")
    val accent = Color.parseColor(if (dark) "#6E9EFF" else "#3163E0")
    private val accentPressed = Color.parseColor(if (dark) "#88B0FF" else "#2553C7")
    private val accentLip = Color.parseColor(if (dark) "#4A79D8" else "#1E46AD")
    val accentOn = Color.parseColor(if (dark) "#0D1629" else "#FFFFFF")
    val accentText = Color.parseColor(if (dark) "#8AB4FF" else "#2455D1")
    val accentSoft = Color.parseColor(if (dark) "#246E9EFF" else "#163163E0")
    val danger = Color.parseColor(if (dark) "#F87171" else "#DC2626")
    private val dangerPressed = Color.parseColor(if (dark) "#FCA5A5" else "#B91C1C")
    private val dangerLip = Color.parseColor(if (dark) "#C54848" else "#991B1B")
    val dangerOn = Color.parseColor(if (dark) "#220909" else "#FFFFFF")
    val statusOnline = Color.parseColor(if (dark) "#34D399" else "#059669")
    val statusScanning = Color.parseColor(if (dark) "#FBBF24" else "#D97706")
    val statusOffline = Color.parseColor(if (dark) "#64748B" else "#94A3B8")
    private val rippleNeutral = Color.parseColor(if (dark) "#26FFFFFF" else "#1C101828")
    private val rippleOnAccent = Color.parseColor(if (dark) "#22000000" else "#2EFFFFFF")
    val mediumTypeface: Typeface = Typeface.create("sans-serif-medium", Typeface.NORMAL)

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

    val unitHeight = dp(if (landscape) 42 else 52)
    val toolbarHeight = dp(if (landscape) 38 else 44)
    val toolbar = LinearLayout(ime).apply {
        gravity = Gravity.CENTER_VERTICAL
        setBackgroundColor(deckBg)
        setPadding(dp(6), 0, dp(6), 0)
    }
    val body = LinearLayout(ime).apply {
        orientation = VERTICAL
        setPadding(dp(3), dp(3), dp(3), dp(6))
    }
    val candidates = CandidateBar(this, ime)

    init {
        orientation = VERTICAL
        layoutDirection = View.LAYOUT_DIRECTION_LTR
        setBackgroundColor(canvasBg)
        addView(toolbar, -1, toolbarHeight)
        addView(candidates, -1, LayoutParams.WRAP_CONTENT)
        addView(hairline(), -1, 1)
        addView(body, -1, unitHeight * 4 + dp(9))
    }

    fun dp(value: Int) = (value * resources.displayMetrics.density).roundToInt()

    fun dpf(value: Float) = value * resources.displayMetrics.density

    fun hairline() = View(ime).apply { setBackgroundColor(hairlineColor) }

    fun dotDrawable(color: Int, sizeDp: Int = 7) = GradientDrawable().apply {
        shape = GradientDrawable.OVAL
        setColor(color)
        val px = dp(sizeDp)
        setBounds(0, 0, px, px)
    }

    fun cardDrawable(fill: Int = cardBg, border: Int = cardBorder, radiusDp: Int = 12) = GradientDrawable().apply {
        cornerRadius = dpf(radiusDp.toFloat())
        setColor(fill)
        if (border != Color.TRANSPARENT) setStroke(dp(1).coerceAtLeast(1), border)
    }

    fun flatRipple(fill: Int = Color.TRANSPARENT, radiusDp: Int = 10,
                   hInsetDp: Float = 2f, vInsetDp: Float = 4f,
                   border: Int = Color.TRANSPARENT, ripple: Int = rippleNeutral): Drawable {
        val r = dpf(radiusDp.toFloat())
        val content = GradientDrawable().apply {
            cornerRadius = r
            setColor(fill)
            if (border != Color.TRANSPARENT) setStroke(dp(1).coerceAtLeast(1), border)
        }
        val mask = GradientDrawable().apply {
            cornerRadius = r
            setColor(Color.WHITE)
        }
        val drawable = RippleDrawable(ColorStateList.valueOf(ripple), content, mask)
        val h = dpf(hInsetDp).roundToInt()
        val v = dpf(vInsetDp).roundToInt()
        return InsetDrawable(drawable, h, v, h, v)
    }

    private fun keycapDrawable(face: Int, pressed: Int, lip: Int, ripple: Int,
                               radiusDp: Float = 7f, hInsetDp: Float = 2.5f, vInsetDp: Float = 3.5f): Drawable {
        val r = dpf(radiusDp)
        val bevel = dp(1).coerceAtLeast(1)
        fun rounded(color: Int) = GradientDrawable().apply {
            cornerRadius = r
            setColor(color)
        }
        val rest = LayerDrawable(arrayOf(rounded(lip), rounded(face))).apply {
            setLayerInset(1, 0, 0, 0, bevel)
        }
        val down = LayerDrawable(arrayOf(rounded(lip), rounded(pressed))).apply {
            setLayerInset(1, 0, bevel, 0, 0)
        }
        val states = StateListDrawable().apply {
            addState(intArrayOf(android.R.attr.state_pressed), down)
            addState(intArrayOf(), rest)
        }
        val drawable = RippleDrawable(ColorStateList.valueOf(ripple), states, rounded(Color.WHITE))
        val h = dpf(hInsetDp).roundToInt()
        val v = dpf(vInsetDp).roundToInt()
        return InsetDrawable(drawable, h, v, h, v)
    }

    fun row(parent: LinearLayout = body, height: Int = unitHeight) =
        LinearLayout(ime).also { parent.addView(it, -1, height) }

    fun label(title: CharSequence) = TextView(ime).apply {
        text = title
        setTextColor(ink)
        textSize = 15f
        gravity = Gravity.CENTER
        includeFontPadding = false
    }

    fun key(row: LinearLayout, title: CharSequence, weight: Float = 1f, control: Boolean = true,
            highlighted: Boolean = false, dangerTone: Boolean = false, action: () -> Unit): TextView {
        val face = when {
            dangerTone -> danger
            highlighted -> accent
            control -> specialFace
            else -> normalFace
        }
        val pressed = when {
            dangerTone -> dangerPressed
            highlighted -> accentPressed
            control -> specialPressed
            else -> normalPressed
        }
        val lip = when {
            dangerTone -> dangerLip
            highlighted -> accentLip
            control -> specialLip
            else -> normalLip
        }
        val ripple = if (highlighted || dangerTone) rippleOnAccent else rippleNeutral
        val fg = when {
            dangerTone -> dangerOn
            highlighted -> accentOn
            else -> ink
        }
        val button = label(title).apply {
            setSingleLine()
            ellipsize = TextUtils.TruncateAt.END
            textSize = when {
                control && title.length > 1 -> 13.5f
                control -> 20f
                title.length == 1 && title[0].isUpperCase() -> 19.5f
                else -> 21f
            }
            if (control && title.length > 1 || highlighted || dangerTone) typeface = mediumTypeface
            setTextColor(fg)
            background = keycapDrawable(face, pressed, lip, ripple)
            setPadding(dp(4), dp(3), dp(4), dp(4))
            setOnClickListener {
                performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
                action()
            }
        }
        row.addView(button, LayoutParams(0, -1, weight))
        return button
    }

    private fun iconKey(row: LinearLayout, icon: Drawable, weight: Float = 1f,
                        highlighted: Boolean = false, description: String, action: () -> Unit): ImageView {
        val face = if (highlighted) accent else specialFace
        val pressed = if (highlighted) accentPressed else specialPressed
        val lip = if (highlighted) accentLip else specialLip
        val ripple = if (highlighted) rippleOnAccent else rippleNeutral
        val button = ImageView(ime).apply {
            setImageDrawable(icon)
            scaleType = ImageView.ScaleType.CENTER
            contentDescription = description
            background = keycapDrawable(face, pressed, lip, ripple)
            setPadding(dp(3), dp(3), dp(3), dp(4))
            setOnClickListener {
                performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
                action()
            }
        }
        row.addView(button, LayoutParams(0, -1, weight))
        return button
    }

    fun toolbarButton(title: String, weight: Float = 1f, pill: Boolean = false,
                      highlighted: Boolean = false, dangerTone: Boolean = false,
                      tintText: Int? = null, enabled: Boolean = true, action: () -> Unit): TextView {
        val fill = when {
            dangerTone -> danger
            highlighted -> accent
            pill -> cardBg
            else -> Color.TRANSPARENT
        }
        val border = if (pill && !highlighted && !dangerTone) cardBorder else Color.TRANSPARENT
        val ripple = if (highlighted || dangerTone) rippleOnAccent else rippleNeutral
        val fg = tintText ?: when {
            dangerTone -> dangerOn
            highlighted -> accentOn
            else -> ink
        }
        val button = label(title).apply {
            setSingleLine()
            ellipsize = TextUtils.TruncateAt.END
            textSize = if (pill && !highlighted && !dangerTone) 13f else 13.5f
            typeface = mediumTypeface
            setTextColor(fg)
            background = flatRipple(fill, radiusDp = if (pill || highlighted || dangerTone) 16 else 10,
                hInsetDp = 2.5f, vInsetDp = if (landscape) 3.5f else 5f, border = border, ripple = ripple)
            setPadding(dp(if (pill) 10 else 4), 0, dp(if (pill) 10 else 4), 0)
            isEnabled = enabled
            alpha = if (enabled) 1f else 0.38f
            setOnClickListener {
                performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
                action()
            }
        }
        toolbar.addView(button, LayoutParams(0, -1, weight))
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
        val key = iconKey(row, BackspaceDrawable(ink, dpf(1f)), 1.48f, description = "退格") {
            ime.input.backspace()
        }
        key.setOnLongClickListener {
            key.performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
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

    private fun languageLabel(chinese: Boolean): SpannableString {
        val text = if (chinese) "中/英" else "英/中"
        return SpannableString(text).apply {
            setSpan(StyleSpan(Typeface.BOLD), 0, 1, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
            setSpan(RelativeSizeSpan(1.06f), 0, 1, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
            setSpan(ForegroundColorSpan(ink), 0, 1, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
            setSpan(RelativeSizeSpan(0.76f), 1, text.length, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
            setSpan(ForegroundColorSpan(secondaryInk), 1, text.length, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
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
                val inset = ((resources.displayMetrics.widthPixels - dp(6)) / 20).coerceAtLeast(0)
                line.setPadding(inset, 0, inset, 0)
            }
            if (index == 2) {
                when (page) {
                    Page.LETTERS -> if (chinese) {
                        key(line, "'", 1.48f) { type("'") }.apply {
                            textSize = 22f
                            typeface = mediumTypeface
                            contentDescription = "隔音符"
                        }
                    } else {
                        val iconColor = if (shift) accentOn else ink
                        val desc = when {
                            locked -> "大写锁定"
                            shift -> "大写开启"
                            else -> "大写，双击锁定"
                        }
                        iconKey(line, ShiftDrawable(iconColor, shift, locked, dpf(1f)), 1.48f,
                            highlighted = shift, description = desc) { toggleShift() }
                    }
                    Page.NUMBERS -> key(line, "#+=", 1.48f) { changePage(Page.SYMBOLS) }
                    Page.SYMBOLS -> key(line, "123", 1.48f) { changePage(Page.NUMBERS) }
                }
            }
            for (char in characters) {
                val value = if (letters && shift) char.uppercaseChar().toString() else char.toString()
                key(line, value, control = false) { type(value) }
            }
            if (index == 2) backspace(line)
        }
        val bottom = row()
        key(bottom, if (letters) "123" else "ABC", 1.32f) {
            changePage(if (letters) Page.NUMBERS else Page.LETTERS)
        }
        if (letters && !ime.input.session.secure) {
            key(bottom, languageLabel(chinese), 1.38f) {
                ime.input.toggle {
                    shift = false
                    locked = false
                    typing()
                }
            }.apply {
                textSize = 13.5f
                contentDescription = if (chinese) "当前中文，点击切换英文" else "当前英文，点击切换中文"
            }
        }
        iconKey(bottom, GlobeDrawable(ink, dpf(1f)), 1.08f, description = "切换输入法") {
            ime.input.cancel()
            if (Build.VERSION.SDK_INT < 28 || !ime.switchToNextInputMethod(false)) {
                ime.getSystemService(InputMethodManager::class.java)?.showInputMethodPicker()
            }
        }
        val comma = if (chinese) "，" else ","
        val period = if (chinese) "。" else "."
        key(bottom, comma, 0.96f, control = false) { type(comma) }.textSize = 20f
        key(bottom, "空格", 3.5f, control = false) { type(" ") }.apply {
            textSize = 13.5f
            setTextColor(secondaryInk)
            contentDescription = "空格"
        }
        key(bottom, period, 0.96f, control = false) { type(period) }.textSize = 20f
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
        key(bottom, title, 1.78f, highlighted = true) {
            ime.input.returnKey()
        }.textSize = 14f
    }
}

internal abstract class VectorGlyphDrawable(private val sizePx: Int) : Drawable() {
    override fun getIntrinsicWidth() = sizePx
    override fun getIntrinsicHeight() = sizePx
    override fun setAlpha(alpha: Int) {}
    override fun setColorFilter(colorFilter: ColorFilter?) {}
    @Suppress("OVERRIDE_DEPRECATION")
    override fun getOpacity() = PixelFormat.TRANSLUCENT
}

internal class ChevronDrawable(private val direction: Int, color: Int, private val density: Float) :
    VectorGlyphDrawable((18 * density).roundToInt()) {
    private val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        this.color = color
        style = Paint.Style.STROKE
        strokeWidth = 1.85f * density
        strokeCap = Paint.Cap.ROUND
        strokeJoin = Paint.Join.ROUND
    }
    private val path = Path()

    override fun draw(canvas: Canvas) {
        val cx = bounds.exactCenterX()
        val cy = bounds.exactCenterY()
        val dx = 3.2f * density * direction
        val dy = 5.5f * density
        path.reset()
        path.moveTo(cx - dx, cy - dy)
        path.lineTo(cx + dx, cy)
        path.lineTo(cx - dx, cy + dy)
        canvas.drawPath(path, paint)
    }
}

private class BackspaceDrawable(color: Int, private val density: Float) :
    VectorGlyphDrawable((22 * density).roundToInt()) {
    private val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        this.color = color
        style = Paint.Style.STROKE
        strokeWidth = 1.65f * density
        strokeCap = Paint.Cap.ROUND
        strokeJoin = Paint.Join.ROUND
    }
    private val outline = Path()

    override fun draw(canvas: Canvas) {
        val cx = bounds.exactCenterX()
        val cy = bounds.exactCenterY()
        val d = density
        outline.reset()
        outline.moveTo(cx - 9.2f * d, cy)
        outline.lineTo(cx - 4.2f * d, cy - 6.2f * d)
        outline.lineTo(cx + 8.6f * d, cy - 6.2f * d)
        outline.lineTo(cx + 8.6f * d, cy + 6.2f * d)
        outline.lineTo(cx - 4.2f * d, cy + 6.2f * d)
        outline.close()
        canvas.drawPath(outline, paint)
        val xc = cx + 2.1f * d
        val r = 2.7f * d
        canvas.drawLine(xc - r, cy - r, xc + r, cy + r, paint)
        canvas.drawLine(xc + r, cy - r, xc - r, cy + r, paint)
    }
}

private class ShiftDrawable(color: Int, private val active: Boolean, private val locked: Boolean,
                            private val density: Float) : VectorGlyphDrawable((20 * density).roundToInt()) {
    private val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        this.color = color
        style = if (active) Paint.Style.FILL_AND_STROKE else Paint.Style.STROKE
        strokeWidth = 1.65f * density
        strokeCap = Paint.Cap.ROUND
        strokeJoin = Paint.Join.ROUND
    }
    private val barPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        this.color = color
        style = Paint.Style.STROKE
        strokeWidth = 1.85f * density
        strokeCap = Paint.Cap.ROUND
    }
    private val arrow = Path()

    override fun draw(canvas: Canvas) {
        val cx = bounds.exactCenterX()
        val cy = bounds.exactCenterY() - if (locked) 1.5f * density else 0f
        val d = density
        arrow.reset()
        arrow.moveTo(cx, cy - 7.0f * d)
        arrow.lineTo(cx + 7.2f * d, cy + 0.5f * d)
        arrow.lineTo(cx + 3.0f * d, cy + 0.5f * d)
        arrow.lineTo(cx + 3.0f * d, cy + 5.8f * d)
        arrow.lineTo(cx - 3.0f * d, cy + 5.8f * d)
        arrow.lineTo(cx - 3.0f * d, cy + 0.5f * d)
        arrow.lineTo(cx - 7.2f * d, cy + 0.5f * d)
        arrow.close()
        canvas.drawPath(arrow, paint)
        if (locked) {
            val y = cy + 8.8f * d
            canvas.drawLine(cx - 4.8f * d, y, cx + 4.8f * d, y, barPaint)
        }
    }
}

private class GlobeDrawable(color: Int, private val density: Float) :
    VectorGlyphDrawable((20 * density).roundToInt()) {
    private val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        this.color = color
        style = Paint.Style.STROKE
        strokeWidth = 1.45f * density
    }
    private val oval = RectF()

    override fun draw(canvas: Canvas) {
        val cx = bounds.exactCenterX()
        val cy = bounds.exactCenterY()
        val r = 7.8f * density
        canvas.drawCircle(cx, cy, r, paint)
        oval.set(cx - r * 0.46f, cy - r, cx + r * 0.46f, cy + r)
        canvas.drawOval(oval, paint)
        canvas.drawLine(cx - r, cy, cx + r, cy, paint)
        val latY = r * 0.48f
        val latX = sqrt((r * r - latY * latY).toDouble()).toFloat()
        canvas.drawLine(cx - latX, cy - latY, cx + latX, cy - latY, paint)
        canvas.drawLine(cx - latX, cy + latY, cx + latX, cy + latY, paint)
    }
}
