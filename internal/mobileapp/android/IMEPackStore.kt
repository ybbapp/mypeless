package dev.mygo

import java.io.ByteArrayOutputStream
import java.io.File
import java.io.FileOutputStream
import java.io.RandomAccessFile
import java.net.HttpURLConnection
import java.net.Proxy
import java.net.URI
import java.nio.ByteBuffer
import java.security.MessageDigest

internal data class BasePackEntry(
    val id: String,
    val file: String,
    val format: String,
    val bytes: Long,
    val sha256: String,
    val path: String
)

internal data class BasePackManifest(
    val schema: Int,
    val version: String,
    val tier: String,
    val packs: List<BasePackEntry>,
    val optionalPacks: List<BasePackEntry> = emptyList()
) {
    fun optionalEntry(id: String): BasePackEntry? = optionalPacks.firstOrNull { it.id == id }
}

internal data class UserDomainEntry(
    val id: String,
    val file: String,
    val bytes: Long,
    val sha256: String,
    val path: String
)

internal data class UserDomainManifest(
    val schema: Int,
    val revision: String,
    val packs: List<UserDomainEntry>
)

internal data class DictSyncMeta(
    val lastSyncAt: Long = 0L,
    val lastSyncSource: String = "seed",
    val lastError: String = ""
)

internal enum class BasePackSyncResult {
    UP_TO_DATE,
    UPDATED,
    FAILED
}

