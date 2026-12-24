package dev.mygo

import android.graphics.Canvas
import android.graphics.Paint
import android.graphics.RectF
import android.graphics.Typeface
import android.media.AudioManager
import android.view.HapticFeedbackConstants
import android.view.MotionEvent
import android.view.View
import android.view.ViewConfiguration
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.ScrollView
import kotlin.math.abs
import kotlin.math.ceil
import kotlin.math.roundToInt

/**
 * Expanded full-body candidate panel (occupies fixed bodyHeight = 222dp portrait / 170dp landscape,
 * zero height jump):
 * - Left: vertically scrolling row-justified flow grid (5 cols portrait / 8 cols landscape,
 *   44dp/row portrait / 38dp/row landscape -> 20-25 / 30+ candidates per screen).
 * - Right: 52dp vertical control strip with accelerated Backspace (top 50%) and Return-to-keyboard (bottom 50%).
 */
internal class CandidateGridPanel(
    private val keyboard: IMEKeyboard,
    private val ime: IMEKeyboardHost
) : LinearLayout(ime.hostContext) {
    private val gridView = CandidateFlowGridView(keyboard) { candidate ->
        ime.onCandidatePicked(candidate)
    }
    private val scrollView = ScrollView(context).apply {
        overScrollMode = OVER_SCROLL_ALWAYS
        isVerticalScrollBarEnabled = true
        addView(gridView, LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.WRAP_CONTENT))
    }

    private var deleteRepeatCount = 0
    private var deletePressed = false
    private val repeatDeleteRunnable = object : Runnable {
        override fun run() {
            if (!deletePressed) return
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            ime.imeBackspace()
            deleteRepeatCount++
            postDelayed(this, if (deleteRepeatCount >= 8) 40L else 85L)
        }
    }

    private val backspaceBtn = ImageView(context).apply {
        scaleType = ImageView.ScaleType.CENTER
        contentDescription = "退格"
        setImageDrawable(BackspaceDrawable(keyboard.ink, keyboard.dpf(1f)))
        background = keyboard.flatRipple(radiusDp = 8, hInsetDp = 4f, vInsetDp = 4f)
        setOnTouchListener { v, event ->
            when (event.actionMasked) {
                MotionEvent.ACTION_DOWN -> {
                    v.isPressed = true
                    deletePressed = true
                    deleteRepeatCount = 0
                    v.performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
                    keyboard.playKeySound(AudioManager.FX_KEYPRESS_DELETE)
                    ime.imeBackspace()
                    removeCallbacks(repeatDeleteRunnable)
                    postDelayed(repeatDeleteRunnable, 380L)
                    true
                }
                MotionEvent.ACTION_UP, MotionEvent.ACTION_CANCEL -> {
                    v.isPressed = false
                    stopDeleteRepeat()
                    true
                }
                else -> false
            }
        }
    }

    private val collapseBtn = ImageView(context).apply {
        scaleType = ImageView.ScaleType.CENTER
        contentDescription = "返回键盘"
        setImageDrawable(KeyboardReturnDrawable(keyboard.ink, keyboard.dpf(1f)))
        background = keyboard.flatRipple(radiusDp = 8, hInsetDp = 4f, vInsetDp = 4f)
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound(AudioManager.FX_KEYPRESS_STANDARD)
            ime.setCandidateExpanded(false)
        }
    }

    private var lastScrollKey: String = ""

    init {
        orientation = HORIZONTAL
        setBackgroundColor(keyboard.canvasBg)
        visibility = GONE

        addView(scrollView, LayoutParams(0, LayoutParams.MATCH_PARENT, 1f))
        addView(View(context).apply { setBackgroundColor(keyboard.hairlineColor) }, LayoutParams(1, LayoutParams.MATCH_PARENT))

        val rightColumn = LinearLayout(context).apply {
            orientation = VERTICAL
            setBackgroundColor(keyboard.deckBg)
            addView(backspaceBtn, LayoutParams(LayoutParams.MATCH_PARENT, 0, 1f))
            addView(View(context).apply { setBackgroundColor(keyboard.hairlineColor) }, LayoutParams(LayoutParams.MATCH_PARENT, 1))
            addView(collapseBtn, LayoutParams(LayoutParams.MATCH_PARENT, 0, 1f))
        }
        addView(rightColumn, LayoutParams(keyboard.dp(52), LayoutParams.MATCH_PARENT))
    }

    override fun onMeasure(widthMeasureSpec: Int, heightMeasureSpec: Int) {
        val resolvedHeight = IMELayoutSpec.resolveHeightMeasureSpec(
            desiredHeightPx = keyboard.bodyHeight,
            specMode = MeasureSpec.getMode(heightMeasureSpec),
            specSize = MeasureSpec.getSize(heightMeasureSpec),
            modeExactly = MeasureSpec.EXACTLY,
            modeAtMost = MeasureSpec.AT_MOST
        )
        super.onMeasure(widthMeasureSpec, MeasureSpec.makeMeasureSpec(resolvedHeight, MeasureSpec.EXACTLY))
        setMeasuredDimension(measuredWidth, resolvedHeight)
    }

    fun render(items: List<Candidate>, composing: Boolean, scrollKey: String) {
        gridView.update(items, composing)
        if (scrollKey != lastScrollKey) {
            lastScrollKey = scrollKey
            scrollView.scrollTo(0, 0)
        }
    }

    fun stopDeleteRepeat() {
        deletePressed = false
        removeCallbacks(repeatDeleteRunnable)
    }

    override fun onDetachedFromWindow() {
        stopDeleteRepeat()
        super.onDetachedFromWindow()
    }
}

