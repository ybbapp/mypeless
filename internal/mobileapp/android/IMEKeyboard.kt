package dev.mygo

import android.animation.ValueAnimator
import android.content.Context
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
import android.graphics.drawable.RippleDrawable
import android.media.AudioManager
import android.os.Build
import android.os.SystemClock
import android.text.TextUtils
import android.util.TypedValue
import android.view.Gravity
import android.view.HapticFeedbackConstants
import android.view.MotionEvent
import android.view.View
import android.view.animation.DecelerateInterpolator
import android.view.inputmethod.EditorInfo
import android.view.inputmethod.InputMethodManager
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.TextView
import kotlin.math.abs
import kotlin.math.hypot
import kotlin.math.roundToInt
import kotlin.math.sqrt

internal enum class KeyboardPage(val rows: List<String>) {
    LETTERS(listOf("qwertyuiop", "asdfghjkl", "zxcvbnm")),
    NUMBERS(listOf("1234567890", "-/:;()@&\"'", ".,?!#%+")),
    SYMBOLS(listOf("[]{}<>^*_~", "，。？！、；：“”￥", "|=\\$€…·")),
    NUMPAD(emptyList())
}

internal enum class BodyMode {
    TYPING,
    CANDIDATE_GRID,
    DRAWER,
    VOICE
}

internal class IMEKeyboard(private val ime: MypelessIME) : FrameLayout(ime) {
    val dark = resources.configuration.uiMode and Configuration.UI_MODE_NIGHT_MASK == Configuration.UI_MODE_NIGHT_YES
    val landscape = resources.configuration.orientation == Configuration.ORIENTATION_LANDSCAPE

    // Unified v2 color palette aligned with iOS Neon design
    val canvasBg = Color.parseColor(if (dark) "#161920" else "#E6EBF2")
    val deckBg = Color.parseColor(if (dark) "#1D212A" else "#EEF2F7")
    val cardBg = Color.parseColor(if (dark) "#252A35" else "#FFFFFF")
    val cardBorder = Color.parseColor(if (dark) "#1EFFFFFF" else "#16101828")
    val hairlineColor = Color.parseColor(if (dark) "#1AFFFFFF" else "#18101828")
    val ink = Color.parseColor(if (dark) "#F2F4F8" else "#161B26")
    val secondaryInk = Color.parseColor(if (dark) "#99A2B3" else "#5E687B")
    val normalFace = Color.parseColor(if (dark) "#363B46" else "#FFFFFF")
    val normalPressed = Color.parseColor(if (dark) "#484F5E" else "#E5EBF4")
    val normalLip = Color.parseColor(if (dark) "#0E1016" else "#B8C2D1")
    val popupFace = Color.parseColor(if (dark) "#424857" else "#FFFFFF")
    val popupBorder = Color.parseColor(if (dark) "#2EFFFFFF" else "#20101828")
    val specialFace = Color.parseColor(if (dark) "#262A34" else "#D0D8E5")
    val specialPressed = Color.parseColor(if (dark) "#353B49" else "#BFC9D9")
    val specialLip = Color.parseColor(if (dark) "#0E1016" else "#B0BCCA")
    val accent = Color.parseColor(if (dark) "#6E9EFF" else "#3163E0")
    val accentPressed = Color.parseColor(if (dark) "#88B0FF" else "#2553C7")
    val accentLip = Color.parseColor(if (dark) "#4A79D8" else "#1E46AD")
    val accentOn = Color.parseColor(if (dark) "#0D1629" else "#FFFFFF")
    val accentText = Color.parseColor(if (dark) "#8AB4FF" else "#2455D1")
    val accentSoft = Color.parseColor(if (dark) "#266E9EFF" else "#183163E0")
    val indigo = Color.parseColor(if (dark) "#818CF8" else "#4F46E5")
    val micFill = Color.parseColor(if (dark) "#2634D399" else "#1E059669")
    val micInk = Color.parseColor(if (dark) "#34D399" else "#059669")
    val danger = Color.parseColor(if (dark) "#F87171" else "#DC2626")
    val dangerPressed = Color.parseColor(if (dark) "#FCA5A5" else "#B91C1C")
    val dangerLip = Color.parseColor(if (dark) "#C54848" else "#991B1B")
    val dangerOn = Color.parseColor(if (dark) "#220909" else "#FFFFFF")
    val statusOnline = Color.parseColor(if (dark) "#34D399" else "#059669")
    val statusScanning = Color.parseColor(if (dark) "#FBBF24" else "#D97706")
    val statusOffline = Color.parseColor(if (dark) "#64748B" else "#94A3B8")
    val rippleNeutral = Color.parseColor(if (dark) "#26FFFFFF" else "#1C101828")
    val rippleOnAccent = Color.parseColor(if (dark) "#22000000" else "#2EFFFFFF")
    val mediumTypeface: Typeface = Typeface.create("sans-serif-medium", Typeface.NORMAL)

    // Locked v2 dimensions: Portrait 44 + 222 = 266dp; Landscape 38 + 170 = 208dp
    private val density = resources.displayMetrics.density
    val topStripHeight = IMELayoutSpec.topStripHeightPx(landscape, density)
    val unitHeight = IMELayoutSpec.dpToPx(IMELayoutSpec.keyRowDp(landscape), density)
    val bodyBottomPad = IMELayoutSpec.dpToPx(IMELayoutSpec.bodyBottomPadDp(landscape), density)
    val bodyHeight = IMELayoutSpec.bodyHeightPx(landscape, density)
    var secureCollapsed: Boolean = false
        private set
    val currentHeightPx: Int
        get() = IMELayoutSpec.totalHeightPx(landscape, secureCollapsed, density)

    private val audioManager: AudioManager? = ime.getSystemService(Context.AUDIO_SERVICE) as? AudioManager

    private val rootColumn = LinearLayout(ime).apply {
        orientation = LinearLayout.VERTICAL
        layoutDirection = View.LAYOUT_DIRECTION_LTR
    }
    val topStrip = TopStrip(this, ime)
    private val bodyHost = FrameLayout(ime)
    internal val surface = KeyboardSurface(this, ime)
    val candidateGrid = CandidateGridPanel(this, ime)
    val drawerPanel = LinearLayout(ime).apply {
        orientation = LinearLayout.VERTICAL
        setBackgroundColor(canvasBg)
        setPadding(dp(8), dp(6), dp(8), dp(6))
        visibility = GONE
    }
    val voicePanel = LinearLayout(ime).apply {
        orientation = LinearLayout.VERTICAL
        setBackgroundColor(canvasBg)
        setPadding(dp(8), dp(6), dp(8), dp(6))
        visibility = GONE
    }
    internal val popupOverlay = KeyPopupOverlay(this)

    var bodyMode: BodyMode = BodyMode.TYPING
        private set
    val isLettersPage: Boolean get() = surface.page == KeyboardPage.LETTERS
    val isTrackpadActive: Boolean get() = surface.trackpadActive

