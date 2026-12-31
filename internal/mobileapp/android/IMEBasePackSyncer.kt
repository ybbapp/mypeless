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
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean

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
            val outcome = BasePackHttpClient.syncPacksDetailed(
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
            val outcome = BasePackHttpClient.syncPacksDetailed(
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
