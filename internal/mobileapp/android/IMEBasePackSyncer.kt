package dev.mygo

import android.content.Context
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.os.SystemClock
import android.system.Os
import android.util.Patterns
import java.io.File
import java.net.InetAddress
import java.security.MessageDigest
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean

/**
 * Background silent syncer for full IME base dictionary packs (`base-zh`, `base-en`, `assoc-zh`).
 *
 * Priority:
 * 1. Paired PC over LAN HTTP (`/api/compute/ime/packs/manifest`, Bearer auth).
 * 2. Cloud release fallback ONLY when no full pack is installed yet and active network is unmetered.
 */
internal object IMEBasePackSyncer {
    const val CLOUD_BASE_URL = "https://github.com/ybbapp/mypeless/releases/latest/download/"
    const val CLOUD_MANIFEST_URL = "${CLOUD_BASE_URL}ime-base-manifest.json"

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

    fun triggerSync(
        context: Context,
        allowCloudFallback: Boolean = true,
        force: Boolean = false,
        onUpdated: (() -> Unit)? = null
    ) {
        val appContext = context.applicationContext ?: context
        val now = SystemClock.elapsedRealtime()
        if (!force && lastFailureElapsedMs > 0L && (now - lastFailureElapsedMs) < FAILURE_COOLDOWN_MS) {
            return
        }
        if (!running.compareAndSet(false, true)) return
        runCatching {
            executor.execute {
                var succeeded = false
                var updated = false
                try {
                    val result = runSync(appContext, allowCloudFallback)
                    succeeded = result != BasePackSyncResult.FAILED
                    updated = result == BasePackSyncResult.UPDATED
                    if (succeeded) {
                        lastFailureElapsedMs = 0L
                    } else {
                        lastFailureElapsedMs = SystemClock.elapsedRealtime()
                    }
                } catch (_: Throwable) {
                    lastFailureElapsedMs = SystemClock.elapsedRealtime()
                } finally {
                    running.set(false)
                }
                if (updated) {
                    SharedPinyinEngine.notifyBasePacksUpdated()
                    onUpdated?.invoke()
                }
            }
        }.onFailure {
            running.set(false)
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
                var updated = false
                try {
                    val store = IMEPackStore(File(appContext.noBackupFilesDir, "ime"), Os::rename)
                    if (store.installedBaseManifest() != null) {
                        lastFailureElapsedMs = 0L
                        return@execute
                    }
                    val result = runSync(appContext, allowCloudFallback = true)
                    updated = result == BasePackSyncResult.UPDATED
                    if (result != BasePackSyncResult.FAILED) {
                        lastFailureElapsedMs = 0L
                    } else {
                        lastFailureElapsedMs = SystemClock.elapsedRealtime()
                    }
                } catch (_: Throwable) {
                    lastFailureElapsedMs = SystemClock.elapsedRealtime()
                } finally {
                    running.set(false)
                }
                if (updated) {
                    SharedPinyinEngine.notifyBasePacksUpdated()
                    onUpdated?.invoke()
                }
            }
        }.onFailure {
            running.set(false)
        }
    }

    private fun runSync(appContext: Context, allowCloudFallback: Boolean): BasePackSyncResult {
        val store = IMEPackStore(File(appContext.noBackupFilesDir, "ime"), Os::rename)
        val lanCandidates = readLanCandidates(appContext)
        for (candidate in lanCandidates) {
            val host = formatHost(candidate.ip)
            val manifestUrl = "http://$host:${candidate.port}${IMEPackStore.BASE_PACK_API_PREFIX}manifest"
            val manifestResp = runCatching {
                BasePackHttpClient.fetchManifest(
                    url = manifestUrl,
                    bearerToken = candidate.token,
                    connectTimeoutMs = LAN_CONNECT_TIMEOUT_MS,
                    readTimeoutMs = LAN_READ_TIMEOUT_MS,
                    followRedirects = false
                )
            }.getOrNull() ?: continue
            val result = BasePackHttpClient.syncPacks(
                manifestResponse = manifestResp,
                store = store,
                packUrlFor = { entry -> "http://$host:${candidate.port}${entry.path}" },
                bearerToken = candidate.token,
                connectTimeoutMs = LAN_CONNECT_TIMEOUT_MS,
                readTimeoutMs = LAN_PACK_READ_TIMEOUT_MS,
                followRedirects = false
            )
            if (result != BasePackSyncResult.FAILED) return result
        }

        if (!allowCloudFallback) return BasePackSyncResult.FAILED
        if (store.installedBaseManifest() != null) return BasePackSyncResult.UP_TO_DATE
        if (!isUnmeteredNetwork(appContext)) return BasePackSyncResult.FAILED

        val cloudManifest = runCatching {
            BasePackHttpClient.fetchManifest(
                url = CLOUD_MANIFEST_URL,
                bearerToken = null,
                connectTimeoutMs = CLOUD_CONNECT_TIMEOUT_MS,
                readTimeoutMs = CLOUD_READ_TIMEOUT_MS,
                followRedirects = true
            )
        }.getOrNull() ?: return BasePackSyncResult.FAILED

        return BasePackHttpClient.syncPacks(
            manifestResponse = cloudManifest,
            store = store,
            packUrlFor = { entry -> "$CLOUD_BASE_URL${entry.file}" },
            bearerToken = null,
            connectTimeoutMs = CLOUD_CONNECT_TIMEOUT_MS,
            readTimeoutMs = CLOUD_PACK_READ_TIMEOUT_MS,
            followRedirects = true,
            shouldContinue = { isUnmeteredNetwork(appContext) }
        )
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
