package dev.mygo

/**
 * Pure Kotlin streaming voice caption engine, NDJSON phase parser, model badge
 * width-aware formatter, and post-polish revert-to-raw state machine.
 *
 * Kept completely free of android.* and org.json.* dependencies so JVM unit tests
 * (PinyinTest.kt) verify the exact production logic under `-Werror`.
 */

internal enum class VoicePhase {
    IDLE,
    CONNECTING,
    LISTENING,
    TRANSCRIBING,
    POLISHING,
    COMPLETED,
    RECOVERY,
    ERROR
}

internal data class VoiceFinalResult(
    val text: String,
    val rawText: String = "",
    val aiModel: String = "",
    val polished: Boolean = false
)

internal sealed class VoiceStreamEvent {
    data class PhaseTranscribing(val rawText: String) : VoiceStreamEvent()
    data class PhasePolishing(val aiModel: String) : VoiceStreamEvent()
    data class Delta(val chunk: String) : VoiceStreamEvent()
    data class Completed(
        val ok: Boolean,
        val text: String,
        val rawText: String,
        val aiModel: String,
        val polished: Boolean,
        val error: String = ""
    ) : VoiceStreamEvent()
    data object Ignored : VoiceStreamEvent()
}

/**
 * RFC-8259-compliant flat JSON object line parser for `/api/compute/dictate`,
 * `/api/compute/shared-dictate?action=stop`, and `/api/compute/polish` NDJSON streams.
 *
 * Supports the phased protocol:
 * - `{"phase":"transcribing","rawText":"..."}`
 * - `{"phase":"polishing","aiModel":"GPT-6 Luna · Codex"}`
 * - `{"delta":"..."}`
 * - `{"ok":true,"text":"...","rawText":"...","aiModel":"...","polished":true}`
 *
 * Backward-compatible with legacy Mac hosts that only send `delta` and
 * `{"ok":true,"text":"..."}` / `{"ok":true,"finalText":"..."}`.
 */
internal object VoiceNdjsonParser {
    private sealed class JsonVal {
        data class Str(val value: String) : JsonVal()
        data class Bool(val value: Boolean) : JsonVal()
        data object Other : JsonVal()
    }

    fun parseLine(line: String): VoiceStreamEvent {
        val trimmed = line.trim()
        if (trimmed.isEmpty()) return VoiceStreamEvent.Ignored
        val fields = parseFlatObject(trimmed) ?: return VoiceStreamEvent.Ignored

        val phase = (fields["phase"] as? JsonVal.Str)?.value
        if (phase != null) {
            return when (phase) {
                "transcribing" -> VoiceStreamEvent.PhaseTranscribing(
                    rawText = (fields["rawText"] as? JsonVal.Str)?.value.orEmpty()
                )
                "polishing" -> VoiceStreamEvent.PhasePolishing(
                    aiModel = (fields["aiModel"] as? JsonVal.Str)?.value.orEmpty()
                )
                else -> VoiceStreamEvent.Ignored
            }
        }

        val delta = (fields["delta"] as? JsonVal.Str)?.value
        if (delta != null) {
            return VoiceStreamEvent.Delta(delta)
        }

        val okVal = fields["ok"] as? JsonVal.Bool
        if (okVal != null) {
            val text = (fields["text"] as? JsonVal.Str)?.value.orEmpty()
                .ifEmpty { (fields["finalText"] as? JsonVal.Str)?.value.orEmpty() }
            val rawText = (fields["rawText"] as? JsonVal.Str)?.value.orEmpty()
            val aiModel = (fields["aiModel"] as? JsonVal.Str)?.value.orEmpty()
            val polished = (fields["polished"] as? JsonVal.Bool)?.value ?: false
            val error = (fields["error"] as? JsonVal.Str)?.value.orEmpty()
            return VoiceStreamEvent.Completed(
                ok = okVal.value,
                text = text,
                rawText = rawText,
                aiModel = aiModel,
                polished = polished,
                error = error
            )
        }

        return VoiceStreamEvent.Ignored
    }

