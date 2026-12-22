package dev.mygo

import java.io.File
import java.io.IOException
import java.io.RandomAccessFile
import java.nio.file.AtomicMoveNotSupportedException
import java.nio.file.Files
import java.nio.file.StandardCopyOption
import java.nio.file.attribute.BasicFileAttributes
import java.security.MessageDigest
import java.util.UUID
import java.util.concurrent.CopyOnWriteArrayList

// Shared between Host RemoteInput and MypelessIME via context.noBackupFilesDir/synced_clipboard.json.
// Pure JVM/Kotlin (no android.* or org.json.*) so PinyinTest.kt compiles and runs cleanly on JVM.
internal class SyncedClipboardStore(private val root: File) {
    data class Item(
        val id: String,
        val sha256: String,
        val text: String,
        val preview: String = "",
        val originName: String = "",
        val createdAtMs: Long = System.currentTimeMillis(),
        val consumedSha256: String = ""
    ) {
        fun isExpired(nowMs: Long = System.currentTimeMillis()): Boolean =
            createdAtMs <= 0L || (nowMs - createdAtMs) >= TTL_MS

        fun remainingMs(nowMs: Long = System.currentTimeMillis()): Long =
            (TTL_MS - (nowMs - createdAtMs).coerceAtLeast(0L)).coerceAtLeast(0L)
    }

    companion object {
        const val MAX_TEXT_BYTES = 64 * 1024
        const val TTL_MS = 300_000L
        const val FILE_NAME = "synced_clipboard.json"

        private val ioLock = Any()
        private val listeners = CopyOnWriteArrayList<() -> Unit>()

        fun addListener(listener: () -> Unit) {
            listeners.addIfAbsent(listener)
        }

        fun removeListener(listener: () -> Unit) {
            listeners.remove(listener)
        }

        fun notifyListeners() {
            for (listener in listeners) {
                runCatching { listener() }
            }
        }

        fun isValidText(text: String): Boolean {
            if (text.isEmpty() || text.isBlank()) return false
            return text.encodeToByteArray().size <= MAX_TEXT_BYTES
        }

        fun sha256Hex(text: String): String {
            val digest = MessageDigest.getInstance("SHA-256").digest(text.encodeToByteArray())
            val sb = StringBuilder(digest.size * 2)
            for (b in digest) {
                val v = b.toInt() and 0xFF
                sb.append(HEX_CHARS[v ushr 4])
                sb.append(HEX_CHARS[v and 0x0F])
            }
            return sb.toString()
        }

        fun capUtf8(text: String, maxBytes: Int = MAX_TEXT_BYTES): String {
            if (maxBytes <= 0 || text.isEmpty()) return ""
            val bytes = text.encodeToByteArray()
            if (bytes.size <= maxBytes) return text
            var used = 0
            var i = 0
            while (i < text.length) {
                val cp = text.codePointAt(i)
                val charCount = Character.charCount(cp)
                val cpBytes = when {
                    cp <= 0x7F -> 1
                    cp <= 0x7FF -> 2
                    cp <= 0xFFFF -> 3
                    else -> 4
                }
                if (used + cpBytes > maxBytes) break
                used += cpBytes
                i += charCount
            }
            return text.substring(0, i)
        }

        fun makePreview(text: String, maxChars: Int = 120): String {
            val limit = if (maxChars > 0) maxChars else 120
            val out = StringBuilder(minOf(text.length, limit + 1))
            var pendingSpace = false
            var count = 0
            var i = 0
            while (i < text.length) {
                val cp = text.codePointAt(i)
                val charCount = Character.charCount(cp)
                if (Character.isWhitespace(cp)) {
                    if (count > 0) pendingSpace = true
                    i += charCount
                    continue
                }
                if (pendingSpace) {
                    if (count + 1 >= limit) {
                        out.append('…')
                        return out.toString()
                    }
                    out.append(' ')
                    count++
                    pendingSpace = false
                }
                if (count >= limit) {
                    out.append('…')
                    return out.toString()
                }
                out.appendCodePoint(cp)
                count++
                i += charCount
            }
            return out.toString()
        }

        fun formatCapsuleLabel(
            originName: String,
            preview: String,
            text: String = "",
            maxPreviewChars: Int = 22
        ): String {
            val rawOrigin = originName.trim()
            val origin = if (rawOrigin.isEmpty()) "Mac" else makePreview(rawOrigin, maxChars = 12)
            val sourcePreview = preview.trim().ifEmpty { text }
            val snippet = makePreview(sourcePreview, maxChars = maxPreviewChars)
            return if (snippet.isEmpty()) "📋 $origin" else "📋 $origin: $snippet"
        }

        private val HEX_CHARS = "0123456789abcdef".toCharArray()
    }

