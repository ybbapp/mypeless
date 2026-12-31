package dev.mygo

import android.content.Context
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.os.SystemClock
import android.system.Os
import android.util.Patterns
import java.io.File
import java.net.InetAddress
import java.net.SocketTimeoutException
import java.security.MessageDigest
import java.util.concurrent.Callable
import java.util.concurrent.ExecutorCompletionService
import java.util.concurrent.ExecutorService
import java.util.concurrent.Executors
import java.util.concurrent.Future
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger

/**
 * Pure-JVM bounded concurrent downloader (`concurrency = 4`) for full base packs
 * (`base-zh`, `base-en`, `assoc-zh`) + optional `lm-zh.pack`.
 *
 * Safety invariants:
 * - Streams each pack into its own `<id>.pack.part` with 64 KiB SHA-256 + magic check + `Range` resume.
 * - Atomic `fsync` + `rename` per pack via [IMEPackStore.commitBasePackFile].
 * - Any required core pack failure immediately cancels sibling downloads and never commits `manifest.json`.
 * - Optional pack (`lm-zh`) failures are isolated & non-fatal so core 3 packs still commit cleanly.
 * - `manifest.json` is committed strictly LAST after all futures complete.
 */
internal object ParallelBasePackSyncer {
    const val MAX_CONCURRENT_DOWNLOADS = 4

    private val threadCounter = AtomicInteger(1)
    private val downloadPool: ExecutorService = Executors.newFixedThreadPool(MAX_CONCURRENT_DOWNLOADS) { runnable ->
        Thread(runnable, "ime-base-pack-dl-${threadCounter.getAndIncrement()}").apply {
            isDaemon = true
            priority = Thread.MIN_PRIORITY
        }
    }

    private data class PackJob(val entry: BasePackEntry, val isOptional: Boolean)
    private data class PackOutcome(val entry: BasePackEntry, val isOptional: Boolean, val ok: Boolean)

