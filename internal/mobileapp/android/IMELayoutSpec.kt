package dev.mygo

import kotlin.math.roundToInt

/**
 * 4-level keyboard height presets aligned 1:1 with iOS and Go main-app settings.
 * Default is [STANDARD] for a more spacious, uncrowded typing rhythm.
 */
internal enum class KeyboardHeightPreset(
    val prefValue: String,
    val portraitTopStripDp: Int,
    val portraitKeyRowDp: Int,
    val portraitBodyBottomPadDp: Int,
    val portraitKeyVInsetDp: Float,
    val portraitTopStripTopPadDp: Int,
    val landscapeTopStripDp: Int,
    val landscapeKeyRowDp: Int,
    val landscapeBodyBottomPadDp: Int,
    val landscapeKeyVInsetDp: Float,
    val landscapeTopStripTopPadDp: Int
) {
    COMPACT(
        prefValue = "compact",
        portraitTopStripDp = 44,
        portraitKeyRowDp = 54,
        portraitBodyBottomPadDp = 6,
        portraitKeyVInsetDp = 3.5f,
        portraitTopStripTopPadDp = 4,
        landscapeTopStripDp = 38,
        landscapeKeyRowDp = 42,
        landscapeBodyBottomPadDp = 2,
        landscapeKeyVInsetDp = 3.0f,
        landscapeTopStripTopPadDp = 2
    ),
    STANDARD(
        prefValue = "standard",
        portraitTopStripDp = 48,
        portraitKeyRowDp = 60,
        portraitBodyBottomPadDp = 8,
        portraitKeyVInsetDp = 4.75f,
        portraitTopStripTopPadDp = 5,
        landscapeTopStripDp = 38,
        landscapeKeyRowDp = 45,
        landscapeBodyBottomPadDp = 2,
        landscapeKeyVInsetDp = 3.25f,
        landscapeTopStripTopPadDp = 2
    ),
    TALL(
        prefValue = "tall",
        portraitTopStripDp = 48,
        portraitKeyRowDp = 66,
        portraitBodyBottomPadDp = 8,
        portraitKeyVInsetDp = 5.25f,
        portraitTopStripTopPadDp = 5,
        landscapeTopStripDp = 38,
        landscapeKeyRowDp = 48,
        landscapeBodyBottomPadDp = 2,
        landscapeKeyVInsetDp = 3.5f,
        landscapeTopStripTopPadDp = 2
    ),
    EXTRA(
        prefValue = "extra",
        portraitTopStripDp = 48,
        portraitKeyRowDp = 72,
        portraitBodyBottomPadDp = 8,
        portraitKeyVInsetDp = 5.75f,
        portraitTopStripTopPadDp = 5,
        landscapeTopStripDp = 38,
        landscapeKeyRowDp = 51,
        landscapeBodyBottomPadDp = 2,
        landscapeKeyVInsetDp = 3.75f,
        landscapeTopStripTopPadDp = 2
    );

    val portraitBodyDp: Int get() = portraitKeyRowDp * 4 + portraitBodyBottomPadDp
    val portraitTotalDp: Int get() = portraitTopStripDp + portraitBodyDp
    val landscapeBodyDp: Int get() = landscapeKeyRowDp * 4 + landscapeBodyBottomPadDp
    val landscapeTotalDp: Int get() = landscapeTopStripDp + landscapeBodyDp

    companion object {
        val DEFAULT: KeyboardHeightPreset = STANDARD

        fun fromPref(value: String?): KeyboardHeightPreset = when (value?.trim()?.lowercase()) {
            COMPACT.prefValue -> COMPACT
            STANDARD.prefValue -> STANDARD
            TALL.prefValue -> TALL
            EXTRA.prefValue -> EXTRA
            else -> DEFAULT
        }
    }
}

/**
 * Pure Kotlin layout height contract for Mypeless Android IME.
 *
 * Kept free of android.* dependencies so JVM unit tests (PinyinTest.kt) can
 * directly assert the exact dp/px geometry, MeasureSpec clamping, and
 * InputMethodService inset math without a device or Robolectric.
 */