internal class IMEPackStore(private val root: File, private val rename: (String, String) -> Unit) {
    companion object {
        const val MAX_DOMAINS = 4
        const val BASE_MANIFEST_SCHEMA = 1
        const val BASE_TIER_FULL = "full"
        const val BASE_ID_ZH = "base-zh"
        const val BASE_ID_EN = "base-en"
        const val BASE_ID_ASSOC = "assoc-zh"
        const val OPTIONAL_ID_LM_ZH = "lm-zh"
        const val BASE_ZH_MAX_BYTES = 48L * 1024L * 1024L
        const val BASE_EN_MAX_BYTES = 16L * 1024L * 1024L
        const val BASE_ASSOC_MAX_BYTES = 16L * 1024L * 1024L
        const val LM_ZH_MAX_BYTES = 68L * 1024L * 1024L
        const val BASE_MANIFEST_MAX_BYTES = 64 * 1024
        const val BASE_STREAM_BUFFER_BYTES = 64 * 1024
        const val BASE_PACK_API_PREFIX = "/api/compute/ime/packs/"
        const val USER_DOMAIN_SCHEMA = 1
        const val USER_DOMAIN_API_PREFIX = "/api/compute/ime/domains/"
        private const val JSON_MAX_DEPTH = 16
        val BASE_PACK_IDS: List<String> = listOf(BASE_ID_ZH, BASE_ID_EN, BASE_ID_ASSOC)
        private val BASE_PACK_ID_SET: Set<String> = BASE_PACK_IDS.toSet()
        val OPTIONAL_PACK_IDS: List<String> = listOf(OPTIONAL_ID_LM_ZH)
        private val OPTIONAL_PACK_ID_SET: Set<String> = OPTIONAL_PACK_IDS.toSet()
        private val ALL_BASE_PACK_ID_SET: Set<String> = BASE_PACK_ID_SET + OPTIONAL_PACK_ID_SET
        private val MAGIC_MPY1 = "MPY1".toByteArray(Charsets.US_ASCII)
        private val MAGIC_MPA1 = "MPA1".toByteArray(Charsets.US_ASCII)
        private val MAGIC_MLM1 = "MLM1".toByteArray(Charsets.US_ASCII)
        private val SOURCE_PATTERN = Regex("[0-9a-f]{32}")
        private val DOMAIN_ID_PATTERN = Regex("[a-z0-9-]{1,64}")
        val USER_DOMAIN_ID_PATTERN = Regex("^user-[a-z0-9-]{1,48}$")
        private val SHA_PATTERN = Regex("[0-9a-f]{64}")
        private val VALID_SYNC_SOURCES = setOf("lan", "cloud", "seed")
        private val VALID_SYNC_ERRORS = setOf("", "offline", "metered", "server_unavailable", "timeout", "verify_failed", "failed")

        fun sha256Hex(bytes: ByteArray): String =
            MessageDigest.getInstance("SHA-256").digest(bytes)
                .joinToString("") { (it.toInt() and 255).toString(16).padStart(2, '0') }

        /**
         * O(1) reader of the MPY1 header's exact `words` count (little-endian uint32 at bytes 24..27)
         * from the first 32 bytes — zero mmap and zero full-file scan.
         */
        fun readMpy1WordCount(headerBytes: ByteArray, length: Int = headerBytes.size): Int? {
            if (length < 32 || headerBytes.size < 32) return null
            if (
                headerBytes[0] != MAGIC_MPY1[0] ||
                headerBytes[1] != MAGIC_MPY1[1] ||
                headerBytes[2] != MAGIC_MPY1[2] ||
                headerBytes[3] != MAGIC_MPY1[3]
            ) return null
            val raw = (headerBytes[24].toInt() and 0xFF) or
                ((headerBytes[25].toInt() and 0xFF) shl 8) or
                ((headerBytes[26].toInt() and 0xFF) shl 16) or
                ((headerBytes[27].toInt() and 0xFF) shl 24)
            return if (raw >= 0) raw else null
        }

        /** O(1) MPY1 `words` count reader from disk (reads only 32 bytes). */
        fun readMpy1WordCount(file: File): Int? = runCatching {
            if (!file.isFile || file.length() < 96L) return@runCatching null
            val head = ByteArray(32)
            file.inputStream().use { input ->
                var read = 0
                while (read < head.size) {
                    val n = input.read(head, read, head.size - read)
                    if (n <= 0) return@runCatching null
                    read += n
                }
            }
            readMpy1WordCount(head)
        }.getOrNull()

        fun basePackExpectedFormat(id: String): String = when (id) {
            BASE_ID_ASSOC -> "mpa1"
            OPTIONAL_ID_LM_ZH -> "mlm1"
            else -> "mpy1"
        }

        private fun basePackExpectedMagic(format: String): ByteArray = when (format) {
            "mpy1" -> MAGIC_MPY1
            "mpa1" -> MAGIC_MPA1
            "mlm1" -> MAGIC_MLM1
            else -> throw IllegalArgumentException("Unsupported base pack format: $format")
        }

        fun basePackMinBytes(id: String): Long =
            if (id == BASE_ID_ASSOC) 64L else 96L

        fun basePackMaxBytes(id: String): Long = when (id) {
            BASE_ID_ZH -> BASE_ZH_MAX_BYTES
            BASE_ID_EN -> BASE_EN_MAX_BYTES
            BASE_ID_ASSOC -> BASE_ASSOC_MAX_BYTES
            OPTIONAL_ID_LM_ZH -> LM_ZH_MAX_BYTES
            else -> throw IllegalArgumentException("Invalid base pack id: $id")
        }

        private fun validatePackEntryCommon(entry: BasePackEntry) {
            val expectedFile = "${entry.id}.pack"
            require(entry.file == expectedFile) { "Invalid base pack file: ${entry.file}" }
            val expectedFormat = basePackExpectedFormat(entry.id)
            require(entry.format == expectedFormat) { "Invalid format for ${entry.id}: ${entry.format}" }
            val minBytes = basePackMinBytes(entry.id)
            val maxBytes = basePackMaxBytes(entry.id)
            require(entry.bytes in minBytes..maxBytes) {
                "Base pack size out of range for ${entry.id}: ${entry.bytes}"
            }
            require(entry.sha256.matches(SHA_PATTERN)) { "Invalid sha256 for ${entry.id}" }
            val expectedPath = "$BASE_PACK_API_PREFIX$expectedFile"
            require(entry.path == expectedPath) { "Invalid path for ${entry.id}: ${entry.path}" }
        }

        fun validateBasePackEntry(entry: BasePackEntry) {
            require(entry.id in BASE_PACK_ID_SET) { "Invalid base pack id: ${entry.id}" }
            validatePackEntryCommon(entry)
        }

        fun validateOptionalPackEntry(entry: BasePackEntry) {
            require(entry.id in OPTIONAL_PACK_ID_SET) { "Invalid optional pack id: ${entry.id}" }
            validatePackEntryCommon(entry)
        }

        fun validateAnyPackEntry(entry: BasePackEntry) {
            require(entry.id in ALL_BASE_PACK_ID_SET) { "Invalid pack id: ${entry.id}" }
            validatePackEntryCommon(entry)
        }

        fun validateBasePackManifest(manifest: BasePackManifest) {
            require(manifest.schema == BASE_MANIFEST_SCHEMA) {
                "Unsupported base pack manifest schema: ${manifest.schema}"
            }
            require(
                manifest.version.isNotEmpty() &&
                    manifest.version.length <= 128 &&
                    manifest.version.none { it.isWhitespace() || it.code < 0x20 }
            ) { "Invalid base pack manifest version" }
            require(manifest.tier == BASE_TIER_FULL) {
                "Unsupported base pack manifest tier: ${manifest.tier}"
            }
            require(manifest.packs.size == BASE_PACK_IDS.size) {
                "Expected ${BASE_PACK_IDS.size} base packs, got ${manifest.packs.size}"
            }
            val seen = HashSet<String>(BASE_PACK_IDS.size)
            for (entry in manifest.packs) {
                validateBasePackEntry(entry)
                require(seen.add(entry.id)) { "Duplicate base pack id: ${entry.id}" }
            }
            require(seen == BASE_PACK_ID_SET) { "Missing required base packs" }
            val seenOpt = HashSet<String>(manifest.optionalPacks.size)
            for (entry in manifest.optionalPacks) {
                validateOptionalPackEntry(entry)
                require(seenOpt.add(entry.id)) { "Duplicate optional pack id: ${entry.id}" }
            }
        }

        private fun parsePackEntryObject(item: Any?): BasePackEntry {
            val obj = item as? Map<*, *>
                ?: throw IllegalArgumentException("Pack entry must be a JSON object")
            val id = obj["id"] as? String
                ?: throw IllegalArgumentException("Missing or invalid pack id")
            val file = obj["file"] as? String
                ?: throw IllegalArgumentException("Missing or invalid pack file")
            val format = obj["format"] as? String
                ?: throw IllegalArgumentException("Missing or invalid pack format")
            val bytes = obj["bytes"] as? Long
                ?: throw IllegalArgumentException("Missing or non-integer pack bytes")
            val sha256 = obj["sha256"] as? String
                ?: throw IllegalArgumentException("Missing or invalid pack sha256")
            val path = obj["path"] as? String
                ?: throw IllegalArgumentException("Missing or invalid pack path")
            return BasePackEntry(id = id, file = file, format = format, bytes = bytes, sha256 = sha256, path = path)
        }

        fun parseBasePackManifest(rawJson: String): BasePackManifest {
            require(rawJson.length <= BASE_MANIFEST_MAX_BYTES) { "Base pack manifest too large" }
            val root = MinimalJsonParser(rawJson).parseRootObject()
            val schemaLong = root["schema"] as? Long
                ?: throw IllegalArgumentException("Missing or non-integer schema")
            require(schemaLong in Int.MIN_VALUE.toLong()..Int.MAX_VALUE.toLong()) { "Schema out of range" }
            val version = root["version"] as? String
                ?: throw IllegalArgumentException("Missing or invalid version")
            val tier = root["tier"] as? String
                ?: throw IllegalArgumentException("Missing or invalid tier")
            val packsRaw = root["packs"] as? List<*>
                ?: throw IllegalArgumentException("Missing or invalid packs array")
            val entries = packsRaw.map(::parsePackEntryObject)
            val optionalRaw = root["optional_packs"]
            val optionalEntries = when (optionalRaw) {
                null -> emptyList()
                is List<*> -> optionalRaw.map(::parsePackEntryObject)
                else -> throw IllegalArgumentException("Invalid optional_packs field")
            }
            return BasePackManifest(
                schema = schemaLong.toInt(),
                version = version,
                tier = tier,
                packs = entries,
                optionalPacks = optionalEntries
            ).also(::validateBasePackManifest)
        }

        private fun appendPackEntryJson(sb: StringBuilder, entry: BasePackEntry) {
            sb.append('{')
            sb.append("\"id\":\"").append(escapeJsonString(entry.id)).append("\",")
            sb.append("\"file\":\"").append(escapeJsonString(entry.file)).append("\",")
            sb.append("\"format\":\"").append(escapeJsonString(entry.format)).append("\",")
            sb.append("\"bytes\":").append(entry.bytes).append(',')
            sb.append("\"sha256\":\"").append(escapeJsonString(entry.sha256)).append("\",")
            sb.append("\"path\":\"").append(escapeJsonString(entry.path)).append("\"")
            sb.append('}')
        }

        fun serializeBasePackManifest(manifest: BasePackManifest): String {
            validateBasePackManifest(manifest)
            val sb = StringBuilder(640)
            sb.append('{')
            sb.append("\"schema\":").append(manifest.schema).append(',')
            sb.append("\"version\":\"").append(escapeJsonString(manifest.version)).append("\",")
            sb.append("\"tier\":\"").append(escapeJsonString(manifest.tier)).append("\",")
            sb.append("\"packs\":[")
            manifest.packs.forEachIndexed { idx, entry ->
                if (idx > 0) sb.append(',')
                appendPackEntryJson(sb, entry)
            }
            sb.append(']')
            if (manifest.optionalPacks.isNotEmpty()) {
                sb.append(",\"optional_packs\":[")
                manifest.optionalPacks.forEachIndexed { idx, entry ->
                    if (idx > 0) sb.append(',')
                    appendPackEntryJson(sb, entry)
                }
                sb.append(']')
            }
            sb.append('}')
            return sb.toString()
        }

        fun validateUserDomainEntry(entry: UserDomainEntry) {
            require(entry.id.matches(USER_DOMAIN_ID_PATTERN)) { "Invalid user domain id: ${entry.id}" }
            val expectedFile = "${entry.id}.pack"
            require(entry.file == expectedFile) { "Invalid user domain file: ${entry.file}" }
            require(entry.bytes in 96L..PinyinPack.DOMAIN_LIMIT.toLong()) {
                "User domain size out of range for ${entry.id}: ${entry.bytes}"
            }
            require(entry.sha256.matches(SHA_PATTERN)) { "Invalid sha256 for ${entry.id}" }
            val expectedPath = "$USER_DOMAIN_API_PREFIX$expectedFile"
            require(entry.path == expectedPath) { "Invalid path for ${entry.id}: ${entry.path}" }
        }

        fun validateUserDomainManifest(manifest: UserDomainManifest) {
            require(manifest.schema == USER_DOMAIN_SCHEMA) {
                "Unsupported user domain manifest schema: ${manifest.schema}"
            }
            require(
                manifest.revision.isNotEmpty() &&
                    manifest.revision.length <= 128 &&
                    manifest.revision.none { it.isWhitespace() || it.code < 0x20 }
            ) { "Invalid user domain manifest revision" }
            require(manifest.packs.size <= MAX_DOMAINS) {
                "Too many user domain packs: ${manifest.packs.size}"
            }
            val seen = HashSet<String>(manifest.packs.size)
            for (entry in manifest.packs) {
                validateUserDomainEntry(entry)
                require(seen.add(entry.id)) { "Duplicate user domain id: ${entry.id}" }
            }
        }

        fun parseUserDomainManifest(rawJson: String): UserDomainManifest {
            require(rawJson.length <= BASE_MANIFEST_MAX_BYTES) { "User domain manifest too large" }
            val root = MinimalJsonParser(rawJson).parseRootObject()
            val schemaLong = root["schema"] as? Long
                ?: throw IllegalArgumentException("Missing or non-integer schema")
            require(schemaLong in Int.MIN_VALUE.toLong()..Int.MAX_VALUE.toLong()) { "Schema out of range" }
            val revision = root["revision"] as? String
                ?: throw IllegalArgumentException("Missing or invalid revision")
            val packsRaw = root["packs"] as? List<*>
                ?: throw IllegalArgumentException("Missing or invalid packs array")
            val entries = packsRaw.map { item ->
                val obj = item as? Map<*, *>
                    ?: throw IllegalArgumentException("User domain entry must be a JSON object")
                val id = obj["id"] as? String
                    ?: throw IllegalArgumentException("Missing or invalid user domain id")
                val file = obj["file"] as? String
                    ?: throw IllegalArgumentException("Missing or invalid user domain file")
                val bytes = obj["bytes"] as? Long
                    ?: throw IllegalArgumentException("Missing or non-integer user domain bytes")
                val sha256 = obj["sha256"] as? String
                    ?: throw IllegalArgumentException("Missing or invalid user domain sha256")
                val path = obj["path"] as? String
                    ?: throw IllegalArgumentException("Missing or invalid user domain path")
                UserDomainEntry(id = id, file = file, bytes = bytes, sha256 = sha256, path = path)
            }
            return UserDomainManifest(
                schema = schemaLong.toInt(),
                revision = revision,
                packs = entries
            ).also(::validateUserDomainManifest)
        }

        fun serializeUserDomainManifest(manifest: UserDomainManifest): String {
            validateUserDomainManifest(manifest)
            val sb = StringBuilder(384)
            sb.append('{')
            sb.append("\"schema\":").append(manifest.schema).append(',')
            sb.append("\"revision\":\"").append(escapeJsonString(manifest.revision)).append("\",")
            sb.append("\"packs\":[")
            manifest.packs.forEachIndexed { idx, entry ->
                if (idx > 0) sb.append(',')
                sb.append('{')
                sb.append("\"id\":\"").append(escapeJsonString(entry.id)).append("\",")
                sb.append("\"file\":\"").append(escapeJsonString(entry.file)).append("\",")
                sb.append("\"bytes\":").append(entry.bytes).append(',')
                sb.append("\"sha256\":\"").append(escapeJsonString(entry.sha256)).append("\",")
                sb.append("\"path\":\"").append(escapeJsonString(entry.path)).append("\"")
                sb.append('}')
            }
            sb.append("]}")
            return sb.toString()
        }

        fun parseSyncMeta(rawJson: String): DictSyncMeta {
            require(rawJson.length <= 4096) { "sync-meta.json too large" }
            val root = MinimalJsonParser(rawJson).parseRootObject()
            val lastSyncAt = (root["lastSyncAt"] as? Long)?.coerceAtLeast(0L) ?: 0L
            val source = (root["lastSyncSource"] as? String)?.takeIf { it in VALID_SYNC_SOURCES } ?: "seed"
            val error = (root["lastError"] as? String)?.takeIf { it in VALID_SYNC_ERRORS } ?: ""
            return DictSyncMeta(lastSyncAt = lastSyncAt, lastSyncSource = source, lastError = error)
        }

        fun serializeSyncMeta(meta: DictSyncMeta): String {
            val source = if (meta.lastSyncSource in VALID_SYNC_SOURCES) meta.lastSyncSource else "seed"
            val error = if (meta.lastError in VALID_SYNC_ERRORS) meta.lastError else "failed"
            return "{\"lastSyncAt\":${meta.lastSyncAt.coerceAtLeast(0L)}," +
                "\"lastSyncSource\":\"${escapeJsonString(source)}\"," +
                "\"lastError\":\"${escapeJsonString(error)}\"}"
        }

        private fun escapeJsonString(value: String): String {
            val sb = StringBuilder(value.length)
            for (c in value) {
                when (c) {
                    '"' -> sb.append("\\\"")
                    '\\' -> sb.append("\\\\")
                    '\b' -> sb.append("\\b")
                    '\u000C' -> sb.append("\\f")
                    '\n' -> sb.append("\\n")
                    '\r' -> sb.append("\\r")
                    '\t' -> sb.append("\\t")
                    else -> if (c.code < 0x20) {
                        sb.append("\\u").append(c.code.toString(16).padStart(4, '0'))
                    } else {
                        sb.append(c)
                    }
                }
            }
            return sb.toString()
        }

        private class MinimalJsonParser(private val src: String) {
            private var pos = 0

            fun parseRootObject(): Map<String, Any?> {
                skipWs()
                val value = parseObject(0)
                skipWs()
                require(pos == src.length) { "Trailing characters after JSON root object" }
                return value
            }

            private fun skipWs() {
                while (pos < src.length) {
                    when (src[pos]) {
                        ' ', '\t', '\r', '\n' -> pos++
                        else -> return
                    }
                }
            }

            private fun parseValue(depth: Int): Any? {
                require(depth <= JSON_MAX_DEPTH) { "JSON nesting depth exceeded" }
                skipWs()
                require(pos < src.length) { "Unexpected end of JSON" }
                return when (val c = src[pos]) {
                    '{' -> parseObject(depth + 1)
                    '[' -> parseArray(depth + 1)
                    '"' -> parseString()
                    't' -> parseLiteral("true", true)
                    'f' -> parseLiteral("false", false)
                    'n' -> parseLiteral("null", null)
                    '-', in '0'..'9' -> parseNumber()
                    else -> throw IllegalArgumentException("Unexpected JSON character '$c' at $pos")
                }
            }

            private fun parseObject(depth: Int): Map<String, Any?> {
                require(pos < src.length && src[pos] == '{') { "Expected '{' at $pos" }
                pos++
                val map = LinkedHashMap<String, Any?>()
                skipWs()
                if (pos < src.length && src[pos] == '}') {
                    pos++
                    return map
                }
                while (true) {
                    skipWs()
                    require(pos < src.length && src[pos] == '"') { "Expected string key at $pos" }
                    val key = parseString()
                    require(key !in map) { "Duplicate JSON key: $key" }
                    skipWs()
                    require(pos < src.length && src[pos] == ':') { "Expected ':' after key at $pos" }
                    pos++
                    val value = parseValue(depth)
                    map[key] = value
                    skipWs()
                    require(pos < src.length) { "Unterminated JSON object" }
                    when (src[pos++]) {
                        ',' -> Unit
                        '}' -> return map
                        else -> throw IllegalArgumentException("Expected ',' or '}' at ${pos - 1}")
                    }
                }
            }

            private fun parseArray(depth: Int): List<Any?> {
                require(pos < src.length && src[pos] == '[') { "Expected '[' at $pos" }
                pos++
                val list = ArrayList<Any?>()
                skipWs()
                if (pos < src.length && src[pos] == ']') {
                    pos++
                    return list
                }
                while (true) {
                    list.add(parseValue(depth))
                    skipWs()
                    require(pos < src.length) { "Unterminated JSON array" }
                    when (src[pos++]) {
                        ',' -> Unit
                        ']' -> return list
                        else -> throw IllegalArgumentException("Expected ',' or ']' at ${pos - 1}")
                    }
                }
            }

            private fun parseString(): String {
                require(pos < src.length && src[pos] == '"') { "Expected '\"' at $pos" }
                pos++
                val sb = StringBuilder()
                while (pos < src.length) {
                    val c = src[pos++]
                    when {
                        c == '"' -> return sb.toString()
                        c == '\\' -> {
                            require(pos < src.length) { "Unterminated escape sequence" }
                            when (val esc = src[pos++]) {
                                '"' -> sb.append('"')
                                '\\' -> sb.append('\\')
                                '/' -> sb.append('/')
                                'b' -> sb.append('\b')
                                'f' -> sb.append('\u000C')
                                'n' -> sb.append('\n')
                                'r' -> sb.append('\r')
                                't' -> sb.append('\t')
                                'u' -> {
                                    require(pos + 4 <= src.length) { "Incomplete unicode escape" }
                                    val hex = src.substring(pos, pos + 4)
                                    pos += 4
                                    val code = hex.toIntOrNull(16)
                                        ?: throw IllegalArgumentException("Invalid unicode escape: \\u$hex")
                                    sb.append(code.toChar())
                                }
                                else -> throw IllegalArgumentException("Invalid escape character: \\$esc")
                            }
                        }
                        c.code < 0x20 -> throw IllegalArgumentException("Unescaped control char in JSON string")
                        else -> sb.append(c)
                    }
                }
                throw IllegalArgumentException("Unterminated JSON string")
            }

            private fun parseLiteral(literal: String, value: Any?): Any? {
                require(src.startsWith(literal, pos)) { "Invalid JSON literal at $pos" }
                pos += literal.length
                return value
            }

            private fun parseNumber(): Number {
                val start = pos
                if (src[pos] == '-') pos++
                require(pos < src.length && src[pos] in '0'..'9') { "Invalid JSON number at $start" }
                if (src[pos] == '0') {
                    pos++
                    require(pos >= src.length || src[pos] !in '0'..'9') { "Leading zero in JSON number" }
                } else {
                    while (pos < src.length && src[pos] in '0'..'9') pos++
                }
                var isFloat = false
                if (pos < src.length && src[pos] == '.') {
                    isFloat = true
                    pos++
                    require(pos < src.length && src[pos] in '0'..'9') { "Invalid fraction in JSON number" }
                    while (pos < src.length && src[pos] in '0'..'9') pos++
                }
                if (pos < src.length && (src[pos] == 'e' || src[pos] == 'E')) {
                    isFloat = true
                    pos++
                    if (pos < src.length && (src[pos] == '+' || src[pos] == '-')) pos++
                    require(pos < src.length && src[pos] in '0'..'9') { "Invalid exponent in JSON number" }
                    while (pos < src.length && src[pos] in '0'..'9') pos++
                }
                val token = src.substring(start, pos)
                return if (isFloat) {
                    token.toDoubleOrNull() ?: throw IllegalArgumentException("Invalid JSON float: $token")
                } else {
                    token.toLongOrNull() ?: throw IllegalArgumentException("JSON integer out of range: $token")
                }
            }
        }
    }