    private fun parseFlatObject(src: String): Map<String, JsonVal>? {
        val len = src.length
        var i = 0
        fun skipWs() {
            while (i < len && (src[i] == ' ' || src[i] == '\t' || src[i] == '\r' || src[i] == '\n')) i++
        }
        fun parseString(): String? {
            if (i >= len || src[i] != '"') return null
            i++
            val sb = StringBuilder()
            while (i < len) {
                val c = src[i++]
                when (c) {
                    '"' -> return sb.toString()
                    '\\' -> {
                        if (i >= len) return null
                        when (val esc = src[i++]) {
                            '"' -> sb.append('"')
                            '\\' -> sb.append('\\')
                            '/' -> sb.append('/')
                            'b' -> sb.append('\b')
                            'f' -> sb.append('\u000C')
                            'n' -> sb.append('\n')
                            'r' -> sb.append('\r')
                            't' -> sb.append('\t')
                            'u' -> {
                                if (i + 4 > len) return null
                                val code = src.substring(i, i + 4).toIntOrNull(16) ?: return null
                                sb.append(code.toChar())
                                i += 4
                            }
                            else -> return null
                        }
                    }
                    else -> sb.append(c)
                }
            }
            return null
        }
        fun skipValue(): JsonVal? {
            skipWs()
            if (i >= len) return null
            return when (src[i]) {
                '"' -> parseString()?.let { JsonVal.Str(it) }
                't' -> if (src.startsWith("true", i)) { i += 4; JsonVal.Bool(true) } else null
                'f' -> if (src.startsWith("false", i)) { i += 5; JsonVal.Bool(false) } else null
                'n' -> if (src.startsWith("null", i)) { i += 4; JsonVal.Other } else null
                '{', '[' -> {
                    var depth = 0
                    while (i < len) {
                        when (src[i]) {
                            '"' -> if (parseString() == null) return null
                            '{', '[' -> { depth++; i++ }
                            '}', ']' -> {
                                depth--
                                i++
                                if (depth == 0) return JsonVal.Other
                            }
                            else -> i++
                        }
                    }
                    null
                }
                else -> {
                    val start = i
                    while (i < len && src[i] !in ",}] \t\r\n") i++
                    if (i == start) null else JsonVal.Other
                }
            }
        }

        skipWs()
        if (i >= len || src[i] != '{') return null
        i++
        val out = LinkedHashMap<String, JsonVal>(8)
        skipWs()
        if (i < len && src[i] == '}') return out
        while (i < len) {
            skipWs()
            val key = parseString() ?: return null
            skipWs()
            if (i >= len || src[i] != ':') return null
            i++
            val value = skipValue() ?: return null
            out[key] = value
            skipWs()
            if (i >= len) return null
            when (src[i]) {
                ',' -> i++
                '}' -> {
                    i++
                    return out
                }
                else -> return null
            }
        }
        return null
    }
}

/**
 * Smooth character-by-character pop queue for inline composing captions.
 *
 * - Advances 1..3 Unicode code points per tick at 35..55ms cadence so surrogate
 *   pairs (emoji) are never split and bursts feel tactile and fluid.
 * - Anti-rollback / anti-collapse: transient shorter retractions never shrink
 *   displayed text, and prefix revisions update in-place at the current display
 *   length instead of collapsing back to the common prefix.
 * - Tracks [phase], [rawText], [aiModel], [polished], and [canSkipPolish].
 */
internal class VoicePopQueue {
    companion object {
        const val MIN_STEP_DELAY_MS = 35L
        const val MID_STEP_DELAY_MS = 44L
        const val MAX_STEP_DELAY_MS = 55L
    }

    var phase: VoicePhase = VoicePhase.IDLE
        private set
    var targetText: String = ""
        private set
    var displayedText: String = ""
        private set
    var rawText: String = ""
        private set
    var aiModel: String = ""
        private set
    var polished: Boolean = false
        private set

