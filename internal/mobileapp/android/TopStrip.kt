package dev.mygo

import android.animation.ValueAnimator
import android.graphics.LinearGradient
import android.graphics.Shader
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
 * Single 48dp default (44dp compact / 38dp landscape) mutually exclusive Top Strip state machine:
 * - Priority 0: secure without inline autofill (collapsed to GONE by IMEKeyboard);
 *               secure WITH inline autofill temporarily expands ONLY the secure autofill strip
 *               (strictly hiding drawer, voice, AI polish, clipboard, and pinyin).
 * - Priority 1: Spacebar trackpad hint (`← 滑动移动光标 →`)
 * - Priority 2: Voice dictation / AI polish active bar
 * - Priority 2b: Drawer open top bar (`[⌃]` + `[💻 <主机名> · 在线 ● ▾]` + `[⚙]`)
 * - Priority 3a: Expanded candidate panel header (full-width Preedit + `⌃`)
 * - Priority 3b: Composing candidates (horizontal scroll + optional 13dp Preedit + `⌄`)
 * - Priority 3c: Android 11+ Inline Autofill strip (Bitwarden / Google / system / OTP)
 * - Priority 4: Associations / English suggestions (`[M~]` + horizontal scroll + optional `⌄`)
 * - Priority 5: Clipboard quick-paste capsule (`[M~·]` + `[ 🔗 仅粘链接 | 原文 | × ]` + Mint `[⫼]`)
 * - Priority 6: Precision Slate × Mint Wave idle toolbar (`[M~·]` + clean space + Mint `[⫼ 语音输入]` + Indigo `[✦]`)
 */