    data class Active(val source: String, val epoch: ULong)
    data class DomainRecommendation(
        val id: String,
        val rev: String,
        val bytes: Long,
        val sha: String,
        val url: String
    )

    private val activeFile = File(root, "active")
    private val domainsDir = File(root, "domains")
    private val recommendationsFile = File(domainsDir, "recommended.tsv")
    val userDomainsManifestFile = File(domainsDir, "user-domains.json")
    val baseDir = File(root, "base")
    val baseManifestFile = File(baseDir, "manifest.json")
    val syncMetaFile = File(baseDir, "sync-meta.json")

    fun basePackFile(id: String): File {
        require(id in ALL_BASE_PACK_ID_SET) { "Invalid base pack id: $id" }
        return File(baseDir, "$id.pack")
    }

    fun basePackPartFile(id: String): File {
        require(id in ALL_BASE_PACK_ID_SET) { "Invalid base pack id: $id" }
        return File(baseDir, "$id.pack.part")
    }

    fun verifyBasePackFile(file: File, entry: BasePackEntry): Boolean {
        return runCatching {
            validateAnyPackEntry(entry)
            if (!file.isFile || file.length() != entry.bytes) return@runCatching false
            val expectedMagic = basePackExpectedMagic(entry.format)
            val magicBuf = ByteArray(4)
            var magicLen = 0
            val digest = MessageDigest.getInstance("SHA-256")
            val buffer = ByteArray(BASE_STREAM_BUFFER_BYTES)
            var total = 0L
            file.inputStream().use { input ->
                while (true) {
                    val n = input.read(buffer)
                    if (n < 0) break
                    if (n == 0) continue
                    if (magicLen < 4) {
                        val copyLen = minOf(4 - magicLen, n)
                        buffer.copyInto(magicBuf, destinationOffset = magicLen, startIndex = 0, endIndex = copyLen)
                        magicLen += copyLen
                        if (magicLen == 4 && !magicBuf.contentEquals(expectedMagic)) {
                            return@runCatching false
                        }
                    }
                    total += n
                    if (total > entry.bytes) return@runCatching false
                    digest.update(buffer, 0, n)
                }
            }
            if (magicLen < 4 || total != entry.bytes) return@runCatching false
            val actualSha = digest.digest()
                .joinToString("") { (it.toInt() and 255).toString(16).padStart(2, '0') }
            actualSha == entry.sha256
        }.getOrDefault(false)
    }

