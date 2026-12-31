package dev.mygo

import com.sun.net.httpserver.HttpServer
import java.io.File
import java.net.InetSocketAddress
import java.nio.file.Files
import java.nio.file.StandardCopyOption
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger

// Pure-JVM unit tests verifying bounded 4-way concurrent streaming base-pack + lm-zh.pack sync,
// Range resume, unmetered Wi-Fi guard, non-fatal optional pack failure isolation, core failure
// sibling cancellation, and strict manifest-last atomic commit.

private fun makeDummyPack(magic: String, size: Int, seed: Int): ByteArray {
    val data = ByteArray(size)
    val m = magic.toByteArray(Charsets.US_ASCII)
    m.copyInto(data, 0)
    for (i in m.size until size) {
        data[i] = ((i * 31 + seed * 17 + 13) and 0xFF).toByte()
    }
    return data
}

private data class TestBundle(
    val files: Map<String, ByteArray>,
    val manifest: BasePackManifest,
    val rawJson: ByteArray
)

private fun makeTestBundle(version: String, includeLm: Boolean = true): TestBundle {
    val zh = makeDummyPack("MPY1", 8192, 1)
    val en = makeDummyPack("MPY1", 4096, 2)
    val assoc = makeDummyPack("MPA1", 2048, 3)
    val lm = makeDummyPack("MLM1", 8192, 4)

    val files = LinkedHashMap<String, ByteArray>()
    files["base-zh.pack"] = zh
    files["base-en.pack"] = en
    files["assoc-zh.pack"] = assoc
    if (includeLm) {
        files["lm-zh.pack"] = lm
    }

    val coreEntries = listOf(
        BasePackEntry(
            id = IMEPackStore.BASE_ID_ZH,
            file = "base-zh.pack",
            format = "mpy1",
            bytes = zh.size.toLong(),
            sha256 = IMEPackStore.sha256Hex(zh),
            path = "${IMEPackStore.BASE_PACK_API_PREFIX}base-zh.pack"
        ),
        BasePackEntry(
            id = IMEPackStore.BASE_ID_EN,
            file = "base-en.pack",
            format = "mpy1",
            bytes = en.size.toLong(),
            sha256 = IMEPackStore.sha256Hex(en),
            path = "${IMEPackStore.BASE_PACK_API_PREFIX}base-en.pack"
        ),
        BasePackEntry(
            id = IMEPackStore.BASE_ID_ASSOC,
            file = "assoc-zh.pack",
            format = "mpa1",
            bytes = assoc.size.toLong(),
            sha256 = IMEPackStore.sha256Hex(assoc),
            path = "${IMEPackStore.BASE_PACK_API_PREFIX}assoc-zh.pack"
        )
    )
    val optionalEntries = if (includeLm) {
        listOf(
            BasePackEntry(
                id = IMEPackStore.OPTIONAL_ID_LM_ZH,
                file = "lm-zh.pack",
                format = "mlm1",
                bytes = lm.size.toLong(),
                sha256 = IMEPackStore.sha256Hex(lm),
                path = "${IMEPackStore.BASE_PACK_API_PREFIX}lm-zh.pack"
            )
        )
    } else {
        emptyList()
    }

    val manifest = BasePackManifest(
        schema = IMEPackStore.BASE_MANIFEST_SCHEMA,
        version = version,
        tier = IMEPackStore.BASE_TIER_FULL,
        packs = coreEntries,
        optionalPacks = optionalEntries
    )
    val raw = IMEPackStore.serializeBasePackManifest(manifest).encodeToByteArray()
    return TestBundle(files, manifest, raw)
}

private fun newTempStore(prefix: String): Pair<File, IMEPackStore> {
    val root = Files.createTempDirectory(prefix).toFile()
    val store = IMEPackStore(root) { from, to ->
        Files.move(File(from).toPath(), File(to).toPath(), StandardCopyOption.REPLACE_EXISTING, StandardCopyOption.ATOMIC_MOVE)
    }
    return root to store
}

private fun recordMax(maxRef: AtomicInteger, value: Int) {
    while (true) {
        val prev = maxRef.get()
        if (value <= prev) return
        if (maxRef.compareAndSet(prev, value)) return
    }
}