    fun syncPacksParallel(
        manifestResponse: BasePackHttpClient.ManifestResponse,
        store: IMEPackStore,
        packUrlFor: (BasePackEntry) -> String,
        bearerToken: String? = null,
        connectTimeoutMs: Int = 3000,
        readTimeoutMs: Int = 30000,
        followRedirects: Boolean = false,
        shouldContinue: () -> Boolean = { true },
        executor: ExecutorService = downloadPool
    ): BasePackHttpClient.SyncOutcome {
        val remote = manifestResponse.manifest
        val installed = store.installedBaseManifest()
        val coreAlreadyMatches = installed != null &&
            installed.version == remote.version &&
            remote.packs.all { entry ->
                val f = store.basePackFile(entry.id)
                f.isFile && f.length() == entry.bytes
            }

        val jobs = ArrayList<PackJob>(remote.packs.size + remote.optionalPacks.size)
        if (!coreAlreadyMatches) {
            for (entry in remote.packs) {
                jobs.add(PackJob(entry, isOptional = false))
            }
        }
        for (opt in remote.optionalPacks) {
            val optFile = store.basePackFile(opt.id)
            val installedOpt = installed?.optionalEntry(opt.id)
            val alreadyCurrent = installedOpt != null &&
                installedOpt.sha256 == opt.sha256 &&
                optFile.isFile &&
                optFile.length() == opt.bytes
            if (!alreadyCurrent) {
                jobs.add(PackJob(opt, isOptional = true))
            }
        }

        if (jobs.isEmpty()) {
            return BasePackHttpClient.SyncOutcome(
                result = BasePackSyncResult.UP_TO_DATE,
                coreUpdated = false,
                optionalUpdated = false,
                optionalFailed = false
            )
        }

        if (!shouldContinue()) {
            return BasePackHttpClient.SyncOutcome(
                result = if (coreAlreadyMatches) BasePackSyncResult.UP_TO_DATE else BasePackSyncResult.FAILED,
                coreUpdated = false,
                optionalUpdated = false,
                optionalFailed = coreAlreadyMatches && jobs.any { it.isOptional }
            )
        }

        store.baseDir.mkdirs()

        val waveCancelled = AtomicBoolean(false)
        val effectiveShouldContinue: () -> Boolean = {
            !waveCancelled.get() && !Thread.currentThread().isInterrupted && shouldContinue()
        }

        val completion = ExecutorCompletionService<PackOutcome>(executor)
        val futures = ArrayList<Future<PackOutcome>>(jobs.size)
        var nextIndex = 0
        val maxConcurrent = minOf(MAX_CONCURRENT_DOWNLOADS, jobs.size)

        fun submitNext() {
            if (nextIndex >= jobs.size || waveCancelled.get()) return
            val job = jobs[nextIndex++]
            val future = completion.submit(Callable {
                if (!effectiveShouldContinue()) {
                    return@Callable PackOutcome(job.entry, job.isOptional, ok = false)
                }
                val ok = runCatching {
                    BasePackHttpClient.downloadPackWithResume(
                        url = packUrlFor(job.entry),
                        entry = job.entry,
                        store = store,
                        bearerToken = bearerToken,
                        connectTimeoutMs = connectTimeoutMs,
                        readTimeoutMs = readTimeoutMs,
                        followRedirects = followRedirects,
                        shouldContinue = effectiveShouldContinue
                    )
                }.getOrDefault(false)
                if (!job.isOptional && !ok) {
                    // Required core pack failed: immediately signal siblings to abort.
                    waveCancelled.set(true)
                }
                PackOutcome(job.entry, job.isOptional, ok = ok)
            })
            futures.add(future)
        }

        repeat(maxConcurrent) { submitNext() }

        var completed = 0
        var coreFailed = false
        var optionalUpdated = false
        var optionalFailed = false

        while (completed < futures.size) {
            val outcome = try {
                completion.take().get()
            } catch (_: Throwable) {
                waveCancelled.set(true)
                coreFailed = !coreAlreadyMatches
                futures.forEach { it.cancel(true) }
                break
            }
            completed++
            if (!outcome.isOptional) {
                if (!outcome.ok) {
                    coreFailed = true
                    waveCancelled.set(true)
                    futures.forEach { it.cancel(true) }
                    break
                }
                submitNext()
            } else {
                if (outcome.ok) {
                    optionalUpdated = true
                } else {
                    optionalFailed = true
                }
                submitNext()
            }
        }

        if (coreFailed) {
            return BasePackHttpClient.SyncOutcome(
                result = BasePackSyncResult.FAILED,
                coreUpdated = false,
                optionalUpdated = false,
                optionalFailed = optionalFailed
            )
        }

        val coreUpdated = !coreAlreadyMatches
        // Commit manifest.json strictly LAST, only after all required packs succeeded and all futures finished.
        if (coreUpdated || optionalUpdated) {
            val committed = runCatching {
                store.commitBaseManifest(manifestResponse.rawJson, remote)
                true
            }.getOrDefault(false)
            if (!committed) {
                return BasePackHttpClient.SyncOutcome(
                    result = BasePackSyncResult.FAILED,
                    coreUpdated = false,
                    optionalUpdated = false,
                    optionalFailed = optionalFailed
                )
            }
        }

        val result = when {
            coreUpdated || optionalUpdated -> BasePackSyncResult.UPDATED
            else -> BasePackSyncResult.UP_TO_DATE
        }
        return BasePackHttpClient.SyncOutcome(
            result = result,
            coreUpdated = coreUpdated,
            optionalUpdated = optionalUpdated,
            optionalFailed = optionalFailed
        )
    }
}

/**
 * Background silent syncer for full IME base dictionary packs (`base-zh`, `base-en`, `assoc-zh`),
 * optional `lm-zh.pack` (`MLM1`), and LAN user-imported domain packs (`user-*.pack`).
 *
 * Priority:
 * 1. Paired PC over LAN HTTP (`/api/compute/ime/packs/manifest` + `/api/compute/ime/domains/manifest`, Bearer auth).
 * 2. Cloud release fallback ONLY when no full pack is installed yet OR `lm-zh.pack` is missing,
 *    and active network is unmetered:
 *    - Primary: `https://github.com/ybbapp/mypeless/releases/download/ime-packs-latest/`
 *    - Fallback: `https://github.com/ybbapp/mypeless/releases/latest/download/`
 */
