package dev.mygo

import android.content.Context
import android.net.Uri
import android.util.Patterns
import org.json.JSONArray
import org.json.JSONObject
import java.net.HttpURLConnection
import java.net.Inet4Address
import java.net.InetAddress
import java.net.NetworkInterface
import java.net.Proxy
import java.net.URL
import java.security.MessageDigest
import java.util.Base64
import java.util.UUID
import javax.crypto.Mac
import javax.crypto.spec.SecretKeySpec
import kotlin.concurrent.thread

internal object PolishStyle {
    const val NATURAL = ""
    const val CONCISE = "concise"
    const val STRUCTURED = "structured"
    const val RICH = "rich"

    val VALID_STYLES = setOf(NATURAL, CONCISE, STRUCTURED, RICH)

    fun normalize(style: String): String =
        if (style in VALID_STYLES) style else NATURAL

    fun applyToPayload(payload: JSONObject, polishStyle: String): JSONObject {
        val normalized = normalize(polishStyle)
        if (normalized.isNotEmpty()) {
            payload.put("polishStyle", normalized)
        }
        return payload
    }
}

internal class ComputeCancelHandle {
    @Volatile
    var cancelled: Boolean = false
        private set

    @Volatile
    private var activeConnection: HttpURLConnection? = null

    fun attach(connection: HttpURLConnection) {
        activeConnection = connection
        if (cancelled) {
            runCatching { connection.disconnect() }
        }
    }

    fun detach(connection: HttpURLConnection) {
        if (activeConnection === connection) {
            activeConnection = null
        }
    }

    fun cancel() {
        cancelled = true
        val conn = activeConnection
        activeConnection = null
        if (conn != null) {
            thread(isDaemon = true, name = "mypeless-http-cancel") {
                runCatching { conn.disconnect() }
            }
        }
    }
}

internal fun readIMEConfig(context: Context): JSONObject? {
    val raw = context.getSharedPreferences("mypeless_ime_config", Context.MODE_PRIVATE)
        .getString("config", null) ?: return null
    return runCatching { JSONObject(raw) }.getOrNull()
}

private fun digest(value: String) = MessageDigest.getInstance("SHA-256")
    .digest(value.toByteArray()).joinToString("") { "%02x".format(it) }

@Suppress("DEPRECATION")
private fun numericIP(ip: String): Boolean {
    if (':' in ip && ip.matches(Regex("[a-fA-F0-9:.]+"))) {
        return runCatching { InetAddress.getByName(ip) }.isSuccess
    }
    return Patterns.IP_ADDRESS.matcher(ip).matches()
}

internal fun computeRoutes(config: JSONObject): List<ComputeRoute> {
    val entries = mutableListOf(config)
    config.optJSONArray("hosts")?.let { hosts ->
        for (index in 0 until hosts.length()) hosts.optJSONObject(index)?.let(entries::add)
    }
    return entries.flatMap { host ->
        val device = host.optString("deviceID").ifBlank { config.optString("deviceID") }
        val room = host.optString("roomCode").ifBlank { host.optString("room") }
        val token = host.optString("computeToken").ifBlank {
            if (room.isBlank()) "" else digest("mypeless-compute-v1:$room")
        }
        val port = host.optInt("computePort", 19421)
        if (device.isBlank() || token.isBlank() || port !in 1..65535) return@flatMap emptyList()
        val ips = mutableSetOf(host.optString("ip"))
        host.optJSONArray("ips")?.let { list ->
            for (index in 0 until list.length()) ips.add(list.optString(index))
        }
        ips.filter(::numericIP)
            .map { ComputeRoute(host.optString("hostName").ifBlank { it }, it, port, token, device) }
    }.distinctBy { it.id to it.ip }
}

internal data class IMEConfigSnapshot(
    val raw: JSONObject,
    val activeHostID: String,
    val selectionMode: String,
    val revision: Int,
    val lastVerifiedIP: String,
    val routes: List<ComputeRoute>
)

