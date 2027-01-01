package dev.mygo

import android.graphics.Canvas
import android.graphics.ColorFilter
import android.graphics.Paint
import android.graphics.Path
import android.graphics.PixelFormat
import android.graphics.RectF
import android.graphics.drawable.Drawable
import kotlin.math.roundToInt

/**
 * Base class for crisp, zero-allocation Android Canvas vector icons rendered inside Mypeless IME.
 */
internal abstract class VectorGlyphDrawable(private val sizePx: Int) : Drawable() {
    protected var currentAlpha: Int = 255
    override fun getIntrinsicWidth() = sizePx
    override fun getIntrinsicHeight() = sizePx
    override fun setAlpha(alpha: Int) { currentAlpha = alpha }
    override fun setColorFilter(colorFilter: ColorFilter?) {}
    @Suppress("OVERRIDE_DEPRECATION")
    override fun getOpacity() = PixelFormat.TRANSLUCENT
}

/**
 * Original Mypeless dual-tone BrandMark directly inspired by icon/app.png:
 * - Rounded folded geometric "M" with crisp foreground rising pillars (primaryColor)
 *   and layered descending diagonals (secondaryColor);
 * - Mint-teal soundwave ribbon weaving behind the front pillars and over the back diagonals,
 *   sweeping upward to the right and terminating in a crisp mint pulse dot;
 * - Optional top-right host connection status dot with a canvas-matched outer ring.
 */
internal class MypelessBrandMarkDrawable(
    private val primaryColor: Int,
    private val secondaryColor: Int,
    private val waveColor: Int,
    private val statusDotColor: Int?,
    private val ringColor: Int,
    private val density: Float,
    sizeDp: Int = 22
) : VectorGlyphDrawable((sizeDp * density).roundToInt()) {
    private val backPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        style = Paint.Style.STROKE
        strokeCap = Paint.Cap.ROUND
        strokeJoin = Paint.Join.ROUND
    }
    private val frontPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        style = Paint.Style.STROKE
        strokeCap = Paint.Cap.ROUND
        strokeJoin = Paint.Join.ROUND
    }
    private val wavePaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        style = Paint.Style.STROKE
        strokeCap = Paint.Cap.ROUND
        strokeJoin = Paint.Join.ROUND
    }
    private val dotPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        style = Paint.Style.FILL
    }
    private val ringPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        style = Paint.Style.FILL
    }
    private val wavePath = Path()

    override fun draw(canvas: Canvas) {
        val cx = bounds.exactCenterX()
        val cy = bounds.exactCenterY()
        val s = minOf(bounds.width(), bounds.height()) / 24f

        val yTop = cy - 4.8f * s
        val yBot = cy + 5.6f * s
        val xL0 = cx - 9.0f * s
        val xL1 = cx - 5.2f * s
        val xMid = cx - 1.3f * s
        val xR1 = cx + 2.5f * s
        val xR2 = cx + 5.7f * s

        val pillarWidth = 2.55f * s
        backPaint.color = secondaryColor
        backPaint.alpha = currentAlpha
        backPaint.strokeWidth = pillarWidth

        frontPaint.color = primaryColor
        frontPaint.alpha = currentAlpha
        frontPaint.strokeWidth = pillarWidth

        wavePaint.color = waveColor
        wavePaint.alpha = currentAlpha
        wavePaint.strokeWidth = 1.95f * s

        // 1. Layered descending back diagonals of "M"
        canvas.drawLine(xL1, yTop, xMid, yBot, backPaint)
        canvas.drawLine(xR1, yTop, xR2, yBot, backPaint)

        // 2. Mint-teal soundwave weaving across back strokes, dipping through the valley and rising right
        wavePath.reset()
        wavePath.moveTo(cx - 7.3f * s, cy + 0.6f * s)
        wavePath.cubicTo(
            cx - 4.4f * s, cy - 3.6f * s,
            cx - 1.5f * s, cy - 1.2f * s,
            cx + 0.6f * s, cy + 1.8f * s
        )
        wavePath.cubicTo(
            cx + 2.9f * s, cy + 5.2f * s,
            cx + 5.6f * s, cy + 5.2f * s,
            cx + 8.1f * s, cy + 1.6f * s
        )
        canvas.drawPath(wavePath, wavePaint)

        // 3. Crisp foreground rising pillars of "M" (drawn over the wave for authentic folded ribbon weave)
        canvas.drawLine(xL0, yBot, xL1, yTop, frontPaint)
        canvas.drawLine(xMid, yBot, xR1, yTop, frontPaint)

        // 4. Mint pulse dot at the rising tail of the soundwave
        dotPaint.color = waveColor
        dotPaint.alpha = currentAlpha
        canvas.drawCircle(cx + 9.4f * s, cy - 1.0f * s, 1.55f * s, dotPaint)

        // 5. Optional top-right host connection status dot with canvas-colored outer halo
        if (statusDotColor != null) {
            val dotX = cx + 8.6f * s
            val dotY = cy - 8.2f * s
            ringPaint.color = ringColor
            ringPaint.alpha = currentAlpha
            canvas.drawCircle(dotX, dotY, 3.1f * s, ringPaint)
            dotPaint.color = statusDotColor
            dotPaint.alpha = currentAlpha
            canvas.drawCircle(dotX, dotY, 2.0f * s, dotPaint)
        }
    }
}