internal object IMEBasePackSyncer {
    const val CLOUD_PRIMARY_BASE_URL = "https://github.com/ybbapp/mypeless/releases/download/ime-packs-latest/"
    const val CLOUD_FALLBACK_BASE_URL = "https://github.com/ybbapp/mypeless/releases/latest/download/"
    const val CLOUD_BASE_URL = CLOUD_PRIMARY_BASE_URL
    const val CLOUD_MANIFEST_URL = "${CLOUD_PRIMARY_BASE_URL}ime-base-manifest.json"
    const val CLOUD_FALLBACK_MANIFEST_URL = "${CLOUD_FALLBACK_BASE_URL}ime-base-manifest.json"

    private const val FAILURE_COOLDOWN_MS = 5L * 60L * 1000L
    private const val LAN_CONNECT_TIMEOUT_MS = 3000
    private const val LAN_READ_TIMEOUT_MS = 8000
    private const val LAN_PACK_READ_TIMEOUT_MS = 30000
    private const val CLOUD_CONNECT_TIMEOUT_MS = 8000
    private const val CLOUD_READ_TIMEOUT_MS = 8000
    private const val CLOUD_PACK_READ_TIMEOUT_MS = 30000

    private val running = AtomicBoolean(false)
    @Volatile private var lastFailureElapsedMs: Long = 0L

    private val executor = Executors.newSingleThreadExecutor { runnable ->
        Thread(runnable, "ime-base-pack-sync").apply {
            isDaemon = true
            priority = Thread.MIN_PRIORITY
        }
    }

    private data class LanCandidate(
        val hostId: String,
        val ip: String,
        val port: Int,
        val token: String,
        val active: Boolean,
        val sameSubnet: Boolean
    )

    fun isRunning(): Boolean = running.get()

    fun triggerSync(
        context: Context,
        allowCloudFallback: Boolean = true,
        force: Boolean = false,
        onUpdated: (() -> Unit)? = null,
        onComplete: ((BasePackSyncResult) -> Unit)? = null
    ) {
        val appContext = context.applicationContext ?: context
        val now = SystemClock.elapsedRealtime()
        if (force) {
            lastFailureElapsedMs = 0L
        } else if (lastFailureElapsedMs > 0L && (now - lastFailureElapsedMs) < FAILURE_COOLDOWN_MS) {
            onComplete?.invoke(BasePackSyncResult.FAILED)
            return
        }
        if (!running.compareAndSet(false, true)) {
            onComplete?.invoke(BasePackSyncResult.UP_TO_DATE)
            return
        }
        runCatching {
            executor.execute {
                var result = BasePackSyncResult.FAILED
                try {
                    result = runSync(appContext, allowCloudFallback)
                    if (result != BasePackSyncResult.FAILED) {
                        lastFailureElapsedMs = 0L
                    } else {
                        lastFailureElapsedMs = SystemClock.elapsedRealtime()
                    }
                } catch (_: Throwable) {
                    lastFailureElapsedMs = SystemClock.elapsedRealtime()
                    result = BasePackSyncResult.FAILED
                } finally {
                    running.set(false)
                }
                if (result == BasePackSyncResult.UPDATED) {
                    SharedPinyinEngine.notifyBasePacksUpdated()
                    onUpdated?.invoke()
                }
                onComplete?.invoke(result)
            }
        }.onFailure {
            running.set(false)
            onComplete?.invoke(BasePackSyncResult.FAILED)
        }
    }