    @Synchronized
    fun commitBasePackFile(partFile: File, entry: BasePackEntry) {
        validateAnyPackEntry(entry)
        require(verifyBasePackFile(partFile, entry)) {
            "Base pack verification failed for ${entry.id}"
        }
        RandomAccessFile(partFile, "rw").use { it.fd.sync() }
        baseDir.mkdirs()
        rename(partFile.path, basePackFile(entry.id).path)
    }

    @Synchronized
    fun commitBaseManifest(rawJson: ByteArray, manifest: BasePackManifest) {
        validateBasePackManifest(manifest)
        val parsed = parseBasePackManifest(rawJson.decodeToString(throwOnInvalidSequence = true))
        require(
            parsed.schema == manifest.schema &&
                parsed.version == manifest.version &&
                parsed.tier == manifest.tier &&
                parsed.packs.associateBy { it.id } == manifest.packs.associateBy { it.id } &&
                parsed.optionalPacks.associateBy { it.id } == manifest.optionalPacks.associateBy { it.id }
        ) { "Manifest JSON does not match validated manifest" }
        for (entry in manifest.packs) {
            val packFile = basePackFile(entry.id)
            require(packFile.isFile && packFile.length() == entry.bytes) {
                "Base pack missing or size mismatch for ${entry.id}"
            }
        }
        publish(baseManifestFile, rawJson)
    }