/**
 * Mypeless 5-bar sculptural soundwave pulse icon (bar height ratios: 0.38 / 0.72 / 1.0 / 0.68 / 0.42).
 * Replaces generic microphone glyphs in the top bar.
 */
internal class WaveformPulseDrawable(
    private val baseColor: Int,
    private val density: Float,
    sizeDp: Int = 18
) : VectorGlyphDrawable((sizeDp * density).roundToInt()) {
    companion object {
        private val RATIOS = floatArrayOf(0.38f, 0.72f, 1.0f, 0.68f, 0.42f)
    }

    private val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.STROKE
        strokeCap = Paint.Cap.ROUND
    }

    override fun draw(canvas: Canvas) {
        paint.color = baseColor
        paint.alpha = currentAlpha
        val cx = bounds.exactCenterX()
        val cy = bounds.exactCenterY()
        val s = minOf(bounds.width(), bounds.height()) / 18f
        paint.strokeWidth = 1.85f * s
        val stepX = 3.15f * s
        val maxHalfH = 6.2f * s
        for (i in RATIOS.indices) {
            val x = cx + (i - 2) * stepX
            val halfH = maxHalfH * RATIOS[i]
            canvas.drawLine(x, cy - halfH, x, cy + halfH, paint)
        }
    }
}

/**
 * Mypeless geometric 4-point prismatic spark (concave primary star + upper-right micro star).
 */
internal class MypelessSparkDrawable(
    private val baseColor: Int,
    private val density: Float,
    sizeDp: Int = 18
) : VectorGlyphDrawable((sizeDp * density).roundToInt()) {
    private val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.FILL
    }
    private val path = Path()

    private fun buildStar(cx: Float, cy: Float, outer: Float, inner: Float) {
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
        val s = minOf(bounds.width(), bounds.height()) / 18f
        buildStar(cx - 1.3f * s, cy + 0.9f * s, 6.4f * s, 1.25f * s)
        canvas.drawPath(path, paint)
        buildStar(cx + 5.1f * s, cy - 4.7f * s, 2.9f * s, 0.65f * s)
        canvas.drawPath(path, paint)
    }
}

/**
 * Dual-track precision sliders settings icon (1.65dp round-cap geometry, replacing old cog/gear).
 */
internal class MypelessSettingsDrawable(
    private val baseColor: Int,
    private val density: Float,
    sizeDp: Int = 18
) : VectorGlyphDrawable((sizeDp * density).roundToInt()) {
    private val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.STROKE
        strokeWidth = 1.65f * density
        strokeCap = Paint.Cap.ROUND
        strokeJoin = Paint.Join.ROUND
    }

    override fun draw(canvas: Canvas) {
        paint.color = baseColor
        paint.alpha = currentAlpha
        val cx = bounds.exactCenterX()
        val cy = bounds.exactCenterY()
        val s = minOf(bounds.width(), bounds.height()) / 18f
        val r = 2.2f * s
        val xLeft = cx - 6.8f * s
        val xRight = cx + 6.8f * s

        // Top track with left-biased open knob
        val y1 = cy - 3.5f * s
        val k1 = cx - 2.2f * s
        canvas.drawLine(xLeft, y1, k1 - r, y1, paint)
        canvas.drawCircle(k1, y1, r, paint)
        canvas.drawLine(k1 + r, y1, xRight, y1, paint)

        // Bottom track with right-biased open knob
        val y2 = cy + 3.5f * s
        val k2 = cx + 2.2f * s
        canvas.drawLine(xLeft, y2, k2 - r, y2, paint)
        canvas.drawCircle(k2, y2, r, paint)
        canvas.drawLine(k2 + r, y2, xRight, y2, paint)
    }
}

