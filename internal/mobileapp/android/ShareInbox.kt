package dev.mygo

import java.io.File
import java.io.InputStream
import java.nio.file.Files
import java.nio.file.LinkOption.NOFOLLOW_LINKS
import org.json.JSONArray
import org.json.JSONObject

internal class ShareError(val code: String) : Exception(code)
internal class ShareSource(val name: String, val mime: String, val open: () -> InputStream)

private const val ITEM_LIMIT = 26214400L
private const val BATCH_LIMIT = 104857600L
private const val HOUR = 3600000L
private val batchId = Regex("[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}")
private val mediaType = Regex("[a-z0-9!#$&^_.+-]+/[a-z0-9!#$&^_.+-]+")
private val unsafeChars = Regex("[\\p{Cc}\\p{Cf}]")
private val imageExtensions = mapOf("image/jpeg" to "jpg", "image/png" to "png", "image/gif" to "gif", "image/webp" to "webp")

private fun ensure(condition: Boolean, code: String = "invalid") {
    if (!condition) throw ShareError(code)
}

private fun String.byteCount(): Int = encodeToByteArray(throwOnInvalidSequence = true).size

private fun validateText(text: String) {
    ensure(text.isNotBlank(), "empty")
    ensure('\u0000' !in text)
    ensure(text.length <= 65536 && text.byteCount() <= 65536, "too_large")
}

private fun sniff(header: ByteArray): String? {
    val magic = header.toString(Charsets.ISO_8859_1)
    return when {
        magic.startsWith("\u00ff\u00d8\u00ff") -> "image/jpeg"
        magic.startsWith("\u0089PNG\r\n\u001a\n") -> "image/png"
        magic.startsWith("GIF87a") || magic.startsWith("GIF89a") -> "image/gif"
        magic.startsWith("RIFF") && magic.startsWith("WEBP", 8) -> "image/webp"
        else -> null
    }
}

private fun fileMetadata(index: Int, rawName: String, hint: String, header: ByteArray, size: Long): JSONObject {
    val clean = rawName.substringAfterLast('/').substringAfterLast('\\').replace(unsafeChars, "")
        .trim { it == '.' || it.isWhitespace() }
    val originalExt = clean.substringAfterLast('.', "").lowercase()
    val declared = hint.substringBefore(';').trim().lowercase()
    val detected = sniff(header)
    val image = detected != null && (declared == detected || declared == "image/*")
    val conflict = !image && (detected != null || declared.startsWith("image/") ||
        originalExt in setOf("jpg", "jpeg", "png", "webp", "gif", "bmp", "heif", "heic", "avif", "tiff", "tif", "svg"))
    val mime = when {
        image -> requireNotNull(detected)
        conflict || declared.length > 127 || !mediaType.matches(declared) -> "application/octet-stream"
        else -> declared
    }
    val ext = imageExtensions[mime] ?: when {
        conflict -> "bin"
        originalExt in setOf("exe", "bat", "cmd", "com", "scr", "lnk", "desktop", "command", "sh", "app", "js") -> "bin"
        originalExt.matches(Regex("[a-z0-9]{1,16}")) -> originalExt
        else -> "bin"
    }
    val stem = clean.substringBeforeLast('.').ifBlank { "attachment-0$index" }
    var end = minOf(180, stem.length)
    while (end > 0 && (stem[end - 1].isHighSurrogate() || stem.substring(0, end).byteCount() + ext.length + 1 > 180)) end--
    val name = stem.substring(0, end).trimEnd { it == '.' || it.isWhitespace() } + ".$ext"
    return JSONObject().put("path", "0$index.bin").put("name", name)
        .put("mime", mime).put("size", size).put("isImage", image)
}

