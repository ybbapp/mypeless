package dev.mygo

import kotlin.math.roundToInt

/**
 * Pure Kotlin layout height contract for Mypeless Android IME.
 *
 * Kept free of android.* dependencies so JVM unit tests (PinyinTest.kt) can
 * directly assert the exact dp/px geometry, MeasureSpec clamping, and
 * InputMethodService inset math without a device or Robolectric.
 */
internal object IMELayoutSpec {
    const val PORTRAIT_TOP_STRIP_DP = 44
    const val PORTRAIT_KEY_ROW_DP = 54
    const val PORTRAIT_BODY_BOTTOM_PAD_DP = 6
    const val PORTRAIT_BODY_DP = PORTRAIT_KEY_ROW_DP * 4 + PORTRAIT_BODY_BOTTOM_PAD_DP // 222dp
    const val PORTRAIT_TOTAL_DP = PORTRAIT_TOP_STRIP_DP + PORTRAIT_BODY_DP // 266dp

    const val LANDSCAPE_TOP_STRIP_DP = 38
    const val LANDSCAPE_KEY_ROW_DP = 42
    const val LANDSCAPE_BODY_BOTTOM_PAD_DP = 2
    const val LANDSCAPE_BODY_DP = LANDSCAPE_KEY_ROW_DP * 4 + LANDSCAPE_BODY_BOTTOM_PAD_DP // 170dp
    const val LANDSCAPE_TOTAL_DP = LANDSCAPE_TOP_STRIP_DP + LANDSCAPE_BODY_DP // 208dp

    // Inline Autofill chip geometry inside TopStrip (API 30+)
    const val PORTRAIT_INLINE_CHIP_HEIGHT_DP = 34
    const val LANDSCAPE_INLINE_CHIP_HEIGHT_DP = 28
    const val INLINE_CHIP_MIN_WIDTH_DP = 68
    const val INLINE_MAX_SUGGESTION_COUNT = 6
    const val INLINE_NORMAL_RESERVED_CHROME_DP = 90 // [drawer 36dp] + [mic 38dp] + [horizontal paddings 16dp]
    const val INLINE_SECURE_RESERVED_CHROME_DP = 16 // horizontal paddings only

    fun topStripDp(landscape: Boolean): Int =
        if (landscape) LANDSCAPE_TOP_STRIP_DP else PORTRAIT_TOP_STRIP_DP

    fun keyRowDp(landscape: Boolean): Int =
        if (landscape) LANDSCAPE_KEY_ROW_DP else PORTRAIT_KEY_ROW_DP

    fun bodyBottomPadDp(landscape: Boolean): Int =
        if (landscape) LANDSCAPE_BODY_BOTTOM_PAD_DP else PORTRAIT_BODY_BOTTOM_PAD_DP

    fun bodyDp(landscape: Boolean): Int =
        if (landscape) LANDSCAPE_BODY_DP else PORTRAIT_BODY_DP

    fun shouldCollapseTopStrip(secure: Boolean, hasInlineAutofill: Boolean): Boolean =
        secure && !hasInlineAutofill

    fun totalDp(landscape: Boolean, secure: Boolean, hasInlineAutofill: Boolean = false): Int =
        if (shouldCollapseTopStrip(secure, hasInlineAutofill)) bodyDp(landscape)
        else topStripDp(landscape) + bodyDp(landscape)

    fun dpToPx(dp: Int, density: Float): Int =
        (dp * density).roundToInt().coerceAtLeast(0)

    fun topStripHeightPx(landscape: Boolean, density: Float): Int =
        dpToPx(topStripDp(landscape), density)

    fun bodyHeightPx(landscape: Boolean, density: Float): Int =
        dpToPx(bodyDp(landscape), density)

    fun totalHeightPx(
        landscape: Boolean,
        secure: Boolean,
        density: Float,
        hasInlineAutofill: Boolean = false
    ): Int =
        if (shouldCollapseTopStrip(secure, hasInlineAutofill)) bodyHeightPx(landscape, density)
        else topStripHeightPx(landscape, density) + bodyHeightPx(landscape, density)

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
}