/**
 * Rounded precision clipboard glyph with optional share-link badge indicator.
 */
internal class MypelessClipboardDrawable(
    private val baseColor: Int,
    private val density: Float,
    sizeDp: Int = 20,
    private val hasLink: Boolean = false,
    private val linkAccentColor: Int = baseColor
) : VectorGlyphDrawable((sizeDp * density).roundToInt()) {
    private val stroke = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.STROKE
        strokeWidth = 1.65f * density
        strokeCap = Paint.Cap.ROUND
        strokeJoin = Paint.Join.ROUND
    }
    private val accentPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = linkAccentColor
        style = Paint.Style.FILL
    }
    private val rect = RectF()

    override fun draw(canvas: Canvas) {
        stroke.color = baseColor
        stroke.alpha = currentAlpha
        val cx = bounds.exactCenterX()
        val cy = bounds.exactCenterY()
        val s = minOf(bounds.width(), bounds.height()) / 20f

        // Board body
        rect.set(cx - 5.8f * s, cy - 5.8f * s, cx + 5.8f * s, cy + 7.4f * s)
        canvas.drawRoundRect(rect, 2.0f * s, 2.0f * s, stroke)
        // Top clip clasp
        rect.set(cx - 2.7f * s, cy - 7.6f * s, cx + 2.7f * s, cy - 4.6f * s)
        canvas.drawRoundRect(rect, 1.1f * s, 1.1f * s, stroke)
        // Text lines
        canvas.drawLine(cx - 2.8f * s, cy - 0.8f * s, cx + 2.8f * s, cy - 0.8f * s, stroke)
        canvas.drawLine(cx - 2.8f * s, cy + 2.6f * s, cx + (if (hasLink) 0.4f else 2.2f) * s, cy + 2.6f * s, stroke)

        if (hasLink) {
            accentPaint.color = linkAccentColor
            accentPaint.alpha = currentAlpha
            canvas.drawCircle(cx + 3.4f * s, cy + 4.4f * s, 2.1f * s, accentPaint)
        }
    }
}

/**
 * Precision one-handed keyboard icon that dynamically shifts/flips its inner key block
 * for OneHandedMode.LEFT, OneHandedMode.RIGHT, and OneHandedMode.NORMAL.
 */
internal class MypelessOneHandedDrawable(
    private val baseColor: Int,
    private val mode: OneHandedMode,
    private val density: Float,
    sizeDp: Int = 20
) : VectorGlyphDrawable((sizeDp * density).roundToInt()) {
    private val stroke = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.STROKE
        strokeWidth = 1.65f * density
        strokeCap = Paint.Cap.ROUND
        strokeJoin = Paint.Join.ROUND
    }
    private val innerFill = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.FILL
    }
    private val rect = RectF()
    private val arrow = Path()

    override fun draw(canvas: Canvas) {
        stroke.color = baseColor
        stroke.alpha = currentAlpha
        innerFill.color = baseColor
        innerFill.alpha = (currentAlpha * 0.22f).roundToInt()
        val cx = bounds.exactCenterX()
        val cy = bounds.exactCenterY()
        val s = minOf(bounds.width(), bounds.height()) / 20f

        // Phone outer frame
        rect.set(cx - 5.8f * s, cy - 7.6f * s, cx + 5.8f * s, cy + 7.6f * s)
        canvas.drawRoundRect(rect, 2.2f * s, 2.2f * s, stroke)
        // Top earpiece bar
        canvas.drawLine(cx - 1.8f * s, cy - 5.0f * s, cx + 1.8f * s, cy - 5.0f * s, stroke)

        when (mode) {
            OneHandedMode.LEFT -> {
                // Shifted keyboard block docked bottom-left + small directional arrow pointing left
                rect.set(cx - 4.0f * s, cy + 0.4f * s, cx + 1.2f * s, cy + 5.4f * s)
                canvas.drawRoundRect(rect, 1.0f * s, 1.0f * s, innerFill)
                canvas.drawRoundRect(rect, 1.0f * s, 1.0f * s, stroke)
                arrow.reset()
                arrow.moveTo(cx + 3.8f * s, cy + 1.6f * s)
                arrow.lineTo(cx + 2.4f * s, cy + 2.9f * s)
                arrow.lineTo(cx + 3.8f * s, cy + 4.2f * s)
                canvas.drawPath(arrow, stroke)
            }
            OneHandedMode.RIGHT -> {
                // Shifted keyboard block docked bottom-right + small directional arrow pointing right
                rect.set(cx - 1.2f * s, cy + 0.4f * s, cx + 4.0f * s, cy + 5.4f * s)
                canvas.drawRoundRect(rect, 1.0f * s, 1.0f * s, innerFill)
                canvas.drawRoundRect(rect, 1.0f * s, 1.0f * s, stroke)
                arrow.reset()
                arrow.moveTo(cx - 3.8f * s, cy + 1.6f * s)
                arrow.lineTo(cx - 2.4f * s, cy + 2.9f * s)
                arrow.lineTo(cx - 3.8f * s, cy + 4.2f * s)
                canvas.drawPath(arrow, stroke)
            }
            OneHandedMode.NORMAL -> {
                // Centered full-width keyboard block inside phone frame
                rect.set(cx - 3.6f * s, cy + 0.6f * s, cx + 3.6f * s, cy + 5.2f * s)
                canvas.drawRoundRect(rect, 1.0f * s, 1.0f * s, stroke)
            }
        }
    }
}

