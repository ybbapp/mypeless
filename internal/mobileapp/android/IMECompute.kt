package dev.mygo

import android.content.Context
import android.net.Uri
import android.util.Patterns
import org.json.JSONObject
import java.net.HttpURLConnection
import java.net.InetAddress
import java.net.Proxy
import java.net.URL
import java.security.MessageDigest
import java.util.Base64
import java.util.UUID
import javax.crypto.Mac
import javax.crypto.spec.SecretKeySpec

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

internal class ComputeRoute(val name: String, val ip: String, private val port: Int,
                            private val token: String, private val device: String) {
    val id = digest(token)
    var latency = 0L
        private set

    private fun open(path: String, timeout: Int): HttpURLConnection {
        val url = URL("http", ip, port, "/api/compute/$path")
        return (url.openConnection(Proxy.NO_PROXY) as HttpURLConnection).apply {
            instanceFollowRedirects = false
            useCaches = false
            connectTimeout = 1500
            readTimeout = timeout
        }
    }

    private fun verify() {
        val nonce = UUID.randomUUID().toString()
        val mac = Mac.getInstance("HmacSHA256")
        mac.init(SecretKeySpec(token.toByteArray(), mac.algorithm))
        val expected = Base64.getEncoder().encodeToString(mac.doFinal("mypeless-route:$nonce".toByteArray()))
        val probe = open("route", 1500)
        try {
            probe.setRequestProperty("X-Mypeless-Nonce", nonce)
            check(probe.responseCode == 204 && probe.getHeaderField("X-Mypeless-Proof") == expected)
        } finally {
            probe.disconnect()
        }
    }

    fun discover() {
        val start = System.nanoTime()
        request("ping", timeout = 2000)
        latency = (System.nanoTime() - start) / 1_000_000
    }

    fun shared(action: String, session: String = "", delta: ((String) -> Unit)? = null): JSONObject {
        val query = "action=$action&sessionId=" + Uri.encode(session)
        val timeout = when (action) {
            "stop" -> 90000
            "preview" -> 6000
            else -> 3000
        }
        return request("shared-dictate?$query", ByteArray(0), timeout, delta)
    }

    fun dictate(audio: ByteArray, app: String, phone: String, delta: ((String) -> Unit)? = null): String {
        val format = if (delta == null) "preview-pcm16&preview=1" else "pcm16"
        val query = "format=$format&scene=auto&appName=" + Uri.encode(app) + "&deviceName=" + Uri.encode(phone)
        return request("dictate?$query", audio, if (delta == null) 6000 else 90000, delta).getString("finalText")
    }

    fun polish(text: String, app: String, phone: String, delta: (String) -> Unit): String {
        val body = JSONObject().put("text", text).put("scene", "auto").put("appName", app)
            .put("deviceName", phone).toString().toByteArray()
        return request("polish", body, 90000, delta).getString("finalText")
    }

    private fun request(path: String, body: ByteArray? = null, timeout: Int,
                        delta: ((String) -> Unit)? = null): JSONObject {
        verify()
        val http = open(path, timeout)
        try {
            http.setRequestProperty("Authorization", "Bearer $token")
            http.setRequestProperty("X-Mypeless-Device-ID", device)
            if (delta != null) http.setRequestProperty("Accept", "application/x-ndjson")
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
                while (true) {
                    val line = reader.readLine() ?: error("Incomplete response")
                    if (line.isBlank()) continue
                    val event = JSONObject(line)
                    if (event.has("delta")) {
                        partial.append(event.getString("delta"))
                        delta?.invoke(partial.toString())
                    } else {
                        check(event.getBoolean("ok"))
                        return event
                    }
                }
            }
        } finally {
            http.disconnect()
        }
    }
}