internal fun readIMEConfigSnapshot(context: Context): IMEConfigSnapshot? {
    val raw = readIMEConfig(context) ?: return null
    val activeID = raw.optString("activeHostID").lowercase()
    val mode = raw.optString("selectionMode").ifBlank { "followHost" }
    val rev = raw.optInt("revision", -1)
    val verified = raw.optString("lastVerifiedIP")
    return IMEConfigSnapshot(
        raw = raw,
        activeHostID = activeID,
        selectionMode = mode,
        revision = rev,
        lastVerifiedIP = verified,
        routes = computeRoutes(raw)
    )
}

internal fun isSameSubnetLAN(ip: String): Boolean {
    val target = runCatching { InetAddress.getByName(ip) }.getOrNull() as? Inet4Address ?: return false
    val targetBytes = target.address
    return runCatching {
        val interfaces = NetworkInterface.getNetworkInterfaces() ?: return@runCatching false
        while (interfaces.hasMoreElements()) {
            val iface = interfaces.nextElement()
            val name = iface.name.orEmpty().lowercase()
            if (!iface.isUp || iface.isLoopback) continue
            if (name.startsWith("tun") || name.startsWith("wg") || name.startsWith("ppp") || name.startsWith("rmnet")) continue
            for (ia in iface.interfaceAddresses) {
                val local = ia.address as? Inet4Address ?: continue
                val prefix = ia.networkPrefixLength.toInt().coerceIn(0, 32)
                if (prefix == 0) continue
                val localBytes = local.address
                var remaining = prefix
                var match = true
                for (i in 0..3) {
                    if (remaining <= 0) break
                    val mask = if (remaining >= 8) 0xFF else ((0xFF shl (8 - remaining)) and 0xFF)
                    if ((targetBytes[i].toInt() and mask) != (localBytes[i].toInt() and mask)) {
                        match = false
                        break
                    }
                    remaining -= 8
                }
                if (match) return@runCatching true
            }
        }
        false
    }.getOrDefault(false)
}

internal fun rankComputeRoutes(
    online: List<ComputeRoute>,
    pinnedID: String,
    activeHostID: String
): List<ComputeRoute> {
    val pin = pinnedID.lowercase()
    val active = activeHostID.lowercase()
    return online.sortedWith(
        compareBy<ComputeRoute>(
            { if (pin.isNotEmpty() && it.id.lowercase() == pin) 0 else 1 },
            { if (active.isNotEmpty() && it.id.lowercase() == active) 0 else 1 },
            { if (it.sameSubnet) 0 else 1 },
            { it.latency }
        )
    )
}

