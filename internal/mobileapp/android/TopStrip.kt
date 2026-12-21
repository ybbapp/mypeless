package dev.mygo

import android.content.res.ColorStateList
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.Paint
import android.graphics.Path
import android.graphics.Rect
import android.graphics.RectF
import android.graphics.drawable.Drawable
import android.graphics.drawable.GradientDrawable
import android.graphics.drawable.InsetDrawable
import android.graphics.drawable.RippleDrawable
import android.media.AudioManager
import android.os.Build
import android.text.TextUtils
import android.view.Gravity
import android.view.HapticFeedbackConstants
import android.view.View
import android.view.ViewGroup
import android.widget.FrameLayout
import android.widget.HorizontalScrollView
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.TextView
import android.widget.inline.InlineContentView
import kotlin.math.roundToInt

/**
 * Single 44dp (38dp landscape) mutually exclusive Top Strip state machine:
 * - Priority 0: secure without inline autofill (collapsed to GONE by IMEKeyboard);
 *               secure WITH inline autofill temporarily expands ONLY the secure autofill strip
 *               (strictly hiding drawer, voice, AI polish, clipboard, and pinyin).
 * - Priority 1: Spacebar trackpad hint (`← 滑动移动光标 →`)
 * - Priority 2: Voice dictation / AI polish active bar
 * - Priority 3a: Expanded candidate panel header (full-width Preedit + `⌃`)
 * - Priority 3b: Composing candidates (horizontal scroll + optional 13dp Preedit + `⌄`)
 * - Priority 3c: Android 11+ Inline Autofill strip (Bitwarden / Google / system / OTP)
 * - Priority 4: Associations / English suggestions (`[⊞]` + horizontal scroll + optional `⌄`)
 * - Priority 5: Clipboard quick-paste capsule (`[⊞·]` + `[ 📋 ... × ]` + `[🎤]`)
 * - Priority 6: Minimal idle toolbar (`[⊞·]` + clean space + conditional `[✨]` + `[🎤]`)
 */