    val file: File = File(root, FILE_NAME)
    private val lockFile: File = File(root, "synced_clipboard.lock")
    private var cachedItem: Item? = null
    private var cachedStamp: Triple<Any?, Long, Long>? = null

    init {
        root.mkdirs()
    }

    fun save(item: Item, notify: Boolean = true): Boolean {
        if (!isValidText(item.text)) return false
        val resolvedSha = item.sha256.trim().ifEmpty { sha256Hex(item.text) }
        val resolvedPreview = makePreview(item.preview.trim().ifEmpty { item.text }, maxChars = 120)
        val resolvedOrigin = item.originName.trim()
        val resolvedCreatedAt = if (item.createdAtMs > 0L) item.createdAtMs else System.currentTimeMillis()
        val explicitConsumed = item.consumedSha256.trim()

        val wrote = synchronized(ioLock) {
            withFileLock {
                reloadLocked()
                val preservedConsumed = if (explicitConsumed.isNotEmpty()) {
                    explicitConsumed
                } else {
                    cachedItem?.consumedSha256.orEmpty()
                }
                val updated = Item(
                    id = item.id,
                    sha256 = resolvedSha,
                    text = item.text,
                    preview = resolvedPreview,
                    originName = resolvedOrigin,
                    createdAtMs = resolvedCreatedAt,
                    consumedSha256 = preservedConsumed
                )
                writeAtomicLocked(updated)
            }
        }
        if (wrote && notify) {
            notifyListeners()
        }
        return wrote
    }

    fun activeOffer(nowMs: Long = System.currentTimeMillis()): Item? = synchronized(ioLock) {
        withFileLock {
            reloadLocked()
            val current = cachedItem ?: return@withFileLock null
            if (!isValidText(current.text) || current.sha256.isEmpty() || current.createdAtMs <= 0L) {
                return@withFileLock null
            }
            if ((nowMs - current.createdAtMs) >= TTL_MS) {
                return@withFileLock null
            }
            val consumed = current.consumedSha256.trim()
            if (consumed.isNotEmpty() && consumed == current.sha256) {
                return@withFileLock null
            }
            val preview = current.preview.ifEmpty { makePreview(current.text, maxChars = 120) }
            current.copy(preview = preview, consumedSha256 = consumed)
        }
    }

    fun markConsumed(sha256: String, notify: Boolean = false) {
        val normalized = sha256.trim()
        if (normalized.isEmpty()) return
        val wrote = synchronized(ioLock) {
            withFileLock {
                reloadLocked()
                val updated = cachedItem?.copy(consumedSha256 = normalized) ?: Item(
                    id = "",
                    sha256 = "",
                    text = "",
                    preview = "",
                    originName = "",
                    createdAtMs = 0L,
                    consumedSha256 = normalized
                )
                writeAtomicLocked(updated)
            }
        }
        if (wrote && notify) {
            notifyListeners()
        }
    }

    private fun currentStamp(): Triple<Any?, Long, Long>? {
        if (!file.exists()) return null
        return runCatching {
            val attrs = Files.readAttributes(file.toPath(), BasicFileAttributes::class.java)
            Triple(attrs.fileKey(), attrs.lastModifiedTime().toMillis(), attrs.size())
        }.getOrNull()
    }