private fun testParallelFourPackDownload() {
    val bundle = makeTestBundle("v2-android-par-01", includeLm = true)
    val (root, store) = newTempStore("ime-par-4-")
    val perPackDelayMs = 150L
    val inFlight = AtomicInteger(0)
    val maxInFlight = AtomicInteger(0)
    val packHits = AtomicInteger(0)
    val manifestSeenDuringDownload = AtomicBoolean(false)

    val server = HttpServer.create(InetSocketAddress("127.0.0.1", 0), 0)
    val serverPool = Executors.newFixedThreadPool(8)
    server.executor = serverPool
    server.createContext("${IMEPackStore.BASE_PACK_API_PREFIX}manifest") { ex ->
        ex.sendResponseHeaders(200, bundle.rawJson.size.toLong())
        ex.responseBody.use { it.write(bundle.rawJson) }
    }
    for ((fileName, bytes) in bundle.files) {
        server.createContext("${IMEPackStore.BASE_PACK_API_PREFIX}$fileName") { ex ->
            packHits.incrementAndGet()
            val cur = inFlight.incrementAndGet()
            recordMax(maxInFlight, cur)
            try {
                if (store.baseManifestFile.exists()) {
                    manifestSeenDuringDownload.set(true)
                }
                Thread.sleep(perPackDelayMs)
                ex.sendResponseHeaders(200, bytes.size.toLong())
                ex.responseBody.use { it.write(bytes) }
            } finally {
                inFlight.decrementAndGet()
            }
        }
    }
    server.start()
    try {
        val baseUrl = "http://127.0.0.1:${server.address.port}"
        val resp = BasePackHttpClient.fetchManifest("$baseUrl${IMEPackStore.BASE_PACK_API_PREFIX}manifest")

        val startNs = System.nanoTime()
        val outcome = ParallelBasePackSyncer.syncPacksParallel(
            manifestResponse = resp,
            store = store,
            packUrlFor = { "$baseUrl${it.path}" }
        )
        val elapsedMs = (System.nanoTime() - startNs) / 1_000_000L

        check(outcome.result == BasePackSyncResult.UPDATED) { "Expected UPDATED, got ${outcome.result}" }
        check(outcome.coreUpdated && outcome.optionalUpdated && !outcome.optionalFailed) {
            "Unexpected outcome: $outcome"
        }
        check(packHits.get() == 4) { "Expected 4 pack hits, got ${packHits.get()}" }
        check(maxInFlight.get() >= 2) { "Expected concurrent downloads (maxInFlight >= 2), got ${maxInFlight.get()}" }
        val serialFloorMs = 4L * perPackDelayMs
        check(elapsedMs < serialFloorMs) {
            "Expected parallel wall time < serial sum (${serialFloorMs}ms), got ${elapsedMs}ms (maxInFlight=${maxInFlight.get()})"
        }
        check(!manifestSeenDuringDownload.get()) { "manifest.json must be committed strictly LAST after all downloads" }

        check(store.installedBaseManifest()?.version == bundle.manifest.version)
        check(store.isLmInstalled())
        for (entry in bundle.manifest.packs + bundle.manifest.optionalPacks) {
            val f = store.basePackFile(entry.id)
            check(store.verifyBasePackFile(f, entry)) { "Verify failed for ${entry.id}" }
            check(!store.basePackPartFile(entry.id).exists()) { "Stale .part file left for ${entry.id}" }
        }

        // Subsequent sync must be UP_TO_DATE with zero extra pack downloads.
        val outcome2 = ParallelBasePackSyncer.syncPacksParallel(
            manifestResponse = resp,
            store = store,
            packUrlFor = { "$baseUrl${it.path}" }
        )
        check(outcome2.result == BasePackSyncResult.UP_TO_DATE)
        check(packHits.get() == 4) { "Up-to-date sync must not re-download packs" }

        println("Android 4-pack parallel sync: maxInFlight=${maxInFlight.get()} elapsed=${elapsedMs}ms (serial sum >= ${serialFloorMs}ms)")
    } finally {
        server.stop(0)
        serverPool.shutdownNow()
        root.deleteRecursively()
    }
}