    private var targetPoints: IntArray = IntArray(0)
    private var displayedCount: Int = 0
    private val polishBuffer = StringBuilder()

    val canSkipPolish: Boolean
        get() = phase == VoicePhase.POLISHING && rawText.isNotBlank()

    val hasPending: Boolean
        get() = displayedCount < targetPoints.size

    fun reset() {
        phase = VoicePhase.IDLE
        targetText = ""
        displayedText = ""
        rawText = ""
        aiModel = ""
        polished = false
        targetPoints = IntArray(0)
        displayedCount = 0
        polishBuffer.setLength(0)
    }

    fun startConnecting() {
        reset()
        phase = VoicePhase.CONNECTING
    }

    fun startListening() {
        phase = VoicePhase.LISTENING
    }

    fun startDirectPolish(sourceText: String) {
        reset()
        phase = VoicePhase.POLISHING
        // Direct polish of existing field text does not expose voice skip-to-raw.
        rawText = ""
        if (sourceText.isNotBlank()) {
            setImmediate(sourceText)
        }
    }

    /**
     * Feeds a live STT preview snapshot during [VoicePhase.LISTENING].
     * Ignores blank previews and transient shorter prefix retractions; revises
     * homophones in-place without collapsing backward.
     */
    fun onLivePreview(preview: String): Boolean {
        if (preview.isBlank()) return false
        if (phase == VoicePhase.CONNECTING || phase == VoicePhase.IDLE) {
            phase = VoicePhase.LISTENING
        }
        return updateTargetNoCollapse(preview, allowShrink = false)
    }

    /**
     * Handles a structured NDJSON phase/delta/completed event from the Mac host.
     * Returns true if [displayedText] changed immediately and should be pushed
     * to the editor right away.
     */
    fun onStreamEvent(event: VoiceStreamEvent): Boolean = when (event) {
        is VoiceStreamEvent.PhaseTranscribing -> {
            phase = VoicePhase.TRANSCRIBING
            if (event.rawText.isNotBlank()) {
                rawText = event.rawText
                // Immediately complete the full rawText upon transcribing completion.
                setImmediate(event.rawText)
            } else {
                false
            }
        }
        is VoiceStreamEvent.PhasePolishing -> {
            phase = VoicePhase.POLISHING
            if (event.aiModel.isNotBlank()) {
                aiModel = event.aiModel
            }
            polishBuffer.setLength(0)
            false
        }
        is VoiceStreamEvent.Delta -> {
            if (event.chunk.isEmpty()) {
                false
            } else {
                polishBuffer.append(event.chunk)
                val next = polishBuffer.toString()
                if (phase == VoicePhase.POLISHING && rawText.isNotEmpty() && rawText.startsWith(next) &&
                    displayedText == rawText
                ) {
                    // Hold full rawText while early polish deltas match its prefix (zero visual collapse).
                    false
                } else {
                    updateTargetNoCollapse(next, allowShrink = phase == VoicePhase.POLISHING)
                }
            }
        }
        is VoiceStreamEvent.Completed -> {
            if (event.ok) {
                if (event.rawText.isNotBlank()) rawText = event.rawText
                if (event.aiModel.isNotBlank()) aiModel = event.aiModel
                polished = event.polished
                phase = VoicePhase.COMPLETED
                val finalText = event.text.ifBlank { targetText }
                setImmediate(finalText)
            } else {
                phase = VoicePhase.ERROR
                false
            }
        }
        VoiceStreamEvent.Ignored -> false
    }

    /**
     * Marks skipping AI polish: immediately pins [displayedText] and [targetText]
     * to [rawText] with [polished] = false and returns [rawText], or null if
     * skip is unavailable.
     */
    fun skipPolish(): String? {
        if (!canSkipPolish) return null
        val raw = rawText
        polished = false
        phase = VoicePhase.COMPLETED
        setImmediate(raw)
        return raw
    }

    fun markRecovery(text: String) {
        phase = VoicePhase.RECOVERY
        if (text.isNotBlank()) {
            setImmediate(text)
        }
    }