internal class TopStrip(
    private val keyboard: IMEKeyboard,
    private val ime: IMEKeyboardHost
) : FrameLayout(ime.hostContext) {
    var onCancelTextPolish: (() -> Unit)? = null
    var onPolishWithStyle: ((style: String) -> Unit)? = null
    var onRepolishWithStyle: ((style: String) -> Unit)? = null

    var embeddedMode: Boolean = false
        set(value) {
            if (field == value) return
            field = value
            if (value) polishPickerOpen = false
            drawerDotBound = false
            inlineDrawerDotBound = false
            drawerTitleLabel.visibility = if (value) VISIBLE else GONE
            drawerHostPill.visibility = if (value) GONE else VISIBLE
            drawerSettingsBtn.visibility = if (value) INVISIBLE else VISIBLE
            drawerSettingsBtn.isEnabled = !value
            drawerSettingsBtn.importantForAccessibility = if (value) {
                IMPORTANT_FOR_ACCESSIBILITY_NO
            } else {
                IMPORTANT_FOR_ACCESSIBILITY_AUTO
            }
        }

    private enum class Slot {
        IDLE,
        POLISH_PICKER,
        TEXT_POLISHING,
        REVERT_BAR,
        DRAWER,
        CANDIDATES,
        EXPANDED_HEADER,
        INLINE_AUTOFILL,
        VOICE,
        TRACKPAD
    }

    private val squircleSizePx = keyboard.dp(IMELayoutSpec.squircleSizeDp(keyboard.landscape))
    private val squircleRadiusDp = IMELayoutSpec.squircleRadiusDp(keyboard.landscape)
    private val capsuleRadiusDp = IMELayoutSpec.TOP_STRIP_CAPSULE_RADIUS_DP

    private fun squircleBg(
        fill: Int = keyboard.cardBg,
        border: Int = keyboard.cardBorder,
        borderWidthDp: Float = 0.5f
    ): Drawable = keyboard.flatRipple(
        fill = fill,
        radiusDp = squircleRadiusDp,
        hInsetDp = 0f,
        vInsetDp = 0f,
        border = border,
        borderWidthDp = borderWidthDp
    )

    private fun capsuleBg(
        fill: Int = keyboard.cardBg,
        border: Int = keyboard.cardBorder,
        borderWidthDp: Float = 0.5f
    ): Drawable = keyboard.flatRipple(
        fill = fill,
        radiusDp = capsuleRadiusDp,
        hInsetDp = 0f,
        vInsetDp = 0f,
        border = border,
        borderWidthDp = borderWidthDp
    )

    private fun brandMarkDrawable(statusDotColor: Int?): MypelessBrandMarkDrawable =
        MypelessBrandMarkDrawable(
            primaryColor = keyboard.brandPrimary,
            secondaryColor = keyboard.brandSecondary,
            waveColor = keyboard.brandWave,
            statusDotColor = statusDotColor,
            ringColor = keyboard.cardBg,
            density = keyboard.dpf(1f),
            sizeDp = if (keyboard.landscape) 20 else 22
        )

    // Slot 1: Trackpad hint
    private val trackpadView = keyboard.label("← 滑动移动光标 →").apply {
        textSize = 13f
        typeface = keyboard.mediumTypeface
        setTextColor(keyboard.secondaryInk)
        visibility = GONE
    }

    // Slot 2: Unified Desktop-Capsule Voice status bar
    private val voiceCancelBtn = ImageView(context).apply {
        scaleType = ImageView.ScaleType.CENTER
        contentDescription = "取消语音返回键盘"
        setImageDrawable(CloseXDrawable(keyboard.secondaryInk, keyboard.dpf(1f)))
        background = squircleBg()
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound()
            ime.cancelVoiceAndReturn()
        }
    }
    private val voiceStageDot = View(context)
    private val voiceStatusLabel = keyboard.label("").apply {
        gravity = Gravity.CENTER_VERTICAL or Gravity.START
        textSize = if (keyboard.landscape) 12f else 12.5f
        typeface = keyboard.mediumTypeface
        setSingleLine()
        ellipsize = TextUtils.TruncateAt.END
    }
    private val voiceTimerLabel = keyboard.label("").apply {
        gravity = Gravity.CENTER_VERTICAL or Gravity.START
        textSize = if (keyboard.landscape) 11f else 11.5f
        typeface = keyboard.mediumTypeface
        setTextColor(keyboard.secondaryInk)
        setSingleLine()
        fontFeatureSettings = "tnum"
        visibility = GONE
    }
    private val voiceCenterGroup = LinearLayout(context).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        setPadding(keyboard.dp(8), 0, keyboard.dp(6), 0)
        addView(voiceStageDot, LinearLayout.LayoutParams(keyboard.dp(7), keyboard.dp(7)).apply {
            marginEnd = keyboard.dp(6)
        })
        addView(voiceStatusLabel, LinearLayout.LayoutParams(LayoutParams.WRAP_CONTENT, LayoutParams.WRAP_CONTENT, 1f).apply {
            width = 0
        })
        addView(voiceTimerLabel, LinearLayout.LayoutParams(LayoutParams.WRAP_CONTENT, LayoutParams.WRAP_CONTENT).apply {
            marginStart = keyboard.dp(6)
        })
    }
    private val voiceActionBtn = keyboard.label("").apply {
        textSize = if (keyboard.landscape) 11.5f else 12.5f
        typeface = keyboard.mediumTypeface
        setSingleLine()
        ellipsize = TextUtils.TruncateAt.END
        setPadding(keyboard.dp(11), 0, keyboard.dp(11), 0)
    }
    private val voiceBar = LinearLayout(context).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        setPadding(keyboard.dp(8), 0, keyboard.dp(8), 0)
        visibility = GONE
        addView(voiceCancelBtn, LinearLayout.LayoutParams(squircleSizePx, squircleSizePx))
        addView(voiceCenterGroup, LinearLayout.LayoutParams(0, LayoutParams.MATCH_PARENT, 1f))
        addView(voiceActionBtn, LinearLayout.LayoutParams(LayoutParams.WRAP_CONTENT, squircleSizePx))
    }
    private var lastVoiceActionStyle: Int = -1
    private var lastVoiceDotColor: Int = Int.MIN_VALUE

    // Slot 2b: Drawer top bar ([⌃] + [💻 <主机名> · 在线 ● ▾] + [⚙])
    private val drawerBackBtn = ImageView(context).apply {
        scaleType = ImageView.ScaleType.CENTER
        contentDescription = "返回键盘"
        setImageDrawable(ChevronVerticalDrawable(up = true, keyboard.ink, keyboard.dpf(1f)))
        background = squircleBg()
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound()
            ime.returnToTyping()
        }
    }
    private val drawerHostIcon = ImageView(context).apply {
        scaleType = ImageView.ScaleType.CENTER
        setImageDrawable(MypelessHostDrawable(keyboard.secondaryInk, keyboard.dpf(1f)))
    }
    private val drawerHostLabel = keyboard.label("").apply {
        gravity = Gravity.CENTER_VERTICAL or Gravity.START
        textSize = if (keyboard.landscape) 12f else 12.5f
        typeface = keyboard.mediumTypeface
        setTextColor(keyboard.ink)
        setSingleLine()
        ellipsize = TextUtils.TruncateAt.END
    }
    private val drawerHostDot = View(context)
    private val drawerHostChevron = ImageView(context).apply {
        scaleType = ImageView.ScaleType.CENTER
        setImageDrawable(ChevronSmallDrawable(up = false, keyboard.secondaryInk, keyboard.dpf(1f)))
    }
    private val drawerHostPill = LinearLayout(context).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        contentDescription = "切换算力电脑"
        background = capsuleBg()
        setPadding(keyboard.dp(11), 0, keyboard.dp(10), 0)
        addView(drawerHostIcon, LinearLayout.LayoutParams(keyboard.dp(16), keyboard.dp(16)).apply {
            marginEnd = keyboard.dp(6)
        })
        addView(drawerHostLabel, LinearLayout.LayoutParams(LayoutParams.WRAP_CONTENT, LayoutParams.WRAP_CONTENT, 1f))
        addView(drawerHostDot, LinearLayout.LayoutParams(keyboard.dp(7), keyboard.dp(7)).apply {
            marginStart = keyboard.dp(6)
        })
        addView(drawerHostChevron, LinearLayout.LayoutParams(keyboard.dp(12), keyboard.dp(12)).apply {
            marginStart = keyboard.dp(5)
        })
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound()
            ime.toggleDrawerHostPicker()
        }
    }
    private val drawerTitleLabel = keyboard.label("键盘工具").apply {
        gravity = Gravity.CENTER
        textSize = if (keyboard.landscape) 12.5f else 13f
        typeface = keyboard.mediumTypeface
        setTextColor(keyboard.ink)
        setSingleLine()
        ellipsize = TextUtils.TruncateAt.END
        visibility = GONE
    }
    private val drawerCenterSlot = FrameLayout(context).apply {
        addView(
            drawerHostPill,
            LayoutParams(LayoutParams.WRAP_CONTENT, squircleSizePx, Gravity.CENTER).apply {
                marginStart = keyboard.dp(8)
                marginEnd = keyboard.dp(8)
            }
        )
        addView(
            drawerTitleLabel,
            LayoutParams(LayoutParams.WRAP_CONTENT, LayoutParams.WRAP_CONTENT, Gravity.CENTER).apply {
                marginStart = keyboard.dp(8)
                marginEnd = keyboard.dp(8)
            }
        )
    }
    private val drawerSettingsBtn = ImageView(context).apply {
        scaleType = ImageView.ScaleType.CENTER
        contentDescription = "键盘设置"
        setImageDrawable(MypelessSettingsDrawable(keyboard.ink, keyboard.dpf(1f)))
        background = squircleBg()
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound()
            ime.openMainAppSettings()
        }
    }
    private val drawerBar = LinearLayout(context).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        setPadding(keyboard.dp(8), 0, keyboard.dp(8), 0)
        visibility = GONE
        addView(drawerBackBtn, LinearLayout.LayoutParams(squircleSizePx, squircleSizePx))
        addView(drawerCenterSlot, LinearLayout.LayoutParams(0, LayoutParams.MATCH_PARENT, 1f))
        addView(drawerSettingsBtn, LinearLayout.LayoutParams(squircleSizePx, squircleSizePx))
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
    private val collapseBtn = ImageView(context).apply {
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
    private val expandedHeader = LinearLayout(context).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        visibility = GONE
        addView(expandedPreedit, LinearLayout.LayoutParams(0, LayoutParams.MATCH_PARENT, 1f))
        addView(View(context).apply { setBackgroundColor(keyboard.hairlineColor) }, LinearLayout.LayoutParams(1, keyboard.dp(18)))
        addView(collapseBtn, LinearLayout.LayoutParams(keyboard.dp(44), LayoutParams.MATCH_PARENT))
    }

    // Slot 3b / 4: Horizontal scrolling CandidateBar + persistent circular quick-voice button in association & English suggestion modes
    val candidateBar = CandidateBar(keyboard, ime)
    private val quickVoiceCircleDp = if (keyboard.landscape) 32 else 34
    private val quickVoiceCirclePx = keyboard.dp(quickVoiceCircleDp)
    private val candidateQuickVoiceDivider = View(context).apply {
        setBackgroundColor(keyboard.hairlineColor)
        visibility = GONE
    }
    private val candidateQuickVoiceBtn = ImageView(context).apply {
        scaleType = ImageView.ScaleType.CENTER
        isClickable = false
        isFocusable = false
        setImageDrawable(WaveformPulseDrawable(keyboard.voiceMintIcon, keyboard.dpf(1f)))
        background = keyboard.cardDrawable(
            fill = keyboard.voiceMintBg,
            border = keyboard.voiceMintBorder,
            radiusDp = quickVoiceCircleDp / 2,
            borderWidthDp = 0.5f
        )
    }
    private val candidateQuickVoiceHost = FrameLayout(context).apply {
        contentDescription = "语音输入"
        background = keyboard.flatRipple(
            fill = Color.TRANSPARENT,
            radiusDp = quickVoiceCircleDp / 2,
            hInsetDp = 4f,
            vInsetDp = 4f
        )
        addView(
            candidateQuickVoiceBtn,
            LayoutParams(quickVoiceCirclePx, quickVoiceCirclePx, Gravity.CENTER)
        )
        visibility = GONE
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound()
            ime.triggerVoice()
        }
    }
    private val candidateSlotRow = LinearLayout(context).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        visibility = GONE
        addView(candidateBar, LinearLayout.LayoutParams(0, LayoutParams.MATCH_PARENT, 1f))
        addView(candidateQuickVoiceDivider, LinearLayout.LayoutParams(1, keyboard.dp(18)))
        addView(candidateQuickVoiceHost, LinearLayout.LayoutParams(quickVoiceCirclePx + keyboard.dp(12), LayoutParams.MATCH_PARENT))
    }

    // Slot 3c: Android 11+ Inline Autofill strip (hardware-accelerated SurfaceView-safe container)
    private val inlineDrawerBtn = ImageView(context).apply {
        scaleType = ImageView.ScaleType.CENTER
        contentDescription = "快捷功能与主机"
        background = squircleBg()
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound()
            ime.toggleDrawer()
        }
    }
    private val inlineStrip = LinearLayout(context).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        setPadding(keyboard.dp(4), 0, keyboard.dp(4), 0)
    }
    private val inlineScroll = object : HorizontalScrollView(context) {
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
    private val inlineMicBtn = ImageView(context).apply {
        scaleType = ImageView.ScaleType.CENTER
        contentDescription = "语音输入"
        setImageDrawable(WaveformPulseDrawable(keyboard.voiceMintIcon, keyboard.dpf(1f)))
        background = squircleBg(fill = keyboard.voiceMintBg, border = keyboard.voiceMintBorder, borderWidthDp = 0.5f)
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound()
            ime.triggerVoice()
        }
    }
    private val inlineAutofillBar = LinearLayout(context).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        setPadding(keyboard.dp(8), 0, keyboard.dp(8), 0)
        visibility = GONE
        addView(inlineDrawerBtn, LinearLayout.LayoutParams(squircleSizePx, squircleSizePx))
        addView(inlineScroll, LinearLayout.LayoutParams(0, LayoutParams.MATCH_PARENT, 1f))
        addView(inlineMicBtn, LinearLayout.LayoutParams(squircleSizePx, squircleSizePx))
    }
    private var lastInlineViews: List<View> = emptyList()
    private var lastInlineDrawerColor: Int? = null
    private var inlineDrawerDotBound = false

    // Slot 5 / 6: Precision Slate × Mint Wave Idle Toolbar + Optional Clipboard Quick-Paste Capsule
    private val drawerToggleBtn = ImageView(context).apply {
        scaleType = ImageView.ScaleType.CENTER
        contentDescription = "快捷功能与主机"
        background = squircleBg()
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

    private var clipModeSynced = false

    private val clipTextView = keyboard.label("").apply {
        gravity = Gravity.CENTER_VERTICAL or Gravity.START
        textSize = 12.5f
        typeface = keyboard.mediumTypeface
        setTextColor(keyboard.ink)
        setSingleLine()
        ellipsize = TextUtils.TruncateAt.END
        background = clipSegmentRipple(
            fill = Color.TRANSPARENT,
            radiiDp = floatArrayOf(10f, 10f, 0f, 0f, 0f, 0f, 10f, 10f),
            insetLeftDp = 1f
        )
        setPadding(keyboard.dp(11), 0, keyboard.dp(6), 0)
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound(AudioManager.FX_KEYPRESS_STANDARD)
            if (clipModeSynced) ime.pasteSyncedClipboard() else ime.pasteQuickClipboard()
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
            radiiDp = floatArrayOf(10f, 10f, 0f, 0f, 0f, 0f, 10f, 10f),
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
    private val clipDivider1 = View(context).apply {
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
    private val clipDivider2 = View(context).apply {
        setBackgroundColor(keyboard.hairlineColor)
        visibility = GONE
    }
    private val clipDismissBtn = ImageView(context).apply {
        scaleType = ImageView.ScaleType.CENTER
        contentDescription = "忽略剪贴板提示"
        setImageDrawable(CloseXDrawable(keyboard.secondaryInk, keyboard.dpf(1f)))
        setPadding(0, 0, keyboard.dp(2), 0)
        background = clipSegmentRipple(
            fill = Color.TRANSPARENT,
            radiiDp = floatArrayOf(0f, 0f, 10f, 10f, 10f, 10f, 0f, 0f),
            insetRightDp = 1f
        )
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            if (clipModeSynced) ime.dismissSyncedClipboard() else ime.dismissQuickClipboard()
        }
    }
    private val clipCapsule = LinearLayout(context).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        background = keyboard.cardDrawable(
            fill = keyboard.cardBg,
            border = keyboard.cardBorder,
            radiusDp = capsuleRadiusDp,
            borderWidthDp = 0.5f
        )
        clipToOutline = true
        visibility = GONE
        addView(clipTextView, LinearLayout.LayoutParams(0, LayoutParams.MATCH_PARENT, 1f))
        addView(clipLinkBtn, LinearLayout.LayoutParams(LayoutParams.WRAP_CONTENT, LayoutParams.MATCH_PARENT))
        addView(clipDivider1, LinearLayout.LayoutParams(1, keyboard.dp(16)))
        addView(clipOriginalBtn, LinearLayout.LayoutParams(LayoutParams.WRAP_CONTENT, LayoutParams.MATCH_PARENT))
        addView(clipDivider2, LinearLayout.LayoutParams(1, keyboard.dp(16)))
        addView(clipDismissBtn, LinearLayout.LayoutParams(keyboard.dp(30), LayoutParams.MATCH_PARENT))
    }

    private var currentRevertStyle = PolishStyle.NATURAL
    private var currentRevertSameText = false
    private var polishPickerOpen = false

    private fun polishRow() = LinearLayout(context).apply {
        gravity = Gravity.CENTER_VERTICAL
        setPadding(keyboard.dp(8), 0, keyboard.dp(8), 0)
        visibility = GONE
    }

    private fun rowParams(width: Int = 0, gap: Int = 6) =
        LinearLayout.LayoutParams(width, squircleSizePx, if (width == 0) 1f else 0f).apply {
            marginStart = keyboard.dp(gap)
        }

    private fun View.onTap(action: () -> Unit) {
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound()
            action()
        }
    }

    private fun closeButton(description: String, action: () -> Unit) = ImageView(context).apply {
        scaleType = ImageView.ScaleType.CENTER
        contentDescription = description
        setImageDrawable(CloseXDrawable(keyboard.secondaryInk, keyboard.dpf(1f)))
        background = squircleBg()
        onTap(action)
    }

    private fun spark() = ImageView(context).apply {
        scaleType = ImageView.ScaleType.CENTER
        setImageDrawable(MypelessSparkDrawable(keyboard.indigoInk, keyboard.dpf(1f), 16))
    }

    private fun TextView.highlight(active: Boolean) {
        isSelected = active
        typeface = if (active) keyboard.mediumTypeface else android.graphics.Typeface.DEFAULT
        setTextColor(if (active) keyboard.indigoInk else keyboard.ink)
        background = keyboard.flatRipple(
            fill = if (active) keyboard.segmentedSelectedBg else Color.TRANSPARENT,
            radiusDp = 8.5f, hInsetDp = 0f, vInsetDp = 0f,
            border = if (active) keyboard.indigoBorder else Color.TRANSPARENT,
            borderWidthDp = 0.5f
        )
    }

    private val revertStyleButtons = mutableMapOf<String, TextView>()

    private fun styleTrack(picker: Boolean) = LinearLayout(context).apply {
        val pad = keyboard.dp(3)
        setPadding(pad, pad, pad, pad)
        background = GradientDrawable().apply {
            cornerRadius = keyboard.dpf(capsuleRadiusDp.toFloat())
            setColor(keyboard.segmentedTrackBg)
        }
        if (picker) addView(spark(), LinearLayout.LayoutParams(keyboard.dp(22), LayoutParams.MATCH_PARENT))
        for (style in PolishStyle.VALID_STYLES) {
            if (!picker && style == PolishStyle.NATURAL) continue
            val label = polishStyleLabel(style)
            val button = keyboard.label(label).apply {
                textSize = 12f
                setSingleLine()
                contentDescription = label + "润色"
                highlight(style == PolishStyle.NATURAL)
                onTap {
                    if (embeddedMode) return@onTap
                    if (picker) {
                        polishPickerOpen = false
                        onPolishWithStyle?.invoke(style) ?: ime.triggerPolish()
                    } else if (style != currentRevertStyle) {
                        onRepolishWithStyle?.invoke(style)
                    }
                }
            }
            if (!picker) revertStyleButtons[style] = button
            val weight = polishSegmentWeight(style)
            addView(button, LinearLayout.LayoutParams(0, LayoutParams.MATCH_PARENT, weight).apply {
                if (childCount > 0) marginStart = pad
            })
        }
    }

    private val revertRawBtn = keyboard.label("原稿").apply {
        textSize = 12f
        typeface = keyboard.mediumTypeface
        setSingleLine()
        setPadding(keyboard.dp(9), 0, keyboard.dp(9), 0)
        compoundDrawablePadding = keyboard.dp(3)
        onTap {
            if (currentRevertSameText) ime.dismissVoiceRevertOffer() else ime.revertPolishedToRaw()
        }
    }

    private val revertActionBar = polishRow().apply {
        addView(revertRawBtn, rowParams(LayoutParams.WRAP_CONTENT, 0))
        addView(styleTrack(picker = false), rowParams())
        addView(closeButton("关闭微调条") { ime.dismissVoiceRevertOffer() }, rowParams(squircleSizePx))
    }

    private val centerSlot = FrameLayout(context).apply {
        addView(
            clipCapsule,
            LayoutParams(LayoutParams.WRAP_CONTENT, squircleSizePx, Gravity.CENTER).apply {
                marginStart = keyboard.dp(6)
                marginEnd = keyboard.dp(6)
            }
        )
    }

    // Mypeless Mint Wave `语音输入` capsule — smoothly collapses into a Mint Squircle when clipboard is visible or on narrow screens
    private val voiceWaveIcon = ImageView(context).apply {
        scaleType = ImageView.ScaleType.CENTER
        setImageDrawable(WaveformPulseDrawable(keyboard.voiceMintIcon, keyboard.dpf(1f)))
    }
    private val voicePillLabel = keyboard.label("语音输入").apply {
        textSize = if (keyboard.landscape) 12f else 13f
        typeface = keyboard.mediumTypeface
        setTextColor(keyboard.voiceMintText)
        setSingleLine()
    }
    private val voicePillBtn = LinearLayout(context).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER
        contentDescription = "语音输入"
        background = capsuleBg(fill = keyboard.voiceMintBg, border = keyboard.voiceMintBorder, borderWidthDp = 0.5f)
        setPadding(keyboard.dp(11), 0, keyboard.dp(12), 0)
        addView(voiceWaveIcon, LinearLayout.LayoutParams(keyboard.dp(18), keyboard.dp(18)))
        addView(voicePillLabel, LinearLayout.LayoutParams(LayoutParams.WRAP_CONTENT, LayoutParams.WRAP_CONTENT).apply {
            marginStart = keyboard.dp(6)
        })
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound()
            ime.triggerVoice()
        }
    }
    private var voiceCompactMode = false

    private val polishBtn = ImageView(context).apply {
        scaleType = ImageView.ScaleType.CENTER
        contentDescription = "AI 润色"
        setImageDrawable(MypelessSparkDrawable(keyboard.indigoInk, keyboard.dpf(1f)))
        background = squircleBg(fill = keyboard.indigoBg, border = keyboard.indigoBorder, borderWidthDp = 0.5f)
        visibility = GONE
        setOnClickListener {
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            keyboard.playKeySound()
            polishPickerOpen = false
            val cb = onPolishWithStyle
            if (cb != null) cb(PolishStyle.NATURAL) else ime.triggerPolish()
        }
        setOnLongClickListener {
            if (embeddedMode) return@setOnLongClickListener false
            performHapticFeedback(HapticFeedbackConstants.LONG_PRESS)
            polishPickerOpen = true
            switchSlot(Slot.POLISH_PICKER)
            true
        }
    }

    private val polishPickerBar = polishRow().apply {
        addView(styleTrack(picker = true), rowParams(gap = 0))
        addView(closeButton("关闭润色方向选择") {
            polishPickerOpen = false
            ime.refreshTopStrip()
        }, rowParams(squircleSizePx))
    }

    private val polishCaption = keyboard.label("").apply {
        gravity = Gravity.CENTER_VERTICAL
        setSingleLine()
        ellipsize = TextUtils.TruncateAt.START
        textSize = 13f
        setTextColor(keyboard.indigoInk)
    }

    private inner class InlinePolishShimmerBackground : LinearLayout(this@TopStrip.context) {
        private val star = spark()
        private val sweep = Paint(Paint.ANTI_ALIAS_FLAG).apply {
            val tint = keyboard.indigoInk and 0x00FFFFFF
            shader = LinearGradient(-squircleSizePx * 2f, 0f, squircleSizePx * 2f, 0f,
                intArrayOf(tint, tint or 0x19000000, tint), null, Shader.TileMode.CLAMP)
        }
        private val outline = Path()
        private val radius = keyboard.dpf(capsuleRadiusDp.toFloat())
        private val animator = ValueAnimator.ofFloat(0f, 1f).apply {
            duration = 1400L
            repeatCount = ValueAnimator.INFINITE
            interpolator = android.view.animation.LinearInterpolator()
            addUpdateListener {
                val pulse = 1f - kotlin.math.abs(2f * it.animatedFraction - 1f)
                star.alpha = 0.72f + pulse * 0.28f
                star.scaleX = 0.94f + pulse * 0.1f
                star.scaleY = star.scaleX
                invalidate()
            }
        }

        init {
            setWillNotDraw(false)
            background = GradientDrawable().apply {
                cornerRadius = radius
                setColor(keyboard.indigoBg)
                setStroke(keyboard.dpf(0.5f).roundToInt().coerceAtLeast(1), keyboard.indigoBorder)
            }
            setPadding(0, 0, keyboard.dp(12), 0)
            addView(star, LinearLayout.LayoutParams(keyboard.dp(34), LayoutParams.MATCH_PARENT))
            addView(polishCaption, LinearLayout.LayoutParams(0, LayoutParams.MATCH_PARENT, 1f))
        }

        override fun onVisibilityAggregated(isVisible: Boolean) {
            super.onVisibilityAggregated(isVisible)
            if (isVisible && isAttachedToWindow && isShown && ValueAnimator.areAnimatorsEnabled()) {
                if (!animator.isStarted) animator.start()
            } else stopSweep()
        }

        private fun stopSweep() {
            animator.cancel()
            star.alpha = 1f
            star.scaleX = 1f
            star.scaleY = 1f
            invalidate()
        }

        override fun onDetachedFromWindow() {
            stopSweep()
            super.onDetachedFromWindow()
        }

        override fun onSizeChanged(w: Int, h: Int, oldw: Int, oldh: Int) {
            super.onSizeChanged(w, h, oldw, oldh)
            outline.reset()
            outline.addRoundRect(0f, 0f, w.toFloat(), h.toFloat(), radius, radius, Path.Direction.CW)
        }

        override fun onDraw(canvas: Canvas) {
            super.onDraw(canvas)
            if (!animator.isRunning) return
            canvas.save()
            canvas.clipPath(outline)
            val extent = squircleSizePx * 2f
            canvas.translate((width + 2 * extent) * animator.animatedFraction - extent, 0f)
            canvas.drawPaint(sweep)
            canvas.restore()
        }
    }

    private val textPolishingBar = polishRow().apply {
        addView(InlinePolishShimmerBackground(), rowParams(gap = 0))
        addView(closeButton("取消润色") { onCancelTextPolish?.invoke() }, rowParams(squircleSizePx))
    }

    fun showTextPolishing(statusText: String, previewText: String = "") {
        polishCaption.text = previewText.takeLast(128).ifBlank { statusText }
        switchSlot(Slot.TEXT_POLISHING)
    }

    private val idleBar = LinearLayout(context).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        setPadding(keyboard.dp(8), 0, keyboard.dp(8), 0)
        addView(drawerToggleBtn, LinearLayout.LayoutParams(squircleSizePx, squircleSizePx))
        addView(centerSlot, LinearLayout.LayoutParams(0, LayoutParams.MATCH_PARENT, 1f))
        addView(voicePillBtn, LinearLayout.LayoutParams(LayoutParams.WRAP_CONTENT, squircleSizePx))
        addView(polishBtn, LinearLayout.LayoutParams(squircleSizePx, squircleSizePx).apply {
            marginStart = keyboard.dp(6)
        })
    }

    private var activeSlot: Slot = Slot.IDLE
    private var lastDrawerDotColor: Int? = null
    private var drawerDotBound = false

    private val bottomHairline = View(context).apply {
        setBackgroundColor(keyboard.hairlineColor)
        isClickable = false
        isFocusable = false
        visibility = GONE
    }

    init {
        setBackgroundColor(Color.TRANSPARENT)
        setPadding(0, keyboard.topStripTopPad, 0, 0)
        addView(idleBar, LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.MATCH_PARENT))
        addView(textPolishingBar, LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.MATCH_PARENT))
        addView(revertActionBar, LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.MATCH_PARENT))
        addView(polishPickerBar, LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.MATCH_PARENT))
        addView(drawerBar, LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.MATCH_PARENT))
        addView(candidateSlotRow, LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.MATCH_PARENT))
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

    private fun slotView(slot: Slot): View = when (slot) {
        Slot.TEXT_POLISHING -> textPolishingBar
        Slot.REVERT_BAR -> revertActionBar
        Slot.IDLE -> idleBar
        Slot.POLISH_PICKER -> polishPickerBar
        Slot.DRAWER -> drawerBar
        Slot.CANDIDATES -> candidateSlotRow
        Slot.EXPANDED_HEADER -> expandedHeader
        Slot.INLINE_AUTOFILL -> inlineAutofillBar
        Slot.VOICE -> voiceBar
        Slot.TRACKPAD -> trackpadView
    }

    private fun switchSlot(next: Slot) {
        if (next != Slot.POLISH_PICKER) {
            polishPickerOpen = false
        }
        if (activeSlot == next) {
            val target = slotView(next)
            if (target.visibility != VISIBLE || target.alpha < 0.99f) {
                target.animate().cancel()
                target.visibility = VISIBLE
                target.alpha = 1f
            }
            return
        }
        slotView(activeSlot).animate().cancel()
        slotView(activeSlot).visibility = GONE
        activeSlot = next
        slotView(next).visibility = VISIBLE
        bottomHairline.visibility = when (next) {
            Slot.CANDIDATES, Slot.EXPANDED_HEADER, Slot.VOICE -> VISIBLE
            else -> GONE
        }

        // Never apply translucent alpha animation to InlineContentView (SurfaceView composition safety)
        // or to CANDIDATES / EXPANDED_HEADER so continuous typing stays 100% flicker-free.
        if (next == Slot.INLINE_AUTOFILL || next == Slot.CANDIDATES || next == Slot.EXPANDED_HEADER) {
            val target = slotView(next)
            target.animate().cancel()
            target.alpha = 1f
            if (next == Slot.INLINE_AUTOFILL) {
                inlineScroll.post { inlineScroll.updateInlineClipBounds() }
            }
            return
        }

        val target = slotView(next)
        target.animate().cancel()
        target.alpha = 0.25f
        target.animate().alpha(1f).setDuration(120L).start()
    }

    fun showInlineAutofill(views: List<View>, secure: Boolean, statusDotColor: Int) {
        // In secure password fields, strictly hide drawer and voice controls
        inlineDrawerBtn.visibility = if (secure) GONE else VISIBLE
        inlineMicBtn.visibility = if (secure) GONE else VISIBLE
        val dotColor = if (embeddedMode) null else statusDotColor
        if (!secure && (!inlineDrawerDotBound || lastInlineDrawerColor != dotColor)) {
            inlineDrawerDotBound = true
            lastInlineDrawerColor = dotColor
            inlineDrawerBtn.setImageDrawable(brandMarkDrawable(dotColor))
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
        if (embeddedMode) {
            drawerHostPill.visibility = GONE
            drawerTitleLabel.text = hostLabel.ifEmpty { "键盘工具" }
            drawerTitleLabel.visibility = VISIBLE
            drawerSettingsBtn.visibility = INVISIBLE
            drawerSettingsBtn.isEnabled = false
            drawerSettingsBtn.importantForAccessibility = IMPORTANT_FOR_ACCESSIBILITY_NO
            return
        }
        drawerTitleLabel.visibility = GONE
        drawerHostPill.visibility = VISIBLE
        drawerSettingsBtn.visibility = VISIBLE
        drawerSettingsBtn.isEnabled = true
        drawerSettingsBtn.importantForAccessibility = IMPORTANT_FOR_ACCESSIBILITY_AUTO
        drawerHostLabel.text = hostLabel
        drawerHostDot.background = keyboard.dotDrawable(statusDotColor, 7)
        if (hostPickerActive != lastDrawerPillActive) {
            lastDrawerPillActive = hostPickerActive
            drawerHostPill.background = if (hostPickerActive) {
                capsuleBg(fill = keyboard.indigoBg, border = keyboard.indigo, borderWidthDp = 0.75f)
            } else {
                capsuleBg()
            }
            drawerHostLabel.setTextColor(if (hostPickerActive) keyboard.indigoInk else keyboard.ink)
            drawerHostIcon.setImageDrawable(
                MypelessHostDrawable(if (hostPickerActive) keyboard.indigoInk else keyboard.secondaryInk, keyboard.dpf(1f))
            )
            drawerHostChevron.setImageDrawable(
                ChevronSmallDrawable(
                    up = hostPickerActive,
                    baseColor = if (hostPickerActive) keyboard.indigoInk else keyboard.secondaryInk,
                    density = keyboard.dpf(1f)
                )
            )
        }
    }

    fun showVoice(
        phase: VoicePhase,
        statusText: String,
        dotColor: Int,
        elapsedText: String,
        canSkipPolish: Boolean,
        hostTitle: String,
        onStop: () -> Unit,
        onSkipPolish: () -> Unit,
        onHost: () -> Unit
    ) {
        switchSlot(Slot.VOICE)
        if (lastVoiceDotColor != dotColor) {
            lastVoiceDotColor = dotColor
            voiceStageDot.background = keyboard.dotDrawable(dotColor, 7)
        }
        voiceStatusLabel.text = statusText
        voiceStatusLabel.setTextColor(
            when (phase) {
                VoicePhase.POLISHING -> keyboard.indigoInk
                VoicePhase.LISTENING, VoicePhase.TRANSCRIBING, VoicePhase.RECOVERY -> keyboard.ink
                else -> keyboard.secondaryInk
            }
        )
        if (elapsedText.isNotEmpty()) {
            voiceTimerLabel.text = elapsedText
            if (voiceTimerLabel.visibility != VISIBLE) voiceTimerLabel.visibility = VISIBLE
        } else if (voiceTimerLabel.visibility != GONE) {
            voiceTimerLabel.visibility = GONE
        }

        val actionStyle = when {
            phase == VoicePhase.LISTENING -> 1
            phase == VoicePhase.POLISHING && canSkipPolish -> 2
            else -> 3
        }
        when (actionStyle) {
            1 -> {
                voiceActionBtn.text = "停止"
                voiceActionBtn.contentDescription = "停止录音"
                if (lastVoiceActionStyle != 1) {
                    lastVoiceActionStyle = 1
                    voiceActionBtn.setTextColor(keyboard.dangerOn)
                    voiceActionBtn.background = capsuleBg(
                        fill = keyboard.danger,
                        border = Color.TRANSPARENT,
                        borderWidthDp = 0f
                    )
                }
                voiceActionBtn.setOnClickListener {
                    voiceActionBtn.performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
                    onStop()
                }
            }
            2 -> {
                voiceActionBtn.text = "跳过润色"
                voiceActionBtn.contentDescription = "跳过润色并直接上屏"
                if (lastVoiceActionStyle != 2) {
                    lastVoiceActionStyle = 2
                    voiceActionBtn.setTextColor(keyboard.indigoInk)
                    voiceActionBtn.background = capsuleBg(
                        fill = keyboard.indigoBg,
                        border = keyboard.indigoBorder,
                        borderWidthDp = 0.75f
                    )
                }
                voiceActionBtn.setOnClickListener {
                    voiceActionBtn.performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
                    onSkipPolish()
                }
            }
            else -> {
                voiceActionBtn.text = hostTitle
                voiceActionBtn.contentDescription = "切换算力电脑"
                if (lastVoiceActionStyle != 3) {
                    lastVoiceActionStyle = 3
                    voiceActionBtn.setTextColor(keyboard.ink)
                    voiceActionBtn.background = capsuleBg(
                        fill = keyboard.cardBg,
                        border = keyboard.cardBorder,
                        borderWidthDp = 0.5f
                    )
                }
                voiceActionBtn.setOnClickListener {
                    voiceActionBtn.performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
                    onHost()
                }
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
        allowExpand: Boolean,
        isStale: Boolean = false
    ) {
        switchSlot(Slot.CANDIDATES)
        // Pin compact circular voice button on the right in association & English suggestion modes
        // without affecting Pinyin composing's expand/collapse chevron.
        val showQuickVoice = !composing
        val qvVis = if (showQuickVoice) VISIBLE else GONE
        if (candidateQuickVoiceDivider.visibility != qvVis) candidateQuickVoiceDivider.visibility = qvVis
        if (candidateQuickVoiceHost.visibility != qvVis) candidateQuickVoiceHost.visibility = qvVis
        candidateBar.render(
            items = items,
            composing = composing,
            previewText = previewText,
            showPreeditRow = barOnly,
            showLeftDrawerBtn = showLeftDrawerBtn,
            scrollResetKey = scrollResetKey,
            isEnglishMode = isEnglishMode,
            allowExpand = if (composing) allowExpand else false,
            isStale = isStale
        )
    }

    private fun setVoiceCompact(compact: Boolean) {
        if (voiceCompactMode == compact) return
        voiceCompactMode = compact
        voicePillLabel.visibility = if (compact) GONE else VISIBLE
        val lp = voicePillBtn.layoutParams as? LinearLayout.LayoutParams ?: return
        if (compact) {
            lp.width = squircleSizePx
            voicePillBtn.setPadding(0, 0, 0, 0)
            voicePillBtn.background = squircleBg(
                fill = keyboard.voiceMintBg,
                border = keyboard.voiceMintBorder,
                borderWidthDp = 0.5f
            )
        } else {
            lp.width = LayoutParams.WRAP_CONTENT
            voicePillBtn.setPadding(keyboard.dp(11), 0, keyboard.dp(12), 0)
            voicePillBtn.background = capsuleBg(
                fill = keyboard.voiceMintBg,
                border = keyboard.voiceMintBorder,
                borderWidthDp = 0.5f
            )
        }
        voicePillBtn.layoutParams = lp
    }

    fun showIdle(
        statusDotColor: Int,
        clipLabel: String?,
        clipExtractedUrl: String? = null,
        syncedClipLabel: String? = null,
        canPolish: Boolean,
        revertLabel: String? = null,
        revertStyle: String = "",
        revertSameText: Boolean = false
    ) {
        if (polishPickerOpen && !embeddedMode && canPolish && revertLabel == null &&
            syncedClipLabel == null && clipLabel == null
        ) {
            switchSlot(Slot.POLISH_PICKER)
            return
        }
        if (!embeddedMode && revertLabel != null) {
            currentRevertSameText = revertSameText
            revertRawBtn.apply {
                text = if (revertSameText) "✓ 已最优" else "原稿"
                setTextColor(if (revertSameText) keyboard.secondaryInk else keyboard.ink)
                background = if (revertSameText) capsuleBg(keyboard.segmentedTrackBg, Color.TRANSPARENT) else capsuleBg()
                contentDescription = if (revertSameText) "润色结果与原文相同，轻点关闭" else revertLabel
                val undo = if (revertSameText) null else UndoArrowDrawable(keyboard.ink, keyboard.dpf(1f))
                setCompoundDrawablesRelativeWithIntrinsicBounds(undo, null, null, null)
            }
            currentRevertStyle = PolishStyle.normalize(revertStyle)
            for ((style, button) in revertStyleButtons) button.highlight(style == currentRevertStyle)
            switchSlot(Slot.REVERT_BAR)
            return
        }
        switchSlot(Slot.IDLE)
        val dotColor = if (embeddedMode) null else statusDotColor
        if (!drawerDotBound || dotColor != lastDrawerDotColor) {
            drawerDotBound = true
            lastDrawerDotColor = dotColor
            drawerToggleBtn.setImageDrawable(brandMarkDrawable(dotColor))
        }
        val narrowScreen = resources.configuration.screenWidthDp in 1..329
        if (syncedClipLabel != null) {
            clipModeSynced = true
            clipTextView.visibility = VISIBLE
            clipLinkBtn.visibility = GONE
            clipDivider1.visibility = GONE
            clipOriginalBtn.visibility = GONE
            clipDivider2.visibility = VISIBLE
            clipTextView.text = syncedClipLabel
            clipTextView.contentDescription = "粘贴来自电脑的同步剪贴板：$syncedClipLabel"
            clipDismissBtn.contentDescription = "关闭同步剪贴板提示"
            clipCapsule.visibility = VISIBLE
            setVoiceCompact(true)
            polishBtn.visibility = GONE
        } else if (clipLabel != null) {
            clipModeSynced = false
            val isDualLink = !clipExtractedUrl.isNullOrEmpty()
            clipTextView.visibility = if (isDualLink) GONE else VISIBLE
            clipLinkBtn.visibility = if (isDualLink) VISIBLE else GONE
            clipDivider1.visibility = if (isDualLink) VISIBLE else GONE
            clipOriginalBtn.visibility = if (isDualLink) VISIBLE else GONE
            clipDivider2.visibility = if (isDualLink) VISIBLE else GONE
            clipTextView.contentDescription = null
            clipDismissBtn.contentDescription = "忽略剪贴板提示"
            if (!isDualLink) {
                clipTextView.text = clipLabel
            }
            clipCapsule.visibility = VISIBLE
            setVoiceCompact(true)
            polishBtn.visibility = GONE
        } else {
            clipModeSynced = false
            clipCapsule.visibility = GONE
            setVoiceCompact(narrowScreen)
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

internal fun polishStyleLabel(style: String): String = when (style) {
    PolishStyle.CONCISE -> "精简"
    PolishStyle.STRUCTURED -> "结构化"
    PolishStyle.RICH -> "丰富"
    else -> "自然"
}

internal fun polishSegmentWeight(style: String): Float =
    if (style == PolishStyle.STRUCTURED) 1.28f else 1f