    fun installedBaseManifest(): BasePackManifest? {
        if (!baseManifestFile.isFile) return null
        return runCatching {
            val len = baseManifestFile.length()
            if (len !in 1L..BASE_MANIFEST_MAX_BYTES.toLong()) return@runCatching null
            val manifest = parseBasePackManifest(baseManifestFile.readText(Charsets.UTF_8))
            for (entry in manifest.packs) {
                val f = basePackFile(entry.id)
                if (!f.isFile || f.length() != entry.bytes) return@runCatching null
            }
            manifest
        }.getOrNull()
    }

    fun isLmInstalled(): Boolean {
        val f = basePackFile(OPTIONAL_ID_LM_ZH)
        if (!f.isFile || f.length() < LanguageModelPack.HEADER_BYTES.toLong()) return false
        val opt = installedBaseManifest()?.optionalEntry(OPTIONAL_ID_LM_ZH)
        if (opt != null && f.length() != opt.bytes) return false
        return runCatching {
            val magic = ByteArray(4)
            f.inputStream().use { it.read(magic) == 4 && magic.contentEquals(MAGIC_MLM1) }
        }.getOrDefault(false)
    }

    fun installedLmVersion(): String {
        if (!isLmInstalled()) return ""
        val manifest = installedBaseManifest()
        val opt = manifest?.optionalEntry(OPTIONAL_ID_LM_ZH)
        return when {
            opt != null -> "lm-${opt.sha256.take(12)}"
            manifest != null -> manifest.version
            else -> "mlm1-v1"
        }
    }

    fun readSyncMeta(): DictSyncMeta {
        if (!syncMetaFile.isFile) return DictSyncMeta()
        return runCatching {
            parseSyncMeta(syncMetaFile.readText(Charsets.UTF_8))
        }.getOrDefault(DictSyncMeta())
    }

    @Synchronized
    fun writeSyncMeta(meta: DictSyncMeta) {
        publish(syncMetaFile, serializeSyncMeta(meta).encodeToByteArray())
    }

    fun baseFingerprint(): String {
        if (!baseManifestFile.isFile) return ""
        val parts = ArrayList<String>(BASE_PACK_IDS.size + OPTIONAL_PACK_IDS.size + 1)
        parts.add("m:${baseManifestFile.length()}:${baseManifestFile.lastModified()}")
        for (id in BASE_PACK_IDS) {
            val f = basePackFile(id)
            parts.add("$id:${if (f.isFile) f.length() else -1L}:${if (f.isFile) f.lastModified() else -1L}")
        }
        for (id in OPTIONAL_PACK_IDS) {
            val f = basePackFile(id)
            parts.add("$id:${if (f.isFile) f.length() else -1L}:${if (f.isFile) f.lastModified() else -1L}")
        }
        return parts.joinToString("|")
    }

    fun active(): Active {
        if (!activeFile.exists()) return Active("", 0uL)
        val fields = activeFile.readText().split(':')
        require(fields.size == 2 && (fields[0].isEmpty() || fields[0].matches(SOURCE_PATTERN)))
        return Active(fields[0], fields[1].toULong())
    }

    fun file(active: Active): File {
        require(active.source.matches(SOURCE_PATTERN))
        return File(root, active.source + "/personal-ime.pack")
    }

    fun read(active: Active): PinyinPack? {
        if (active.source.isEmpty()) return null
        val path = file(active)
        return if (path.exists()) PinyinPack.open(path, true) else null
    }

    fun domainFile(id: String): File {
        require(id.matches(DOMAIN_ID_PATTERN))
        return File(domainsDir, "$id.pack")
    }

    fun recommendations(): List<DomainRecommendation> {
        if (!recommendationsFile.exists()) return emptyList()
        return runCatching {
            recommendationsFile.readLines().mapNotNull { line ->
                if (line.isBlank()) return@mapNotNull null
                val cols = line.split('\t')
                if (cols.size != 5) return@mapNotNull null
                val id = cols[0]
                val rev = cols[1]
                val bytes = cols[2].toLongOrNull() ?: return@mapNotNull null
                val sha = cols[3]
                val url = cols[4]
                if (!validRecommendation(id, rev, bytes, sha, url)) return@mapNotNull null
                DomainRecommendation(id, rev, bytes, sha, url)
            }.take(MAX_DOMAINS)
        }.getOrDefault(emptyList())
    }

    private fun validRev(rev: String): Boolean {
        val value = rev.toULongOrNull() ?: return false
        return value > 0uL && value.toString() == rev
    }

    private fun validUrl(url: String): Boolean {
        if (url.isEmpty() || url.length > 512 || url.any { it.isWhitespace() }) return false
        val uri = runCatching { URI(url) }.getOrNull() ?: return false
        return uri.scheme == "https" && !uri.host.isNullOrEmpty() && uri.userInfo == null
    }

    private fun validRecommendation(id: String, rev: String, bytes: Long, sha: String, url: String): Boolean {
        if (!id.matches(DOMAIN_ID_PATTERN)) return false
        if (!validRev(rev)) return false
        if (bytes !in 96L..PinyinPack.DOMAIN_LIMIT.toLong()) return false
        if (!sha.matches(SHA_PATTERN)) return false
        if (!validUrl(url)) return false
        return true
    }

    private fun pruneObsoleteDomains(keepRecommended: Set<String>) {
        if (!domainsDir.isDirectory) return
        val keepUser = installedUserDomainIds().toSet()
        domainsDir.listFiles { f -> f.isFile && f.name.endsWith(".pack") }?.forEach { file ->
            val id = file.name.removeSuffix(".pack")
            if (id !in keepRecommended && id !in keepUser && !id.matches(USER_DOMAIN_ID_PATTERN)) {
                file.delete()
            }
        }
    }

    private fun pruneObsoleteUserDomains(keepUserIds: Set<String>) {
        if (!domainsDir.isDirectory) return
        domainsDir.listFiles { f -> f.isFile && f.name.endsWith(".pack") }?.forEach { file ->
            val id = file.name.removeSuffix(".pack")
            if (id.matches(USER_DOMAIN_ID_PATTERN) && id !in keepUserIds) {
                file.delete()
            }
        }
    }

    fun userDomainsManifest(): UserDomainManifest? {
        if (!userDomainsManifestFile.isFile) return null
        return runCatching {
            val len = userDomainsManifestFile.length()
            if (len !in 1L..BASE_MANIFEST_MAX_BYTES.toLong()) return@runCatching null
            parseUserDomainManifest(userDomainsManifestFile.readText(Charsets.UTF_8))
        }.getOrNull()
    }

