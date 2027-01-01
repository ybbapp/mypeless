package dev.mygo

import kotlin.math.hypot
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

    // Narrow band directly below keyboard bottom edge inside the standalone portrait chin
    // snapped to Row 3 keys (leaving the remaining 36dp+ untouched for system gestures).
    const val BOTTOM_CHIN_SNAP_BAND_DP = 12f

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
     * Exact screen-space coordinate fallback for pre-API-29 multi-touch MotionEvents where
     * `getRawX(idx)/getRawY(idx)` is unavailable.
     */
    fun computeRawPointerCoord(raw0: Float, local0: Float, localI: Float): Float =
        (raw0 - local0) + localI

    /**
     * Multi-touch screen-coordinate hit test for EmbeddedKeyboardController.
     * Checks [actionIndex] first and then every other active pointer index.
     * Returns true iff at least one pointer falls inside `[rectLeft, rectTop, rectRight, rectBottom)`.
     */
    fun containsAnyPointer(
        rectLeft: Float,
        rectTop: Float,
        rectRight: Float,
        rectBottom: Float,
        actionIndex: Int,
        pointerXs: FloatArray,
        pointerYs: FloatArray,
        pointerCount: Int = minOf(pointerXs.size, pointerYs.size)
    ): Boolean {
        if (pointerCount <= 0 || rectRight <= rectLeft || rectBottom <= rectTop) return false
        fun inside(x: Float, y: Float): Boolean =
            x >= rectLeft && x < rectRight && y >= rectTop && y < rectBottom
        if (actionIndex in 0 until pointerCount && inside(pointerXs[actionIndex], pointerYs[actionIndex])) {
            return true
        }
        for (i in 0 until pointerCount) {
            if (i == actionIndex) continue
            if (inside(pointerXs[i], pointerYs[i])) return true
        }
        return false
    }

    /**
     * Returns true when a portrait ACTION_DOWN in the standalone IME root lands in the narrow
     * `0..12dp` band immediately beneath [keyboardBottomPx] while a bottom chin is active.
     * Everything below that band remains completely untouched for system navigation gestures.
     */
    fun shouldSnapBottomChinTouch(
        isLandscape: Boolean,
        paddingBottomPx: Int,
        keyboardBottomPx: Float,
        touchY: Float,
        density: Float
    ): Boolean {
        if (isLandscape || paddingBottomPx <= 0 || density <= 0f) return false
        val bandPx = minOf(BOTTOM_CHIN_SNAP_BAND_DP * density, paddingBottomPx.toFloat())
        return touchY >= keyboardBottomPx && touchY <= keyboardBottomPx + bandPx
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
    const val FAST_TYPING_SWITCH_REDIRECT_MS = 70L
    const val CHAR_RETARGET_DEADBAND_MIN_DP = 8f
    const val CHAR_RETARGET_DEADBAND_WIDTH_RATIO = 0.24f
    const val CHAR_RETARGET_CENTER_ADVANTAGE_DP = 3f
    const val CHAR_CANCEL_SIDE_DP = 24f
    const val THUMB_Y_BIAS_DP = -2.0f
    const val PINYIN_GAP_BIAS_DP = 4.5f

    /**
     * Zero-silent-drop bottom-row switch guard:
     * - Any tap inside a switch key's visual face (`y >= visualTop`) ALWAYS responds immediately.
     * - Only when [composing] is true, [elapsedSinceLetterMs] is in `0 until 70L`, and the tap
     *   falls strictly inside the top visual gap (`y < visualTop`) should the caller redirect
     *   upward to the Row 2 character key directly above (or fire the switch key if none).
     */
    fun shouldRedirectFastTypingSwitchToRow2(
        elapsedSinceLetterMs: Long,
        composing: Boolean,
        y: Float,
        visualTop: Float
    ): Boolean =
        composing &&
            elapsedSinceLetterMs in 0L until FAST_TYPING_SWITCH_REDIRECT_MS &&
            y < visualTop

    /**
     * Row 2 left-function hit-box rule: only let the first letter (`z`) expand 3dp left
     * toward control keys like Shift; keep Chinese composing apostrophe (`'`) faithful to its
     * visual seam.
     */
    fun shouldExpandRow2LeftLetter(
        leftIsControl: Boolean,
        leftIsApostrophe: Boolean
    ): Boolean = leftIsControl && !leftIsApostrophe

    /**
     * Character-key ACTION_MOVE hysteresis / deadband:
     * - Leaving the initial pressed key requires moving farther than
     *   `max(8dp, startKeyWidth * 0.24f)` from `(downX, downY)`.
     * - Both leaving the initial key and subsequent continuous slides require the next key's
     *   center to be closer than the current key's center by at least `3dp`.
     */
    fun shouldRetargetCharacterKey(
        stillOnStartKey: Boolean,
        downX: Float,
        downY: Float,
        curX: Float,
        curY: Float,
        startKeyWidthPx: Float,
        currentCenterX: Float,
        currentCenterY: Float,
        nextCenterX: Float,
        nextCenterY: Float,
        density: Float
    ): Boolean {
        if (density <= 0f) return false
        if (stillOnStartKey) {
            val deadbandPx = maxOf(
                CHAR_RETARGET_DEADBAND_MIN_DP * density,
                startKeyWidthPx * CHAR_RETARGET_DEADBAND_WIDTH_RATIO
            )
            val moveDist = hypot((curX - downX).toDouble(), (curY - downY).toDouble()).toFloat()
            if (moveDist <= deadbandPx) return false
        }
        val advantagePx = CHAR_RETARGET_CENTER_ADVANTAGE_DP * density
        val curDist = hypot((curX - currentCenterX).toDouble(), (curY - currentCenterY).toDouble()).toFloat()
        val nextDist = hypot((curX - nextCenterX).toDouble(), (curY - nextCenterY).toDouble()).toFloat()
        return nextDist + advantagePx < curDist
    }

    /**
     * Euclidean distance from point `(px, py)` to axis-aligned rectangle `[left, top, right, bottom]`.
     * Returns 0f when inside or on the border.
     */
    fun distanceToRect(
        px: Float,
        py: Float,
        left: Float,
        top: Float,
        right: Float,
        bottom: Float
    ): Float {
        val dx = when {
            px < left -> left - px
            px > right -> px - right
            else -> 0f
        }
        val dy = when {
            py < top -> top - py
            py > bottom -> py - bottom
            else -> 0f
        }
        return hypot(dx.toDouble(), dy.toDouble()).toFloat()
    }

    /**
     * Effective gap-snapping distance for a letter candidate (lower wins).
     * Grants a `-4.5dp` advantage to legal Mandarin pinyin continuations strictly during
     * Chinese composing/letters mode inside inter-letter visual gaps.
     */
    fun effectiveGapDistance(
        rawDistPx: Float,
        letter: Char,
        chinesePinyinActive: Boolean,
        continuationMask: Int,
        density: Float
    ): Float {
        if (!chinesePinyinActive || density <= 0f) return rawDistPx
        val lower = letter.lowercaseChar()
        if (lower !in 'a'..'z') return rawDistPx
        val isValid = (continuationMask and (1 shl (lower - 'a'))) != 0
        return if (isValid) rawDistPx - PINYIN_GAP_BIAS_DP * density else rawDistPx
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

/**
 * Lightweight, zero-allocation Mandarin pinyin continuation matcher for inter-letter gap
 * hit-target biasing on the LETTERS keyboard page (aligned 1:1 with iOS and PinyinDecoder).
 *
 * Uses a flat prefix trie built once over the 416 standard Mandarin syllables and a 6-bit
 * rolling DP over the trailing raw pinyin segment (after the last apostrophe `'`).
 */
internal object PinyinContinuationSpec {
    private val STANDARD_SYLLABLES = arrayOf(
        "a", "ai", "an", "ang", "ao",
        "ba", "bai", "ban", "bang", "bao", "bei", "ben", "beng", "bi", "bian", "biao", "bie", "bin", "bing", "bo", "bu",
        "ca", "cai", "can", "cang", "cao", "ce", "cei", "cen", "ceng", "cha", "chai", "chan", "chang", "chao", "che", "chen", "cheng", "chi", "chong", "chou", "chu", "chua", "chuai", "chuan", "chuang", "chui", "chun", "chuo", "ci", "cong", "cou", "cu", "cuan", "cui", "cun", "cuo",
        "da", "dai", "dan", "dang", "dao", "de", "dei", "den", "deng", "di", "dia", "dian", "diao", "die", "ding", "diu", "dong", "dou", "du", "duan", "dui", "dun", "duo",
        "e", "ei", "en", "eng", "er",
        "fa", "fan", "fang", "fei", "fen", "feng", "fiao", "fo", "fou", "fu",
        "ga", "gai", "gan", "gang", "gao", "ge", "gei", "gen", "geng", "gong", "gou", "gu", "gua", "guai", "guan", "guang", "gui", "gun", "guo",
        "ha", "hai", "han", "hang", "hao", "he", "hei", "hen", "heng", "hong", "hou", "hu", "hua", "huai", "huan", "huang", "hui", "hun", "huo",
        "ji", "jia", "jian", "jiang", "jiao", "jie", "jin", "jing", "jiong", "jiu", "ju", "juan", "jue", "jun",
        "ka", "kai", "kan", "kang", "kao", "ke", "kei", "ken", "keng", "kong", "kou", "ku", "kua", "kuai", "kuan", "kuang", "kui", "kun", "kuo",
        "la", "lai", "lan", "lang", "lao", "le", "lei", "leng", "li", "lia", "lian", "liang", "liao", "lie", "lin", "ling", "liu", "lo", "long", "lou", "lu", "luan", "lue", "lun", "luo", "lv", "lve",
        "ma", "mai", "man", "mang", "mao", "me", "mei", "men", "meng", "mi", "mian", "miao", "mie", "min", "ming", "miu", "mo", "mou", "mu",
        "na", "nai", "nan", "nang", "nao", "ne", "nei", "nen", "neng", "ni", "nian", "niang", "niao", "nie", "nin", "ning", "niu", "nong", "nou", "nu", "nuan", "nue", "nun", "nuo", "nv", "nve",
        "o", "ou",
        "pa", "pai", "pan", "pang", "pao", "pei", "pen", "peng", "pi", "pian", "piao", "pie", "pin", "ping", "po", "pou", "pu",
        "qi", "qia", "qian", "qiang", "qiao", "qie", "qin", "qing", "qiong", "qiu", "qu", "quan", "que", "qun",
        "ran", "rang", "rao", "re", "ren", "reng", "ri", "rong", "rou", "ru", "rua", "ruan", "rui", "run", "ruo",
        "sa", "sai", "san", "sang", "sao", "se", "sen", "seng", "sha", "shai", "shan", "shang", "shao", "she", "shei", "shen", "sheng", "shi", "shou", "shu", "shua", "shuai", "shuan", "shuang", "shui", "shun", "shuo", "si", "song", "sou", "su", "suan", "sui", "sun", "suo",
        "ta", "tai", "tan", "tang", "tao", "te", "tei", "teng", "ti", "tian", "tiao", "tie", "ting", "tong", "tou", "tu", "tuan", "tui", "tun", "tuo",
        "wa", "wai", "wan", "wang", "wei", "wen", "weng", "wo", "wu",
        "xi", "xia", "xian", "xiang", "xiao", "xie", "xin", "xing", "xiong", "xiu", "xu", "xuan", "xue", "xun",
        "ya", "yan", "yang", "yao", "ye", "yi", "yin", "ying", "yo", "yong", "you", "yu", "yuan", "yue", "yun",
        "za", "zai", "zan", "zang", "zao", "ze", "zei", "zen", "zeng", "zha", "zhai", "zhan", "zhang", "zhao", "zhe", "zhei", "zhen", "zheng", "zhi", "zhong", "zhou", "zhu", "zhua", "zhuai", "zhuan", "zhuang", "zhui", "zhun", "zhuo", "zi", "zong", "zou", "zu", "zuan", "zui", "zun", "zuo"
    )

    val SYLLABLE_COUNT: Int get() = STANDARD_SYLLABLES.size

    private const val ALPHA = 26
    private const val MAX_SYL_LEN = 6

    private val children: IntArray
    private val childMask: IntArray
    private val isSyllable: BooleanArray

    /**
     * Bitmask of letters allowed to begin a new Mandarin syllable (excludes `i`, `u`, `v`).
     */
    val NEW_SYLLABLE_START_MASK: Int

    init {
        val childList = ArrayList<Int>(480 * ALPHA)
        val maskList = ArrayList<Int>(480)
        val endList = ArrayList<Boolean>(480)
        fun allocNode(): Int {
            val id = maskList.size
            repeat(ALPHA) { childList.add(-1) }
            maskList.add(0)
            endList.add(false)
            return id
        }
        allocNode() // root = 0
        for (syl in STANDARD_SYLLABLES) {
            var node = 0
            for (i in 0 until syl.length) {
                val c = syl[i] - 'a'
                if (c !in 0 until ALPHA) continue
                val slot = node * ALPHA + c
                var next = childList[slot]
                if (next < 0) {
                    next = allocNode()
                    childList[slot] = next
                    maskList[node] = maskList[node] or (1 shl c)
                }
                node = next
            }
            endList[node] = true
        }
        children = childList.toIntArray()
        childMask = maskList.toIntArray()
        isSyllable = endList.toBooleanArray()
        // Explicitly strip i/u/v (already absent from standard syllables, enforced as invariant).
        val forbidden = (1 shl ('i' - 'a')) or (1 shl ('u' - 'a')) or (1 shl ('v' - 'a'))
        NEW_SYLLABLE_START_MASK = childMask[0] and forbidden.inv()
    }

    private fun walkNode(raw: CharSequence, start: Int, end: Int): Int {
        var node = 0
        for (i in start until end) {
            val ch = raw[i].lowercaseChar()
            val idx = ch - 'a'
            if (idx !in 0 until ALPHA) return -1
            node = children[node * ALPHA + idx]
            if (node < 0) return -1
        }
        return node
    }

    /**
     * Returns a 26-bit mask where bit `(ch - 'a')` is 1 iff lowercase ASCII letter `ch`
     * can legally continue the current trailing pinyin syllable or start a new valid
     * Mandarin syllable (excluding `i`, `u`, `v` at syllable start).
     *
     * Zero heap allocations. Returns 0 only when the trailing segment cannot be parsed
     * as valid pinyin syllables/prefixes (caller falls back to pure geometric hit testing).
     */
    fun validContinuationMask(rawInput: CharSequence): Int {
        val total = rawInput.length
        if (total == 0) return NEW_SYLLABLE_START_MASK
        var chunkStart = total
        while (chunkStart > 0) {
            val ch = rawInput[chunkStart - 1]
            if (ch == '\'' || !(ch in 'a'..'z' || ch in 'A'..'Z')) break
            chunkStart--
        }
        val chunkLen = total - chunkStart
        if (chunkLen == 0) return NEW_SYLLABLE_START_MASK

        // Rolling 6-bit DP: bit 0 is dp[i], bit d is dp[i - d] (d in 0..5).
        var validEndMask = 1
        for (i in 1..chunkLen) {
            val maxL = minOf(MAX_SYL_LEN, i)
            var dpI = false
            for (l in 1..maxL) {
                if ((validEndMask and (1 shl (l - 1))) == 0) continue
                val node = walkNode(rawInput, chunkStart + i - l, chunkStart + i)
                if (node >= 0 && isSyllable[node]) {
                    dpI = true
                    break
                }
            }
            validEndMask = ((validEndMask shl 1) or (if (dpI) 1 else 0)) and 0x3F
        }

        var result = 0
        val maxTail = minOf(MAX_SYL_LEN - 1, chunkLen)
        for (tailLen in 0..maxTail) {
            if ((validEndMask and (1 shl tailLen)) == 0) continue
            if (tailLen == 0) {
                result = result or NEW_SYLLABLE_START_MASK
            } else {
                val node = walkNode(rawInput, total - tailLen, total)
                if (node >= 0) {
                    result = result or childMask[node]
                }
            }
        }
        return result
    }

    fun canContinue(rawInput: CharSequence, letter: Char): Boolean {
        val lower = letter.lowercaseChar()
        if (lower !in 'a'..'z') return false
        return (validContinuationMask(rawInput) and (1 shl (lower - 'a'))) != 0
    }
}

internal enum class KeyboardPage {
    LETTERS,
    NUMBERS,
    SYMBOLS,
    NUMPAD
}

internal enum class KeyKind {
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

internal data class KeySnapshot(
    val kind: KeyKind, val value: String, val label: String, val row: Int, val col: Int,
    val page: KeyboardPage, val secondaryLabel: String = ""
) {
    val isChar = kind == KeyKind.CHAR || kind == KeyKind.APOSTROPHE
    val stopsDelete = isChar || kind == KeyKind.COMPOUND_PUNCT || kind == KeyKind.SPACE
    val letter = page == KeyboardPage.LETTERS && kind == KeyKind.CHAR && value.singleOrNull()?.isLetter() == true
    // Built with the key, so a held Shift needs no String or snapshot allocation on DOWN.
    private val uppercase = if (letter && value[0].isLowerCase()) {
        copy(value = value.uppercase(), label = label.uppercase())
    } else null

    fun chord(): KeySnapshot = uppercase ?: this
}

internal class ShiftState {
    var shift = false
    var locked = false
    private var lastTap: Long? = null

    fun reset() {
        shift = false
        locked = false
        lastTap = null
    }

    fun tap(now: Long) {
        val previous = lastTap
        locked = shift && !locked && previous != null && now - previous in 0L until 400L
        shift = locked || !shift
        lastTap = now
    }
}

internal open class KeyPress {
    var layoutVersion = 0L
        private set
    lateinit var down: KeySnapshot
        private set
    lateinit var selected: KeySnapshot
    var committed = false
    var usedAsChord = false
    var chorded = false

    fun begin(version: Long, snapshot: KeySnapshot) {
        layoutVersion = version
        down = snapshot
        selected = snapshot
        committed = false
        usedAsChord = false
        chorded = false
    }

    fun canCalibrate(page: KeyboardPage, onFace: Boolean, oldRaw: String, newRaw: String): Boolean =
        down.letter && !onFace && down.page == page && oldRaw != newRaw

    fun precedes(next: KeyPress): Boolean {
        if (committed) return false
        if (down.kind == KeyKind.SHIFT) {
            if (next.down.letter) {
                usedAsChord = true
                next.chorded = true
                next.selected = next.down.chord()
            }
            return false
        }
        return down.kind != KeyKind.LANG_TOGGLE
    }

    fun settle(): KeySnapshot? {
        if (committed || usedAsChord) return null
        committed = true
        return selected
    }
}

internal class DeleteRepeat {
    var pointerId = -1
        private set

    fun start(id: Int) { pointerId = id }
    fun stop() { pointerId = -1 }
    fun interrupt(key: KeySnapshot): Boolean {
        if (pointerId < 0 || !key.stopsDelete) return false
        stop()
        return true
    }
}

internal class PressedCounts {
    private val counts = IntArray(64)
    fun move(from: Int?, to: Int?) {
        if (from != null) counts[from]--
        if (to != null) counts[to]++
    }
    operator fun get(slot: Int) = counts[slot]
    fun clear() = counts.fill(0)
}

internal fun insideTypingBounds(x: Float, y: Float, width: Int, height: Int, density: Float): Boolean {
    val side = IMEKeyboardLayoutSpec.CHAR_CANCEL_SIDE_DP * density
    return x >= -side && x <= width + side && y >= -28f * density && y <= height + 20f * density
}

internal fun insideControlBounds(
    x: Float, y: Float, left: Float, top: Float, right: Float, bottom: Float, density: Float
): Boolean {
    val slop = 20f * density
    return x >= left - slop && x <= right + slop && y >= top - slop && y <= bottom + slop
}

internal class TouchCell(
    val slot: Int, val token: Char?,
    val left: Float, val top: Float, val right: Float, val bottom: Float,
    val hitLeft: Float, val hitRight: Float
) {
    fun contains(x: Float, y: Float) = x >= left && x < right && y >= top && y < bottom
}

internal class TouchGrid(
    val span: OneHandedSpan, val rowHeight: Float, private val density: Float,
    private val verticalInset: Float, private val page: KeyboardPage
) {
    private val letters = page == KeyboardPage.LETTERS
    val rows = Array(4) { ArrayList<TouchCell>(10) }

    fun addRow(row: Int, weights: List<Float>, tokens: List<Char?>, firstSlot: Int) {
        val indent = if (letters && row == 1) span.contentWidthPx * 0.05f else 0f
        val inset = density * if (span.active) 2f else 2.5f
        val usable = (span.contentWidthPx - 2 * indent - 6 * density).coerceAtLeast(1f)
        val total = weights.sumOf { it.toDouble() }.toFloat()
        val expand = row == 2 && page != KeyboardPage.NUMPAD
        val expandLeft = expand && IMEKeyboardLayoutSpec.shouldExpandRow2LeftLetter(
            leftIsControl = true, leftIsApostrophe = tokens.first() == '\''
        )
        var x = span.contentLeftPx + indent + 3 * density
        var hitLeft = span.contentLeftPx
        for (i in weights.indices) {
            val end = x + usable * (weights[i] / total)
            val hitRight = when {
                i == weights.lastIndex -> span.contentRightPx
                expandLeft && i == 0 -> end - 3 * density
                expand && i == weights.lastIndex - 1 -> end + 3 * density
                else -> end
            }
            rows[row].add(TouchCell(firstSlot + i, tokens[i],
                x + inset, row * rowHeight + verticalInset, end - inset, (row + 1) * rowHeight - verticalInset,
                hitLeft, hitRight))
            hitLeft = hitRight
            x = end
        }
    }

    // Four half-open bands cover the body, including the bottom padding.
    inline fun hit(x: Float, y: Float, mask: () -> Int): TouchCell {
        val row = when {
            y < rowHeight -> 0
            y < 2 * rowHeight -> 1
            y < 3 * rowHeight -> 2
            else -> 3
        }
        val cells = rows[row]
        for (i in cells.indices) if (cells[i].contains(x, y)) return cells[i]
        if (!letters || row == 3) {
            for (i in cells.indices) if (x < cells[i].hitRight) return cells[i]
            return cells.last()
        }
        val first = cells.first()
        val last = cells.last()
        if (row == 1 || row == 2) {
            if (x < first.left) return first
            if (x >= last.right) return last
        }
        if (row == 2) {
            val z = cells[1]
            val m = cells[cells.lastIndex - 1]
            if (first.token != null && x < (first.right + z.left) / 2) return first
            if (x >= first.right && x < z.left) return z
            if (x >= m.right && x < last.left) return m
        }
        return nearestLetter(x, y, mask())
    }

    fun nearestLetter(x: Float, y: Float, mask: Int): TouchCell {
        val adjusted = y + IMEKeyboardLayoutSpec.THUMB_Y_BIAS_DP * density
        var best = rows[0][0]
        var distance = Float.MAX_VALUE
        var center = Float.MAX_VALUE
        for (row in 0..2) {
            val cells = rows[row]
            for (i in cells.indices) {
                val cell = cells[i]
                val token = cell.token ?: continue
                if (!token.isLetter()) continue
                val raw = IMEKeyboardLayoutSpec.distanceToRect(x, adjusted, cell.left, cell.top, cell.right, cell.bottom)
                val score = IMEKeyboardLayoutSpec.effectiveGapDistance(raw, token, mask != 0, mask, density)
                val dx = x - (cell.left + cell.right) / 2
                val dy = adjusted - (cell.top + cell.bottom) / 2
                val squared = dx * dx + dy * dy
                if (score < distance - 0.001f || (kotlin.math.abs(score - distance) <= 0.001f && squared < center)) {
                    best = cell
                    distance = score
                    center = squared
                }
            }
        }
        return best
    }
}

// MotionEvent ids are stable across index changes and occupy bits 0..31.
internal class PointerPartition(val owned: MutableSet<Int> = mutableSetOf()) {
    var bits = 0
        private set

    fun begin(id: Int, inside: Boolean) {
        if (inside) {
            owned.add(id)
            bits = bits or (1 shl id)
        }
    }

    fun end(id: Int) {
        owned.remove(id)
        bits = bits and (1 shl id).inv()
    }

    fun clear() {
        owned.clear()
        bits = 0
    }

    // On a pointer transition only its owner receives the action. MOVE/CANCEL reach both.
    inline fun route(
        size: Int, changedIndex: Int, keyboard: Boolean, idAt: (Int) -> Int,
        deliver: (count: Int, actionIndex: Int) -> Unit
    ) {
        if (changedIndex >= 0 && !includes(idAt(changedIndex), keyboard)) return
        var count = 0
        var index = 0
        for (i in 0 until size) {
            if (!includes(idAt(i), keyboard)) continue
            if (i == changedIndex) index = count
            count++
        }
        if (count != 0) deliver(count, index)
    }

    fun includes(id: Int, keyboard: Boolean) = ((bits and (1 shl id)) != 0) == keyboard
}