internal object IMELayoutSpec {
    // Default (STANDARD) locked dimensions: Portrait 48 + 248 = 296dp; Landscape 38 + 182 = 220dp
    const val PORTRAIT_TOP_STRIP_DP = 48
    const val PORTRAIT_KEY_ROW_DP = 60
    const val PORTRAIT_BODY_BOTTOM_PAD_DP = 8
    const val PORTRAIT_BODY_DP = PORTRAIT_KEY_ROW_DP * 4 + PORTRAIT_BODY_BOTTOM_PAD_DP // 248dp
    const val PORTRAIT_TOTAL_DP = PORTRAIT_TOP_STRIP_DP + PORTRAIT_BODY_DP // 296dp

    const val LANDSCAPE_TOP_STRIP_DP = 38
    const val LANDSCAPE_KEY_ROW_DP = 45
    const val LANDSCAPE_BODY_BOTTOM_PAD_DP = 2
    const val LANDSCAPE_BODY_DP = LANDSCAPE_KEY_ROW_DP * 4 + LANDSCAPE_BODY_BOTTOM_PAD_DP // 182dp
    const val LANDSCAPE_TOTAL_DP = LANDSCAPE_TOP_STRIP_DP + LANDSCAPE_BODY_DP // 220dp

    // Minimum safe bottom chin for standalone system IME in portrait gesture-nav OEM ROMs
    // (Flyme/ColorOS report nav.bottom == 0 while floating ~42-48dp corner icons at screen bottom).
    const val STANDALONE_MIN_BOTTOM_CHIN_DP = 48f

    // Subtle top edge corner radius for seamless transition into host app content
    const val KEYBOARD_TOP_CORNER_RADIUS_DP = 12

    // Android API 29+ View.setSystemGestureExclusionRects cap per vertical edge
    const val SYSTEM_GESTURE_EXCLUSION_MAX_HEIGHT_DP = 200
    const val SYSTEM_GESTURE_EXCLUSION_EDGE_WIDTH_DP = 48

    // Inline Autofill chip geometry inside TopStrip (API 30+)
    const val PORTRAIT_INLINE_CHIP_HEIGHT_DP = 34
    const val LANDSCAPE_INLINE_CHIP_HEIGHT_DP = 28
    const val INLINE_CHIP_MIN_WIDTH_DP = 68
    const val INLINE_MAX_SUGGESTION_COUNT = 6
    const val INLINE_NORMAL_RESERVED_CHROME_DP = 90 // [drawer 36dp] + [mic 38dp] + [horizontal paddings 16dp]
    const val INLINE_SECURE_RESERVED_CHROME_DP = 16 // horizontal paddings only

    // Precision Squircle chrome geometry inside TopStrip
    const val PORTRAIT_SQUIRCLE_SIZE_DP = 34
    const val PORTRAIT_SQUIRCLE_RADIUS_DP = 10
    const val LANDSCAPE_SQUIRCLE_SIZE_DP = 30
    const val LANDSCAPE_SQUIRCLE_RADIUS_DP = 9
    const val TOP_STRIP_CAPSULE_RADIUS_DP = 11

    fun squircleSizeDp(landscape: Boolean): Int =
        if (landscape) LANDSCAPE_SQUIRCLE_SIZE_DP else PORTRAIT_SQUIRCLE_SIZE_DP

    fun squircleRadiusDp(landscape: Boolean): Int =
        if (landscape) LANDSCAPE_SQUIRCLE_RADIUS_DP else PORTRAIT_SQUIRCLE_RADIUS_DP

    fun topStripDp(
        landscape: Boolean,
        preset: KeyboardHeightPreset = KeyboardHeightPreset.DEFAULT
    ): Int = if (landscape) preset.landscapeTopStripDp else preset.portraitTopStripDp

    fun topStripTopPadDp(
        landscape: Boolean,
        preset: KeyboardHeightPreset = KeyboardHeightPreset.DEFAULT
    ): Int = if (landscape) preset.landscapeTopStripTopPadDp else preset.portraitTopStripTopPadDp

    fun keyRowDp(
        landscape: Boolean,
        preset: KeyboardHeightPreset = KeyboardHeightPreset.DEFAULT
    ): Int = if (landscape) preset.landscapeKeyRowDp else preset.portraitKeyRowDp