    fun installedUserDomainIds(): List<String> {
        if (!domainsDir.isDirectory) return emptyList()
        val manifest = userDomainsManifest() ?: return emptyList()
        return manifest.packs
            .map { it.id }
            .filter { id ->
                val f = domainFile(id)
                f.isFile && f.length() >= 96L
            }
            .take(MAX_DOMAINS)
    }

    @Synchronized
    fun installUserDomain(entry: UserDomainEntry, bytes: ByteArray) {
        validateUserDomainEntry(entry)
        require(bytes.size.toLong() == entry.bytes) { "User domain byte length mismatch for ${entry.id}" }
        require(sha256Hex(bytes) == entry.sha256) { "User domain sha256 mismatch for ${entry.id}" }
        PinyinPack(
            ByteBuffer.wrap(bytes),
            personal = false,
            maxBytes = PinyinPack.DOMAIN_LIMIT,
            allowAnyRevision = true
        )
        publish(domainFile(entry.id), bytes)
    }

    @Synchronized
    fun commitUserDomainManifest(manifest: UserDomainManifest) {
        validateUserDomainManifest(manifest)
        for (entry in manifest.packs) {
            val f = domainFile(entry.id)
            require(f.isFile && f.length() == entry.bytes) {
                "User domain pack missing or size mismatch for ${entry.id}"
            }
        }
        publish(userDomainsManifestFile, serializeUserDomainManifest(manifest).encodeToByteArray())
        pruneObsoleteUserDomains(manifest.packs.map { it.id }.toSet())
    }

    @Synchronized
    fun saveRecommendations(source: String, epoch: ULong, packs: List<DomainRecommendation>) {
        require(source.matches(SOURCE_PATTERN) && epoch > 0uL)
        require(Active(source, epoch) == active())
        require(packs.size <= MAX_DOMAINS)
        val seen = HashSet<String>()
        for (p in packs) {
            require(validRecommendation(p.id, p.rev, p.bytes, p.sha, p.url))
            require(seen.add(p.id))
        }
        val body = packs.joinToString("\n") { "${it.id}\t${it.rev}\t${it.bytes}\t${it.sha}\t${it.url}" }
        publish(recommendationsFile, body.encodeToByteArray())
        pruneObsoleteDomains(seen)
    }

    @Synchronized
    fun installDomain(rec: DomainRecommendation, bytes: ByteArray) {
        require(validRecommendation(rec.id, rec.rev, rec.bytes, rec.sha, rec.url))
        require(bytes.size.toLong() == rec.bytes)
        // Per Go wire contract, recommendation sha is the whole-file SHA-256.
        require(sha256Hex(bytes) == rec.sha)
        PinyinPack(
            ByteBuffer.wrap(bytes),
            personal = false,
            maxBytes = PinyinPack.DOMAIN_LIMIT
        )
        publish(domainFile(rec.id), bytes)
    }

    fun installedDomainIds(): List<String> {
        if (!domainsDir.isDirectory) return emptyList()
        val existing = domainsDir.listFiles { f -> f.isFile && f.name.endsWith(".pack") }
            ?.map { it.name.removeSuffix(".pack") }
            ?.filter { it.matches(DOMAIN_ID_PATTERN) }
            ?.toSet()
            .orEmpty()
        val ordered = LinkedHashSet<String>(MAX_DOMAINS)
        // User-imported LAN domain packs ALWAYS take priority first.
        val userManifest = userDomainsManifest()
        if (userManifest != null) {
            for (entry in userManifest.packs) {
                if (entry.id in existing) ordered.add(entry.id)
                if (ordered.size >= MAX_DOMAINS) return ordered.toList()
            }
        }
        // Fill remaining slots up to MAX_DOMAINS with recommended hosted domain packs.
        if (recommendationsFile.exists()) {
            for (rec in recommendations()) {
                if (rec.id in existing) ordered.add(rec.id)
                if (ordered.size >= MAX_DOMAINS) return ordered.toList()
            }
        } else if (userManifest == null) {
            val users = existing.filter { it.matches(USER_DOMAIN_ID_PATTERN) }.sorted()
            val others = existing.filterNot { it.matches(USER_DOMAIN_ID_PATTERN) }.sorted()
            for (id in users + others) {
                ordered.add(id)
                if (ordered.size >= MAX_DOMAINS) return ordered.toList()
            }
        }
        return ordered.toList()
    }

    fun readDomains(): List<PinyinPack> {
        return installedDomainIds().mapNotNull { id ->
            runCatching {
                PinyinPack.open(
                    domainFile(id),
                    personal = false,
                    maxBytes = PinyinPack.DOMAIN_LIMIT,
                    allowAnyRevision = true
                )
            }.getOrNull()
        }
    }

    fun domainsFingerprint(): String {
        val ids = installedDomainIds()
        if (ids.isEmpty()) return ""
        return ids.joinToString("|") { id ->
            val f = domainFile(id)
            "$id:${f.length()}:${f.lastModified()}"
        }
    }

    private fun publish(path: File, bytes: ByteArray) {
        val directory = requireNotNull(path.parentFile)
        directory.mkdirs()
        val temp = File.createTempFile("ime", ".tmp", directory)
        try {
            temp.outputStream().use {
                it.write(bytes)
                it.fd.sync()
            }
            rename(temp.path, path.path)
        } finally {
            temp.delete()
        }
    }

    // The host serializes all mutations. The IME process only reads immutable files.
    @Synchronized
    fun apply(
        op: String,
        source: String,
        epoch: ULong,
        base: Int = 0,
        rev: String = "",
        sha: String = "",
        bytes: ByteArray = byteArrayOf(),
        recommendations: List<DomainRecommendation> = emptyList()
    ) {
        if (op == "recommend") {
            saveRecommendations(source, epoch, recommendations)
            return
        }
        require(source.matches(SOURCE_PATTERN) && epoch > 0uL)
        val current = active()
        val requested = Active(source, epoch)
        when (op) {
            "select" -> {
                if (requested == current) return
                require(epoch > current.epoch)
                publish(activeFile, "$source:$epoch".encodeToByteArray())
            }
            "remove" -> {
                require(epoch > current.epoch || epoch == current.epoch && current.source.isEmpty())
                require(current.source.isEmpty() || current.source == source)
                publish(activeFile, ":$epoch".encodeToByteArray())
                val path = file(requested)
                check(path.delete() || !path.exists())
            }
            "install" -> {
                require(requested == current && base == 1)
                val pack = PinyinPack(ByteBuffer.wrap(bytes), true)
                require(pack.revision.toString() == rev && pack.sha == sha)
                val old = runCatching { read(current) }.getOrNull()
                if (old != null) {
                    if (pack.revision == old.revision && sha == old.sha) return
                    require(pack.revision > old.revision)
                }
                publish(file(current), bytes)
            }
            else -> error("Unknown IME operation")
        }
    }
}

/**
 * Pure JVM HTTP helper for fetching base pack manifests and downloading packs with
 * HTTP `Range` (`206 Partial Content`) resumable streaming and 64 KiB verification.
 */
internal object BasePackHttpClient {
    data class ManifestResponse(val rawJson: ByteArray, val manifest: BasePackManifest)