    fun triggerSyncIfMissing(
        context: Context,
        onUpdated: (() -> Unit)? = null
    ) {
        val appContext = context.applicationContext ?: context
        val now = SystemClock.elapsedRealtime()
        if (lastFailureElapsedMs > 0L && (now - lastFailureElapsedMs) < FAILURE_COOLDOWN_MS) {
            return
        }
        if (!running.compareAndSet(false, true)) return
        runCatching {
            executor.execute {
                var result = BasePackSyncResult.UP_TO_DATE
                try {
                    val store = IMEPackStore(File(appContext.noBackupFilesDir, "ime"), Os::rename)
                    if (store.installedBaseManifest() != null && store.isLmInstalled()) {
                        lastFailureElapsedMs = 0L
                        return@execute
                    }
                    result = runSync(appContext, allowCloudFallback = true)
                    if (result != BasePackSyncResult.FAILED) {
                        lastFailureElapsedMs = 0L
                    } else {
                        lastFailureElapsedMs = SystemClock.elapsedRealtime()
                    }
                } catch (_: Throwable) {
                    lastFailureElapsedMs = SystemClock.elapsedRealtime()
                    result = BasePackSyncResult.FAILED
                } finally {
                    running.set(false)
                }
                if (result == BasePackSyncResult.UPDATED) {
                    SharedPinyinEngine.notifyBasePacksUpdated()
                    onUpdated?.invoke()
                }
            }
        }.onFailure {
            running.set(false)
        }
    }

    /**
     * Synchronously syncs LAN user-imported domain packs (`user-*.pack`) from the best reachable
     * paired desktop host. Returns [BasePackSyncResult.UPDATED] if packs changed (and invalidates
     * [SharedPinyinEngine] immediately).
     */
    fun syncUserDomainsNow(context: Context): BasePackSyncResult {
        val appContext = context.applicationContext ?: context
        val store = IMEPackStore(File(appContext.noBackupFilesDir, "ime"), Os::rename)
        val lanCandidates = readLanCandidates(appContext)
        for (candidate in lanCandidates) {
            val host = formatHost(candidate.ip)
            val manifestUrl = "http://$host:${candidate.port}${IMEPackStore.USER_DOMAIN_API_PREFIX}manifest"
            val res = BasePackHttpClient.syncUserDomains(
                manifestUrl = manifestUrl,
                packUrlFor = { entry -> "http://$host:${candidate.port}${entry.path}" },
                store = store,
                bearerToken = candidate.token,
                connectTimeoutMs = LAN_CONNECT_TIMEOUT_MS,
                readTimeoutMs = LAN_READ_TIMEOUT_MS,
                packReadTimeoutMs = LAN_PACK_READ_TIMEOUT_MS
            )
            if (res != BasePackSyncResult.FAILED) {
                if (res == BasePackSyncResult.UPDATED) {
                    SharedPinyinEngine.notifyBasePacksUpdated()
                }
                return res
            }
        }
        return BasePackSyncResult.FAILED
    }

