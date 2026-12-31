package dev.mygo

import android.util.Base64
import org.json.JSONArray
import org.json.JSONObject
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.CopyOnWriteArraySet
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicReference

/**
 * Thread-safe in-process bridge between the Android host app (RemoteInput / KeepAliveService)
 * and MypelessIME. Both run inside the same APK process, so config updates, active host
 * identity, and WebRTC compute-proxy calls bypass disk polling and HTTP re-discovery.
 */
internal object HostComputeBridge {
    interface Listener {
        fun onConfigUpdated(config: JSONObject)
        fun onHostStateUpdated(connected: Boolean, canProxy: Boolean, activeHostID: String)
    }

    private class PendingRequest(
        val onEvent: (VoiceStreamEvent) -> Unit
    ) {
        val latch = CountDownLatch(1)
        val result = AtomicReference<VoiceFinalResult?>(null)
        val error = AtomicReference<String>("")
        val draft = StringBuilder()
        @Volatile var lastRawText = ""
        @Volatile var lastAIModel = ""
    }

    private class PendingPredictRequest {
        val latch = CountDownLatch(1)
        val text = AtomicReference<String?>(null)
    }

    @Volatile var connected: Boolean = false
        private set

    @Volatile var canProxy: Boolean = false
        private set

    @Volatile var activeHostID: String = ""
        private set

    @Volatile var hostName: String = ""
        private set

    @Volatile var connectedIP: String = ""
        private set

    @Volatile var configRevision: Int = -1
        private set

    @Volatile var keepAliveActive: Boolean = false
        private set

    @Volatile var lastConfig: JSONObject? = null
        private set

    private val listeners = CopyOnWriteArraySet<Listener>()
    private val pending = ConcurrentHashMap<String, PendingRequest>()
    private val pendingPredict = ConcurrentHashMap<String, PendingPredictRequest>()

    fun addListener(listener: Listener) {
        listeners.add(listener)
    }

    fun removeListener(listener: Listener) {
        listeners.remove(listener)
    }

    fun isProxyReady(): Boolean = connected && canProxy

    fun setKeepAliveActive(active: Boolean) {
        keepAliveActive = active
    }

    fun notifyConfigUpdated(config: JSONObject) {
        val copy = runCatching { JSONObject(config.toString()) }.getOrDefault(config)
        val activeID = copy.optString("activeHostID").lowercase()
        val rev = copy.optInt("revision", configRevision)
        if (copy.optString("ip").isEmpty() && (copy.optJSONArray("hosts")?.length() ?: 0) == 0) {
            lastConfig = null
            activeHostID = ""
            configRevision = rev
        } else {
            lastConfig = copy
            if (activeID.isNotEmpty()) activeHostID = activeID
            configRevision = rev
        }
        val snapshot = lastConfig ?: JSONObject()
        for (l in listeners) {
            runCatching { l.onConfigUpdated(snapshot) }
        }
    }

    fun updateHostState(args: JSONObject) {
        val nextConnected = args.optBoolean("connected", false)
        val nextCanProxy = args.optBoolean("canProxy", false)
        val nextActive = args.optString("activeHostID").lowercase()
        val nextName = args.optString("hostName")
        val nextIP = args.optString("connectedIP")
        connected = nextConnected
        canProxy = nextCanProxy
        if (nextActive.isNotEmpty()) {
            activeHostID = nextActive
        } else if (!nextConnected) {
            // Keep last known activeHostID from config if disconnected.
        }
        if (nextName.isNotEmpty()) hostName = nextName
        if (nextIP.isNotEmpty()) connectedIP = nextIP
        val active = activeHostID
        for (l in listeners) {
            runCatching { l.onHostStateUpdated(nextConnected, nextCanProxy, active) }
        }
    }

    fun handleProxyResponse(args: JSONObject) {
        val id = args.optString("id")
        if (id.isEmpty()) return
        val predictReq = pendingPredict[id]
        if (predictReq != null) {
            if (args.optString("type") == "result") {
                pendingPredict.remove(id)
                if (args.optBoolean("ok", false)) {
                    var best: String? = null
                    args.optJSONArray("candidates")?.let { arr ->
                        for (i in 0 until arr.length()) {
                            val candidate = arr.optJSONObject(i)?.optString("text")?.trim().orEmpty()
                            if (candidate.isNotEmpty()) {
                                best = candidate
                                break
                            }
                        }
                    }
                    if (best.isNullOrEmpty()) {
                        best = args.optString("text").trim().ifEmpty { null }
                    }
                    predictReq.text.set(best)
                }
                predictReq.latch.countDown()
            }
            return
        }
        val req = pending[id] ?: return
        when (args.optString("type")) {
            "event" -> {
                val phase = args.optString("phase")
                val rawText = args.optString("rawText")
                val aiModel = args.optString("aiModel")
                val delta = args.optString("delta")
                if (rawText.isNotEmpty()) req.lastRawText = rawText
                if (aiModel.isNotEmpty()) req.lastAIModel = aiModel
                if (delta.isNotEmpty()) {
                    synchronized(req.draft) { req.draft.append(delta) }
                    req.onEvent(VoiceStreamEvent.Delta(delta))
                } else if (phase == "transcribing") {
                    req.onEvent(VoiceStreamEvent.PhaseTranscribing(rawText))
                } else if (phase == "polishing") {
                    req.onEvent(VoiceStreamEvent.PhasePolishing(aiModel))
                }
            }
            "result" -> {
                pending.remove(id)
                if (args.optBoolean("ok", false)) {
                    val draftText = synchronized(req.draft) { req.draft.toString() }
                    val text = args.optString("text").ifBlank { draftText }
                    val raw = args.optString("rawText").ifBlank { req.lastRawText }
                    val model = args.optString("aiModel").ifBlank { req.lastAIModel }
                    req.result.set(
                        VoiceFinalResult(
                            text = text,
                            rawText = raw,
                            aiModel = model,
                            polished = args.optBoolean("polished", false)
                        )
                    )
                } else {
                    req.error.set(args.optString("error", "compute_failed"))
                }
                req.latch.countDown()
            }
        }
    }