    fun keyVerticalInsetDp(
        landscape: Boolean,
        preset: KeyboardHeightPreset = KeyboardHeightPreset.DEFAULT
    ): Float = if (landscape) preset.landscapeKeyVInsetDp else preset.portraitKeyVInsetDp

    fun bodyBottomPadDp(
        landscape: Boolean,
        preset: KeyboardHeightPreset = KeyboardHeightPreset.DEFAULT
    ): Int = if (landscape) preset.landscapeBodyBottomPadDp else preset.portraitBodyBottomPadDp

    fun bodyDp(
        landscape: Boolean,
        preset: KeyboardHeightPreset = KeyboardHeightPreset.DEFAULT
    ): Int = if (landscape) preset.landscapeBodyDp else preset.portraitBodyDp

    fun shouldCollapseTopStrip(secure: Boolean, hasInlineAutofill: Boolean): Boolean =
        secure && !hasInlineAutofill

    fun totalDp(
        landscape: Boolean,
        secure: Boolean,
        hasInlineAutofill: Boolean = false,
        preset: KeyboardHeightPreset = KeyboardHeightPreset.DEFAULT
    ): Int =
        if (shouldCollapseTopStrip(secure, hasInlineAutofill)) bodyDp(landscape, preset)
        else topStripDp(landscape, preset) + bodyDp(landscape, preset)

    fun dpToPx(dp: Int, density: Float): Int =
        (dp * density).roundToInt().coerceAtLeast(0)

    fun topStripHeightPx(
        landscape: Boolean,
        density: Float,
        preset: KeyboardHeightPreset = KeyboardHeightPreset.DEFAULT
    ): Int = dpToPx(topStripDp(landscape, preset), density)

    fun bodyHeightPx(
        landscape: Boolean,
        density: Float,
        preset: KeyboardHeightPreset = KeyboardHeightPreset.DEFAULT
    ): Int = dpToPx(bodyDp(landscape, preset), density)

    fun totalHeightPx(
        landscape: Boolean,
        secure: Boolean,
        density: Float,
        hasInlineAutofill: Boolean = false,
        preset: KeyboardHeightPreset = KeyboardHeightPreset.DEFAULT
    ): Int =
        if (shouldCollapseTopStrip(secure, hasInlineAutofill)) bodyHeightPx(landscape, density, preset)
        else topStripHeightPx(landscape, density, preset) + bodyHeightPx(landscape, density, preset)

    fun inlineChipHeightDp(landscape: Boolean): Int =
        if (landscape) LANDSCAPE_INLINE_CHIP_HEIGHT_DP else PORTRAIT_INLINE_CHIP_HEIGHT_DP

    fun inlineChipHeightPx(landscape: Boolean, density: Float): Int =
        dpToPx(inlineChipHeightDp(landscape), density)

    fun inlineChipMinWidthPx(density: Float): Int =
        dpToPx(INLINE_CHIP_MIN_WIDTH_DP, density)

    fun inlineChipMaxWidthPx(screenWidthPx: Int, secure: Boolean, density: Float): Int {
        val minW = inlineChipMinWidthPx(density)
        val reservedDp = if (secure) INLINE_SECURE_RESERVED_CHROME_DP else INLINE_NORMAL_RESERVED_CHROME_DP
        val available = screenWidthPx - dpToPx(reservedDp, density)
        return available.coerceAtLeast(minW)
    }

    /**
     * Resolves a locked desired height against a MeasureSpec without falling back
     * to View.getDefaultSize(), which expands AT_MOST to the full screen height.
     */
    fun resolveHeightMeasureSpec(
        desiredHeightPx: Int,
        specMode: Int,
        specSize: Int,
        modeExactly: Int,
        modeAtMost: Int
    ): Int {
        val target = desiredHeightPx.coerceAtLeast(0)
        val bound = specSize.coerceAtLeast(0)
        return when (specMode) {
            modeExactly -> bound
            modeAtMost -> minOf(target, bound)
            else -> target
        }
    }

    /**
     * Resolves safe-area insets for the outer IME container from navigationBars and
     * displayCutout without ever adding top/statusBar insets.
     */
    fun resolveImeInsets(
        navLeftPx: Int,
        navRightPx: Int,
        navBottomPx: Int,
        cutoutLeftPx: Int,
        cutoutRightPx: Int,
        cutoutBottomPx: Int
    ): ImeInsets = ImeInsets(
        left = maxOf(0, navLeftPx, cutoutLeftPx),
        right = maxOf(0, navRightPx, cutoutRightPx),
        bottom = maxOf(0, navBottomPx, cutoutBottomPx)
    )

