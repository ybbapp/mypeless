package dev.mygo

import java.io.File
import java.io.InputStream
import java.nio.file.Files
import java.util.UUID
import org.json.JSONObject

private fun id() = UUID.randomUUID().toString()

private fun rejects(code: String? = null, block: () -> Unit) {
    val failure = runCatching(block).exceptionOrNull()
    check(failure != null && (code == null || (failure as? ShareError)?.code == code)) { "Expected $code, got $failure" }
}

private class SizedStream(var remaining: Int) : InputStream() {
    override fun read(): Int = error("Expected block reads")
    override fun read(buffer: ByteArray, off: Int, len: Int): Int {
        check(off == 0 && len in 1..65536)
        if (remaining == 0) return -1
        val count = minOf(remaining, len)
        remaining -= count
        return count
    }
}

private fun sized(size: Int) = ShareSource("same.txt", "text/plain") { SizedStream(size) }

fun main() {
    val cache = Files.createTempDirectory("share-test").toFile()
    try {
        runCases(cache)
        println("ShareInbox v1 OK")
    } finally {
        cache.deleteRecursively()
    }
}

private fun runCases(cache: File) {
    var clock = 1700000000000L
    val root = File(cache, "shared-incoming")
    fun open() = ShareInbox(cache, { clock })
    val inbox = open()
    fun batches() = inbox.consumePendingShare().getJSONArray("batches")
    fun stage(text: String) = inbox.stage(id(), text, emptyList()).getJSONObject("batch")
    fun files(sources: List<ShareSource>) = inbox.stage(id(), null, sources).getJSONObject("batch")
    fun finish(batch: JSONObject) = inbox.finishPendingShare(batch.getString("batchId"), "sent")
    check(batches().length() == 0)
    val valid = id()
    for (bad in listOf("../$valid", "/tmp", valid.uppercase(), valid.replaceRange(14, 15, "3"), valid.replaceRange(19, 20, "0"))) {
        rejects("invalid") { inbox.stage(bad, "ok", emptyList()) }
        rejects("invalid") { inbox.markShareAttempt(bad) }
        rejects("invalid") { inbox.finishPendingShare(bad, "sent") }
    }
    rejects("invalid") { inbox.finishPendingShare(valid, "other") }
    rejects("empty") { files(emptyList()) }
    rejects("mixed_content") { inbox.stage(valid, "text", listOf(sized(1))) }
    for (bad in listOf("", " \t\r\n", "a\u0000", "\ud800", "😃".repeat(16384) + "a")) rejects { stage(bad) }
    for (text in listOf("https://example.org", "\t文\r\n", "a".repeat(65535), "😃".repeat(16384), "\u0001".repeat(65536))) {
        val batch = stage(text)
        check(batch.length() == 4 && batch.getInt("version") == 1 && batch.getLong("createdAtMs") == clock)
        check(batches().getJSONObject(0).getString("text") == text)
        finish(batch)
        finish(batch)
    }
    val ids = List(3) { stage("queued").getString("batchId") }
    check(List(3) { batches().getJSONObject(it).getString("batchId") } == ids.sorted())
    rejects("too_many") { stage("four") }
    inbox.markShareAttempt(ids.first())
    inbox.markShareAttempt(ids.first())
    check(open().consumePendingShare().getJSONArray("attemptedIds").getString(0) == ids.first())
    clock += 86400000
    check(batches().length() == 1)
    check(open().consumePendingShare().getJSONArray("batches").length() == 0)
    inbox.finishPendingShare(ids.first(), "expired")
    val partial = File(root, ".partial-" + id())
    check(partial.mkdir() && partial.setLastModified(clock))
    val trash = File(root, ".trash-" + id())
    check(trash.mkdir())
    clock += 3599999
    batches()
    check(partial.exists() && !trash.exists())
    clock++
    batches()
    check(!partial.exists())

    val max = 26214400
    rejects("empty") { files(listOf(sized(1), sized(0))) }
    val over = SizedStream(max + 50)
    rejects("too_large") { files(listOf(ShareSource("", "") { over })) }
    check(over.remaining == 49)
    val full = List(4) { sized(max) }
    rejects("too_large") { files(full + sized(1)) }
    check(root.listFiles()!!.isEmpty())
    val first = files(full)
    val second = files(full)
    rejects("too_large") { files(listOf(sized(1))) }
    check(batches().length() == 2)
    finish(first)
    finish(second)
    rejects("too_many") { files(List(10) { sized(1) }) }
    val nine = files(List(9) { sized(1) })
    for (i in 1..9) {
        val item = nine.getJSONArray("files").getJSONObject(i - 1)
        check(item.getString("path") == "0$i.bin" && item.getLong("size") == 1L)
    }
    finish(nine)
    fun source(name: String, mime: String, bytes: String) = ShareSource(name, mime) { bytes.byteInputStream() }
    val names = files(listOf(
        source("../a\\b\u202e\u0001.png", "image/png", "fake"),
        source("..", "", "abc"), source("😃".repeat(90) + ".exe", "image/gif", "GIF89a"),
        source("fake.jpg", "text/plain", "GIF89a")
    ))
    val items = batches().getJSONObject(0).getJSONArray("files")
    check(items.getJSONObject(0).getString("name") == "b.bin")
    check(items.getJSONObject(1).getString("name") == "attachment-02.bin")
    val image = items.getJSONObject(2)
    check(image.getBoolean("isImage") && image.getString("name").toByteArray().size == 180)
    check(image.getString("name").endsWith(".gif"))
    check(!items.getJSONObject(3).getBoolean("isImage") && items.getJSONObject(3).getString("name") == "fake.bin")
    finish(names)

    fun corrupt(change: (File, JSONObject) -> Unit) {
        val batch = files(listOf(sized(1), sized(1)))
        val dir = File(root, batch.getString("batchId"))
        change(dir, batch)
        check(batches().length() == 0 && !dir.exists())
    }
    for ((key, value) in listOf("version" to 2, "batchId" to id(), "createdAtMs" to 0, "text" to "mixed", "other" to 1)) {
        corrupt { dir, batch -> File(dir, "manifest.json").writeText(batch.put(key, value).toString()) }
    }
    for ((key, value) in listOf("path" to "../01.bin", "path" to "02.bin", "name" to "..", "mime" to "x",
            "size" to 2, "isImage" to true, "other" to 0)) {
        corrupt { dir, batch ->
            batch.getJSONArray("files").getJSONObject(0).put(key, value)
            File(dir, "manifest.json").writeText(batch.toString())
        }
    }
    for (bad in listOf("{", "x".repeat(524289))) corrupt { dir, _ -> File(dir, "manifest.json").writeText(bad) }
    val outside = File(cache, "private").apply { writeText("x") }
    for (symbolic in listOf(true, false)) corrupt { dir, _ ->
        val path = File(dir, "01.bin").toPath()
        Files.delete(path)
        if (symbolic) Files.createSymbolicLink(path, outside.toPath()) else Files.createLink(path, outside.toPath())
    }
    check(outside.readText() == "x")
}