    fun cancelRequest(id: String) {
        val removed = pending.remove(id)
        if (removed != null) {
            removed.error.set("cancelled")
            removed.latch.countDown()
        }
        val removedPredict = pendingPredict.remove(id)
        if (removedPredict != null) {
            removedPredict.latch.countDown()
        }
        runCatching {
            PluginHost.emit(
                "remoteinput",
                "computeProxyRequest",
                JSONObject().put("id", id).put("op", "cancel")
            )
        }
    }

    fun submitIMEPredict(
        rawPinyin: String,
        selectedPrefix: String = "",
        topLocal: List<String> = emptyList(),
        contextBefore: String = "",
        cancelHandle: ComputeCancelHandle? = null,
        timeoutMs: Long = AIPredictPolicy.REQUEST_TIMEOUT_MS.toLong()
    ): String? {
        if (!isProxyReady() || cancelHandle?.cancelled == true) return null
        val id = "ime-pred-" + UUID.randomUUID().toString()
        val payload = JSONObject()
            .put("id", id)
            .put("op", "ime_predict")
            .put("rawPinyin", rawPinyin)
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
        val req = PendingPredictRequest()
        pendingPredict[id] = req
        return try {
            PluginHost.emit("remoteinput", "computeProxyRequest", payload)
            val deadlineNs = System.nanoTime() + TimeUnit.MILLISECONDS.toNanos(timeoutMs.coerceAtLeast(200L))
            while (true) {
                if (cancelHandle?.cancelled == true) {
                    cancelRequest(id)
                    return null
                }
                val remainingMs = TimeUnit.NANOSECONDS.toMillis(deadlineNs - System.nanoTime())
                if (remainingMs <= 0L) {
                    cancelRequest(id)
                    return null
                }
                if (req.latch.await(minOf(50L, remainingMs), TimeUnit.MILLISECONDS)) {
                    break
                }
            }
            req.text.get()
        } catch (_: InterruptedException) {
            Thread.currentThread().interrupt()
            cancelRequest(id)
            null
        } catch (_: Throwable) {
            pendingPredict.remove(id)
            null
        }
    }

    fun submitPolish(
        text: String,
        app: String,
        phone: String,
        cancelHandle: ComputeCancelHandle? = null,
        onEvent: (VoiceStreamEvent) -> Unit
    ): VoiceFinalResult? = executeProxy(
        payload = JSONObject()
            .put("op", "polish")
            .put("text", text)
            .put("scene", "auto")
            .put("appName", app)
            .put("deviceName", phone),
        cancelHandle = cancelHandle,
        onEvent = onEvent
    )

    fun submitDictate(
        audio: ByteArray,
        app: String,
        phone: String,
        cancelHandle: ComputeCancelHandle? = null,
        onEvent: (VoiceStreamEvent) -> Unit
    ): VoiceFinalResult? = executeProxy(
        payload = JSONObject()
            .put("op", "dictate")
            .put("format", "pcm16")
            .put("scene", "auto")
            .put("appName", app)
            .put("deviceName", phone)
            .put("audio", Base64.encodeToString(audio, Base64.NO_WRAP)),
        cancelHandle = cancelHandle,
        onEvent = onEvent
    )

    private fun executeProxy(
        payload: JSONObject,
        cancelHandle: ComputeCancelHandle?,
        onEvent: (VoiceStreamEvent) -> Unit
    ): VoiceFinalResult? {
        if (!isProxyReady() || cancelHandle?.cancelled == true) return null
        val id = "ime-" + UUID.randomUUID().toString()
        payload.put("id", id)
        val req = PendingRequest(onEvent)
        pending[id] = req
        return try {
            PluginHost.emit("remoteinput", "computeProxyRequest", payload)
            val deadlineNs = System.nanoTime() + TimeUnit.SECONDS.toNanos(85)
            while (true) {
                if (cancelHandle?.cancelled == true) {
                    cancelRequest(id)
                    return null
                }
                val remainingMs = TimeUnit.NANOSECONDS.toMillis(deadlineNs - System.nanoTime())
                if (remainingMs <= 0L) {
                    cancelRequest(id)
                    return null
                }
                if (req.latch.await(minOf(200L, remainingMs), TimeUnit.MILLISECONDS)) {
                    break
                }
            }
            req.result.get()
        } catch (_: InterruptedException) {
            Thread.currentThread().interrupt()
            cancelRequest(id)
            null
        } catch (_: Throwable) {
            pending.remove(id)
            null
        }
    }
}