internal class ComputeRoute(val name: String, val ip: String, private val port: Int,
                            private val token: String, private val device: String) {
    val id = digest(token)
    var latency = 0L
        private set
    @Volatile var sameSubnet = false
        private set
    @Volatile var aiConfigured = false
        private set
    @Volatile var caps: Set<String> = emptySet()
        private set
    @Volatile private var verifiedOnce = false

    val aiPredictSupported: Boolean
        get() = "ime_predict" in caps

    private fun open(path: String, timeout: Int, connectTimeoutMs: Int = 1500): HttpURLConnection {
        val url = URL("http", ip, port, "/api/compute/$path")
        return (url.openConnection(Proxy.NO_PROXY) as HttpURLConnection).apply {
            instanceFollowRedirects = false
            useCaches = false
            connectTimeout = connectTimeoutMs
            readTimeout = timeout
        }
    }

    private fun verify() {
        val nonce = UUID.randomUUID().toString()
        val mac = Mac.getInstance("HmacSHA256")
        mac.init(SecretKeySpec(token.toByteArray(), mac.algorithm))
        val expected = Base64.getEncoder().encodeToString(mac.doFinal("mypeless-route:$nonce".toByteArray()))
        val probe = open("route", 1500)
        var keepAlive = false
        try {
            probe.setRequestProperty("X-Mypeless-Nonce", nonce)
            val code = probe.responseCode
            val proof = probe.getHeaderField("X-Mypeless-Proof")
            check(code == 204 && proof == expected)
            runCatching { probe.inputStream?.close() }
            verifiedOnce = true
            keepAlive = true
        } finally {
            if (!keepAlive) {
                runCatching { probe.errorStream?.close() }
                probe.disconnect()
            }
        }
    }

    fun discover() {
        val start = System.nanoTime()
        val ping = requestJson("ping", timeout = 2000)
        latency = (System.nanoTime() - start) / 1_000_000
        sameSubnet = isSameSubnetLAN(ip)
        aiConfigured = ping.optBoolean("aiConfigured", false)
        val parsedCaps = HashSet<String>()
        ping.optJSONArray("caps")?.let { arr ->
            for (i in 0 until arr.length()) {
                val cap = arr.optString(i)
                if (cap.isNotEmpty()) parsedCaps.add(cap)
            }
        }
        caps = parsedCaps
    }

    /**
     * Direct LAN `POST /api/compute/ime/predict` with Keep-Alive reuse and 1400ms timeout.
     * Returns the top AI sentence candidate text, or `null` on HTTP 204 / cancel / error.
     */
    fun predictIMECandidate(
        rawPinyin: String,
        selectedPrefix: String = "",
        topLocal: List<String> = emptyList(),
        contextBefore: String = "",
        cancelHandle: ComputeCancelHandle? = null,
        timeoutMs: Int = AIPredictPolicy.REQUEST_TIMEOUT_MS
    ): String? {
        if (!aiPredictSupported || cancelHandle?.cancelled == true) return null
        if (!verifiedOnce) {
            verify()
        }
        if (cancelHandle?.cancelled == true) return null
        val payload = JSONObject()
            .put("rawPinyin", rawPinyin)
            .put("hostId", id)
        if (selectedPrefix.isNotEmpty()) {
            payload.put("selectedPrefix", selectedPrefix)
        }
        if (topLocal.isNotEmpty()) {
            val arr = JSONArray()
            topLocal.take(3).forEach { arr.put(it) }
            payload.put("topLocal", arr)
        }
        if (contextBefore.isNotEmpty()) {
            payload.put("contextBefore", contextBefore)
        }
        val body = payload.toString().toByteArray(Charsets.UTF_8)
        val http = open("ime/predict", timeout = timeoutMs, connectTimeoutMs = minOf(800, timeoutMs))
        cancelHandle?.attach(http)
        var keepAlive = false
        try {
            http.requestMethod = "POST"
            http.doOutput = true
            http.setFixedLengthStreamingMode(body.size)
            http.setRequestProperty("Authorization", "Bearer $token")
            http.setRequestProperty("X-Mypeless-Device-ID", device)
            http.setRequestProperty("Content-Type", "application/json")
            http.outputStream.use { it.write(body) }
            val code = http.responseCode
            if (code == HttpURLConnection.HTTP_NO_CONTENT) {
                runCatching { http.inputStream?.close() }
                keepAlive = cancelHandle?.cancelled != true
                return null
            }
            if (code != HttpURLConnection.HTTP_OK) return null
            val rawResp = http.inputStream.bufferedReader().use { it.readText() }
            keepAlive = cancelHandle?.cancelled != true
            if (cancelHandle?.cancelled == true || rawResp.isBlank()) return null
            val obj = JSONObject(rawResp)
            if (!obj.optBoolean("ok", false)) return null
            val candidates = obj.optJSONArray("candidates") ?: return null
            for (i in 0 until candidates.length()) {
                val text = candidates.optJSONObject(i)?.optString("text")?.trim().orEmpty()
                if (text.isNotEmpty()) return text
            }
            return null
        } finally {
            cancelHandle?.detach(http)
            if (!keepAlive || cancelHandle?.cancelled == true) {
                runCatching { http.errorStream?.close() }
                http.disconnect()
            }
        }
    }

    fun shared(action: String, session: String = ""): JSONObject {
        val query = "action=$action&sessionId=" + Uri.encode(session)
        val timeout = when (action) {
            "stop" -> 90000
            "preview" -> 6000
            else -> 3000
        }
        return requestJson("shared-dictate?$query", ByteArray(0), timeout)
    }

    fun sharedStop(
        session: String,
        cancelHandle: ComputeCancelHandle? = null,
        onEvent: (VoiceStreamEvent) -> Unit
    ): VoiceFinalResult {
        val query = "action=stop&sessionId=" + Uri.encode(session)
        return requestStream("shared-dictate?$query", ByteArray(0), 90000, cancelHandle, onEvent)
    }

    fun dictatePreview(audio: ByteArray, app: String, phone: String): String {
        val query = "format=preview-pcm16&preview=1&scene=auto&appName=" + Uri.encode(app) + "&deviceName=" + Uri.encode(phone)
        val json = requestJson("dictate?$query", audio, 6000)
        return json.optString("text").ifBlank { json.optString("finalText") }
    }

    fun dictateStream(
        audio: ByteArray,
        app: String,
        phone: String,
        cancelHandle: ComputeCancelHandle? = null,
        onEvent: (VoiceStreamEvent) -> Unit
    ): VoiceFinalResult {
        val query = "format=pcm16&scene=auto&appName=" + Uri.encode(app) + "&deviceName=" + Uri.encode(phone)
        return requestStream("dictate?$query", audio, 90000, cancelHandle, onEvent)
    }

    fun polishStream(
        text: String,
        app: String,
        phone: String,
        cancelHandle: ComputeCancelHandle? = null,
        onEvent: (VoiceStreamEvent) -> Unit,
        polishStyle: String = ""
    ): VoiceFinalResult {
        val payload = JSONObject()
            .put("text", text)
            .put("scene", "auto")
            .put("appName", app)
            .put("deviceName", phone)
        PolishStyle.applyToPayload(payload, polishStyle)
        val body = payload.toString().toByteArray()
        return requestStream("polish", body, 90000, cancelHandle, onEvent)
    }

    private fun requestJson(path: String, body: ByteArray? = null, timeout: Int): JSONObject {
        verify()
        val http = open(path, timeout)
        var keepAlive = false
        try {
            http.setRequestProperty("Authorization", "Bearer $token")
            http.setRequestProperty("X-Mypeless-Device-ID", device)
            if (body != null) {
                http.requestMethod = "POST"
                http.doOutput = true
                http.setFixedLengthStreamingMode(body.size)
                val type = if (path == "polish") "application/json" else "application/octet-stream"
                http.setRequestProperty("Content-Type", type)
                http.outputStream.use { it.write(body) }
            }
            check(http.responseCode == 200)
            http.inputStream.bufferedReader().use { reader ->
                while (true) {
                    val line = reader.readLine() ?: error("Incomplete response")
                    if (line.isBlank()) continue
                    val event = JSONObject(line)
                    if (event.has("delta") || event.has("phase")) continue
                    check(event.getBoolean("ok"))
                    // Close inputStream normally without disconnect() so JVM/OkHttp reuses Keep-Alive socket.
                    keepAlive = true
                    return event
                }
            }
        } finally {
            if (!keepAlive) {
                runCatching { http.errorStream?.close() }
                http.disconnect()
            }
        }
    }

    private fun requestStream(
        path: String,
        body: ByteArray? = null,
        timeout: Int,
        cancelHandle: ComputeCancelHandle? = null,
        onEvent: (VoiceStreamEvent) -> Unit
    ): VoiceFinalResult {
        check(cancelHandle?.cancelled != true) { "Cancelled" }
        verify()
        check(cancelHandle?.cancelled != true) { "Cancelled" }
        val http = open(path, timeout)
        cancelHandle?.attach(http)
        var keepAlive = false
        try {
            http.setRequestProperty("Authorization", "Bearer $token")
            http.setRequestProperty("X-Mypeless-Device-ID", device)
            http.setRequestProperty("Accept", "application/x-ndjson")
            if (body != null) {
                http.requestMethod = "POST"
                http.doOutput = true
                http.setFixedLengthStreamingMode(body.size)
                val type = if (path == "polish") "application/json" else "application/octet-stream"
                http.setRequestProperty("Content-Type", type)
                http.outputStream.use { it.write(body) }
            }
            check(http.responseCode == 200)
            http.inputStream.bufferedReader().use { reader ->
                val partial = StringBuilder()
                var lastRawText = ""
                var lastAiModel = ""
                while (true) {
                    check(cancelHandle?.cancelled != true) { "Cancelled" }
                    val line = reader.readLine() ?: error("Incomplete response")
                    if (line.isBlank()) continue
                    when (val event = VoiceNdjsonParser.parseLine(line)) {
                        is VoiceStreamEvent.PhaseTranscribing -> {
                            if (event.rawText.isNotBlank()) lastRawText = event.rawText
                            onEvent(event)
                        }
                        is VoiceStreamEvent.PhasePolishing -> {
                            if (event.aiModel.isNotBlank()) lastAiModel = event.aiModel
                            partial.setLength(0)
                            onEvent(event)
                        }
                        is VoiceStreamEvent.Delta -> {
                            partial.append(event.chunk)
                            onEvent(event)
                        }
                        is VoiceStreamEvent.Completed -> {
                            check(event.ok) { event.error.ifBlank { "Request failed" } }
                            val finalText = event.text.ifBlank { partial.toString() }
                            val finalRaw = event.rawText.ifBlank { lastRawText }
                            val finalModel = event.aiModel.ifBlank { lastAiModel }
                            if (cancelHandle?.cancelled != true) {
                                // Normal terminal response: close stream cleanly to keep socket in HTTP Keep-Alive pool.
                                keepAlive = true
                            }
                            return VoiceFinalResult(
                                text = finalText,
                                rawText = finalRaw,
                                aiModel = finalModel,
                                polished = event.polished
                            )
                        }
                        VoiceStreamEvent.Ignored -> Unit
                    }
                }
            }
        } finally {
            cancelHandle?.detach(http)
            if (!keepAlive || cancelHandle?.cancelled == true) {
                runCatching { http.errorStream?.close() }
                http.disconnect()
            }
        }
    }
}