    /**
     * Resolves safe-area insets exclusively for the standalone system IME (MypelessIME).
     * Never used by EmbeddedKeyboardController, so the in-app keyboard keeps its original
     * shared [resolveImeInsets] behavior with zero extra bottom chin.
     *
     * On gesture-nav OEM ROMs (e.g. Flyme / ColorOS), navigationBars.bottom is reported as
     * 0px even though ~42-48dp corner icons and gesture pills float over the screen bottom.
     * In portrait, guarantees the combined host-consumed offset plus bottom inset reaches at
     * least [STANDALONE_MIN_BOTTOM_CHIN_DP] without double-padding 3-button nav or AOSP/Pixel
     * system-drawn IME nav bars. Landscape keeps raw insets only to preserve vertical space.
     */
    fun resolveStandaloneImeInsets(
        navLeftPx: Int,
        navRightPx: Int,
        navBottomPx: Int,
        navIgnoringVisBottomPx: Int,
        cutoutLeftPx: Int,
        cutoutRightPx: Int,
        cutoutBottomPx: Int,
        tappableBottomPx: Int,
        mandatoryGestureBottomPx: Int,
        consumedByHostBottomPx: Int,
        isLandscape: Boolean,
        density: Float
    ): ImeInsets {
        val left = maxOf(0, navLeftPx, cutoutLeftPx)
        val right = maxOf(0, navRightPx, cutoutRightPx)
        val rawBottom = maxOf(
            0,
            navBottomPx,
            navIgnoringVisBottomPx,
            cutoutBottomPx,
            tappableBottomPx,
            mandatoryGestureBottomPx
        )
        if (isLandscape) {
            return ImeInsets(left = left, right = right, bottom = rawBottom)
        }
        val consumed = consumedByHostBottomPx.coerceAtLeast(0)
        val minChinPx = (STANDALONE_MIN_BOTTOM_CHIN_DP * density.coerceAtLeast(1f)).roundToInt()
        val bottom = if (consumed + rawBottom < minChinPx) {
            maxOf(rawBottom, (minChinPx - consumed).coerceAtLeast(0))
        } else {
            rawBottom
        }
        return ImeInsets(left = left, right = right, bottom = bottom)
    }

    /**
     * Computes bottom-anchored left/right system gesture exclusion bands for API 29+.
     * Floors maxHeightDp * density so each side stays strictly <= 200dp across all DPIs
     * while prioritizing rows 3 -> 2 -> 1 against side back-gesture hijacking.
     */
    fun computeSystemGestureExclusionRects(
        widthPx: Int,
        heightPx: Int,
        density: Float,
        edgeWidthDp: Int = SYSTEM_GESTURE_EXCLUSION_EDGE_WIDTH_DP,
        maxHeightDp: Int = SYSTEM_GESTURE_EXCLUSION_MAX_HEIGHT_DP
    ): List<GestureExclusionBand> {
        if (widthPx <= 0 || heightPx <= 0 || density <= 0f || edgeWidthDp <= 0 || maxHeightDp <= 0) {
            return emptyList()
        }
        val maxHeightPx = (maxHeightDp * density).toInt().coerceAtLeast(0)
        val excludedHeightPx = minOf(heightPx, maxHeightPx)
        val edgeWidthPx = dpToPx(edgeWidthDp, density).coerceIn(0, widthPx / 2)
        if (excludedHeightPx <= 0 || edgeWidthPx <= 0) return emptyList()
        val topPx = (heightPx - excludedHeightPx).coerceAtLeast(0)
        return listOf(
            GestureExclusionBand(left = 0, top = topPx, right = edgeWidthPx, bottom = heightPx),
            GestureExclusionBand(left = widthPx - edgeWidthPx, top = topPx, right = widthPx, bottom = heightPx)
        )
    }

