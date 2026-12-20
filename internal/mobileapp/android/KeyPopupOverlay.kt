package dev.mygo

import android.graphics.Canvas
import android.graphics.Color
import android.graphics.Paint
import android.graphics.Path
import android.graphics.RectF
import android.graphics.Typeface
import android.view.View

/**
 * Lightweight overlay drawn inside IMEKeyboard's own bounds (no PopupWindow).
 * Because TopStrip reserves 44dp above row 0, a 40dp popup above top-row keys
 * stays strictly within y >= 4dp without clipping.
 */
internal class KeyPopupOverlay(private val keyboard: IMEKeyboard) : View(keyboard.context) {
    private data class Bubble(
        val pointerId: Int,
        val keyRect: RectF,
        val label: String,
        var pendingDismiss: Runnable? = null
    )

    private val bubbles = LinkedHashMap<Int, Bubble>(4)
    private val path = Path()
    private val shadowPath = Path()

    private val shadowOuterPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = Color.argb(if (keyboard.dark) 72 else 32, 0, 0, 0)
        style = Paint.Style.FILL
    }
    private val shadowInnerPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = Color.argb(if (keyboard.dark) 96 else 44, 0, 0, 0)
        style = Paint.Style.FILL
    }
    private val fillPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = keyboard.popupFace
        style = Paint.Style.FILL
    }
    private val strokePaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = keyboard.popupBorder
        style = Paint.Style.STROKE
        strokeWidth = keyboard.dpf(1f).coerceAtLeast(1f)
    }
    private val textPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = keyboard.ink
        textAlign = Paint.Align.CENTER
        typeface = Typeface.DEFAULT
        textSize = keyboard.spf(32f)
    }

    init {
        isClickable = false
        isFocusable = false
        importantForAccessibility = IMPORTANT_FOR_ACCESSIBILITY_NO
    }

    fun show(pointerId: Int, keyRectInRoot: RectF, label: String) {
        bubbles[pointerId]?.pendingDismiss?.let { removeCallbacks(it) }
        bubbles[pointerId] = Bubble(pointerId, RectF(keyRectInRoot), label)
        invalidate()
    }

    fun dismiss(pointerId: Int, dwellMs: Long = 40L) {
        val existing = bubbles[pointerId] ?: return
        existing.pendingDismiss?.let { removeCallbacks(it) }
        if (dwellMs <= 0L) {
            bubbles.remove(pointerId)
            invalidate()
            return
        }
        val task = Runnable {
            bubbles.remove(pointerId)
            invalidate()
        }
        existing.pendingDismiss = task
        postDelayed(task, dwellMs)
    }

    fun clearAll() {
        if (bubbles.isEmpty()) return
        for (b in bubbles.values) {
            b.pendingDismiss?.let { removeCallbacks(it) }
        }
        bubbles.clear()
        invalidate()
    }

    override fun onMeasure(widthMeasureSpec: Int, heightMeasureSpec: Int) {
        val w = getDefaultSize(suggestedMinimumWidth, widthMeasureSpec)
        val h = IMELayoutSpec.resolveHeightMeasureSpec(
            desiredHeightPx = keyboard.currentHeightPx,
            specMode = MeasureSpec.getMode(heightMeasureSpec),
            specSize = MeasureSpec.getSize(heightMeasureSpec),
            modeExactly = MeasureSpec.EXACTLY,
            modeAtMost = MeasureSpec.AT_MOST
        )
        setMeasuredDimension(w, h)
    }

    override fun onDetachedFromWindow() {
        clearAll()
        super.onDetachedFromWindow()
    }

    override fun onDraw(canvas: Canvas) {
        if (bubbles.isEmpty() || width <= 0 || height <= 0) return
        val margin = keyboard.dpf(2f)
        val headRadius = keyboard.dpf(9f)
        val baseRadius = keyboard.dpf(7f)
        val rise = keyboard.dpf(if (keyboard.landscape) 30f else 40f)
        val minWidth = keyboard.dpf(44f)
        val edgeSnap = keyboard.dpf(12f)
        val neckDrop = keyboard.dpf(8f)

        for (bubble in bubbles.values) {
            val kr = bubble.keyRect
            val headW = maxOf(kr.width() * 1.38f, minWidth).coerceAtMost(width - margin * 2f)
            val headH = (kr.height() * 1.15f).coerceAtLeast(keyboard.dpf(44f))
            val headLeft = when {
                kr.left <= edgeSnap -> kr.left.coerceAtLeast(margin)
                width - kr.right <= edgeSnap -> (kr.right - headW).coerceAtLeast(margin)
                else -> (kr.centerX() - headW / 2f).coerceIn(margin, width - margin - headW)
            }
            val headRight = (headLeft + headW).coerceAtMost(width - margin)
            val headTop = (kr.top - rise).coerceAtLeast(keyboard.dpf(3f))
            val headBottom = (headTop + headH).coerceAtMost(kr.top + keyboard.dpf(4f))
            val baseBottom = kr.bottom.coerceAtMost(height - keyboard.dpf(1f))
            val baseLeft = kr.left.coerceAtLeast(headLeft)
            val baseRight = kr.right.coerceAtMost(headRight)

            buildSilhouette(
                path,
                headLeft, headTop, headRight, headBottom,
                baseLeft, baseRight, baseBottom,
                headRadius, baseRadius, neckDrop
            )

            // Soft two-layer drop shadow (hardware-accelerated safe)
            shadowPath.set(path)
            shadowPath.offset(0f, keyboard.dpf(4f))
            canvas.drawPath(shadowPath, shadowOuterPaint)
            shadowPath.set(path)
            shadowPath.offset(0f, keyboard.dpf(2f))
            canvas.drawPath(shadowPath, shadowInnerPaint)

            canvas.drawPath(path, fillPaint)
            canvas.drawPath(path, strokePaint)

            textPaint.textSize = if (bubble.label.length > 1) keyboard.spf(22f) else keyboard.spf(32f)
            val fm = textPaint.fontMetrics
            val textY = (headTop + headBottom) * 0.5f - (fm.ascent + fm.descent) * 0.5f
            canvas.drawText(bubble.label, (headLeft + headRight) * 0.5f, textY, textPaint)
        }
    }

    private fun buildSilhouette(
        out: Path,
        hl: Float, ht: Float, hr: Float, hb: Float,
        bl: Float, br: Float, bb: Float,
        rTop: Float, rBot: Float, neck: Float
    ) {
        out.reset()
        val rt = rTop.coerceAtMost((hr - hl) * 0.45f).coerceAtMost((hb - ht) * 0.45f)
        val rb = rBot.coerceAtMost((br - bl) * 0.45f).coerceAtMost((bb - hb).coerceAtLeast(1f) * 0.45f)
        val neckMidY = (hb + (hb + neck).coerceAtMost(bb - rb)) * 0.5f
        val neckEndY = (hb + neck).coerceAtMost(bb - rb)

        // Start top-left corner after arc
        out.moveTo(hl + rt, ht)
        out.lineTo(hr - rt, ht)
        out.quadTo(hr, ht, hr, ht + rt)
        out.lineTo(hr, hb - rt * 0.5f)
        // Smooth right Bezier neck down to base right
        out.cubicTo(hr, neckMidY, br, neckMidY, br, neckEndY)
        out.lineTo(br, bb - rb)
        out.quadTo(br, bb, br - rb, bb)
        out.lineTo(bl + rb, bb)
        out.quadTo(bl, bb, bl, bb - rb)
        out.lineTo(bl, neckEndY)
        // Smooth left Bezier neck up to head left
        out.cubicTo(bl, neckMidY, hl, neckMidY, hl, hb - rt * 0.5f)
        out.lineTo(hl, ht + rt)
        out.quadTo(hl, ht, hl + rt, ht)
        out.close()
    }
}