/**
 * Resolves an AI sentence candidate using direct LAN `POST /api/compute/ime/predict` when
 * the active [ComputeRoute] advertises `"ime_predict"` in `caps`, falling back to
 * [HostComputeBridge.submitIMEPredict] (`op = "ime_predict"`) when WebRTC compute proxy is ready.
 */
internal fun predictIMECandidate(
    directRoute: ComputeRoute?,
    request: AIPredictRequest,
    cancelHandle: ComputeCancelHandle? = null,
    timeoutMs: Int = AIPredictPolicy.REQUEST_TIMEOUT_MS
): String? {
    if (cancelHandle?.cancelled == true) return null
    if (directRoute != null && directRoute.aiPredictSupported) {
        val direct = runCatching {
            directRoute.predictIMECandidate(
                rawPinyin = request.rawPinyin,
                selectedPrefix = request.selectedPrefix,
                topLocal = request.topLocal,
                contextBefore = request.contextBefore,
                cancelHandle = cancelHandle,
                timeoutMs = timeoutMs
            )
        }
        if (direct.isSuccess) return direct.getOrNull()
        if (cancelHandle?.cancelled == true) return null
    }
    if (HostComputeBridge.isProxyReady()) {
        return runCatching {
            HostComputeBridge.submitIMEPredict(
                rawPinyin = request.rawPinyin,
                selectedPrefix = request.selectedPrefix,
                topLocal = request.topLocal,
                contextBefore = request.contextBefore,
                cancelHandle = cancelHandle,
                timeoutMs = timeoutMs.toLong()
            )
        }.getOrNull()
    }
    return null
}
