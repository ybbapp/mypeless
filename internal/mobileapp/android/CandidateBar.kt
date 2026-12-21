package dev.mygo

import android.graphics.Color
import android.graphics.Typeface
import android.graphics.drawable.GradientDrawable
import android.media.AudioManager
import android.text.TextUtils
import android.view.Gravity
import android.view.HapticFeedbackConstants
import android.view.View
import android.widget.FrameLayout
import android.widget.HorizontalScrollView
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.TextView

/**
 * Horizontal free-inertia scrolling candidate strip (zero `< >` page buttons).
 * - Normal editors (inline composing span): full 44dp height for candidates.
 * - barOnly editors (no composing span support): 13dp compact Preedit + 31dp scroll strip.
 * - Right fixed 40x44dp expand button (`⌄`) when candidates > 4 or overflow visible width.
 * - Left 36dp `[⊞]` button when showing Priority 4 associations / English suggestions.
 */
internal class CandidateBar(
    private val keyboard: IMEKeyboard,
    private val ime: MypelessIME
) : LinearLayout(ime) {
    private val drawerBtn = ImageView(ime).apply {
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
    private val leftDivider = View(ime).apply { setBackgroundColor(keyboard.hairlineColor) }

    private val preview = keyboard.label("").apply {
        gravity = Gravity.CENTER_VERTICAL or Gravity.START
        textSize = 11.5f
        letterSpacing = 0.03f
        typeface = keyboard.mediumTypeface
        setTextColor(keyboard.accentText)
        setSingleLine()
        ellipsize = TextUtils.TruncateAt.START
        setPadding(keyboard.dp(10), 0, keyboard.dp(8), 0)
    }

    private val strip = LinearLayout(ime).apply {
        orientation = HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        setPadding(keyboard.dp(4), 0, keyboard.dp(18), 0)
    }

    private val scrollView = HorizontalScrollView(ime).apply {
        isHorizontalScrollBarEnabled = false
        overScrollMode = OVER_SCROLL_ALWAYS
        isFillViewport = false
        addView(strip, FrameLayout.LayoutParams(LayoutParams.WRAP_CONTENT, LayoutParams.MATCH_PARENT))
    }

    private val fadeOverlay = View(ime).apply {
        isClickable = false
        isFocusable = false
        background = GradientDrawable(
            GradientDrawable.Orientation.LEFT_RIGHT,
            intArrayOf(Color.TRANSPARENT, keyboard.deckBg)
        )
    }

    private val rightDivider = View(ime).apply { setBackgroundColor(keyboard.hairlineColor) }
    private val expandBtn = ImageView(ime).apply {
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
    private val rightSlot = LinearLayout(ime).apply {
        orientation = HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        addView(rightDivider, LayoutParams(1, keyboard.dp(18)))
        addView(expandBtn, LayoutParams(0, LayoutParams.MATCH_PARENT, 1f))
    }

    // Recycled cell/divider pool for GC-free candidate refreshes
    private val cellPool = ArrayList<TextView>(64)
    private val dividerPool = ArrayList<View>(64)
    private var lastScrollKey: String = ""
    private var lastRenderedKey: String = ""

    init {
        orientation = HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        setBackgroundColor(Color.TRANSPARENT)

        addView(drawerBtn, LayoutParams(keyboard.dp(36), LayoutParams.MATCH_PARENT))
        addView(leftDivider, LayoutParams(1, keyboard.dp(18)))

        val centerColumn = LinearLayout(ime).apply {
            orientation = VERTICAL
            addView(preview, LayoutParams(LayoutParams.MATCH_PARENT, keyboard.dp(13)))
            val scrollHost = FrameLayout(ime).apply {
                addView(scrollView, FrameLayout.LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.MATCH_PARENT))
                addView(
                    fadeOverlay,
                    FrameLayout.LayoutParams(keyboard.dp(16), LayoutParams.MATCH_PARENT, Gravity.END)
                )
            }
            addView(scrollHost, LayoutParams(LayoutParams.MATCH_PARENT, 0, 1f))
        }
        addView(centerColumn, LayoutParams(0, LayoutParams.MATCH_PARENT, 1f))
        addView(rightSlot, LayoutParams(keyboard.dp(40), LayoutParams.MATCH_PARENT))
    }

    private fun obtainCell(index: Int): TextView {
        if (index < cellPool.size) return cellPool[index]
        val tv = keyboard.label("").apply {
            maxLines = 1
            ellipsize = TextUtils.TruncateAt.END
            minWidth = keyboard.dp(44)
            setPadding(keyboard.dp(12), 0, keyboard.dp(12), 0)
            background = keyboard.flatRipple(radiusDp = 8, hInsetDp = 2f, vInsetDp = 5f)
        }
        cellPool.add(tv)
        return tv
    }

    private fun obtainDivider(index: Int): View {
        if (index < dividerPool.size) return dividerPool[index]
        val div = View(ime).apply { setBackgroundColor(keyboard.hairlineColor) }
        dividerPool.add(div)
        return div
    }

    fun render(
        items: List<Candidate>,
        composing: Boolean,
        previewText: String,
        showPreeditRow: Boolean,
        showLeftDrawerBtn: Boolean,
        scrollResetKey: String,
        isEnglishMode: Boolean,
        allowExpand: Boolean
    ) {
        drawerBtn.visibility = if (showLeftDrawerBtn) VISIBLE else GONE
        leftDivider.visibility = if (showLeftDrawerBtn) VISIBLE else GONE
        val showPreedit = composing && showPreeditRow && previewText.isNotEmpty()
        preview.text = if (showPreedit) previewText else ""
        preview.visibility = if (showPreedit) VISIBLE else GONE

        val renderKey = "$scrollResetKey|${items.size}|${items.firstOrNull()?.text.orEmpty()}|$composing|$isEnglishMode|$showPreedit"
        if (renderKey != lastRenderedKey) {
            lastRenderedKey = renderKey
            strip.removeAllViews()
            val minW = keyboard.dp(if (showPreedit) 44 else 48)
            val hPad = keyboard.dp(if (showPreedit) 12 else 14)
            val vInset = if (showPreedit) 2f else 5f
            val divHeight = keyboard.dp(if (showPreedit) 13 else 16)

            items.forEachIndexed { idx, item ->
                if (idx > 0) {
                    val div = obtainDivider(idx - 1)
                    val hideDivider = composing && idx == 1
                    div.visibility = if (hideDivider) INVISIBLE else VISIBLE
                    strip.addView(div, LayoutParams(1, divHeight))
                }
                val cell = obtainCell(idx)
                val isPrimary = composing && idx == 0
                cell.text = item.text
                cell.minWidth = minW
                cell.textSize = when {
                    showPreedit -> if (item.text.length > 5) 14f else 15.5f
                    item.text.length > 6 -> 15f
                    else -> 17f
                }
                cell.typeface = if (isPrimary) keyboard.mediumTypeface else Typeface.DEFAULT
                cell.setTextColor(if (isPrimary) keyboard.accentText else keyboard.ink)
                val bgKey = if (isPrimary) "P:$vInset:$hPad" else "N:$vInset:$hPad"
                if (cell.tag != bgKey) {
                    cell.tag = bgKey
                    cell.background = if (isPrimary) {
                        keyboard.flatRipple(fill = keyboard.accentSoft, radiusDp = 8, hInsetDp = 2f, vInsetDp = vInset)
                    } else {
                        keyboard.flatRipple(radiusDp = 8, hInsetDp = 2f, vInsetDp = vInset)
                    }
                    cell.setPadding(hPad, 0, hPad, 0)
                }
                cell.setOnClickListener {
                    cell.performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
                    keyboard.playKeySound(AudioManager.FX_KEYPRESS_STANDARD)
                    if (isEnglishMode) ime.input.applyEnglishSuggestion(item)
                    else ime.onCandidatePicked(item)
                }
                strip.addView(cell, LayoutParams(LayoutParams.WRAP_CONTENT, LayoutParams.MATCH_PARENT))
            }
        }

        if (scrollResetKey != lastScrollKey) {
            lastScrollKey = scrollResetKey
            scrollView.scrollTo(0, 0)
        }

        val showExpand = allowExpand && items.size > 4
        rightSlot.visibility = if (showExpand) VISIBLE else GONE
        fadeOverlay.visibility = if (items.size > 3) VISIBLE else GONE
    }
}