    /**
     * Computes contentTopInsets/visibleTopInsets relative to the IME window's decorView.
     * - When SoftInputWindow wraps content (decorH = keyboardHeight + navInset, kbTop = 0),
     *   returns 0 so the app stops right above the keyboard without overlapping TopStrip.
     * - When decorView spans more height than the keyboard (e.g. full-screen IME frame or
     *   stale layout), pins the inset to the keyboard's true top edge so the app area above
     *   the keyboard stays visible and touchable.
     */
    fun computeContentTopInset(
        decorHeightPx: Int,
        keyboardTopInWindowPx: Int,
        keyboardMeasuredHeightPx: Int,
        expectedHeightPx: Int
    ): Int {
        if (decorHeightPx <= 0) return 0
        val expected = expectedHeightPx.coerceIn(0, decorHeightPx)
        val kbTop = keyboardTopInWindowPx.coerceIn(0, decorHeightPx)
        val kbBottom = (keyboardTopInWindowPx + keyboardMeasuredHeightPx).coerceIn(expected, decorHeightPx)
        val clampedTop = (kbBottom - expected).coerceIn(0, decorHeightPx)
        return maxOf(kbTop, clampedTop)
    }

    // One-handed compact keyboard horizontal layout (locked height unchanged)
    const val ONE_HANDED_RAIL_RATIO = 0.20f
    const val ONE_HANDED_RAIL_MIN_DP = 56
    const val ONE_HANDED_RAIL_MAX_DP = 96
    const val ONE_HANDED_MIN_KEYBOARD_DP = 220

    fun computeOneHandedSpan(
        totalWidthPx: Float,
        mode: OneHandedMode,
        density: Float
    ): OneHandedSpan {
        if (totalWidthPx <= 0f || mode == OneHandedMode.NORMAL) {
            return OneHandedSpan(
                contentLeftPx = 0f,
                contentRightPx = totalWidthPx.coerceAtLeast(0f),
                railLeftPx = 0f,
                railRightPx = 0f,
                active = false
            )
        }
        val minRail = dpToPx(ONE_HANDED_RAIL_MIN_DP, density).toFloat()
        val maxRail = dpToPx(ONE_HANDED_RAIL_MAX_DP, density).toFloat()
        val minKb = dpToPx(ONE_HANDED_MIN_KEYBOARD_DP, density).toFloat()
        val desiredRail = (totalWidthPx * ONE_HANDED_RAIL_RATIO).coerceIn(minRail, maxRail)
        val maxAllowedRail = (totalWidthPx - minKb).coerceAtLeast(totalWidthPx * 0.16f)
        val railW = minOf(desiredRail, maxAllowedRail).coerceIn(0f, totalWidthPx * 0.30f).roundToInt().toFloat()
        return when (mode) {
            OneHandedMode.LEFT -> OneHandedSpan(
                contentLeftPx = 0f,
                contentRightPx = totalWidthPx - railW,
                railLeftPx = totalWidthPx - railW,
                railRightPx = totalWidthPx,
                active = true
            )
            OneHandedMode.RIGHT -> OneHandedSpan(
                contentLeftPx = railW,
                contentRightPx = totalWidthPx,
                railLeftPx = 0f,
                railRightPx = railW,
                active = true
            )
            OneHandedMode.NORMAL -> OneHandedSpan(0f, totalWidthPx, 0f, 0f, false)
        }
    }
}

internal data class ImeInsets(
    val left: Int,
    val right: Int,
    val bottom: Int
)

internal data class GestureExclusionBand(
    val left: Int,
    val top: Int,
    val right: Int,
    val bottom: Int
)

internal enum class OneHandedMode(val prefValue: String, val label: String) {
    NORMAL("normal", "单手模式"),
    LEFT("left", "左手模式"),
    RIGHT("right", "右手模式");

    fun next(): OneHandedMode = when (this) {
        NORMAL -> LEFT
        LEFT -> RIGHT
        RIGHT -> NORMAL
    }

    fun flipped(): OneHandedMode = when (this) {
        LEFT -> RIGHT
        RIGHT -> LEFT
        NORMAL -> NORMAL
    }

    companion object {
        fun fromPref(value: String?): OneHandedMode = when (value) {
            LEFT.prefValue -> LEFT
            RIGHT.prefValue -> RIGHT
            else -> NORMAL
        }
    }
}

