package dev.mygo

import android.graphics.Canvas
import android.graphics.Color
import android.graphics.Paint
import android.graphics.Path
import android.graphics.RectF
import android.graphics.Typeface
import android.os.SystemClock
import android.view.View
import kotlin.math.roundToInt

/**
 * Lightweight 4-slot pooled key popup overlay drawn inside IMEKeyboard's own bounds (no PopupWindow).
 * Features:
 * - 45ms entrance micro-bounce (scale 0.90 -> 1.0)
 * - 45ms release dwell + 65ms easeOut fade-out (rollover never kills active bubbles)
 * - Hardware-accelerated feathered multi-pass Gaussian shadow halo
 * - Landscape (38dp) & secureCollapsed top-row protection so bubbles never squish onto the keycap
 */
internal class KeyPopupOverlay(private val keyboard: IMEKeyboard) : View(keyboard.context) {
    companion object {
        const val MAX_SLOTS = 4
        const val POP_IN_MS = 45L
        const val DEFAULT_DWELL_MS = 45L
        const val FADE_OUT_MS = 65L
    }

    private class BubbleSlot {
        var active = false
        var pointerId = -1
        var showTimeMs = 0L
        var dismissStartMs = -1L
        var dwellMs = DEFAULT_DWELL_MS
        var seq = 0L
        val keyRect = RectF()
        var label = ""
    }

    private val slots = Array(MAX_SLOTS) { BubbleSlot() }
    private val drawOrder = IntArray(MAX_SLOTS)
    private var nextSeq = 0L

    private val path = Path()
    private val shadowPath = Path()
    private val compactRect = RectF()

    // Soft feathered Gaussian-like shadow layers (100% hardware-accelerated safe across all OEM GPUs)
    private val shadowOffsetsDp = floatArrayOf(3.8f, 2.8f, 1.9f, 1.1f)
    private val shadowWidthsDp = floatArrayOf(11.0f, 7.2f, 4.2f, 1.8f)
    private val shadowAlphas = if (keyboard.dark) intArrayOf(10, 16, 22, 30) else intArrayOf(5, 9, 13, 18)