    private fun openConnection(
        url: String,
        bearerToken: String?,
        connectTimeoutMs: Int,
        readTimeoutMs: Int,
        followRedirects: Boolean
    ): HttpURLConnection {
        val target = URI(url).toURL()
        val conn = (if (followRedirects) target.openConnection() else target.openConnection(Proxy.NO_PROXY)) as HttpURLConnection
        conn.instanceFollowRedirects = followRedirects
        conn.useCaches = false
        conn.connectTimeout = connectTimeoutMs
        conn.readTimeout = readTimeoutMs
        conn.requestMethod = "GET"
        if (!bearerToken.isNullOrBlank()) {
            conn.setRequestProperty("Authorization", "Bearer $bearerToken")
        }
        return conn
    }

    fun fetchManifest(
        url: String,
        bearerToken: String? = null,
        connectTimeoutMs: Int = 3000,
        readTimeoutMs: Int = 8000,
        followRedirects: Boolean = false
    ): ManifestResponse {
        val conn = openConnection(url, bearerToken, connectTimeoutMs, readTimeoutMs, followRedirects)
        try {
            val code = conn.responseCode
            check(code == HttpURLConnection.HTTP_OK) { "Manifest HTTP $code" }
            val out = ByteArrayOutputStream(2048)
            conn.inputStream.use { input ->
                val buf = ByteArray(4096)
                var total = 0
                while (true) {
                    val n = input.read(buf)
                    if (n < 0) break
                    if (n == 0) continue
                    total += n
                    require(total <= IMEPackStore.BASE_MANIFEST_MAX_BYTES) { "Base pack manifest exceeds size limit" }
                    out.write(buf, 0, n)
                }
            }
            val raw = out.toByteArray()
            val manifest = IMEPackStore.parseBasePackManifest(raw.decodeToString(throwOnInvalidSequence = true))
            return ManifestResponse(raw, manifest)
        } finally {
            runCatching { conn.errorStream?.close() }
            conn.disconnect()
        }
    }

    private fun contentRangeMatchesOffset(header: String?, expectedStart: Long): Boolean {
        if (header.isNullOrBlank()) return false
        val normalized = header.trim()
        if (!normalized.startsWith("bytes ")) return false
        val spec = normalized.removePrefix("bytes ").trim()
        val dash = spec.indexOf('-')
        if (dash <= 0) return false
        val start = spec.substring(0, dash).toLongOrNull() ?: return false
        return start == expectedStart
    }

    fun downloadPackWithResume(
        url: String,
        entry: BasePackEntry,
        store: IMEPackStore,
        bearerToken: String? = null,
        connectTimeoutMs: Int = 3000,
        readTimeoutMs: Int = 30000,
        followRedirects: Boolean = false,
        maxAttempts: Int = 2,
        shouldContinue: () -> Boolean = { true }
    ): Boolean {
        IMEPackStore.validateAnyPackEntry(entry)
        val finalFile = store.basePackFile(entry.id)
        if (store.verifyBasePackFile(finalFile, entry)) return true

        store.baseDir.mkdirs()
        val partFile = store.basePackPartFile(entry.id)
        val buffer = ByteArray(IMEPackStore.BASE_STREAM_BUFFER_BYTES)

        repeat(maxAttempts.coerceAtLeast(1)) {
            if (!shouldContinue()) return false
            var existingLen = if (partFile.isFile) partFile.length() else 0L
            if (existingLen > entry.bytes) {
                partFile.delete()
                existingLen = 0L
            } else if (existingLen == entry.bytes) {
                if (store.verifyBasePackFile(partFile, entry)) {
                    store.commitBasePackFile(partFile, entry)
                    return true
                }
                partFile.delete()
                existingLen = 0L
            }

            val conn = openConnection(url, bearerToken, connectTimeoutMs, readTimeoutMs, followRedirects)
            var retryFromScratch = false
            try {
                if (existingLen > 0L) {
                    conn.setRequestProperty("Range", "bytes=$existingLen-")
                }
                val code = conn.responseCode
                val append: Boolean
                var total: Long
                when (code) {
                    HttpURLConnection.HTTP_PARTIAL -> {
                        if (existingLen > 0L && contentRangeMatchesOffset(conn.getHeaderField("Content-Range"), existingLen)) {
                            append = true
                            total = existingLen
                        } else {
                            partFile.delete()
                            retryFromScratch = true
                            append = false
                            total = 0L
                        }
                    }
                    HttpURLConnection.HTTP_OK -> {
                        append = false
                        total = 0L
                    }
                    416 -> {
                        if (existingLen > 0L) {
                            partFile.delete()
                            retryFromScratch = true
                        }
                        append = false
                        total = 0L
                    }
                    else -> return false
                }

                if (!retryFromScratch) {
                    var aborted = false
                    var overflowed = false
                    conn.inputStream.use { input ->
                        FileOutputStream(partFile, append).use { output ->
                            while (true) {
                                if (!shouldContinue()) {
                                    aborted = true
                                    break
                                }
                                val n = input.read(buffer)
                                if (n < 0) break
                                if (n == 0) continue
                                if (total + n > entry.bytes) {
                                    overflowed = true
                                    break
                                }
                                output.write(buffer, 0, n)
                                total += n
                            }
                            output.flush()
                            output.fd.sync()
                        }
                    }
                    if (aborted) return false
                    if (overflowed) {
                        partFile.delete()
                        return@repeat
                    }
                    if (total == entry.bytes && store.verifyBasePackFile(partFile, entry)) {
                        store.commitBasePackFile(partFile, entry)
                        return true
                    }
                    partFile.delete()
                }
            } catch (_: Exception) {
                if (!shouldContinue()) return false
                if (!retryFromScratch) return false
            } finally {
                runCatching { conn.errorStream?.close() }
                conn.disconnect()
            }
        }
        return false
    }

    data class SyncOutcome(
        val result: BasePackSyncResult,
        val coreUpdated: Boolean,
        val optionalUpdated: Boolean,
        val optionalFailed: Boolean
    )

