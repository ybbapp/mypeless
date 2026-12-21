package dev.mygo

/**
 * Pure Kotlin clipboard share-link extractor for Mypeless Android IME.
 *
 * Kept free of android.* dependencies so JVM unit tests (PinyinTest.kt) can thoroughly verify
 * extraction from mixed share text (Xiaohongshu, Douyin, Bilibili, Taobao, Weibo, Zhihu,
 * YouTube, X, GitHub, news apps), balanced parentheses, trailing CJK/ASCII punctuation stripping,
 * scheme filtering, and pure-URL detection.
 */
internal data class ExtractedLink(
    val url: String,
    val isPureUrl: Boolean
)

internal object ClipboardLinkExtractor {
    private val BLOCKED_LEADING_SCHEMES = listOf(
        "javascript:",
        "vbscript:",
        "data:",
        "file:",
        "blob:"
    )

    private val BLOCKED_PREFIX_SCHEMES = setOf(
        "javascript",
        "vbscript",
        "data",
        "file",
        "blob",
        "about",
        "ftp",
        "ftps",
        "ws",
        "wss",
        "mailto",
        "tel"
    )

    private val UNCONDITIONAL_TRAILING_CHARS = setOf(
        '.', ',', ';', ':', '!', '?', '\'', '"', '>', '`',
        '）', '】', '》', '」', '』', '、', '，', '。', '！', '？', '；', '：', '”', '’', '…', '·'
    )

    fun extract(raw: String?): ExtractedLink? {
        if (raw.isNullOrBlank()) return null
        val trimmed = raw.trim()
        if (trimmed.isEmpty()) return null

        // Reject entire clipboard if it starts with a dangerous or non-http/https URI scheme
        val lowerTrimmed = trimmed.lowercase()
        for (blocked in BLOCKED_LEADING_SCHEMES) {
            if (lowerTrimmed.startsWith(blocked)) return null
        }

        var cursor = 0
        while (cursor < trimmed.length) {
            val match = findNextHttpScheme(trimmed, cursor) ?: break
            val start = match.first
            val schemeLen = match.second // 7 for "http://", 8 for "https://"

            if (isValidBoundaryBefore(trimmed, start)) {
                val rawEnd = scanCandidateEnd(trimmed, start + schemeLen)
                val rawCandidate = trimmed.substring(start, rawEnd)
                val cleaned = stripTrailingWrappers(rawCandidate)
                if (cleaned.length > schemeLen) {
                    val normalized = normalizeScheme(cleaned, schemeLen)
                    if (isValidHttpUrl(normalized, schemeLen)) {
                        val pure = trimmed.length == normalized.length &&
                            trimmed.equals(normalized, ignoreCase = true)
                        return ExtractedLink(url = normalized, isPureUrl = pure)
                    }
                }
                cursor = rawEnd.coerceAtLeast(start + schemeLen)
            } else {
                cursor = start + schemeLen
            }
        }
        return null
    }

    private fun findNextHttpScheme(text: String, fromIndex: Int): Pair<Int, Int>? {
        val len = text.length
        var i = fromIndex
        while (i <= len - 7) {
            val ch = text[i]
            if (ch == 'h' || ch == 'H') {
                if (text.regionMatches(i, "https://", 0, 8, ignoreCase = true)) {
                    return i to 8
                }
                if (text.regionMatches(i, "http://", 0, 7, ignoreCase = true)) {
                    return i to 7
                }
            }
            i++
        }
        return null
    }

    private fun isValidBoundaryBefore(text: String, start: Int): Boolean {
        if (start == 0) return true
        val prev = text[start - 1]
        // Reject embedded tokens like "foohttp://..." or "my_https://..."
        if (prev in 'a'..'z' || prev in 'A'..'Z' || prev in '0'..'9' || prev == '_') {
            return false
        }
        // Reject immediately following a blocked URI scheme like "javascript:https://..."
        if (prev == ':') {
            var k = start - 2
            while (k >= 0 && (text[k] in 'a'..'z' || text[k] in 'A'..'Z' || text[k] in '0'..'9' || text[k] == '+' || text[k] == '-' || text[k] == '.')) {
                k--
            }
            val token = text.substring(k + 1, start - 1).lowercase()
            if (token in BLOCKED_PREFIX_SCHEMES) return false
        }
        return true
    }

    private fun scanCandidateEnd(text: String, afterScheme: Int): Int {
        var i = afterScheme
        while (i < text.length) {
            val ch = text[i]
            if (!isAllowedUrlScanChar(ch)) break
            i++
        }
        return i
    }