    private fun runSync(appContext: Context, allowCloudFallback: Boolean): BasePackSyncResult {
        val store = IMEPackStore(File(appContext.noBackupFilesDir, "ime"), Os::rename)
        val prevMeta = store.readSyncMeta()
        val lanCandidates = readLanCandidates(appContext)
        var lanErrorCode = "offline"
        var domainsUpdated = false

        for (candidate in lanCandidates) {
            val host = formatHost(candidate.ip)
            val manifestUrl = "http://$host:${candidate.port}${IMEPackStore.BASE_PACK_API_PREFIX}manifest"
            val manifestAttempt = runCatching {
                BasePackHttpClient.fetchManifest(
                    url = manifestUrl,
                    bearerToken = candidate.token,
                    connectTimeoutMs = LAN_CONNECT_TIMEOUT_MS,
                    readTimeoutMs = LAN_READ_TIMEOUT_MS,
                    followRedirects = false
                )
            }
            val manifestResp = manifestAttempt.getOrNull()
            if (manifestResp == null) {
                val err = manifestAttempt.exceptionOrNull()
                if (err is SocketTimeoutException) {
                    lanErrorCode = "timeout"
                } else if (err?.message?.contains("HTTP 503") == true) {
                    lanErrorCode = "server_unavailable"
                }
                continue
            }
            val outcome = ParallelBasePackSyncer.syncPacksParallel(
                manifestResponse = manifestResp,
                store = store,
                packUrlFor = { entry -> "http://$host:${candidate.port}${entry.path}" },
                bearerToken = candidate.token,
                connectTimeoutMs = LAN_CONNECT_TIMEOUT_MS,
                readTimeoutMs = LAN_PACK_READ_TIMEOUT_MS,
                followRedirects = false
            )
            // Also sync LAN user-imported domain packs from this reachable host.
            val domainRes = BasePackHttpClient.syncUserDomains(
                manifestUrl = "http://$host:${candidate.port}${IMEPackStore.USER_DOMAIN_API_PREFIX}manifest",
                packUrlFor = { entry -> "http://$host:${candidate.port}${entry.path}" },
                store = store,
                bearerToken = candidate.token,
                connectTimeoutMs = LAN_CONNECT_TIMEOUT_MS,
                readTimeoutMs = LAN_READ_TIMEOUT_MS,
                packReadTimeoutMs = LAN_PACK_READ_TIMEOUT_MS
            )
            if (domainRes == BasePackSyncResult.UPDATED) {
                domainsUpdated = true
            }
            if (outcome.result != BasePackSyncResult.FAILED) {
                runCatching {
                    store.writeSyncMeta(
                        DictSyncMeta(
                            lastSyncAt = System.currentTimeMillis(),
                            lastSyncSource = "lan",
                            lastError = ""
                        )
                    )
                }
                return if (outcome.result == BasePackSyncResult.UPDATED || domainsUpdated) {
                    BasePackSyncResult.UPDATED
                } else {
                    BasePackSyncResult.UP_TO_DATE
                }
            }
            lanErrorCode = "verify_failed"
        }

        val hasFullCore = store.installedBaseManifest() != null
        val hasLm = store.isLmInstalled()

        if (!allowCloudFallback) {
            recordFailureMeta(store, prevMeta, if (hasFullCore) "" else lanErrorCode)
            return if (domainsUpdated) BasePackSyncResult.UPDATED else BasePackSyncResult.FAILED
        }
        if (hasFullCore && hasLm) {
            // Already have full base + lm-zh locally; LAN offline is silent UP_TO_DATE.
            if (prevMeta.lastError.isNotEmpty()) {
                runCatching { store.writeSyncMeta(prevMeta.copy(lastError = "")) }
            }
            return if (domainsUpdated) BasePackSyncResult.UPDATED else BasePackSyncResult.UP_TO_DATE
        }
        if (!isUnmeteredNetwork(appContext)) {
            recordFailureMeta(store, prevMeta, "metered")
            return if (domainsUpdated) BasePackSyncResult.UPDATED else BasePackSyncResult.FAILED
        }

        val cloudEndpoints = listOf(
            CLOUD_PRIMARY_BASE_URL to CLOUD_MANIFEST_URL,
            CLOUD_FALLBACK_BASE_URL to CLOUD_FALLBACK_MANIFEST_URL
        )
        var cloudErrorCode = "offline"
        for ((baseUrl, manifestUrl) in cloudEndpoints) {
            val manifestAttempt = runCatching {
                BasePackHttpClient.fetchManifest(
                    url = manifestUrl,
                    bearerToken = null,
                    connectTimeoutMs = CLOUD_CONNECT_TIMEOUT_MS,
                    readTimeoutMs = CLOUD_READ_TIMEOUT_MS,
                    followRedirects = true
                )
            }
            val cloudManifest = manifestAttempt.getOrNull()
            if (cloudManifest == null) {
                if (manifestAttempt.exceptionOrNull() is SocketTimeoutException) {
                    cloudErrorCode = "timeout"
                }
                continue
            }
            val outcome = ParallelBasePackSyncer.syncPacksParallel(
                manifestResponse = cloudManifest,
                store = store,
                packUrlFor = { entry -> "$baseUrl${entry.file}" },
                bearerToken = null,
                connectTimeoutMs = CLOUD_CONNECT_TIMEOUT_MS,
                readTimeoutMs = CLOUD_PACK_READ_TIMEOUT_MS,
                followRedirects = true,
                shouldContinue = { isUnmeteredNetwork(appContext) }
            )
            if (outcome.result != BasePackSyncResult.FAILED) {
                runCatching {
                    store.writeSyncMeta(
                        DictSyncMeta(
                            lastSyncAt = System.currentTimeMillis(),
                            lastSyncSource = "cloud",
                            lastError = ""
                        )
                    )
                }
                return if (outcome.result == BasePackSyncResult.UPDATED || domainsUpdated) {
                    BasePackSyncResult.UPDATED
                } else {
                    BasePackSyncResult.UP_TO_DATE
                }
            }
            cloudErrorCode = if (!isUnmeteredNetwork(appContext)) "metered" else "failed"
        }

        recordFailureMeta(store, prevMeta, if (hasFullCore) "" else cloudErrorCode)
        return if (domainsUpdated) BasePackSyncResult.UPDATED else BasePackSyncResult.FAILED
    }