    fun markError() {
        phase = VoicePhase.ERROR
    }

    /**
     * Advances [displayedText] toward [targetText] by 1..3 code points.
     * Returns true if [displayedText] changed.
     */
    fun step(): Boolean {
        val remaining = targetPoints.size - displayedCount
        if (remaining <= 0) return false
        val stride = when {
            remaining <= 4 -> 1
            remaining <= 14 -> 2
            else -> 3
        }
        displayedCount = (displayedCount + stride).coerceAtMost(targetPoints.size)
        displayedText = sliceCodePoints(targetPoints, displayedCount)
        return true
    }

    /**
     * Recommended tick interval in [35ms..55ms] based on remaining backlog.
     */
    fun nextStepDelayMs(): Long {
        val remaining = targetPoints.size - displayedCount
        return when {
            remaining <= 4 -> MAX_STEP_DELAY_MS
            remaining <= 14 -> MID_STEP_DELAY_MS
            else -> MIN_STEP_DELAY_MS
        }
    }

    /**
     * Immediately flushes all pending characters to [displayedText].
     */
    fun flush(): Boolean {
        if (displayedCount == targetPoints.size && displayedText == targetText) return false
        displayedCount = targetPoints.size
        displayedText = targetText
        return true
    }

    private fun setImmediate(text: String): Boolean {
        val changed = displayedText != text || targetText != text
        targetText = text
        targetPoints = toCodePoints(text)
        displayedCount = targetPoints.size
        displayedText = text
        return changed
    }

    private fun updateTargetNoCollapse(nextText: String, allowShrink: Boolean): Boolean {
        val nextPoints = toCodePoints(nextText)
        val curDisplayedPoints = toCodePoints(displayedText)
        val curLen = curDisplayedPoints.size
        val nextLen = nextPoints.size
        val common = commonPrefixLength(curDisplayedPoints, nextPoints)

        // Pure extension of current displayed text: queue new chars smoothly.
        if (common == curLen && nextLen >= curLen) {
            targetText = nextText
            targetPoints = nextPoints
            displayedCount = curLen
            return false
        }

        // Transient shorter prefix retraction (e.g. live STT jitter): hold without collapsing.
        if (!allowShrink && common == nextLen && nextLen < curLen) {
            return false
        }

        // Revision of already-displayed prefix: update in-place up to min(nextLen, curLen)
        // so displayed text never collapses back to `common` (or empty!).
        targetText = nextText
        targetPoints = nextPoints
        val nextDisplayedCount = if (curLen == 0) {
            0
        } else {
            minOf(nextLen, curLen)
        }
        val prevDisplayed = displayedText
        displayedCount = nextDisplayedCount
        displayedText = sliceCodePoints(targetPoints, displayedCount)
        return displayedText != prevDisplayed
    }

    private fun toCodePoints(s: String): IntArray {
        val count = s.codePointCount(0, s.length)
        val arr = IntArray(count)
        var offset = 0
        var idx = 0
        while (offset < s.length) {
            val cp = s.codePointAt(offset)
            arr[idx++] = cp
            offset += Character.charCount(cp)
        }
        return arr
    }

    private fun sliceCodePoints(points: IntArray, count: Int): String {
        val n = count.coerceIn(0, points.size)
        if (n == 0) return ""
        val sb = StringBuilder(n)
        for (i in 0 until n) sb.appendCodePoint(points[i])
        return sb.toString()
    }

    private fun commonPrefixLength(a: IntArray, b: IntArray): Int {
        val n = minOf(a.size, b.size)
        for (i in 0 until n) {
            if (a[i] != b[i]) return i
        }
        return n
    }
}

/**
 * Width-aware model badge formatting matching desktop `formatAIModelBadgeFit`.
 * Displays `✦ <Model · Provider>` when space allows and automatically strips
 * the trailing `· Provider` suffix first on narrow widths to prevent truncating
 * the formal model name.
 */
