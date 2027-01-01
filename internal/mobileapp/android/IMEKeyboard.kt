package dev.mygo

import android.animation.ValueAnimator
import android.content.Context
import android.content.res.ColorStateList
import android.content.res.Configuration
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.Outline
import android.graphics.Paint
import android.graphics.Path
import android.graphics.Rect
import android.graphics.RectF
import android.graphics.Typeface
import android.graphics.drawable.Drawable
import android.graphics.drawable.GradientDrawable
import android.graphics.drawable.InsetDrawable
import android.graphics.drawable.LayerDrawable
import android.graphics.drawable.RippleDrawable
import android.media.AudioManager
import android.os.Build
import android.os.SystemClock
import android.os.VibrationEffect
import android.os.Vibrator
import android.os.VibratorManager
import android.provider.Settings
import android.text.TextUtils
import android.util.TypedValue
import android.view.Gravity
import android.view.HapticFeedbackConstants
import android.view.MotionEvent
import android.view.View
import android.view.ViewOutlineProvider
import android.view.animation.DecelerateInterpolator
import android.view.inputmethod.EditorInfo
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.TextView
import java.util.concurrent.Executors
import kotlin.math.abs
import kotlin.math.hypot
import kotlin.math.roundToInt

internal enum class KeyboardPage {
    LETTERS,
    NUMBERS,
    SYMBOLS,
    NUMPAD
}

internal enum class BodyMode {
    TYPING,
    CANDIDATE_GRID,
    DRAWER,
    VOICE
}