    private val shadowStrokePaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        style = Paint.Style.STROKE
        strokeCap = Paint.Cap.ROUND
        strokeJoin = Paint.Join.ROUND
    }
    private val shadowFillPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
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

    private fun findSlot(pointerId: Int): BubbleSlot? {
        for (slot in slots) {
            if (slot.active && slot.pointerId == pointerId) return slot
        }
        return null
    }

    private fun acquireSlot(pointerId: Int): Pair<BubbleSlot, Boolean> {
        findSlot(pointerId)?.let { return it to true }
        for (slot in slots) {
            if (!slot.active) return slot to false
        }
        // Pool full: recycle oldest dismissing slot first, otherwise oldest overall.
        var victim = slots[0]
        for (i in 1 until slots.size) {
            val candidate = slots[i]
            val candidateDismissing = candidate.dismissStartMs >= 0L
            val victimDismissing = victim.dismissStartMs >= 0L
            if ((candidateDismissing && !victimDismissing) ||
                (candidateDismissing == victimDismissing && candidate.seq < victim.seq)
            ) {
                victim = candidate
            }
        }
        return victim to false
    }

    fun show(pointerId: Int, keyRectInRoot: RectF, label: String) {
        val now = SystemClock.uptimeMillis()
        val (slot, reusedSamePointer) = acquireSlot(pointerId)
        val wasHeld = reusedSamePointer && slot.dismissStartMs < 0L
        slot.active = true
        slot.pointerId = pointerId
        slot.keyRect.set(keyRectInRoot)
        slot.label = label
        slot.dismissStartMs = -1L
        slot.dwellMs = DEFAULT_DWELL_MS
        if (!wasHeld) {
            slot.showTimeMs = now
        }
        slot.seq = ++nextSeq
        invalidate()
    }

    fun dismiss(pointerId: Int, dwellMs: Long = DEFAULT_DWELL_MS) {
        val slot = findSlot(pointerId) ?: return
        if (dwellMs <= 0L) {
            slot.active = false
            slot.pointerId = -1
            invalidate()
            return
        }
        if (slot.dismissStartMs < 0L) {
            slot.dismissStartMs = SystemClock.uptimeMillis()
            slot.dwellMs = dwellMs
            invalidate()
        }
    }

    fun clearAll() {
        var hadAny = false
        for (slot in slots) {
            if (slot.active) {
                slot.active = false
                slot.pointerId = -1
                hadAny = true
            }
        }
        if (hadAny) invalidate()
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
        if (width <= 0 || height <= 0) return
        val now = SystemClock.uptimeMillis()
        var activeCount = 0
        for (i in slots.indices) {
            val slot = slots[i]
            if (!slot.active) continue
            if (slot.dismissStartMs >= 0L) {
                val totalDismiss = slot.dwellMs + FADE_OUT_MS
                if (now - slot.dismissStartMs >= totalDismiss) {
                    slot.active = false
                    slot.pointerId = -1
                    continue
                }
            }
            drawOrder[activeCount++] = i
        }
        if (activeCount == 0) return

        // Insertion sort by seq (max 4 elements, zero allocations) so newest bubble paints on top.
        for (i in 1 until activeCount) {
            val keyIdx = drawOrder[i]
            val keySeq = slots[keyIdx].seq
            var j = i - 1
            while (j >= 0 && slots[drawOrder[j]].seq > keySeq) {
                drawOrder[j + 1] = drawOrder[j]
                j--
            }
            drawOrder[j + 1] = keyIdx
        }

        val d = keyboard.dpf(1f)
        val margin = 2f * d
        val headRadius = 9f * d
        val baseRadius = 7f * d
        val edgeSnap = 12f * d
        val neckDrop = 8f * d
        val minWidth = 44f * d
        val baseFillAlpha = Color.alpha(keyboard.popupFace)
        val baseBorderAlpha = Color.alpha(keyboard.popupBorder)
        val baseInkAlpha = Color.alpha(keyboard.ink)
        val ambientFillAlpha = if (keyboard.dark) 54 else 22

        var needsNextFrame = false

        for (n in 0 until activeCount) {
            val slot = slots[drawOrder[n]]
            val enterElapsed = (now - slot.showTimeMs).coerceAtLeast(0L)
            val enterT = (enterElapsed.toFloat() / POP_IN_MS.toFloat()).coerceIn(0f, 1f)
            val enterInv = 1f - enterT
            val enterEase = 1f - enterInv * enterInv * enterInv
            val scale = 0.90f + 0.10f * enterEase
            if (enterElapsed < POP_IN_MS) needsNextFrame = true

            var alpha = 1f
            if (slot.dismissStartMs >= 0L) {
                needsNextFrame = true
                val dismissElapsed = (now - slot.dismissStartMs).coerceAtLeast(0L)
                if (dismissElapsed > slot.dwellMs) {
                    val fadeT = ((dismissElapsed - slot.dwellMs).toFloat() / FADE_OUT_MS.toFloat()).coerceIn(0f, 1f)
                    val fadeInv = 1f - fadeT
                    alpha = fadeInv * fadeInv
                }
            }
            if (alpha <= 0.01f) continue

            val kr = slot.keyRect
            val availableAbove = kr.top - margin
            val headW = maxOf(kr.width() * 1.38f, minWidth).coerceAtMost(width - margin * 2f)
            val headLeft = when {
                kr.left <= edgeSnap -> kr.left.coerceAtLeast(margin)
                width - kr.right <= edgeSnap -> (kr.right - headW).coerceAtLeast(margin)
                else -> (kr.centerX() - headW / 2f).coerceIn(margin, width - margin - headW)
            }
            val headRight = (headLeft + headW).coerceAtMost(width - margin)
            val headCenterX = (headLeft + headRight) * 0.5f

            // Tight top-row guard (e.g. secureCollapsed == true where TopStrip is GONE):
            // render a crisp rounded floating badge instead of squishing the teardrop head into a sliver.
            val useCompactBadge = availableAbove < 24f * d
            val headTop: Float
            val headBottom: Float
            val pivotY: Float

            if (useCompactBadge) {
                val badgeH = maxOf(kr.height() * 0.94f, 38f * d).coerceAtMost(height - margin * 2f)
                headTop = (kr.top - 2f * d).coerceIn(margin, (height - margin - badgeH).coerceAtLeast(margin))
                headBottom = headTop + badgeH
                pivotY = headBottom
                compactRect.set(headLeft, headTop, headRight, headBottom)
                path.reset()
                path.addRoundRect(compactRect, headRadius, headRadius, Path.Direction.CW)
            } else {
                val landscape = keyboard.landscape
                val desiredRise = (if (landscape) 36f else 42f) * d
                val minHeadH = (if (landscape) 36f else 44f) * d
                val desiredHeadH = maxOf(kr.height() * (if (landscape) 1.06f else 1.12f), minHeadH)
                val rise = minOf(desiredRise, availableAbove)
                headTop = (kr.top - rise).coerceAtLeast(margin)
                val maxHeadBottom = if (landscape) kr.top + 8f * d else kr.top + 4f * d
                headBottom = (headTop + desiredHeadH).coerceAtMost(maxHeadBottom).coerceAtLeast(headTop + minHeadH.coerceAtMost(maxHeadBottom - margin))
                val baseBottom = kr.bottom.coerceAtMost(height - 1f * d)
                val baseLeft = kr.left.coerceAtLeast(headLeft)
                val baseRight = kr.right.coerceAtMost(headRight)
                pivotY = kr.top
                buildSilhouette(
                    path,
                    headLeft, headTop, headRight, headBottom,
                    baseLeft, baseRight, baseBottom,
                    headRadius, baseRadius, neckDrop
                )
            }

            canvas.save()
            if (scale < 0.999f) {
                canvas.scale(scale, scale, headCenterX, pivotY)
            }

            // Soft feathered multi-pass shadow halo
            for (s in shadowOffsetsDp.indices) {
                val sAlpha = (shadowAlphas[s] * alpha).roundToInt().coerceIn(0, 255)
                if (sAlpha == 0) continue
                shadowPath.set(path)
                shadowPath.offset(0f, shadowOffsetsDp[s] * d)
                shadowStrokePaint.strokeWidth = shadowWidthsDp[s] * d
                shadowStrokePaint.color = Color.argb(sAlpha, 0, 0, 0)
                canvas.drawPath(shadowPath, shadowStrokePaint)
            }
            val fillShadowAlpha = (ambientFillAlpha * alpha).roundToInt().coerceIn(0, 255)
            if (fillShadowAlpha > 0) {
                shadowPath.set(path)
                shadowPath.offset(0f, 2f * d)
                shadowFillPaint.color = Color.argb(fillShadowAlpha, 0, 0, 0)
                canvas.drawPath(shadowPath, shadowFillPaint)
            }

            fillPaint.color = withAlpha(keyboard.popupFace, (baseFillAlpha * alpha).roundToInt())
            strokePaint.color = withAlpha(keyboard.popupBorder, (baseBorderAlpha * alpha).roundToInt())
            canvas.drawPath(path, fillPaint)
            canvas.drawPath(path, strokePaint)

            val headH = (headBottom - headTop).coerceAtLeast(1f)
            val targetSp = if (slot.label.length > 1) 22f else if (keyboard.landscape) 26f else 32f
            textPaint.textSize = minOf(keyboard.spf(targetSp), headH * 0.64f)
            textPaint.color = withAlpha(keyboard.ink, (baseInkAlpha * alpha).roundToInt())
            val fm = textPaint.fontMetrics
            val textY = (headTop + headBottom) * 0.5f - (fm.ascent + fm.descent) * 0.5f
            canvas.drawText(slot.label, headCenterX, textY, textPaint)

            canvas.restore()
        }

        if (needsNextFrame) {
            postInvalidateOnAnimation()
        }
    }

    private fun withAlpha(color: Int, alpha: Int): Int {
        val clamped = alpha.coerceIn(0, 255)
        return (color and 0x00FFFFFF) or (clamped shl 24)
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