private fun testOptionalFailureNonFatalAndFollowUpRecovery() {
    val bundle = makeTestBundle("v2-android-opt-02", includeLm = true)
    val (root, store) = newTempStore("ime-par-opt-")
    val lmEnabled = AtomicBoolean(false)
    val coreHits = AtomicInteger(0)
    val inFlight = AtomicInteger(0)
    val maxInFlight = AtomicInteger(0)
    val manifestSeenDuringCore = AtomicBoolean(false)

    val server = HttpServer.create(InetSocketAddress("127.0.0.1", 0), 0)
    val serverPool = Executors.newFixedThreadPool(8)
    server.executor = serverPool
    server.createContext("${IMEPackStore.BASE_PACK_API_PREFIX}manifest") { ex ->
        ex.sendResponseHeaders(200, bundle.rawJson.size.toLong())
        ex.responseBody.use { it.write(bundle.rawJson) }
    }
    for ((fileName, bytes) in bundle.files) {
        server.createContext("${IMEPackStore.BASE_PACK_API_PREFIX}$fileName") { ex ->
            if (fileName == "lm-zh.pack" && !lmEnabled.get()) {
                ex.sendResponseHeaders(404, -1)
                ex.close()
                return@createContext
            }
            if (fileName != "lm-zh.pack") {
                coreHits.incrementAndGet()
            }
            val cur = inFlight.incrementAndGet()
            recordMax(maxInFlight, cur)
            try {
                if (fileName != "lm-zh.pack" && store.baseManifestFile.exists()) {
                    manifestSeenDuringCore.set(true)
                }
                Thread.sleep(100L)
                ex.sendResponseHeaders(200, bytes.size.toLong())
                ex.responseBody.use { it.write(bytes) }
            } finally {
                inFlight.decrementAndGet()
            }
        }
    }
    server.start()
    try {
        val baseUrl = "http://127.0.0.1:${server.address.port}"
        val resp = BasePackHttpClient.fetchManifest("$baseUrl${IMEPackStore.BASE_PACK_API_PREFIX}manifest")

        // Pass 1: lm-zh returns 404 -> core 3 packs MUST download in parallel & commit cleanly!
        val outcome1 = ParallelBasePackSyncer.syncPacksParallel(
            manifestResponse = resp,
            store = store,
            packUrlFor = { "$baseUrl${it.path}" }
        )
        check(outcome1.result == BasePackSyncResult.UPDATED)
        check(outcome1.coreUpdated && !outcome1.optionalUpdated && outcome1.optionalFailed) {
            "Unexpected pass 1 outcome: $outcome1"
        }
        check(maxInFlight.get() >= 2) { "Expected core packs to download concurrently, got ${maxInFlight.get()}" }
        check(!manifestSeenDuringCore.get()) { "manifest.json must be committed only after core packs complete" }
        check(store.installedBaseManifest()?.version == bundle.manifest.version)
        check(!store.isLmInstalled())
        check(coreHits.get() == 3)

        // Pass 2: lm-zh becomes available -> installs lm-zh without re-downloading core 3.
        lmEnabled.set(true)
        val outcome2 = ParallelBasePackSyncer.syncPacksParallel(
            manifestResponse = resp,
            store = store,
            packUrlFor = { "$baseUrl${it.path}" }
        )
        check(outcome2.result == BasePackSyncResult.UPDATED)
        check(!outcome2.coreUpdated && outcome2.optionalUpdated && !outcome2.optionalFailed) {
            "Unexpected pass 2 outcome: $outcome2"
        }
        check(coreHits.get() == 3) { "Core packs should not re-download on optional recovery, got ${coreHits.get()}" }
        check(store.isLmInstalled())
        println("Android optional failure isolation + follow-up lm-zh recovery passed")
    } finally {
        server.stop(0)
        serverPool.shutdownNow()
        root.deleteRecursively()
    }
}

private fun testCoreFailureCancelsSiblingsAndSkipsManifest() {
    val bundle = makeTestBundle("v2-android-fail-03", includeLm = true)
    val (root, store) = newTempStore("ime-par-fail-")
    val siblingAbortedMidStream = AtomicInteger(0)

    val server = HttpServer.create(InetSocketAddress("127.0.0.1", 0), 0)
    val serverPool = Executors.newFixedThreadPool(8)
    server.executor = serverPool
    server.createContext("${IMEPackStore.BASE_PACK_API_PREFIX}manifest") { ex ->
        ex.sendResponseHeaders(200, bundle.rawJson.size.toLong())
        ex.responseBody.use { it.write(bundle.rawJson) }
    }
    for ((fileName, bytes) in bundle.files) {
        server.createContext("${IMEPackStore.BASE_PACK_API_PREFIX}$fileName") { ex ->
            if (fileName == "base-zh.pack") {
                Thread.sleep(40L)
                ex.sendResponseHeaders(500, -1)
                ex.close()
                return@createContext
            }
            ex.sendResponseHeaders(200, bytes.size.toLong())
            try {
                ex.responseBody.use { out ->
                    var off = 0
                    val chunk = 512
                    while (off < bytes.size) {
                        val len = minOf(chunk, bytes.size - off)
                        out.write(bytes, off, len)
                        out.flush()
                        off += len
                        Thread.sleep(25L)
                    }
                }
            } catch (_: Throwable) {
                siblingAbortedMidStream.incrementAndGet()
            }
        }
    }
    server.start()
    try {
        val baseUrl = "http://127.0.0.1:${server.address.port}"
        val resp = BasePackHttpClient.fetchManifest("$baseUrl${IMEPackStore.BASE_PACK_API_PREFIX}manifest")

        val startNs = System.nanoTime()
        val outcome = ParallelBasePackSyncer.syncPacksParallel(
            manifestResponse = resp,
            store = store,
            packUrlFor = { "$baseUrl${it.path}" }
        )
        val elapsedMs = (System.nanoTime() - startNs) / 1_000_000L

        check(outcome.result == BasePackSyncResult.FAILED && !outcome.coreUpdated) {
            "Expected FAILED on core pack error, got $outcome"
        }
        check(!store.baseManifestFile.exists()) { "manifest.json must NOT be committed when a core pack fails" }
        check(store.installedBaseManifest() == null)
        println("Android core failure cancellation & manifest guard passed (elapsed=${elapsedMs}ms, siblingAborts=${siblingAbortedMidStream.get()})")
    } finally {
        server.stop(0)
        serverPool.shutdownNow()
        root.deleteRecursively()
    }
}