/**
 * Precision 3x3 rounded matrix + bottom "0" short capsule numpad icon.
 */
internal class MypelessNumpadDrawable(
    private val baseColor: Int,
    private val density: Float,
    sizeDp: Int = 20
) : VectorGlyphDrawable((sizeDp * density).roundToInt()) {
    private val fill = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.FILL
    }
    private val rect = RectF()

    override fun draw(canvas: Canvas) {
        fill.color = baseColor
        fill.alpha = currentAlpha
        val cx = bounds.exactCenterX()
        val cy = bounds.exactCenterY()
        val s = minOf(bounds.width(), bounds.height()) / 20f
        val dot = 2.5f * s
        val step = 4.6f * s
        val baseY = cy - 1.5f * s
        for (r in -1..1) {
            for (c in -1..1) {
                val x = cx + c * step
                val y = baseY + r * step
                rect.set(x - dot * 0.5f, y - dot * 0.5f, x + dot * 0.5f, y + dot * 0.5f)
                canvas.drawRoundRect(rect, 0.8f * s, 0.8f * s, fill)
            }
        }
        // Bottom "0" short capsule
        val zeroY = baseY + 1.88f * step
        val zeroHalfW = 2.6f * s
        val zeroHalfH = 1.15f * s
        rect.set(cx - zeroHalfW, zeroY - zeroHalfH, cx + zeroHalfW, zeroY + zeroHalfH)
        canvas.drawRoundRect(rect, zeroHalfH, zeroHalfH, fill)
    }
}

/**
 * Dual-keycap / dual-ring IME switcher icon (1.65dp round-cap geometry, replacing generic globe).
 */
internal class MypelessSwitchIMEDrawable(
    private val baseColor: Int,
    private val density: Float,
    sizeDp: Int = 20
) : VectorGlyphDrawable((sizeDp * density).roundToInt()) {
    private val stroke = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.STROKE
        strokeWidth = 1.65f * density
        strokeCap = Paint.Cap.ROUND
        strokeJoin = Paint.Join.ROUND
    }
    private val rect = RectF()
    private val path = Path()

    override fun draw(canvas: Canvas) {
        stroke.color = baseColor
        stroke.alpha = currentAlpha
        val cx = bounds.exactCenterX()
        val cy = bounds.exactCenterY()
        val s = minOf(bounds.width(), bounds.height()) / 20f

        // Upper-left rounded key tile
        rect.set(cx - 7.0f * s, cy - 6.6f * s, cx + 0.6f * s, cy + 0.6f * s)
        canvas.drawRoundRect(rect, 2.0f * s, 2.0f * s, stroke)

        // Lower-right rounded key tile (partial outline avoiding interior clash)
        rect.set(cx - 0.6f * s, cy - 0.6f * s, cx + 7.0f * s, cy + 6.6f * s)
        canvas.drawRoundRect(rect, 2.0f * s, 2.0f * s, stroke)

        // Top-right swap arc -> pointing down-right
        path.reset()
        path.moveTo(cx + 3.2f * s, cy - 5.8f * s)
        path.quadTo(cx + 6.2f * s, cy - 5.8f * s, cx + 6.2f * s, cy - 2.8f * s)
        // Bottom-left swap arc -> pointing up-left
        path.moveTo(cx - 3.2f * s, cy + 5.8f * s)
        path.quadTo(cx - 6.2f * s, cy + 5.8f * s, cx - 6.2f * s, cy + 2.8f * s)
        canvas.drawPath(path, stroke)
    }
}