internal data class OneHandedSpan(
    val contentLeftPx: Float,
    val contentRightPx: Float,
    val railLeftPx: Float,
    val railRightPx: Float,
    val active: Boolean
) {
    val contentWidthPx: Float get() = (contentRightPx - contentLeftPx).coerceAtLeast(0f)
    val railWidthPx: Float get() = (railRightPx - railLeftPx).coerceAtLeast(0f)
}

internal data class CompoundPunctuation(
    val primary: String,
    val secondary: String
)

/**
 * Pure Kotlin keyboard v3 layout, compound punctuation swipe-up, and English typing
 * ergonomics rules (shared between Android IME runtime and JVM PinyinTest.kt).
 */
internal object IMEKeyboardLayoutSpec {
    const val COMPOUND_SWIPE_UP_THRESHOLD_DP = 16f
    const val DOUBLE_SPACE_PERIOD_MS = 400L
    const val FAST_TYPING_SWITCH_GUARD_MS = 120L

    /**
     * Guards against accidental thumb rollovers onto bottom-row `123` / `中⇄英` right after
     * a letter key without swallowing deliberate taps on the key face or outer left edge.
     */
    fun shouldSuppressFastTypingSwitch(
        elapsedSinceLetterMs: Long,
        composing: Boolean,
        nx: Float,
        ny: Float,
        isLeftEdgeKey: Boolean = false
    ): Boolean {
        if (elapsedSinceLetterMs !in 0L until FAST_TYPING_SWITCH_GUARD_MS) return false
        val topLimit = if (composing) 0.16f else 0.12f
        val sideLimit = if (composing) 0.10f else 0.08f
        val nearLeft = !isLeftEdgeKey && nx < sideLimit
        val nearRight = nx > 1f - sideLimit
        return nearLeft || nearRight || ny < topLimit
    }

    private val LETTERS_ROWS = listOf(
        listOf("q", "w", "e", "r", "t", "y", "u", "i", "o", "p"),
        listOf("a", "s", "d", "f", "g", "h", "j", "k", "l"),
        listOf("z", "x", "c", "v", "b", "n", "m")
    )

    private val ZH_NUMBERS_ROWS = listOf(
        listOf("1", "2", "3", "4", "5", "6", "7", "8", "9", "0"),
        listOf("-", "/", "：", "；", "（", "）", "￥", "@", "“", "”"),
        listOf("，", "。", "？", "！", "、")
    )

    private val EN_NUMBERS_ROWS = listOf(
        listOf("1", "2", "3", "4", "5", "6", "7", "8", "9", "0"),
        listOf("-", "/", ":", ";", "(", ")", "$", "&", "@", "\""),
        listOf(".", ",", "?", "!", "'")
    )

    private val ZH_SYMBOLS_ROWS = listOf(
        listOf("[", "]", "{", "}", "#", "%", "^", "*", "+", "="),
        listOf("_", "\\", "|", "~", "<", ">", "€", "£", "¥", "•"),
        listOf("《", "》", "【", "】", "「", "」", "……", "—", "·")
    )

    private val EN_SYMBOLS_ROWS = listOf(
        listOf("[", "]", "{", "}", "#", "%", "^", "*", "+", "="),
        listOf("_", "\\", "|", "~", "<", ">", "€", "£", "¥", "•"),
        listOf(".", ",", "?", "!", "'")
    )

    fun lettersRows(): List<List<String>> = LETTERS_ROWS

    fun numbersRows(chinese: Boolean): List<List<String>> =
        if (chinese) ZH_NUMBERS_ROWS else EN_NUMBERS_ROWS

    fun symbolsRows(chinese: Boolean): List<List<String>> =
        if (chinese) ZH_SYMBOLS_ROWS else EN_SYMBOLS_ROWS

    fun compoundPunctuation(chinese: Boolean): CompoundPunctuation =
        if (chinese) CompoundPunctuation(primary = "，", secondary = "。")
        else CompoundPunctuation(primary = ",", secondary = ".")

    fun isCompoundSwipeUp(dyPx: Float, density: Float): Boolean {
        if (density <= 0f) return false
        return dyPx <= -(COMPOUND_SWIPE_UP_THRESHOLD_DP * density)
    }