    init {
        layoutDirection = View.LAYOUT_DIRECTION_LTR
        setBackgroundColor(canvasBg)
        rootColumn.addView(topStrip, LinearLayout.LayoutParams(LayoutParams.MATCH_PARENT, topStripHeight))
        bodyHost.addView(surface, LayoutParams(LayoutParams.MATCH_PARENT, bodyHeight))
        bodyHost.addView(candidateGrid, LayoutParams(LayoutParams.MATCH_PARENT, bodyHeight))
        bodyHost.addView(drawerPanel, LayoutParams(LayoutParams.MATCH_PARENT, bodyHeight))
        bodyHost.addView(voicePanel, LayoutParams(LayoutParams.MATCH_PARENT, bodyHeight))
        rootColumn.addView(bodyHost, LinearLayout.LayoutParams(LayoutParams.MATCH_PARENT, bodyHeight))
        addView(rootColumn, LayoutParams(LayoutParams.MATCH_PARENT, currentHeightPx))
        addView(popupOverlay, LayoutParams(LayoutParams.MATCH_PARENT, currentHeightPx))
    }

    override fun onMeasure(widthMeasureSpec: Int, heightMeasureSpec: Int) {
        val resolvedHeight = IMELayoutSpec.resolveHeightMeasureSpec(
            desiredHeightPx = currentHeightPx,
            specMode = MeasureSpec.getMode(heightMeasureSpec),
            specSize = MeasureSpec.getSize(heightMeasureSpec),
            modeExactly = MeasureSpec.EXACTLY,
            modeAtMost = MeasureSpec.AT_MOST
        )
        val lockedHeightSpec = MeasureSpec.makeMeasureSpec(resolvedHeight, MeasureSpec.EXACTLY)
        super.onMeasure(widthMeasureSpec, lockedHeightSpec)
        setMeasuredDimension(measuredWidth, resolvedHeight)
    }

    fun dp(value: Int) = (value * resources.displayMetrics.density).roundToInt()
    fun dpf(value: Float) = value * resources.displayMetrics.density
    fun spf(value: Float) = TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_SP, value, resources.displayMetrics)

    fun playKeySound(effect: Int = AudioManager.FX_KEYPRESS_STANDARD) {
        runCatching { audioManager?.playSoundEffect(effect) }
    }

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

    fun flatRipple(
        fill: Int = Color.TRANSPARENT,
        radiusDp: Int = 10,
        hInsetDp: Float = 2f,
        vInsetDp: Float = 4f,
        border: Int = Color.TRANSPARENT,
        ripple: Int = rippleNeutral
    ): Drawable {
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

    fun label(title: CharSequence) = TextView(ime).apply {
        text = title
        setTextColor(ink)
        textSize = 15f
        gravity = Gravity.CENTER
        includeFontPadding = false
    }

    fun panelButton(
        parent: LinearLayout,
        title: CharSequence,
        weight: Float = 1f,
        highlighted: Boolean = false,
        dangerTone: Boolean = false,
        action: () -> Unit
    ): TextView {
        val fill = when {
            dangerTone -> danger
            highlighted -> accent
            else -> specialFace
        }
        val fg = when {
            dangerTone -> dangerOn
            highlighted -> accentOn
            else -> ink
        }
        val ripple = if (highlighted || dangerTone) rippleOnAccent else rippleNeutral
        val btn = label(title).apply {
            setSingleLine()
            ellipsize = TextUtils.TruncateAt.END
            textSize = 13.5f
            typeface = mediumTypeface
            setTextColor(fg)
            background = flatRipple(fill, radiusDp = 10, hInsetDp = 3f, vInsetDp = 4f, ripple = ripple)
            setPadding(dp(8), 0, dp(8), 0)
            setOnClickListener {
                performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
                playKeySound(AudioManager.FX_KEYPRESS_STANDARD)
                action()
            }
        }
        parent.addView(btn, LinearLayout.LayoutParams(0, -1, weight))
        return btn
    }

    fun reset(info: EditorInfo, profile: InputFieldProfile) {
        surface.reset(info, profile)
        setBodyMode(BodyMode.TYPING)
    }

    fun setSecureCollapsed(secure: Boolean) {
        val changed = secureCollapsed != secure
        secureCollapsed = secure
        val vis = if (secure) GONE else VISIBLE
        if (topStrip.visibility != vis) topStrip.visibility = vis
        if (changed) {
            syncLockedHeights()
        }
    }

    private fun syncLockedHeights() {
        val h = currentHeightPx
        (rootColumn.layoutParams as? LayoutParams)?.let {
            if (it.height != h) {
                it.height = h
                rootColumn.layoutParams = it
            }
        }
        (popupOverlay.layoutParams as? LayoutParams)?.let {
            if (it.height != h) {
                it.height = h
                popupOverlay.layoutParams = it
            }
        }
        requestLayout()
        invalidate()
    }

    fun setBodyMode(mode: BodyMode) {
        if (mode != BodyMode.TYPING) {
            surface.cancelActiveTouches()
            popupOverlay.clearAll()
        }
        bodyMode = mode
        surface.visibility = if (mode == BodyMode.TYPING) VISIBLE else GONE
        candidateGrid.visibility = if (mode == BodyMode.CANDIDATE_GRID) VISIBLE else GONE
        drawerPanel.visibility = if (mode == BodyMode.DRAWER) VISIBLE else GONE
        voicePanel.visibility = if (mode == BodyMode.VOICE) VISIBLE else GONE
        if (mode == BodyMode.CANDIDATE_GRID) {
            candidateGrid.animate().cancel()
            candidateGrid.alpha = 0f
            candidateGrid.translationY = dpf(6f)
            candidateGrid.animate().alpha(1f).translationY(0f).setDuration(150L)
                .setInterpolator(DecelerateInterpolator()).start()
        }
    }

    fun refreshSurfaceInPlace() {
        surface.syncLanguageAndAction()
    }

    fun stopAllRepeats() {
        surface.cancelActiveTouches()
        candidateGrid.stopDeleteRepeat()
        popupOverlay.clearAll()
    }

    fun mapSurfaceRectToRoot(src: RectF, dst: RectF) {
        dst.set(src)
        val topOffset = if (secureCollapsed) 0 else topStripHeight
        dst.offset(0f, topOffset.toFloat())
    }
}

/**
 * Full-surface multi-touch keyboard engine:
 * - Zero View-tree rebuilds on Shift/case bounce-back, language switch, or page switch.
 * - Multi-touch Rollover: pressing finger B immediately commits finger A's character/space key.
 * - Micro-slide retargeting across character keys + edge-to-edge zero dead zones.
 * - 0ms haptic + system key sound + KeyPopupOverlay on ACTION_DOWN.
 * - 340ms Spacebar Trackpad with fade-out, 9dp velocity-adaptive cursor stepping, and edge auto-scroll.
 * - 380ms two-stage accelerated Backspace (85ms x 8 -> 40ms).
 */