// Called only on the process share executor. Never resolve paths supplied by a manifest.
internal class ShareInbox(
    cacheDir: File,
    private val now: () -> Long = System::currentTimeMillis,
    private val singleLink: (File) -> Boolean = { Files.getAttribute(it.toPath(), "unix:nlink", NOFOLLOW_LINKS) == 1 },
    private val report: (String, String) -> Unit = { _, _ -> }
) {
    private val root = File(cacheDir, "shared-incoming")
    private val sending = mutableSetOf<String>()

    private fun prepare() {
        root.mkdirs()
        ensure(Files.isDirectory(root.toPath(), NOFOLLOW_LINKS), "no_space")
    }

    private fun regular(file: File) = Files.isRegularFile(file.toPath(), NOFOLLOW_LINKS) && singleLink(file)

    private fun atomicWrite(dir: File, name: String, data: String) {
        val tmp = File.createTempFile("tmp", null, dir)
        try {
            tmp.outputStream().use {
                it.write(data.toByteArray())
                it.fd.sync()
            }
            ensure(tmp.renameTo(File(dir, name)), "no_space")
        } finally {
            tmp.delete()
        }
    }

    private fun copy(source: ShareSource, dir: File, index: Int, remaining: Long): JSONObject {
        val limit = minOf(ITEM_LIMIT, remaining)
        val buffer = ByteArray(65536)
        val header = ByteArray(12)
        var total = 0L
        source.open().use { input ->
            File(dir, "0$index.bin").outputStream().use { output ->
                while (true) {
                    val count = input.read(buffer, 0, minOf(buffer.size.toLong(), limit - total + 1).toInt())
                    if (count == -1) break
                    ensure(count > 0, "unreadable")
                    ensure(total + count <= limit, "too_large")
                    if (total < header.size) buffer.copyInto(header, total.toInt(), 0, minOf(count, header.size - total.toInt()))
                    output.write(buffer, 0, count)
                    total += count
                }
            }
        }
        ensure(total > 0, "empty")
        return fileMetadata(index, source.name, source.mime, header, total)
    }

    private data class Pending(val batch: JSONObject, val bytes: Long, val attempted: Boolean) {
        val id = batch.getString("batchId")
        val time = batch.getLong("createdAtMs")
    }

    private fun read(dir: File): Pending {
        ensure(Files.isDirectory(dir.toPath(), NOFOLLOW_LINKS))
        val manifest = File(dir, "manifest.json")
        val length = manifest.length()
        ensure(regular(manifest) && length in 1..524288L)
        val bytes = ByteArray(length.toInt())
        java.io.DataInputStream(manifest.inputStream()).use {
            it.readFully(bytes)
            ensure(it.read() == -1)
        }
        val raw = bytes.decodeToString(throwOnInvalidSequence = true)
        val batch = JSONObject(raw)
        // Only accept the exact encoding produced locally (also rejects duplicate keys and trailing input).
        ensure(batch.toString() == raw && batch.length() == 4 && batch.get("version") == 1)
        ensure(batch.get("batchId") == dir.name && batchId.matches(dir.name))
        val time = batch.get("createdAtMs")
        ensure((time is Long || time is Int) && batch.getLong("createdAtMs") > 0)
        var total = 0L
        if (batch.has("text")) {
            val text = batch.get("text") as String
            validateText(text)
            total = text.byteCount().toLong()
        } else {
            val files = batch.getJSONArray("files")
            ensure(files.length() in 1..9)
            for (i in 1..files.length()) {
                val item = files.getJSONObject(i - 1)
                val file = File(dir, "0$i.bin")
                ensure(regular(file) && file.length() in 1..ITEM_LIMIT)
                val header = ByteArray(minOf(file.length(), 12).toInt())
                java.io.DataInputStream(file.inputStream()).use { it.readFully(header) }
                val expected = fileMetadata(i, item.get("name") as String, item.get("mime") as String, header, file.length())
                ensure(expected.toString() == item.toString())
                total += file.length()
                ensure(total <= BATCH_LIMIT)
            }
        }
        val marker = File(dir, "attempted")
        val attempted = Files.exists(marker.toPath(), NOFOLLOW_LINKS)
        ensure(!attempted || regular(marker))
        return Pending(batch, total, attempted)
    }

    private fun purge(file: File) {
        if (Files.isDirectory(file.toPath(), NOFOLLOW_LINKS)) file.listFiles()?.forEach(::purge)
        Files.deleteIfExists(file.toPath())
    }

    private fun discard(id: String) {
        ensure(batchId.matches(id))
        val dir = File(root, id)
        val trash = File(root, ".trash-$id")
        purge(trash)
        if (Files.exists(dir.toPath(), NOFOLLOW_LINKS)) {
            ensure(dir.renameTo(trash), "unreadable")
            purge(trash)
        }
    }

    private fun scan(): List<Pending> {
        prepare()
        val pending = mutableListOf<Pending>()
        for (dir in root.listFiles() ?: throw ShareError("unreadable")) {
            val id = dir.name
            if (!batchId.matches(id)) {
                if (batchId.matches(id.removePrefix(".trash-")) ||
                    (batchId.matches(id.removePrefix(".partial-")) && now() - dir.lastModified() >= HOUR)) purge(dir)
                continue
            }
            val entry = try { read(dir) } catch (_: Exception) { null }
            if (entry != null && (id in sending || now() - entry.time < 24 * HOUR)) {
                pending.add(entry)
            } else if (id !in sending) {
                discard(id)
                report(id, if (entry == null) "invalid" else "expired")
            }
        }
        return pending.sortedWith(compareBy({ it.time }, { it.id }))
    }

    fun consumePendingShare(): JSONObject {
        val entries = scan()
        return JSONObject().put("root", root.absolutePath).put("batches", JSONArray(entries.map { it.batch }))
            .put("attemptedIds", JSONArray(entries.filter { it.attempted }.map { it.id }))
    }

    fun stage(id: String, text: String?, sources: List<ShareSource>): JSONObject {
        ensure(batchId.matches(id))
        ensure(text == null || sources.isEmpty(), "mixed_content")
        ensure(text != null || sources.isNotEmpty(), "empty")
        ensure(sources.size <= 9, "too_many")
        text?.let(::validateText)
        val entries = scan()
        ensure(entries.size < 3, "too_many")
        val available = 2 * BATCH_LIMIT - entries.sumOf { it.bytes }
        val dir = File(root, ".partial-$id")
        val target = File(root, id)
        ensure(!Files.exists(target.toPath(), NOFOLLOW_LINKS))
        ensure(dir.mkdir(), "no_space")
        try {
            val created = now()
            ensure(created > 0)
            val batch = JSONObject().put("version", 1).put("batchId", id).put("createdAtMs", created)
            if (text != null) {
                ensure(text.byteCount() <= available, "too_large")
                batch.put("text", text)
            } else {
                val files = JSONArray()
                var remaining = minOf(available, BATCH_LIMIT)
                sources.forEachIndexed { index, source ->
                    val item = copy(source, dir, index + 1, remaining)
                    remaining -= item.getLong("size")
                    files.put(item)
                }
                batch.put("files", files)
            }
            atomicWrite(dir, "manifest.json", batch.toString())
            ensure(dir.renameTo(target), "no_space")
            return JSONObject().put("root", root.absolutePath).put("batch", batch)
        } finally {
            purge(dir)
        }
    }

    fun markShareAttempt(id: String) {
        ensure(batchId.matches(id))
        prepare()
        val dir = File(root, id)
        read(dir)
        atomicWrite(dir, "attempted", id)
        sending.add(id)
    }

    fun finishPendingShare(id: String, outcome: String) {
        ensure(batchId.matches(id) && outcome in setOf("sent", "cancelled", "failed", "expired"))
        prepare()
        sending.remove(id)
        discard(id)
        scan()
    }
}