internal object VoiceModelBadge {
    fun formatPolishingBadge(aiModel: String, maxCols: Int = 24): String {
        val trimmed = aiModel.trim()
        if (trimmed.isEmpty()) return "✦ AI 润色"
        val full = "✦ $trimmed"
        if (maxCols <= 0 || visualCols(full) <= maxCols) return full
        val sepIdx = trimmed.indexOf(" · ")
        if (sepIdx > 0) {
            val modelOnly = trimmed.substring(0, sepIdx).trim()
            if (modelOnly.isNotEmpty()) return "✦ $modelOnly"
        }
        val dotIdx = trimmed.indexOf('·')
        if (dotIdx > 0) {
            val modelOnly = trimmed.substring(0, dotIdx).trim()
            if (modelOnly.isNotEmpty()) return "✦ $modelOnly"
        }
        return full
    }

    fun formatElapsed(elapsedMs: Long): String {
        val totalSec = (elapsedMs.coerceAtLeast(0L) / 1000L).toInt()
        val mins = totalSec / 60
        val secs = totalSec % 60
        return if (secs < 10) "$mins:0$secs" else "$mins:$secs"
    }

    fun visualCols(s: String): Int {
        var cols = 0
        var i = 0
        while (i < s.length) {
            val cp = s.codePointAt(i)
            cols += if (cp <= 0x7F) 1 else 2
            i += Character.charCount(cp)
        }
        return cols
    }
}

/**
 * Post-polish 6-second lightweight revert offer (`✦ 已润色 · 用原稿`).
 */
internal data class VoiceRevertOffer(
    val finalText: String,
    val rawText: String,
    val aiModel: String,
    val expiresAtMs: Long,
    val connectionToken: Int
) {
    val pillLabel: String get() = "✦ 已润色 · 用原稿"
    fun isExpired(nowMs: Long): Boolean = nowMs >= expiresAtMs
}

internal object VoiceRevertPolicy {
    const val TTL_MS = 6_000L

    fun create(
        finalText: String,
        rawText: String,
        aiModel: String,
        polished: Boolean,
        nowMs: Long,
        connectionToken: Int
    ): VoiceRevertOffer? {
        if (!polished) return null
        if (finalText.isEmpty() || rawText.isEmpty()) return null
        if (finalText == rawText) return null
        return VoiceRevertOffer(
            finalText = finalText,
            rawText = rawText,
            aiModel = aiModel,
            expiresAtMs = nowMs + TTL_MS,
            connectionToken = connectionToken
        )
    }

    fun canRevert(
        offer: VoiceRevertOffer?,
        nowMs: Long,
        currentConnectionToken: Int,
        selectedText: String?,
        textBeforeCursor: String?
    ): Boolean {
        if (offer == null || offer.isExpired(nowMs)) return false
        if (offer.connectionToken != currentConnectionToken) return false
        if (!selectedText.isNullOrEmpty()) return false
        if (textBeforeCursor == null || textBeforeCursor.length < offer.finalText.length) return false
        return textBeforeCursor.endsWith(offer.finalText)
    }
}

/**
 * Pure Kotlin decision helper for Scheme B inline composing safety:
 * determines whether inline `setComposingText` is eligible and detects
 * selection / field-switch conflicts requiring fallback to the recovery bar.
 */
internal object VoiceInlinePolicy {
    fun canStartInline(
        secure: Boolean,
        polishMode: Boolean,
        selectedText: String?
    ): Boolean = !secure && !polishMode && selectedText.isNullOrEmpty()

    fun isSelfComposingSelection(
        composingActive: Boolean,
        newSelStart: Int,
        newSelEnd: Int,
        candidatesStart: Int,
        candidatesEnd: Int,
        lastComposingLength: Int,
        nowMs: Long,
        selfGuardUntilMs: Long
    ): Boolean {
        if (!composingActive || newSelStart != newSelEnd) return false
        if (nowMs <= selfGuardUntilMs) return true
        return candidatesStart >= 0 &&
            candidatesEnd == newSelEnd &&
            (candidatesEnd - candidatesStart) == lastComposingLength
    }
}