internal class KeyboardSurface(
    private val keyboard: IMEKeyboard,
    private val ime: MypelessIME
) : View(ime) {
    private enum class KeyKind {
        CHAR,
        SHIFT,
        APOSTROPHE,
        BACKSPACE,
        PAGE_NUMBERS,
        PAGE_LETTERS,
        PAGE_SYMBOLS,
        LANG_TOGGLE,
        GLOBE,
        SPACE,
        RETURN
    }

    private data class KeySpec(
        val id: Int,
        val kind: KeyKind,
        var value: String,
        var label: String,
        val row: Int,
        val weight: Float,
        val control: Boolean,
        var highlighted: Boolean = false,
        val allowPopup: Boolean = true,
        val visualRect: RectF = RectF(),
        val hitRect: RectF = RectF()
    ) {
        val isChar: Boolean get() = kind == KeyKind.CHAR || kind == KeyKind.APOSTROPHE
        val showsPopup: Boolean get() = kind == KeyKind.CHAR && allowPopup
    }

    private data class PointerTrack(
        val pointerId: Int,
        val startKey: KeySpec,
        var currentKey: KeySpec?,
        val downX: Float,
        val downY: Float,
        var lastX: Float,
        var lastY: Float,
        var lastTimeMs: Long,
        var committed: Boolean = false,
        var movedTooFarForHold: Boolean = false
    )

    var page: KeyboardPage = KeyboardPage.LETTERS
        private set
    private var profile: InputFieldProfile = InputFieldProfile.classify(0)
    private var shift = false
    private var locked = false
    private var lastShiftMs = 0L
    private var enterTitle = "换行"
    private var lastChinese = true
    private var lastSecure = false
    private var lastDisablePinyin = false

    private val keys = ArrayList<KeySpec>(40)
    private val activePointers = LinkedHashMap<Int, PointerTrack>(4)
    private val tmpRect = RectF()

    // Trackpad state (Long-press Space 340ms in idle mode)
    var trackpadActive = false
        private set
    private var trackpadPointerId = -1
    private var trackpadAccumPx = 0f
    private var trackpadLastDir = 0
    private var trackpadEdgeDir = 0
    private var trackpadVelocityDpPerSec = 0f
    private var trackpadLastTickHapticMs = 0L
    private var glyphAlpha = 1f
    private var faceAlpha = 1f
    private var trackpadAnimator: ValueAnimator? = null

    private val activateTrackpadRunnable = Runnable {
        val track = activePointers[trackpadPointerId] ?: return@Runnable
        if (track.committed || track.movedTooFarForHold || track.startKey.kind != KeyKind.SPACE) return@Runnable
        if (ime.input.session.composing || keyboard.bodyMode != BodyMode.TYPING) return@Runnable
        enterTrackpadMode()
    }

    private val edgeAutoScrollRunnable = object : Runnable {
        override fun run() {
            if (!trackpadActive || trackpadEdgeDir == 0) return
            if (ime.moveCursorByDpad(trackpadEdgeDir)) {
                tickTrackpadHaptic()
            }
            postDelayed(this, 110L)
        }
    }

    // Two-stage accelerated backspace (380ms initial delay -> 85ms x 8 -> 40ms)
    private var deletePointerId = -1
    private var deleteRepeatCount = 0
    private val repeatDeleteRunnable = object : Runnable {
        override fun run() {
            if (deletePointerId < 0) return
            performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
            ime.input.backspace()
            deleteRepeatCount++
            val nextDelay = if (deleteRepeatCount >= 8) 40L else 85L
            postDelayed(this, nextDelay)
        }
    }

    // Pre-allocated paints & vector icons for zero-GC 120Hz drawing
    private val facePaint = Paint(Paint.ANTI_ALIAS_FLAG)
    private val lipPaint = Paint(Paint.ANTI_ALIAS_FLAG)
    private val textPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        textAlign = Paint.Align.CENTER
    }
    private val subTextPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        textAlign = Paint.Align.CENTER
    }
    private val backspaceDrawable = BackspaceDrawable(keyboard.ink, keyboard.dpf(1f))
    private val globeDrawable = GlobeDrawable(keyboard.ink, keyboard.dpf(1f))
    private val shiftIdleDrawable = ShiftDrawable(keyboard.ink, active = false, locked = false, keyboard.dpf(1f))
    private val shiftActiveDrawable = ShiftDrawable(keyboard.accentOn, active = true, locked = false, keyboard.dpf(1f))
    private val shiftLockedDrawable = ShiftDrawable(keyboard.accentOn, active = true, locked = true, keyboard.dpf(1f))

    init {
        isClickable = true
        isFocusable = false
        contentDescription = "Mypeless 键盘"
        rebuildKeySpecs()
    }

    fun reset(info: EditorInfo, fieldProfile: InputFieldProfile) {
        cancelActiveTouches()
        profile = fieldProfile
        page = if (fieldProfile.initialMode == InitialKeyboardMode.NUMPAD) {
            KeyboardPage.NUMPAD
        } else {
            KeyboardPage.LETTERS
        }
        shift = false
        locked = false
        lastShiftMs = 0L
        enterTitle = resolveEnterTitle(info)
        rebuildKeySpecs()
    }

    fun syncLanguageAndAction() {
        val chinese = ime.input.session.chinese
        val secure = ime.input.session.secure
        val disablePinyin = profile.disablePinyin
        val nextEnter = resolveEnterTitle(ime.currentInputEditorInfo)
        if (chinese != lastChinese || secure != lastSecure || disablePinyin != lastDisablePinyin || nextEnter != enterTitle) {
            enterTitle = nextEnter
            rebuildKeySpecs()
        } else {
            updateCaseInPlace()
        }
    }

    private fun resolveEnterTitle(info: EditorInfo?): String {
        val options = info?.imeOptions ?: 0
        val action = if (options and EditorInfo.IME_FLAG_NO_ENTER_ACTION != 0) 0 else options and EditorInfo.IME_MASK_ACTION
        return when (action) {
            EditorInfo.IME_ACTION_SEARCH -> "搜索"
            EditorInfo.IME_ACTION_SEND -> "发送"
            EditorInfo.IME_ACTION_NEXT -> "下一项"
            EditorInfo.IME_ACTION_PREVIOUS -> "上一项"
            EditorInfo.IME_ACTION_DONE -> "完成"
            EditorInfo.IME_ACTION_GO -> "前往"
            else -> "换行"
        }
    }

    /**
     * In-place case update: mutates letter labels & Shift highlight without rebuilding any Views
     * or clearing active MotionEvent pointers! Completely fixes Shift key swallowing.
     */
    private fun updateCaseInPlace() {
        val letters = page == KeyboardPage.LETTERS
        for (key in keys) {
            if (letters && key.kind == KeyKind.CHAR && key.row in 0..2 && key.value.length == 1 && key.value[0].isLetter()) {
                val c = if (shift) key.value[0].uppercaseChar() else key.value[0].lowercaseChar()
                val s = c.toString()
                key.value = s
                key.label = s
            } else if (key.kind == KeyKind.SHIFT) {
                key.highlighted = shift
            }
        }
        invalidate()
    }

    private fun rebuildKeySpecs() {
        keys.clear()
        val letters = page == KeyboardPage.LETTERS
        val chinese = letters && ime.input.session.chinese
        val secure = ime.input.session.secure
        val disablePinyin = profile.disablePinyin
        lastChinese = ime.input.session.chinese
        lastSecure = secure
        lastDisablePinyin = disablePinyin
        var id = 0

        if (page == KeyboardPage.NUMPAD) {
            val variant = profile.numpadVariant ?: NumpadVariant.NUMBER
            val rightRow1 = when (variant) {
                NumpadVariant.DATETIME -> "/"
                else -> "+"
            }
            val rightRow2 = when (variant) {
                NumpadVariant.PHONE -> "*"
                NumpadVariant.DATETIME -> ":"
                NumpadVariant.NUMBER -> "-"
            }
            val bottomSymbol = when (variant) {
                NumpadVariant.PHONE -> "#"
                NumpadVariant.DATETIME -> "-"
                NumpadVariant.NUMBER -> "."
            }

            // Clean 3x4 large-button digit pad + right action column (strictly 4 rows = locked bodyHeight)
            val digitW = 1.25f
            val sideW = 1.15f
            // Row 0: 1 2 3 ⌫
            for (d in listOf("1", "2", "3")) {
                keys.add(KeySpec(id++, KeyKind.CHAR, d, d, 0, digitW, control = false, allowPopup = false))
            }
            keys.add(KeySpec(id++, KeyKind.BACKSPACE, "", "", 0, sideW, control = true, allowPopup = false))
            // Row 1: 4 5 6 (+ or /)
            for (d in listOf("4", "5", "6")) {
                keys.add(KeySpec(id++, KeyKind.CHAR, d, d, 1, digitW, control = false, allowPopup = false))
            }
            keys.add(KeySpec(id++, KeyKind.CHAR, rightRow1, rightRow1, 1, sideW, control = true, allowPopup = false))
            // Row 2: 7 8 9 (- or * or :)
            for (d in listOf("7", "8", "9")) {
                keys.add(KeySpec(id++, KeyKind.CHAR, d, d, 2, digitW, control = false, allowPopup = false))
            }
            keys.add(KeySpec(id++, KeyKind.CHAR, rightRow2, rightRow2, 2, sideW, control = true, allowPopup = false))
            // Row 3: ABC 0 (. or # or -) Return
            keys.add(KeySpec(id++, KeyKind.PAGE_LETTERS, "", "ABC", 3, digitW, control = true, allowPopup = false))
            keys.add(KeySpec(id++, KeyKind.CHAR, "0", "0", 3, digitW, control = false, allowPopup = false))
            keys.add(KeySpec(id++, KeyKind.CHAR, bottomSymbol, bottomSymbol, 3, digitW, control = false, allowPopup = false))
            keys.add(KeySpec(id++, KeyKind.RETURN, "\n", enterTitle, 3, sideW, control = true, highlighted = true, allowPopup = false))

            layoutKeyRects()
            invalidate()
            return
        }

        page.rows.forEachIndexed { rowIdx, chars ->
            if (rowIdx == 2) {
                when (page) {
                    KeyboardPage.LETTERS -> if (chinese) {
                        keys.add(KeySpec(id++, KeyKind.APOSTROPHE, "'", "'", rowIdx, 1.48f, control = true))
                    } else {
                        keys.add(KeySpec(id++, KeyKind.SHIFT, "", "", rowIdx, 1.48f, control = true, highlighted = shift))
                    }
                    KeyboardPage.NUMBERS -> keys.add(KeySpec(id++, KeyKind.PAGE_SYMBOLS, "", "#+=", rowIdx, 1.48f, control = true))
                    KeyboardPage.SYMBOLS -> keys.add(KeySpec(id++, KeyKind.PAGE_NUMBERS, "", "123", rowIdx, 1.48f, control = true))
                    KeyboardPage.NUMPAD -> Unit
                }
            }
            for (ch in chars) {
                val s = if (letters && shift) ch.uppercaseChar().toString() else ch.toString()
                keys.add(KeySpec(id++, KeyKind.CHAR, s, s, rowIdx, 1f, control = false))
            }
            if (rowIdx == 2) {
                keys.add(KeySpec(id++, KeyKind.BACKSPACE, "", "", rowIdx, 1.48f, control = true))
            }
        }

        // Bottom row (row 3)
        keys.add(
            KeySpec(
                id++,
                if (letters) KeyKind.PAGE_NUMBERS else KeyKind.PAGE_LETTERS,
                "",
                if (letters) "123" else "ABC",
                3,
                1.32f,
                control = true
            )
        )
        if (letters && !secure && !disablePinyin) {
            keys.add(KeySpec(id++, KeyKind.LANG_TOGGLE, "", if (chinese) "中/英" else "英/中", 3, 1.38f, control = true))
        }
        keys.add(KeySpec(id++, KeyKind.GLOBE, "", "", 3, 1.08f, control = true))
        val comma = if (chinese) "，" else ","
        val period = if (chinese) "。" else "."
        keys.add(KeySpec(id++, KeyKind.CHAR, comma, comma, 3, 0.96f, control = false))
        keys.add(KeySpec(id++, KeyKind.SPACE, " ", "空格", 3, 3.5f, control = false))
        keys.add(KeySpec(id++, KeyKind.CHAR, period, period, 3, 0.96f, control = false))
        keys.add(KeySpec(id++, KeyKind.RETURN, "\n", enterTitle, 3, 1.78f, control = true, highlighted = true))

        layoutKeyRects()
        invalidate()
    }

    override fun onMeasure(widthMeasureSpec: Int, heightMeasureSpec: Int) {
        val w = getDefaultSize(suggestedMinimumWidth, widthMeasureSpec)
        val h = IMELayoutSpec.resolveHeightMeasureSpec(
            desiredHeightPx = keyboard.bodyHeight,
            specMode = MeasureSpec.getMode(heightMeasureSpec),
            specSize = MeasureSpec.getSize(heightMeasureSpec),
            modeExactly = MeasureSpec.EXACTLY,
            modeAtMost = MeasureSpec.AT_MOST
        )
        setMeasuredDimension(w, h)
    }

    override fun onSizeChanged(w: Int, h: Int, oldw: Int, oldh: Int) {
        super.onSizeChanged(w, h, oldw, oldh)
        layoutKeyRects()
    }

    private fun layoutKeyRects() {
        val w = width.toFloat()
        val h = height.toFloat()
        if (w <= 0f || h <= 0f) return
        val rowH = ((h - keyboard.bodyBottomPad).coerceAtLeast(1f)) / 4f
        val hInset = keyboard.dpf(2.5f)
        val vInset = keyboard.dpf(3.5f)
        val outerEdgeInset = keyboard.dpf(3f)
        val expandTolerance = keyboard.dpf(3f)
        val letters = page == KeyboardPage.LETTERS

        for (rowIdx in 0..3) {
            val rowKeys = keys.filter { it.row == rowIdx }
            if (rowKeys.isEmpty()) continue
            val totalWeight = rowKeys.sumOf { it.weight.toDouble() }.toFloat()
            val rowTop = rowIdx * rowH
            val rowBottom = if (rowIdx == 3) h else rowTop + rowH
            val sideIndent = if (letters && rowIdx == 1) w * 0.05f else 0f
            val usableW = w - sideIndent * 2f - outerEdgeInset * 2f
            var x = sideIndent + outerEdgeInset

            rowKeys.forEachIndexed { idx, key ->
                val cellW = usableW * (key.weight / totalWeight)
                val left = x
                val right = x + cellW
                key.visualRect.set(
                    left + hInset,
                    rowTop + vInset,
                    right - hInset,
                    (rowTop + rowH) - vInset
                )
                // Edge-to-edge zero dead zone hit boxes
                val hitLeft = if (idx == 0) 0f else left
                val hitRight = if (idx == rowKeys.lastIndex) w else right
                key.hitRect.set(hitLeft, rowTop, hitRight, rowBottom)
                x = right
            }

            // Expand letter hit boxes 3dp toward adjacent function keys on row 2 (z/' and m/delete)
            if (page != KeyboardPage.NUMPAD && rowIdx == 2 && rowKeys.size >= 3) {
                val leftFn = rowKeys.first()
                val firstLetter = rowKeys[1]
                val lastLetter = rowKeys[rowKeys.lastIndex - 1]
                val rightFn = rowKeys.last()
                if (firstLetter.kind == KeyKind.CHAR && leftFn.control) {
                    leftFn.hitRect.right -= expandTolerance
                    firstLetter.hitRect.left -= expandTolerance
                }
                if (lastLetter.kind == KeyKind.CHAR && rightFn.control) {
                    lastLetter.hitRect.right += expandTolerance
                    rightFn.hitRect.left += expandTolerance
                }
            }
        }
    }

    private fun hitTest(x: Float, y: Float): KeySpec? {
        if (keys.isEmpty() || width <= 0 || height <= 0) return null
        val clampedX = x.coerceIn(0f, width - 0.5f)
        val clampedY = y.coerceIn(0f, height - 0.5f)
        for (key in keys) {
            if (key.hitRect.contains(clampedX, clampedY)) return key
        }
        return null
    }

    private fun isKeyPressed(key: KeySpec): Boolean {
        if (trackpadActive) return false
        for (track in activePointers.values) {
            if (!track.committed && track.currentKey === key) return true
        }
        return false
    }

    private fun soundFor(key: KeySpec): Int = when (key.kind) {
        KeyKind.SPACE -> AudioManager.FX_KEYPRESS_SPACEBAR
        KeyKind.BACKSPACE -> AudioManager.FX_KEYPRESS_DELETE
        KeyKind.RETURN -> AudioManager.FX_KEYPRESS_RETURN
        else -> AudioManager.FX_KEYPRESS_STANDARD
    }

    override fun onTouchEvent(event: MotionEvent): Boolean {
        val action = event.actionMasked
        val actionIndex = event.actionIndex
        val pointerId = event.getPointerId(actionIndex)

        when (action) {
            MotionEvent.ACTION_DOWN, MotionEvent.ACTION_POINTER_DOWN -> {
                val x = event.getX(actionIndex)
                val y = event.getY(actionIndex)
                if (trackpadActive) return true // Ignore secondary fingers while gliding cursor
                val key = hitTest(x, y) ?: return true

                // Two-finger Rollover: immediately commit any other held char/space key so fast thumb alternation never drops keys!
                if (activePointers.isNotEmpty()) {
                    for (other in activePointers.values) {
                        val otherKey = other.currentKey
                        if (!other.committed && otherKey != null && (otherKey.isChar || otherKey.kind == KeyKind.SPACE)) {
                            if (other.pointerId == trackpadPointerId) {
                                removeCallbacks(activateTrackpadRunnable)
                                trackpadPointerId = -1
                            }
                            other.committed = true
                            keyboard.popupOverlay.dismiss(other.pointerId, dwellMs = 30L)
                            commitKey(otherKey)
                        }
                    }
                }

                // 0ms haptic + system key sound on ACTION_DOWN
                performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
                keyboard.playKeySound(soundFor(key))

                val track = PointerTrack(
                    pointerId = pointerId,
                    startKey = key,
                    currentKey = key,
                    downX = x,
                    downY = y,
                    lastX = x,
                    lastY = y,
                    lastTimeMs = event.eventTime
                )
                activePointers[pointerId] = track

                if (key.showsPopup) {
                    keyboard.mapSurfaceRectToRoot(key.visualRect, tmpRect)
                    keyboard.popupOverlay.show(pointerId, tmpRect, key.label)
                }

                when (key.kind) {
                    KeyKind.BACKSPACE -> {
                        // Instant delete on press + two-stage accelerated repeat after 380ms
                        track.committed = true
                        ime.input.backspace()
                        deletePointerId = pointerId
                        deleteRepeatCount = 0
                        removeCallbacks(repeatDeleteRunnable)
                        postDelayed(repeatDeleteRunnable, 380L)
                    }
                    KeyKind.SPACE -> {
                        if (!ime.input.session.composing) {
                            trackpadPointerId = pointerId
                            removeCallbacks(activateTrackpadRunnable)
                            postDelayed(activateTrackpadRunnable, 340L)
                        }
                    }
                    else -> Unit
                }
                invalidate()
                return true
            }

            MotionEvent.ACTION_MOVE -> {
                if (trackpadActive) {
                    val idx = event.findPointerIndex(trackpadPointerId)
                    if (idx >= 0) {
                        handleTrackpadMove(event.getX(idx), event.eventTime)
                    }
                    return true
                }
                val cancelTop = -keyboard.dpf(36f)
                val holdSlop = keyboard.dpf(12f)
                var changed = false
                for (i in 0 until event.pointerCount) {
                    val pid = event.getPointerId(i)
                    val track = activePointers[pid] ?: continue
                    val x = event.getX(i)
                    val y = event.getY(i)
                    track.lastX = x
                    track.lastY = y
                    track.lastTimeMs = event.eventTime
                    if (track.committed) continue

                    if (track.startKey.kind == KeyKind.SPACE && pid == trackpadPointerId) {
                        if (hypot((x - track.downX).toDouble(), (y - track.downY).toDouble()) > holdSlop) {
                            track.movedTooFarForHold = true
                            removeCallbacks(activateTrackpadRunnable)
                            trackpadPointerId = -1
                        }
                    }

                    // Dragged far above keyboard into TopStrip -> cancel key cleanly
                    if (y < cancelTop) {
                        if (track.currentKey != null) {
                            track.currentKey = null
                            keyboard.popupOverlay.dismiss(pid, dwellMs = 0L)
                            changed = true
                        }
                        continue
                    }

                    // Micro-slide retargeting for character keys
                    if (track.startKey.isChar) {
                        val hovered = hitTest(x, y)
                        if (hovered != null && hovered.isChar && hovered !== track.currentKey) {
                            track.currentKey = hovered
                            if (hovered.showsPopup) {
                                keyboard.mapSurfaceRectToRoot(hovered.visualRect, tmpRect)
                                keyboard.popupOverlay.show(pid, tmpRect, hovered.label)
                            } else {
                                keyboard.popupOverlay.dismiss(pid, dwellMs = 0L)
                            }
                            changed = true
                        }
                    } else if (track.startKey.kind == KeyKind.SPACE) {
                        val hovered = hitTest(x, y)
                        if (hovered !== track.currentKey && (hovered == null || hovered.kind == KeyKind.SPACE)) {
                            track.currentKey = hovered
                            changed = true
                        }
                    }
                }
                if (changed) invalidate()
                return true
            }

            MotionEvent.ACTION_POINTER_UP, MotionEvent.ACTION_UP -> {
                if (trackpadActive && pointerId == trackpadPointerId) {
                    activePointers.remove(pointerId)
                    exitTrackpadMode()
                    return true
                }
                val track = activePointers.remove(pointerId)
                if (pointerId == trackpadPointerId) {
                    removeCallbacks(activateTrackpadRunnable)
                    trackpadPointerId = -1
                }
                if (pointerId == deletePointerId) {
                    removeCallbacks(repeatDeleteRunnable)
                    deletePointerId = -1
                }
                if (track != null) {
                    val key = track.currentKey
                    if (key != null && key.showsPopup) {
                        keyboard.popupOverlay.dismiss(pointerId, dwellMs = 40L)
                    } else {
                        keyboard.popupOverlay.dismiss(pointerId, dwellMs = 0L)
                    }
                    if (!track.committed && key != null && !trackpadActive) {
                        commitKey(key)
                    }
                }
                if (action == MotionEvent.ACTION_UP) {
                    activePointers.clear()
                }
                invalidate()
                return true
            }

            MotionEvent.ACTION_CANCEL -> {
                cancelActiveTouches()
                return true
            }
        }
        return super.onTouchEvent(event)
    }

    private fun enterTrackpadMode() {
        trackpadActive = true
        trackpadAccumPx = 0f
        trackpadLastDir = 0
        trackpadEdgeDir = 0
        trackpadVelocityDpPerSec = 0f
        keyboard.popupOverlay.clearAll()
        performHapticFeedback(HapticFeedbackConstants.LONG_PRESS)
        ime.onTrackpadStateChanged(true)
        animateTrackpadVisuals(toTrackpad = true)
    }

    private fun exitTrackpadMode() {
        if (!trackpadActive) return
        trackpadActive = false
        trackpadPointerId = -1
        trackpadEdgeDir = 0
        removeCallbacks(edgeAutoScrollRunnable)
        removeCallbacks(activateTrackpadRunnable)
        ime.onTrackpadStateChanged(false)
        animateTrackpadVisuals(toTrackpad = false)
    }

    private fun handleTrackpadMove(x: Float, eventTimeMs: Long) {
        val track = activePointers[trackpadPointerId] ?: return
        val dx = x - track.lastX
        val dtMs = (eventTimeMs - track.lastTimeMs).coerceAtLeast(1L)
        track.lastX = x
        track.lastTimeMs = eventTimeMs

        val density = resources.displayMetrics.density
        val instVelDp = abs(dx) / density / (dtMs / 1000f)
        trackpadVelocityDpPerSec = trackpadVelocityDpPerSec * 0.65f + instVelDp * 0.35f

        val baseStepDp = if (keyboard.landscape) 11f else 9f
        val adaptiveStepDp = (baseStepDp - maxOf(0f, trackpadVelocityDpPerSec - 350f) / 140f)
            .coerceIn(5f, baseStepDp)
        val stepPx = adaptiveStepDp * density

        if (dx > 0.5f) trackpadLastDir = 1
        else if (dx < -0.5f) trackpadLastDir = -1

        trackpadAccumPx += dx
        while (abs(trackpadAccumPx) >= stepPx) {
            val dir = if (trackpadAccumPx > 0f) 1 else -1
            if (ime.moveCursorByDpad(dir)) {
                tickTrackpadHaptic()
            }
            trackpadAccumPx -= dir * stepPx
        }

        // Edge auto-scroll when holding finger within 20dp of left/right edge
        val edgeZone = keyboard.dpf(20f)
        val newEdgeDir = when {
            x <= edgeZone && trackpadLastDir <= 0 -> -1
            x >= width - edgeZone && trackpadLastDir >= 0 -> 1
            else -> 0
        }
        if (newEdgeDir != trackpadEdgeDir) {
            trackpadEdgeDir = newEdgeDir
            removeCallbacks(edgeAutoScrollRunnable)
            if (newEdgeDir != 0) {
                postDelayed(edgeAutoScrollRunnable, 110L)
            }
        }
    }

    private fun tickTrackpadHaptic() {
        val now = SystemClock.uptimeMillis()
        if (now - trackpadLastTickHapticMs < 28L) return
        trackpadLastTickHapticMs = now
        val constant = if (Build.VERSION.SDK_INT >= 27) HapticFeedbackConstants.TEXT_HANDLE_MOVE
        else HapticFeedbackConstants.CLOCK_TICK
        performHapticFeedback(constant)
    }

    private fun animateTrackpadVisuals(toTrackpad: Boolean) {
        trackpadAnimator?.cancel()
        val startGlyph = glyphAlpha
        val endGlyph = if (toTrackpad) 0f else 1f
        val startFace = faceAlpha
        val endFace = if (toTrackpad) 0.25f else 1f
        trackpadAnimator = ValueAnimator.ofFloat(0f, 1f).apply {
            duration = 140L
            interpolator = DecelerateInterpolator()
            addUpdateListener { anim ->
                val f = anim.animatedValue as Float
                glyphAlpha = startGlyph + (endGlyph - startGlyph) * f
                faceAlpha = startFace + (endFace - startFace) * f
                invalidate()
            }
            start()
        }
    }

    fun cancelActiveTouches() {
        removeCallbacks(activateTrackpadRunnable)
        removeCallbacks(repeatDeleteRunnable)
        removeCallbacks(edgeAutoScrollRunnable)
        deletePointerId = -1
        if (trackpadActive) {
            exitTrackpadMode()
        } else {
            trackpadPointerId = -1
        }
        activePointers.clear()
        keyboard.popupOverlay.clearAll()
        invalidate()
    }

    private fun commitKey(key: KeySpec) {
        when (key.kind) {
            KeyKind.CHAR, KeyKind.APOSTROPHE -> {
                ime.onUserTypingKey()
                ime.input.type(key.value)
                if (page == KeyboardPage.LETTERS && shift && !locked) {
                    shift = false
                    updateCaseInPlace()
                }
            }
            KeyKind.SPACE -> {
                ime.onUserTypingKey()
                ime.input.type(" ")
            }
            KeyKind.SHIFT -> {
                val now = SystemClock.uptimeMillis()
                locked = shift && !locked && (now - lastShiftMs < 400L)
                shift = locked || !shift
                lastShiftMs = now
                updateCaseInPlace()
            }
            KeyKind.BACKSPACE -> ime.input.backspace()
            KeyKind.PAGE_NUMBERS -> changePage(if (page == KeyboardPage.LETTERS && profile.numericField) KeyboardPage.NUMPAD else KeyboardPage.NUMBERS)
            KeyKind.PAGE_LETTERS -> changePage(KeyboardPage.LETTERS)
            KeyKind.PAGE_SYMBOLS -> changePage(KeyboardPage.SYMBOLS)
            KeyKind.LANG_TOGGLE -> {
                ime.input.toggle {
                    shift = false
                    locked = false
                    rebuildKeySpecs()
                    ime.refreshTopStrip()
                }
            }
            KeyKind.GLOBE -> {
                ime.input.cancel()
                if (Build.VERSION.SDK_INT < 28 || !ime.switchToNextInputMethod(false)) {
                    ime.getSystemService(InputMethodManager::class.java)?.showInputMethodPicker()
                }
            }
            KeyKind.RETURN -> {
                ime.onUserTypingKey()
                ime.input.returnKey()
            }
        }
    }

    private fun changePage(target: KeyboardPage) {
        ime.input.settle {
            page = target
            rebuildKeySpecs()
            ime.refreshTopStrip()
        }
    }

    override fun onDraw(canvas: Canvas) {
        val radius = keyboard.dpf(7f)
        val bevel = keyboard.dp(1).coerceAtLeast(1).toFloat()
        val fAlpha = (faceAlpha * 255).roundToInt().coerceIn(0, 255)
        val gAlpha = (glyphAlpha * 255).roundToInt().coerceIn(0, 255)

        for (key in keys) {
            val pressed = isKeyPressed(key)
            val r = key.visualRect
            val face = when {
                key.highlighted -> if (pressed) keyboard.accentPressed else keyboard.accent
                key.control -> if (pressed) keyboard.specialPressed else keyboard.specialFace
                else -> if (pressed) keyboard.normalPressed else keyboard.normalFace
            }
            val lip = when {
                key.highlighted -> keyboard.accentLip
                key.control -> keyboard.specialLip
                else -> keyboard.normalLip
            }

            // Draw keycap bevel lip + face
            lipPaint.color = withAlpha(lip, fAlpha)
            facePaint.color = withAlpha(face, fAlpha)
            canvas.drawRoundRect(r, radius, radius, lipPaint)
            if (pressed) {
                tmpRect.set(r.left, r.top + bevel, r.right, r.bottom)
            } else {
                tmpRect.set(r.left, r.top, r.right, r.bottom - bevel)
            }
            canvas.drawRoundRect(tmpRect, radius, radius, facePaint)

            if (gAlpha <= 0) continue

            // Draw key glyph / icon
            val cx = r.centerX()
            val cy = r.centerY()
            when (key.kind) {
                KeyKind.BACKSPACE -> drawIcon(canvas, backspaceDrawable, cx, cy, gAlpha)
                KeyKind.GLOBE -> drawIcon(canvas, globeDrawable, cx, cy, gAlpha)
                KeyKind.SHIFT -> {
                    val icon = when {
                        locked -> shiftLockedDrawable
                        shift -> shiftActiveDrawable
                        else -> shiftIdleDrawable
                    }
                    drawIcon(canvas, icon, cx, cy, gAlpha)
                }
                KeyKind.LANG_TOGGLE -> drawLanguageLabel(canvas, key.label, cx, cy, gAlpha)
                else -> {
                    val fg = when {
                        key.highlighted -> keyboard.accentOn
                        key.kind == KeyKind.SPACE -> keyboard.secondaryInk
                        else -> keyboard.ink
                    }
                    textPaint.color = withAlpha(fg, gAlpha)
                    textPaint.typeface = if ((key.control && key.label.length > 1) || key.highlighted || key.kind == KeyKind.APOSTROPHE) {
                        keyboard.mediumTypeface
                    } else {
                        Typeface.DEFAULT
                    }
                    textPaint.textSize = keyboard.spf(
                        when {
                            page == KeyboardPage.NUMPAD && !key.control -> if (keyboard.landscape) 20.5f else 24f
                            page == KeyboardPage.NUMPAD && key.kind == KeyKind.CHAR -> if (keyboard.landscape) 18f else 21f
                            key.kind == KeyKind.SPACE -> 13.5f
                            key.kind == KeyKind.RETURN -> 14f
                            key.kind == KeyKind.APOSTROPHE -> 22f
                            key.control && key.label.length > 1 -> 13.5f
                            key.label.length == 1 && key.label[0].isUpperCase() -> 19.5f
                            else -> 21.5f
                        }
                    )
                    val fm = textPaint.fontMetrics
                    val textY = cy - (fm.ascent + fm.descent) * 0.5f
                    canvas.drawText(key.label, cx, textY, textPaint)
                }
            }
        }
    }

    private fun drawLanguageLabel(canvas: Canvas, label: String, cx: Float, cy: Float, alpha: Int) {
        if (label.length < 3) return
        val primary = label.substring(0, 1)
        val rest = label.substring(1)
        textPaint.typeface = Typeface.DEFAULT_BOLD
        textPaint.textSize = keyboard.spf(14.3f)
        textPaint.color = withAlpha(keyboard.ink, alpha)
        subTextPaint.typeface = keyboard.mediumTypeface
        subTextPaint.textSize = keyboard.spf(10.5f)
        subTextPaint.color = withAlpha(keyboard.secondaryInk, alpha)
        val w1 = textPaint.measureText(primary)
        val w2 = subTextPaint.measureText(rest)
        val total = w1 + w2
        val startX = cx - total * 0.5f
        val fm = textPaint.fontMetrics
        val baseline = cy - (fm.ascent + fm.descent) * 0.5f
        textPaint.textAlign = Paint.Align.LEFT
        subTextPaint.textAlign = Paint.Align.LEFT
        canvas.drawText(primary, startX, baseline, textPaint)
        canvas.drawText(rest, startX + w1, baseline, subTextPaint)
        textPaint.textAlign = Paint.Align.CENTER
        subTextPaint.textAlign = Paint.Align.CENTER
    }

    private fun drawIcon(canvas: Canvas, drawable: Drawable, cx: Float, cy: Float, alpha: Int) {
        val w = drawable.intrinsicWidth
        val h = drawable.intrinsicHeight
        val left = (cx - w * 0.5f).roundToInt()
        val top = (cy - h * 0.5f).roundToInt()
        drawable.setBounds(left, top, left + w, top + h)
        drawable.alpha = alpha
        drawable.draw(canvas)
    }

    private fun withAlpha(color: Int, alpha: Int): Int {
        val baseAlpha = Color.alpha(color)
        val combined = (baseAlpha * alpha) / 255
        return (color and 0x00FFFFFF) or (combined shl 24)
    }
}