    fun resolveCompoundPunctuation(chinese: Boolean, dyPx: Float, density: Float): String {
        val punct = compoundPunctuation(chinese)
        return if (isCompoundSwipeUp(dyPx, density)) punct.secondary else punct.primary
    }

    /**
     * Left key on Row 2 in LETTERS page:
     * - Clean symmetric Shift (`⇧`) in English AND in Chinese idle (!composing),
     *   allowing single-tap uppercase English initials in Chinese mode.
     * - Automatically switches to syllable separator `'` ONLY while Chinese pinyin is composing.
     */
    fun shouldShowApostropheLeftKey(chinese: Boolean, composing: Boolean): Boolean =
        chinese && composing

    fun allowsEnglishAssist(
        chinese: Boolean,
        profile: InputFieldProfile,
        composing: Boolean
    ): Boolean = !chinese && !composing && !profile.secure && !profile.forceAsciiEnglish && !profile.disablePinyin

    /**
     * Sentence-start auto-capitalization in English mode (non-email/URI/password):
     * triggers at start of field, start of new line, or after `. ` / `! ` / `? `.
     */
    fun shouldAutoCapitalize(textBeforeCursor: CharSequence?): Boolean {
        if (textBeforeCursor.isNullOrEmpty()) return true
        var i = textBeforeCursor.length - 1
        val last = textBeforeCursor[i]
        if (last == '\n' || last == '\r') return true
        if (last != ' ' && last != '\t') return false
        while (i >= 0 && (textBeforeCursor[i] == ' ' || textBeforeCursor[i] == '\t')) {
            i--
        }
        if (i < 0) return true
        val prev = textBeforeCursor[i]
        return prev == '\n' || prev == '\r' || prev == '.' || prev == '!' || prev == '?'
    }

    /**
     * Double-space period replacement in English mode (non-email/URI/password, not composing):
     * two spaces within 400ms when the preceding character before the first space is alphanumeric.
     */
    fun shouldConvertDoubleSpaceToPeriod(
        elapsedMs: Long,
        textBeforeCursor: CharSequence?
    ): Boolean {
        if (elapsedMs !in 0L..DOUBLE_SPACE_PERIOD_MS) return false
        if (textBeforeCursor == null || textBeforeCursor.length < 2) return false
        val len = textBeforeCursor.length
        if (textBeforeCursor[len - 1] != ' ') return false
        val beforeSpace = textBeforeCursor[len - 2]
        return beforeSpace.isLetterOrDigit()
    }
}

internal enum class DrawerToolId {
    CLIPBOARD,
    AI_POLISH,
    SWITCH_IME,
    ONE_HANDED,
    NUMPAD,
    HIDE_KEYBOARD
}

/**
 * Pure Kotlin specification for the deduplicated 2x3 drawer tool deck:
 * - Host switching lives exclusively in the drawer top bar center pill.
 * - Voice dictation lives exclusively in the main keyboard top bar Mint wave pill.
 * - Settings lives exclusively in the drawer top bar right Squircle button.
 * - The 2x3 grid owns exactly 6 non-overlapping utility cards with dynamic subtitles.
 */
internal object IMEDrawerSpec {
    const val ROWS = 2
    const val COLS = 3
    const val TOTAL_CARDS = ROWS * COLS // 6

    val ROW_1 = listOf(
        DrawerToolId.CLIPBOARD,
        DrawerToolId.AI_POLISH,
        DrawerToolId.SWITCH_IME
    )

    val ROW_2 = listOf(
        DrawerToolId.ONE_HANDED,
        DrawerToolId.NUMPAD,
        DrawerToolId.HIDE_KEYBOARD
    )

    val ALL_CARDS = ROW_1 + ROW_2

    fun clipboardSubtitle(hasShareLink: Boolean, hasContent: Boolean): String = when {
        hasShareLink -> "含分享链接"
        hasContent -> "点击查看"
        else -> "剪贴板为空"
    }

    fun oneHandedSubtitle(mode: OneHandedMode): String = when (mode) {
        OneHandedMode.NORMAL -> "全宽"
        OneHandedMode.LEFT -> "左手"
        OneHandedMode.RIGHT -> "右手"
    }

    fun numpadSubtitle(isNumpadActive: Boolean): String =
        if (isNumpadActive) "返回字母" else "3×4 大键"
}