internal class IMEKeyboard(
    private val ime: IMEKeyboardHost,
    val heightPreset: KeyboardHeightPreset = KeyboardHeightPreset.DEFAULT
) : FrameLayout(ime.hostContext) {
    val dark = resources.configuration.uiMode and Configuration.UI_MODE_NIGHT_MASK == Configuration.UI_MODE_NIGHT_YES
    val landscape = resources.configuration.orientation == Configuration.ORIENTATION_LANDSCAPE

    // Mypeless Precision Slate × Mint Wave color palette (aligned 1:1 with theme.go & iOS)
    val canvasBg = Color.parseColor(if (dark) "#0E1219" else "#ECEFF4")
    val deckBg = Color.parseColor(if (dark) "#0E1219" else "#ECEFF4")
    val cardBg = Color.parseColor(if (dark) "#1B2230" else "#FFFFFF")
    val cardBorder = Color.parseColor(if (dark) "#1EF8FAFC" else "#140F172A")
    val hairlineColor = Color.parseColor(if (dark) "#1AF8FAFC" else "#160F172A")
    val ink = Color.parseColor(if (dark) "#F1F5F9" else "#0F172A")
    val secondaryInk = Color.parseColor(if (dark) "#94A3B8" else "#5B677A")
    val normalFace = Color.parseColor(if (dark) "#232B38" else "#FFFFFF")
    val normalPressed = Color.parseColor(if (dark) "#3E4B60" else "#D5DFEC")
    val normalLip = Color.parseColor(if (dark) "#090C11" else "#C4CDD9")
    val popupFace = Color.parseColor(if (dark) "#2D3748" else "#FFFFFF")
    val popupBorder = Color.parseColor(if (dark) "#2EF8FAFC" else "#1F0F172A")
    val specialFace = Color.parseColor(if (dark) "#161C27" else "#D8DFE9")
    val specialPressed = Color.parseColor(if (dark) "#2C374A" else "#BCC7D8")
    val specialLip = Color.parseColor(if (dark) "#090C11" else "#B6C1D1")
    val accent = Color.parseColor(if (dark) "#3B82F6" else "#2563EB")
    val accentPressed = Color.parseColor(if (dark) "#2563EB" else "#1D4ED8")
    val accentLip = Color.parseColor(if (dark) "#1D4ED8" else "#1E40AF")
    val accentOn = Color.parseColor("#FFFFFF")
    val accentText = Color.parseColor(if (dark) "#7DAEFF" else "#2563EB")
    val accentSoft = Color.parseColor(if (dark) "#263B82F6" else "#1A2563EB")

    // Mypeless BrandMark dual-tone + Mint Wave tokens
    val brandPrimary = Color.parseColor(if (dark) "#F1F5F9" else "#1E293B")
    val brandSecondary = Color.parseColor(if (dark) "#94A3B8" else "#64748B")
    val brandWave = Color.parseColor(if (dark) "#2DD4BF" else "#0D9488")

    // Mint Voice capsule & squircle signature tokens
    val voiceMintBg = Color.parseColor(if (dark) "#112A27" else "#E4F6F1")
    val voiceMintBorder = Color.parseColor(if (dark) "#4D2DD4BF" else "#420D9488")
    val voiceMintIcon = Color.parseColor(if (dark) "#2DD4BF" else "#0F766E")
    val voiceMintText = Color.parseColor(if (dark) "#DCFDF7" else "#0F766E")

    // Indigo AI Polish & active host-picker tokens
    val indigo = Color.parseColor(if (dark) "#818CF8" else "#4F46E5")
    val segmentedTrackBg = Color.parseColor(if (dark) "#18FFFFFF" else "#120F172A")
    val segmentedSelectedBg = Color.parseColor(if (dark) "#252E44" else "#FFFFFF")
    val indigoBg = Color.parseColor(if (dark) "#1B2036" else "#EAEFFE")
    val indigoBorder = Color.parseColor(if (dark) "#4D818CF8" else "#3D4F46E5")
    val indigoInk = Color.parseColor(if (dark) "#A5B4FC" else "#4338CA")

    // Soft Squircle icon tile fills for 2x3 drawer cards
    val tileSlateBg = Color.parseColor(if (dark) "#222B3B" else "#EEF2F7")
    val tileBlueBg = Color.parseColor(if (dark) "#182945" else "#E6EFFD")

    val danger = Color.parseColor(if (dark) "#F87171" else "#DC2626")
    val dangerPressed = Color.parseColor(if (dark) "#FCA5A5" else "#B91C1C")
    val dangerLip = Color.parseColor(if (dark) "#C54848" else "#991B1B")
    val dangerOn = Color.parseColor(if (dark) "#220909" else "#FFFFFF")
    val statusOnline = Color.parseColor(if (dark) "#2DD4BF" else "#0D9488")
    val statusScanning = Color.parseColor(if (dark) "#FBBF24" else "#D97706")
    val statusOffline = Color.parseColor(if (dark) "#64748B" else "#94A3B8")
    val rippleNeutral = Color.parseColor(if (dark) "#26F8FAFC" else "#1C0F172A")
    val rippleOnAccent = Color.parseColor(if (dark) "#22000000" else "#2EFFFFFF")
    val mediumTypeface: Typeface = Typeface.create("sans-serif-medium", Typeface.NORMAL)

    // Locked dimensions per active KeyboardHeightPreset (default STANDARD: Portrait 48 + 248 = 296dp; Landscape 38 + 182 = 220dp)
    private val density = resources.displayMetrics.density
    val topStripHeight = IMELayoutSpec.topStripHeightPx(landscape, density, heightPreset)
    val topStripTopPad = IMELayoutSpec.dpToPx(IMELayoutSpec.topStripTopPadDp(landscape, heightPreset), density)
    val unitHeight = IMELayoutSpec.dpToPx(IMELayoutSpec.keyRowDp(landscape, heightPreset), density)
    val keyVerticalInsetPx = dpf(IMELayoutSpec.keyVerticalInsetDp(landscape, heightPreset))
    val bodyBottomPad = IMELayoutSpec.dpToPx(IMELayoutSpec.bodyBottomPadDp(landscape, heightPreset), density)
    val bodyHeight = IMELayoutSpec.bodyHeightPx(landscape, density, heightPreset)
    var secureCollapsed: Boolean = false
        private set
    var onHeightChanged: (() -> Unit)? = null
    val currentHeightPx: Int
        get() = IMELayoutSpec.totalHeightPx(landscape, secureCollapsed, density, preset = heightPreset)

    enum class HapticKind {
        CHAR,
        ACTION,
        LONG_PRESS,
        TICK
    }

    private val audioManager: AudioManager? = context.getSystemService(Context.AUDIO_SERVICE) as? AudioManager
    private val vibrator: Vibrator? by lazy {
        runCatching {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                (context.getSystemService(Context.VIBRATOR_MANAGER_SERVICE) as? VibratorManager)?.defaultVibrator
            } else {
                @Suppress("DEPRECATION")
                context.getSystemService(Context.VIBRATOR_SERVICE) as? Vibrator
            }
        }.getOrNull()
    }
    private val vibratorAvailable: Boolean by lazy {
        runCatching { vibrator?.hasVibrator() == true }.getOrDefault(false)
    }
    private val vibratorHasAmplitude: Boolean by lazy {
        runCatching {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) vibrator?.hasAmplitudeControl() == true else false
        }.getOrDefault(false)
    }
    private var cachedHapticEnabled = true
    private var cachedHapticCheckMs = -10_000L
    private val soundExecutor = Executors.newSingleThreadExecutor()

    private val rootColumn = LinearLayout(context).apply {
        orientation = LinearLayout.VERTICAL
        layoutDirection = View.LAYOUT_DIRECTION_LTR
    }
    val topStrip = TopStrip(this, ime)
    private val bodyHost = FrameLayout(context)
    internal val surface = KeyboardSurface(this, ime)
    val candidateGrid = CandidateGridPanel(this, ime)
    val drawerPanel = LinearLayout(context).apply {
        orientation = LinearLayout.VERTICAL
        setBackgroundColor(canvasBg)
        setPadding(dp(10), dp(4), dp(10), dp(8))
        visibility = GONE
    }
    val voicePanel = LinearLayout(context).apply {
        orientation = LinearLayout.VERTICAL
        setBackgroundColor(canvasBg)
        setPadding(dp(8), dp(6), dp(8), dp(6))
        visibility = GONE
    }
    internal val popupOverlay = KeyPopupOverlay(this)

    var bodyMode: BodyMode = BodyMode.TYPING
        private set
    val isLettersPage: Boolean get() = surface.page == KeyboardPage.LETTERS
    val isNumpadPage: Boolean get() = surface.page == KeyboardPage.NUMPAD
    val isTrackpadActive: Boolean get() = surface.trackpadActive

    init {
        layoutDirection = View.LAYOUT_DIRECTION_LTR
        // Subtle top-only rounded edge + soft top feather for seamless immersion (bottom stays flush with nav bar)
        val topRadiusPx = dpf(IMELayoutSpec.KEYBOARD_TOP_CORNER_RADIUS_DP.toFloat())
        val topRadii = floatArrayOf(
            topRadiusPx, topRadiusPx,
            topRadiusPx, topRadiusPx,
            0f, 0f,
            0f, 0f
        )
        val baseBg = GradientDrawable().apply {
            setColor(canvasBg)
            cornerRadii = topRadii
        }
        val topSheen = GradientDrawable(
            GradientDrawable.Orientation.TOP_BOTTOM,
            intArrayOf(
                Color.parseColor(if (dark) "#10F8FAFC" else "#48FFFFFF"),
                Color.TRANSPARENT
            )
        ).apply {
            cornerRadii = topRadii
        }
        background = LayerDrawable(arrayOf(baseBg, topSheen)).apply {
            setLayerGravity(1, Gravity.TOP or Gravity.FILL_HORIZONTAL)
            setLayerHeight(1, dp(8))
        }
        outlineProvider = object : ViewOutlineProvider() {
            override fun getOutline(view: View, outline: Outline) {
                val r = topRadiusPx.roundToInt().coerceAtLeast(0)
                outline.setRoundRect(0, 0, view.width, view.height + r, topRadiusPx)
            }
        }
        clipToOutline = true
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

    private fun isHapticEnabled(): Boolean {
        val now = SystemClock.uptimeMillis()
        if (now - cachedHapticCheckMs >= 1000L) {
            cachedHapticCheckMs = now
            cachedHapticEnabled = runCatching {
                @Suppress("DEPRECATION")
                Settings.System.getInt(
                    context.contentResolver,
                    Settings.System.HAPTIC_FEEDBACK_ENABLED,
                    1
                ) != 0
            }.getOrDefault(true)
        }
        return cachedHapticEnabled
    }

    /**
     * Unified tiered linear-motor haptic feedback:
     * - API 29+: prefers VibrationEffect.EFFECT_TICK (char) or crisp short one-shot impulse
     *   (9ms/55 char fallback, 12ms/80 action keys), catching SecurityException gracefully.
     * - Respects system haptic toggle; fallback uses FLAG_IGNORE_VIEW_SETTING for OEM ROMs.
     */
    fun performKeyHaptic(kind: HapticKind, hostView: View = this) {
        if (!isHapticEnabled()) return
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q && vibratorAvailable) {
            val vib = vibrator
            if (vib != null) {
                val handled = runCatching {
                    val effect = when (kind) {
                        HapticKind.CHAR -> {
                            val tickSupported = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                                vib.areAllEffectsSupported(VibrationEffect.EFFECT_TICK) !=
                                    Vibrator.VIBRATION_EFFECT_SUPPORT_NO
                            } else {
                                true
                            }
                            if (tickSupported) {
                                VibrationEffect.createPredefined(VibrationEffect.EFFECT_TICK)
                            } else if (vibratorHasAmplitude) {
                                VibrationEffect.createOneShot(9L, 55)
                            } else {
                                VibrationEffect.createOneShot(9L, VibrationEffect.DEFAULT_AMPLITUDE)
                            }
                        }
                        HapticKind.ACTION -> {
                            if (vibratorHasAmplitude) {
                                VibrationEffect.createOneShot(12L, 80)
                            } else {
                                VibrationEffect.createPredefined(VibrationEffect.EFFECT_CLICK)
                            }
                        }
                        HapticKind.LONG_PRESS -> VibrationEffect.createPredefined(VibrationEffect.EFFECT_HEAVY_CLICK)
                        HapticKind.TICK -> VibrationEffect.createPredefined(VibrationEffect.EFFECT_TICK)
                    }
                    vib.vibrate(effect)
                    true
                }.getOrDefault(false)
                if (handled) return
            }
        }
        val constant = when (kind) {
            HapticKind.CHAR, HapticKind.ACTION -> HapticFeedbackConstants.KEYBOARD_TAP
            HapticKind.LONG_PRESS -> HapticFeedbackConstants.LONG_PRESS
            HapticKind.TICK -> if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O_MR1) {
                HapticFeedbackConstants.TEXT_HANDLE_MOVE
            } else {
                HapticFeedbackConstants.CLOCK_TICK
            }
        }
        hostView.performHapticFeedback(constant, HapticFeedbackConstants.FLAG_IGNORE_VIEW_SETTING)
    }

    fun playKeySound(effect: Int = AudioManager.FX_KEYPRESS_STANDARD) {
        val mgr = audioManager ?: return
        if (!soundExecutor.isShutdown) {
            runCatching {
                soundExecutor.execute {
                    runCatching { mgr.playSoundEffect(effect) }
                }
            }
        }
    }

    fun hairline() = View(context).apply { setBackgroundColor(hairlineColor) }

    fun dotDrawable(color: Int, sizeDp: Int = 7) = GradientDrawable().apply {
        shape = GradientDrawable.OVAL
        setColor(color)
        val px = dp(sizeDp)
        setBounds(0, 0, px, px)
    }

    fun cardDrawable(
        fill: Int = cardBg,
        border: Int = cardBorder,
        radiusDp: Int = 14,
        borderWidthDp: Float = 0.75f
    ) = GradientDrawable().apply {
        cornerRadius = dpf(radiusDp.toFloat())
        setColor(fill)
        if (border != Color.TRANSPARENT) setStroke(dpf(borderWidthDp).toInt().coerceAtLeast(1), border)
    }

    fun flatRipple(
        fill: Int = Color.TRANSPARENT,
        radiusDp: Number = 10,
        hInsetDp: Float = 2f,
        vInsetDp: Float = 4f,
        border: Int = Color.TRANSPARENT,
        ripple: Int = rippleNeutral,
        borderWidthDp: Float = 0.75f
    ): Drawable {
        val r = dpf(radiusDp.toFloat())
        val content = GradientDrawable().apply {
            cornerRadius = r
            setColor(fill)
            if (border != Color.TRANSPARENT) setStroke(dpf(borderWidthDp).toInt().coerceAtLeast(1), border)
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

    fun label(title: CharSequence) = TextView(context).apply {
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
                performKeyHaptic(HapticKind.CHAR, this)
                playKeySound(AudioManager.FX_KEYPRESS_STANDARD)
                action()
            }
        }
        parent.addView(btn, LinearLayout.LayoutParams(0, -1, weight))
        return btn
    }

    fun reset(info: EditorInfo, profile: InputFieldProfile, oneHandedMode: OneHandedMode) {
        surface.reset(info, profile, oneHandedMode)
        setBodyMode(BodyMode.TYPING)
    }

    fun setOneHandedMode(mode: OneHandedMode) {
        surface.setOneHandedMode(mode)
    }

    fun openNumpad() {
        surface.openNumpad()
    }

    fun openLetters() {
        surface.openLetters()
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
        onHeightChanged?.invoke()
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

    fun syncComposingState() {
        surface.syncComposingLeftKeyInPlace()
    }

    fun syncAutoCapitalizeOnSelectionMove() {
        surface.onSelectionMoved()
    }

    fun stopAllRepeats() {
        surface.cancelActiveTouches()
        candidateGrid.stopDeleteRepeat()
        popupOverlay.clearAll()
    }

    fun cleanup() {
        stopAllRepeats()
        surface.cleanup()
        topStrip.clearInlineAutofill()
        candidateGrid.animate().cancel()
        soundExecutor.shutdownNow()
    }

    fun mapSurfaceRectToRoot(src: RectF, dst: RectF) {
        dst.set(src)
        val topOffset = if (secureCollapsed) 0 else topStripHeight
        dst.offset(0f, topOffset.toFloat())
    }
}

/**
 * Full-surface multi-touch keyboard engine (v3):
 * - Zero View-tree rebuilds on Shift/case bounce-back, composing `⇧`/`'` swap, or page switch.
 * - Multi-touch Rollover: pressing finger B immediately commits finger A's character/space key.
 * - Compound `[，/。]` key: tap for `，` (`,`), swipe up (`dy <= -16dp`) for `。` (`.`) with live popup flip.
 * - Clean bottom row `[123] [，/。] [space] [中⇄英] [Return]` with 380ms long-press on `[中⇄英]` for IME picker.
 * - Clean symmetric `⇧` in Chinese idle mode (single-tap uppercase English initial), auto-switching to `'` only while composing.
 * - English sentence-start auto-capitalization + 400ms double-space period.
 * - One-handed compact keyboard layout with side restore & flip buttons inside locked height.
 * - 340ms Spacebar Trackpad + 380ms two-stage accelerated Backspace.
 */