private class CandidateFlowGridView(
    private val keyboard: IMEKeyboard,
    private val onPick: (Candidate) -> Unit
) : View(keyboard.context) {
    private data class Cell(
        val index: Int,
        val candidate: Candidate,
        val span: Int,
        val rect: RectF
    )

    private val cols = if (keyboard.landscape) 8 else 5
    private val rowHeightPx = keyboard.dp(if (keyboard.landscape) 38 else 44)
    private val touchSlop = ViewConfiguration.get(context).scaledTouchSlop.toFloat()

    private var items: List<Candidate> = emptyList()
    private var composing: Boolean = false
    private val cells = ArrayList<Cell>(128)
    private var totalRows = 0
    private var pressedIndex = -1
    private var downX = 0f
    private var downY = 0f

    private val hairlinePaint = Paint().apply {
        color = keyboard.hairlineColor
        strokeWidth = 1f
    }
    private val pressedPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = keyboard.rippleNeutral
        style = Paint.Style.FILL
    }
    private val primaryBgPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = keyboard.accentSoft
        style = Paint.Style.FILL
    }
    private val textPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        textAlign = Paint.Align.CENTER
    }
    private val capsuleRect = RectF()

    fun update(newItems: List<Candidate>, isComposing: Boolean) {
        items = newItems
        composing = isComposing
        pressedIndex = -1
        if (width > 0) {
            rebuildLayout(width)
        }
        requestLayout()
        invalidate()
    }

    private fun spanFor(text: String): Int {
        var units = 0f
        for (ch in text) {
            units += if (ch.code < 128) 0.55f else 1.0f
        }
        val rounded = ceil(units.toDouble()).toInt()
        val rawSpan = when {
            rounded <= 2 -> 1
            rounded <= 4 -> 2
            rounded <= 7 -> 3
            else -> cols
        }
        return rawSpan.coerceIn(1, cols)
    }

    private fun rebuildLayout(viewWidth: Int) {
        cells.clear()
        if (viewWidth <= 0 || items.isEmpty()) {
            totalRows = 0
            return
        }
        val w = viewWidth.toFloat()
        val rowBuffer = ArrayList<Triple<Int, Candidate, Int>>(cols)
        var usedSpan = 0
        var rowIndex = 0

        fun flushRow(justifyFullWidth: Boolean) {
            if (rowBuffer.isEmpty()) return
            val top = (rowIndex * rowHeightPx).toFloat()
            val bottom = top + rowHeightPx
            val denom = if (justifyFullWidth) usedSpan.toFloat() else cols.toFloat()
            var x = 0f
            for ((idx, cand, span) in rowBuffer) {
                val cellW = w * (span / denom)
                val right = if (justifyFullWidth && idx == rowBuffer.last().first) w else (x + cellW)
                cells.add(Cell(idx, cand, span, RectF(x, top, right, bottom)))
                x = right
            }
            rowBuffer.clear()
            usedSpan = 0
            rowIndex++
        }

        items.forEachIndexed { idx, candidate ->
            val span = spanFor(candidate.text)
            if (usedSpan + span > cols) {
                flushRow(justifyFullWidth = true)
            }
            rowBuffer.add(Triple(idx, candidate, span))
            usedSpan += span
            if (usedSpan == cols) {
                flushRow(justifyFullWidth = true)
            }
        }
        if (rowBuffer.isNotEmpty()) {
            flushRow(justifyFullWidth = usedSpan >= cols - 1)
        }
        totalRows = rowIndex
    }

    override fun onMeasure(widthMeasureSpec: Int, heightMeasureSpec: Int) {
        val w = MeasureSpec.getSize(widthMeasureSpec)
        rebuildLayout(w)
        val minHeight = keyboard.bodyHeight
        val contentHeight = (totalRows * rowHeightPx).coerceAtLeast(minHeight)
        setMeasuredDimension(w, contentHeight)
    }

    override fun onSizeChanged(w: Int, h: Int, oldw: Int, oldh: Int) {
        super.onSizeChanged(w, h, oldw, oldh)
        if (w != oldw) {
            rebuildLayout(w)
            invalidate()
        }
    }

    override fun onTouchEvent(event: MotionEvent): Boolean {
        when (event.actionMasked) {
            MotionEvent.ACTION_DOWN -> {
                downX = event.x
                downY = event.y
                pressedIndex = hitIndex(event.x, event.y)
                invalidate()
                return pressedIndex >= 0
            }
            MotionEvent.ACTION_MOVE -> {
                if (pressedIndex >= 0 && (abs(event.x - downX) > touchSlop || abs(event.y - downY) > touchSlop)) {
                    pressedIndex = -1
                    invalidate()
                }
            }
            MotionEvent.ACTION_UP -> {
                val idx = pressedIndex
                pressedIndex = -1
                invalidate()
                if (idx >= 0 && idx < cells.size && cells[idx].rect.contains(event.x, event.y)) {
                    performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
                    keyboard.playKeySound(AudioManager.FX_KEYPRESS_STANDARD)
                    onPick(cells[idx].candidate)
                    return true
                }
            }
            MotionEvent.ACTION_CANCEL -> {
                if (pressedIndex >= 0) {
                    pressedIndex = -1
                    invalidate()
                }
            }
        }
        return super.onTouchEvent(event)
    }

    private fun hitIndex(x: Float, y: Float): Int {
        for (i in cells.indices) {
            if (cells[i].rect.contains(x, y)) return i
        }
        return -1
    }

    override fun onDraw(canvas: Canvas) {
        if (cells.isEmpty()) return
        val w = width.toFloat()
        val padH = keyboard.dpf(6f)
        val capsuleHPad = keyboard.dpf(4f)
        val capsuleVPad = keyboard.dpf(5f)
        val capsuleRadius = keyboard.dpf(8f)
        val maxTextSize = keyboard.spf(17f)
        val minTextSize = keyboard.spf(13.5f)

        // Draw horizontal row hairlines
        for (r in 1..totalRows) {
            val y = (r * rowHeightPx).toFloat()
            canvas.drawLine(0f, y, w, y, hairlinePaint)
        }

        for (i in cells.indices) {
            val cell = cells[i]
            val r = cell.rect
            val isPrimary = composing && cell.index == 0

            if (isPrimary) {
                capsuleRect.set(
                    r.left + capsuleHPad,
                    r.top + capsuleVPad,
                    r.right - capsuleHPad,
                    r.bottom - capsuleVPad
                )
                canvas.drawRoundRect(capsuleRect, capsuleRadius, capsuleRadius, primaryBgPaint)
            }
            if (i == pressedIndex) {
                canvas.drawRect(r, pressedPaint)
            }
            // Right hairline between adjacent cells in the same row
            if (r.right < w - 1f) {
                canvas.drawLine(r.right, r.top, r.right, r.bottom, hairlinePaint)
            }

            textPaint.typeface = if (isPrimary) keyboard.mediumTypeface else Typeface.DEFAULT
            textPaint.color = if (isPrimary) keyboard.accentText else keyboard.ink
            textPaint.textSize = maxTextSize
            val avail = (r.width() - padH * 2f).coerceAtLeast(12f)
            val measured = textPaint.measureText(cell.candidate.text)
            if (measured > avail) {
                val scaled = (maxTextSize * (avail / measured)).coerceAtLeast(minTextSize)
                textPaint.textSize = scaled
            }
            var display = cell.candidate.text
            if (textPaint.measureText(display) > avail) {
                val count = textPaint.breakText(display, true, avail - textPaint.measureText("…"), null)
                if (count > 0) display = display.substring(0, count) + "…"
            }
            val fm = textPaint.fontMetrics
            val baseline = r.centerY() - (fm.ascent + fm.descent) * 0.5f
            canvas.drawText(display, r.centerX(), baseline, textPaint)
        }
    }
}