    fun syncPacksDetailed(
        manifestResponse: ManifestResponse,
        store: IMEPackStore,
        packUrlFor: (BasePackEntry) -> String,
        bearerToken: String? = null,
        connectTimeoutMs: Int = 3000,
        readTimeoutMs: Int = 30000,
        followRedirects: Boolean = false,
        shouldContinue: () -> Boolean = { true }
    ): SyncOutcome {
        val remote = manifestResponse.manifest
        val installed = store.installedBaseManifest()
        val coreAlreadyMatches = installed != null &&
            installed.version == remote.version &&
            remote.packs.all { entry ->
                val f = store.basePackFile(entry.id)
                f.isFile && f.length() == entry.bytes
            }

        var coreUpdated = false
        if (!coreAlreadyMatches) {
            for (entry in remote.packs) {
                if (!shouldContinue()) {
                    return SyncOutcome(BasePackSyncResult.FAILED, coreUpdated = false, optionalUpdated = false, optionalFailed = false)
                }
                val ok = downloadPackWithResume(
                    url = packUrlFor(entry),
                    entry = entry,
                    store = store,
                    bearerToken = bearerToken,
                    connectTimeoutMs = connectTimeoutMs,
                    readTimeoutMs = readTimeoutMs,
                    followRedirects = followRedirects,
                    shouldContinue = shouldContinue
                )
                if (!ok) {
                    return SyncOutcome(BasePackSyncResult.FAILED, coreUpdated = false, optionalUpdated = false, optionalFailed = false)
                }
            }
            // Commit core 3 packs immediately so even if optional lm-zh.pack fails,
            // full base packs are persisted and active!
            val committedCore = runCatching {
                store.commitBaseManifest(manifestResponse.rawJson, remote)
                true
            }.getOrDefault(false)
            if (!committedCore) {
                return SyncOutcome(BasePackSyncResult.FAILED, coreUpdated = false, optionalUpdated = false, optionalFailed = false)
            }
            coreUpdated = true
        }

        var optionalUpdated = false
        var optionalFailed = false
        for (opt in remote.optionalPacks) {
            val optFile = store.basePackFile(opt.id)
            val installedOpt = installed?.optionalEntry(opt.id)
            val alreadyCurrent = installedOpt != null &&
                installedOpt.sha256 == opt.sha256 &&
                optFile.isFile &&
                optFile.length() == opt.bytes
            if (alreadyCurrent) continue
            if (!shouldContinue()) {
                optionalFailed = true
                break
            }
            val ok = downloadPackWithResume(
                url = packUrlFor(opt),
                entry = opt,
                store = store,
                bearerToken = bearerToken,
                connectTimeoutMs = connectTimeoutMs,
                readTimeoutMs = readTimeoutMs,
                followRedirects = followRedirects,
                shouldContinue = shouldContinue
            )
            if (ok) {
                optionalUpdated = true
            } else {
                optionalFailed = true
            }
        }

        if (optionalUpdated && !coreUpdated) {
            // Persist updated manifest metadata (containing optional_packs entry) after lm-zh succeeds.
            runCatching { store.commitBaseManifest(manifestResponse.rawJson, remote) }
        }

        val result = when {
            coreUpdated || optionalUpdated -> BasePackSyncResult.UPDATED
            else -> BasePackSyncResult.UP_TO_DATE
        }
        return SyncOutcome(result, coreUpdated = coreUpdated, optionalUpdated = optionalUpdated, optionalFailed = optionalFailed)
    }

    fun syncPacks(
        manifestResponse: ManifestResponse,
        store: IMEPackStore,
        packUrlFor: (BasePackEntry) -> String,
        bearerToken: String? = null,
        connectTimeoutMs: Int = 3000,
        readTimeoutMs: Int = 30000,
        followRedirects: Boolean = false,
        shouldContinue: () -> Boolean = { true }
    ): BasePackSyncResult = syncPacksDetailed(
        manifestResponse = manifestResponse,
        store = store,
        packUrlFor = packUrlFor,
        bearerToken = bearerToken,
        connectTimeoutMs = connectTimeoutMs,
        readTimeoutMs = readTimeoutMs,
        followRedirects = followRedirects,
        shouldContinue = shouldContinue
    ).result

    fun fetchUserDomainManifest(
        url: String,
        bearerToken: String? = null,
        connectTimeoutMs: Int = 3000,
        readTimeoutMs: Int = 8000
    ): UserDomainManifest {
        val conn = openConnection(url, bearerToken, connectTimeoutMs, readTimeoutMs, followRedirects = false)
        try {
            val code = conn.responseCode
            check(code == HttpURLConnection.HTTP_OK) { "User domain manifest HTTP $code" }
            val out = ByteArrayOutputStream(1024)
            conn.inputStream.use { input ->
                val buf = ByteArray(4096)
                var total = 0
                while (true) {
                    val n = input.read(buf)
                    if (n < 0) break
                    if (n == 0) continue
                    total += n
                    require(total <= IMEPackStore.BASE_MANIFEST_MAX_BYTES) { "User domain manifest too large" }
                    out.write(buf, 0, n)
                }
            }
            return IMEPackStore.parseUserDomainManifest(out.toByteArray().decodeToString(throwOnInvalidSequence = true))
        } finally {
            runCatching { conn.errorStream?.close() }
            conn.disconnect()
        }
    }

    private fun fileMatchesSha256(file: File, expectedBytes: Long, expectedSha: String): Boolean {
        if (!file.isFile || file.length() != expectedBytes) return false
        return runCatching {
            val md = MessageDigest.getInstance("SHA-256")
            val buf = ByteArray(IMEPackStore.BASE_STREAM_BUFFER_BYTES)
            file.inputStream().use { input ->
                while (true) {
                    val n = input.read(buf)
                    if (n < 0) break
                    if (n > 0) md.update(buf, 0, n)
                }
            }
            md.digest().joinToString("") { (it.toInt() and 255).toString(16).padStart(2, '0') } == expectedSha
        }.getOrDefault(false)
    }

    fun syncUserDomains(
        manifestUrl: String,
        packUrlFor: (UserDomainEntry) -> String,
        store: IMEPackStore,
        bearerToken: String? = null,
        connectTimeoutMs: Int = 3000,
        readTimeoutMs: Int = 8000,
        packReadTimeoutMs: Int = 30000
    ): BasePackSyncResult {
        val remote = runCatching {
            fetchUserDomainManifest(manifestUrl, bearerToken, connectTimeoutMs, readTimeoutMs)
        }.getOrNull() ?: return BasePackSyncResult.FAILED

        val installed = store.userDomainsManifest()
        val alreadyUpToDate = installed != null &&
            installed.revision == remote.revision &&
            remote.packs.all { entry ->
                val f = store.domainFile(entry.id)
                f.isFile && f.length() == entry.bytes
            }
        if (alreadyUpToDate) return BasePackSyncResult.UP_TO_DATE

        for (entry in remote.packs) {
            val existing = store.domainFile(entry.id)
            if (fileMatchesSha256(existing, entry.bytes, entry.sha256)) continue
            val downloaded = runCatching {
                val conn = openConnection(
                    url = packUrlFor(entry),
                    bearerToken = bearerToken,
                    connectTimeoutMs = connectTimeoutMs,
                    readTimeoutMs = packReadTimeoutMs,
                    followRedirects = false
                )
                try {
                    check(conn.responseCode == HttpURLConnection.HTTP_OK) { "User domain HTTP ${conn.responseCode}" }
                    val out = ByteArrayOutputStream(entry.bytes.toInt().coerceIn(1024, PinyinPack.DOMAIN_LIMIT))
                    conn.inputStream.use { input ->
                        val buf = ByteArray(16384)
                        var total = 0L
                        while (true) {
                            val n = input.read(buf)
                            if (n < 0) break
                            if (n == 0) continue
                            total += n
                            require(total <= entry.bytes && total <= PinyinPack.DOMAIN_LIMIT.toLong())
                            out.write(buf, 0, n)
                        }
                    }
                    val bytes = out.toByteArray()
                    store.installUserDomain(entry, bytes)
                    true
                } finally {
                    runCatching { conn.errorStream?.close() }
                    conn.disconnect()
                }
            }.getOrDefault(false)
            if (!downloaded) return BasePackSyncResult.FAILED
        }

        return runCatching {
            store.commitUserDomainManifest(remote)
            BasePackSyncResult.UPDATED
        }.getOrDefault(BasePackSyncResult.FAILED)
    }
}