internal abstract class VectorGlyphDrawable(private val sizePx: Int) : Drawable() {
    protected var currentAlpha: Int = 255
    override fun getIntrinsicWidth() = sizePx
    override fun getIntrinsicHeight() = sizePx
    override fun setAlpha(alpha: Int) { currentAlpha = alpha }
    override fun setColorFilter(colorFilter: ColorFilter?) {}
    @Suppress("OVERRIDE_DEPRECATION")
    override fun getOpacity() = PixelFormat.TRANSLUCENT
}

internal class ChevronVerticalDrawable(
    private val up: Boolean,
    private val baseColor: Int,
    private val density: Float
) : VectorGlyphDrawable((18 * density).roundToInt()) {
    private val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.STROKE
        strokeWidth = 1.9f * density
        strokeCap = Paint.Cap.ROUND
        strokeJoin = Paint.Join.ROUND
    }
    private val path = Path()

    override fun draw(canvas: Canvas) {
        paint.color = baseColor
        paint.alpha = currentAlpha
        val cx = bounds.exactCenterX()
        val cy = bounds.exactCenterY()
        val dx = 5.2f * density
        val dy = 2.8f * density * if (up) -1f else 1f
        path.reset()
        path.moveTo(cx - dx, cy - dy)
        path.lineTo(cx, cy + dy)
        path.lineTo(cx + dx, cy - dy)
        canvas.drawPath(path, paint)
    }
}