    private fun reloadLocked() {
        val stamp = currentStamp()
        if (stamp == cachedStamp) return
        if (stamp == null) {
            cachedItem = null
            cachedStamp = null
            return
        }
        cachedItem = runCatching { parseJson(file.readText(Charsets.UTF_8)) }.getOrNull()
        cachedStamp = if (cachedItem != null) stamp else null
    }

    private fun writeAtomicLocked(item: Item): Boolean {
        return try {
            root.mkdirs()
            val temp = File(root, ".synced_clipboard.${UUID.randomUUID()}.tmp")
            val payload = encodeJson(item).encodeToByteArray()
            temp.outputStream().use { out ->
                out.write(payload)
                out.fd.sync()
            }
            try {
                Files.move(
                    temp.toPath(),
                    file.toPath(),
                    StandardCopyOption.ATOMIC_MOVE,
                    StandardCopyOption.REPLACE_EXISTING
                )
            } catch (_: AtomicMoveNotSupportedException) {
                Files.move(
                    temp.toPath(),
                    file.toPath(),
                    StandardCopyOption.REPLACE_EXISTING
                )
            }
            cachedItem = item
            cachedStamp = currentStamp()
            true
        } catch (_: IOException) {
            cachedStamp = null
            false
        }
    }

    private fun <T> withFileLock(block: () -> T): T {
        root.mkdirs()
        return try {
            RandomAccessFile(lockFile, "rw").use { handle ->
                handle.channel.lock().use {
                    block()
                }
            }
        } catch (_: IOException) {
            block()
        }
    }

    // ---- Zero-dependency RFC 8259 JSON codec for {id, sha256, text, preview, originName, createdAtMs, consumedSha256} ----

    private fun encodeJson(item: Item): String {
        val sb = StringBuilder(item.text.length + 256)
        sb.append('{')
        appendField(sb, "id", item.id, first = true)
        appendField(sb, "sha256", item.sha256, first = false)
        appendField(sb, "text", item.text, first = false)
        appendField(sb, "preview", item.preview, first = false)
        appendField(sb, "originName", item.originName, first = false)
        sb.append(",\"createdAtMs\":")
        sb.append(item.createdAtMs)
        appendField(sb, "consumedSha256", item.consumedSha256, first = false)
        sb.append('}')
        return sb.toString()
    }

    private fun appendField(sb: StringBuilder, key: String, value: String, first: Boolean) {
        if (!first) sb.append(',')
        sb.append('"').append(key).append("\":")
        appendJsonString(sb, value)
    }

    private fun appendJsonString(sb: StringBuilder, value: String) {
        sb.append('"')
        for (ch in value) {
            when (ch) {
                '"' -> sb.append("\\\"")
                '\\' -> sb.append("\\\\")
                '\b' -> sb.append("\\b")
                '\u000C' -> sb.append("\\f")
                '\n' -> sb.append("\\n")
                '\r' -> sb.append("\\r")
                '\t' -> sb.append("\\t")
                else -> if (ch.code < 0x20) {
                    sb.append(String.format("\\u%04x", ch.code))
                } else {
                    sb.append(ch)
                }
            }
        }
        sb.append('"')
    }

    private fun parseJson(raw: String): Item {
        val p = JsonReader(raw)
        p.skipWhitespace()
        p.expect('{')
        var id = ""
        var sha256 = ""
        var text = ""
        var preview = ""
        var originName = ""
        var createdAtMs = 0L
        var consumedSha256 = ""
        p.skipWhitespace()
        if (p.peek() != '}') {
            while (true) {
                p.skipWhitespace()
                val key = p.readString()
                p.skipWhitespace()
                p.expect(':')
                p.skipWhitespace()
                when (key) {
                    "id" -> id = p.readNullableString().orEmpty()
                    "sha256" -> sha256 = p.readNullableString().orEmpty()
                    "text" -> text = p.readNullableString().orEmpty()
                    "preview" -> preview = p.readNullableString().orEmpty()
                    "originName" -> originName = p.readNullableString().orEmpty()
                    "createdAtMs" -> createdAtMs = p.readLong()
                    "consumedSha256" -> consumedSha256 = p.readNullableString().orEmpty()
                    else -> p.skipValue()
                }
                p.skipWhitespace()
                when (p.peek()) {
                    ',' -> p.next()
                    '}' -> break
                    else -> throw IllegalArgumentException("Expected ',' or '}'")
                }
            }
        }
        p.expect('}')
        return Item(
            id = id,
            sha256 = sha256,
            text = text,
            preview = preview,
            originName = originName,
            createdAtMs = createdAtMs,
            consumedSha256 = consumedSha256
        )
    }