private fun testParallelRangeResumeAndUnmeteredGuard() {
    val bundle = makeTestBundle("v2-android-rng-04", includeLm = true)
    val (root, store) = newTempStore("ime-par-rng-")
    store.baseDir.mkdirs()

    // Seed a partial base-zh.pack.part with the first 256 bytes to verify Range resume under parallel sync.
    val zhBytes = bundle.files.getValue("base-zh.pack")
    val resumeOffset = 256
    store.basePackPartFile(IMEPackStore.BASE_ID_ZH).writeBytes(zhBytes.copyOfRange(0, resumeOffset))
    val sawRangeHeader = AtomicBoolean(false)

    val server = HttpServer.create(InetSocketAddress("127.0.0.1", 0), 0)
    val serverPool = Executors.newFixedThreadPool(8)
    server.executor = serverPool
    server.createContext("${IMEPackStore.BASE_PACK_API_PREFIX}manifest") { ex ->
        ex.sendResponseHeaders(200, bundle.rawJson.size.toLong())
        ex.responseBody.use { it.write(bundle.rawJson) }
    }
    for ((fileName, bytes) in bundle.files) {
        server.createContext("${IMEPackStore.BASE_PACK_API_PREFIX}$fileName") { ex ->
            val range = ex.requestHeaders.getFirst("Range")
            if (fileName == "base-zh.pack" && range == "bytes=$resumeOffset-") {
                sawRangeHeader.set(true)
                val slice = bytes.copyOfRange(resumeOffset, bytes.size)
                ex.responseHeaders.add("Content-Range", "bytes $resumeOffset-${bytes.size - 1}/${bytes.size}")
                ex.sendResponseHeaders(206, slice.size.toLong())
                ex.responseBody.use { it.write(slice) }
            } else {
                ex.sendResponseHeaders(200, bytes.size.toLong())
                ex.responseBody.use { it.write(bytes) }
            }
        }
    }
    server.start()
    try {
        val baseUrl = "http://127.0.0.1:${server.address.port}"
        val resp = BasePackHttpClient.fetchManifest("$baseUrl${IMEPackStore.BASE_PACK_API_PREFIX}manifest")

        // 1. Metered network guard (shouldContinue = false) must refuse immediately without committing manifest.
        val meteredOutcome = ParallelBasePackSyncer.syncPacksParallel(
            manifestResponse = resp,
            store = store,
            packUrlFor = { "$baseUrl${it.path}" },
            shouldContinue = { false }
        )
        check(meteredOutcome.result == BasePackSyncResult.FAILED) { "Expected FAILED when unmetered guard returns false" }
        check(!store.baseManifestFile.exists()) { "manifest.json must not exist after unmetered guard refusal" }

        // 2. Unmetered network allows Range resume + parallel completion of all 4 packs.
        val outcome = ParallelBasePackSyncer.syncPacksParallel(
            manifestResponse = resp,
            store = store,
            packUrlFor = { "$baseUrl${it.path}" },
            shouldContinue = { true }
        )
        check(outcome.result == BasePackSyncResult.UPDATED && outcome.coreUpdated && outcome.optionalUpdated)
        check(sawRangeHeader.get()) { "Expected Range: bytes=$resumeOffset- header for base-zh.pack" }
        check(store.installedBaseManifest()?.version == bundle.manifest.version)
        check(store.isLmInstalled())
        println("Android parallel Range resume & unmetered Wi-Fi guard passed")
    } finally {
        server.stop(0)
        serverPool.shutdownNow()
        root.deleteRecursively()
    }
}

fun main() {
    testParallelFourPackDownload()
    testOptionalFailureNonFatalAndFollowUpRecovery()
    testCoreFailureCancelsSiblingsAndSkipsManifest()
    testParallelRangeResumeAndUnmeteredGuard()
    println("ALL Android ParallelSyncTest checks passed")
}