internal class BackspaceDrawable(private val baseColor: Int, private val density: Float) :
    VectorGlyphDrawable((22 * density).roundToInt()) {
    private val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.STROKE
        strokeWidth = 1.65f * density
        strokeCap = Paint.Cap.ROUND
        strokeJoin = Paint.Join.ROUND
    }
    private val outline = Path()

    override fun draw(canvas: Canvas) {
        paint.color = baseColor
        paint.alpha = currentAlpha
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

internal class ShiftDrawable(
    private val baseColor: Int,
    private val active: Boolean,
    private val locked: Boolean,
    private val density: Float
) : VectorGlyphDrawable((20 * density).roundToInt()) {
    private val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = if (active) Paint.Style.FILL_AND_STROKE else Paint.Style.STROKE
        strokeWidth = 1.65f * density
        strokeCap = Paint.Cap.ROUND
        strokeJoin = Paint.Join.ROUND
    }
    private val barPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.STROKE
        strokeWidth = 1.85f * density
        strokeCap = Paint.Cap.ROUND
    }
    private val arrow = Path()

    override fun draw(canvas: Canvas) {
        paint.color = baseColor
        paint.alpha = currentAlpha
        barPaint.color = baseColor
        barPaint.alpha = currentAlpha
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

internal class GlobeDrawable(private val baseColor: Int, private val density: Float) :
    VectorGlyphDrawable((20 * density).roundToInt()) {
    private val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.STROKE
        strokeWidth = 1.45f * density
    }
    private val oval = RectF()

    override fun draw(canvas: Canvas) {
        paint.color = baseColor
        paint.alpha = currentAlpha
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

internal class GridDrawerDrawable(
    private val iconColor: Int,
    private val dotColor: Int?,
    private val density: Float
) : VectorGlyphDrawable((20 * density).roundToInt()) {
    private val stroke = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = iconColor
        style = Paint.Style.STROKE
        strokeWidth = 1.55f * density
    }
    private val dotPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        style = Paint.Style.FILL
    }
    private val rect = RectF()

    override fun draw(canvas: Canvas) {
        val cx = bounds.exactCenterX()
        val cy = bounds.exactCenterY()
        val d = density
        val box = 5.4f * d
        val gap = 2.4f * d
        val r = 1.4f * d
        stroke.color = iconColor
        stroke.alpha = currentAlpha
        val coords = arrayOf(
            -box - gap * 0.5f to -box - gap * 0.5f,
            gap * 0.5f to -box - gap * 0.5f,
            -box - gap * 0.5f to gap * 0.5f,
            gap * 0.5f to gap * 0.5f
        )
        for ((dx, dy) in coords) {
            rect.set(cx + dx, cy + dy, cx + dx + box, cy + dy + box)
            canvas.drawRoundRect(rect, r, r, stroke)
        }
        if (dotColor != null) {
            dotPaint.color = dotColor
            dotPaint.alpha = currentAlpha
            canvas.drawCircle(cx + box + gap * 0.5f + 1.5f * d, cy - box - gap * 0.5f - 0.5f * d, 2.7f * d, dotPaint)
        }
    }
}