    private class JsonReader(private val s: String) {
        private var pos = 0

        fun peek(): Char = if (pos < s.length) s[pos] else '\u0000'
        fun next(): Char {
            if (pos >= s.length) throw IllegalArgumentException("Unexpected EOF")
            return s[pos++]
        }

        fun skipWhitespace() {
            while (pos < s.length && s[pos].isWhitespace()) pos++
        }

        fun expect(ch: Char) {
            if (next() != ch) throw IllegalArgumentException("Expected '$ch'")
        }

        fun readNullableString(): String? {
            if (peek() == 'n') {
                expectLiteral("null")
                return null
            }
            return readString()
        }

        fun readString(): String {
            expect('"')
            val sb = StringBuilder()
            while (pos < s.length) {
                val ch = next()
                when (ch) {
                    '"' -> return sb.toString()
                    '\\' -> {
                        when (val esc = next()) {
                            '"' -> sb.append('"')
                            '\\' -> sb.append('\\')
                            '/' -> sb.append('/')
                            'b' -> sb.append('\b')
                            'f' -> sb.append('\u000C')
                            'n' -> sb.append('\n')
                            'r' -> sb.append('\r')
                            't' -> sb.append('\t')
                            'u' -> {
                                if (pos + 4 > s.length) throw IllegalArgumentException("Truncated unicode escape")
                                val hex = s.substring(pos, pos + 4)
                                pos += 4
                                sb.append(hex.toInt(16).toChar())
                            }
                            else -> throw IllegalArgumentException("Invalid escape '\\$esc'")
                        }
                    }
                    else -> sb.append(ch)
                }
            }
            throw IllegalArgumentException("Unterminated string")
        }

        fun readLong(): Long {
            val start = pos
            if (peek() == '-') pos++
            while (pos < s.length && s[pos] in '0'..'9') pos++
            if (pos < s.length && (s[pos] == '.' || s[pos] == 'e' || s[pos] == 'E')) {
                while (pos < s.length && s[pos] !in charArrayOf(',', '}', ']', ' ', '\t', '\n', '\r')) pos++
                return s.substring(start, pos).toDouble().toLong()
            }
            if (pos == start) throw IllegalArgumentException("Expected number")
            return s.substring(start, pos).toLong()
        }

        fun skipValue() {
            skipWhitespace()
            when (peek()) {
                '"' -> readString()
                '{' -> {
                    next()
                    skipWhitespace()
                    if (peek() == '}') {
                        next()
                        return
                    }
                    while (true) {
                        skipWhitespace()
                        readString()
                        skipWhitespace()
                        expect(':')
                        skipValue()
                        skipWhitespace()
                        when (next()) {
                            ',' -> continue
                            '}' -> return
                            else -> throw IllegalArgumentException("Invalid object")
                        }
                    }
                }
                '[' -> {
                    next()
                    skipWhitespace()
                    if (peek() == ']') {
                        next()
                        return
                    }
                    while (true) {
                        skipValue()
                        skipWhitespace()
                        when (next()) {
                            ',' -> continue
                            ']' -> return
                            else -> throw IllegalArgumentException("Invalid array")
                        }
                    }
                }
                't' -> expectLiteral("true")
                'f' -> expectLiteral("false")
                'n' -> expectLiteral("null")
                else -> {
                    val start = pos
                    while (pos < s.length && s[pos] !in charArrayOf(',', '}', ']', ' ', '\t', '\n', '\r')) pos++
                    if (pos == start) throw IllegalArgumentException("Unexpected token")
                }
            }
        }

        private fun expectLiteral(lit: String) {
            for (c in lit) expect(c)
        }
    }
}