    private fun isAllowedUrlScanChar(ch: Char): Boolean {
        val code = ch.code
        // Printable ASCII only: cleanly stops before whitespace, control chars, CJK prose,
        // full-width punctuation (），。！？；：】》”’ etc.), and emoji.
        if (code <= 0x20 || code >= 0x7F) return false
        return when (ch) {
            '<', '>', '"', '`', '\\', '^', '|' -> false
            else -> true
        }
    }

    private fun stripTrailingWrappers(candidate: String): String {
        var end = candidate.length
        while (end > 0) {
            val last = candidate[end - 1]
            val shouldStrip = when (last) {
                ')' -> isTrailingCloseUnmatched(candidate, end, '(', ')')
                ']' -> isTrailingCloseUnmatched(candidate, end, '[', ']')
                '}' -> isTrailingCloseUnmatched(candidate, end, '{', '}')
                else -> last in UNCONDITIONAL_TRAILING_CHARS
            }
            if (!shouldStrip) break
            end--
        }
        return candidate.substring(0, end)
    }

    private fun isTrailingCloseUnmatched(s: String, endExclusive: Int, open: Char, close: Char): Boolean {
        var depth = 0
        for (i in 0 until endExclusive - 1) {
            when (s[i]) {
                open -> depth++
                close -> if (depth > 0) depth--
            }
        }
        return depth == 0
    }

    private fun normalizeScheme(url: String, schemeLen: Int): String {
        val scheme = url.substring(0, schemeLen).lowercase()
        return if (url.startsWith(scheme)) url else scheme + url.substring(schemeLen)
    }

    private fun isValidHttpUrl(url: String, schemeLen: Int): Boolean {
        if (url.length <= schemeLen) return false
        var authorityEnd = schemeLen
        while (authorityEnd < url.length) {
            val ch = url[authorityEnd]
            if (ch == '/' || ch == '?' || ch == '#') break
            authorityEnd++
        }
        val authority = url.substring(schemeLen, authorityEnd)
        if (authority.isEmpty()) return false

        val hostPort = authority.substringAfterLast('@')
        if (hostPort.isEmpty()) return false

        val host: String
        val portStr: String?
        if (hostPort.startsWith("[")) {
            val closeIdx = hostPort.indexOf(']')
            if (closeIdx <= 1) return false
            host = hostPort.substring(0, closeIdx + 1)
            val rest = hostPort.substring(closeIdx + 1)
            if (rest.isNotEmpty() && !rest.startsWith(":")) return false
            portStr = if (rest.startsWith(":")) rest.substring(1) else null
        } else {
            val colonIdx = hostPort.indexOf(':')
            if (colonIdx >= 0) {
                if (hostPort.indexOf(':', colonIdx + 1) >= 0) return false
                host = hostPort.substring(0, colonIdx)
                portStr = hostPort.substring(colonIdx + 1)
            } else {
                host = hostPort
                portStr = null
            }
        }

        if (portStr != null) {
            val port = portStr.toIntOrNull() ?: return false
            if (port !in 1..65535) return false
        }

        return isValidHost(host)
    }

    private fun isValidHost(host: String): Boolean {
        if (host.isEmpty()) return false
        if (host.equals("localhost", ignoreCase = true)) return true
        if (host.startsWith("[") && host.endsWith("]")) {
            val inner = host.substring(1, host.length - 1)
            return inner.contains(':') && inner.all { it in '0'..'9' || it in 'a'..'f' || it in 'A'..'F' || it == ':' || it == '.' }
        }
        if (isValidIpv4(host)) return true

        if (host.startsWith('.') || host.endsWith('.') || host.contains("..")) return false
        val labels = host.split('.')
        if (labels.size < 2) return false
        for (label in labels) {
            if (label.isEmpty() || label.length > 63) return false
            if (label.startsWith('-') || label.endsWith('-')) return false
            if (!label.all { it in 'a'..'z' || it in 'A'..'Z' || it in '0'..'9' || it == '-' }) return false
        }
        val tld = labels.last()
        val isAlphaTld = tld.length >= 2 && tld.all { it in 'a'..'z' || it in 'A'..'Z' }
        val isPunycodeTld = tld.length >= 4 && tld.startsWith("xn--", ignoreCase = true)
        return isAlphaTld || isPunycodeTld
    }

    private fun isValidIpv4(host: String): Boolean {
        val parts = host.split('.')
        if (parts.size != 4) return false
        for (part in parts) {
            if (part.isEmpty() || part.length > 3 || !part.all { it in '0'..'9' }) return false
            val num = part.toIntOrNull() ?: return false
            if (num !in 0..255) return false
        }
        return true
    }
}