internal class KeyboardReturnDrawable(private val baseColor: Int, private val density: Float) :
    VectorGlyphDrawable((20 * density).roundToInt()) {
    private val stroke = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.STROKE
        strokeWidth = 1.55f * density
        strokeCap = Paint.Cap.ROUND
        strokeJoin = Paint.Join.ROUND
    }
    private val fill = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.FILL
    }
    private val rect = RectF()

    override fun draw(canvas: Canvas) {
        stroke.color = baseColor
        stroke.alpha = currentAlpha
        fill.color = baseColor
        fill.alpha = currentAlpha
        val cx = bounds.exactCenterX()
        val cy = bounds.exactCenterY()
        val d = density
        rect.set(cx - 9f * d, cy - 6f * d, cx + 9f * d, cy + 6f * d)
        canvas.drawRoundRect(rect, 2f * d, 2f * d, stroke)
        val dotR = 0.95f * d
        for (i in -2..2) {
            canvas.drawCircle(cx + i * 2.9f * d, cy - 2.3f * d, dotR, fill)
        }
        for (i in -1..1) {
            canvas.drawCircle(cx + i * 3.1f * d, cy + 0.4f * d, dotR, fill)
        }
        canvas.drawLine(cx - 4.2f * d, cy + 3.2f * d, cx + 4.2f * d, cy + 3.2f * d, stroke)
    }
}