    private fun recordFailureMeta(store: IMEPackStore, prev: DictSyncMeta, errorCode: String) {
        runCatching {
            store.writeSyncMeta(prev.copy(lastError = errorCode))
        }
    }

    private fun readLanCandidates(context: Context): List<LanCandidate> {
        val raw = readIMEConfig(context) ?: return emptyList()
        val activeHostId = raw.optString("activeHostID").lowercase()
        val entries = mutableListOf(raw)
        raw.optJSONArray("hosts")?.let { hosts ->
            for (index in 0 until hosts.length()) {
                hosts.optJSONObject(index)?.let(entries::add)
            }
        }
        val candidates = ArrayList<LanCandidate>()
        for (host in entries) {
            val device = host.optString("deviceID").ifBlank { raw.optString("deviceID") }
            val room = host.optString("roomCode").ifBlank { host.optString("room") }
            val token = host.optString("computeToken").ifBlank {
                if (room.isBlank()) "" else sha256("mypeless-compute-v1:$room")
            }
            val port = host.optInt("computePort", 19421)
            if (device.isBlank() || token.isBlank() || port !in 1..65535) continue
            val hostId = sha256(token).lowercase()
            val ips = linkedSetOf<String>()
            val primary = host.optString("ip")
            if (primary.isNotBlank()) ips.add(primary)
            host.optJSONArray("ips")?.let { list ->
                for (index in 0 until list.length()) {
                    val value = list.optString(index)
                    if (value.isNotBlank()) ips.add(value)
                }
            }
            for (ip in ips) {
                if (!isNumericIP(ip)) continue
                candidates.add(
                    LanCandidate(
                        hostId = hostId,
                        ip = ip,
                        port = port,
                        token = token,
                        active = activeHostId.isNotEmpty() && hostId == activeHostId,
                        sameSubnet = isSameSubnetLAN(ip)
                    )
                )
            }
        }
        return candidates
            .distinctBy { "${it.hostId}:${it.ip}:${it.port}" }
            .sortedWith(
                compareBy<LanCandidate>(
                    { if (it.active) 0 else 1 },
                    { if (it.sameSubnet) 0 else 1 }
                )
            )
    }

    private fun isUnmeteredNetwork(context: Context): Boolean {
        val cm = context.getSystemService(Context.CONNECTIVITY_SERVICE) as? ConnectivityManager ?: return false
        val network = cm.activeNetwork ?: return false
        val caps = cm.getNetworkCapabilities(network) ?: return false
        if (!caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)) return false
        return !cm.isActiveNetworkMetered && caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_METERED)
    }

    @Suppress("DEPRECATION")
    private fun isNumericIP(ip: String): Boolean {
        if (':' in ip && ip.matches(Regex("[a-fA-F0-9:.]+"))) {
            return runCatching { InetAddress.getByName(ip) }.isSuccess
        }
        return Patterns.IP_ADDRESS.matcher(ip).matches()
    }

    private fun formatHost(ip: String): String =
        if (':' in ip && !ip.startsWith("[")) "[$ip]" else ip

    private fun sha256(value: String): String =
        MessageDigest.getInstance("SHA-256")
            .digest(value.toByteArray(Charsets.UTF_8))
            .joinToString("") { (it.toInt() and 255).toString(16).padStart(2, '0') }
}