internal class TopStrip(
    private val keyboard: IMEKeyboard,
    private val ime: MypelessIME
) : FrameLayout(ime) {
    private enum class Slot {
        IDLE,
        CANDIDATES,
        EXPANDED_HEADER,
        INLINE_AUTOFILL,
        VOICE,
        TRACKPAD
    }

    // Slot 1: Trackpad hint
    private val trackpadView = keyboard.label("← 滑动移动光标 →").apply {
        textSize = 13f
        typeface = keyboard.mediumTypeface
        setTextColor(keyboard.secondaryInk)
        visibility = GONE
    }

    // Slot 2: Voice status bar
    private val voiceBackBtn = keyboard.label("← 键盘").apply {
        textSize = 13f
        typeface = keyboard.mediumTypeface
        setTextColor(keyboard.accentText)
        background = keyboard.flatRipple(radiusDp = 10, hInsetDp = 2f, vInsetDp = 4f)
        setPadding(keyboard.dp(8), 0, keyboard.dp(8), 0)
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound()
            ime.returnToTyping()
        }
    }
    private val voiceStatusLabel = keyboard.label("").apply {
        gravity = Gravity.CENTER_VERTICAL or Gravity.START
        textSize = 13f
        typeface = keyboard.mediumTypeface
        setSingleLine()
        ellipsize = TextUtils.TruncateAt.END
        compoundDrawablePadding = keyboard.dp(6)
        setPadding(keyboard.dp(6), 0, keyboard.dp(6), 0)
    }
    private val voiceActionBtn = keyboard.label("").apply {
        textSize = 12.5f
        typeface = keyboard.mediumTypeface
        setSingleLine()
        ellipsize = TextUtils.TruncateAt.END
        setPadding(keyboard.dp(10), 0, keyboard.dp(10), 0)
    }
    private val voiceBar = LinearLayout(ime).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        setPadding(keyboard.dp(6), 0, keyboard.dp(6), 0)
        visibility = GONE
        addView(voiceBackBtn, LinearLayout.LayoutParams(LayoutParams.WRAP_CONTENT, LayoutParams.MATCH_PARENT))
        addView(voiceStatusLabel, LinearLayout.LayoutParams(0, LayoutParams.MATCH_PARENT, 1f))
        addView(voiceActionBtn, LinearLayout.LayoutParams(LayoutParams.WRAP_CONTENT, LayoutParams.MATCH_PARENT))
    }

    // Slot 3a: Expanded candidate header (enlarged Preedit + right fixed 40x44dp `⌃`)
    private val expandedPreedit = keyboard.label("").apply {
        gravity = Gravity.CENTER_VERTICAL or Gravity.START
        textSize = 15f
        typeface = keyboard.mediumTypeface
        setTextColor(keyboard.ink)
        setSingleLine()
        ellipsize = TextUtils.TruncateAt.START
        setPadding(keyboard.dp(12), 0, keyboard.dp(8), 0)
    }
    private val collapseBtn = ImageView(ime).apply {
        scaleType = ImageView.ScaleType.CENTER
        contentDescription = "收起候选面板"
        background = keyboard.flatRipple(radiusDp = 8, hInsetDp = 2f, vInsetDp = 4f)
        setImageDrawable(ChevronVerticalDrawable(up = true, keyboard.secondaryInk, keyboard.dpf(1f)))
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound()
            ime.setCandidateExpanded(false)
        }
    }
    private val expandedHeader = LinearLayout(ime).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        visibility = GONE
        addView(expandedPreedit, LinearLayout.LayoutParams(0, LayoutParams.MATCH_PARENT, 1f))
        addView(View(ime).apply { setBackgroundColor(keyboard.hairlineColor) }, LinearLayout.LayoutParams(1, keyboard.dp(18)))
        addView(collapseBtn, LinearLayout.LayoutParams(keyboard.dp(40), LayoutParams.MATCH_PARENT))
    }

    // Slot 3b / 4: Horizontal scrolling CandidateBar
    val candidateBar = CandidateBar(keyboard, ime).apply { visibility = GONE }

    // Slot 3c: Android 11+ Inline Autofill strip (hardware-accelerated SurfaceView-safe container)
    private val inlineDrawerBtn = ImageView(ime).apply {
        scaleType = ImageView.ScaleType.CENTER
        contentDescription = "快捷功能与主机"
        background = keyboard.flatRipple(radiusDp = 10, hInsetDp = 0f, vInsetDp = 4f)
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound()
            ime.toggleDrawer()
        }
    }
    private val inlineStrip = LinearLayout(ime).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        setPadding(keyboard.dp(4), 0, keyboard.dp(4), 0)
    }
    private val inlineScroll = object : HorizontalScrollView(ime) {
        init {
            isHorizontalScrollBarEnabled = false
            overScrollMode = OVER_SCROLL_ALWAYS
            isFillViewport = false
            addView(inlineStrip, FrameLayout.LayoutParams(LayoutParams.WRAP_CONTENT, LayoutParams.MATCH_PARENT))
        }

        override fun onLayout(changed: Boolean, l: Int, t: Int, r: Int, b: Int) {
            super.onLayout(changed, l, t, r, b)
            updateInlineClipBounds()
        }

        override fun onScrollChanged(l: Int, t: Int, oldl: Int, oldt: Int) {
            super.onScrollChanged(l, t, oldl, oldt)
            updateInlineClipBounds()
        }

        fun updateInlineClipBounds() {
            if (Build.VERSION.SDK_INT < Build.VERSION_CODES.R) return
            val viewLeft = scrollX
            val viewRight = scrollX + width
            for (i in 0 until inlineStrip.childCount) {
                val child = inlineStrip.getChildAt(i)
                if (child is InlineContentView) {
                    val clipLeft = (viewLeft - child.left).coerceIn(0, child.width)
                    val clipRight = (viewRight - child.left).coerceIn(0, child.width)
                    child.clipBounds = when {
                        clipLeft <= 0 && clipRight >= child.width -> null
                        clipRight > clipLeft -> Rect(clipLeft, 0, clipRight, child.height)
                        else -> Rect(0, 0, 0, 0)
                    }
                }
            }
        }
    }
    private val inlineMicBtn = ImageView(ime).apply {
        scaleType = ImageView.ScaleType.CENTER
        contentDescription = "语音输入"
        setImageDrawable(MicDrawable(keyboard.micInk, keyboard.dpf(1f)))
        background = keyboard.flatRipple(
            fill = keyboard.micFill,
            radiusDp = 17,
            hInsetDp = 0f,
            vInsetDp = 5f
        )
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound()
            ime.triggerVoice()
        }
    }
    private val inlineAutofillBar = LinearLayout(ime).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        setPadding(keyboard.dp(6), 0, keyboard.dp(6), 0)
        visibility = GONE
        addView(inlineDrawerBtn, LinearLayout.LayoutParams(keyboard.dp(36), LayoutParams.MATCH_PARENT))
        addView(inlineScroll, LinearLayout.LayoutParams(0, LayoutParams.MATCH_PARENT, 1f))
        addView(inlineMicBtn, LinearLayout.LayoutParams(keyboard.dp(38), LayoutParams.MATCH_PARENT))
    }
    private var lastInlineViews: List<View> = emptyList()
    private var lastInlineDrawerColor: Int = Int.MIN_VALUE

    // Slot 5 / 6: Minimal Idle Toolbar + Optional Clipboard Quick-Paste Capsule
    private val drawerToggleBtn = ImageView(ime).apply {
        scaleType = ImageView.ScaleType.CENTER
        contentDescription = "快捷功能与主机"
        background = keyboard.flatRipple(radiusDp = 10, hInsetDp = 0f, vInsetDp = 4f)
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound()
            ime.toggleDrawer()
        }
    }

    private fun clipSegmentRipple(
        fill: Int,
        radiiDp: FloatArray,
        insetLeftDp: Float = 0f,
        insetTopDp: Float = 1f,
        insetRightDp: Float = 0f,
        insetBottomDp: Float = 1f
    ): Drawable {
        val radiiPx = FloatArray(8) { i -> keyboard.dpf(radiiDp[i]) }
        val content = GradientDrawable().apply {
            cornerRadii = radiiPx
            setColor(fill)
        }
        val mask = GradientDrawable().apply {
            cornerRadii = radiiPx
            setColor(Color.WHITE)
        }
        val ripple = RippleDrawable(ColorStateList.valueOf(keyboard.rippleNeutral), content, mask)
        return InsetDrawable(
            ripple,
            keyboard.dpf(insetLeftDp).roundToInt(),
            keyboard.dpf(insetTopDp).roundToInt(),
            keyboard.dpf(insetRightDp).roundToInt(),
            keyboard.dpf(insetBottomDp).roundToInt()
        )
    }

    private val clipTextView = keyboard.label("").apply {
        gravity = Gravity.CENTER_VERTICAL or Gravity.START
        textSize = 12.5f
        typeface = keyboard.mediumTypeface
        setTextColor(keyboard.ink)
        setSingleLine()
        ellipsize = TextUtils.TruncateAt.END
        background = clipSegmentRipple(
            fill = Color.TRANSPARENT,
            radiiDp = floatArrayOf(15f, 15f, 0f, 0f, 0f, 0f, 15f, 15f),
            insetLeftDp = 1f
        )
        setPadding(keyboard.dp(11), 0, keyboard.dp(6), 0)
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound(AudioManager.FX_KEYPRESS_STANDARD)
            ime.pasteQuickClipboard()
        }
    }
    private val clipLinkBtn = keyboard.label("仅粘链接").apply {
        gravity = Gravity.CENTER
        textSize = 12.5f
        typeface = keyboard.mediumTypeface
        setTextColor(keyboard.accentText)
        setSingleLine()
        contentDescription = "仅粘贴链接"
        compoundDrawablePadding = keyboard.dp(5)
        setCompoundDrawablesRelativeWithIntrinsicBounds(
            LinkGlyphDrawable(keyboard.accentText, keyboard.dpf(1f)),
            null,
            null,
            null
        )
        background = clipSegmentRipple(
            fill = keyboard.accentSoft,
            radiiDp = floatArrayOf(15f, 15f, 0f, 0f, 0f, 0f, 15f, 15f),
            insetLeftDp = 1f
        )
        setPadding(keyboard.dp(11), 0, keyboard.dp(10), 0)
        visibility = GONE
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound(AudioManager.FX_KEYPRESS_STANDARD)
            ime.pasteQuickClipboardLink()
        }
    }
    private val clipDivider1 = View(ime).apply {
        setBackgroundColor(keyboard.hairlineColor)
        visibility = GONE
    }
    private val clipOriginalBtn = keyboard.label("原文").apply {
        gravity = Gravity.CENTER
        textSize = 12.5f
        typeface = keyboard.mediumTypeface
        setTextColor(keyboard.secondaryInk)
        setSingleLine()
        contentDescription = "粘贴完整剪贴板原文"
        background = clipSegmentRipple(
            fill = Color.TRANSPARENT,
            radiiDp = FloatArray(8)
        )
        setPadding(keyboard.dp(10), 0, keyboard.dp(10), 0)
        visibility = GONE
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound(AudioManager.FX_KEYPRESS_STANDARD)
            ime.pasteQuickClipboard()
        }
    }
    private val clipDivider2 = View(ime).apply {
        setBackgroundColor(keyboard.hairlineColor)
        visibility = GONE
    }
    private val clipDismissBtn = ImageView(ime).apply {
        scaleType = ImageView.ScaleType.CENTER
        contentDescription = "忽略剪贴板提示"
        setImageDrawable(CloseXDrawable(keyboard.secondaryInk, keyboard.dpf(1f)))
        setPadding(0, 0, keyboard.dp(2), 0)
        background = clipSegmentRipple(
            fill = Color.TRANSPARENT,
            radiiDp = floatArrayOf(0f, 0f, 15f, 15f, 15f, 15f, 0f, 0f),
            insetRightDp = 1f
        )
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            ime.dismissQuickClipboard()
        }
    }
    private val clipCapsule = LinearLayout(ime).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        background = keyboard.cardDrawable(fill = keyboard.cardBg, border = keyboard.cardBorder, radiusDp = 16)
        clipToOutline = true
        visibility = GONE
        addView(clipTextView, LinearLayout.LayoutParams(0, LayoutParams.MATCH_PARENT, 1f))
        addView(clipLinkBtn, LinearLayout.LayoutParams(LayoutParams.WRAP_CONTENT, LayoutParams.MATCH_PARENT))
        addView(clipDivider1, LinearLayout.LayoutParams(1, keyboard.dp(16)))
        addView(clipOriginalBtn, LinearLayout.LayoutParams(LayoutParams.WRAP_CONTENT, LayoutParams.MATCH_PARENT))
        addView(clipDivider2, LinearLayout.LayoutParams(1, keyboard.dp(16)))
        addView(clipDismissBtn, LinearLayout.LayoutParams(keyboard.dp(30), LayoutParams.MATCH_PARENT))
    }

    private val centerSlot = FrameLayout(ime).apply {
        addView(
            clipCapsule,
            LayoutParams(LayoutParams.WRAP_CONTENT, keyboard.dp(32), Gravity.CENTER).apply {
                marginStart = keyboard.dp(6)
                marginEnd = keyboard.dp(6)
            }
        )
    }

    private val polishBtn = ImageView(ime).apply {
        scaleType = ImageView.ScaleType.CENTER
        contentDescription = "AI 润色"
        setImageDrawable(SparklesDrawable(keyboard.indigo, keyboard.dpf(1f)))
        background = keyboard.flatRipple(radiusDp = 10, hInsetDp = 0f, vInsetDp = 4f)
        visibility = GONE
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound()
            ime.triggerPolish()
        }
    }

    private val micBtn = ImageView(ime).apply {
        scaleType = ImageView.ScaleType.CENTER
        contentDescription = "语音输入"
        setImageDrawable(MicDrawable(keyboard.micInk, keyboard.dpf(1f)))
        background = keyboard.flatRipple(
            fill = keyboard.micFill,
            radiusDp = 17,
            hInsetDp = 0f,
            vInsetDp = 5f
        )
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound()
            ime.triggerVoice()
        }
    }

    private val idleBar = LinearLayout(ime).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        setPadding(keyboard.dp(6), 0, keyboard.dp(6), 0)
        addView(drawerToggleBtn, LinearLayout.LayoutParams(keyboard.dp(36), LayoutParams.MATCH_PARENT))
        addView(centerSlot, LinearLayout.LayoutParams(0, LayoutParams.MATCH_PARENT, 1f))
        addView(polishBtn, LinearLayout.LayoutParams(keyboard.dp(34), LayoutParams.MATCH_PARENT).apply {
            marginEnd = keyboard.dp(4)
        })
        addView(micBtn, LinearLayout.LayoutParams(keyboard.dp(38), LayoutParams.MATCH_PARENT))
    }

    private var activeSlot: Slot = Slot.IDLE
    private var lastDrawerVisualKey: String = ""

    private val bottomHairline = View(ime).apply {
        setBackgroundColor(keyboard.hairlineColor)
        isClickable = false
        isFocusable = false
    }

    init {
        setBackgroundColor(keyboard.deckBg)
        addView(idleBar, LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.MATCH_PARENT))
        addView(candidateBar, LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.MATCH_PARENT))
        addView(expandedHeader, LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.MATCH_PARENT))
        addView(inlineAutofillBar, LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.MATCH_PARENT))
        addView(voiceBar, LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.MATCH_PARENT))
        addView(trackpadView, LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.MATCH_PARENT))
        addView(bottomHairline, LayoutParams(LayoutParams.MATCH_PARENT, 1, Gravity.BOTTOM))
    }

    override fun onMeasure(widthMeasureSpec: Int, heightMeasureSpec: Int) {
        val resolvedHeight = IMELayoutSpec.resolveHeightMeasureSpec(
            desiredHeightPx = keyboard.topStripHeight,
            specMode = MeasureSpec.getMode(heightMeasureSpec),
            specSize = MeasureSpec.getSize(heightMeasureSpec),
            modeExactly = MeasureSpec.EXACTLY,
            modeAtMost = MeasureSpec.AT_MOST
        )
        super.onMeasure(widthMeasureSpec, MeasureSpec.makeMeasureSpec(resolvedHeight, MeasureSpec.EXACTLY))
        setMeasuredDimension(measuredWidth, resolvedHeight)
    }

    private fun switchSlot(next: Slot) {
        if (activeSlot == next) return
        activeSlot = next
        idleBar.visibility = if (next == Slot.IDLE) VISIBLE else GONE
        candidateBar.visibility = if (next == Slot.CANDIDATES) VISIBLE else GONE
        expandedHeader.visibility = if (next == Slot.EXPANDED_HEADER) VISIBLE else GONE
        inlineAutofillBar.visibility = if (next == Slot.INLINE_AUTOFILL) VISIBLE else GONE
        voiceBar.visibility = if (next == Slot.VOICE) VISIBLE else GONE
        trackpadView.visibility = if (next == Slot.TRACKPAD) VISIBLE else GONE

        // Never apply translucent alpha animation to InlineContentView (SurfaceView composition safety)
        if (next == Slot.INLINE_AUTOFILL) {
            inlineAutofillBar.animate().cancel()
            inlineAutofillBar.alpha = 1f
            inlineScroll.post { inlineScroll.updateInlineClipBounds() }
            return
        }

        val target = when (next) {
            Slot.IDLE -> idleBar
            Slot.CANDIDATES -> candidateBar
            Slot.EXPANDED_HEADER -> expandedHeader
            Slot.INLINE_AUTOFILL -> inlineAutofillBar
            Slot.VOICE -> voiceBar
            Slot.TRACKPAD -> trackpadView
        }
        target.animate().cancel()
        target.alpha = 0.25f
        target.animate().alpha(1f).setDuration(120L).start()
    }

    fun showInlineAutofill(views: List<View>, secure: Boolean, statusDotColor: Int) {
        // In secure password fields, strictly hide drawer and voice controls
        inlineDrawerBtn.visibility = if (secure) GONE else VISIBLE
        inlineMicBtn.visibility = if (secure) GONE else VISIBLE
        if (!secure && lastInlineDrawerColor != statusDotColor) {
            lastInlineDrawerColor = statusDotColor
            inlineDrawerBtn.setImageDrawable(GridDrawerDrawable(keyboard.secondaryInk, statusDotColor, keyboard.dpf(1f)))
        }

        val unchanged = views.size == lastInlineViews.size &&
            views.indices.all { views[it] === lastInlineViews[it] }
        if (!unchanged) {
            inlineStrip.removeAllViews()
            lastInlineViews = views.toList()
            val chipH = IMELayoutSpec.inlineChipHeightPx(keyboard.landscape, resources.displayMetrics.density)
            val gap = keyboard.dp(6)
            views.forEachIndexed { idx, view ->
                (view.parent as? ViewGroup)?.removeView(view)
                val lp = LinearLayout.LayoutParams(LayoutParams.WRAP_CONTENT, chipH).apply {
                    gravity = Gravity.CENTER_VERTICAL
                    if (idx > 0) marginStart = gap
                }
                inlineStrip.addView(view, lp)
            }
            inlineScroll.scrollTo(0, 0)
            inlineScroll.post { inlineScroll.updateInlineClipBounds() }
        }
        switchSlot(Slot.INLINE_AUTOFILL)
    }

    fun clearInlineAutofill() {
        if (lastInlineViews.isEmpty() && inlineStrip.childCount == 0) return
        lastInlineViews = emptyList()
        inlineStrip.removeAllViews()
        inlineScroll.scrollTo(0, 0)
    }

    fun showTrackpad() {
        switchSlot(Slot.TRACKPAD)
    }

    fun showVoice(statusText: String, dotColor: Int, listening: Boolean, hostTitle: String, onStop: () -> Unit, onHost: () -> Unit) {
        switchSlot(Slot.VOICE)
        voiceStatusLabel.text = statusText
        voiceStatusLabel.setTextColor(if (listening) keyboard.ink else keyboard.secondaryInk)
        voiceStatusLabel.setCompoundDrawables(keyboard.dotDrawable(dotColor, 7), null, null, null)
        if (listening) {
            voiceActionBtn.text = "停止"
            voiceActionBtn.setTextColor(keyboard.dangerOn)
            voiceActionBtn.background = keyboard.flatRipple(
                fill = keyboard.danger,
                radiusDp = 14,
                hInsetDp = 2f,
                vInsetDp = 6f,
                ripple = keyboard.rippleOnAccent
            )
            voiceActionBtn.setOnClickListener {
                voiceActionBtn.performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
                onStop()
            }
        } else {
            voiceActionBtn.text = hostTitle
            voiceActionBtn.setTextColor(keyboard.ink)
            voiceActionBtn.background = keyboard.flatRipple(
                fill = keyboard.cardBg,
                radiusDp = 14,
                hInsetDp = 2f,
                vInsetDp = 6f,
                border = keyboard.cardBorder
            )
            voiceActionBtn.setOnClickListener {
                voiceActionBtn.performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
                onHost()
            }
        }
    }

    fun showExpandedHeader(preedit: String) {
        switchSlot(Slot.EXPANDED_HEADER)
        expandedPreedit.text = preedit
    }

    fun showCandidates(
        items: List<Candidate>,
        composing: Boolean,
        previewText: String,
        barOnly: Boolean,
        showLeftDrawerBtn: Boolean,
        scrollResetKey: String,
        isEnglishMode: Boolean,
        allowExpand: Boolean
    ) {
        switchSlot(Slot.CANDIDATES)
        candidateBar.render(
            items = items,
            composing = composing,
            previewText = previewText,
            showPreeditRow = barOnly,
            showLeftDrawerBtn = showLeftDrawerBtn,
            scrollResetKey = scrollResetKey,
            isEnglishMode = isEnglishMode,
            allowExpand = allowExpand
        )
    }

    fun showIdle(
        drawerOpen: Boolean,
        statusDotColor: Int,
        clipLabel: String?,
        clipExtractedUrl: String? = null,
        canPolish: Boolean
    ) {
        switchSlot(Slot.IDLE)
        val drawerKey = "$drawerOpen:$statusDotColor"
        if (drawerKey != lastDrawerVisualKey) {
            lastDrawerVisualKey = drawerKey
            if (drawerOpen) {
                drawerToggleBtn.setImageDrawable(KeyboardReturnDrawable(keyboard.accentText, keyboard.dpf(1f)))
                drawerToggleBtn.contentDescription = "返回打字键盘"
            } else {
                drawerToggleBtn.setImageDrawable(GridDrawerDrawable(keyboard.secondaryInk, statusDotColor, keyboard.dpf(1f)))
                drawerToggleBtn.contentDescription = "快捷功能与主机"
            }
        }
        if (clipLabel != null && !drawerOpen) {
            val isDualLink = !clipExtractedUrl.isNullOrEmpty()
            clipTextView.visibility = if (isDualLink) GONE else VISIBLE
            clipLinkBtn.visibility = if (isDualLink) VISIBLE else GONE
            clipDivider1.visibility = if (isDualLink) VISIBLE else GONE
            clipOriginalBtn.visibility = if (isDualLink) VISIBLE else GONE
            clipDivider2.visibility = if (isDualLink) VISIBLE else GONE
            if (!isDualLink) {
                clipTextView.text = clipLabel
            }
            clipCapsule.visibility = VISIBLE
            polishBtn.visibility = GONE
        } else {
            clipCapsule.visibility = GONE
            val targetPolishVis = if (canPolish && !drawerOpen) VISIBLE else GONE
            if (polishBtn.visibility != targetPolishVis) {
                polishBtn.visibility = targetPolishVis
                if (targetPolishVis == VISIBLE) {
                    polishBtn.animate().cancel()
                    polishBtn.alpha = 0f
                    polishBtn.animate().alpha(1f).setDuration(150L).start()
                }
            }
        }
    }
}

