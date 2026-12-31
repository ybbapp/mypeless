package dev.mygo

import android.animation.ValueAnimator
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.Paint
import android.graphics.RectF
import android.graphics.Typeface
import android.graphics.drawable.GradientDrawable
import android.media.AudioManager
import android.os.SystemClock
import android.text.TextUtils
import android.view.Gravity
import android.view.HapticFeedbackConstants
import android.view.MotionEvent
import android.view.View
import android.widget.FrameLayout
import android.widget.HorizontalScrollView
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.TextView
import kotlin.math.abs

/**
 * Horizontal free-inertia scrolling candidate strip (zero `< >` page buttons).
 * - Normal editors (inline composing span): full 44dp height for candidates.
 * - barOnly editors (no composing span support): 13dp compact Preedit + 31dp scroll strip.
 * - Right fixed 40x44dp expand button (`⌄`) when candidates > 4 or overflow visible width.
 * - Left 36dp `[⊞]` button when showing Priority 4 associations / English suggestions.
 */
internal class CandidateBar(
    private val keyboard: IMEKeyboard,
    private val ime: IMEKeyboardHost
) : LinearLayout(ime.hostContext) {
    private val drawerBtn = ImageView(context).apply {
        scaleType = ImageView.ScaleType.CENTER
        contentDescription = "返回工具栏"
        background = keyboard.flatRipple(radiusDp = 9, hInsetDp = 2f, vInsetDp = 5f)
        setImageDrawable(
            MypelessBrandMarkDrawable(
                primaryColor = keyboard.brandPrimary,
                secondaryColor = keyboard.brandSecondary,
                waveColor = keyboard.brandWave,
                statusDotColor = null,
                ringColor = keyboard.deckBg,
                density = keyboard.dpf(1f),
                sizeDp = 20
            )
        )
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound()
            ime.onDismissSuggestionsOrDrawer()
        }
    }
    private val leftDivider = View(context).apply { setBackgroundColor(keyboard.hairlineColor) }

    private inner class PreeditCursorView : TextView(context) {
        var cursorOffset: Int = -1
            set(value) {
                if (field != value) {
                    field = value
                    invalidate()
                }
            }
        var onCursorTap: ((Int) -> Unit)? = null
        private val cursorPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
            color = keyboard.accent
            style = Paint.Style.FILL
        }
        private val cursorRect = RectF()
        private val cursorWidthPx = keyboard.dpf(1.5f)
        private val cursorCornerPx = cursorWidthPx * 0.5f

        private fun computeHorizontalShift(textStr: String, availW: Float): Float {
            if (textStr.isEmpty() || availW <= 0f) return 0f
            val totalW = paint.measureText(textStr)
            if (totalW <= availW) return 0f
            val cursorIdx = if (cursorOffset in 0..textStr.length) cursorOffset else textStr.length
            val cursorPos = paint.measureText(textStr, 0, cursorIdx)
            val margin = keyboard.dpf(8f)
            val minShift = (cursorPos - availW + margin).coerceAtLeast(0f)
            val maxShift = (cursorPos - margin).coerceAtLeast(0f)
            val rightAlignShift = (totalW - availW).coerceAtLeast(0f)
            return rightAlignShift.coerceIn(minShift, maxShift).coerceIn(0f, rightAlignShift)
        }

        private fun nearestDisplayOffset(textStr: String, x: Float): Int {
            val availW = (width - paddingLeft - paddingRight).toFloat().coerceAtLeast(0f)
            val shift = computeHorizontalShift(textStr, availW)
            val targetX = x - paddingLeft + shift
            var bestIdx = 0
            var bestDist = abs(targetX)
            for (i in 1..textStr.length) {
                val w = paint.measureText(textStr, 0, i)
                val d = abs(targetX - w)
                if (d < bestDist) {
                    bestDist = d
                    bestIdx = i
                }
            }
            return bestIdx
        }

        override fun onDraw(canvas: Canvas) {
            val textStr = text?.toString().orEmpty()
            if (textStr.isEmpty()) return
            val availW = (width - paddingLeft - paddingRight).toFloat().coerceAtLeast(0f)
            val shift = computeHorizontalShift(textStr, availW)
            paint.color = currentTextColor
            val fm = paint.fontMetrics
            val baseline = height * 0.5f - (fm.ascent + fm.descent) * 0.5f
            canvas.save()
            canvas.clipRect(paddingLeft, 0, (width - paddingRight).coerceAtLeast(paddingLeft), height)
            canvas.drawText(textStr, paddingLeft - shift, baseline, paint)
            canvas.restore()
            if (cursorOffset in 0..textStr.length) {
                val prefixW = paint.measureText(textStr, 0, cursorOffset)
                val minCx = paddingLeft.toFloat()
                val maxCx = (width - paddingRight).toFloat().coerceAtLeast(minCx)
                val cx = (paddingLeft - shift + prefixW).coerceIn(minCx, maxCx)
                val vPad = keyboard.dpf(1f).coerceAtMost(height * 0.2f)
                val bottom = (height - vPad).coerceAtLeast(vPad + cursorWidthPx)
                cursorRect.set(cx - cursorWidthPx * 0.5f, vPad, cx + cursorWidthPx * 0.5f, bottom)
                cursorPaint.color = keyboard.accent
                canvas.drawRoundRect(cursorRect, cursorCornerPx, cursorCornerPx, cursorPaint)
            }
        }

        override fun onTouchEvent(event: MotionEvent): Boolean {
            val textStr = text?.toString().orEmpty()
            val callback = onCursorTap
            if (textStr.isNotEmpty() && callback != null) {
                when (event.actionMasked) {
                    MotionEvent.ACTION_DOWN -> {
                        parent?.requestDisallowInterceptTouchEvent(true)
                        val idx = nearestDisplayOffset(textStr, event.x)
                        callback(idx)
                        return true
                    }
                    MotionEvent.ACTION_MOVE -> {
                        val idx = nearestDisplayOffset(textStr, event.x)
                        if (idx != cursorOffset) {
                            callback(idx)
                        }
                        return true
                    }
                    MotionEvent.ACTION_UP, MotionEvent.ACTION_CANCEL -> {
                        return true
                    }
                }
            }
            return super.onTouchEvent(event)
        }
    }

    var onPreeditCursorTap: ((Int) -> Unit)?
        get() = preview.onCursorTap
        set(value) {
            preview.onCursorTap = value
        }

    fun setPreeditCursorOffset(offset: Int) {
        preview.cursorOffset = offset
    }

    private val preview = PreeditCursorView().apply {
        gravity = Gravity.CENTER_VERTICAL or Gravity.START
        textSize = 11.5f
        letterSpacing = 0.03f
        typeface = keyboard.mediumTypeface
        setTextColor(keyboard.accentText)
        includeFontPadding = false
        setSingleLine()
        ellipsize = TextUtils.TruncateAt.START
        setPadding(keyboard.dp(10), 0, keyboard.dp(8), 0)
    }

    private val strip = LinearLayout(context).apply {
        orientation = HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        setPadding(keyboard.dp(4), 0, keyboard.dp(18), 0)
    }

    private val scrollView = object : HorizontalScrollView(context) {
        override fun onInterceptTouchEvent(ev: MotionEvent): Boolean {
            when (ev.actionMasked) {
                MotionEvent.ACTION_DOWN, MotionEvent.ACTION_MOVE -> isUserInteracting = true
                MotionEvent.ACTION_UP, MotionEvent.ACTION_CANCEL -> isUserInteracting = false
            }
            return super.onInterceptTouchEvent(ev)
        }

        override fun onTouchEvent(ev: MotionEvent): Boolean {
            when (ev.actionMasked) {
                MotionEvent.ACTION_DOWN, MotionEvent.ACTION_MOVE -> isUserInteracting = true
                MotionEvent.ACTION_UP, MotionEvent.ACTION_CANCEL -> isUserInteracting = false
            }
            return super.onTouchEvent(ev)
        }
    }.apply {
        isHorizontalScrollBarEnabled = false
        overScrollMode = OVER_SCROLL_ALWAYS
        isFillViewport = false
        addView(strip, FrameLayout.LayoutParams(LayoutParams.WRAP_CONTENT, LayoutParams.MATCH_PARENT))
    }

    var isUserInteracting: Boolean = false
        private set

    fun canAcceptAIInjection(): Boolean = AIPredictPolicy.canInjectInBar(
        isUserInteracting = isUserInteracting,
        scrollXPx = scrollView.scrollX,
        maxScrollPx = keyboard.dp(AIPredictPolicy.MAX_SCROLL_DP.toInt())
    )

    private val fadeOverlay = View(context).apply {
        isClickable = false
        isFocusable = false
        background = GradientDrawable(
            GradientDrawable.Orientation.LEFT_RIGHT,
            intArrayOf(Color.TRANSPARENT, keyboard.deckBg)
        )
    }

    private val rightDivider = View(context).apply { setBackgroundColor(keyboard.hairlineColor) }
    private val expandBtn = ImageView(context).apply {
        scaleType = ImageView.ScaleType.CENTER
        contentDescription = "展开候选面板"
        background = keyboard.flatRipple(radiusDp = 8, hInsetDp = 2f, vInsetDp = 4f)
        setImageDrawable(ChevronVerticalDrawable(up = false, keyboard.secondaryInk, keyboard.dpf(1f)))
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound()
            ime.setCandidateExpanded(true)
        }
    }
    private val rightSlot = LinearLayout(context).apply {
        orientation = HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        addView(rightDivider, LayoutParams(1, keyboard.dp(18)))
        addView(expandBtn, LayoutParams(0, LayoutParams.MATCH_PARENT, 1f))
    }

    // Recycled in-place cell/divider pool attached permanently to `strip` (zero removeAllViews flicker)
    private val cellPool = ArrayList<TextView>(64)
    private val dividerPool = ArrayList<View>(64)
    private val boundItems = ArrayList<Candidate>(64)
    private var boundEnglishMode = false
    private var lastScrollKey: String = ""
    private var lastRenderedSignatures: List<Pair<String, Boolean>> = emptyList()
    private var lastRenderedComposing: Boolean = false
    private var lastRenderedEnglish: Boolean = false
    private var lastRenderedPreedit: Boolean = false
    private var lastAIKey: String = ""
    private var aiInsertedAtMs: Long = 0L

    private val aiPillFill: Int = Color.parseColor(if (keyboard.dark) "#2460A5FA" else "#143B82F6")
    private val aiPillBorder: Int = Color.parseColor(if (keyboard.dark) "#5760A5FA" else "#473B82F6")

    init {
        orientation = HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        setBackgroundColor(Color.TRANSPARENT)

        addView(drawerBtn, LayoutParams(keyboard.dp(36), LayoutParams.MATCH_PARENT))
        addView(leftDivider, LayoutParams(1, keyboard.dp(18)))

        val centerColumn = LinearLayout(context).apply {
            orientation = VERTICAL
            addView(preview, LayoutParams(LayoutParams.MATCH_PARENT, keyboard.dp(13)))
            val scrollHost = FrameLayout(context).apply {
                addView(scrollView, FrameLayout.LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.MATCH_PARENT))
                addView(
                    fadeOverlay,
                    FrameLayout.LayoutParams(keyboard.dp(16), LayoutParams.MATCH_PARENT, Gravity.END)
                )
            }
            addView(scrollHost, LayoutParams(LayoutParams.MATCH_PARENT, 0, 1f))
        }
        addView(centerColumn, LayoutParams(0, LayoutParams.MATCH_PARENT, 1f))
        addView(rightSlot, LayoutParams(keyboard.dp(44), LayoutParams.MATCH_PARENT))
    }

    private fun ensurePoolSize(count: Int, divHeight: Int) {
        while (cellPool.size < count) {
            val idx = cellPool.size
            if (idx > 0) {
                val div = View(context).apply {
                    setBackgroundColor(keyboard.hairlineColor)
                    visibility = GONE
                }
                dividerPool.add(div)
                strip.addView(div, LayoutParams(1, divHeight))
            }
            val tv = keyboard.label("").apply {
                maxLines = 1
                ellipsize = TextUtils.TruncateAt.END
                minWidth = keyboard.dp(44)
                setPadding(keyboard.dp(12), 0, keyboard.dp(12), 0)
                background = keyboard.flatRipple(radiusDp = 8, hInsetDp = 2f, vInsetDp = 5f)
                visibility = GONE
                setOnClickListener {
                    val item = boundItems.getOrNull(idx) ?: return@setOnClickListener
                    if (AIPredictPolicy.isTapBlockedByMistapGuard(item, aiInsertedAtMs, SystemClock.uptimeMillis())) {
                        return@setOnClickListener
                    }
                    performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
                    keyboard.playKeySound(AudioManager.FX_KEYPRESS_STANDARD)
                    if (boundEnglishMode) ime.imeApplyEnglishSuggestion(item)
                    else ime.onCandidatePicked(item)
                }
            }
            cellPool.add(tv)
            strip.addView(tv, LayoutParams(LayoutParams.WRAP_CONTENT, LayoutParams.MATCH_PARENT))
        }
    }

    fun render(
        items: List<Candidate>,
        composing: Boolean,
        previewText: String,
        showPreeditRow: Boolean,
        showLeftDrawerBtn: Boolean,
        scrollResetKey: String,
        isEnglishMode: Boolean,
        allowExpand: Boolean,
        isStale: Boolean = false,
        preeditCursorOffset: Int = -1
    ) {
        val leftVis = if (showLeftDrawerBtn) VISIBLE else GONE
        if (drawerBtn.visibility != leftVis) drawerBtn.visibility = leftVis
        if (leftDivider.visibility != leftVis) leftDivider.visibility = leftVis

        val showPreedit = composing && showPreeditRow && previewText.isNotEmpty()
        val preeditVis = if (showPreedit) VISIBLE else GONE
        if (preview.visibility != preeditVis) preview.visibility = preeditVis
        if (showPreedit && preview.text.toString() != previewText) {
            preview.text = previewText
        } else if (!showPreedit && preview.text.isNotEmpty()) {
            preview.text = ""
        }
        if (!showPreedit) {
            preview.cursorOffset = -1
        } else if (preeditCursorOffset >= 0) {
            preview.cursorOffset = preeditCursorOffset
        }

        boundEnglishMode = isEnglishMode
        boundItems.clear()
        boundItems.addAll(items)

        val nextSignatures = items.map { it.text to it.isAI }
        val needsCellUpdate = nextSignatures != lastRenderedSignatures ||
            composing != lastRenderedComposing ||
            isEnglishMode != lastRenderedEnglish ||
            showPreedit != lastRenderedPreedit

        if (needsCellUpdate) {
            lastRenderedSignatures = nextSignatures
            lastRenderedComposing = composing
            lastRenderedEnglish = isEnglishMode
            lastRenderedPreedit = showPreedit

            val minW = keyboard.dp(if (showPreedit) 44 else 48)
            val hPad = keyboard.dp(if (showPreedit) 12 else 14)
            val vInset = if (showPreedit) 2f else 5f
            val divHeight = keyboard.dp(if (showPreedit) 13 else 16)

            ensurePoolSize(items.size, divHeight)

            var hasAIItem = false
            for (idx in items.indices) {
                val item = items[idx]
                if (idx > 0) {
                    val div = dividerPool[idx - 1]
                    val hideDivider = (composing && idx == 1) || item.isAI || items[idx - 1].isAI
                    val targetDivVis = if (hideDivider) INVISIBLE else VISIBLE
                    if (div.visibility != targetDivVis) div.visibility = targetDivVis
                    val lp = div.layoutParams
                    if (lp != null && lp.height != divHeight) {
                        lp.height = divHeight
                        div.layoutParams = lp
                    }
                }
                val cell = cellPool[idx]
                val isPrimary = composing && idx == 0
                val isAI = item.isAI
                val displayText = if (isAI) "✦ ${item.text}" else item.text
                if (cell.visibility != VISIBLE) cell.visibility = VISIBLE
                if (cell.text.toString() != displayText) cell.text = displayText
                if (cell.minWidth != minW) cell.minWidth = minW
                val targetSize = when {
                    showPreedit -> if (displayText.length > 5) 14f else 15.5f
                    displayText.length > 6 -> 15f
                    else -> 17f
                }
                val targetTypeface = if (isPrimary || isAI) keyboard.mediumTypeface else Typeface.DEFAULT
                val targetColor = if (isPrimary || isAI) keyboard.accentText else keyboard.ink
                val modeTag = when {
                    isPrimary -> "P"
                    isAI -> "A"
                    else -> "N"
                }
                val cellHPad = if (isAI) keyboard.dp(if (showPreedit) 10 else 11) else hPad
                val styleKey = "$modeTag:$vInset:$cellHPad:$targetSize"
                if (cell.tag != styleKey) {
                    cell.tag = styleKey
                    cell.textSize = targetSize
                    cell.typeface = targetTypeface
                    cell.setTextColor(targetColor)
                    cell.background = when {
                        isPrimary -> keyboard.flatRipple(fill = keyboard.accentSoft, radiusDp = 8, hInsetDp = 2f, vInsetDp = vInset)
                        isAI -> keyboard.flatRipple(
                            fill = aiPillFill,
                            radiusDp = 8,
                            hInsetDp = 2f,
                            vInsetDp = vInset,
                            border = aiPillBorder,
                            borderWidthDp = 0.75f
                        )
                        else -> keyboard.flatRipple(radiusDp = 8, hInsetDp = 2f, vInsetDp = vInset)
                    }
                    cell.setPadding(cellHPad, 0, cellHPad, 0)
                }
                if (isAI) {
                    hasAIItem = true
                    val aiKey = "$scrollResetKey:${item.text}"
                    if (aiKey != lastAIKey) {
                        lastAIKey = aiKey
                        aiInsertedAtMs = SystemClock.uptimeMillis()
                        cell.animate().cancel()
                        if (ValueAnimator.areAnimatorsEnabled()) {
                            cell.alpha = 0f
                            cell.animate()
                                .alpha(1f)
                                .setDuration(AIPredictPolicy.FADE_IN_DURATION_MS)
                                .start()
                        } else {
                            cell.alpha = 1f
                        }
                    }
                } else {
                    cell.animate().cancel()
                    if (cell.alpha != 1f) cell.alpha = 1f
                }
            }
            if (!hasAIItem) {
                lastAIKey = ""
                aiInsertedAtMs = 0L
            }
            for (idx in items.size until cellPool.size) {
                val cell = cellPool[idx]
                cell.animate().cancel()
                if (cell.alpha != 1f) cell.alpha = 1f
                if (cell.visibility != GONE) cell.visibility = GONE
                if (idx > 0 && idx - 1 < dividerPool.size && dividerPool[idx - 1].visibility != GONE) {
                    dividerPool[idx - 1].visibility = GONE
                }
            }
        }

        if (!isStale && scrollResetKey != lastScrollKey) {
            lastScrollKey = scrollResetKey
            scrollView.scrollTo(0, 0)
        }

        val estimatedTotalWidthPx = items.sumOf { (it.text.length * keyboard.dp(17) + keyboard.dp(28)).coerceAtLeast(keyboard.dp(48)) }
        val overflowLikely = scrollView.width > 0 && estimatedTotalWidthPx + keyboard.dp(12) > scrollView.width
        val showExpand = allowExpand && (items.size > 4 || overflowLikely)
        val rightVis = if (showExpand) VISIBLE else GONE
        if (rightSlot.visibility != rightVis) rightSlot.visibility = rightVis
        val fadeVis = if (items.size > 3 || overflowLikely) VISIBLE else GONE
        if (fadeOverlay.visibility != fadeVis) fadeOverlay.visibility = fadeVis
    }
}
