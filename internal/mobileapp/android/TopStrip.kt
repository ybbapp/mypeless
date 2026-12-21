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
 * - Priority 2b: Drawer open top bar (`[⌃]` + `[💻 <主机名> · 在线 ●]` + `[⚙]`)
 * - Priority 3a: Expanded candidate panel header (full-width Preedit + `⌃`)
 * - Priority 3b: Composing candidates (horizontal scroll + optional 13dp Preedit + `⌄`)
 * - Priority 3c: Android 11+ Inline Autofill strip (Bitwarden / Google / system / OTP)
 * - Priority 4: Associations / English suggestions (`[⊞]` + horizontal scroll + optional `⌄`)
 * - Priority 5: Clipboard quick-paste capsule (`[◯·]` + `[ 🔗 仅粘链接 | 原文 | × ]` + `[🎙]`)
 * - Priority 6: Airy floating idle toolbar (`[◯·]` + clean space + `[ 🎙 语音输入 ]` + conditional `[✨]`)
 */
internal class TopStrip(
    private val keyboard: IMEKeyboard,
    private val ime: MypelessIME
) : FrameLayout(ime) {
    private enum class Slot {
        IDLE,
        DRAWER,
        CANDIDATES,
        EXPANDED_HEADER,
        INLINE_AUTOFILL,
        VOICE,
        TRACKPAD
    }

    private val pillHeightPx = keyboard.dp(if (keyboard.landscape) 30 else 34)
    private val pillRadiusDp = if (keyboard.landscape) 15 else 17

    private fun floatingCircleBg(fill: Int = keyboard.cardBg, border: Int = keyboard.cardBorder): Drawable =
        keyboard.flatRipple(
            fill = fill,
            radiusDp = pillRadiusDp,
            hInsetDp = 0f,
            vInsetDp = 0f,
            border = border
        )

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

    // Slot 2b: Drawer top bar ([⌃] + [💻 <主机名> · 在线 ●] + [⚙])
    private val drawerBackBtn = ImageView(ime).apply {
        scaleType = ImageView.ScaleType.CENTER
        contentDescription = "返回键盘"
        setImageDrawable(ChevronVerticalDrawable(up = true, keyboard.ink, keyboard.dpf(1f)))
        background = floatingCircleBg()
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound()
            ime.returnToTyping()
        }
    }
    private val drawerHostIcon = ImageView(ime).apply {
        scaleType = ImageView.ScaleType.CENTER
        setImageDrawable(LaptopGlyphDrawable(keyboard.secondaryInk, keyboard.dpf(1f)))
    }
    private val drawerHostLabel = keyboard.label("").apply {
        gravity = Gravity.CENTER_VERTICAL or Gravity.START
        textSize = if (keyboard.landscape) 12f else 12.5f
        typeface = keyboard.mediumTypeface
        setTextColor(keyboard.ink)
        setSingleLine()
        ellipsize = TextUtils.TruncateAt.END
    }
    private val drawerHostDot = View(ime)
    private val drawerHostPill = LinearLayout(ime).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        contentDescription = "切换算力电脑"
        background = floatingCircleBg()
        setPadding(keyboard.dp(11), 0, keyboard.dp(11), 0)
        addView(drawerHostIcon, LinearLayout.LayoutParams(keyboard.dp(16), keyboard.dp(16)).apply {
            marginEnd = keyboard.dp(6)
        })
        addView(drawerHostLabel, LinearLayout.LayoutParams(LayoutParams.WRAP_CONTENT, LayoutParams.WRAP_CONTENT, 1f))
        addView(drawerHostDot, LinearLayout.LayoutParams(keyboard.dp(7), keyboard.dp(7)).apply {
            marginStart = keyboard.dp(6)
        })
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound()
            ime.toggleDrawerHostPicker()
        }
    }
    private val drawerCenterSlot = FrameLayout(ime).apply {
        addView(
            drawerHostPill,
            LayoutParams(LayoutParams.WRAP_CONTENT, pillHeightPx, Gravity.CENTER).apply {
                marginStart = keyboard.dp(8)
                marginEnd = keyboard.dp(8)
            }
        )
    }
    private val drawerSettingsBtn = ImageView(ime).apply {
        scaleType = ImageView.ScaleType.CENTER
        contentDescription = "键盘设置"
        setImageDrawable(SettingsGearDrawable(keyboard.ink, keyboard.dpf(1f)))
        background = floatingCircleBg()
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound()
            ime.openMainAppSettings()
        }
    }
    private val drawerBar = LinearLayout(ime).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        setPadding(keyboard.dp(8), 0, keyboard.dp(8), 0)
        visibility = GONE
        addView(drawerBackBtn, LinearLayout.LayoutParams(pillHeightPx, pillHeightPx))
        addView(drawerCenterSlot, LinearLayout.LayoutParams(0, LayoutParams.MATCH_PARENT, 1f))
        addView(drawerSettingsBtn, LinearLayout.LayoutParams(pillHeightPx, pillHeightPx))
    }
    private var lastDrawerPillActive = false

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
        background = floatingCircleBg()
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
        background = floatingCircleBg()
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound()
            ime.triggerVoice()
        }
    }
    private val inlineAutofillBar = LinearLayout(ime).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        setPadding(keyboard.dp(8), 0, keyboard.dp(8), 0)
        visibility = GONE
        addView(inlineDrawerBtn, LinearLayout.LayoutParams(pillHeightPx, pillHeightPx))
        addView(inlineScroll, LinearLayout.LayoutParams(0, LayoutParams.MATCH_PARENT, 1f))
        addView(inlineMicBtn, LinearLayout.LayoutParams(pillHeightPx, pillHeightPx))
    }
    private var lastInlineViews: List<View> = emptyList()
    private var lastInlineDrawerColor: Int = Int.MIN_VALUE

    // Slot 5 / 6: Airy Floating Idle Toolbar + Optional Clipboard Quick-Paste Capsule
    private val drawerToggleBtn = ImageView(ime).apply {
        scaleType = ImageView.ScaleType.CENTER
        contentDescription = "快捷功能与主机"
        background = floatingCircleBg()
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
            radiiDp = floatArrayOf(16f, 16f, 0f, 0f, 0f, 0f, 16f, 16f),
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
            radiiDp = floatArrayOf(16f, 16f, 0f, 0f, 0f, 0f, 16f, 16f),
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
            radiiDp = floatArrayOf(0f, 0f, 16f, 16f, 16f, 16f, 0f, 0f),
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
        background = keyboard.cardDrawable(fill = keyboard.cardBg, border = keyboard.cardBorder, radiusDp = pillRadiusDp)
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
            LayoutParams(LayoutParams.WRAP_CONTENT, pillHeightPx, Gravity.CENTER).apply {
                marginStart = keyboard.dp(6)
                marginEnd = keyboard.dp(6)
            }
        )
    }

    // Floating `🎙 语音输入` capsule — smoothly collapses into a compact circle when clipboard is visible
    private val voiceMicIcon = ImageView(ime).apply {
        scaleType = ImageView.ScaleType.CENTER
        setImageDrawable(MicDrawable(keyboard.secondaryInk, keyboard.dpf(1f)))
    }
    private val voicePillLabel = keyboard.label("语音输入").apply {
        textSize = if (keyboard.landscape) 12f else 13f
        typeface = keyboard.mediumTypeface
        setTextColor(keyboard.secondaryInk)
        setSingleLine()
    }
    private val voicePillBtn = LinearLayout(ime).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER
        contentDescription = "语音输入"
        background = floatingCircleBg()
        setPadding(keyboard.dp(11), 0, keyboard.dp(13), 0)
        addView(voiceMicIcon, LinearLayout.LayoutParams(keyboard.dp(18), keyboard.dp(18)))
        addView(voicePillLabel, LinearLayout.LayoutParams(LayoutParams.WRAP_CONTENT, LayoutParams.WRAP_CONTENT).apply {
            marginStart = keyboard.dp(5)
        })
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound()
            ime.triggerVoice()
        }
    }
    private var voiceCompactMode = false

    private val polishBtn = ImageView(ime).apply {
        scaleType = ImageView.ScaleType.CENTER
        contentDescription = "AI 润色"
        setImageDrawable(SparklesDrawable(keyboard.indigo, keyboard.dpf(1f)))
        background = floatingCircleBg()
        visibility = GONE
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound()
            ime.triggerPolish()
        }
    }

    private val idleBar = LinearLayout(ime).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        setPadding(keyboard.dp(8), 0, keyboard.dp(8), 0)
        addView(drawerToggleBtn, LinearLayout.LayoutParams(pillHeightPx, pillHeightPx))
        addView(centerSlot, LinearLayout.LayoutParams(0, LayoutParams.MATCH_PARENT, 1f))
        addView(voicePillBtn, LinearLayout.LayoutParams(LayoutParams.WRAP_CONTENT, pillHeightPx))
        addView(polishBtn, LinearLayout.LayoutParams(pillHeightPx, pillHeightPx).apply {
            marginStart = keyboard.dp(6)
        })
    }

    private var activeSlot: Slot = Slot.IDLE
    private var lastDrawerDotColor: Int = Int.MIN_VALUE

    private val bottomHairline = View(ime).apply {
        setBackgroundColor(keyboard.hairlineColor)
        isClickable = false
        isFocusable = false
        visibility = GONE
    }

    init {
        setBackgroundColor(keyboard.deckBg)
        addView(idleBar, LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.MATCH_PARENT))
        addView(drawerBar, LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.MATCH_PARENT))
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
        drawerBar.visibility = if (next == Slot.DRAWER) VISIBLE else GONE
        candidateBar.visibility = if (next == Slot.CANDIDATES) VISIBLE else GONE
        expandedHeader.visibility = if (next == Slot.EXPANDED_HEADER) VISIBLE else GONE
        inlineAutofillBar.visibility = if (next == Slot.INLINE_AUTOFILL) VISIBLE else GONE
        voiceBar.visibility = if (next == Slot.VOICE) VISIBLE else GONE
        trackpadView.visibility = if (next == Slot.TRACKPAD) VISIBLE else GONE
        bottomHairline.visibility = when (next) {
            Slot.CANDIDATES, Slot.EXPANDED_HEADER, Slot.VOICE -> VISIBLE
            else -> GONE
        }

        // Never apply translucent alpha animation to InlineContentView (SurfaceView composition safety)
        if (next == Slot.INLINE_AUTOFILL) {
            inlineAutofillBar.animate().cancel()
            inlineAutofillBar.alpha = 1f
            inlineScroll.post { inlineScroll.updateInlineClipBounds() }
            return
        }

        val target = when (next) {
            Slot.IDLE -> idleBar
            Slot.DRAWER -> drawerBar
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
            inlineDrawerBtn.setImageDrawable(
                GridDrawerDrawable(keyboard.micInk, statusDotColor, keyboard.dpf(1f))
            )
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

    fun showDrawer(hostLabel: String, statusDotColor: Int, hostPickerActive: Boolean) {
        switchSlot(Slot.DRAWER)
        drawerHostLabel.text = hostLabel
        drawerHostDot.background = keyboard.dotDrawable(statusDotColor, 7)
        if (hostPickerActive != lastDrawerPillActive) {
            lastDrawerPillActive = hostPickerActive
            drawerHostPill.background = if (hostPickerActive) {
                floatingCircleBg(fill = keyboard.accentSoft, border = keyboard.accent)
            } else {
                floatingCircleBg()
            }
            drawerHostLabel.setTextColor(if (hostPickerActive) keyboard.accentText else keyboard.ink)
            drawerHostIcon.setImageDrawable(
                LaptopGlyphDrawable(if (hostPickerActive) keyboard.accentText else keyboard.secondaryInk, keyboard.dpf(1f))
            )
        }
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

    private fun setVoiceCompact(compact: Boolean) {
        if (voiceCompactMode == compact) return
        voiceCompactMode = compact
        voicePillLabel.visibility = if (compact) GONE else VISIBLE
        val lp = voicePillBtn.layoutParams as? LinearLayout.LayoutParams ?: return
        if (compact) {
            lp.width = pillHeightPx
            voicePillBtn.setPadding(0, 0, 0, 0)
            voiceMicIcon.setImageDrawable(MicDrawable(keyboard.micInk, keyboard.dpf(1f)))
        } else {
            lp.width = LayoutParams.WRAP_CONTENT
            voicePillBtn.setPadding(keyboard.dp(11), 0, keyboard.dp(13), 0)
            voiceMicIcon.setImageDrawable(MicDrawable(keyboard.secondaryInk, keyboard.dpf(1f)))
        }
        voicePillBtn.layoutParams = lp
    }

    fun showIdle(
        statusDotColor: Int,
        clipLabel: String?,
        clipExtractedUrl: String? = null,
        canPolish: Boolean
    ) {
        switchSlot(Slot.IDLE)
        if (statusDotColor != lastDrawerDotColor) {
            lastDrawerDotColor = statusDotColor
            drawerToggleBtn.setImageDrawable(
                GridDrawerDrawable(keyboard.micInk, statusDotColor, keyboard.dpf(1f))
            )
        }
        if (clipLabel != null) {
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
            setVoiceCompact(true)
            polishBtn.visibility = GONE
        } else {
            clipCapsule.visibility = GONE
            setVoiceCompact(false)
            val targetPolishVis = if (canPolish) VISIBLE else GONE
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

internal class LaptopGlyphDrawable(private val baseColor: Int, private val density: Float, sizeDp: Int = 16) :
    VectorGlyphDrawable((sizeDp * density).roundToInt()) {
    private val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.STROKE
        strokeWidth = 1.55f * density
        strokeCap = Paint.Cap.ROUND
        strokeJoin = Paint.Join.ROUND
    }
    private val rect = RectF()

    override fun draw(canvas: Canvas) {
        paint.color = baseColor
        paint.alpha = currentAlpha
        val cx = bounds.exactCenterX()
        val cy = bounds.exactCenterY()
        val s = minOf(bounds.width(), bounds.height()) / 16f
        rect.set(cx - 5.6f * s, cy - 4.4f * s, cx + 5.6f * s, cy + 2.8f * s)
        canvas.drawRoundRect(rect, 1.3f * s, 1.3f * s, paint)
        canvas.drawLine(cx - 7.0f * s, cy + 5.0f * s, cx + 7.0f * s, cy + 5.0f * s, paint)
    }
}

internal class SettingsGearDrawable(private val baseColor: Int, private val density: Float) :
    VectorGlyphDrawable((18 * density).roundToInt()) {
    private val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.STROKE
        strokeWidth = 1.55f * density
        strokeCap = Paint.Cap.ROUND
    }
    private val fill = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.FILL
    }

    override fun draw(canvas: Canvas) {
        paint.color = baseColor
        paint.alpha = currentAlpha
        fill.color = baseColor
        fill.alpha = currentAlpha
        val cx = bounds.exactCenterX()
        val cy = bounds.exactCenterY()
        val d = density
        // Clean modern 2-slider settings icon (aligned with screenshot 2 right button)
        val y1 = cy - 3.2f * d
        val y2 = cy + 3.2f * d
        canvas.drawLine(cx - 6.5f * d, y1, cx + 6.5f * d, y1, paint)
        canvas.drawLine(cx - 6.5f * d, y2, cx + 6.5f * d, y2, paint)
        canvas.drawCircle(cx - 2.3f * d, y1, 2.0f * d, fill)
        canvas.drawCircle(cx + 2.3f * d, y2, 2.0f * d, fill)
    }
}