/**
 * Minimalist rounded keyboard frame + downward tuck chevron (1.65dp round-cap geometry).
 */
internal class MypelessHideKeyboardDrawable(
    private val baseColor: Int,
    private val density: Float,
    sizeDp: Int = 20
) : VectorGlyphDrawable((sizeDp * density).roundToInt()) {
    private val stroke = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.STROKE
        strokeWidth = 1.65f * density
        strokeCap = Paint.Cap.ROUND
        strokeJoin = Paint.Join.ROUND
    }
    private val fill = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.FILL
    }
    private val rect = RectF()
    private val path = Path()

    override fun draw(canvas: Canvas) {
        stroke.color = baseColor
        stroke.alpha = currentAlpha
        fill.color = baseColor
        fill.alpha = currentAlpha
        val cx = bounds.exactCenterX()
        val cy = bounds.exactCenterY()
        val s = minOf(bounds.width(), bounds.height()) / 20f

        // Keyboard body
        rect.set(cx - 7.6f * s, cy - 6.8f * s, cx + 7.6f * s, cy + 1.4f * s)
        canvas.drawRoundRect(rect, 2.0f * s, 2.0f * s, stroke)
        // Minimal key dots + spacebar
        val dotR = 0.85f * s
        for (i in -2..2) {
            canvas.drawCircle(cx + i * 2.4f * s, cy - 3.6f * s, dotR, fill)
        }
        canvas.drawLine(cx - 3.2f * s, cy - 0.8f * s, cx + 3.2f * s, cy - 0.8f * s, stroke)

        // Downward tuck chevron
        path.reset()
        path.moveTo(cx - 3.2f * s, cy + 4.6f * s)
        path.lineTo(cx, cy + 7.4f * s)
        path.lineTo(cx + 3.2f * s, cy + 4.6f * s)
        canvas.drawPath(path, stroke)
    }
}

/**
 * Rounded slim monitor/display icon for the compute host pill (1.65dp round-cap geometry).
 */
internal class MypelessHostDrawable(
    private val baseColor: Int,
    private val density: Float,
    sizeDp: Int = 16
) : VectorGlyphDrawable((sizeDp * density).roundToInt()) {
    private val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = baseColor
        style = Paint.Style.STROKE
        strokeWidth = 1.65f * density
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
        rect.set(cx - 6.0f * s, cy - 4.8f * s, cx + 6.0f * s, cy + 2.4f * s)
        canvas.drawRoundRect(rect, 1.6f * s, 1.6f * s, paint)
        // Slender stand + base
        canvas.drawLine(cx, cy + 2.6f * s, cx, cy + 4.8f * s, paint)
        canvas.drawLine(cx - 3.2f * s, cy + 5.0f * s, cx + 3.2f * s, cy + 5.0f * s, paint)
    }
}

/**
 * Compact upward/downward chevron (`▾`/`▴`) for the drawer host capsule toggle indicator.
 */
internal class ChevronSmallDrawable(
    private val up: Boolean,
    private val baseColor: Int,
    private val density: Float,
    sizeDp: Int = 12
) : VectorGlyphDrawable((sizeDp * density).roundToInt()) {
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
        val s = minOf(bounds.width(), bounds.height()) / 12f
        val dx = 3.2f * s
        val dy = 1.7f * s * if (up) -1f else 1f
        path.reset()
        path.moveTo(cx - dx, cy - dy)
        path.lineTo(cx, cy + dy)
        path.lineTo(cx + dx, cy - dy)
        canvas.drawPath(path, paint)
    }
}

internal class UndoArrowDrawable(color: Int, density: Float) :
    VectorGlyphDrawable((16 * density).roundToInt()) {
    private val stroke = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        this.color = color
        style = Paint.Style.STROKE
        strokeWidth = 1.65f
        strokeCap = Paint.Cap.ROUND
        strokeJoin = Paint.Join.ROUND
    }
    private val arrow = Path().apply {
        moveTo(6f, 2.5f)
        lineTo(2f, 6.5f)
        lineTo(6f, 10.5f)
        moveTo(2f, 6.5f)
        lineTo(9f, 6.5f)
        quadTo(14f, 6.5f, 14f, 12.8f)
    }

    override fun draw(canvas: Canvas) {
        canvas.save()
        canvas.translate(bounds.left.toFloat(), bounds.top.toFloat())
        canvas.scale(bounds.width() / 16f, bounds.height() / 16f)
        stroke.alpha = currentAlpha
        canvas.drawPath(arrow, stroke)
        canvas.restore()
    }
}