internal class SparklesDrawable(private val baseColor: Int, private val density: Float) :
    VectorGlyphDrawable((18 * density).roundToInt()) {
    private val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.FILL
    }
    private val path = Path()

    private fun star(cx: Float, cy: Float, outer: Float, inner: Float) {
        path.reset()
        path.moveTo(cx, cy - outer)
        path.quadTo(cx + inner, cy - inner, cx + outer, cy)
        path.quadTo(cx + inner, cy + inner, cx, cy + outer)
        path.quadTo(cx - inner, cy + inner, cx - outer, cy)
        path.quadTo(cx - inner, cy - inner, cx, cy - outer)
        path.close()
    }

    override fun draw(canvas: Canvas) {
        paint.color = baseColor
        paint.alpha = currentAlpha
        val cx = bounds.exactCenterX()
        val cy = bounds.exactCenterY()
        val d = density
        star(cx - 1.2f * d, cy + 0.8f * d, 6.2f * d, 1.3f * d)
        canvas.drawPath(path, paint)
        star(cx + 5.2f * d, cy - 4.6f * d, 3.0f * d, 0.7f * d)
        canvas.drawPath(path, paint)
    }
}

internal class MicDrawable(private val baseColor: Int, private val density: Float) :
    VectorGlyphDrawable((18 * density).roundToInt()) {
    private val fill = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.FILL
    }
    private val stroke = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.STROKE
        strokeWidth = 1.6f * density
        strokeCap = Paint.Cap.ROUND
    }
    private val rect = RectF()
    private val arc = RectF()

    override fun draw(canvas: Canvas) {
        fill.color = baseColor
        fill.alpha = currentAlpha
        stroke.color = baseColor
        stroke.alpha = currentAlpha
        val cx = bounds.exactCenterX()
        val cy = bounds.exactCenterY()
        val d = density
        rect.set(cx - 2.6f * d, cy - 7.2f * d, cx + 2.6f * d, cy + 1.2f * d)
        canvas.drawRoundRect(rect, 2.6f * d, 2.6f * d, fill)
        arc.set(cx - 5.2f * d, cy - 4.4f * d, cx + 5.2f * d, cy + 4.0f * d)
        canvas.drawArc(arc, 0f, 180f, false, stroke)
        canvas.drawLine(cx, cy + 4.0f * d, cx, cy + 7.2f * d, stroke)
        canvas.drawLine(cx - 2.8f * d, cy + 7.2f * d, cx + 2.8f * d, cy + 7.2f * d, stroke)
    }
}

internal class CloseXDrawable(private val baseColor: Int, private val density: Float) :
    VectorGlyphDrawable((14 * density).roundToInt()) {
    private val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.STROKE
        strokeWidth = 1.65f * density
        strokeCap = Paint.Cap.ROUND
    }

    override fun draw(canvas: Canvas) {
        paint.color = baseColor
        paint.alpha = currentAlpha
        val cx = bounds.exactCenterX()
        val cy = bounds.exactCenterY()
        val r = 3.6f * density
        canvas.drawLine(cx - r, cy - r, cx + r, cy + r, paint)
        canvas.drawLine(cx + r, cy - r, cx - r, cy + r, paint)
    }
}