internal class KeyboardSurface(
    private val keyboard: IMEKeyboard,
    private val ime: IMEKeyboardHost
) : View(ime.hostContext) {
    private enum class KeyKind {
        CHAR,
        COMPOUND_PUNCT,
        SHIFT,
        APOSTROPHE,
        BACKSPACE,
        PAGE_NUMBERS,
        PAGE_LETTERS,
        PAGE_SYMBOLS,
        LANG_TOGGLE,
        SPACE,
        RETURN,
        ONE_HAND_EXPAND,
        ONE_HAND_FLIP
    }

    private data class KeySpec(
        val id: Int,
        var kind: KeyKind,
        var value: String,
        var label: String,
        var secondaryLabel: String = "",
        val row: Int,
        val weight: Float,
        val control: Boolean,
        var highlighted: Boolean = false,
        val allowPopup: Boolean = true,
        val visualRect: RectF = RectF(),
        val hitRect: RectF = RectF()
    ) {
        val isChar: Boolean get() = kind == KeyKind.CHAR || kind == KeyKind.APOSTROPHE
        val showsPopup: Boolean get() = (kind == KeyKind.CHAR || kind == KeyKind.COMPOUND_PUNCT) && allowPopup
    }

    private data class PointerTrack(
        val pointerId: Int,
        val seq: Long,
        val startKey: KeySpec,
        var currentKey: KeySpec?,
        val downX: Float,
        val downY: Float,
        var lastX: Float,
        var lastY: Float,
        var lastTimeMs: Long,
        var committed: Boolean = false,
        var cancelledByDragOut: Boolean = false,
        var movedTooFarForHold: Boolean = false,
        var compoundSwipedUp: Boolean = false
    )

    var page: KeyboardPage = KeyboardPage.LETTERS
        private set
    private var profile: InputFieldProfile = InputFieldProfile.classify(0)
    private var oneHandedMode: OneHandedMode = OneHandedMode.NORMAL
    private var shift = false
    private var locked = false
    private var lastShiftMs = 0L
    private var lastSingleSpaceMs = 0L
    private var lastLetterKeyMs = 0L
    private var enterTitle = "换行"
    private var lastChinese = true
    private var lastSecure = false
    private var lastDisablePinyin = false

    private val keys = ArrayList<KeySpec>(44)
    private val activePointers = LinkedHashMap<Int, PointerTrack>(4)
    private val releaseTrailMs = 80L
    // Per-key release uptimeMillis driving smooth 80ms easeOut press trail after release or rollover.
    private val keyReleaseTimes = HashMap<Int, Long>(8)
    private var nextPointerSeq = 0L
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
        if (keyboard.bodyMode != BodyMode.TYPING) return@Runnable
        lastSingleSpaceMs = 0L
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

    // Long-press `[中⇄英]` (380ms) -> open Android system IME picker
    private var langLongPressPointerId = -1
    private val langLongPressRunnable = Runnable {
        val track = activePointers[langLongPressPointerId] ?: return@Runnable
        if (track.committed || track.movedTooFarForHold || track.startKey.kind != KeyKind.LANG_TOGGLE) return@Runnable
        track.committed = true
        langLongPressPointerId = -1
        keyboard.performKeyHaptic(IMEKeyboard.HapticKind.LONG_PRESS, this)
        cancelActiveTouches()
        ime.showSystemImePicker()
    }

    // Two-stage accelerated backspace (380ms initial delay -> 85ms x 8 -> 40ms)
    private var deletePointerId = -1
    private var deleteRepeatCount = 0
    private val repeatDeleteRunnable = object : Runnable {
        override fun run() {
            if (deletePointerId < 0) return
            keyboard.performKeyHaptic(IMEKeyboard.HapticKind.CHAR, this@KeyboardSurface)
            ime.dismissVoiceRevertOffer()
            ime.imeBackspace()
            deleteRepeatCount++
            val nextDelay = if (deleteRepeatCount >= 8) 40L else 85L
            postDelayed(this, nextDelay)
        }
    }

    // Pre-allocated paints & vector icons for zero-GC 120Hz drawing
    private val facePaint = Paint(Paint.ANTI_ALIAS_FLAG)
    private val lipPaint = Paint(Paint.ANTI_ALIAS_FLAG)
    private val spaceBarPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        style = Paint.Style.FILL
    }
    private val textPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        textAlign = Paint.Align.CENTER
    }
    private val subTextPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        textAlign = Paint.Align.CENTER
    }
    private val langArrowPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        style = Paint.Style.STROKE
        strokeCap = Paint.Cap.ROUND
        strokeJoin = Paint.Join.ROUND
    }
    private val langArrowPath = Path()
    private val backspaceDrawable = BackspaceDrawable(keyboard.ink, keyboard.dpf(1f))
    private val shiftIdleDrawable = ShiftDrawable(keyboard.ink, active = false, locked = false, keyboard.dpf(1f))
    private val shiftActiveDrawable = ShiftDrawable(keyboard.accentOn, active = true, locked = false, keyboard.dpf(1f))
    private val shiftLockedDrawable = ShiftDrawable(keyboard.accentOn, active = true, locked = true, keyboard.dpf(1f))
    private val expandOneHandDrawable = ExpandArrowsDrawable(keyboard.secondaryInk, keyboard.dpf(1f))
    private val flipRightDrawable = SwapSideDrawable(toRight = true, keyboard.secondaryInk, keyboard.dpf(1f))
    private val flipLeftDrawable = SwapSideDrawable(toRight = false, keyboard.secondaryInk, keyboard.dpf(1f))

    init {
        isClickable = true
        isFocusable = false
        contentDescription = "Mypeless 键盘"
        rebuildKeySpecs()
    }

    fun reset(info: EditorInfo, fieldProfile: InputFieldProfile, mode: OneHandedMode) {
        cancelActiveTouches()
        profile = fieldProfile
        oneHandedMode = mode
        page = if (fieldProfile.initialMode == InitialKeyboardMode.NUMPAD) {
            KeyboardPage.NUMPAD
        } else {
            KeyboardPage.LETTERS
        }
        shift = false
        locked = false
        lastShiftMs = 0L
        lastSingleSpaceMs = 0L
        enterTitle = resolveEnterTitle(info)
        rebuildKeySpecs()
        refreshAutoCapitalize()
    }

    fun setOneHandedMode(mode: OneHandedMode) {
        if (oneHandedMode == mode) return
        cancelActiveTouches()
        oneHandedMode = mode
        rebuildKeySpecs()
    }

    fun openNumpad() {
        changePage(KeyboardPage.NUMPAD)
    }

    fun openLetters() {
        changePage(KeyboardPage.LETTERS)
    }

    fun syncLanguageAndAction() {
        val chinese = ime.imeSession.chinese
        val secure = ime.imeSession.secure
        val disablePinyin = profile.disablePinyin
        val nextEnter = resolveEnterTitle(ime.currentEditorInfo)
        if (chinese != lastChinese || secure != lastSecure || disablePinyin != lastDisablePinyin || nextEnter != enterTitle) {
            enterTitle = nextEnter
            rebuildKeySpecs()
        } else {
            syncComposingLeftKeyInPlace()
            updateCaseInPlace()
        }
    }

    /**
     * Dynamically toggles Row 2's left key between symmetric Shift (`⇧`) and syllable separator (`'`)
     * in-place without rebuilding keys or disrupting active multi-touch pointers.
     */
    fun syncComposingLeftKeyInPlace() {
        if (page != KeyboardPage.LETTERS) return
        val wantApostrophe = IMEKeyboardLayoutSpec.shouldShowApostropheLeftKey(
            chinese = ime.imeSession.chinese,
            composing = ime.imeSession.composing
        )
        val leftKey = keys.firstOrNull { it.row == 2 && (it.kind == KeyKind.SHIFT || it.kind == KeyKind.APOSTROPHE) }
            ?: return
        val targetKind = if (wantApostrophe) KeyKind.APOSTROPHE else KeyKind.SHIFT
        if (leftKey.kind != targetKind) {
            leftKey.kind = targetKind
            if (wantApostrophe) {
                leftKey.value = "'"
                leftKey.label = "'"
                leftKey.highlighted = false
                if (shift && !locked) {
                    shift = false
                }
            } else {
                leftKey.value = ""
                leftKey.label = ""
                leftKey.highlighted = shift
            }
            layoutKeyRects()
            updateCaseInPlace()
        }
    }

    fun onSelectionMoved() {
        lastSingleSpaceMs = 0L
        refreshAutoCapitalize()
    }

    private fun refreshAutoCapitalize() {
        if (page != KeyboardPage.LETTERS || locked) return
        val session = ime.imeSession
        if (!IMEKeyboardLayoutSpec.allowsEnglishAssist(session.chinese, profile, session.composing)) return
        val shouldCap = IMEKeyboardLayoutSpec.shouldAutoCapitalize(ime.imeTextBeforeCursor(16))
        if (shift != shouldCap) {
            shift = shouldCap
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
        keyReleaseTimes.clear()
        val letters = page == KeyboardPage.LETTERS
        val chineseSession = ime.imeSession.chinese
        val composing = ime.imeSession.composing
        val secure = ime.imeSession.secure
        val disablePinyin = profile.disablePinyin
        lastChinese = chineseSession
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

            val digitW = 1.25f
            val sideW = 1.15f
            for (d in listOf("1", "2", "3")) {
                keys.add(KeySpec(id++, KeyKind.CHAR, d, d, row = 0, weight = digitW, control = false, allowPopup = false))
            }
            keys.add(KeySpec(id++, KeyKind.BACKSPACE, "", "", row = 0, weight = sideW, control = true, allowPopup = false))
            for (d in listOf("4", "5", "6")) {
                keys.add(KeySpec(id++, KeyKind.CHAR, d, d, row = 1, weight = digitW, control = false, allowPopup = false))
            }
            keys.add(KeySpec(id++, KeyKind.CHAR, rightRow1, rightRow1, row = 1, weight = sideW, control = true, allowPopup = false))
            for (d in listOf("7", "8", "9")) {
                keys.add(KeySpec(id++, KeyKind.CHAR, d, d, row = 2, weight = digitW, control = false, allowPopup = false))
            }
            keys.add(KeySpec(id++, KeyKind.CHAR, rightRow2, rightRow2, row = 2, weight = sideW, control = true, allowPopup = false))
            keys.add(KeySpec(id++, KeyKind.PAGE_LETTERS, "", "ABC", row = 3, weight = digitW, control = true, allowPopup = false))
            keys.add(KeySpec(id++, KeyKind.CHAR, "0", "0", row = 3, weight = digitW, control = false, allowPopup = false))
            keys.add(KeySpec(id++, KeyKind.CHAR, bottomSymbol, bottomSymbol, row = 3, weight = digitW, control = false, allowPopup = false))
            keys.add(KeySpec(id++, KeyKind.RETURN, "\n", enterTitle, row = 3, weight = sideW, control = true, highlighted = true, allowPopup = false))

            addOneHandedRailKeysIfNeeded(id)
            layoutKeyRects()
            invalidate()
            return
        }

        val pageRows: List<List<String>> = when (page) {
            KeyboardPage.LETTERS -> IMEKeyboardLayoutSpec.lettersRows()
            KeyboardPage.NUMBERS -> IMEKeyboardLayoutSpec.numbersRows(chineseSession)
            KeyboardPage.SYMBOLS -> IMEKeyboardLayoutSpec.symbolsRows(chineseSession)
            KeyboardPage.NUMPAD -> emptyList()
        }

        pageRows.forEachIndexed { rowIdx, tokens ->
            if (rowIdx == 2) {
                when (page) {
                    KeyboardPage.LETTERS -> if (IMEKeyboardLayoutSpec.shouldShowApostropheLeftKey(chineseSession, composing)) {
                        keys.add(KeySpec(id++, KeyKind.APOSTROPHE, "'", "'", row = rowIdx, weight = 1.48f, control = true))
                    } else {
                        keys.add(KeySpec(id++, KeyKind.SHIFT, "", "", row = rowIdx, weight = 1.48f, control = true, highlighted = shift))
                    }
                    KeyboardPage.NUMBERS -> keys.add(KeySpec(id++, KeyKind.PAGE_SYMBOLS, "", "#+=", row = rowIdx, weight = 1.48f, control = true))
                    KeyboardPage.SYMBOLS -> keys.add(KeySpec(id++, KeyKind.PAGE_NUMBERS, "", "123", row = rowIdx, weight = 1.48f, control = true))
                    KeyboardPage.NUMPAD -> Unit
                }
            }
            val tokenWeight = when {
                rowIdx == 2 && tokens.size == 5 -> 1.40f
                rowIdx == 2 && tokens.size == 9 -> 0.78f
                else -> 1f
            }
            for (token in tokens) {
                val s = if (letters && shift && token.length == 1 && token[0].isLetter()) {
                    token.uppercase()
                } else {
                    token
                }
                keys.add(KeySpec(id++, KeyKind.CHAR, s, s, row = rowIdx, weight = tokenWeight, control = false))
            }
            if (rowIdx == 2) {
                keys.add(KeySpec(id++, KeyKind.BACKSPACE, "", "", row = rowIdx, weight = 1.48f, control = true))
            }
        }

        // Bottom row (row 3): [123/ABC] [，/。] [Space] [中⇄英] [Return]
        val showLangToggle = !secure && !disablePinyin
        val compound = IMEKeyboardLayoutSpec.compoundPunctuation(chineseSession)
        keys.add(
            KeySpec(
                id++,
                if (letters) KeyKind.PAGE_NUMBERS else KeyKind.PAGE_LETTERS,
                "",
                if (letters) "123" else "ABC",
                row = 3,
                weight = 1.42f,
                control = true
            )
        )
        keys.add(
            KeySpec(
                id++,
                KeyKind.COMPOUND_PUNCT,
                compound.primary,
                compound.primary,
                secondaryLabel = compound.secondary,
                row = 3,
                weight = 1.05f,
                control = false
            )
        )
        keys.add(
            KeySpec(
                id++,
                KeyKind.SPACE,
                " ",
                "",
                row = 3,
                weight = if (showLangToggle) 4.35f else 5.63f,
                control = false
            )
        )
        if (showLangToggle) {
            keys.add(
                KeySpec(
                    id++,
                    KeyKind.LANG_TOGGLE,
                    "",
                    if (chineseSession) "中" else "英",
                    secondaryLabel = if (chineseSession) "英" else "中",
                    row = 3,
                    weight = 1.28f,
                    control = false
                )
            )
        }
        keys.add(
            KeySpec(
                id++,
                KeyKind.RETURN,
                "\n",
                enterTitle,
                row = 3,
                weight = 1.90f,
                control = true,
                highlighted = true
            )
        )

        addOneHandedRailKeysIfNeeded(id)
        layoutKeyRects()
        invalidate()
    }

    private fun addOneHandedRailKeysIfNeeded(startId: Int) {
        if (oneHandedMode == OneHandedMode.NORMAL) return
        keys.add(
            KeySpec(
                id = startId,
                kind = KeyKind.ONE_HAND_EXPAND,
                value = "",
                label = "",
                row = -1,
                weight = 1f,
                control = true,
                allowPopup = false
            )
        )
        keys.add(
            KeySpec(
                id = startId + 1,
                kind = KeyKind.ONE_HAND_FLIP,
                value = "",
                label = "",
                row = -1,
                weight = 1f,
                control = true,
                allowPopup = false
            )
        )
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
        updateSystemGestureExclusion(w, h)
    }

    private fun updateSystemGestureExclusion(w: Int, h: Int) {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.Q) return
        if (w <= 0 || h <= 0) {
            systemGestureExclusionRects = emptyList()
            return
        }
        val bands = IMELayoutSpec.computeSystemGestureExclusionRects(
            widthPx = w,
            heightPx = h,
            density = resources.displayMetrics.density
        )
        systemGestureExclusionRects = bands.map { Rect(it.left, it.top, it.right, it.bottom) }
    }

    private fun layoutKeyRects() {
        val totalW = width.toFloat()
        val h = height.toFloat()
        if (totalW <= 0f || h <= 0f) return
        val density = resources.displayMetrics.density
        val span = IMELayoutSpec.computeOneHandedSpan(totalW, oneHandedMode, density)
        val contentLeft = span.contentLeftPx
        val contentRight = span.contentRightPx
        val contentW = span.contentWidthPx

        val rowH = ((h - keyboard.bodyBottomPad).coerceAtLeast(1f)) / 4f
        val hInset = keyboard.dpf(if (span.active) 2.0f else 2.5f)
        val vInset = keyboard.keyVerticalInsetPx
        val outerEdgeInset = keyboard.dpf(3f)
        val expandTolerance = keyboard.dpf(3f)
        val letters = page == KeyboardPage.LETTERS

        for (rowIdx in 0..3) {
            val rowKeys = keys.filter { it.row == rowIdx }
            if (rowKeys.isEmpty()) continue
            val totalWeight = rowKeys.sumOf { it.weight.toDouble() }.toFloat()
            val rowTop = rowIdx * rowH
            val rowBottom = if (rowIdx == 3) h else rowTop + rowH
            val sideIndent = if (letters && rowIdx == 1) contentW * 0.05f else 0f
            val usableW = (contentW - sideIndent * 2f - outerEdgeInset * 2f).coerceAtLeast(1f)
            var x = contentLeft + sideIndent + outerEdgeInset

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
                // Edge-to-edge zero dead zone hit boxes within active keyboard span
                val hitLeft = if (idx == 0) contentLeft else left
                val hitRight = if (idx == rowKeys.lastIndex) contentRight else right
                key.hitRect.set(hitLeft, rowTop, hitRight, rowBottom)
                x = right
            }

            // Expand letter hit boxes 3dp toward adjacent function keys on row 2
            if (page != KeyboardPage.NUMPAD && rowIdx == 2 && rowKeys.size >= 3) {
                val leftFn = rowKeys.first()
                val firstLetter = rowKeys[1]
                val lastLetter = rowKeys[rowKeys.lastIndex - 1]
                val rightFn = rowKeys.last()
                if (firstLetter.kind == KeyKind.CHAR &&
                    IMEKeyboardLayoutSpec.shouldExpandRow2LeftLetter(
                        leftIsControl = leftFn.control,
                        leftIsApostrophe = leftFn.kind == KeyKind.APOSTROPHE
                    )
                ) {
                    leftFn.hitRect.right -= expandTolerance
                    firstLetter.hitRect.left -= expandTolerance
                }
                if (lastLetter.kind == KeyKind.CHAR && rightFn.control) {
                    lastLetter.hitRect.right += expandTolerance
                    rightFn.hitRect.left += expandTolerance
                }
            }
        }

        // Layout one-handed side rail controls (Expand + Flip) inside [railLeftPx, railRightPx]
        if (span.active && span.railWidthPx > 0f) {
            val expandKey = keys.firstOrNull { it.kind == KeyKind.ONE_HAND_EXPAND }
            val flipKey = keys.firstOrNull { it.kind == KeyKind.ONE_HAND_FLIP }
            val railCenterX = (span.railLeftPx + span.railRightPx) * 0.5f
            val btnSize = minOf(span.railWidthPx - keyboard.dpf(14f), keyboard.dpf(42f)).coerceAtLeast(keyboard.dpf(32f))
            val halfBtn = btnSize * 0.5f
            val midY = (h - keyboard.bodyBottomPad) * 0.5f
            val topCenterY = midY - btnSize * 0.72f
            val botCenterY = midY + btnSize * 0.72f

            expandKey?.let {
                it.visualRect.set(railCenterX - halfBtn, topCenterY - halfBtn, railCenterX + halfBtn, topCenterY + halfBtn)
                it.hitRect.set(span.railLeftPx, 0f, span.railRightPx, midY)
            }
            flipKey?.let {
                it.visualRect.set(railCenterX - halfBtn, botCenterY - halfBtn, railCenterX + halfBtn, botCenterY + halfBtn)
                it.hitRect.set(span.railLeftPx, midY, span.railRightPx, h)
            }
        }
    }

    private fun hitTest(x: Float, y: Float): KeySpec? {
        if (keys.isEmpty() || width <= 0 || height <= 0) return null
        val clampedX = x.coerceIn(0f, width - 0.5f)
        val clampedY = y.coerceIn(0f, height - 0.5f)

        // Key-face invariant: any tap directly inside a keycap's visualRect ALWAYS hits that key
        // with zero thumb Y bias and zero pinyin continuation bias.
        for (key in keys) {
            if (key.visualRect.contains(clampedX, clampedY)) {
                return key
            }
        }

        var hit: KeySpec? = null
        for (key in keys) {
            if (key.hitRect.contains(clampedX, clampedY)) {
                hit = key
                break
            }
        }

        // Preserve one-handed side rail gaps cleanly without snapping across to letter keys.
        if (hit != null && hit.row == -1) return hit

        if (page == KeyboardPage.LETTERS) {
            // Preserve Row 1 outer 5% indent margins for `a` and `l` when vertically aligned with Row 1.
            if (hit != null && hit.row == 1 && hit.isChar &&
                clampedY >= hit.visualRect.top && clampedY <= hit.visualRect.bottom &&
                (clampedX < hit.visualRect.left || clampedX > hit.visualRect.right)
            ) {
                return hit
            }

            // Inter-key visual gap: apply -2.0dp thumb parallax Y bias + 2D distance to visualRect.
            val density = resources.displayMetrics.density
            val adjY = (clampedY + keyboard.dpf(IMEKeyboardLayoutSpec.THUMB_Y_BIAS_DP)).coerceIn(0f, height - 0.5f)
            var geomBest: KeySpec? = null
            var geomBestDist = Float.MAX_VALUE
            var geomBestCenterDist = Float.MAX_VALUE
            for (k in keys) {
                if (k.row !in 0..3) continue
                val r = k.visualRect
                val d = IMEKeyboardLayoutSpec.distanceToRect(clampedX, adjY, r.left, r.top, r.right, r.bottom)
                val cd = hypot((clampedX - r.centerX()).toDouble(), (adjY - r.centerY()).toDouble()).toFloat()
                if (d < geomBestDist - 0.001f || (abs(d - geomBestDist) <= 0.001f && cd < geomBestCenterDist)) {
                    geomBestDist = d
                    geomBestCenterDist = cd
                    geomBest = k
                }
            }

            // Apply -4.5dp Mandarin pinyin continuation weighting strictly inside letter-to-letter gaps.
            if (geomBest != null && geomBest.row in 0..2 && geomBest.kind == KeyKind.CHAR &&
                ime.imeSession.chinese && geomBest.value.length == 1
            ) {
                val mask = PinyinContinuationSpec.validContinuationMask(ime.imeSession.raw)
                if (mask != 0) {
                    val maxCandidateDist = geomBestDist + IMEKeyboardLayoutSpec.PINYIN_GAP_BIAS_DP * density + 2f * density
                    var weightedBest = geomBest
                    var weightedBestScore = IMEKeyboardLayoutSpec.effectiveGapDistance(
                        rawDistPx = geomBestDist,
                        letter = geomBest.value[0],
                        chinesePinyinActive = true,
                        continuationMask = mask,
                        density = density
                    )
                    var weightedBestCenterDist = geomBestCenterDist
                    for (k in keys) {
                        if (k.row !in 0..2 || k.kind != KeyKind.CHAR || k.value.length != 1) continue
                        val r = k.visualRect
                        val d = IMEKeyboardLayoutSpec.distanceToRect(clampedX, adjY, r.left, r.top, r.right, r.bottom)
                        if (d > maxCandidateDist) continue
                        val score = IMEKeyboardLayoutSpec.effectiveGapDistance(
                            rawDistPx = d,
                            letter = k.value[0],
                            chinesePinyinActive = true,
                            continuationMask = mask,
                            density = density
                        )
                        val cd = hypot((clampedX - r.centerX()).toDouble(), (adjY - r.centerY()).toDouble()).toFloat()
                        if (score < weightedBestScore - 0.001f ||
                            (abs(score - weightedBestScore) <= 0.001f && cd < weightedBestCenterDist)
                        ) {
                            weightedBestScore = score
                            weightedBestCenterDist = cd
                            weightedBest = k
                        }
                    }
                    return weightedBest
                }
            }
            if (geomBest != null) return geomBest
        }

        if (hit != null) return hit
        // Same-row nearest-key fallback within the active span so seam taps never drop.
        val rowH = ((height - keyboard.bodyBottomPad).coerceAtLeast(1)).toFloat() / 4f
        val rowIdx = (clampedY / rowH).toInt().coerceIn(0, 3)
        return keys.filter { it.row == rowIdx }
            .minByOrNull { abs(it.hitRect.centerX() - clampedX) }
    }

    /**
     * Zero-silent-drop guard for bottom-row `123` / `中⇄英` immediately after a letter key.
     * Any tap inside `key.visualRect` ALWAYS fires immediately; only a composing tap strictly
     * inside the top visual gap within 70ms redirects upward to the Row 2 character key
     * directly above (falling back to [key] when that slot is not a character key).
     */
    private fun resolveFastTypingSwitchKey(key: KeySpec, x: Float, y: Float, nowMs: Long): KeySpec {
        val isPageSwitch = page == KeyboardPage.LETTERS &&
            (key.kind == KeyKind.PAGE_NUMBERS || key.kind == KeyKind.PAGE_SYMBOLS)
        val isSwitch = key.kind == KeyKind.LANG_TOGGLE || isPageSwitch
        if (!isSwitch) return key
        val elapsed = if (lastLetterKeyMs > 0L) nowMs - lastLetterKeyMs else Long.MAX_VALUE
        if (!IMEKeyboardLayoutSpec.shouldRedirectFastTypingSwitchToRow2(
                elapsedSinceLetterMs = elapsed,
                composing = ime.imeSession.composing,
                y = y,
                visualTop = key.visualRect.top
            )
        ) {
            return key
        }
        val row2Above = keys.firstOrNull { it.row == 2 && x >= it.hitRect.left && x < it.hitRect.right }
            ?: keys.filter { it.row == 2 }.minByOrNull { abs(it.hitRect.centerX() - x) }
        return if (row2Above != null && row2Above.kind == KeyKind.CHAR) row2Above else key
    }

    private fun activeCompoundSwipeTrack(key: KeySpec): PointerTrack? {
        if (key.kind != KeyKind.COMPOUND_PUNCT) return null
        for (track in activePointers.values) {
            if (!track.committed && track.currentKey === key && track.compoundSwipedUp) return track
        }
        return null
    }

    private fun startKeyTrail(key: KeySpec?, nowMs: Long = SystemClock.uptimeMillis()) {
        if (key == null) return
        keyReleaseTimes[key.id] = nowMs
    }

    private fun isKeyPressed(key: KeySpec): Boolean {
        if (trackpadActive) return false
        for (track in activePointers.values) {
            val activeBack = key.kind == KeyKind.BACKSPACE && track.pointerId == deletePointerId && !track.cancelledByDragOut
            if ((!track.committed && track.currentKey === key) || activeBack) return true
        }
        return false
    }

    private fun keyPressAmount(key: KeySpec, nowMs: Long): Float {
        if (trackpadActive) return 0f
        if (isKeyPressed(key)) return 1f
        val releasedAt = keyReleaseTimes[key.id] ?: return 0f
        val elapsed = nowMs - releasedAt
        if (elapsed < 0L) return 1f
        if (elapsed >= releaseTrailMs) return 0f
        val u = elapsed.toFloat() / releaseTrailMs.toFloat()
        val inv = 1f - u
        return inv * inv * inv
    }

    private fun lerpColor(from: Int, to: Int, t: Float): Int {
        if (t <= 0f) return from
        if (t >= 1f) return to
        val a = (Color.alpha(from) + (Color.alpha(to) - Color.alpha(from)) * t).roundToInt()
        val r = (Color.red(from) + (Color.red(to) - Color.red(from)) * t).roundToInt()
        val g = (Color.green(from) + (Color.green(to) - Color.green(from)) * t).roundToInt()
        val b = (Color.blue(from) + (Color.blue(to) - Color.blue(from)) * t).roundToInt()
        return Color.argb(a, r, g, b)
    }

    private fun hapticFor(key: KeySpec): IMEKeyboard.HapticKind = when (key.kind) {
        KeyKind.BACKSPACE, KeyKind.SPACE, KeyKind.RETURN -> IMEKeyboard.HapticKind.ACTION
        else -> IMEKeyboard.HapticKind.CHAR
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
                val downNowMs = SystemClock.uptimeMillis()
                if (trackpadActive) return true // Ignore secondary fingers while gliding cursor
                val rawHit = hitTest(x, y) ?: return true
                val key = resolveFastTypingSwitchKey(rawHit, x, y, downNowMs)

                // Cancel before key-up so an in-flight rewrite cannot win the race with typing.
                if (key.isChar || key.kind == KeyKind.COMPOUND_PUNCT ||
                    key.kind == KeyKind.SPACE || key.kind == KeyKind.BACKSPACE
                ) {
                    keyboard.topStrip.onCancelTextPolish?.invoke()
                }

                // Two-finger Rollover: snapshot and commit held char/punct/space/Shift keys in press order (seq)
                // so fast alternating thumbs and chorded Shift+letter never drop or reorder keys.
                // Start the 80ms easeOut trail on finger A so rollover never kills its highlight abruptly.
                if (activePointers.isNotEmpty()) {
                    val rolloverList = activePointers.values
                        .filter {
                            val ok = it.currentKey
                            !it.committed && !it.cancelledByDragOut && ok != null &&
                                (ok.isChar || ok.kind == KeyKind.COMPOUND_PUNCT || ok.kind == KeyKind.SPACE || ok.kind == KeyKind.SHIFT)
                        }
                        .sortedBy { it.seq }
                    for (other in rolloverList) {
                        val otherKey = other.currentKey ?: continue
                        if (activePointers[other.pointerId] !== other || other.committed || other.cancelledByDragOut) continue
                        if (other.pointerId == trackpadPointerId) {
                            removeCallbacks(activateTrackpadRunnable)
                            trackpadPointerId = -1
                        }
                        startKeyTrail(otherKey, downNowMs)
                        other.committed = true
                        keyboard.popupOverlay.dismiss(other.pointerId, dwellMs = KeyPopupOverlay.DEFAULT_DWELL_MS)
                        commitKey(otherKey, other)
                    }
                }

                // 0ms tiered haptic + async system key sound on ACTION_DOWN
                keyboard.performKeyHaptic(hapticFor(key), this)
                keyboard.playKeySound(soundFor(key))
                keyReleaseTimes.remove(key.id)

                val track = PointerTrack(
                    pointerId = pointerId,
                    seq = ++nextPointerSeq,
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
                        track.committed = true
                        lastSingleSpaceMs = 0L
                        ime.imeBackspace()
                        refreshAutoCapitalize()
                        deletePointerId = pointerId
                        deleteRepeatCount = 0
                        removeCallbacks(repeatDeleteRunnable)
                        postDelayed(repeatDeleteRunnable, 380L)
                    }
                    KeyKind.SPACE -> {
                        trackpadPointerId = pointerId
                        removeCallbacks(activateTrackpadRunnable)
                        postDelayed(activateTrackpadRunnable, 340L)
                    }
                    KeyKind.LANG_TOGGLE -> {
                        langLongPressPointerId = pointerId
                        removeCallbacks(langLongPressRunnable)
                        postDelayed(langLongPressRunnable, 380L)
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
                val cancelTop = -keyboard.dpf(24f)
                val cancelBottom = height + keyboard.dpf(16f)
                val cancelSide = keyboard.dpf(IMEKeyboardLayoutSpec.CHAR_CANCEL_SIDE_DP)
                val holdSlop = keyboard.dpf(12f)
                val keySlop = keyboard.dpf(14f)
                val deleteSlop = keyboard.dpf(18f)
                val density = resources.displayMetrics.density
                var changed = false
                for (i in 0 until event.pointerCount) {
                    val pid = event.getPointerId(i)
                    val track = activePointers[pid] ?: continue
                    val x = event.getX(i)
                    val y = event.getY(i)
                    track.lastX = x
                    track.lastY = y
                    track.lastTimeMs = event.eventTime

                    // Backspace commits on ACTION_DOWN, so handle drag-out repeat cancellation
                    // before skipping already-committed tracks.
                    if (track.startKey.kind == KeyKind.BACKSPACE && pid == deletePointerId) {
                        val r = track.startKey.hitRect
                        val inside = y >= cancelTop &&
                            x >= r.left - deleteSlop && x <= r.right + deleteSlop &&
                            y >= r.top - deleteSlop && y <= r.bottom + deleteSlop
                        if (!inside) {
                            removeCallbacks(repeatDeleteRunnable)
                            deletePointerId = -1
                            startKeyTrail(track.startKey)
                            track.currentKey = null
                            track.cancelledByDragOut = true
                            changed = true
                        }
                        continue
                    }

                    if (track.committed || track.cancelledByDragOut) continue

                    if (track.startKey.kind == KeyKind.SPACE && pid == trackpadPointerId) {
                        if (hypot((x - track.downX).toDouble(), (y - track.downY).toDouble()) > holdSlop) {
                            track.movedTooFarForHold = true
                            removeCallbacks(activateTrackpadRunnable)
                            trackpadPointerId = -1
                        }
                    }

                    if (track.startKey.kind == KeyKind.LANG_TOGGLE && pid == langLongPressPointerId) {
                        if (hypot((x - track.downX).toDouble(), (y - track.downY).toDouble()) > holdSlop) {
                            track.movedTooFarForHold = true
                            removeCallbacks(langLongPressRunnable)
                            langLongPressPointerId = -1
                        }
                    }

                    // Dragged outside keyboard bounds -> cancel key cleanly
                    if (y < cancelTop || y > cancelBottom || x < -cancelSide || x > width + cancelSide) {
                        if (track.currentKey != null) {
                            startKeyTrail(track.currentKey)
                            track.currentKey = null
                            track.cancelledByDragOut = true
                            keyboard.popupOverlay.dismiss(pid, dwellMs = 0L)
                            changed = true
                        }
                        continue
                    }

                    // Compound punctuation `[，/。]`: upward swipe flips live between `，` and `。` without retargeting away
                    if (track.startKey.kind == KeyKind.COMPOUND_PUNCT) {
                        val dy = y - track.downY
                        val dx = abs(x - track.downX)
                        if (dx > maxOf(keyboard.dpf(56f), track.startKey.hitRect.width() * 1.45f)) {
                            startKeyTrail(track.currentKey)
                            track.currentKey = null
                            track.cancelledByDragOut = true
                            keyboard.popupOverlay.dismiss(pid, dwellMs = 0L)
                            changed = true
                            continue
                        }
                        val swipedUp = IMEKeyboardLayoutSpec.isCompoundSwipeUp(dy, density)
                        if (track.currentKey !== track.startKey || track.compoundSwipedUp != swipedUp) {
                            track.currentKey = track.startKey
                            track.compoundSwipedUp = swipedUp
                            val popupLabel = if (swipedUp) track.startKey.secondaryLabel else track.startKey.label
                            keyboard.mapSurfaceRectToRoot(track.startKey.visualRect, tmpRect)
                            keyboard.popupOverlay.show(pid, tmpRect, popupLabel)
                            changed = true
                        }
                        continue
                    }

                    // Character keys: micro-slide retargeting within drag-out threshold; sliding far cancels cleanly!
                    if (track.startKey.isChar) {
                        val cancelDist = maxOf(keyboard.dpf(58f), track.startKey.hitRect.width() * 1.65f)
                        val dist = hypot((x - track.downX).toDouble(), (y - track.downY).toDouble())
                        if (dist > cancelDist) {
                            startKeyTrail(track.currentKey)
                            track.currentKey = null
                            track.cancelledByDragOut = true
                            keyboard.popupOverlay.dismiss(pid, dwellMs = 0L)
                            changed = true
                            continue
                        }
                        val hovered = hitTest(x, y)
                        if (hovered != null && hovered.isChar && hovered !== track.currentKey) {
                            val current = track.currentKey
                            val shouldSwitch = current == null || IMEKeyboardLayoutSpec.shouldRetargetCharacterKey(
                                stillOnStartKey = current === track.startKey,
                                downX = track.downX,
                                downY = track.downY,
                                curX = x,
                                curY = y,
                                startKeyWidthPx = track.startKey.visualRect.width(),
                                currentCenterX = current.visualRect.centerX(),
                                currentCenterY = current.visualRect.centerY(),
                                nextCenterX = hovered.visualRect.centerX(),
                                nextCenterY = hovered.visualRect.centerY(),
                                density = density
                            )
                            if (shouldSwitch) {
                                startKeyTrail(current)
                                keyReleaseTimes.remove(hovered.id)
                                track.currentKey = hovered
                                if (hovered.showsPopup) {
                                    keyboard.mapSurfaceRectToRoot(hovered.visualRect, tmpRect)
                                    keyboard.popupOverlay.show(pid, tmpRect, hovered.label)
                                } else {
                                    keyboard.popupOverlay.dismiss(pid, dwellMs = 0L)
                                }
                                changed = true
                            }
                        }
                        // If thumb briefly rolls onto a non-character key (e.g. bottom row -> Space/123/中英)
                        // within cancelDist, keep the last valid character key locked instead of swallowing it.
                    } else {
                        // Non-character keys (Space, Shift, Enter, 123, 中/英): apply 14dp slop tolerance
                        // so tiny thumb drift never silently drops a tap.
                        val r = track.startKey.hitRect
                        val inside = y >= cancelTop &&
                            x >= r.left - keySlop && x <= r.right + keySlop &&
                            y >= r.top - keySlop && y <= r.bottom + keySlop
                        val target = if (inside) track.startKey else null
                        if (target !== track.currentKey) {
                            if (target == null) startKeyTrail(track.currentKey) else keyReleaseTimes.remove(target.id)
                            track.currentKey = target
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
                if (pointerId == langLongPressPointerId) {
                    removeCallbacks(langLongPressRunnable)
                    langLongPressPointerId = -1
                }
                if (pointerId == deletePointerId) {
                    removeCallbacks(repeatDeleteRunnable)
                    deletePointerId = -1
                }
                if (track != null) {
                    val key = track.currentKey
                    if (key != null && !track.cancelledByDragOut) {
                        startKeyTrail(key)
                    }
                    if (key != null && key.showsPopup) {
                        keyboard.popupOverlay.dismiss(pointerId, dwellMs = KeyPopupOverlay.DEFAULT_DWELL_MS)
                    } else {
                        keyboard.popupOverlay.dismiss(pointerId, dwellMs = 0L)
                    }
                    if (!track.committed && !track.cancelledByDragOut && key != null && !trackpadActive) {
                        commitKey(key, track)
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
        keyboard.performKeyHaptic(IMEKeyboard.HapticKind.LONG_PRESS, this)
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

        val adaptiveStepDp = if (ime.imeSession.composing) {
            14f
        } else {
            val baseStepDp = if (keyboard.landscape) 11f else 9f
            (baseStepDp - maxOf(0f, trackpadVelocityDpPerSec - 350f) / 140f)
                .coerceIn(5f, baseStepDp)
        }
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
        keyboard.performKeyHaptic(IMEKeyboard.HapticKind.TICK, this)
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
        removeCallbacks(langLongPressRunnable)
        removeCallbacks(repeatDeleteRunnable)
        removeCallbacks(edgeAutoScrollRunnable)
        deletePointerId = -1
        langLongPressPointerId = -1
        if (trackpadActive) {
            exitTrackpadMode()
        } else {
            trackpadPointerId = -1
        }
        activePointers.clear()
        keyReleaseTimes.clear()
        keyboard.popupOverlay.clearAll()
        invalidate()
    }

    fun cleanup() {
        cancelActiveTouches()
        trackpadAnimator?.cancel()
        trackpadAnimator = null
    }

    private fun commitKey(key: KeySpec, track: PointerTrack? = null) {
        val session = ime.imeSession
        when (key.kind) {
            KeyKind.CHAR, KeyKind.APOSTROPHE -> {
                lastSingleSpaceMs = 0L
                if (page == KeyboardPage.LETTERS && key.kind == KeyKind.CHAR &&
                    key.value.length == 1 && key.value[0].isLetter()
                ) {
                    lastLetterKeyMs = SystemClock.uptimeMillis()
                }
                ime.onUserTypingKey()
                val directShiftedEnglish = page == KeyboardPage.LETTERS &&
                    session.chinese &&
                    !session.composing &&
                    shift &&
                    key.kind == KeyKind.CHAR &&
                    key.value.length == 1 &&
                    key.value[0].isLetter()
                if (directShiftedEnglish) {
                    ime.imeCommitDirect(key.value)
                } else {
                    ime.imeType(key.value)
                }
                if (page == KeyboardPage.LETTERS && shift && !locked) {
                    shift = false
                    updateCaseInPlace()
                }
                syncComposingLeftKeyInPlace()
            }
            KeyKind.COMPOUND_PUNCT -> {
                lastSingleSpaceMs = 0L
                ime.onUserTypingKey()
                val dy = if (track != null) track.lastY - track.downY else 0f
                val out = IMEKeyboardLayoutSpec.resolveCompoundPunctuation(
                    chinese = session.chinese,
                    dyPx = dy,
                    density = resources.displayMetrics.density
                )
                ime.imeType(out)
                if (page == KeyboardPage.LETTERS && shift && !locked) {
                    shift = false
                    updateCaseInPlace()
                }
                syncComposingLeftKeyInPlace()
            }
            KeyKind.SPACE -> {
                ime.onUserTypingKey()
                val now = SystemClock.uptimeMillis()
                val englishAssist = IMEKeyboardLayoutSpec.allowsEnglishAssist(
                    chinese = session.chinese,
                    profile = profile,
                    composing = session.composing
                )
                val elapsed = if (lastSingleSpaceMs > 0L) now - lastSingleSpaceMs else Long.MAX_VALUE
                var cachedBefore: String? = null
                var didReadBefore = false
                if (englishAssist && elapsed in 0L..IMEKeyboardLayoutSpec.DOUBLE_SPACE_PERIOD_MS) {
                    didReadBefore = true
                    cachedBefore = ime.imeTextBeforeCursor(2)
                    if (IMEKeyboardLayoutSpec.shouldConvertDoubleSpaceToPeriod(elapsed, cachedBefore) &&
                        ime.imeReplaceTrailingSpaceWithPeriod()
                    ) {
                        lastSingleSpaceMs = 0L
                        if (!locked && !shift) {
                            shift = true
                            updateCaseInPlace()
                        }
                        return
                    }
                }
                ime.imeType(" ")
                lastSingleSpaceMs = if (englishAssist) now else 0L
                syncComposingLeftKeyInPlace()
                if (didReadBefore && englishAssist && !locked) {
                    val shouldCap = IMEKeyboardLayoutSpec.shouldAutoCapitalize((cachedBefore ?: "") + " ")
                    if (shift != shouldCap) {
                        shift = shouldCap
                        updateCaseInPlace()
                    }
                } else {
                    refreshAutoCapitalize()
                }
            }
            KeyKind.SHIFT -> {
                lastSingleSpaceMs = 0L
                val now = SystemClock.uptimeMillis()
                locked = shift && !locked && (now - lastShiftMs < 400L)
                shift = locked || !shift
                lastShiftMs = now
                updateCaseInPlace()
            }
            KeyKind.BACKSPACE -> {
                lastSingleSpaceMs = 0L
                ime.dismissVoiceRevertOffer()
                ime.imeBackspace()
                syncComposingLeftKeyInPlace()
                refreshAutoCapitalize()
            }
            KeyKind.PAGE_NUMBERS -> {
                lastSingleSpaceMs = 0L
                changePage(if (page == KeyboardPage.LETTERS && profile.numericField) KeyboardPage.NUMPAD else KeyboardPage.NUMBERS)
            }
            KeyKind.PAGE_LETTERS -> {
                lastSingleSpaceMs = 0L
                changePage(KeyboardPage.LETTERS)
            }
            KeyKind.PAGE_SYMBOLS -> {
                lastSingleSpaceMs = 0L
                changePage(KeyboardPage.SYMBOLS)
            }
            KeyKind.LANG_TOGGLE -> {
                lastSingleSpaceMs = 0L
                ime.imeToggleLanguage {
                    shift = false
                    locked = false
                    rebuildKeySpecs()
                    refreshAutoCapitalize()
                    ime.refreshTopStrip()
                }
            }
            KeyKind.RETURN -> {
                lastSingleSpaceMs = 0L
                ime.onUserTypingKey()
                ime.imeReturnKey()
                syncComposingLeftKeyInPlace()
                val englishAssist = IMEKeyboardLayoutSpec.allowsEnglishAssist(
                    chinese = session.chinese,
                    profile = profile,
                    composing = session.composing
                )
                if (englishAssist && !locked) {
                    if (!shift) {
                        shift = true
                        updateCaseInPlace()
                    }
                } else {
                    refreshAutoCapitalize()
                }
            }
            KeyKind.ONE_HAND_EXPAND -> {
                lastSingleSpaceMs = 0L
                ime.setOneHandedMode(OneHandedMode.NORMAL)
            }
            KeyKind.ONE_HAND_FLIP -> {
                lastSingleSpaceMs = 0L
                ime.setOneHandedMode(oneHandedMode.flipped())
            }
        }
    }

    private fun changePage(target: KeyboardPage) {
        ime.imeSettle {
            page = target
            rebuildKeySpecs()
            if (target == KeyboardPage.LETTERS) {
                refreshAutoCapitalize()
            }
            ime.refreshTopStrip()
        }
    }

    override fun onDraw(canvas: Canvas) {
        val radius = keyboard.dpf(8f)
        val bevel = keyboard.dp(1).coerceAtLeast(1).toFloat()
        val fAlpha = (faceAlpha * 255).roundToInt().coerceIn(0, 255)
        val gAlpha = (glyphAlpha * 255).roundToInt().coerceIn(0, 255)
        val nowMs = SystemClock.uptimeMillis()
        val targetScale = if (page == KeyboardPage.NUMPAD) 0.96f else 0.97f
        var hasActiveTrail = false

        if (keyReleaseTimes.isNotEmpty()) {
            val iter = keyReleaseTimes.entries.iterator()
            while (iter.hasNext()) {
                if (nowMs - iter.next().value >= releaseTrailMs) {
                    iter.remove()
                }
            }
        }

        for (key in keys) {
            val pressAmt = keyPressAmount(key, nowMs)
            if (pressAmt > 0f && !isKeyPressed(key)) {
                hasActiveTrail = true
            }
            val r = key.visualRect
            val cx = r.centerX()
            val cy = r.centerY()
            val scale = if (pressAmt > 0f) 1f - (1f - targetScale) * pressAmt else 1f

            if (scale < 0.999f) {
                canvas.save()
                canvas.scale(scale, scale, cx, cy)
            }

            // One-handed rail buttons draw as soft floating Squircle badges
            if (key.kind == KeyKind.ONE_HAND_EXPAND || key.kind == KeyKind.ONE_HAND_FLIP) {
                val squircleR = keyboard.dpf(10f)
                val railColor = lerpColor(keyboard.cardBg, keyboard.normalPressed, pressAmt)
                facePaint.color = withAlpha(railColor, fAlpha)
                canvas.drawRoundRect(r, squircleR, squircleR, facePaint)
                if (gAlpha > 0) {
                    val icon = when (key.kind) {
                        KeyKind.ONE_HAND_EXPAND -> expandOneHandDrawable
                        else -> if (oneHandedMode == OneHandedMode.LEFT) flipRightDrawable else flipLeftDrawable
                    }
                    drawIcon(canvas, icon, cx, cy, gAlpha)
                }
                if (scale < 0.999f) canvas.restore()
                continue
            }

            val baseFace = when {
                key.highlighted -> keyboard.accent
                key.control -> keyboard.specialFace
                else -> keyboard.normalFace
            }
            val pressedFace = when {
                key.highlighted -> keyboard.accentPressed
                key.control -> keyboard.specialPressed
                else -> keyboard.normalPressed
            }
            val face = lerpColor(baseFace, pressedFace, pressAmt)
            val lip = when {
                key.highlighted -> keyboard.accentLip
                key.control -> keyboard.specialLip
                else -> keyboard.normalLip
            }

            // Subtle bottom bevel compresses/flattens smoothly as pressAmt -> 1.0
            val lipAlpha = (fAlpha * (1f - 0.55f * pressAmt)).roundToInt().coerceIn(0, 255)
            lipPaint.color = withAlpha(lip, lipAlpha)
            facePaint.color = withAlpha(face, fAlpha)
            canvas.drawRoundRect(r, radius, radius, lipPaint)
            val topShift = bevel * pressAmt
            val botShift = bevel * (1f - pressAmt)
            tmpRect.set(r.left, r.top + topShift, r.right, r.bottom - botShift)
            canvas.drawRoundRect(tmpRect, radius, radius, facePaint)

            if (gAlpha > 0) {
                val glyphCy = cy + topShift * 0.5f
                when (key.kind) {
                    KeyKind.BACKSPACE -> drawIcon(canvas, backspaceDrawable, cx, glyphCy, gAlpha)
                    KeyKind.SHIFT -> {
                        val icon = when {
                            locked -> shiftLockedDrawable
                            shift -> shiftActiveDrawable
                            else -> shiftIdleDrawable
                        }
                        drawIcon(canvas, icon, cx, glyphCy, gAlpha)
                    }
                    KeyKind.COMPOUND_PUNCT -> drawCompoundPunctuation(canvas, key, tmpRect, gAlpha)
                    KeyKind.SPACE -> drawSpaceIndicator(canvas, cx, glyphCy, gAlpha)
                    KeyKind.LANG_TOGGLE -> drawLanguageToggleKey(canvas, key, cx, glyphCy, gAlpha)
                    else -> {
                        val fg = if (key.highlighted) keyboard.accentOn else keyboard.ink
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
                                key.kind == KeyKind.RETURN -> 14f
                                key.kind == KeyKind.APOSTROPHE -> 22f
                                key.control && key.label.length > 1 -> 13.5f
                                key.label.length > 1 -> 15.5f // e.g. "……"
                                key.label.length == 1 && key.label[0].isUpperCase() -> 19.5f
                                else -> 21.5f
                            }
                        )
                        val fm = textPaint.fontMetrics
                        val textY = glyphCy - (fm.ascent + fm.descent) * 0.5f
                        canvas.drawText(key.label, cx, textY, textPaint)
                    }
                }
            }
            if (scale < 0.999f) canvas.restore()
        }

        // Only request next animation frame while at least one key has an active 80ms trail (0 idle cost).
        if (hasActiveTrail) {
            postInvalidateOnAnimation()
        }
    }

    private fun drawCompoundPunctuation(canvas: Canvas, key: KeySpec, r: RectF, alpha: Int) {
        val swipedUp = activeCompoundSwipeTrack(key) != null
        val cx = r.centerX()
        val upperY = r.top + r.height() * 0.31f
        val lowerY = r.top + r.height() * 0.68f

        // Upper small glyph (`。` or `.`)
        subTextPaint.typeface = if (swipedUp) keyboard.mediumTypeface else Typeface.DEFAULT
        subTextPaint.textSize = keyboard.spf(if (keyboard.landscape) 11f else 12.5f)
        subTextPaint.color = withAlpha(if (swipedUp) keyboard.accentText else keyboard.secondaryInk, alpha)
        val uFm = subTextPaint.fontMetrics
        canvas.drawText(key.secondaryLabel, cx, upperY - (uFm.ascent + uFm.descent) * 0.5f, subTextPaint)

        // Lower primary glyph (`，` or `,`)
        textPaint.typeface = keyboard.mediumTypeface
        textPaint.textSize = keyboard.spf(if (keyboard.landscape) 17.5f else 20f)
        textPaint.color = withAlpha(if (swipedUp) keyboard.secondaryInk else keyboard.ink, alpha)
        val lFm = textPaint.fontMetrics
        canvas.drawText(key.label, cx, lowerY - (lFm.ascent + lFm.descent) * 0.5f, textPaint)
    }

    private fun drawSpaceIndicator(canvas: Canvas, cx: Float, cy: Float, alpha: Int) {
        // Restrained Mypeless 3-segment micro-soundwave tick (`· — ·`) in low contrast
        val d = keyboard.dpf(1f)
        val barHalfW = 7.5f * d
        val barHalfH = 1.1f * d
        val dotOffset = barHalfW + 4.4f * d
        val dotRadius = 1.25f * d

        val barAlpha = (alpha * 0.30f).roundToInt().coerceIn(0, 255)
        spaceBarPaint.color = withAlpha(keyboard.secondaryInk, barAlpha)
        tmpRect.set(cx - barHalfW, cy - barHalfH, cx + barHalfW, cy + barHalfH)
        canvas.drawRoundRect(tmpRect, barHalfH, barHalfH, spaceBarPaint)

        val dotAlpha = (alpha * 0.36f).roundToInt().coerceIn(0, 255)
        spaceBarPaint.color = withAlpha(keyboard.secondaryInk, dotAlpha)
        canvas.drawCircle(cx - dotOffset, cy, dotRadius, spaceBarPaint)
        canvas.drawCircle(cx + dotOffset, cy, dotRadius, spaceBarPaint)
    }

    private fun drawLanguageToggleKey(canvas: Canvas, key: KeySpec, cx: Float, cy: Float, alpha: Int) {
        val d = keyboard.dpf(1f)
        // Primary language char top-left, secondary bottom-right, with crisp swap arcs (aligned with screenshot 1)
        val pX = cx - 5.2f * d
        val pY = cy - 3.6f * d
        val sX = cx + 5.6f * d
        val sY = cy + 4.4f * d

        textPaint.typeface = keyboard.mediumTypeface
        textPaint.textSize = keyboard.spf(if (keyboard.landscape) 12.5f else 14f)
        textPaint.color = withAlpha(keyboard.ink, alpha)
        val pFm = textPaint.fontMetrics
        canvas.drawText(key.label, pX, pY - (pFm.ascent + pFm.descent) * 0.5f, textPaint)

        subTextPaint.typeface = Typeface.DEFAULT
        subTextPaint.textSize = keyboard.spf(if (keyboard.landscape) 9.5f else 10.5f)
        subTextPaint.color = withAlpha(keyboard.secondaryInk, alpha)
        val sFm = subTextPaint.fontMetrics
        canvas.drawText(key.secondaryLabel, sX, sY - (sFm.ascent + sFm.descent) * 0.5f, subTextPaint)

        // Subtle curved swap indicators (top-right and bottom-left)
        langArrowPaint.color = withAlpha(keyboard.secondaryInk, (alpha * 0.65f).roundToInt())
        langArrowPaint.strokeWidth = 1.15f * d
        langArrowPath.reset()
        langArrowPath.moveTo(cx + 2.6f * d, cy - 6.8f * d)
        langArrowPath.quadTo(cx + 7.2f * d, cy - 6.8f * d, cx + 7.2f * d, cy - 2.2f * d)
        langArrowPath.moveTo(cx - 2.6f * d, cy + 6.8f * d)
        langArrowPath.quadTo(cx - 7.2f * d, cy + 6.8f * d, cx - 7.2f * d, cy + 2.2f * d)
        canvas.drawPath(langArrowPath, langArrowPaint)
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

internal class ExpandArrowsDrawable(private val baseColor: Int, private val density: Float) :
    VectorGlyphDrawable((18 * density).roundToInt()) {
    private val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.STROKE
        strokeWidth = 1.65f * density
        strokeCap = Paint.Cap.ROUND
        strokeJoin = Paint.Join.ROUND
    }
    private val path = Path()

    override fun draw(canvas: Canvas) {
        paint.color = baseColor
        paint.alpha = currentAlpha
        val cx = bounds.exactCenterX()
        val cy = bounds.exactCenterY()
        val d = density
        val r = 5.4f * d
        // Diagonal double arrow ⤢
        canvas.drawLine(cx - r, cy + r, cx + r, cy - r, paint)
        path.reset()
        path.moveTo(cx + 1.4f * d, cy - r)
        path.lineTo(cx + r, cy - r)
        path.lineTo(cx + r, cy - 1.4f * d)
        path.moveTo(cx - 1.4f * d, cy + r)
        path.lineTo(cx - r, cy + r)
        path.lineTo(cx - r, cy + 1.4f * d)
        canvas.drawPath(path, paint)
    }
}

internal class SwapSideDrawable(
    private val toRight: Boolean,
    private val baseColor: Int,
    private val density: Float
) : VectorGlyphDrawable((18 * density).roundToInt()) {
    private val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.STROKE
        strokeWidth = 1.65f * density
        strokeCap = Paint.Cap.ROUND
        strokeJoin = Paint.Join.ROUND
    }
    private val path = Path()

    override fun draw(canvas: Canvas) {
        paint.color = baseColor
        paint.alpha = currentAlpha
        val cx = bounds.exactCenterX()
        val cy = bounds.exactCenterY()
        val d = density
        val dir = if (toRight) 1f else -1f
        canvas.drawLine(cx - 5.2f * d, cy, cx + 5.2f * d, cy, paint)
        path.reset()
        path.moveTo(cx + 1.4f * d * dir, cy - 3.8f * d)
        path.lineTo(cx + 5.2f * d * dir, cy)
        path.lineTo(cx + 1.4f * d * dir, cy + 3.8f * d)
        canvas.drawPath(path, paint)
    }
}