internal class LinkGlyphDrawable(private val baseColor: Int, private val density: Float) :
    VectorGlyphDrawable((15 * density).roundToInt()) {
    private val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.STROKE
        strokeWidth = 1.55f * density
        strokeCap = Paint.Cap.ROUND
        strokeJoin = Paint.Join.ROUND
    }
    private val path = Path()
    private val arc = RectF()

    override fun draw(canvas: Canvas) {
        paint.color = baseColor
        paint.alpha = currentAlpha
        val cx = bounds.exactCenterX()
        val cy = bounds.exactCenterY()
        val d = density
        val r = 2.2f * d

        canvas.save()
        canvas.rotate(-45f, cx, cy)

        // Left link loop (open on right)
        path.reset()
        path.moveTo(cx - 1.4f * d, cy - r)
        path.lineTo(cx - 3.6f * d, cy - r)
        arc.set(cx - 3.6f * d - r, cy - r, cx - 3.6f * d + r, cy + r)
        path.arcTo(arc, -90f, -180f, false)
        path.lineTo(cx - 1.4f * d, cy + r)
        canvas.drawPath(path, paint)

        // Right link loop (open on left)
        path.reset()
        path.moveTo(cx + 1.4f * d, cy - r)
        path.lineTo(cx + 3.6f * d, cy - r)
        arc.set(cx + 3.6f * d - r, cy - r, cx + 3.6f * d + r, cy + r)
        path.arcTo(arc, -90f, 180f, false)
        path.lineTo(cx + 1.4f * d, cy + r)
        canvas.drawPath(path, paint)

        // Center connector bar
        canvas.drawLine(cx - 2.3f * d, cy, cx + 2.3f * d, cy, paint)

        canvas.restore()
    }
}
